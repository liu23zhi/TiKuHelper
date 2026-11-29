package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/pkg/model"
)

const t26OwnedCorpusSHA = "96725cbf2184d50931d0bd470f1d6af70b056b2bc47cb74378b05665cb963860"

func TestT26OwnedAnswerWireCorpus(t *testing.T) {
	raw, err := os.ReadFile("testdata/t26-owned-answer-v1.json")
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(raw)) != t26OwnedCorpusSHA {
		t.Fatalf("frozen cross-repo corpus changed: %v", err)
	}
	type ownedAnswerCase struct {
		ID               string              `json:"id"`
		Request          model.SearchRequest `json:"request"`
		Raw              string              `json:"rawModelFixture"`
		TransportFailure bool                `json:"transportFailure"`
		Expect           struct {
			Answers   []string `json:"answers"`
			Legacy    string   `json:"legacyAnswer"`
			ErrorCode string   `json:"errorCode"`
		} `json:"expect"`
	}
	var corpus struct {
		Version string            `json:"version"`
		Cases   []ownedAnswerCase `json:"cases"`
	}
	if err := json.Unmarshal(raw, &corpus); err != nil || corpus.Version != "tiku-owned-answer/v1" || len(corpus.Cases) != 22 {
		t.Fatalf("unexpected corpus shape: %v", err)
	}
	type captured struct {
		ID       string `json:"id"`
		BodyUTF8 string `json:"bodyUtf8"`
		BodySHA  string `json:"bodySHA256"`
	}
	wired := struct {
		Version   string     `json:"version"`
		CorpusSHA string     `json:"corpusSHA256"`
		Cases     []captured `json:"cases"`
	}{Version: corpus.Version, CorpusSHA: t26OwnedCorpusSHA}
	// Additional provider-only review regressions. They do not change the
	// frozen shared corpus or its output bytes.
	rows := append([]ownedAnswerCase(nil), corpus.Cases...)
	for _, test := range []struct {
		id   string
		kind int
		raw  string
	}{
		{"review-partial-uncertainty", 2, `{"answers":["清","不确定","纸"]}`},
		{"review-conflicting-legacy-alias", 4, `{"answer":"甲","答案":"乙"}`},
		{"review-invalid-legacy-alias", 4, `{"answer":"甲","result":{"text":"乙"}}`},
		{"review-paired-json-wrapper-plain", 4, `<json>缺失关键数据</json>`},
		{"review-no-options-judgement-conflict", 3, `{"answers":["正确","错误"]}`},
		{"review-mismatched-label", 0, `{"answers":["A. 乙"]}`},
		{"review-zero-with-noisy-options", 2, `{"answers":["0"]}`},
		{"review-unsafe-single-slot", 0, `{"answers":["甲","无法回答"]}`},
		{"review-uncertain-punctuation", 0, `{"answers":["甲","不确定。"]}`},
		{"review-subjective-english", 4, `{"answers":["I am an owned synthetic example."]}`},
	} {
		row := ownedAnswerCase{ID: test.id, Request: model.SearchRequest{Question: "合成练习：证据不足或冲突。", Type: test.kind}, Raw: test.raw}
		row.Expect.ErrorCode = "NO_ANSWER"
		if test.kind == 0 {
			row.Request.Options = []string{"甲", "乙"}
		}
		if test.id == "review-zero-with-noisy-options" {
			row.Request.Options = []string{"编辑器字体设置", "边距"}
			row.Expect.ErrorCode, row.Expect.Answers, row.Expect.Legacy = "", []string{"0"}, "0"
		}
		if test.id == "review-subjective-english" {
			row.Request.Options = []string{"不相关的编辑器标签"}
			row.Expect.ErrorCode, row.Expect.Answers, row.Expect.Legacy = "", []string{"I am an owned synthetic example."}, "I am an owned synthetic example."
		}
		rows = append(rows, row)
	}
	for i, row := range rows {
		t.Run(row.ID, func(t *testing.T) {
			// This test's only model endpoint is owned. The input images are
			// deliberately absent fixtures, not downloaded real exercise media.
			mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/responses") {
					t.Errorf("unexpected request to fixture endpoint: %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
					return
				}
				prompt, err := io.ReadAll(r.Body)
				if err != nil {
					t.Errorf("reading local mock request: %v", err)
				}
				if !strings.Contains(string(prompt), "合成") {
					t.Error("not an owned synthetic prompt")
				}
				if row.ID == "legacy-json-alias" && !strings.Contains(string(prompt), "T26_OWNED_CUSTOM_TEXT") {
					t.Error("saved custom text was discarded")
				}
				if row.TransportFailure {
					http.Error(w, "owned synthetic transport failure", http.StatusBadRequest)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				delta, _ := json.Marshal(map[string]string{"delta": row.Raw})
				fmt.Fprintf(w, "event: response.output_text.delta\ndata: %s\n\n", delta)
				fmt.Fprint(w, "event: response.completed\ndata: {\"response\":{\"status\":\"completed\",\"usage\":{\"input_tokens\":1,\"output_tokens\":1,\"total_tokens\":2}}}\n\n")
			}))
			defer mock.Close()
			db := newSearchAccountConfigTestDB(t)
			custom := ""
			if row.ID == "legacy-json-alias" {
				custom = "T26_OWNED_CUSTOM_TEXT"
			}
			_, err := UpdateAISearchConfigWithDB(db, UpdateAISearchConfigInput{
				Enabled: true, BaseURL: mock.URL, APIKey: "owned-t26-fixture-not-a-credential", Model: "owned-synthetic-fixture", Prompt: custom,
			})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			result := SearchAIFallbackWithContext(ctx, db, row.Request)
			payload, err := json.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			if i < len(corpus.Cases) {
				wired.Cases = append(wired.Cases, captured{ID: row.ID, BodyUTF8: string(payload), BodySHA: fmt.Sprintf("%x", sha256.Sum256(payload))})
			}
			var got struct {
				Success bool `json:"success"`
				Result  *struct {
					Question string   `json:"question"`
					Answer   string   `json:"answer"`
					Answers  []string `json:"answers"`
				} `json:"result"`
				Error *AIFallbackError `json:"error"`
			}
			if err := json.Unmarshal(payload, &got); err != nil {
				t.Fatal(err)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(payload, &fields); err != nil {
				t.Fatal(err)
			}
			if row.Expect.ErrorCode != "" {
				if got.Success || fields["result"] != nil || got.Error == nil || string(got.Error.Code) != row.Expect.ErrorCode {
					t.Fatalf("want terminal %s with no result, got %s", row.Expect.ErrorCode, payload)
				}
				return
			}
			if !got.Success || fields["error"] != nil || got.Result == nil ||
				got.Result.Question != row.Request.Question || got.Result.Answer != row.Expect.Legacy ||
				!reflect.DeepEqual(got.Result.Answers, row.Expect.Answers) {
				t.Fatalf("want ordered %q and legacy %q, got %s", row.Expect.Answers, row.Expect.Legacy, payload)
			}
		})
	}
	if path := os.Getenv("T26_CAPTURE_OWNED_WIRE_PATH"); !t.Failed() && path != "" {
		payload, err := json.MarshalIndent(wired, "", "  ")
		if err == nil {
			err = os.WriteFile(path, append(payload, '\n'), 0600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}
