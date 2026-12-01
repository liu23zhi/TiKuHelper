package service

import (
	"errors"
	"net/url"
	"strings"

	"github.com/itihey/tikuAdapter/internal/uapi"
	"gorm.io/gorm"
)

// 图片检测请求域名设置（管理员可改，默认为空 = 不启用）。
//
// 背景：上游 UAPI 图片检测接口的**网关**对 multipart 请求体卡 10 MiB
// （实测总 body 10,485,760 字节通过、10,485,761 被 nginx 413），
// 而它自己文档写的是 20 MB，且 `url` 模式由上游自己去抓图，
// 请求体只有一个 URL 串，不受该闸门限制（实测 20 MiB / 200 MB 均可通过）。
//
// 因此这里提供一条可选通道：管理员配置一个**公网可达的图片域名**后，
// 送检改走 url 模式，并把文件大小上限放开。
// 默认空白 = 保持 file 直传 + 10 MiB 上限（最保守）。
const (
	// SensitiveImageRequestBaseURLSettingKey 保存图片公网域名（含协议与端口），例如
	// `http://guangzhou.zelly.cn:10086`。空串表示未配置。
	SensitiveImageRequestBaseURLSettingKey = "sensitive_image_request_base_url"

	// sensitiveImageBaseURLRemark 是设置页里展示的用途说明。
	sensitiveImageBaseURLRemark = "图片检测请求域名（协议+域名+端口，留空则使用 file 直传）"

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
)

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

// SetSensitiveImageRequestBaseURLWithDB 保存图片公网域名。
//
// 空串是合法输入（等于「关闭该通道」）。非空时必须是 http/https + 主机名 +
// 可选端口，且**不得带路径**：拼接时我们自己加路径段，允许带路径会让
// 「配置值与实际请求地址」出现两种解释。
func SetSensitiveImageRequestBaseURLWithDB(db *gorm.DB, raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed != "" {
		if _, err := parseSensitiveImageBaseURL(trimmed); err != nil {
			return "", err
		}
	}
	normalized := normalizeSensitiveImageBaseURL(trimmed)
	if err := saveSystemSettingValue(db, SensitiveImageRequestBaseURLSettingKey, normalized, sensitiveImageBaseURLRemark); err != nil {
		return "", err
	}
	return normalized, nil
}

// SensitiveImageUsesURLModeWithDB 表示送检是否走 url 模式（即已配置公网域名）。
func SensitiveImageUsesURLModeWithDB(db *gorm.DB) bool {
	return GetSensitiveImageRequestBaseURLWithDB(db) != ""
}

// SensitiveImageDirectLimitWithDB 返回 file 直传模式下的送检字节上限。
//
// 走 url 模式时返回 0，语义是「不限制」—— 上限由上游自己决定（实测到 200 MB 仍可用）。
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
