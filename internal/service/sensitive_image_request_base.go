package service

import (
	"errors"
	"net/url"
	"strings"

	"github.com/itihey/tikuAdapter/internal/uapi"
	"gorm.io/gorm"
)

// 图片检测送检通道与请求域名设置（管理员可改，默认仅 file 直传）。
//
// 背景：上游 UAPI 图片检测接口的**网关**对 multipart 请求体卡 10 MiB
// （实测总 body 10,485,760 字节通过、10,485,761 被 nginx 413），
// 而它自己文档写的是 20 MB，且 `url` 模式由上游自己去抓图，
// 请求体只有一个 URL 串，不受该闸门限制（实测 20 MiB / 200 MB 均可通过）。
//
// 因此这里支持三种送检通道模式：
//   - `file_only`（仅 file，默认）：一律走 multipart 直传 + 10 MiB − 1 KiB 本地上限，
//     公开中转路由直接 404，保留已填域名方便随时切回。
//   - `file_first`（file 优先）：≤ 10 MiB − 1 KiB 优先走 file 直传（零公网回调、延迟更低），
//     超限（或直传遭遇网关 413）自动改走 url 公网中转。
//   - `url_only`（仅 url）：全部图片均经公网中转由上游抓图，不限本地直传大小。
const (
	// SensitiveImageRequestBaseURLSettingKey 保存图片公网域名（含协议与端口），例如
	// `http://guangzhou.zelly.cn:10086`。空串表示未配置。
	SensitiveImageRequestBaseURLSettingKey = "sensitive_image_request_base_url"

	// SensitiveImageTransferModeSettingKey 保存送检通道模式（file_only / file_first / url_only）。
	SensitiveImageTransferModeSettingKey = "sensitive_image_transfer_mode"

	SensitiveImageTransferModeFileOnly  = "file_only"
	SensitiveImageTransferModeFileFirst = "file_first"
	SensitiveImageTransferModeURLOnly   = "url_only"

	// sensitiveImageBaseURLRemark 是设置页里展示的用途说明。
	sensitiveImageBaseURLRemark = "图片检测请求域名（协议+域名+端口，留空则使用 file 直传）"

	sensitiveImageTransferModeRemark = "图片检测送检模式（file_only=仅file，file_first=file优先，url_only=仅url）"

	// SensitiveImageDirectMaxBytes 是 file 直传模式下允许的最大送检字节数。
	//
	// 直接引用 uapi 层的常量，**不在 service 里另抄一个数字**：两处各写一份
	// 「10*1024*1024-1024」时，改动其中一处就出现两套口径，
	// 症状是「SDK 拒绝但诊断码说没超限」这类前后不一致。
	//
	// 取值依据是实测：上游网关按总请求体卡 10,485,760 字节（超出返回 nginx HTML 413，
	// 不是文档写的 JSON FILE_TOO_LARGE），扣掉 multipart 信封余量后取 10 MiB − 1 KiB。
	SensitiveImageDirectMaxBytes = uapi.MaxImageNSFWDirectBytes
)

var (
	// ErrSensitiveImageBaseURLInvalid 表示配置的域名字符串不合法。
	ErrSensitiveImageBaseURLInvalid = errors.New("图片检测请求域名必须是 http(s) 协议 + 域名 + 可选端口")
	// ErrSensitiveImageTransferModeInvalid 表示送检模式不在允许的三态范围内。
	ErrSensitiveImageTransferModeInvalid = errors.New("图片检测送检模式无效，仅支持 file_only、file_first 或 url_only")
	// ErrSensitiveImageBaseURLRequired 表示需要公网中转的模式缺少请求域名。
	ErrSensitiveImageBaseURLRequired = errors.New("file 优先或仅 url 模式需要先配置有效的公网请求域名")
)

// SensitiveImageChannelConfig 是图片送检通道的完整生效快照。
type SensitiveImageChannelConfig struct {
	RequestBaseURL string `json:"requestBaseUrl"`
	TransferMode   string `json:"transferMode"`
	URLMode        bool   `json:"urlMode"`
	DirectMaxBytes int    `json:"directMaxBytes"`
}

func normalizeSensitiveImageTransferMode(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case SensitiveImageTransferModeFileOnly:
		return SensitiveImageTransferModeFileOnly, nil
	case SensitiveImageTransferModeFileFirst:
		return SensitiveImageTransferModeFileFirst, nil
	case SensitiveImageTransferModeURLOnly:
		return SensitiveImageTransferModeURLOnly, nil
	default:
		return "", ErrSensitiveImageTransferModeInvalid
	}
}

// GetSensitiveImageRequestBaseURLWithDB 读取管理员配置的图片公网域名。
//
// 返回值已规范化（去首尾空白、去末尾斜杠）；空串表示未配置。
//
// db 为 nil 时返回空串而不是 panic：调用链上存在「数据库还没起来」的路径
// （例如启动早期的健康检查），此时按「未配置」处理即回到最保守的 file 直传，
// 而不是让整个进程崩在读取一个可选设置上。
func GetSensitiveImageRequestBaseURLWithDB(db *gorm.DB) string {
	if db == nil {
		return ""
	}
	return normalizeSensitiveImageBaseURL(getSystemSettingStringWithDefault(db, SensitiveImageRequestBaseURLSettingKey, ""))
}

// GetSensitiveImageTransferModeWithDB 读取当前生效的送检模式。
//
// 向后兼容策略：
//   - 旧库未写入 sensitive_image_transfer_mode 时：域名非空回落为 url_only，域名为空回落为 file_only。
//   - 显式配置为 file_first / url_only 但域名为空时安全降级为 file_only，避免拼出非法中转地址。
func GetSensitiveImageTransferModeWithDB(db *gorm.DB) string {
	if db == nil {
		return SensitiveImageTransferModeFileOnly
	}
	baseURL := GetSensitiveImageRequestBaseURLWithDB(db)
	rawMode := strings.ToLower(strings.TrimSpace(getSystemSettingStringWithDefault(db, SensitiveImageTransferModeSettingKey, "")))
	switch rawMode {
	case SensitiveImageTransferModeFileOnly:
		return SensitiveImageTransferModeFileOnly
	case SensitiveImageTransferModeFileFirst:
		if baseURL == "" {
			return SensitiveImageTransferModeFileOnly
		}
		return SensitiveImageTransferModeFileFirst
	case SensitiveImageTransferModeURLOnly:
		if baseURL == "" {
			return SensitiveImageTransferModeFileOnly
		}
		return SensitiveImageTransferModeURLOnly
	default:
		if baseURL != "" {
			return SensitiveImageTransferModeURLOnly
		}
		return SensitiveImageTransferModeFileOnly
	}
}

// GetSensitiveImageChannelConfigWithDB 读取图片送检通道的完整生效配置。
func GetSensitiveImageChannelConfigWithDB(db *gorm.DB) SensitiveImageChannelConfig {
	baseURL := GetSensitiveImageRequestBaseURLWithDB(db)
	mode := GetSensitiveImageTransferModeWithDB(db)
	return SensitiveImageChannelConfig{
		RequestBaseURL: baseURL,
		TransferMode:   mode,
		URLMode:        baseURL != "" && mode != SensitiveImageTransferModeFileOnly,
		DirectMaxBytes: SensitiveImageDirectMaxBytes,
	}
}

// UpdateSensitiveImageChannelConfigWithDB 原子校验并保存送检模式与公网请求域名。
//
// 指针语义允许单独改其中一项，兼容旧客户端只提交 requestBaseUrl：
//   - 仅提交空 requestBaseUrl：清空域名并同步切回 file_only。
//   - 仅提交非空 requestBaseUrl：当前为 file_only 时自动切为 url_only，否则保持既有模式（file_first / url_only）。
//   - 显式提交 transferMode=file_only：立即关闭中转通道，同时保留已存域名以便随时切回。
//   - 显式提交 transferMode=file_first 或 url_only：要求生效域名非空且合法，否则返回 ErrSensitiveImageBaseURLRequired。
func UpdateSensitiveImageChannelConfigWithDB(db *gorm.DB, transferMode *string, requestBaseURL *string) (SensitiveImageChannelConfig, error) {
	if db == nil {
		return SensitiveImageChannelConfig{}, errors.New("数据库未初始化")
	}
	if transferMode == nil && requestBaseURL == nil {
		return SensitiveImageChannelConfig{}, errors.New("缺少需要保存的送检通道配置")
	}

	var saved SensitiveImageChannelConfig
	err := db.Transaction(func(tx *gorm.DB) error {
		currentBaseURL := GetSensitiveImageRequestBaseURLWithDB(tx)
		currentMode := GetSensitiveImageTransferModeWithDB(tx)

		nextBaseURL := currentBaseURL
		if requestBaseURL != nil {
			trimmed := strings.TrimSpace(*requestBaseURL)
			if trimmed != "" {
				if _, err := parseSensitiveImageBaseURL(trimmed); err != nil {
					return err
				}
			}
			nextBaseURL = normalizeSensitiveImageBaseURL(trimmed)
		}

		nextMode := currentMode
		if transferMode != nil {
			normalizedMode, err := normalizeSensitiveImageTransferMode(*transferMode)
			if err != nil {
				return err
			}
			nextMode = normalizedMode
		} else if requestBaseURL != nil {
			if nextBaseURL == "" {
				nextMode = SensitiveImageTransferModeFileOnly
			} else if currentMode == SensitiveImageTransferModeFileOnly {
				nextMode = SensitiveImageTransferModeURLOnly
			}
		}

		if (nextMode == SensitiveImageTransferModeFileFirst || nextMode == SensitiveImageTransferModeURLOnly) && nextBaseURL == "" {
			return ErrSensitiveImageBaseURLRequired
		}

		if err := saveSystemSettingValue(tx, SensitiveImageRequestBaseURLSettingKey, nextBaseURL, sensitiveImageBaseURLRemark); err != nil {
			return err
		}
		if err := saveSystemSettingValue(tx, SensitiveImageTransferModeSettingKey, nextMode, sensitiveImageTransferModeRemark); err != nil {
			return err
		}
		saved = SensitiveImageChannelConfig{
			RequestBaseURL: nextBaseURL,
			TransferMode:   nextMode,
			URLMode:        nextBaseURL != "" && nextMode != SensitiveImageTransferModeFileOnly,
			DirectMaxBytes: SensitiveImageDirectMaxBytes,
		}
		return nil
	})
	if err != nil {
		return SensitiveImageChannelConfig{}, err
	}
	return saved, nil
}

// SetSensitiveImageTransferModeWithDB 切换送检模式，保留当前已配置的请求域名。
func SetSensitiveImageTransferModeWithDB(db *gorm.DB, mode string) (SensitiveImageChannelConfig, error) {
	return UpdateSensitiveImageChannelConfigWithDB(db, &mode, nil)
}

// SetSensitiveImageRequestBaseURLWithDB 保存图片公网域名（兼容既有调用点）。
//
// 空串是合法输入（清空域名并切回 file_only）。非空时必须是 http/https + 主机名 +
// 可选端口，且**不得带路径**；若此前处于 file_only 则同步切至 url_only。
func SetSensitiveImageRequestBaseURLWithDB(db *gorm.DB, raw string) (string, error) {
	cfg, err := UpdateSensitiveImageChannelConfigWithDB(db, nil, &raw)
	if err != nil {
		return "", err
	}
	return cfg.RequestBaseURL, nil
}

// SensitiveImageUsesURLModeWithDB 表示送检通道是否启用公网 url 中转（file_first 或 url_only 且已配域名）。
func SensitiveImageUsesURLModeWithDB(db *gorm.DB) bool {
	return GetSensitiveImageChannelConfigWithDB(db).URLMode
}

// SensitiveImageDirectLimitWithDB 返回总体本地送检字节上限。
//
// 启用 url 中转（file_first 或 url_only）时返回 0，语义是「不因直传上限拦截大图」
// （file_first 超限时自动转 url，url_only 全量走 url）。
func SensitiveImageDirectLimitWithDB(db *gorm.DB) int {
	if SensitiveImageUsesURLModeWithDB(db) {
		return 0
	}
	return SensitiveImageDirectMaxBytes
}

// normalizeSensitiveImageBaseURL 去掉首尾空白与末尾斜杠，其余原样保留。
//
// 只做这两件事：改大小写或补默认端口都会让「管理员填的」和「实际请求的」不一致，
// 对不上时排查会非常费劲。
func normalizeSensitiveImageBaseURL(raw string) string {
	return strings.TrimRight(strings.TrimSpace(raw), "/")
}

// parseSensitiveImageBaseURL 校验并解析域名配置。
func parseSensitiveImageBaseURL(raw string) (*url.URL, error) {
	trimmed := normalizeSensitiveImageBaseURL(raw)
	if trimmed == "" {
		return nil, ErrSensitiveImageBaseURLInvalid
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return nil, ErrSensitiveImageBaseURLInvalid
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, ErrSensitiveImageBaseURLInvalid
	}
	if parsed.Host == "" {
		return nil, ErrSensitiveImageBaseURLInvalid
	}
	if parsed.User != nil {
		// 带上 userinfo 会让凭据出现在上游可见的 URL 里，直接拒绝。
		return nil, ErrSensitiveImageBaseURLInvalid
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, ErrSensitiveImageBaseURLInvalid
	}
	if path := strings.Trim(parsed.Path, "/"); path != "" {
		return nil, ErrSensitiveImageBaseURLInvalid
	}
	return parsed, nil
}
