package search

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync/atomic"

	pkgerrors "github.com/itihey/tikuAdapter/pkg/errors"
)

// A pre-dispatch failure or an explicit rejection is still an error for the
// caller. Carry the financial distinction without changing public diagnostics.
type confirmedNoCharge struct{ error }

func (e *confirmedNoCharge) Unwrap() error { return e.error }

func noChargeFailure(err error) error {
	if err == nil || KnownNoChargeFailure(err) {
		return err
	}
	return &confirmedNoCharge{err}
}

func rejectedWithoutExecution(status int) bool {
	switch status {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusPaymentRequired, http.StatusForbidden, http.StatusNotFound,
		http.StatusMethodNotAllowed, http.StatusRequestEntityTooLarge, http.StatusUnsupportedMediaType,
		http.StatusUnprocessableEntity, http.StatusTooManyRequests:
		return true
	}
	return false
}

// KnownNoChargeFailure is intentionally conservative for untyped errors,
// including timeouts, malformed responses and unacknowledged submissions.
func KnownNoChargeFailure(err error) bool {
	var confirmed *confirmedNoCharge
	if errors.As(err, &confirmed) || errors.Is(err, pkgerrors.ErrTargetAPIFlow) || errors.Is(err, pkgerrors.ErrTokenRequired) || errors.Is(err, pkgerrors.ErrTargetNoAnswer) {
		return true
	}
	// A 200 SSE stream may still carry a structured provider rejection.
	var event *aiResponsesUpstreamError
	if errors.As(err, &event) {
		switch strings.ToLower(event.Code) {
		case "rate_limit_exceeded", "insufficient_quota", "invalid_api_key", "invalid_prompt", "content_policy_violation", "safety_policy_violation":
			return true
		}
		if strings.EqualFold(event.Type, "rate_limit_error") {
			return true
		}
	}
	var upstream *AIUpstreamError
	if errors.As(err, &upstream) {
		switch upstream.Stage {
		case "queue", "request", "tool_queue", "tool_request":
			return true
		case "http", "tool_http", "context_compression_http":
			return rejectedWithoutExecution(upstream.StatusCode)
		}
	}
	return false
}

// AI timeouts are terminal failed attempts. Preserve any measured costs,
// but do not leave a reservation open merely because usage is missing.
// Other channels still apply their own transport-failure policy.
func AIProviderTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errAISearchFirstTokenTimeout) {
		return true
	}
	var event *aiResponsesUpstreamError
	if errors.As(err, &event) {
		switch strings.ToLower(event.Code) {
		case "timeout", "request_timeout", "gateway_timeout":
			return true
		}
	}
	var upstream *AIUpstreamError
	if errors.As(err, &upstream) && (upstream.StatusCode == http.StatusRequestTimeout || upstream.StatusCode == http.StatusGatewayTimeout) {
		return true
	}
	var failure net.Error
	return errors.As(err, &failure) && failure.Timeout()
}

// Observe the HTTP request, not just the call to Do: URL, DNS and TLS errors
// can all occur before any bytes of the provider request have been sent.
func observeWrites(ctx context.Context, written *atomic.Bool) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		WroteHeaders: func() { written.Store(true) },
		WroteRequest: func(httptrace.WroteRequestInfo) { written.Store(true) },
	})
}

// Shared only by attempts for one question (including model fallback,
// summary requests, native tools and MCP). A later denial cannot settle an
// earlier unanswered request.
type modelAttempts struct {
	sent      atomic.Bool
	uncertain atomic.Bool
}

func (in *ChatGptClient) doModelRequest(req *http.Request) (*http.Response, error) {
	client := in.getHTTPClient().GetClient()
	if in.attempts == nil {
		return client.Do(req)
	}
	var sent atomic.Bool
	resp, err := client.Do(req.WithContext(observeWrites(req.Context(), &sent)))
	if resp != nil || sent.Load() {
		in.attempts.sent.Store(true)
	} else if err != nil {
		err = noChargeFailure(err)
	}
	return resp, err
}
