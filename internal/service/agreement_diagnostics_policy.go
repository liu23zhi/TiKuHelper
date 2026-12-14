package service

import "github.com/itihey/tikuAdapter/internal/entity"

const (
	ApprovedDiagnosticAgreementVersion = "v1.3-extension"
	approvedDiagnosticAgreementSummary = "用户协议与必要运行日志告知"
	approvedDiagnosticAgreementHash    = "2fea41dd85cd09aa84eb89a163a13c48b37eade993ecff7bcedfb11379fcdf94"

	// Previous defaults stay bound to their exact published bodies.
	legacyRetentionVersion  = "v1.2-retention"
	legacyRetentionHash     = "5375c27baf3a133e59e9f00e2b636dfb4474d8e258106fb1e67f3db7c2e26567"
	legacyDiagnosticVersion = "v1.0"
	legacyDiagnosticHash    = "bf373d707b4ed613a435174bcb5839029380e932aa19d367835bb66509124eed"
)

// This exact body is also pinned by the native exam consent reader.
const approvedDiagnosticAgreementBody = `用户协议与必要运行日志告知

版本：v1.3-extension
生效时间：以 TiKuHelper 的正式发布记录为准。

一、确认和更新
请完整阅读后主动确认。关闭页面、拒绝、离线缓存或旧版本的同意不是本版本同意。需要本协议的功能仅在服务器确认当前设备已同意后开放。日志用途、字段、接收方或保留规则有实质变化时，需要发布新版本并重新取得同意。

普通浏览器扩展和多浏览器客户端需要先签收当前协议。撤回同意后，搜题、查询服务器状态和诊断回传等联网功能都会停止。普通浏览器扩展不再自动连接题库服务器。您仍可主动进入协议页面，联网读取当前协议并重新签收。创建考试模式脚本指令时需单独签收，服务端记录创建账号、签收版本和时间。签收脚本不代替使用者对诊断回传的选择。

二、诊断日志的用途和您的选择
仅为排查故障、版本兼容和服务稳定性问题收集必要的运行事件，不用于营销、模型训练、行为画像或计费判定。未同意、授权失效或服务端关闭回传时，客户端不会上传新日志。网络错误不视为已接收。

普通浏览器扩展在您签收当前协议后，按服务端策略自动开启必要的诊断日志回传。该功能不能单独关闭。如需停止回传，您可以撤回协议同意，同时停用扩展的联网功能。

普通多浏览器客户端和考试模式仍可单独选择是否回传诊断日志。关闭诊断回传后，客户端不再上传新日志。

三、扩展学习工具的开关状态
关闭普通浏览器扩展的学习工具不会撤回协议同意。您仍可查看用户协议，必要的诊断回传也不会因此关闭。为便于核对开关状态，在您签收本版本、访问令牌有效且管理员允许回传时，扩展会向第一方 TiKuHelper 单独上报已登记的扩展设备 ID、学习工具的开启或关闭状态，并标明本次上报是状态快照还是开关变更。撤回同意后停止上报。

开关状态与诊断日志分开保存。服务端用扩展设备 ID 的摘要去重，每台设备只保留最近一次上报的开关状态、服务端接收时间和当前账号关联。设备解绑后退出当前开关状态统计，个人画像不再显示该设备的状态。重新绑定后以新的上报为准。经授权的管理员可在单个用户的画像页面查看关联设备中最近一次上报的状态和接收时间。这不代表实时状态。系统不保存逐次开关明细，不统计个人切换次数。

经授权的管理员还可在总体用户画像中查看按设备去重的开关状态分布，以及近 30 个北京时间自然日和全部历史中各小时段主动开启的设备数。系统按服务端接收时间归入 0 至 23 时的对应时段。同一设备在同一小时段只计算一次，首次上报的状态快照不计入主动开启设备数。为统计近 30 天的分布，系统按设备和小时段记录最近一次主动开启的日期，超过统计期后清除具体日期。为保证全部历史统计不重复计数，系统长期保留设备 ID 摘要与开启过的小时段的对应关系，设备解绑后也保留。此项历史统计不保存账号、具体开启时间或次数。

四、诊断日志字段
客户端诊断日志只记录运行模式（mode）、客户端版本（version）、运行标识（device_id、launch_id；适用的原生浏览器另有 browser_id）、事件发生时间（time）、级别（level）、固定枚举事件（event），必要时仅附加有范围限制的耗时（duration_ms）或计数（count）。浏览器构建中的事件包括就绪、设置保存、同步成功或失败、网络超时或离线、运行错误。固定事件码不含业务正文。服务端从真实认证补充内部 user_id、接收时间 received_at 和入库序号 seq；运行标识可与账号关联，并非完全匿名。传输只使用防止重复接收所需的技术标识，不作为业务诊断内容展示。

诊断日志不包含密码、API Key、设备凭据、访问令牌、Cookie、验证码、姓名、联系方式、原始 IP、URL 或浏览历史、页面内容、表单、题目或答案、截图、自由文本或堆栈；不额外记录协议版本、请求 ID、客户端实例、HTTP 或业务状态码、重试次数。协议同意记录和管理员审计与诊断日志分开保存，不适用此处的诊断留存约定。

五、诊断日志的接收方和保存
上传只发往第一方 TiKuHelper，仅经认证并获授权负责排障的管理员可按需查看，不向第三方或其他平台发送。管理员可以分别设置诊断日志的保留天数和总容量。默认按服务端接收时间保留 7 天，总容量为 10 GB。任一非零上限达到时，优先清理最早收到的记录。天数为 0 时不按时间清理，容量为 0 时不按容量清理。两项均为 0 时，日志可能无限期保留。客户端本地待传队列如有启用，最多保留 24 小时；到期清理，不无限重试或占用空间。

六、联系和反馈
登录后可在 TiKuHelper 的工单反馈中报告故障、隐私疑问或误采集。拒绝本协议、无法登录时，可在本服务网站无需登录的 /agreement-support 页查看管理员设置的公开支持联系方式。公开联系方式是您主动联系支持方的入口，不是自动日志接收方。请勿发送密码、验证码或访问凭据。`

// ApprovedDiagnosticAgreementTemplate is shared by initialization and the admin editor.
func ApprovedDiagnosticAgreementTemplate() entity.AgreementContent {
	return entity.AgreementContent{
		Version: ApprovedDiagnosticAgreementVersion,
		Summary: approvedDiagnosticAgreementSummary,
		Body:    approvedDiagnosticAgreementBody,
	}
}

func isLegacyDiagnosticReceipt(version, hash string) bool {
	return version == legacyDiagnosticVersion && hash == legacyDiagnosticHash ||
		version == legacyRetentionVersion && hash == legacyRetentionHash
}

// Only exact, untouched historical defaults qualify for one-time seed replacement.
func IsLegacyDefaultAgreement(content entity.AgreementContent) bool {
	return content.Summary == approvedDiagnosticAgreementSummary &&
		isLegacyDiagnosticReceipt(content.Version, AgreementContentHash(content.Body))
}

func IsApprovedDiagnosticAgreement(version, contentHash string) bool {
	return version == ApprovedDiagnosticAgreementVersion && contentHash == approvedDiagnosticAgreementHash
}

// Status reporting requires a separate exact notice and consent.
const (
	approvedDiagnosticStatusAgreementVersion = "v1.1"
	approvedDiagnosticStatusAgreementHash    = "e9c967cd8432aa719b6f3055548dbd7ec16055b54180ce7198813ba98dfd35d9"
)

func isDiagnosticStatusAgreement(version, contentHash string) bool {
	return version == approvedDiagnosticStatusAgreementVersion && contentHash == approvedDiagnosticStatusAgreementHash
}

func isDiagnosticReceiptAgreement(version, contentHash string) bool {
	return IsApprovedDiagnosticAgreement(version, contentHash) || isDiagnosticStatusAgreement(version, contentHash) ||
		isLegacyDiagnosticReceipt(version, contentHash)
}

func isReservedDiagnosticAgreementVersion(version string) bool {
	return version == ApprovedDiagnosticAgreementVersion || version == approvedDiagnosticStatusAgreementVersion ||
		version == legacyRetentionVersion || version == legacyDiagnosticVersion
}

// Historical v1.0 grants were keyed by version and digest only. Newer notices
// also require the reviewed summary, including after a default changes.
func diagnosticSummaryMatches(release entity.AgreementRelease) bool {
	return release.Version == legacyDiagnosticVersion || release.Summary == approvedDiagnosticAgreementSummary
}
