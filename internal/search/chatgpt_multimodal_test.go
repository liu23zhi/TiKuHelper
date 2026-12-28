package search

import (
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

// Check the actual Responses payload. A URL in the prompt alone does not
// mean that the corresponding option was delivered as an image.
func TestMultimodalOptionImagesReachModel(t *testing.T) {
	for _, route := range []string{AISearchRouteNormal, AISearchRouteDeepNative, AISearchRouteDeepMCP} {
		t.Run(route, func(t *testing.T) {
			var downloads, requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					downloads.Add(1)
					w.Header().Set("Content-Type", "image/png")
					_, _ = w.Write(makeTransparentFormulaImage(400+int(r.URL.Path[1]-'0'), 26))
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
				for _, msg := range payload.Input {
					if msg.Role == "user" && len(msg.Content) > 0 && msg.Content[0] == '[' {
						if err := json.Unmarshal(msg.Content, &parts); err != nil {
							t.Error(err)
						}
					}
				}
				count := 0
				var text strings.Builder
				for _, part := range parts {
					text.WriteString(part.Text)
					if part.Type != "input_image" {
						continue
					}
					count++
					data := strings.TrimPrefix(part.ImageURL, "data:image/png;base64,")
					img, err := png.DecodeConfig(base64.NewDecoder(base64.StdEncoding, strings.NewReader(data)))
					if err != nil || img.Width != 400+count {
						t.Errorf("wrong image at position %d: width=%d err=%v", count, img.Width, err)
					}
				}
				if count != 5 || !strings.Contains(text.String(), "图五为：http://"+r.Host+"/5.png") || strings.Contains(text.String(), "OCR辅助识别结果") {
					t.Errorf("images=%d; prompt=%s", count, text.String())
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
			client := &ChatGptClient{Enable: true, BaseURL: server.URL + "/v1", APIKey: "synthetic", Model: "synthetic", SearchTool: &testAISearchTool{}, MaxAISearchModelCalls: 3, MaxAISearchRetries: 1}
			stem := server.URL + "/1.png"
			evidence := &model.QuestionEvidence{StemImages: []model.QuestionImageEvidence{{URL: stem}}}
			req := model.SearchRequest{Question: "题干 " + stem, Type: 0, DeepThinking: route != AISearchRouteNormal, QuestionEvidence: evidence}
			for i := range 4 {
				u := fmt.Sprintf("%s/%d.png", server.URL, i+2)
				req.Options = append(req.Options, u)
				evidence.OptionImages = append(evidence.OptionImages, model.QuestionImageEvidence{URL: u, Index: i})
			}
			_, usage, err := client.SearchAnswerWithUsage(req)
			want := int32(1)
			if route == AISearchRouteDeepNative {
				want = 2
			}
			if route == AISearchRouteDeepMCP {
				want = 3
			}
			if err != nil || usage.Route != route || downloads.Load() != 5 || requests.Load() != want || len(usage.OCRCalls) != 0 || len(usage.Attachments) != 5 || usage.Attachments[4].SentIndex != 5 {
				t.Fatalf("err=%v route=%s downloads=%d requests=%d OCR=%d attachments=%+v", err, usage.Route, downloads.Load(), requests.Load(), len(usage.OCRCalls), usage.Attachments)
			}
		})
	}
}

func TestMultimodalMissingOptionKeepsOriginalNumber(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/3.png" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(makeTransparentFormulaImage(400, 26))
	}))
	defer server.Close()
	client := &ChatGptClient{OCRProvider: func(_ context.Context, _, name, _ string, _ []byte) (string, error) { return name, nil }}
	req := model.SearchRequest{Question: server.URL + "/1.png"}
	for i := 2; i <= 7; i++ {
		req.Options = append(req.Options, fmt.Sprintf("%s/%d.png", server.URL, i))
	}
	parts, calls, diag := client.buildAISearchToolPromptPartsWithOCRDetailed(context.Background(), req, server.Client())
	if len(diag) != 7 || diag[2].SentIndex != 0 || diag[4].SentIndex != 4 || diag[6].SentIndex != 6 || len(calls) != 6 || calls[3].SourceIndex != 5 ||
		!strings.Contains(parts[len(parts)-2].Text, "图三下载失败") || !strings.Contains(parts[len(parts)-1].Text, "图五 OCR：5.png") {
		t.Fatalf("lost original numbering: diag=%+v calls=%+v", diag, calls)
	}
}

func TestMultimodalAttachmentBudget(t *testing.T) {
	var downloads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		downloads.Add(1)
		if r.URL.Path == "/large.html" {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write(make([]byte, aiSearchMinAttachmentCost+1))
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(makeTransparentFormulaImage(400, 26))
	}))
	defer server.Close()
	urls := []string{server.URL + "/1.png", server.URL + "/2.png", server.URL + "/3.png"}
	items, diag := downloadAISearchAttachmentResultsDetailed(context.Background(), server.Client(), urls, 2*aiSearchMinAttachmentCost)
	if downloads.Load() != 2 || len(items) != 2 || len(diag) != 3 || diag[2].SourceIndex != 3 || diag[2].SentIndex != 0 || diag[2].FailureCode != "attachment_budget" || !strings.Contains(buildAISearchAttachmentReferences(urls, items, diag), "图三超出附件预算") {
		t.Fatalf("unexpected budget result: downloads=%d diag=%+v", downloads.Load(), diag)
	}
	// The second attachment fits individually, but exceeds the remaining
	// budget after the first image. Its completion order cannot evict the first.
	urls[1] = server.URL + "/large.html"
	items, diag = downloadAISearchAttachmentResultsDetailed(context.Background(), server.Client(), urls, 2*aiSearchMinAttachmentCost)
	if downloads.Load() != 4 || len(items) != 1 || items[0].sourceIndex != 1 || diag[1].FailureCode != "attachment_budget" || diag[2].FailureCode != "attachment_budget" {
		t.Fatalf("incorrect cumulative attachment limit: %+v", diag)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	items, diag = downloadAISearchAttachmentResultsDetailed(ctx, server.Client(), urls, aiSearchAttachmentBudget)
	if downloads.Load() != 4 || len(items) != 0 || len(diag) != 3 || diag[0].FailureCode != "canceled" {
		t.Fatalf("cancellation ignored: %+v", diag)
	}
}
