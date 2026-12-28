package model

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"net/http"
	"net/url"
	"slices"
	"strings"

	_ "golang.org/x/image/webp"
)

const (
	MaxQuestionImageBytes  = 8 << 20
	MaxQuestionImagesBytes = 16 << 20
	MaxQuestionImageCount  = 100 // per group, matching the model prompt
)

type preparedQuestionImage struct {
	encoded string
	body    []byte
	mime    string
	digest  string
	pixels  int
}

// UsesInlineImages also detects clients that omitted the protocol version,
// so switching the version alone cannot bypass consent or log redaction.
func (e *QuestionEvidence) UsesInlineImages() bool {
	if e == nil {
		return false
	}
	if e.Version >= 2 || e.QuestionScreenshot != nil {
		return true
	}
	for _, group := range [][]QuestionImageEvidence{e.StemImages, e.OptionImages} {
		for _, item := range group {
			if item.Base64 != "" || item.SHA256 != "" {
				return true
			}
		}
	}
	return false
}

// PrepareImages validates uploaded evidence before looking up a cached answer.
// A bad upload only loses its bytes. Its URL and position remain available for
// independent server-side retrieval. Never trust a client-provided cache key.
func (e *QuestionEvidence) PrepareImages() {
	if e == nil {
		return
	}
	budget := MaxQuestionImagesBytes
	pixels := 6 * 16_000_000 // 题干、四个选项和整题图；限制大量高压缩率 PNG 的解码开销。
	for _, group := range [][]QuestionImageEvidence{e.StemImages, e.OptionImages} {
		for i := range group {
			item := &group[i]
			item.URL = QuestionImageURL(item.URL)
			if i >= MaxQuestionImageCount {
				item.Base64 = ""
			}
			item.prepare(&budget, &pixels)
		}
	}
	if shot := e.QuestionScreenshot; shot != nil {
		// A browser screenshot must be inline. There is no remote equivalent.
		shot.URL, shot.Alt, shot.OptionIndex, shot.Index = "", "", nil, 0
		shot.prepare(&budget, &pixels)
		if shot.Base64 == "" {
			e.QuestionScreenshot = nil
		}
	}
}

// QuestionImageURL preserves signed query strings. Fetch policy (including IP
// range and redirect checks) is independently applied by the safe HTTP client.
func QuestionImageURL(raw string) string {
	raw = strings.TrimSpace(raw)
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Hostname() == "" || parsed.User != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return ""
	}
	return raw
}

// ImageBytes reuses the validated bytes throughout model and OCR preparation.
// Callers must not modify the returned slice.
func (item QuestionImageEvidence) ImageBytes(remaining int) ([]byte, string) {
	if prepared := item.prepared; prepared != nil && prepared.encoded == item.Base64 && prepared.mime == item.MimeType && len(prepared.body) <= remaining {
		return prepared.body, prepared.mime
	}
	body, mime, _ := item.decode(remaining)
	return body, mime
}

// Only accept bounded raster formats. The final decoder must also
// check the complete stream, as DecodeConfig may accept a truncated image.
func (item QuestionImageEvidence) decode(remaining int) ([]byte, string, int) {
	data := item.Base64
	limit := min(remaining, MaxQuestionImageBytes)
	if limit < 1 || data == "" || len(data) > base64.StdEncoding.EncodedLen(limit) || strings.ContainsAny(data, "\r\n") {
		return nil, "", 0
	}
	body, err := base64.StdEncoding.Strict().DecodeString(data)
	if err != nil || len(body) == 0 || len(body) > limit {
		return nil, "", 0
	}
	mime := http.DetectContentType(body)
	switch mime {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
	default:
		return nil, "", 0
	}
	if declared := strings.ToLower(strings.TrimSpace(item.MimeType)); declared != "" && declared != mime {
		return nil, "", 0
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(body))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || max(cfg.Width, cfg.Height) > 16384 || cfg.Width > 16_000_000/cfg.Height {
		return nil, "", 0
	}
	return body, mime, cfg.Width * cfg.Height
}

func (item *QuestionImageEvidence) prepare(budget, pixels *int) {
	if prepared := item.prepared; prepared != nil && prepared.encoded == item.Base64 && prepared.mime == item.MimeType && len(prepared.body) <= *budget && prepared.pixels <= *pixels {
		item.SHA256 = prepared.digest
		*budget -= len(prepared.body)
		*pixels -= prepared.pixels
		return
	}
	item.prepared = nil
	body, mime, count := item.decode(*budget)
	data := item.Base64
	item.SHA256, item.MimeType, item.Base64 = "", "", ""
	if body == nil || count > *pixels {
		return
	}
	// A truncated upload must not suppress fallback retrieval from its URL.
	*pixels -= count
	if _, _, err := image.Decode(bytes.NewReader(body)); err != nil {
		return
	}
	hash := sha256.Sum256(body)
	item.SHA256, item.MimeType, item.Base64 = hex.EncodeToString(hash[:]), mime, data
	item.prepared = &preparedQuestionImage{encoded: data, body: body, mime: mime, digest: item.SHA256, pixels: count}
	*budget -= len(body)
}

// WithoutImageData returns a metadata-only copy for audit and cache identity.
// It must not mutate the evidence shared with the asynchronous model call.
func (e *QuestionEvidence) WithoutImageData() *QuestionEvidence {
	if e == nil {
		return nil
	}
	metadata := *e
	metadata.StemImages = slices.Clone(e.StemImages)
	metadata.OptionImages = slices.Clone(e.OptionImages)
	for _, group := range [][]QuestionImageEvidence{metadata.StemImages, metadata.OptionImages} {
		for i := range group {
			group[i].Base64 = ""
			group[i].prepared = nil
			group[i].URL = QuestionImageURL(group[i].URL)
			if index := group[i].OptionIndex; index != nil {
				copyIndex := *index
				group[i].OptionIndex = &copyIndex
			}
		}
	}
	if shot := e.QuestionScreenshot; shot != nil {
		metadata.QuestionScreenshot = &QuestionImageEvidence{MimeType: shot.MimeType, SHA256: shot.SHA256}
	}
	return &metadata
}
