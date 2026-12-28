package service

import (
	"strings"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

const ImageAgreementVersion = "v1.2"

const imageAgreementSection = `六、题目图片采集与智能答题
使用搜题时，客户端会读取当前题目的题干、选项、公式和图表，利用浏览器当前的访问条件读取相关图片。客户端会将可用的原始图片地址（可能含临时访问参数）、图片内容的 Base64 编码及题目文字一并发送到您配置的题库服务。Base64 是编码方式，不提供加密。题库服务可以在图片缺失或损坏时按地址补充下载。

首次普通搜题不采集或上传整题区域截图。使用 AI 兜底，或首次搜题明确无答案后再次补答时，客户端可能额外生成当前题目区域的截图，与各张图片共同提交，帮助识别排版、公式和选项对应关系。客户端优先在本地渲染题目区域。在您另行授予浏览器截图权限且当前页面位于前台时，客户端还可能在本机内存中临时读取活动标签页的可见画面，裁剪后只提交题目区域，不上传完整标签页。请勿在题目区域放置个人信息或不宜分享的内容。

题库服务可能按配置将题目文字、图片地址、单张图片和题目截图交由 AI 模型或文字识别服务提供方处理，用于识别题目和生成答案。第三方的数据处理和保留规则以接入服务的政策为准。受网页结构、权限、网络或图片格式限制，部分图片可能无法获取。系统仍可能用现有材料继续搜题、执行 AI 兜底或自动重试。每次实际执行的模型调用和相关付费服务都可能产生费用，即使最终没有获得有效答案。

搜题业务与诊断日志分开处理。题库服务可能在业务记录或题库中保存题目文字、图片地址、图片摘要和答案，用于检索、复用和核对。客户端可在本次答题期间临时复用已采集图片。原始图片与截图不写入常规搜题日志、诊断日志、账单或持久化答题缓存。`

// AgreementTemplate supplies new installations and the admin draft editor.
// A site with a publication already in force keeps its immutable release.
func AgreementTemplate(scope string) entity.AgreementContent {
	c := agreementV1Template(scope)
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
	c.Version = ImageAgreementVersion
	c.Body = strings.Replace(c.Body, "版本 v1.0\n", "版本 "+c.Version+"\n", 1)
	c.Body = strings.Replace(c.Body, "六、联系和反馈", imageAgreementSection+"\n\n"+details+"\n\n七、联系和反馈", 1)
	return c
}

// ImageAgreementCurrent is an additional check after normal device/lease
// authentication. Only the verified actor, never a script ID from the payload,
// can select the acceptance. Legacy, stale or unpublished agreements fail closed.
func ImageAgreementCurrent(db *gorm.DB, mode string, userID int32, device string, scriptID int32) bool {
	if db == nil || userID <= 0 || scriptID < 0 {
		return false
	}
	if scriptID > 0 {
		if mode != "" && mode != ClientKindExamClient {
			return false
		}
		mode = ClientKindExamClient
	} else {
		if mode == "" {
			var err error
			mode, err = RecordedClientScope(db, userID, device)
			if err != nil {
				return false
			}
		}
		if mode != ClientKindExtension && mode != AgreementNativeBrowser {
			return false
		}
	}
	db = db.Session(&gorm.Session{NewDB: true})
	release, err := (AgreementStore{DB: db, Scope: mode}).Current()
	if err != nil || release.Scope != mode || release.ID <= 0 || release.Version != ImageAgreementVersion ||
		release.Summary != approvedDiagnosticAgreementSummary || release.Body != AgreementTemplate(mode).Body {
		return false
	}
	if scriptID == 0 {
		ok, err := clientAgreementAcceptedAt(db, mode, userID, device, release.ID)
		return err == nil && ok
	}
	var count int64
	err = db.Model(&entity.UserScript{}).
		Where("id = ? AND user_id = ? AND enabled = ? AND deleted_at IS NULL AND agreement_release_id = ?", scriptID, userID, true, release.ID).
		Where("EXISTS (SELECT 1 FROM agreement_heads WHERE id = ? AND client_scope = ? AND release_id = ?)", AgreementHeadID(mode), mode, release.ID).
		Count(&count).Error
	return err == nil && count == 1
}
