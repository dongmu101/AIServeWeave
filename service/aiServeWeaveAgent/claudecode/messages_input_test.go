package claudecode

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"AIServeWeave/common/runtime"
)

func TestContextEditingBeta(t *testing.T) {
	const beta = "context-management-2025-06-27"
	const thinking = `{"edits":[{"type":"clear_thinking_20251015","keep":"all"}]}`
	for _, tc := range []struct{ name, raw, before, after string }{
		{"omitted", "", "effort", "effort"},
		{"empty", `{"edits":[]}`, "effort", "effort," + beta},
		{"null", `{"edits":null}`, "effort", "effort"},
		{"compaction", `{"edits":[{"type":"compact_20260112"}]}`, "compact", "compact"},
		{"unknown", `{"edits":[{"type":"future"}]}`, "other", "other"},
		{"thinking", thinking, "effort", "effort," + beta},
		{"combined", `{"edits":[{"type":"compact_20260112"},{"type":"clear_tool_uses_20250919"}]}`, "compact", "compact," + beta},
		{"existing", thinking, beta + ",other", beta + ",other"},
		{"different version", thinking, "context-management-2099-01-01", "context-management-2099-01-01"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := withContextEditingBeta(strings.Split(tc.before, ","), json.RawMessage(tc.raw))
			if !slices.Equal(got, strings.Split(tc.after, ",")) {
				t.Fatalf("got %v, want %s", got, tc.after)
			}
		})
	}
}

func TestNativeSettingsSizeBoundary(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		inline     bool
	}{
		{"small", strings.Repeat("x", 128<<10), true},
		{"large history", strings.Repeat("x", 2<<20), false},
		{"escaped tool output", strings.Repeat("\"\\", 300<<10), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			extra := map[string]any{"stream": true, "model": "fixture", "messages": []any{map[string]string{"role": "user", "content": tc.text}}, "betas": []string{"feature-a"}}
			extra["system"] = "caller"
			extra["metadata"] = map[string]string{"user_id": "caller"}
			settings, err := nativeInputSettings(extra)
			if !tc.inline {
				var failure *runtime.RuntimeError
				if !errors.As(err, &failure) || failure.StatusCode != 413 || settings != nil {
					t.Fatalf("expected local rejection, got %v", err)
				}
				return
			}
			if err != nil || len(settings) > maxCLISettingsBytes {
				t.Fatalf("size=%d err=%v", len(settings), err)
			}
			var parsed struct{ Env map[string]string }
			var body map[string]json.RawMessage
			if json.Unmarshal(settings, &parsed) != nil || json.Unmarshal([]byte(parsed.Env["CLAUDE_CODE_EXTRA_BODY"]), &body) != nil || canonical(body) != canonical(extra) {
				t.Fatal("incomplete native settings")
			}
		})
	}
}

func TestSubscriptionCannotCountTokens(t *testing.T) {
	r := accountRuntime(t, "direct", t.TempDir())
	if _, ok := any(r).(runtime.MessagesTokenCounter); ok {
		t.Fatal("subscription exposes a token counter")
	}
	cfg := r.cfg
	cfg.CapabilityOverrides = map[runtime.Capability]runtime.SupportLevel{runtime.CapabilityMessagesTokenCount: runtime.SupportSupported}
	if claudeCapabilities(cfg)[runtime.CapabilityMessagesTokenCount].Level == runtime.SupportSupported {
		t.Fatal("count advertised without a count-only transport")
	}
}

func TestLocalCLIFailureIsBackendFailure(t *testing.T) {
	r := &Runtime{cfg: runtime.Config{ID: "fixture"}, logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	for _, cause := range []error{errMissingResult, errCLIExit, errCLIProtocol, errCLIResult, errUnsafeTools, errCLIStart, errProbeSetup} {
		var failure *runtime.RuntimeError
		if !errors.As(r.roundError(cause), &failure) || failure.Code != runtime.ErrorUpstream || failure.RuntimeID != "fixture" {
			t.Fatalf("local CLI failure incorrectly reported as client error: %+v", failure)
		}
	}
}

func nativeInputSettings(extra map[string]any) ([]byte, error) {
	settings, _, err := measuredNativeSettings(extra)
	return settings, err
}
