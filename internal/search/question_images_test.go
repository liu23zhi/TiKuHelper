package search

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/itihey/tikuAdapter/pkg/model"
)

func browserQuestionImage(n int) model.QuestionImageEvidence {
	return model.QuestionImageEvidence{Base64: base64.StdEncoding.EncodeToString(makeTransparentFormulaImage(400+n, 26)), MimeType: "image/png"}
}

func TestBrowserImagesRealPayloadAndSafeTrace(t *testing.T) {
	for _, route := range []string{AISearchRouteNormal, AISearchRouteDeepNative, AISearchRouteDeepMCP} {
		for _, shot := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/shot=%v", route, shot), func(t *testing.T) {
				var requests, downloads, ocr atomic.Int32
				count := 5
				if shot {
					count++
				}
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method != http.MethodPost {
						downloads.Add(1)
						http.NotFound(w, r)
						return
					}
					round := requests.Add(1)
					var payload struct {
						Input []struct {
							Role    string
							Content json.RawMessage
						}
						Tools []json.RawMessage
					}
					if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
						t.Error(err)
						w.WriteHeader(400)
						return
					}
					var parts []openAIResponsesContentPart
					for _, message := range payload.Input {
						if message.Role == "user" && len(message.Content) > 0 && message.Content[0] == '[' {
							if err := json.Unmarshal(message.Content, &parts); err != nil {
								t.Error(err)
							}
						}
					}
					var prompt strings.Builder
					delivered := 0
					for _, part := range parts {
						prompt.WriteString(part.Text)
						if part.Type != "input_image" {
							continue
						}
						delivered++
						data := strings.TrimPrefix(part.ImageURL, "data:image/png;base64,")
						cfg, err := png.DecodeConfig(base64.NewDecoder(base64.StdEncoding, strings.NewReader(data)))
						if err != nil || cfg.Width != 400+delivered {
							t.Errorf("wrong model image %d, width=%d err=%v", delivered, cfg.Width, err)
						}
					}
					s := prompt.String()
					if delivered != count || strings.Contains(s, "base64") || !strings.Contains(s, "图一为：题干附图1") || !strings.Contains(s, "图五为：选项 D") || strings.Contains(s, "图六为：整道题目的页面截图") != shot {
						t.Errorf("wrong prompt: images=%d prompt=%.640s", delivered, s)
					}
					if route == AISearchRouteDeepNative && round == 1 {
						writeAIToolStream(w, "s1", "test")
						return
					}
					if route == AISearchRouteDeepMCP && round == 2 {
						writeMCPTextStream(w, `{"action":"web_search","arguments":{"query":"test"}}`, 10)
						return
					}
					if route == AISearchRouteDeepMCP && len(payload.Tools) > 0 {
						writeAIResponsesCompleted(w, "", map[string]any{"input_tokens": 8, "output_tokens": 1, "total_tokens": 9})
						return
					}
					writeAIFinalStream(w)
				}))
				defer server.Close()
				client := &ChatGptClient{Enable: true, BaseURL: server.URL + "/v1", APIKey: "synthetic", Model: "synthetic", SearchTool: &testAISearchTool{}, MaxAISearchModelCalls: 3, MaxAISearchRetries: 1,
					OCRProvider: func(_ context.Context, address, _, mime string, body []byte) (string, error) {
						ocr.Add(1)
						if _, err := png.Decode(bytes.NewReader(body)); err != nil || mime != "image/png" || strings.HasPrefix(address, "data:") {
							t.Errorf("invalid OCR input %v", err)
						}
						return "x²", nil
					}}
				stem := browserQuestionImage(1)
				stem.URL = server.URL + "/stem.png?signature=test)"
				evidence := &model.QuestionEvidence{Version: 2, StemImages: []model.QuestionImageEvidence{stem}}
				req := model.SearchRequest{Question: "设 F(x) = " + stem.URL + " ，则 F′(x) =（ ）", Type: 0, DeepThinking: route != AISearchRouteNormal, QuestionEvidence: evidence}
				for i := range 4 {
					option := browserQuestionImage(i + 2)
					option.OptionIndex = &i
					option.Index = i
					if i != 2 {
						option.URL = fmt.Sprintf("%s/%d.png", server.URL, i)
					}
					req.Options = append(req.Options, fmt.Sprintf("%c. %s", 'A'+i, option.URL))
					evidence.OptionImages = append(evidence.OptionImages, option)
				}
				if shot {
					image := browserQuestionImage(6)
					evidence.QuestionScreenshot = &image
				}
				evidence.PrepareImages()
				log, _, debug, err := captureCompressionThinkingLog(t, func() (AIContextCompressionTestResult, AISearchDebugResult, error) {
					_, debug, err := client.SearchAnswerDebug(req)
					return AIContextCompressionTestResult{}, debug, err
				})
				if err != nil || debug.Usage.Route != route || downloads.Load() != 0 || int(ocr.Load()) != count || len(debug.Usage.Attachments) != count || len(debug.Usage.OCRCalls) != count {
					t.Fatalf("err=%v route=%s GET=%d OCR=%d diag=%+v", err, debug.Usage.Route, downloads.Load(), ocr.Load(), debug.Usage.Attachments)
				}
				if shot && debug.Usage.Attachments[5].SourceKind != "screenshot" {
					t.Error("screenshot position not recorded")
				}
				metadata := log + debug.RequestBody + debug.RawResponse
				for _, trace := range debug.Trace {
					metadata += trace.RequestBody + trace.FullResponse + trace.RawResponse
				}
				if strings.Contains(metadata, "base64,") || strings.Contains(metadata, "iVBORw0KGgo") || !strings.Contains(metadata, "[image omitted]") {
					t.Error("debug or log contained image payload")
				}
			})
		}
	}
}

func TestBrowserImagesBadUploadUsesURLAndKeepsPosition(t *testing.T) {
	var downloads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		downloads.Add(1)
		if r.URL.Path != "/fallback" || r.URL.RawQuery != "token=a)" {
			t.Errorf("unexpected URL %s", r.URL)
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(makeTransparentFormulaImage(402, 26))
	}))
	defer server.Close()
	address := server.URL + "/fallback?token=a)"
	a, b := 0, 1
	shot := browserQuestionImage(3)
	evidence := &model.QuestionEvidence{Version: 2, OptionImages: []model.QuestionImageEvidence{
		{Base64: "bad", OptionIndex: &a},
		{URL: address, Base64: "bad", OptionIndex: &b},
	}, QuestionScreenshot: &shot}
	evidence.PrepareImages()
	req := model.SearchRequest{Question: "test", Options: []string{"A.", "B. " + address}, QuestionEvidence: evidence}
	parts, _, diag := (&ChatGptClient{}).buildAISearchPromptPartsWithOCRDetailed(context.Background(), req, server.Client())
	text := parts[len(parts)-1].Text
	if downloads.Load() != 1 || len(diag) != 3 || diag[0].SentIndex != 0 || diag[1].SentIndex != 1 || diag[2].SentIndex != 2 || !strings.Contains(text, "图一下载失败：选项 A") || !strings.Contains(text, "图二为：选项 B") || !strings.Contains(text, "图三为：整道题目的页面截图") {
		t.Fatalf("wrong mapping: %+v %s", diag, text)
	}
}

func TestBrowserImagesSignedURLAndDuplicateLocations(t *testing.T) {
	const address = "https://image.example/a(1).png?signature=abc)#fragment"
	img := browserQuestionImage(1)
	img.URL = address
	option := 0
	second := img
	second.OptionIndex = &option
	req := model.SearchRequest{
		Question:         "函数图像 " + address + "，则（ ）",
		Options:          []string{"A. " + address + "。", "B. 图形"},
		QuestionEvidence: &model.QuestionEvidence{Version: 2, StemImages: []model.QuestionImageEvidence{img}, OptionImages: []model.QuestionImageEvidence{second}},
	}
	req.QuestionEvidence.PrepareImages()
	sources := questionAttachmentSources(req)
	if len(sources) != 1 || sources[0].address != address || !strings.Contains(sources[0].label, "选项 A") || len(sources[0].body) == 0 {
		t.Fatalf("text URL caused second retrieval, sources=%d", len(sources))
	}
	changed := browserQuestionImage(2)
	changed.URL = address
	req.QuestionEvidence.OptionImages[0] = changed
	req.QuestionEvidence.PrepareImages()
	if len(questionAttachmentSources(req)) != 2 {
		t.Fatal("different bytes at the same URL were collapsed")
	}
}

func TestBrowserImagesRejectHTMLFallback(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<p>login-marker</p>"))
	}))
	defer server.Close()
	req := model.SearchRequest{Question: "test", QuestionEvidence: &model.QuestionEvidence{Version: 2, StemImages: []model.QuestionImageEvidence{{URL: server.URL + "/1.png"}}}}
	parts, _, diag := (&ChatGptClient{}).buildAISearchPromptPartsWithOCRDetailed(context.Background(), req, server.Client())
	if len(diag) != 1 || diag[0].SentIndex != 0 || diag[0].FailureCode != "invalid_image" {
		t.Fatalf("bad diagnostics %+v", diag)
	}
	for _, part := range parts {
		if strings.Contains(part.Text, "login-marker") {
			t.Fatal("image host login response sent to AI")
		}
	}
}
