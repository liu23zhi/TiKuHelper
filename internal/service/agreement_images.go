package service

import (
	"strings"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

// 2026-12-28 修订：三种答题端补充题图和按需截图告知，内置版本仍固定为 v1.0。
// 2026-12-31 修订：三种答题端补充白名单脚本错误类型与仅限本客户端自身脚本的脱敏调用帧告知，内置版本仍固定为 v1.0。
// 2027-01-01 修订：浏览器扩展补充撤回后仍可使用本地题库设置管理服务地址与本地访问令牌的说明，内置版本仍固定为 v1.0。
// 2027-01-02 修订：Windows 考试模式补充启动首步检测并上报 CH552 辅助设备芯片唯一标识（aux_device_sn）以关联脚本使用记录与账号的告知，内置版本仍固定为 v1.0。
const imageAgreementSection = `六、题目图片采集与智能答题
使用搜题时，客户端会读取当前题目的题干、选项、公式和图表，利用浏览器当前的访问条件读取相关图片。客户端会将可用的原始图片地址（可能含临时访问参数）、图片内容的 Base64 编码及题目文字一并发送到您配置的题库服务。Base64 是编码方式，不提供加密。题库服务可以在图片缺失或损坏时按地址补充下载。

首次普通搜题不采集或上传整题区域截图。使用 AI 兜底，或首次搜题明确无答案后再次补答时，客户端可能额外生成当前题目区域的截图，与各张图片共同提交，帮助识别排版、公式和选项对应关系。客户端优先在本地渲染题目区域。在您另行授予浏览器截图权限且当前页面位于前台时，客户端还可能在本机内存中临时读取活动标签页的可见画面，裁剪后只提交题目区域，不上传完整标签页。请勿在题目区域放置个人信息或不宜分享的内容。

题库服务可能按配置将题目文字、图片地址、单张图片和题目截图交由 AI 模型或文字识别服务提供方处理，用于识别题目和生成答案。第三方的数据处理和保留规则以接入服务的政策为准。受网页结构、权限、网络或图片格式限制，部分图片可能无法获取。系统仍可能用现有材料继续搜题、执行 AI 兜底或自动重试。每次实际执行的模型调用和相关付费服务都可能产生费用，即使最终没有获得有效答案。

搜题业务与诊断日志分开处理。题库服务可能在业务记录或题库中保存题目文字、图片地址、图片摘要和答案，用于检索、复用和核对。客户端可在本次答题期间临时复用已采集图片。原始图片与截图不写入常规搜题日志、诊断日志、账单或持久化答题缓存。`

const legacyDiagnosticExclusionClause = "诊断日志不包含密码、密钥、设备凭据、访问令牌、Cookie、验证码、姓名、联系方式、原始 IP、URL 或浏览历史、页面内容、表单、题目或答案、截图、自由文本或堆栈。"
const stackDiagnosticDisclosureClause = "发生脚本运行错误时，诊断日志可额外记录白名单错误类型（如 SyntaxError、TypeError、ReferenceError、RangeError 等固定枚举）以及仅限本客户端自身脚本的脱敏调用帧（仅含脚本名、函数名、行号和列号，自动剥离域名、路径、查询参数、页面第三方脚本帧及原始异常消息文本）。\n\n诊断日志不包含密码、密钥、设备凭据、访问令牌、Cookie、验证码、姓名、联系方式、原始 IP、完整 URL 或浏览历史、页面内容、表单、题目或答案、截图、第三方脚本堆栈或原始异常消息文本。"
const legacyExtensionWithdrawalSettingsClause = "撤回后题库配置、题库状态和答题设置将暂时锁定。"
const extensionWithdrawalLocalSettingsClause = "撤回后题库状态和答题设置将暂时锁定；本地题库设置仍可管理服务地址与本地访问令牌，相关修改仅存于本机，不会自动联网。"
const examAuxDeviceDisclosurePrefix = "发生脚本运行错误时，诊断日志可额外记录"
const examAuxDeviceDisclosureClause = "若启动时检测到已接入配套的 CH552 辅助设备，客户端会在启动首步记录该设备的 8 位十六进制芯片唯一标识（aux_device_sn），并在脚本激活及诊断日志上报时一并提交，用于与本次脚本运行记录及账号关联核对。\n\n发生脚本运行错误时，诊断日志可额外记录"

// imageV1AgreementTemplate preserves the 2026-12-28 built-in v1.0 image-only
// bodies so previously published releases keep their exact image rights without
// inheriting the newer sanitized error-type / own-script stack disclosure.
func imageV1AgreementTemplate(scope string) entity.AgreementContent {
	c := baseAgreementTemplate(scope)
	var details string
	switch scope {
	case ClientKindExtension:
		details = "关闭学习工具可以停止使用答题功能。撤回设备同意后，扩展停止新的题图采集、截图和上传。"
	case AgreementNativeBrowser:
		details = "宿主启动的多个浏览器按各自题目采集图片，共用的加密题目缓存只保留答题结果和匹配所需的信息。撤回本机同意后，各浏览器停止新的题图采集、截图和上传。"
	case ClientKindExamClient:
		details = "创建者须在交付脚本前向实际使用者说明以上采集范围、接收方和费用，包括静默启动时可能自动发生的图片处理。每条脚本须单独签收当前版本。停止运行或撤销脚本授权后停止新的采集和上传。"
	default:
		return c
	}
	c.Body = strings.Replace(c.Body, "六、联系和反馈", imageAgreementSection+"\n\n"+details+"\n\n七、联系和反馈", 1)
	return c
}

// stackV1AgreementTemplate preserves the 2026-12-31 built-in v1.0 bodies
// (including sanitized own-script stack frame disclosure) so existing
// browser-extension publications keep their exact digest and rights untouched.
func stackV1AgreementTemplate(scope string) entity.AgreementContent {
	c := imageV1AgreementTemplate(scope)
	switch scope {
	case ClientKindExtension, AgreementNativeBrowser, ClientKindExamClient:
		c.Body = strings.Replace(c.Body, legacyDiagnosticExclusionClause, stackDiagnosticDisclosureClause, 1)
	}
	return c
}

// AgreementTemplate supplies new installations and the admin draft editor.
// A site with a publication already in force keeps its immutable release.
func AgreementTemplate(scope string) entity.AgreementContent {
	c := stackV1AgreementTemplate(scope)
	if scope == ClientKindExtension {
		c.Body = strings.Replace(c.Body, legacyExtensionWithdrawalSettingsClause, extensionWithdrawalLocalSettingsClause, 1)
	}
	if scope == ClientKindExamClient {
		c.Body = strings.Replace(c.Body, examAuxDeviceDisclosurePrefix, examAuxDeviceDisclosureClause, 1)
	}
	return c
}

func currentVerifiedClientRelease(db *gorm.DB, mode string, userID int32, device string, scriptID int32, allowImageV1 bool) (entity.AgreementRelease, bool) {
	if db == nil || userID <= 0 || scriptID < 0 {
		return entity.AgreementRelease{}, false
	}
	if scriptID > 0 {
		if mode != "" && mode != ClientKindExamClient {
			return entity.AgreementRelease{}, false
		}
		mode = ClientKindExamClient
	} else {
		if mode == "" {
			var err error
			mode, err = RecordedClientScope(db, userID, device)
			if err != nil {
				return entity.AgreementRelease{}, false
			}
		}
		if mode != ClientKindExtension && mode != AgreementNativeBrowser {
			return entity.AgreementRelease{}, false
		}
	}
	db = db.Session(&gorm.Session{NewDB: true})
	release, err := (AgreementStore{DB: db, Scope: mode}).Current()
	if err != nil || release.Scope != mode || release.ID <= 0 || release.Version != ApprovedDiagnosticAgreementVersion ||
		release.Summary != approvedDiagnosticAgreementSummary {
		return entity.AgreementRelease{}, false
	}
	matchesCurrent := release.Body == AgreementTemplate(mode).Body ||
		((mode == ClientKindExtension || mode == ClientKindExamClient) && release.Body == stackV1AgreementTemplate(mode).Body)
	matchesImageV1 := allowImageV1 && release.Body == imageV1AgreementTemplate(mode).Body
	if !matchesCurrent && !matchesImageV1 {
		return entity.AgreementRelease{}, false
	}
	if scriptID == 0 {
		ok, err := clientAgreementAcceptedAt(db, mode, userID, device, release.ID)
		return release, err == nil && ok
	}
	var count int64
	err = db.Model(&entity.UserScript{}).
		Where("id = ? AND user_id = ? AND enabled = ? AND deleted_at IS NULL AND agreement_release_id = ?", scriptID, userID, true, release.ID).
		Where("EXISTS (SELECT 1 FROM agreement_heads WHERE id = ? AND client_scope = ? AND release_id = ?)", AgreementHeadID(mode), mode, release.ID).
		Count(&count).Error
	return release, err == nil && count == 1
}

// ImageAgreementCurrent is an additional check after normal device/lease
// authentication. Only the verified actor, never a script ID from the payload,
// can select the acceptance. Legacy, stale or unpublished agreements fail closed.
func ImageAgreementCurrent(db *gorm.DB, mode string, userID int32, device string, scriptID int32) bool {
	_, ok := currentVerifiedClientRelease(db, mode, userID, device, scriptID, true)
	return ok
}

// CurrentImageAgreementHash returns the exact published content hash for a
// verified image-capable client release (either current or preserved Gen-2 v1.0).
func CurrentImageAgreementHash(db *gorm.DB, mode string, userID int32, device string, scriptID int32) string {
	release, ok := currentVerifiedClientRelease(db, mode, userID, device, scriptID, true)
	if !ok {
		return ""
	}
	return AgreementContentHash(release.Body)
}

// StackDiagnosticAgreementCurrent verifies that the actor has signed the exact
// current v1.0 release disclosing sanitized JS error types and own-script stack
// frames. Earlier v1.0 releases (including image-only v1.0) fail closed.
func StackDiagnosticAgreementCurrent(db *gorm.DB, mode string, userID int32, device string, scriptID int32) bool {
	_, ok := currentVerifiedClientRelease(db, mode, userID, device, scriptID, false)
	return ok
}

// AuxDeviceDiagnosticAgreementCurrent verifies that the exam script has signed
// the exact current v1.0 exam release disclosing CH552 aux_device_sn reporting.
// Preserved older v1.0 releases (base, image-only, stack-v1) fail closed.
func AuxDeviceDiagnosticAgreementCurrent(db *gorm.DB, userID int32, scriptID int32) bool {
	if scriptID <= 0 {
		return false
	}
	release, ok := currentVerifiedClientRelease(db, ClientKindExamClient, userID, "", scriptID, false)
	if !ok {
		return false
	}
	return release.Body == AgreementTemplate(ClientKindExamClient).Body &&
		AgreementContentHash(release.Body) == ExamAgreementHash
}
