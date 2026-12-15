package httpapi

import (
	"log/slog"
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
		if status != 429 || message != "no node had capacity for this request; retry shortly" ||
			!strings.Contains(logs.String(), "stage="+stage) || !strings.Contains(logs.String(), "retry_after_ms=1500") || strings.Contains(logs.String(), "private-marker") {
			t.Fatalf("status=%d log=%s", status, &logs)
		}
	}
}
