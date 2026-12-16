package scheduler

import (
	"testing"
	"time"

	"AIServeWeave/common/cliusagestatus"
	"AIServeWeave/common/runtime"
)

func TestEstimatedDelayCannotIdentifyAccountWindow(t *testing.T) {
	now := time.Unix(1800000000, 0)
	account := &cliusagestatus.Account{Kind: runtime.KindClaude, Status: "ready", Windows: []cliusagestatus.Window{{Name: "seven_day", UsedPercent: 84, ResetsAt: now.Add(time.Minute)}}}
	for _, tc := range []struct {
		tag   string
		spent bool
		want  int
	}{
		{runtime.ClaudeTemporaryLimit, false, 0}, {string(runtime.QuotaBackoff), false, 0},
		{runtime.ClaudeResetLimit, false, 1}, {string(runtime.QuotaReset), false, 1},
		{runtime.ClaudeTemporaryLimit, true, 1},
	} {
		if tc.spent {
			account.Windows[0].UsedPercent = 100
		}
		e := &runtime.RuntimeError{Kind: runtime.KindClaude, Operation: "messages", Code: runtime.ErrorRateLimited, Message: tc.tag, RetryAfter: 5 * time.Second}
		wait, ok := rateLimitedError(e)
		if !ok || wait != 5*time.Second {
			t.Fatal("lost per-model cooldown")
		}
		windows := refusingWindows(account, runtime.KindClaude, "claude-opus-5-5", quotaResetHint(e, wait), now)
		if len(windows) != tc.want {
			t.Errorf("%s: got %d matching windows, want %d", tc.tag, len(windows), tc.want)
		}
	}
}

func TestManagedCLICooldownCannotBeClearedByAnOlderSuccess(t *testing.T) {
	for _, kind := range []runtime.Kind{runtime.KindCodex, runtime.KindAntigravity, runtime.KindGeminiCLI} {
		c := Candidate{Kind: kind, NodeID: "node", RuntimeID: "cli", Model: "m"}
		r := newBreakerRegistry(3, time.Second, time.Minute, newRecorder(nil))
		now := time.Unix(1800000000, 0)
		failure := &runtime.RuntimeError{Code: runtime.ErrorRateLimited, Message: runtime.CLITemporaryLimit, RetryAfter: time.Minute, Retryable: true}
		err := dispatchFailure(c, failure)
		if allowRetry(c, err, true) || quotaResetHint(err, time.Minute) != 0 {
			t.Fatalf("unsafe fallback: %s", kind)
		}
		r.record(c, err, now)
		r.record(c, nil, now.Add(time.Second))
		if d, ok := r.limited(c, now.Add(time.Second)); !ok || d != 59*time.Second {
			t.Fatalf("%s: %v %v", kind, d, ok)
		}
		if _, ok := r.limited(c, now.Add(time.Minute)); ok {
			t.Fatal("expired hold")
		}
		failure.Message = runtime.CLIResetLimit
		if quotaResetHint(dispatchFailure(c, failure), time.Minute) != time.Minute {
			t.Fatal("lost verified reset")
		}
		if !allowRetry(c, dispatchFailure(c, runtime.ErrNotDelivered), false) {
			t.Fatal("known undelivered request blocked")
		}
		var cooled cooledCandidates
		if cooled.heldBeforeStart(err) {
			t.Fatal("upstream refusal treated as preflight")
		}
		failure.Message = string(runtime.QuotaBackoff)
		if !cooled.heldBeforeStart(dispatchFailure(c, failure)) {
			t.Fatal("preflight should skip candidate")
		}
	}
}
