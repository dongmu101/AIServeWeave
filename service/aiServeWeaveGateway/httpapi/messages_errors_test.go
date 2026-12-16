package httpapi

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"AIServeWeave/common/runtime"
	"AIServeWeave/common/tunnelwire"
)

func TestMessagesRejectionSurvivesTunnel(t *testing.T) {
	for _, tc := range []struct {
		name, message string
		exposed       bool
	}{
		{"thinking", "capability_rejected: thinking_type:adaptive", true},
		{"disabled", "capability_rejected: thinking_type:disabled", true},
		{"disabled with private suffix", "capability_rejected: thinking_type:disabled PRIVATE_MARKER", false},
		{"context", "context_management: Extra inputs are not permitted", true},
		{"beta", "capability_rejected: beta_header:future-feature-2099-01-01", true},
		{"private suffix", "capability_rejected: thinking_signature PRIVATE_MARKER", false},
		{"unknown token", "capability_rejected: PRIVATE_MARKER", false},
		{"invalid beta", "capability_rejected: beta_header:PRIVATE_MARKER\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cause := &runtime.RuntimeError{Code: runtime.ErrorCapability, Kind: runtime.KindClaude, Operation: "messages", Message: tc.message}
			err := tunnelwire.ErrorFromProto(tunnelwire.ErrorToProto(cause))
			var logs strings.Builder
			status, _, _, message := dispatchErrorDetails(slog.New(slog.NewTextHandler(&logs, nil)), err)
			if strings.Contains(logs.String(), "PRIVATE_MARKER") || strings.Contains(logs.String(), "future-feature") {
				t.Fatal("raw rejection reached logs")
			}
			if tc.name == "context" && !strings.Contains(logs.String(), "rejection=context_management") {
				t.Fatal("missing context rejection detail")
			}
			if status != 400 || (tc.exposed && message != tc.message) || (!tc.exposed && strings.Contains(message, "PRIVATE_MARKER")) {
				t.Fatalf("status/message=%d/%q, exposed=%t", status, message, tc.exposed)
			}
		})
	}
}

func TestMessagesCooldownLogs(t *testing.T) {
	for op, stage := range map[string]string{"schedule": "gateway_cooldown", "messages": "agent"} {
		var logs strings.Builder
		err := &runtime.RuntimeError{Kind: runtime.KindClaude, Operation: op, Code: runtime.ErrorRateLimited, RetryAfter: 1500 * time.Millisecond, Message: "private-marker"}
		status, _, _, message := dispatchErrorDetails(slog.New(slog.NewTextHandler(&logs, nil)), err)
		if status != 429 || !strings.Contains(message, "retry in 2s") || strings.Contains(message, "private-marker") ||
			!strings.Contains(logs.String(), "stage="+stage) || !strings.Contains(logs.String(), "retry_after_ms=1500") || strings.Contains(logs.String(), "private-marker") {
			t.Fatalf("status=%d log=%s", status, &logs)
		}
	}
}

func TestClaudeLimitAcrossTunnel(t *testing.T) {
	for _, tc := range []struct {
		name, op, tag, want string
		code                runtime.ErrorCode
		wait                time.Duration
		seconds             string
	}{
		{"no reset", "messages", runtime.ClaudeTemporaryLimit, "temporarily rate limited", runtime.ErrorRateLimited, 5 * time.Second, "5"},
		{"reset", "messages", runtime.ClaudeResetLimit, "upstream rate limit", runtime.ErrorRateLimited, time.Minute, "60"},
		{"agent backoff", "messages", string(runtime.QuotaBackoff), "agent backoff", runtime.ErrorRateLimited, 4200 * time.Millisecond, "5"},
		{"agent reset", "messages", string(runtime.QuotaReset), "waiting for the upstream reset", runtime.ErrorRateLimited, time.Minute, "60"},
		{"spent", "messages", string(runtime.QuotaSpent), "quota exhausted", runtime.ErrorRateLimited, time.Hour, "3600"},
		{"gateway", "schedule", "private-marker", "gateway cooldown", runtime.ErrorRateLimited, time.Millisecond, "1"},
		{"capacity", "messages", "private-marker", "capacity", runtime.ErrorBackpressure, 0, "1"},
		{"old agent", "messages", "private-marker", "rate limited", runtime.ErrorRateLimited, 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tunnelwire.ErrorFromProto(tunnelwire.ErrorToProto(&runtime.RuntimeError{Code: tc.code, Kind: runtime.KindClaude, Operation: tc.op, Message: tc.tag, RetryAfter: tc.wait}))
			for _, write := range []func(http.ResponseWriter, *slog.Logger, error){handleAnthropicDispatchError, handleDispatchError} {
				var logs strings.Builder
				w := httptest.NewRecorder()
				write(w, slog.New(slog.NewTextHandler(&logs, nil)), err)
				body := w.Body.String()
				if w.Code != 429 || w.Header().Get("Retry-After") != tc.seconds || !strings.Contains(body, tc.want) || !strings.Contains(body, "rate_limit_error") || strings.Contains(body+logs.String(), "private-marker") || tc.seconds != "" && !strings.Contains(body, "retry in "+tc.seconds+"s") {
					t.Errorf("status %d, retry %q, body %s", w.Code, w.Header().Get("Retry-After"), body)
				}
			}
		})
	}
}

func TestToolDeliverySurvivesTunnel(t *testing.T) {
	for _, state := range []runtime.ToolDelivery{runtime.ToolDeliveryUnknown, runtime.ToolNotApplied, runtime.ToolApplied, 99} {
		err := &runtime.RuntimeError{Code: runtime.ErrorRateLimited, Kind: runtime.KindClaude, Operation: "messages", Message: runtime.ClaudeTemporaryLimit, RetryAfter: time.Second, ToolDelivery: state}
		got := tunnelwire.ErrorFromProto(tunnelwire.ErrorToProto(err))
		if messagesNotApplied(got) != (state == runtime.ToolNotApplied) {
			t.Fatalf("incorrect lease behavior for delivery %v", state)
		}
	}
}

func TestNativeDispatchDetailPrivacy(t *testing.T) {
	note := new(requestLogNote)
	w := &requestLogWriter{statusWriter: &statusWriter{ResponseWriter: httptest.NewRecorder()}, note: note}
	noteDispatchError(w, "upstream_error", &runtime.RuntimeError{Kind: runtime.KindClaude, Operation: "messages", Message: "PRIVATE_MARKER", Code: runtime.ErrorUpstream})
	if !note.claude || strings.Contains(note.detail, "PRIVATE_MARKER") {
		t.Fatal("raw error in search log")
	}
}

func TestNativeErrorStatuses(t *testing.T) {
	for _, tc := range []struct {
		from, to int
		kind     string
	}{
		{529, 529, "overloaded_error"}, {401, 503, "api_error"}, {403, 503, "api_error"}, {500, 502, "api_error"},
	} {
		var logs strings.Builder
		err := &runtime.RuntimeError{Code: runtime.ErrorUpstream, Kind: runtime.KindClaude, Operation: "messages", StatusCode: tc.from, Message: "PRIVATE_MARKER"}
		status, kind, _, message := dispatchErrorDetails(slog.New(slog.NewTextHandler(&logs, nil)), tunnelwire.ErrorFromProto(tunnelwire.ErrorToProto(err)))
		if status != tc.to || kind != tc.kind || strings.Contains(logs.String()+message, "PRIVATE_MARKER") {
			t.Errorf("status %d -> %d %s", tc.from, status, kind)
		}
	}
}
