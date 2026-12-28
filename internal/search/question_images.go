package search

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/itihey/tikuAdapter/pkg/model"
)

// Only the bytes are sent as input_image. An address is a download fallback,
// not a second attachment. The label keeps the original DOM position even
// when an adjacent option fails. Screenshots always have a separate slot.
type aiAttachmentSource struct {
	address    string
	label      string
	body       []byte
	mime       string
	screenshot bool
}

func (s aiAttachmentSource) reference() string {
	if s.label == "" {
		return s.address
	}
	if s.address == "" {
		return s.label
	}
	return s.label + " " + s.address
}

func urlAttachmentSources(urls []string) []aiAttachmentSource {
	sources := make([]aiAttachmentSource, len(urls))
	for i, address := range urls {
		sources[i].address = address
	}
	return sources
}

func questionAttachmentSources(req model.SearchRequest) []aiAttachmentSource {
	sources := make([]aiAttachmentSource, 0)
	seen := make(map[string]int)
	// The legacy URL tokenizer stops before fragments and full-width
	// punctuation. Keep its aliases separate from the real signed addresses.
	textAliases := make(map[string]bool)
	trimTextURL := func(s string) string { return strings.TrimRight(s, ".,;:!?)]}，。；：！？》」、") }
	remaining := model.MaxQuestionImagesBytes
	evidence := req.QuestionEvidence
	if evidence != nil {
		for group, images := range [][]model.QuestionImageEvidence{evidence.StemImages, evidence.OptionImages} {
			for i, item := range images {
				if i >= model.MaxQuestionImageCount {
					break
				}
				address := model.QuestionImageURL(item.URL)
				body, mime := item.ImageBytes(remaining)
				// Preserve positions for failed uploads. Old alt-only evidence
				// was text, with no attachment position.
				if address == "" && body == nil && evidence.Version < 2 {
					continue
				}
				label := ""
				if evidence.Version >= 2 || body != nil {
					label = fmt.Sprintf("题干附图%d", i+1)
					if group == 1 {
						label = fmt.Sprintf("选项附图%d", i+1)
						if index := item.OptionIndex; index != nil && *index >= 0 && *index < 26 {
							label = fmt.Sprintf("选项 %c", 'A'+*index)
						}
					}
				}
				if address != "" {
					textAliases[trimTextURL(aiSearchURLPattern.FindString(address))] = true
					if pos, ok := seen[address]; ok {
						existing := &sources[pos]
						if existing.body == nil || body == nil || bytes.Equal(existing.body, body) {
							if existing.body == nil && body != nil {
								existing.body, existing.mime = body, mime
								remaining -= len(body)
							}
							if label != "" {
								existing.label = strings.TrimPrefix(existing.label+"、"+label, "、")
							}
							continue
						}
					}
					seen[address] = len(sources)
				}
				sources = append(sources, aiAttachmentSource{address: address, label: label, body: body, mime: mime})
				remaining -= len(body)
			}
		}
	}
	// Match text URLs only after structured evidence. In particular, do not
	// redownload a signed URL after the legacy tokenizer trims punctuation.
	appendMatches := func(text string) {
		for _, match := range aiSearchURLPattern.FindAllString(text, -1) {
			address := trimTextURL(match)
			if textAliases[address] {
				continue
			}
			textAliases[address] = true
			sources = append(sources, aiAttachmentSource{address: address})
		}
	}
	appendMatches(req.Question)
	for _, option := range req.Options {
		appendMatches(option)
	}
	if evidence != nil && evidence.QuestionScreenshot != nil {
		body, mime := evidence.QuestionScreenshot.ImageBytes(remaining)
		if body != nil {
			sources = append(sources, aiAttachmentSource{label: "整道题目的页面截图（结合独立附图核对公式、排版与选项字母）", body: body, mime: mime, screenshot: true})
		}
	}
	return sources
}

func (s aiAttachmentSource) load(ctx context.Context, client *http.Client, index int) (downloadedAISearchAttachment, AIAttachmentDiagnostic) {
	if len(s.body) > 0 {
		kind := "inline"
		if s.screenshot {
			kind = "screenshot"
		}
		name := "image." + strings.TrimPrefix(s.mime, "image/")
		d := AIAttachmentDiagnostic{SourceIndex: index, SourceKind: kind, OriginalContentType: s.mime, DownloadedBytes: len(s.body)}
		attachment, diag, ok := prepareAISearchImagePart(s.body, s.mime, s.address, name, d)
		if ok && diag.Preprocessing != "decode_failed" {
			return attachment, diag
		}
	}
	if s.address == "" {
		return downloadedAISearchAttachment{}, AIAttachmentDiagnostic{SourceIndex: index, DownloadStatus: "error", FailureCode: "missing_image"}
	}
	attachment, diag, _ := downloadAISearchAttachmentWithContext(ctx, client, s.address, index)
	diag.SourceKind = "url"
	// A login page or an error document returned by an image host must
	// never be submitted as an option or screenshot in place of the image.
	if s.label != "" && diag.DownloadStatus == "success" && (attachment.part.Type != "image_url" || diag.Preprocessing == "decode_failed") {
		diag.DownloadStatus, diag.FailureCode = "error", "invalid_image"
		return downloadedAISearchAttachment{}, diag
	}
	return attachment, diag
}

// Redact before retaining a trace, not just before serializing it. The actual
// upstream request is built separately and still contains the image bytes.
// Avoid copying the full data URI into the output, even for a truncated error.
func redactAIImageData(value string) string {
	const prefix = "data:image/"
	var out strings.Builder
	for {
		start := strings.Index(value, prefix)
		if start < 0 {
			break
		}
		out.WriteString(value[:start])
		out.WriteString("[image omitted]")
		value = value[start+len(prefix):]
		end := strings.IndexAny(value, "\"' \r\n\t")
		if end < 0 {
			return out.String()
		}
		value = value[end:]
	}
	if out.Len() == 0 {
		return value
	}
	out.WriteString(value)
	return out.String()
}
