package search

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	pkgerrors "github.com/itihey/tikuAdapter/pkg/errors"
	"github.com/itihey/tikuAdapter/pkg/model"
)

type channelResponseTransport func(*http.Request) (*http.Response, error)

func (rt channelResponseTransport) RoundTrip(r *http.Request) (*http.Response, error) { return rt(r) }

// Exercise the configured Resty retry policy and the final response decoder
// without contacting the upstream. A rate-limited lookup is never a miss.
func TestIcodefBusinessFlowIsNotAnEmptyAnswer(t *testing.T) {
	for _, tc := range []struct {
		name     string
		status   int
		payload  string
		attempts int
		want     error
	}{
		{"HTTP flow", 429, `{}`, 1, pkgerrors.ErrTargetAPIFlow},
		{"daily limit", 200, `{"code":429,"msg":"触发流控限制，IP超出每日限额","data":""}`, 1, pkgerrors.ErrTargetAPIFlow},
		{"flow code", 200, `{"code":429}`, 1, pkgerrors.ErrTargetAPIFlow},
		{"retry exhausted", 200, `{"code":0,"msg":"触发流控限制"}`, 2, pkgerrors.ErrTargetAPIFlow},
		{"authentication", 200, `{"code":401,"msg":"登录失效"}`, 1, pkgerrors.ErrTargetServerError},
		{"backend failure", 200, `{"code":503}`, 1, pkgerrors.ErrTargetServerError},
		{"miss", 200, `{"code":0,"msg":"暂无答案"}`, 1, pkgerrors.ErrTargetNoAnswer},
		{"answer", 200, `{"code":1,"data":"甲#乙"}`, 1, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var attempts int
			client := (&IcodefClient{Enable: true, Token: "synthetic"}).getHTTPClient()
			client.SetRetryWaitTime(time.Millisecond).SetTransport(channelResponseTransport(func(r *http.Request) (*http.Response, error) {
				attempts++
				return &http.Response{StatusCode: tc.status, Request: r, Body: io.NopCloser(strings.NewReader(tc.payload)), Header: http.Header{"Content-Type": {"application/json"}}}, nil
			}))
			answers, err := queryIcodef(client, model.SearchRequest{Question: "测试"})
			if !errors.Is(err, tc.want) || attempts != tc.attempts {
				t.Fatalf("attempts=%d err=%v, want %d %v", attempts, err, tc.attempts, tc.want)
			}
			if tc.want == nil && (len(answers) != 1 || strings.Join(answers[0], "#") != "甲#乙") {
				t.Fatalf("valid answer lost: %v", answers)
			}
		})
	}
}

func TestModelClientDoesNotFollowCredentialedRedirect(t *testing.T) {
	client := (&ChatGptClient{}).getHTTPClient().GetClient()
	calls := 0
	client.Transport = channelResponseTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: http.StatusTemporaryRedirect, Header: http.Header{"Location": {"https://other.fixture.invalid/answer"}}, Request: r, Body: http.NoBody}, nil
	})
	req, err := http.NewRequest(http.MethodPost, "https://model.fixture.invalid/answer", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer fixture")
	response, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if calls != 1 || response.StatusCode != http.StatusTemporaryRedirect {
		t.Fatalf("unexpected redirects: calls=%d status=%d", calls, response.StatusCode)
	}
}
