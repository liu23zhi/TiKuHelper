package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/dao"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/registry/dbqueue"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/logger"
	"github.com/itihey/tikuAdapter/pkg/util"
	"gorm.io/gorm"
)

const (
	logActionCreate     = 0
	logActionUpdate     = 1
	logActionDelete     = 2
	logActionSearch     = 3
	logActionLogin      = 10
	logActionAIFallback = 11
)

// writeAuditLog 写一条审计日志，并返回新行的主键（写不进去返回 0）。
//
// 返回主键是为了让「敏感词打标」这类**旁路结果**能精确回写到同一行：
// logs 表没有 request_id 列（原始请求/响应在 old_answer / new_answer 里），
// 按 requestId 模糊匹配会误更新同一秒的其它行。
func writeAuditLog(user *entity.User, module string, action int32, description string, clientIP string, qid int32, oldAnswer string, newAnswer string) int32 {
	if dao.Log == nil {
		return 0
	}

	entry := entity.Log{
		UserID:      0,
		Username:    "anonymous",
		Module:      strings.TrimSpace(module),
		Action:      action,
		Description: truncateAuditDescription(strings.TrimSpace(description)),
		ClientIP:    strings.TrimSpace(clientIP),
		Qid:         qid,
		OldAnswer:   oldAnswer,
		NewAnswer:   newAnswer,
		CreateTime:  time.Now().In(logger.ShanghaiLocation()),
	}
	if user != nil {
		entry.UserID = user.ID
		entry.Username = strings.TrimSpace(user.Username)
	}
	if entry.Username == "" {
		entry.Username = "anonymous"
	}
	if err := dao.Log.Create(&entry); err != nil {
		logger.SysError(fmt.Sprintf("审计日志写入失败 module=%s action=%d userId=%d error=%s", entry.Module, entry.Action, entry.UserID, logger.RedactSecrets(err.Error())))
		return 0
	}
	return entry.ID
}

func truncateAuditDescription(value string) string {
	const limit = 240
	runes := []rune(value)
	if len(runes) > limit {
		return string(runes[:limit-3]) + "..."
	}
	return value
}

// LogList - 日志列表
//
// 支持按关键词搜索（说明 / 用户名 / 客户端 IP / 写入者）以及模块、操作类型筛选。
// 非管理员只能看到自己的日志。
func LogList(c *gin.Context) {
	user, _ := c.Get("user")
	currentUser := user.(*entity.User)

	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("pageSize", "10"))
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 10
	}
	offset := (page - 1) * pageSize
	module := strings.TrimSpace(c.Query("module"))
	actionValue := strings.TrimSpace(c.Query("action"))
	keyword := util.NormalizeSearchKeyword(c.Query("keyword"))
	createdFrom, createdFromErr := parseListFilterTime(c.Query("createdFrom"), false)
	createdTo, createdToErr := parseListFilterTime(c.Query("createdTo"), true)
	userID, userIDErr := parseOptionalPositiveInt32(c.Query("userId"))
	qid, qidErr := parseOptionalPositiveInt32(c.Query("qid"))
	if createdFromErr != nil || createdToErr != nil || userIDErr != nil || qidErr != nil {
		c.JSON(400, gin.H{"message": "筛选参数格式无效"})
		return
	}
	if err := validateListFilterTimeRange(createdFrom, createdTo, "创建时间"); err != nil {
		c.JSON(400, gin.H{"message": err.Error()})
		return
	}
	clientIP := strings.TrimSpace(c.Query("clientIp"))
	requestID := strings.TrimSpace(c.Query("requestId"))
	if len(requestID) > 192 {
		c.JSON(400, gin.H{"message": "筛选参数格式无效"})
		return
	}

	readDB := withDatabasePriority(dao.Log.UnderlyingDB(), databaseRequestContext(c), dbqueue.PriorityLow)

	var (
		total    int64
		pageIDs  []int32
		find     []*entity.Log
		countErr error
		pageErr  error
		err      error
	)

	// 延迟关联分页：logs 含大段 old_answer / new_answer LONGTEXT，深翻页时先仅扫描 id，
	// 再按当前页 id IN (...) 回表拉取完整行，避免 OFFSET 阶段拖拽大行。
	filterSpec := logListFilter{
		Module: module, Action: actionValue, Keyword: keyword, ClientIP: clientIP, RequestID: requestID,
		UserID: userID, QID: qid, CreatedFrom: createdFrom, CreatedTo: createdTo,
	}
	runCount := func() {
		countErr = buildLogListQueryWithFilter(readDB.Session(&gorm.Session{NewDB: true}).Model(&entity.Log{}), currentUser, filterSpec).Count(&total).Error
	}
	runPageIDs := func() {
		pageErr = buildLogListQueryWithFilter(readDB.Session(&gorm.Session{NewDB: true}).Model(&entity.Log{}), currentUser, filterSpec).
			Select("id").Order("id DESC").Limit(pageSize).Offset(offset).Pluck("id", &pageIDs).Error
	}
	if readDB.Dialector.Name() != "sqlite" {
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); runCount() }()
		go func() { defer wg.Done(); runPageIDs() }()
		wg.Wait()
	} else {
		runCount()
		if countErr == nil {
			runPageIDs()
		}
	}
	if countErr != nil {
		err = countErr
	} else if pageErr != nil {
		err = pageErr
	} else if len(pageIDs) > 0 {
		err = readDB.Session(&gorm.Session{NewDB: true}).Model(&entity.Log{}).Where("id IN ?", pageIDs).Order("id DESC").Find(&find).Error
	} else {
		find = make([]*entity.Log, 0)
	}

	if err != nil {
		c.JSON(400, gin.H{
			"message": "查询失败",
		})
		return
	}
	resolveLogUsernames(find)
	items, billingMeta, err := logListItemsWithBillingIDs(readDB, currentUser, find)
	if err != nil {
		c.JSON(400, gin.H{"message": "查询失败"})
		return
	}
	// 顺序有语义，**不能交换**：
	//
	//  1) fillLogProjects 必须读**原文**——它从 description / old_answer / new_answer
	//     里提取 requestId、orderNo、tokenId 等标识，以及账单的 question_text。
	//     先遮挡就会让它从「（敏感内容已遮挡：共 N 字）」里提取，Project 列直接废掉。
	//  2) applySensitiveMaskToLogItems 必须在 fillLogProjects **之后**，且它自己
	//     也要处理 Project（见该函数内注释）：Project 的 search 分支是
	//     "搜索答案，题目：" + question_text，含题目原文，是独立的泄露通道。
	fillLogProjects(items, billingMeta)
	// 非管理员只看遮挡后的内容：原文走 LogSensitiveOriginal（挂 RequireAdmin）。
	if !isAdminUser(currentUser) {
		applySensitiveMaskToLogItems(items)
	}

	c.JSON(200, gin.H{
		"data":     items,
		"total":    total,
		"page":     page,
		"pageSize": pageSize,
	})
}

// logListItem 是日志列表的一行。
//
// BillingIDs 与敏感词四列都是**附加字段**：原有 *entity.Log 的字段一个不少、
// 语义一个不改，因此老客户端（含 chaoxing 面板）继续按原样解析即可。
type logListItem struct {
	*entity.Log
	BillingIDs []int32 `json:"billingIds"`
	// Project 是读取时派生的「项目」列（方案 B：不落库、不加列）。
	// 永不为空字符串，兜底 "-"，口径见 buildLogProject。
	//
	// 注意：search 分支的内容是 "搜索答案，题目：<billing_records.question_text>"，
	// **含题目原文**。所以命中敏感词的行，本字段会被 applySensitiveMaskToLogItems
	// 一并遮挡（非管理员视角），否则它就是绕过三列遮挡的泄露通道。
	Project string `json:"project"`
	// SensitiveFlag 任一检测对象命中即为 true。只打标记，答案原文不动。
	//
	// 用指针：nil 表示「该行从未检测过」（开关关闭 / 历史行），
	// 与 false（检测通过）在语义上必须可区分 —— 否则前端会把
	// 「没检测」误显示成「查过了，没问题」。
	SensitiveFlag *bool `json:"sensitiveFlag,omitempty"`
	// SensitiveWords 按 scope（question / answer）分组的命中明细（JSON 文本）。
	SensitiveWords string `json:"sensitiveWords,omitempty"`
	// SensitiveCheckedAt 检测完成时间；nil 表示从未检测。
	SensitiveCheckedAt *time.Time `json:"sensitiveCheckedAt,omitempty"`
	// SensitiveCheckError 检测失败原因；成功或未检测时为空。
	SensitiveCheckError string `json:"sensitiveCheckError,omitempty"`
	// SensitiveMasked 报告本次下发的 description / oldAnswer / newAnswer 是否**已被遮挡**。
	//
	// 非管理员恒为 true（命中的行）；管理员恒为 false（拿到原文）。
	// 前端据此决定要不要渲染「显示原文」按钮：服务端已遮挡时按钮无意义。
	SensitiveMasked bool `json:"sensitiveMasked,omitempty"`
}

// applySensitiveMaskToLogItems 对**非管理员**读取的日志行施加内容遮挡。
//
// 需求原文：「所有页面都默认打标，只是管理员有按钮可以显示原文」。
// 因此默认形态是**遮挡**，原文只走单独接口（LogSensitiveOriginal）且挂 RequireAdmin。
//
// 为什么改这几列而不是把整行换掉：
//   - description / old_answer / new_answer 是原始快照列；
//   - project 是**读取时派生**的列，但它同样能装原文（见下方 Project 段）；
//   - 其余列（模块、状态、时间、渠道、计费）必须照常可读，否则日志列表
//     对非管理员就彻底失去排障价值（同源问题：整段替换会把无关列一并打空）。
//
// 只处理 sensitive_flag = true 的行：未命中的行本来就不含敏感词，
// 遮挡它们只会平白破坏可读性。
//
// 调用时机：必须在 fillLogProjects **之后**（见 LogList 里的顺序说明）。
func applySensitiveMaskToLogItems(items []logListItem) {
	for i := range items {
		item := &items[i]
		if item.SensitiveFlag == nil || !*item.SensitiveFlag {
			continue
		}
		scopes := service.ParseSensitiveWordDetailJSON(item.SensitiveWords)
		words := service.SensitiveWordListFromScopes(scopes)
		// 命中明细不可用时**不猜测**：没有具体词就无法精确替换，
		// 这时宁可把三段文本整段遮挡，也不能把原文原样下发。
		item.Description = maskOrBlank(item.Description, words)
		item.OldAnswer = maskOrBlank(item.OldAnswer, words)
		item.NewAnswer = maskOrBlank(item.NewAnswer, words)
		// Project 是第四条泄露通道，且很容易被漏掉：
		// 它的 search 分支来自 billing_records.question_text（**数据库里的题目原文**，
		// 不在上面三列之内），拼成 "搜索答案，题目：<题目原文>"。
		// 只遮 description/oldAnswer/newAnswer 而不遮 Project，等于题目原文照常可读。
		item.Project = maskOrBlank(item.Project, words)
		// 命中词本身也是敏感内容：徽章不该成为「把敏感词读给所有人听」的通道。
		// 长度保留（＊＊＊），前端仍能显示「命中了几组、每组几个字」。
		item.SensitiveWords = service.MaskSensitiveWordDetailForDisplay(scopes)
		item.SensitiveMasked = true
	}
}

// maskOrBlank 优先按命中词精确替换；没有命中词时整段遮挡。
//
// 空字符串保持为空（没有内容可遮挡，前端显示 '-'）。
func maskOrBlank(value string, words []string) string {
	if strings.TrimSpace(value) == "" {
		return value
	}
	if len(words) == 0 {
		return service.BuildSensitiveMaskedContent(value).Masked
	}
	return service.MaskSensitiveWordsInJSON(value, words)
}

type logBillingKey struct {
	userID    int32
	requestID string
}

// logListItemsWithBillingIDs 一次性把整页日志与账单关联起来。
//
// 性能契约：一页只查一次 billing_records，绝不逐行查。
// 返回的 billingMeta 供「项目」列派生使用，来自**同一次**查询（只多读四列），
// 因此「项目」列不增加任何查询次数。
//
// 敏感词字段与账单关联彼此独立：先挂标记，再按 requestId 关联账单。
// 这样「本页没有任何 requestId」时也不会漏掉打标展示。
func logListItemsWithBillingIDs(db *gorm.DB, currentUser *entity.User, logs []*entity.Log) ([]logListItem, map[int32]logBillingProjectMeta, error) {
	items := make([]logListItem, len(logs))
	billingMeta := make(map[int32]logBillingProjectMeta)
	keys := make([]logBillingKey, len(logs))
	userIDs := make([]int32, 0, len(logs))
	requestIDs := make([]string, 0, len(logs))
	seenUsers := make(map[int32]struct{}, len(logs))
	seenRequests := make(map[string]struct{}, len(logs))
	for i, entry := range logs {
		items[i] = logListItem{Log: entry, BillingIDs: []int32{}}
		if entry == nil || entry.UserID <= 0 {
			continue
		}
		requestID := logBillingRequestID(entry)
		if requestID == "" {
			continue
		}
		keys[i] = logBillingKey{userID: entry.UserID, requestID: requestID}
		if _, exists := seenUsers[entry.UserID]; !exists {
			seenUsers[entry.UserID] = struct{}{}
			userIDs = append(userIDs, entry.UserID)
		}
		if _, exists := seenRequests[requestID]; !exists {
			seenRequests[requestID] = struct{}{}
			requestIDs = append(requestIDs, requestID)
		}
	}
	attachSensitiveWordFields(db, logs, items)
	if len(requestIDs) == 0 {
		return items, billingMeta, nil
	}

	var bills []struct {
		ID           int32
		UserID       int32
		RequestID    string
		Type         string
		QuestionText string
		Remark       string
	}
	query := db.Session(&gorm.Session{NewDB: true}).Model(&entity.BillingRecord{}).
		Select("id, user_id, request_id, type, question_text, remark").
		Where("user_id IN ? AND request_id IN ?", userIDs, requestIDs)
	if !isAdminUser(currentUser) {
		query = query.Where("user_id = ? AND hidden_from_statement = ?", currentUser.ID, false)
	}
	if err := query.Order("id ASC").Find(&bills).Error; err != nil {
		return nil, nil, err
	}

	billingIDs := make(map[logBillingKey][]int32, len(bills))
	for _, bill := range bills {
		key := logBillingKey{userID: bill.UserID, requestID: bill.RequestID}
		billingIDs[key] = append(billingIDs[key], bill.ID)
		billingMeta[bill.ID] = logBillingProjectMeta{
			Type:         bill.Type,
			QuestionText: bill.QuestionText,
			Remark:       bill.Remark,
		}
	}
	for i, key := range keys {
		if ids := billingIDs[key]; len(ids) > 0 {
			items[i].BillingIDs = ids
		}
	}
	return items, billingMeta, nil
}

// attachSensitiveWordFields 一次批量查询把敏感词标记挂到本页的日志行上。
//
// 性能契约：**一次 `WHERE id IN (...)`**，不按行查库；
// 行数上限就是分页上限（100），内存与「本页行数」同量级。
//
// 失败静默：敏感词标记是展示增强，查不到就当作「未检测」，
// 绝不能让日志列表本身报错（列表的首要用途是排障）。
func attachSensitiveWordFields(db *gorm.DB, logs []*entity.Log, items []logListItem) {
	if db == nil || len(logs) == 0 {
		return
	}
	ids := make([]int32, 0, len(logs))
	indexByID := make(map[int32]int, len(logs))
	for i, entry := range logs {
		if entry == nil || entry.ID <= 0 {
			continue
		}
		if _, exists := indexByID[entry.ID]; exists {
			continue
		}
		indexByID[entry.ID] = i
		ids = append(ids, entry.ID)
	}
	if len(ids) == 0 {
		return
	}
	var rows []entity.LogSensitive
	if err := db.Session(&gorm.Session{NewDB: true}).
		Where("id IN ?", ids).
		Find(&rows).Error; err != nil {
		return
	}
	for i := range rows {
		row := rows[i]
		index, exists := indexByID[row.LogID]
		if !exists {
			continue
		}
		// 只给「真的检测过」的行填标记：checked_at 为空 = 从未检测，
		// 此时一个字段都不下发，前端据此显示「未检测」而不是「通过」。
		if row.CheckedAt == nil {
			continue
		}
		flag := row.Flag
		items[index].SensitiveFlag = &flag
		items[index].SensitiveWords = row.Words
		items[index].SensitiveCheckedAt = row.CheckedAt
		items[index].SensitiveCheckError = row.CheckError
	}
}

func logRequestID(description string) string {
	for _, field := range strings.Fields(description) {
		if requestID, ok := strings.CutPrefix(field, "requestId="); ok {
			return requestID
		}
	}
	return ""
}

func logBillingRequestID(entry *entity.Log) string {
	if requestID := logRequestID(entry.Description); requestID != "" {
		return requestID
	}
	for _, raw := range []string{entry.NewAnswer, entry.OldAnswer} {
		var snapshot struct {
			RequestID string `json:"requestId"`
			OrderNo   string `json:"orderNo"`
		}
		if json.Unmarshal([]byte(raw), &snapshot) == nil {
			if requestID := strings.TrimSpace(snapshot.RequestID); requestID != "" {
				return requestID
			}
			if entry.Module == "recharge" && strings.TrimSpace(snapshot.OrderNo) != "" {
				return strings.TrimSpace(snapshot.OrderNo)
			}
		}
	}
	if entry.Module == "recharge" {
		return strings.TrimSpace(entry.CorrelationID)
	}
	return ""
}

// buildLogListQuery 组装日志查询条件：先按权限收窄，再叠加筛选。
// 抽成独立函数便于单测覆盖关键词转义与筛选组合。
func buildLogListQuery(query *gorm.DB, currentUser *entity.User, module string, actionValue string, keyword string) *gorm.DB {
	return buildLogListQueryWithFilter(query, currentUser, logListFilter{Module: module, Action: actionValue, Keyword: keyword})
}

type logListFilter struct {
	Module      string
	Action      string
	Keyword     string
	ClientIP    string
	RequestID   string
	UserID      int32
	QID         int32
	CreatedFrom *time.Time
	CreatedTo   *time.Time
}

func buildLogListQueryWithFilter(query *gorm.DB, currentUser *entity.User, filter logListFilter) *gorm.DB {
	if !isAdminUser(currentUser) {
		query = query.Where("user_id = ?", currentUser.ID)
	}
	if strings.TrimSpace(filter.Module) != "" {
		query = query.Where("module = ?", filter.Module)
	}
	if filter.Action != "" {
		if action, parseErr := strconv.Atoi(filter.Action); parseErr == nil {
			query = query.Where("action = ?", action)
		}
	}
	if filter.UserID > 0 {
		query = query.Where("user_id = ?", filter.UserID)
	}
	if filter.QID > 0 {
		query = query.Where("qid = ?", filter.QID)
	}
	if filter.ClientIP != "" {
		query = query.Where("client_ip = ?", filter.ClientIP)
	}
	if reqID := strings.TrimSpace(filter.RequestID); reqID != "" {
		instrCond, instrArgs := util.BuildInstrConditionForDB(query, reqID,
			"COALESCE(description, '')",
			"COALESCE(new_answer, '')",
			"COALESCE(old_answer, '')",
		)
		if instrCond != "" {
			args := append([]any{reqID}, instrArgs...)
			query = query.Where("(correlation_id = ? OR ("+instrCond+"))", args...)
		} else {
			query = query.Where("correlation_id = ?", reqID)
		}
	}
	if filter.CreatedFrom != nil {
		query = query.Where("create_time >= ?", filter.CreatedFrom)
	}
	if filter.CreatedTo != nil {
		query = query.Where("create_time < ?", filter.CreatedTo)
	}

	// 关键词按「纯子串」匹配（不使用 LIKE 通配符），按数据库方言输出 INSTR / STRPOS。
	condition, args := util.BuildInstrConditionForDB(query, filter.Keyword,
		"COALESCE(description, '')",
		"COALESCE(username, '')",
		"COALESCE(client_ip, '')",
		"COALESCE(module, '')",
	)
	if condition == "" {
		return query
	}
	return query.Where(condition, args...)
}

func resolveLogUsernames(logs []*entity.Log) {
	userIDs := make([]int32, 0, len(logs))
	seen := make(map[int32]struct{}, len(logs))
	for _, entry := range logs {
		if entry == nil || entry.UserID <= 0 || strings.TrimSpace(entry.Username) != "" {
			continue
		}
		if _, exists := seen[entry.UserID]; exists {
			continue
		}
		seen[entry.UserID] = struct{}{}
		userIDs = append(userIDs, entry.UserID)
	}
	if len(userIDs) == 0 {
		return
	}

	var users []entity.User
	if err := withDatabasePriority(dao.User.UnderlyingDB(), context.Background(), dbqueue.PriorityLow).Where("id IN ?", userIDs).Find(&users).Error; err != nil {
		return
	}
	usernameByID := make(map[int32]string, len(users))
	for _, user := range users {
		usernameByID[user.ID] = strings.TrimSpace(user.Username)
	}
	for _, entry := range logs {
		if entry == nil || strings.TrimSpace(entry.Username) != "" {
			continue
		}
		if username := usernameByID[entry.UserID]; username != "" {
			entry.Username = username
		}
	}
}
