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
