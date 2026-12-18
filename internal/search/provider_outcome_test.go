package search

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/itihey/tikuAdapter/pkg/model"
)

func TestAIProviderBillingOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name           string
		err            error
		timeout, known bool
	}{
		{"deadline", fmt.Errorf("stream failed: %w", context.DeadlineExceeded), true, false},
		{"typed transport timeout", &net.DNSError{IsTimeout: true}, true, false},
		{"first token deadline", errAISearchFirstTokenTimeout, true, false},
		{"stream timeout", &AIUpstreamError{Stage: "tool_stream", StatusCode: 200, cause: context.DeadlineExceeded}, true, false},
		{"SSE timeout", &aiResponsesUpstreamError{Code: "request_timeout"}, true, false},
		{"SSE rate limit", &aiResponsesUpstreamError{Code: "rate_limit_exceeded"}, false, true},
		{"SSE refusal", &aiResponsesUpstreamError{Code: "invalid_prompt"}, false, true},
		{"request rejected", &AIUpstreamError{Stage: "tool_http", StatusCode: 401}, false, true},
		{"before queue dispatch", &AIUpstreamError{Stage: "queue", cause: context.Canceled}, false, true},
		{"broken stream", &AIUpstreamError{Stage: "stream", StatusCode: 200, cause: io.ErrUnexpectedEOF}, false, false},
		{"untrusted message", errors.New("context deadline exceeded 429 request_timeout"), false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if AIProviderTimeout(tc.err) != tc.timeout || KnownNoChargeFailure(tc.err) != tc.known {
				t.Fatalf("unexpected outcome for %v", tc.err)
			}
		})
	}
}

func TestAIProviderBillingTracksRetries(t *testing.T) {
	t.Setenv("TIKU_ALLOW_PRIVATE_OUTBOUND", "true")
	for _, tc := range []struct {
		name        string
		first, last int
		unknown     bool
	}{
		{"timeout then success", 408, 200, false},
		{"retry timed out", 429, 408, false},
		{"prior unconfirmed attempt", 503, 408, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				status := tc.last
				if calls.Add(1) == 1 {
					status = tc.first
				}
				if status == 200 {
					writeOpenAIStyleStream(w, `{"answers":["可用答案"]}`)
					return
				}
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(status)
				if status == 503 {
					_, _ = io.WriteString(w, `{"error":{"code":"server_error"}}`)
				}
			}))
			defer server.Close()
			client := &ChatGptClient{Enable: true, BaseURL: server.URL, APIKey: "fixture", Model: "fixture", MaxAISearchRetries: 2}
			answers, usage, err := client.SearchAnswerWithUsage(model.SearchRequest{Question: "测试", Type: 4})
			if calls.Load() != 2 || usage.UncertainDispatch != tc.unknown {
				t.Fatalf("attempts=%d uncertain=%v err=%v", calls.Load(), usage.UncertainDispatch, err)
			}
			if tc.last == 200 {
				if err != nil || len(answers) != 1 || usage.TotalTokens == 0 {
					t.Fatalf("valid retry lost: answers=%v tokens=%d err=%v", answers, usage.TotalTokens, err)
				}
			} else if !AIProviderTimeout(err) || len(answers) != 0 {
				t.Fatalf("expected terminal timeout, got answers=%v err=%v", answers, err)
			}
		})
	}
}
