package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/registry/dbqueue"
	"github.com/itihey/tikuAdapter/internal/uapi"
	"github.com/itihey/tikuAdapter/pkg/logger"
	"gorm.io/gorm"
)

const (
	// TicketAttachmentMaxPerMessage 限制单次回复携带的图片数量。
	//
	// 注意：**没有**「单工单图片张数上限」。用户已拍板（2026-11-13）工单图片数量不限制，
	// 改为限制「单个工单图片总占用」（见 TicketAttachmentMaxTicketBytesSettingKey）。
	// 单条消息的张数上限保留：它限制的是**一次请求**的规模，与工单累计无关。
	TicketAttachmentMaxPerMessage = 6
	// TicketAttachmentMaxTicketBytesSettingKey 是「单个工单图片总占用」上限的 system_settings 键。
	//
	// 走配置而不是常量，是因为这个数取决于部署的存储规模：200 MiB 对自建 SQLite 是合理的，
	// 对成品 SaaS 可能偏小。改一行 settings 就能调，不用发版。
	TicketAttachmentMaxTicketBytesSettingKey = "ticket_attachment_max_ticket_bytes"
	// DefaultTicketAttachmentMaxTicketBytes 是上面的默认值（200 MiB）。
	DefaultTicketAttachmentMaxTicketBytes int64 = 200 << 20
	// TicketAttachmentScanMaxAttempts 与工单提醒同构：含首次共 3 次尝试。
	TicketAttachmentScanMaxAttempts = 3
	// ticketAttachmentScanTimeout 单次检测外呼的超时。上传路径不同步调用它，
	// 所以这里可以给足时间；超时按「未检测出结论」处理（fail-closed）。
	ticketAttachmentScanTimeout = 30 * time.Second
)

var (
	ErrTicketAttachmentLimit = errors.New("单条消息携带的图片数量超出限制")
	// ErrTicketAttachmentQuota 是「工单图片总占用超限」。
	//
	// 与 ErrTicketAttachmentLimit 分开：前者是我传的这张图太大，后者是这个工单里
	// 的图片已经攒到上限；前端需要给出的提示完全不同（换一张更小的图 vs 无法再加图）。
	ErrTicketAttachmentQuota = errors.New("该工单的图片总占用已达上限")
)

// GetTicketAttachmentMaxTicketBytesWithDB 返回单个工单图片总占用上限（字节）。
//
// 读取形态与 DeviceLimitEnabled 那类设置一致：走 system_settings，缺失/非法/非正数
// 时回落到默认值，绝不让一条坏配置把上传路径整条打挂。
func GetTicketAttachmentMaxTicketBytesWithDB(db *gorm.DB) int64 {
	if db == nil {
		return DefaultTicketAttachmentMaxTicketBytes
	}
	return getPositiveInt64SystemSetting(db, TicketAttachmentMaxTicketBytesSettingKey, DefaultTicketAttachmentMaxTicketBytes)
}

// ticketAttachmentUsageBytes 统计「逻辑占用」：SUM(byte_size)。
//
// ⚠️ **口径：按逻辑占用计，每行都算全文**。
// 即使将来接上 blob 去重（ticket_attachment_blobs，同一张图只存一份密文），
// 这里也必须继续按行累加 byte_size —— 否则用户可以把同一张图在上千个工单/上千条
// 消息里重复引用而不受任何限制，去重省下的只是磁盘，不是「这个工单用了多少配额」。
// 反过来说：去重不会让这里的数字变小，这是**有意的**，不要「优化」成 SUM(DISTINCT sha256)。
//
// ticketID > 0 统计该工单的占用；ticketID == 0（建单前的草稿图）按上传者统计：
// 草稿图还没有归属工单，若不限就等于开了一个无上限的个人图床。
func ticketAttachmentUsageBytes(db *gorm.DB, ticketID int64, userID int32) (int64, error) {
	scope := db.Model(&entity.TicketAttachment{})
	if ticketID > 0 {
		scope = scope.Where("ticket_id = ?", ticketID)
	} else {
		// Discarded drafts have no retained message relationship to account for.
		// Keep the existing lifetime logical quota for already-bound tickets.
		scope = scope.Where("ticket_id = ? AND user_id = ? AND purged_at IS NULL", 0, userID)
	}
	var used int64
	if err := scope.Select("COALESCE(SUM(byte_size), 0)").Scan(&used).Error; err != nil {
		return 0, err
	}
	return used, nil
}

// ticketAttachmentAAD 把附件身份绑进密文。
//
// 刻意**不含** ticket_id：图片可能在工单生成之前就上传（「先上传后检测、发工单时带图」），
// 建单时才绑定到工单，若 AAD 含 ticket_id 就必须在绑定那一刻重新加密。
// 换来的保护是：自增 id + 上传者 + 媒体类型被绑定，因此
//   - 把 A 的密文塞进 B 的行（不同 id）→ GCM 校验失败；
//   - 把密文挂到另一个用户的行（不同 user_id）→ 失败；
//   - 只改 media_type 头 → 失败。
//
// 「跨工单搬运」由 SQL 条件（id + user_id + 空 message_id）保证，见 BindTicketAttachmentsInTx。
func ticketAttachmentAAD(id int64, userID int32, mediaType string) []byte {
	return []byte(fmt.Sprintf("tikuhelper-ticket-attachment-v1:%d:%d:%s", id, userID, mediaType))
}

// judgeTicketAttachmentScan 是**唯一的**判定入口（判定规则表见本文件底部注释，
// 下方也为完整规则）。任何新增的上游字段都必须汇总到这里，不要各写一份。
//
// 规则（任一命中即敏感）：
//
//	is_nsfw == true                        → sensitive
//	suggestion ∈ {review, block}           → sensitive
//	risk_level ∈ {medium, high}            → sensitive
//	缺判定字段（上游没给结论）              → failed（不显示）
//	其余（is_nsfw=false + suggestion=pass 或空 + risk_level=low 或空）→ approved
func judgeTicketAttachmentScan(result uapi.ImageNSFWResponse) (string, string) {
	suggestion := strings.ToLower(strings.TrimSpace(result.Suggestion))
	riskLevel := strings.ToLower(strings.TrimSpace(result.RiskLevel))
	if result.IsNSFW == nil && suggestion == "" && riskLevel == "" {
		return entity.TicketAttachmentScanFailed, "检测响应缺少判定字段"
	}
	if result.IsNSFW != nil && *result.IsNSFW {
		return entity.TicketAttachmentScanSensitive, "上游判定为敏感图片"
	}
	switch suggestion {
	case "review", "block":
		return entity.TicketAttachmentScanSensitive, "上游建议 " + suggestion
	}
	switch riskLevel {
	case "medium", "high":
		return entity.TicketAttachmentScanSensitive, "上游风险等级 " + riskLevel
	}
	// 到这里仍要确认上游「说过它正常」：只有在明确给出 is_nsfw=false，或明确给出
	// suggestion=pass/low 风险时才算通过。全是空值走上面的 failed 分支。
	if result.IsNSFW != nil && !*result.IsNSFW {
		return entity.TicketAttachmentScanApproved, ""
	}
	if suggestion == "pass" || riskLevel == "low" {
		return entity.TicketAttachmentScanApproved, ""
	}
	return entity.TicketAttachmentScanFailed, "检测结论不可用"
}

// ticketAttachmentVisible 是展示判据。只有 approved 显示图片，
// 其余状态（pending / scanning / sensitive / failed / 未知值）一律隐藏。
//
// 这是 fail-closed 的**唯一实现位置**：用户端与管理端默认展示都调用它，
// 不要在任何 handler 里另写一套 `scanState == "approved" || ...`。
func ticketAttachmentVisible(attachment entity.TicketAttachment) bool {
	return strings.EqualFold(strings.TrimSpace(attachment.ScanState), entity.TicketAttachmentScanApproved)
}

// TicketAttachmentInfo 是附件的对外表示。它**不含**密文、nonce、原始文件名，
// 也不含检测错误详情：这些都不该进入普通响应。
type TicketAttachmentInfo struct {
	ID        int64  `json:"id"`
	TicketID  int64  `json:"ticketId"`
	MessageID *int64 `json:"messageId,omitempty"`
	MediaType string `json:"mediaType"`
	ByteSize  int64  `json:"byteSize"`
	// Visible 是服务端算好的展示许可。前端**不得**自行用 scanState 推导，
	// 也不得在 Visible=false 时尝试拉取图片。
	Visible bool `json:"visible"`
	// HiddenReason 是给用户看的中文提示；Visible=true 时为空。
	HiddenReason string    `json:"hiddenReason,omitempty"`
	ScanState    string    `json:"scanState"`
	CreatedAt    time.Time `json:"createdAt"`
}

// ticketAttachmentHiddenReason 把内部状态翻译成用户能读的提示。
// sensitive 与 pending/failed 的措辞必须不同：前者是「已判定为敏感」，
// 后者是「还没结论」，把两者混为一谈会让用户以为自己的图片被误判。
func ticketAttachmentHiddenReason(state string) string {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case entity.TicketAttachmentScanSensitive:
		return "此图片包含敏感内容，已隐藏"
	case entity.TicketAttachmentScanPending, entity.TicketAttachmentScanScanning:
		return "图片正在进行安全检测，暂不显示"
	default:
		return "图片未通过安全检测，已隐藏"
	}
}

func newTicketAttachmentInfo(attachment entity.TicketAttachment) TicketAttachmentInfo {
	visible := ticketAttachmentVisible(attachment)
	info := TicketAttachmentInfo{
		ID: attachment.ID, TicketID: attachment.TicketID, MessageID: attachment.MessageID,
		MediaType: attachment.MediaType, ByteSize: attachment.ByteSize,
		Visible: visible, ScanState: attachment.ScanState, CreatedAt: attachment.CreatedAt,
	}
	if !visible {
		info.HiddenReason = ticketAttachmentHiddenReason(attachment.ScanState)
	}
	return info
}

// ListTicketAttachmentsWithDB 返回一张工单的附件（按创建顺序），并已算好展示许可。
//
// 表不存在时返回空列表而不是报错（表/列可能不存在时先探测再操作）。
// 这让「迁移还没跑」或「老库尚未升级」不至于把工单详情的读取整条打挂 ——
// 附件是附属信息，缺表时等价于「没有附件」。
func ListTicketAttachmentsWithDB(db *gorm.DB, ticketID int64) ([]TicketAttachmentInfo, error) {
	if db == nil || ticketID <= 0 {
		return nil, nil
	}
	if !db.Migrator().HasTable(entity.TableNameTicketAttachment) {
		return nil, nil
	}
	var rows []entity.TicketAttachment
	if err := db.Where("ticket_id = ?", ticketID).Order("id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	infos := make([]TicketAttachmentInfo, 0, len(rows))
	for _, row := range rows {
		infos = append(infos, newTicketAttachmentInfo(row))
	}
	return infos, nil
}

// StoreTicketAttachmentWithDB 校验 → 重新编码 → （可选）同步内容审核 → 加密 → 落库。
//
// 异步检测由 ProcessPendingTicketAttachmentScans 后台消费（scan_state='pending'）。
// 内容审核开关打开时，上传路径上还会**同步**先判一次（见下面的三态处置）；
// 同步判违规的图**照常落库**、只是直接置 sensitive，因此不会进入异步队列。
//
// ticketID == 0 表示「建单前先传图」的草稿态：这类附件 ticket_id=0，
// 只有上传者能在建单时用 BindDraftTicketAttachmentsInTx 认领，其他人读不到
// （读取入口都先按工单鉴权，ticket_id=0 不对应任何工单）。
//
// 授权在解码之前完成（先把昂贵的解码工作挡在权限之后）。
func StoreTicketAttachmentWithDB(db *gorm.DB, user *entity.User, ticketID int64, data []byte) (TicketAttachmentInfo, error) {
	if db == nil || user == nil {
		return TicketAttachmentInfo{}, ErrTicketForbidden
	}
	if ticketID < 0 {
		return TicketAttachmentInfo{}, ErrTicketNotFound
	}
	if ticketID > 0 {
		if _, err := ticketForAttachmentWithDB(db, user, ticketID); err != nil {
			return TicketAttachmentInfo{}, err
		}
	}
	aead, err := ticketAttachmentCipher(db)
	if err != nil {
		return TicketAttachmentInfo{}, err
	}
	// 便宜的检查（占用上限）先做，再解码 PNG/JPEG/GIF/WebP。
	//
	// 这里只是**提前出局**：用量已经顶到上限时不必解码。真正决定是否放行的是
	// 下面事务里的复查（那时才知道这一张图片编码后到底占多少字节）。
	maxTicketBytes := GetTicketAttachmentMaxTicketBytesWithDB(db)
	usedBytes, err := ticketAttachmentUsageBytes(db, ticketID, user.ID)
	if err != nil {
		return TicketAttachmentInfo{}, err
	}
	if usedBytes >= maxTicketBytes {
		return TicketAttachmentInfo{}, ErrTicketAttachmentQuota
	}
	mimeType, safe, err := safeTicketAttachmentImage(data)
	if err != nil {
		return TicketAttachmentInfo{}, err
	}
	// 单张图自己就超过整张工单的额度时，直接拒绝：否则要先把前面的图攒满才发现这张放不进去。
	if int64(len(safe)) > maxTicketBytes {
		return TicketAttachmentInfo{}, ErrTicketAttachmentQuota
	}
	// 内容审核：**同步**、在落库之前。开关默认关闭（零外呼）。
	//
	// 三态处置（见 TicketImageModerationState）：
	//   pass        → 照常落库，scan_state=pending，异步扫描继续复核
	//   flagged     → **照常落库**，scan_state 直接置 sensitive（用户端隐藏、管理端可见）
	//   unavailable → 拒绝入库（fail-closed）
	//
	// flagged **不拒绝入库**是有意为之：工单系统必须允许用户上传敏感图片与敏感词，
	// 误判时用户仍要能开单说明情况 —— 拦在上传层等于让人无法申辩。拦截的责任
	// 交给展示层（ticketAttachmentVisible 只放行 approved）。
	// 而 unavailable 必须拒绝：那是「审核没跑成」，放行等于把上游打挂就能绕过审核。
	//
	// 审核送的是重编码后的 safe 而不是原始 data：EXIF/尾部藏的东西在
	// safeTicketAttachmentImage 里已经被剥掉，让上游看用户看不到的内容没有意义。
	scanState := entity.TicketAttachmentScanPending
	if TicketImageModerationEnabledWithDB(db) {
		decision := moderateTicketAttachmentImage(context.Background(), db, ticketID, safe, mimeType)
		switch decision.State {
		case TicketImageModerationFlagged:
			// 落库即打标：不经过 pending，异步 worker 因此不会再来复核这张图
			// （它的取数条件是 scan_state = pending），也就不会把 sensitive 改回 approved。
			scanState = entity.TicketAttachmentScanSensitive
		case TicketImageModerationUnavailable:
			return TicketAttachmentInfo{}, decision.unavailableError()
		}
	}
	digest := sha256.Sum256(safe)

	var created entity.TicketAttachment
	err = db.Transaction(func(tx *gorm.DB) error {
		// 在同一事务里复查占用，避免两个并发上传都通过前置检查后一起越界。
		//
		// 口径照抄 ticketAttachmentUsageBytes：SUM(byte_size) 按行累加（逻辑占用），
		// 不是 SUM(DISTINCT sha256) —— 同一张图重复引用也要算钱。
		inTxUsed, err := ticketAttachmentUsageBytes(tx, ticketID, user.ID)
		if err != nil {
			return err
		}
		if inTxUsed+int64(len(safe)) > maxTicketBytes {
			return ErrTicketAttachmentQuota
		}
		// 先插入拿到自增 ID，再用它作为 AAD 加密 —— ID 因此被绑定进密文，
		// 把一行密文搬到另一行必然解密失败。
		created = entity.TicketAttachment{
			TicketID: ticketID, UserID: user.ID, MediaType: mimeType,
			ByteSize: int64(len(safe)), SHA256: hex.EncodeToString(digest[:]),
			ScanState: scanState,
		}
		if err := applyTicketUploadVerdict(imageDetectionDB(tx), &created, time.Now()); err != nil {
			return err
		}
		if err := tx.Create(&created).Error; err != nil {
			return err
		}
		nonce := make([]byte, aead.NonceSize())
		if _, err := rand.Read(nonce); err != nil {
			return err
		}
		ciphertext := aead.Seal(nil, nonce, safe, ticketAttachmentAAD(created.ID, created.UserID, created.MediaType))
		return tx.Model(&entity.TicketAttachment{}).Where("id = ?", created.ID).Updates(map[string]interface{}{
			"nonce": nonce, "ciphertext": ciphertext,
		}).Error
	})
	if err != nil {
		return TicketAttachmentInfo{}, err
	}
	created.Nonce = nil
	return newTicketAttachmentInfo(created), nil
}

// BindDraftTicketAttachmentsInTx 在建单事务里把「建单前上传的草稿图」认领到新工单。
//
// 条件必须是 ticket_id = 0 AND user_id = 当前用户：既防止别人的草稿图被抢走，
// 也保证一张草稿图只能被认领一次（认领后 ticket_id 不再是 0）。
func BindDraftTicketAttachmentsInTx(tx *gorm.DB, user *entity.User, ticketID, messageID int64, ids []int64) error {
	if tx == nil || len(ids) == 0 {
		return nil
	}
	if len(ids) > TicketAttachmentMaxPerMessage {
		return ErrTicketAttachmentLimit
	}
	unique := make([]int64, 0, len(ids))
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			return ErrTicketAttachmentNotFound
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	result := tx.Model(&entity.TicketAttachment{}).
		Where("id IN ? AND ticket_id = ? AND user_id = ?", unique, 0, user.ID).
		Updates(map[string]interface{}{"ticket_id": ticketID, "message_id": messageID})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != int64(len(unique)) {
		return ErrTicketAttachmentNotFound
	}
	return nil
}

// ticketForAttachmentWithDB 复用工单的可见性规则：普通用户只能给自己名下的工单
// 加图（含系统自动创建给他的那张，45-*.md §0.23.2），管理员可以替任何工单加图（代客处理）。
// 隔离维度只有 user_id —— 不要在这里补 origin 过滤。
//
// ticketID == 0（尚未建单的草稿图）在这里一律视为不存在：草稿图只能由上传者
// 在建单事务里认领，不能通过读取接口访问。
func ticketForAttachmentWithDB(db *gorm.DB, user *entity.User, ticketID int64) (entity.Ticket, error) {
	if ticketID <= 0 {
		return entity.Ticket{}, ErrTicketAttachmentNotFound
	}
	query := db.Where("id = ?", ticketID)
	if !isTicketAdmin(user) {
		// 隔离只靠 user_id：系统单对被涉及用户可见（45-*.md §0.23.2），
		// 因此这里**不加** origin 过滤 —— 加了用户就看不到自己那张系统单的图。
		query = query.Where("user_id = ?", user.ID)
	}
	var ticket entity.Ticket
	if err := query.First(&ticket).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return entity.Ticket{}, ErrTicketNotFound
		}
		return entity.Ticket{}, err
	}
	return ticket, nil
}

// BindTicketAttachmentsInTx 把「已上传但还没挂到消息上」的附件绑到新消息。
//
// 只允许绑定**同一工单、同一上传者、message_id 为空**的附件：
// 否则 A 用户可以把 B 用户的图片挂到自己的回复下，或把一张图重复挂到多条消息。
func BindTicketAttachmentsInTx(tx *gorm.DB, user *entity.User, ticketID, messageID int64, ids []int64) error {
	if tx == nil || len(ids) == 0 {
		return nil
	}
	if len(ids) > TicketAttachmentMaxPerMessage {
		return ErrTicketAttachmentLimit
	}
	unique := make([]int64, 0, len(ids))
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			return ErrTicketAttachmentNotFound
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	result := tx.Model(&entity.TicketAttachment{}).
		Where("id IN ? AND ticket_id = ? AND user_id = ? AND message_id IS NULL", unique, ticketID, user.ID).
		Update("message_id", messageID)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != int64(len(unique)) {
		// 有一条没绑上就整体回滚（调用方在事务里），不能静默吞掉半绑定。
		return ErrTicketAttachmentNotFound
	}
	return nil
}

// ReadTicketAttachmentWithDB 读取附件字节。
//
// 权限与展示解耦：
//   - 普通用户：只能读自己工单内的附件，且**必须** visible（否则返回 ErrTicketAttachmentHidden，
//     不返回任何字节 —— 这是需求里的「直接拒绝显示」在服务端的落点）；
//   - 管理员：可以读任何工单的附件（含敏感图），但调用方必须写审计。
//
// 返回值 allowSensitive 告诉 handler「这次是否绕过了展示判定」，用于决定是否记审计。
func ReadTicketAttachmentWithDB(db *gorm.DB, user *entity.User, attachmentID int64) (mimeType string, data []byte, allowSensitive bool, err error) {
	if db == nil || user == nil {
		return "", nil, false, ErrTicketForbidden
	}
	if attachmentID <= 0 {
		return "", nil, false, ErrTicketAttachmentNotFound
	}
	var attachment entity.TicketAttachment
	if err := db.Where("id = ?", attachmentID).First(&attachment).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", nil, false, ErrTicketAttachmentNotFound
		}
		return "", nil, false, err
	}
	if _, err := ticketForAttachmentWithDB(db, user, attachment.TicketID); err != nil {
		return "", nil, false, err
	}
	if !isTicketAdmin(user) {
		protected, err := isHistoricalRefundPayoutQr(db, attachment.ID)
		if err != nil {
			return "", nil, false, err
		}
		if protected {
			return "", nil, false, ErrTicketForbidden
		}
	}
	if !ticketAttachmentVisible(attachment) && !isTicketAdmin(user) {
		return "", nil, false, ErrTicketAttachmentHidden
	}
	aead, cipherErr := ticketAttachmentCipher(db)
	if cipherErr != nil {
		return "", nil, false, cipherErr
	}
	// media_type 走白名单而不是「png 或 jpeg」的硬编码：新增格式（gif/webp）时
	// 只改 ticketAttachmentMediaTypeAllowed 一处，读取路径不会漏掉。
	if !ticketAttachmentMediaTypeAllowed(attachment.MediaType) {
		return "", nil, false, ErrTicketAttachmentInvalid
	}
	if len(attachment.Nonce) != aead.NonceSize() ||
		len(attachment.Ciphertext) > MaxTicketAttachmentBytes+aead.Overhead() {
		return "", nil, false, ErrTicketAttachmentInvalid
	}
	plain, openErr := aead.Open(nil, attachment.Nonce, attachment.Ciphertext,
		ticketAttachmentAAD(attachment.ID, attachment.UserID, attachment.MediaType))
	if openErr != nil {
		return "", nil, false, ErrTicketAttachmentInvalid
	}
	return attachment.MediaType, plain, !ticketAttachmentVisible(attachment), nil
}

// TicketAttachmentScanResult 汇总一次检测的落库字段。
type TicketAttachmentScanResult struct {
	State      string
	NSFWScore  *float64
	RiskLevel  string
	Suggestion string
	Label      string
	CheckError string
}

// scanTicketAttachmentOnce 执行一次检测（不重试；重试由 worker 的 attempt_count 负责）。
//
// 任何错误都返回 State=failed 的结果而不是零值：调用方把结果写进库里，
// 图片因此保持隐藏。**没有 key** 也走这条路径，这就是「无 API key 按敏感处理」。
func scanTicketAttachmentOnce(ctx context.Context, db *gorm.DB, attachmentID int64, plain []byte, mimeType string) TicketAttachmentScanResult {
	trace := startImageDetectionTrace("background", HashSensitiveImage(plain), mimeType, int64(len(plain)), attachmentID, 0)
	return scanTicketAttachment(ctx, db, trace, plain, mimeType)
}

func scanTicketAttachment(ctx context.Context, db *gorm.DB, trace *imageDetectionTrace, plain []byte, mimeType string) TicketAttachmentScanResult {
	scan, _, code := fetchTicketAttachmentScan(ctx, db, GetUAPIAPIKeyWithDB(db), trace, plain, mimeType, ticketAttachmentScanTimeout)
	if code != "" {
		return failedTicketAttachmentScan(trace.fail(code))
	}
	trace.write("detect_upstream_result", scan.State, "-")
	return scan
}

func failedTicketAttachmentScan(diag SensitiveImageDiagnostic) TicketAttachmentScanResult {
	return TicketAttachmentScanResult{State: entity.TicketAttachmentScanFailed, CheckError: diag.Error()}
}

// fetchTicketAttachmentScan 只负责一次计费外呼和判定。工单不同入口保留原有超时与处置。
//
// 三种送检模式由管理员设置决定（见 sensitive_image_request_base.go）：
//
//   - **file_only（仅 file，默认）**：把字节塞进 multipart。受上游网关 10 MiB 上限约束，
//     超过即在本地拒绝，给出 SENSITIVE_IMAGE_SIZE_EXCEEDED，不发无效外呼。
//   - **file_first（file 优先）**：≤ 10 MiB − 1 KiB 优先走 file 直传（无公网回调开销），
//     超限或直传意外被网关 413 拦截时自动切换 url 公网中转。
//   - **url_only（仅 url）**：全部图片均挂到临时中转，只把地址交给上游，不设本地直传大小上限。
func fetchTicketAttachmentScan(ctx context.Context, db *gorm.DB, key string, trace *imageDetectionTrace, plain []byte, mimeType string, timeout time.Duration) (TicketAttachmentScanResult, string, string) {
	if !hasUsableUAPIKey(key) {
		return TicketAttachmentScanResult{}, "", imageDetectorUnconfigured
	}
	client := uapi.NewClient(key).SetTimeout(timeout).SetMaxRetries(0)
	if override := strings.TrimSpace(ticketAttachmentNSFWURLOverride); override != "" {
		client.SetImageNSFWURL(override)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cfg := GetSensitiveImageChannelConfigWithDB(db)
	request, release, code := buildImageNSFWRequestForConfig(cfg, plain, mimeType)
	if release != nil {
		defer release()
	}
	if code != "" {
		return TicketAttachmentScanResult{}, "", code
	}

	result, err := client.ImageNSFW(callCtx, request)
	// file_first 模式下若直传遭网关 HTTP 413（请求在鉴权/计费前被网关拒收），
	// 自动回退改走一次 url 公网中转；其余 5xx/超时/限流绝不重复提交计费 POST。
	if err != nil && request.URL == "" &&
		cfg.TransferMode == SensitiveImageTransferModeFileFirst && cfg.RequestBaseURL != "" &&
		isImageNSFWGatewayPayloadTooLarge(err) {
		fallbackReq, fallbackRelease, fallbackCode := buildImageNSFWURLRelayRequest(cfg.RequestBaseURL, plain, mimeType)
		if fallbackRelease != nil {
			defer fallbackRelease()
		}
		if fallbackCode != "" {
			return TicketAttachmentScanResult{}, "", fallbackCode
		}
		result, err = client.ImageNSFW(callCtx, fallbackReq)
	}
	if err != nil {
		return TicketAttachmentScanResult{}, "", trace.upstreamFailureCode(err)
	}
	trace.setUpstream(result.HTTPStatus, result.RequestID)
	state, reason := judgeTicketAttachmentScan(result)
	if state == entity.TicketAttachmentScanFailed {
		return TicketAttachmentScanResult{}, "", imageResponseVerdictMissing
	}
	scan := TicketAttachmentScanResult{State: state, NSFWScore: result.NSFWScore}
	switch risk := strings.ToLower(strings.TrimSpace(result.RiskLevel)); risk {
	case "low", "medium", "high":
		scan.RiskLevel = risk
	}
	switch suggestion := strings.ToLower(strings.TrimSpace(result.Suggestion)); suggestion {
	case "pass", "review", "block":
		scan.Suggestion = suggestion
	}
	return scan, reason, ""
}

func isImageNSFWGatewayPayloadTooLarge(err error) bool {
	var apiErr *uapi.APIError
	return errors.As(err, &apiErr) && apiErr.HTTPStatus == 413
}

// buildImageNSFWRequestWithDB 按当前配置构造送检请求。
//
// 返回 (请求, 清理函数, 诊断码)。诊断码非空表示**本地就拒绝了**，不应外呼。
// 清理函数在 url 模式下用于立即作废中转 token（不必等 TTL）。
func buildImageNSFWRequestWithDB(db *gorm.DB, plain []byte, mimeType string) (uapi.ImageNSFWRequest, func(), string) {
	return buildImageNSFWRequestForConfig(GetSensitiveImageChannelConfigWithDB(db), plain, mimeType)
}

func buildImageNSFWRequestForConfig(cfg SensitiveImageChannelConfig, plain []byte, mimeType string) (uapi.ImageNSFWRequest, func(), string) {
	switch cfg.TransferMode {
	case SensitiveImageTransferModeURLOnly:
		if cfg.RequestBaseURL != "" {
			return buildImageNSFWURLRelayRequest(cfg.RequestBaseURL, plain, mimeType)
		}
	case SensitiveImageTransferModeFileFirst:
		if len(plain) <= SensitiveImageDirectMaxBytes {
			return uapi.ImageNSFWRequest{
				Image:     plain,
				ImageName: "ticket-attachment" + ticketAttachmentExtension(mimeType),
			}, nil, ""
		}
		if cfg.RequestBaseURL != "" {
			return buildImageNSFWURLRelayRequest(cfg.RequestBaseURL, plain, mimeType)
		}
	}

	// file_only（或缺少公网域名时的安全兜底）：按实测网关上限本地拦截，避免白花一次必然 413 的外呼。
	if len(plain) > SensitiveImageDirectMaxBytes {
		return uapi.ImageNSFWRequest{}, nil, imageSizeExceeded
	}
	return uapi.ImageNSFWRequest{
		Image:     plain,
		ImageName: "ticket-attachment" + ticketAttachmentExtension(mimeType),
	}, nil, ""
}

func buildImageNSFWURLRelayRequest(baseURL string, plain []byte, mimeType string) (uapi.ImageNSFWRequest, func(), string) {
	token, err := PublishSensitiveImageRelay(plain, mimeType)
	if err != nil {
		return uapi.ImageNSFWRequest{}, nil, imageRelayUnavailable
	}
	address := SensitiveImageRelayAddress(baseURL, token)
	if address == "" {
		ReleaseSensitiveImageRelay(token)
		return uapi.ImageNSFWRequest{}, nil, imageRelayUnavailable
	}
	return uapi.ImageNSFWRequest{URL: address}, func() { ReleaseSensitiveImageRelay(token) }, ""
}

// ticketAttachmentNSFWURLOverride 只给测试注入 httptest 地址用；
// 生产保持空，走 uapi 的文档完整地址。
var ticketAttachmentNSFWURLOverride string

// ProcessPendingTicketAttachmentScans 是后台消费入口：取一批 pending 且到达重试时间的
// 附件，逐条 claim → 解密 → 检测 → 写结果。
//
// 与 ticket_notifications 的做法一致：claim 用「状态 + attempt_count + updated_at」
// 乐观并发，避免两个 worker 重复检测同一张图（重复检测会重复计费）。
func ProcessPendingTicketAttachmentScans(ctx context.Context, db *gorm.DB, now time.Time) (int, error) {
	if db == nil {
		return 0, errors.New("数据库未初始化")
	}
	if ctx.Err() != nil {
		return 0, nil
	}
	db = imageDetectionDB(db.WithContext(dbqueue.WithPriority(ctx, dbqueue.PriorityLow)))
	var rows []entity.TicketAttachment
	if err := db.Where("scan_state = ? AND attempt_count < ? AND (next_attempt_at IS NULL OR next_attempt_at <= ?)",
		entity.TicketAttachmentScanPending, TicketAttachmentScanMaxAttempts, now).
		Order("id ASC").Limit(10).Find(&rows).Error; err != nil {
		return 0, err
	}
	processed := 0
	var firstErr error
	for _, row := range rows {
		if ctx.Err() != nil {
			break
		}
		processed++
		if err := processTicketAttachmentScan(ctx, db, row, now); err != nil {
			logger.SysWarn(fmt.Sprintf("ticket_attachment_scan_failed attachmentId=%d ticketId=%d", row.ID, row.TicketID))
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return processed, firstErr
}

func processTicketAttachmentScan(ctx context.Context, db *gorm.DB, row entity.TicketAttachment, pollAt time.Time) error {
	trace := newImageDetectionTrace("background", row.SHA256, row.MediaType, row.ByteSize, row.ID, row.TicketID)
	claim, err := claimTicketImageWorker(db, row, pollAt, trace.id)
	if err != nil {
		return trace.fail(imageStateSyncFailed)
	}
	if !claim.owned {
		if claim.reusedState != "" {
			trace.write("detect_reused", claim.reusedState, "-")
		}
		return nil
	}
	row = claim.row
	trace.attachmentID, trace.ticketID = row.ID, row.TicketID
	trace.write("detect_start", "-", "-")
	plain, mimeType, readErr := loadTicketImageWorkerBytes(db, claim)
	var scan TicketAttachmentScanResult
	if readErr != nil {
		scan = failedTicketAttachmentScan(trace.fail(imageReadErrorCode(readErr)))
	} else {
		scan = scanTicketAttachment(ctx, db, trace, plain, mimeType)
	}
	outcome, err := completeTicketImageWorker(db, claim, scan, ticketImageWorkerTime(pollAt))
	if err != nil {
		trace.write("detect_persist_failed", "-", imageStateSyncFailed)
		return trace.fail(imageStateSyncFailed)
	}
	trace.write(outcome.event, outcome.state, "-")
	return nil
}

func decryptTicketAttachmentForScan(db *gorm.DB, row entity.TicketAttachment) ([]byte, string, error) {
	aead, err := ticketAttachmentCipher(db)
	if err != nil {
		return nil, "", err
	}
	if len(row.Nonce) != aead.NonceSize() {
		return nil, "", ErrTicketAttachmentInvalid
	}
	plain, err := aead.Open(nil, row.Nonce, row.Ciphertext,
		ticketAttachmentAAD(row.ID, row.UserID, row.MediaType))
	if err != nil {
		return nil, "", ErrTicketAttachmentInvalid
	}
	return plain, row.MediaType, nil
}

// persistTicketAttachmentScanResult 写回判定结果。
//
// failed 且还有重试额度 → 退回 pending 并按次数退避（1、2 分钟），
// 这样「上游临时 500」不会把图片永久钉成隐藏；额度用尽才定格在 failed。
//
// **优先级规则（上传前同步审核 vs 异步扫描）**：上传路径若已同步判违规，
// scan_state 在 INSERT 时就是 sensitive，异步 worker 的取数条件是
// scan_state = pending，因此根本不会选中它。这里的 UPDATE 再收一道口子
// （只在 scanning 状态上写）作为纵深防御：任何外部动作把行改成 sensitive 后，
// 异步结果都不能把它**改回 approved** —— 同步审核的结论更贴近上传时刻，
// 异步复核只允许「pending → approved/sensitive」，不允许放宽已有结论。
func persistTicketAttachmentScanResult(db *gorm.DB, row entity.TicketAttachment, scan TicketAttachmentScanResult, now time.Time) error {
	_, err := completeTicketImageWorker(db, ticketImageWorkerClaim{row: row}, scan, now)
	return err
}

func ticketAttachmentScanUpdates(row entity.TicketAttachment, scan TicketAttachmentScanResult, now time.Time) (map[string]any, string) {
	attempts := row.AttemptCount + 1
	updates := map[string]interface{}{
		"attempt_count": attempts,
		"nsfw_score":    scan.NSFWScore,
		"risk_level":    scan.RiskLevel,
		"suggestion":    scan.Suggestion,
		"label":         scan.Label,
		"check_error":   scan.CheckError,
		"checked_at":    now,
		"updated_at":    now,
	}
	storedScanState := scan.State
	switch scan.State {
	case entity.TicketAttachmentScanApproved, entity.TicketAttachmentScanSensitive:
		updates["next_attempt_at"] = nil
	default:
		if attempts < TicketAttachmentScanMaxAttempts {
			storedScanState = entity.TicketAttachmentScanPending
			next := now.Add(time.Duration(attempts) * time.Minute)
			updates["next_attempt_at"] = next
		} else {
			storedScanState = entity.TicketAttachmentScanFailed
			updates["next_attempt_at"] = nil
		}
	}
	updates["scan_state"] = storedScanState
	return updates, storedScanState
}

// RecoverStaleTicketAttachmentScans 把卡在 scanning 的行放回 pending。
// 与提醒 worker 一样只在启动与固定间隔调用，不在每次轮询里做。
func RecoverStaleTicketAttachmentScans(db *gorm.DB, now time.Time) (int64, error) {
	if db == nil {
		return 0, errors.New("数据库未初始化")
	}
	staleBefore := now.Add(-ticketImageWorkerLeaseTime)
	result := imageDetectionDB(db).Model(&entity.TicketAttachment{}).
		Where("scan_state = ? AND updated_at < ?", entity.TicketAttachmentScanScanning, staleBefore).
		Updates(map[string]interface{}{"scan_state": entity.TicketAttachmentScanPending, "next_attempt_at": now, "updated_at": now})
	return result.RowsAffected, result.Error
}

// StartTicketAttachmentScanWorker 后台检测循环。返回的 channel 在循环退出后关闭，
// 与 StartTicketNotificationWorker 同构，便于 main 里统一等待。
func StartTicketAttachmentScanWorker(ctx context.Context, db *gorm.DB) <-chan struct{} {
	done := make(chan struct{})
	if db == nil {
		close(done)
		return done
	}
	go func() {
		defer close(done)
		RunTicketAttachmentScanWorker(ctx, db)
	}()
	return done
}

const (
	ticketAttachmentScanPollInterval     = 5 * time.Second
	ticketAttachmentScanRecoveryInterval = 5 * time.Minute
	// ticketAttachmentScanDisabledInterval 在没有 API key 时放慢轮询：
	// 每张图都会立刻得到 failed，重试 3 次后定格，没必要 5 秒一轮空转。
	ticketAttachmentScanDisabledInterval = 30 * time.Second
)

func RunTicketAttachmentScanWorker(ctx context.Context, db *gorm.DB) {
	if db == nil {
		return
	}
	db = db.WithContext(dbqueue.WithPriority(ctx, dbqueue.PriorityLow))
	nextRecovery := time.Time{}
	for {
		if ctx.Err() != nil {
			return
		}
		now := time.Now()
		if nextRecovery.IsZero() || !now.Before(nextRecovery) {
			if _, err := RecoverStaleTicketAttachmentScans(db, now); err != nil {
				logger.SysWarn("ticket_attachment_scan_recovery_failed")
			}
			nextRecovery = now.Add(ticketAttachmentScanRecoveryInterval)
		}
		if _, err := ProcessPendingTicketAttachmentScans(ctx, db, now); err != nil {
			logger.SysWarn("ticket_attachment_scan_poll_failed")
		}
		delay := ticketAttachmentScanPollInterval
		if strings.TrimSpace(GetUAPIAPIKeyWithDB(db)) == "" {
			delay = ticketAttachmentScanDisabledInterval
		}
		if !waitTicketAttachmentWorker(ctx, delay) {
			return
		}
	}
}

func waitTicketAttachmentWorker(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
