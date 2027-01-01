package service

import "github.com/itihey/tikuAdapter/internal/entity"

const (
	// 硬规则：所有内置默认协议永久使用 v1.0。修订说明只写在源码注释中。
	ApprovedDiagnosticAgreementVersion = "v1.0"
	approvedDiagnosticAgreementSummary = "用户协议与必要运行日志告知"
	approvedDiagnosticAgreementHash    = "3f4434fa3d06ba0dc285ed3ad9cafa27b4046440c4e11a788f57de9eac643ca0"

	// Previous defaults stay bound to their exact published bodies.
	legacyExtensionVersion = "v1.3-extension"
	legacyExtensionHash    = "2fea41dd85cd09aa84eb89a163a13c48b37eade993ecff7bcedfb11379fcdf94"
	legacyRetentionVersion = "v1.2-retention"
	legacyRetentionHash    = "5375c27baf3a133e59e9f00e2b636dfb4474d8e258106fb1e67f3db7c2e26567"
	// The former branded notice also required Windows receipts. A signature
	// still belongs to exactly one publication and digest.
	legacyAutomaticWindowsHash = "30c6544c1425ede959e7ce6f5611990a67e7f2c83665e0b6f328d8c567caa305"
	// Earlier versions retained a separate Windows choice.
	legacyOptionalWindowsHash = "93a4c6d73427092e5b2f0154549bf40b70dfcae81f65a41128e3abdc9739b1c2"
	legacyDiagnosticHash      = "bf373d707b4ed613a435174bcb5839029380e932aa19d367835bb66509124eed"
)

// The Windows host pins this digest for mandatory device and script receipts.
const approvedDiagnosticAgreementBody = `用户协议与必要运行日志告知

版本：v1.0
生效时间：以题库服务的正式发布记录为准。

一、确认和更新
请完整阅读后主动确认。关闭页面、拒绝或离线缓存均不视为同意。日志用途、字段、接收方或保留规则有实质变化时，需要发布新版本并重新取得同意。此前签收其他正文的用户和脚本仍按原告知及原有选择执行。即使版本号相同，也不会自动补签本协议或扩大回传权限。

普通浏览器扩展和 Windows 多浏览器客户端需要先在当前设备签收协议。Windows 多浏览器客户端按设备 ID 签收，阅读和签收设备协议无须访问令牌。撤回同意后，搜题、查询服务器状态和诊断回传等联网功能都会停止。普通浏览器扩展不再自动连接题库服务器，题库配置、题库状态和答题设置将暂时停用。您仍可主动进入协议页面，联网读取当前协议并重新签收。

新建考试模式脚本指令时，创建者须单独签收当前协议，并在交付脚本前告知实际使用者本协议中的诊断日志回传规则。服务端记录创建账号、签收版本、正文摘要和时间。

二、必要诊断日志的用途和回传条件
仅为排查故障、版本兼容和服务稳定性问题收集必要的运行事件，不用于营销、模型训练、行为画像或计费判定。未同意、授权失效或服务端关闭回传时，客户端不会上传新日志。网络错误不视为已接收。

普通浏览器扩展和 Windows 多浏览器客户端在您签收当前设备协议后，按服务端策略自动开启必要的诊断日志回传。该功能不能单独关闭。未签收或撤回同意后，不回传诊断日志。设备签收不代替业务访问或上传所需的有效凭据。Windows 客户端仅通过 HTTPS 上传诊断日志。

使用按本协议签收的脚本启动考试模式时，包括静默启动，客户端会按管理员策略自动向第一方题库服务回传必要的诊断日志，不采集题目、答案或页面内容。实际使用者无须另行签收或手动发送，考试模式没有独立的回传开关。只有创建脚本时对当前协议正文的签收有效，且运行凭据和租约均有效并与该脚本匹配时，才会回传。停用或撤销脚本使授权失效后，回传随即停止。

三、扩展学习工具的开关状态
关闭普通浏览器扩展的学习工具不会撤回协议同意。您仍可查看用户协议，必要的诊断回传也不会因此关闭。为便于核对开关状态，在您签收本版本、访问令牌有效且管理员允许回传时，扩展会向第一方题库服务单独上报已登记的扩展设备 ID、学习工具的开启或关闭状态，并标明本次上报是状态快照还是开关变更。撤回同意后停止上报。

开关画像与诊断日志分开保存。当前状态只统计仍在绑定的扩展设备，按设备 ID 去重。每台设备只保留最近一次上报的状态、服务端接收时间及其与账号绑定记录和扩展安装的关联。经授权的管理员可在个人画像中查看当前绑定设备中最近一次上报的状态和接收时间，在总体画像中查看开启和关闭的设备数。上报状态不代表设备实时在线。系统不保存逐次开关明细，不统计个人切换次数。

总体画像还展示近 30 个自然日和全部历史中各小时段主动开启扩展的设备数。系统按服务端接收时间归入北京时间 0 至 23 时的小时段，状态快照不计入主动开启。从首次写入历史记录起，服务端就使用密钥，根据设备 ID 和小时段生成单向去重标识。同一设备在不同小时段的标识不同。历史表不保存原始设备 ID，也不保存与账号、绑定记录、扩展安装或当前状态的关联。

设备解绑时，系统删除开关画像中该设备与绑定记录和扩展安装的关联、最近上报状态及精确接收时间。该设备随即退出个人画像和当前状态统计。历史记录仅保留去重标识、小时段和近 30 个北京时间自然日内最近一次主动开启的日期。超出这 30 个自然日后清除具体日期，全部历史统计仅长期保留去重标识和小时段。同一设备重新绑定后，同一小时段内的重复开启仍只计一台，解绑前的状态不会恢复，以新上报为准。

上述删除和去重规则仅适用于扩展开关画像，不改变设备管理、独立协议签收回执或诊断日志的保存规则。单向去重标识用于减少数据关联，不能保证绝对匿名。

四、诊断日志字段
客户端诊断日志只记录运行模式（mode）、客户端版本（version）、运行标识（device_id、launch_id；适用的原生浏览器另有 browser_id）、事件发生时间（time）、级别（level）、固定枚举事件（event），必要时仅附加有范围限制的耗时（duration_ms）或计数（count）。浏览器构建中的事件包括就绪、设置保存、同步成功或失败、网络超时或离线、运行错误。固定事件码不含业务正文。服务端从真实认证补充内部 user_id、接收时间 received_at 和入库序号 seq；运行标识可与账号关联，并非完全匿名。传输只使用防止重复接收所需的技术标识，不作为业务诊断内容展示。

诊断日志不包含密码、API Key、设备凭据、访问令牌、Cookie、验证码、姓名、联系方式、原始 IP、URL 或浏览历史、页面内容、表单、题目或答案、截图、自由文本或堆栈；不额外记录协议版本、请求 ID、客户端实例、HTTP 或业务状态码、重试次数。协议同意记录和管理员审计与诊断日志分开保存，不适用此处的诊断留存约定。

五、诊断日志的接收方和保存
诊断日志只发送至您正在使用的第一方题库服务，仅经认证并获授权负责排障的管理员可按需查看，不向第三方或其他平台发送。管理员可以分别设置诊断日志的保留天数和总容量。默认按服务端接收时间保留 7 天，总容量为 10 GB。任一非零上限达到时，优先清理最早收到的记录。天数为 0 时不按时间清理，容量为 0 时不按容量清理。两项均为 0 时，日志可能无限期保留。客户端本地待传队列如有启用，最多保留 24 小时；到期清理，不无限重试或占用空间。

六、联系和反馈
登录后可在题库网站的「工单反馈」中报告故障、隐私疑问或误采集。拒绝本协议、无法登录时，可在本服务网站无需登录的 /agreement-support 页查看管理员设置的公开支持联系方式。公开联系方式是您主动联系支持方的入口，不是自动日志接收方。请勿发送密码、验证码或访问凭据。`

// ApprovedDiagnosticAgreementTemplate is shared by initialization and the admin editor.
func ApprovedDiagnosticAgreementTemplate() entity.AgreementContent {
	return entity.AgreementContent{
		Version: ApprovedDiagnosticAgreementVersion,
		Summary: approvedDiagnosticAgreementSummary,
		Body:    approvedDiagnosticAgreementBody,
	}
}

func isLegacyDiagnosticReceipt(version, hash string) bool {
	return version == ApprovedDiagnosticAgreementVersion && (hash == legacyDiagnosticHash || hash == legacyOptionalWindowsHash || hash == legacyAutomaticWindowsHash) ||
		version == legacyRetentionVersion && hash == legacyRetentionHash ||
		version == legacyExtensionVersion && hash == legacyExtensionHash
}

// Only exact, untouched historical defaults qualify for one-time seed replacement.
func IsLegacyDefaultAgreement(content entity.AgreementContent) bool {
	return content.Summary == approvedDiagnosticAgreementSummary &&
		isLegacyDiagnosticReceipt(content.Version, AgreementContentHash(content.Body))
}

func IsApprovedDiagnosticAgreement(version, contentHash string) bool {
	return version == ApprovedDiagnosticAgreementVersion && contentHash == approvedDiagnosticAgreementHash
}

func isAutomaticWindowsAgreement(version, hash string) bool {
	if version != ApprovedDiagnosticAgreementVersion {
		return false
	}
	switch hash {
	case NativeBrowserAgreementHash, ExamAgreementHash, examAgreementStackV1Hash,
		nativeBrowserAgreementImageV1Hash, ExamAgreementImageV1Hash,
		nativeBrowserAgreementV1Hash, examAgreementV1Hash,
		approvedDiagnosticAgreementHash, legacyAutomaticWindowsHash:
		return true
	}
	return false
}

// Only the extension and earlier common notices with an explicit switch
// disclosure authorize the separate device-profile report.
func isExtensionSwitchAgreement(version, hash string) bool {
	if version == legacyExtensionVersion {
		return hash == legacyExtensionHash
	}
	if version != ApprovedDiagnosticAgreementVersion {
		return false
	}
	switch hash {
	case ExtensionAgreementHash, extensionAgreementStackV1Hash, extensionAgreementImageV1Hash, extensionAgreementV1Hash,
		approvedDiagnosticAgreementHash, legacyAutomaticWindowsHash, legacyOptionalWindowsHash:
		return true
	}
	return false
}

// Only the exact current v1.0 bodies disclosing sanitized JS error types and
// own-script stack frames authorize stack-frame diagnostic collection.
func isStackDiagnosticAgreement(version, hash string) bool {
	if version != ApprovedDiagnosticAgreementVersion {
		return false
	}
	switch hash {
	case ExtensionAgreementHash, extensionAgreementStackV1Hash, NativeBrowserAgreementHash, ExamAgreementHash, examAgreementStackV1Hash:
		return true
	}
	return false
}

// Only the exact current v1.0 exam release disclosing CH552 aux_device_sn
// reporting authorizes persisting aux_device_sn in diagnostic run logs.
func isAuxDeviceDiagnosticAgreement(version, hash string) bool {
	return version == ApprovedDiagnosticAgreementVersion && hash == ExamAgreementHash
}

// Status reporting requires a separate exact notice and consent.
const (
	approvedDiagnosticStatusAgreementVersion = "v1.1"
	approvedDiagnosticStatusAgreementHash    = "e9c967cd8432aa719b6f3055548dbd7ec16055b54180ce7198813ba98dfd35d9"
)

func isDiagnosticStatusAgreement(version, contentHash string) bool {
	return version == approvedDiagnosticStatusAgreementVersion && contentHash == approvedDiagnosticStatusAgreementHash
}

func isDiagnosticReceiptAgreement(version, hash string) bool {
	return isAutomaticWindowsAgreement(version, hash) ||
		(version == ApprovedDiagnosticAgreementVersion && (hash == ExtensionAgreementHash || hash == extensionAgreementStackV1Hash || hash == extensionAgreementImageV1Hash || hash == extensionAgreementV1Hash)) ||
		isDiagnosticStatusAgreement(version, hash) || isLegacyDiagnosticReceipt(version, hash)
}

func isReservedDiagnosticAgreementVersion(version string) bool {
	return version == ApprovedDiagnosticAgreementVersion || version == approvedDiagnosticStatusAgreementVersion ||
		version == legacyExtensionVersion || version == legacyRetentionVersion
}

// Only the original v1.0 digest was accepted without checking the summary.
func diagnosticSummaryMatches(release entity.AgreementRelease) bool {
	return release.Summary == approvedDiagnosticAgreementSummary ||
		release.Version == ApprovedDiagnosticAgreementVersion && AgreementContentHash(release.Body) == legacyDiagnosticHash
}
