package uapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"strings"
)

const (
	// DefaultImageNSFWURL 是文档给出的敏感图片检测完整地址。
	DefaultImageNSFWURL = "https://uapis.cn/api/v1/image/nsfw"
	// MaxImageNSFWBytes 是**本地绝对上限**（20 MiB），与工单图片的上传上限一致。
	// 它在 file 直传模式下不是生效闸门（见 MaxImageNSFWDirectBytes）；
	// 在 url 模式下则作为「我们托管的字节」的边界，防止内存被无上限占满。
	MaxImageNSFWBytes = 20 * 1024 * 1024

	// MaxImageNSFWDirectBytes 是 **file 直传**模式下允许的最大文件字节数。
	//
	// 取值依据是**实测**而不是公开文档：上游网关（Server: ESA / nginx）按
	// 「总请求体 ≤ 10,485,760 字节」拦截，超出返回 nginx 的 HTML 413，
	// **不会**返回文档里写的 JSON FILE_TOO_LARGE。实测对照：
	//   file=10,485,553 → 总 body 10,485,760 → 200
	//   file=10,485,554 → 总 body 10,485,761 → 413
	// 文档标称的 20 MB 在 file 路径上不可达。
	//
	// 再减 1 KiB 余量：multipart 的 boundary 与 part 头部实测约 253 字节，
	// 且 boundary 长度由客户端随机生成，留 1 KiB 比「恰好」稳。
	MaxImageNSFWDirectBytes = 10*1024*1024 - 1024

	// NSFWResponseJSONInvalid 与 NSFWResponseVerdictMissing 是本地生成的 2xx 内容错误码。
	NSFWResponseJSONInvalid    = "NSFW_RESPONSE_JSON_INVALID"
	NSFWResponseVerdictMissing = "NSFW_RESPONSE_VERDICT_MISSING"
)

// ImageNSFWRequest 是服务端上传一张图片做敏感内容检测的请求。
//
// 两种寻址方式，**二选一**：
//   - Image：本地字节（file 字段）。受 MaxImageNSFWDirectBytes 限制。
//   - URL：公网可达的图片地址（url 字段）。由上游自己去抓，
//     因此不受上传带宽与网关请求体上限约束（实测 200 MB 仍可用）。
//
// 为什么保留 url 模式却又默认不用：url 模式让上游按地址去取图，
// 等于把「这个地址能不能访问」交给第三方判断。只在管理员显式配置了
// 公网图片域名后才启用（见 service 侧 SensitiveImageUsesURLModeWithDB）。
type ImageNSFWRequest struct {
	Image     []byte
	ImageName string
	// URL 非空时走 url 字段，Image 必须为空。两者都给会被本地拒绝，
	// 而不是静默选一个 —— 静默二选一会让人以为另一份字节被检测了。
	URL string
}

// ImageNSFWResponse 保留文档列出的全部字段与未知字段原文（RawJSON）。
//
// 注意 IsNSFW 用指针：上游万一不返回该字段，必须能与「明确返回 false」区分开 ——
// 前者按未检测处理（fail-closed），后者才可能放行。
type ImageNSFWResponse struct {
	NSFWScore       *float64 `json:"nsfw_score,omitempty"`
	NormalScore     *float64 `json:"normal_score,omitempty"`
	IsNSFW          *bool    `json:"is_nsfw,omitempty"`
	Label           string   `json:"label,omitempty"`
	Suggestion      string   `json:"suggestion,omitempty"`
	RiskLevel       string   `json:"risk_level,omitempty"`
	Confidence      *float64 `json:"confidence,omitempty"`
	InferenceTimeMS int64    `json:"inference_time_ms,omitempty"`
	RawJSON         string   `json:"-"`
	HTTPStatus      int      `json:"-"`
	RequestID       string   `json:"-"` // 不可信上游头部，仅供类型化关联
}

// SetImageNSFWURL 覆盖检测端点，仅用于测试或受控代理；生产用文档完整地址。
func (c *Client) SetImageNSFWURL(address string) *Client {
	if c != nil {
		c.imageNSFWURL = strings.TrimSpace(address)
	}
	return c
}

func (c *Client) imageNSFWAddress() string {
	if c != nil && strings.TrimSpace(c.imageNSFWURL) != "" {
		return strings.TrimSpace(c.imageNSFWURL)
	}
	return DefaultImageNSFWURL
}

// ImageNSFW 上传一张图片做敏感检测。
//
// 语义与 ImageOCR 一致：这是**可能计费的 POST**，本方法只尝试一次，重试编排交给
// 调用方（工单附件的重试由 service 层按 attempt_count 做退避，不再叠加内部重试）。
func (c *Client) ImageNSFW(ctx context.Context, request ImageNSFWRequest) (ImageNSFWResponse, error) {
	return auditProviderCall(ctx, "image_nsfw", func(ctx context.Context) (ImageNSFWResponse, error) {
		return c.imageNSFW(ctx, request)
	})
}

func (c *Client) imageNSFW(ctx context.Context, request ImageNSFWRequest) (ImageNSFWResponse, error) {
	if err := c.ensureReady(); err != nil {
		return ImageNSFWResponse{}, err
	}
	if !strings.HasPrefix(c.apiKey, "uapi-") || len(c.apiKey) <= len("uapi-") {
		return ImageNSFWResponse{}, fmt.Errorf("%w: uapi 密钥格式无效", ErrUnauthorized)
	}
	if err := validateImageNSFWRequest(request); err != nil {
		return ImageNSFWResponse{}, err
	}

	// 两种模式共用一个 multipart 写入口：url 模式只是把 file 字段换成 url 字段，
	// 传输层、鉴权、错误分类完全复用，避免出现「两条路径行为不一致」。
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if request.URL != "" {
		if err := writer.WriteField("url", request.URL); err != nil {
			return ImageNSFWResponse{}, fmt.Errorf("%w: 创建检测地址字段失败: %w", ErrNetwork, err)
		}
	} else {
		filename := sanitizeImageNSFWName(request.ImageName)
		part, err := writer.CreateFormFile("file", filename)
		if err != nil {
			return ImageNSFWResponse{}, fmt.Errorf("%w: 创建检测文件字段失败: %w", ErrNetwork, err)
		}
		if _, err := part.Write(request.Image); err != nil {
			return ImageNSFWResponse{}, fmt.Errorf("%w: 写入检测图片失败: %w", ErrNetwork, err)
		}
	}
	if err := writer.Close(); err != nil {
		return ImageNSFWResponse{}, fmt.Errorf("%w: 完成检测 multipart 请求失败: %w", ErrNetwork, err)
	}

	response, err := c.postMultipart(ctx, c.imageNSFWAddress(), body.Bytes(), writer.FormDataContentType())
	if err != nil {
		return ImageNSFWResponse{}, err
	}
	if err := checkResponse(response); err != nil {
		var apiError *APIError
		if errors.As(err, &apiError) {
			apiError.omitUpstreamText = true
		}
		return ImageNSFWResponse{}, err
	}

	invalidContent := func(code, message string, cause error) error {
		return &APIError{
			HTTPStatus:            response.StatusCode(),
			Code:                  code,
			Message:               message,
			RequestID:             response.Header().Get("X-Request-ID"),
			kind:                  errors.Join(ErrUpstream, cause),
			omitRequestIDFromText: true,
		}
	}
	raw := append([]byte(nil), response.Body()...)
	var result ImageNSFWResponse
	if err := json.Unmarshal(raw, &result); err != nil {
		return ImageNSFWResponse{}, invalidContent(NSFWResponseJSONInvalid, "解析敏感图片检测响应失败", err)
	}
	result.RawJSON = string(raw)
	result.HTTPStatus = response.StatusCode()
	result.RequestID = response.Header().Get("X-Request-ID")
	// 200 但没有判定字段 = 上游没给出结论。这里返回错误，让调用方走 fail-closed，
	// 绝不能因为「HTTP 200」就把图片当成正常图片放行。
	if !hasImageNSFWVerdict(result) {
		return ImageNSFWResponse{}, invalidContent(NSFWResponseVerdictMissing, "检测响应缺少判定字段", nil)
	}
	return result, nil
}

func hasImageNSFWVerdict(result ImageNSFWResponse) bool {
	if result.IsNSFW != nil {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(result.Suggestion)) {
	case "pass", "review", "block":
		return true
	}
	switch strings.ToLower(strings.TrimSpace(result.RiskLevel)) {
	case "low", "medium", "high":
		return true
	}
	return false
}

func validateImageNSFWRequest(request ImageNSFWRequest) error {
	address := strings.TrimSpace(request.URL)
	if address != "" {
		if len(request.Image) != 0 {
			return fmt.Errorf("%w: url 与 file 只能二选一", ErrInvalidArgument)
		}
		// url 模式不下发本地字节，大小与后缀校验交给上游；
		// 这里只保证「地址确实是 http(s)」，避免把 file:// 之类交给上游去取。
		lower := strings.ToLower(address)
		if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
			return fmt.Errorf("%w: 图片地址必须是 http 或 https", ErrInvalidArgument)
		}
		return nil
	}
	if len(request.Image) == 0 {
		return fmt.Errorf("%w: 检测图片不能为空", ErrInvalidArgument)
	}
	if len(request.Image) > MaxImageNSFWDirectBytes {
		return fmt.Errorf("%w: 检测图片不能超过 %d 字节", ErrInvalidArgument, MaxImageNSFWDirectBytes)
	}
	name := sanitizeImageNSFWName(request.ImageName)
	ext := strings.ToLower(extOf(name))
	switch ext {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp":
	default:
		return fmt.Errorf("%w: 检测图片格式必须为 jpg、jpeg、png、gif 或 webp", ErrInvalidArgument)
	}
	return nil
}

func sanitizeImageNSFWName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "image.png"
	}
	// 只保留扩展名判断所需的安全片段，避免把调用方的路径带进 multipart。
	base := name
	if idx := strings.LastIndexAny(base, `/\`); idx >= 0 {
		base = base[idx+1:]
	}
	if base == "" || base == "." || base == ".." {
		return "image.png"
	}
	return base
}

func extOf(name string) string {
	if idx := strings.LastIndex(name, "."); idx >= 0 {
		return name[idx:]
	}
	return ""
}
