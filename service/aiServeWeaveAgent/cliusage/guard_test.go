package cliusage

import (
	"context"
	"testing"
	"time"

	"AIServeWeave/common/runtime"
)

func testQuotaMonitor() (*Monitor, *usageClock) {
	clock := &usageClock{now: time.Unix(1800000000, 0)}
	read := func(context.Context) (Account, error) { return Account{}, nil }
	m := NewMonitor(clock, []Provider{
		{RuntimeID: "a", Kind: runtime.KindClaude, Source: "first", Read: read},
		{RuntimeID: "b", Kind: runtime.KindClaude, Source: "second", Read: read},
		{RuntimeID: "other", Kind: runtime.KindCodex, Read: read},
	})
	return m, clock
}

func TestClaudeTemporaryBackoff(t *testing.T) {
	m, c := testQuotaMonitor()
	for _, seconds := range []int{5, 10, 20, 30, 30} {
		m.Refused("a", "opus", time.Time{})
		m.Refused("a", "opus", time.Time{})
		wait, held := m.Hold("a", "opus")
		if !held || wait != time.Duration(seconds)*time.Second {
			t.Fatalf("wait=%s, want %ds", wait, seconds)
		}
		if _, ok := m.Hold("a", "haiku"); ok {
			t.Fatal("other model held")
		}
		if _, ok := m.Hold("b", "opus"); ok {
			t.Fatal("other account held")
		}
		c.now = c.now.Add(wait)
	}
	m.Refused("other", "model", time.Time{})
	if wait, _ := m.Hold("other", "model"); wait != time.Minute {
		t.Fatalf("non-Claude guard changed: %s", wait)
	}
}

func TestClaudeSuccessResetsOnlyRecoveredModel(t *testing.T) {
	m, c := testQuotaMonitor()
	for _, key := range [][2]string{{"a", "opus"}, {"a", "haiku"}, {"b", "opus"}} {
		m.Refused(key[0], key[1], time.Time{})
	}
	c.now = c.now.Add(70 * time.Second)
	for range 43 {
		m.Succeeded("a", "opus", c.now)
		c.now = c.now.Add(6 * time.Second)
	}
	for _, tc := range []struct {
		id, model string
		want      time.Duration
	}{
		{"a", "opus", 5 * time.Second}, {"a", "haiku", 10 * time.Second}, {"b", "opus", 10 * time.Second},
	} {
		m.Refused(tc.id, tc.model, time.Time{})
		if got, _ := m.Hold(tc.id, tc.model); got != tc.want {
			t.Errorf("%s/%s wait %s, want %s", tc.id, tc.model, got, tc.want)
		}
	}
}

func TestClaudeLateSuccessAndConfirmedLimits(t *testing.T) {
	m, c := testQuotaMonitor()
	started := c.now
	m.Refused("a", "opus", time.Time{})
	m.Succeeded("a", "opus", started)
	if wait, why := m.HoldDetails("a", "opus"); wait != 5*time.Second || why != runtime.QuotaBackoff {
		t.Fatal(wait, why)
	}
	c.now = c.now.Add(6 * time.Second)
	m.Succeeded("a", "opus", started) // older in-flight request finished after the hold
	m.Refused("a", "opus", time.Time{})
	if wait, _ := m.Hold("a", "opus"); wait != 10*time.Second {
		t.Fatal(wait)
	}
	m.Refused("a", "", c.now.Add(time.Hour))
	m.Succeeded("a", "opus", c.now)
	if wait, why := m.HoldDetails("a", "opus"); wait != time.Hour || why != runtime.QuotaReset {
		t.Fatal(wait, why)
	}
	m.accounts[0].Status = "ready"
	m.accounts[0].Windows = []Window{{Name: "seven_day", UsedPercent: 100, ResetsAt: c.now.Add(2 * time.Hour)}}
	if wait, why := m.HoldDetails("a", "haiku"); wait != 2*time.Hour || why != runtime.QuotaSpent {
		t.Fatal(wait, why)
	}
}

func TestClaudeBackoffDoesNotSurviveAccountChange(t *testing.T) {
	m, c := testQuotaMonitor()
	m.Refused("a", "opus", time.Time{})
	p := m.providers[0]
	p.Source = "new"
	m.Replace([]Provider{p})
	if _, held := m.Hold("a", "opus"); held {
		t.Fatal("new account inherited hold")
	}
	m.Refused("a", "opus", c.now.Add(-time.Hour))
	if wait, _ := m.Hold("a", "opus"); wait != 5*time.Second {
		t.Fatal(wait)
	}
}

func TestClaudeExplicitResetSurvivesPartialUsage(t *testing.T) {
	m, c := testQuotaMonitor()
	m.Refused("a", "opus", c.now.Add(15*time.Minute))
	c.now = c.now.Add(3 * time.Minute)
	// Weekly quota remaining says nothing about a different, missing window.
	m.accounts[0].Status = "ready"
	m.accounts[0].CheckedAt = c.now
	m.accounts[0].Windows = []Window{{Name: "seven_day", UsedPercent: 84, ResetsAt: c.now.Add(time.Hour)}}
	if wait, why := m.HoldDetails("a", "opus"); wait != 12*time.Minute || why != runtime.QuotaReset {
		t.Fatalf("explicit reset lost: %s %s", wait, why)
	}
	c.now = c.now.Add(12 * time.Minute)
	if _, held := m.Hold("a", "opus"); held {
		t.Fatal("hold persisted beyond upstream reset")
	}
}

func TestClaudeConcurrentRefusalAndSuccess(t *testing.T) {
	m, c := testQuotaMonitor()
	started := c.now
	m.Refused("a", "opus", time.Time{})
	c.now = c.now.Add(6 * time.Second)
	done := make(chan struct{}, 24)
	for range cap(done) {
		go func() {
			defer func() { done <- struct{}{} }()
			m.Succeeded("a", "opus", started)
			m.Refused("a", "opus", time.Time{})
			if wait, why := m.HoldDetails("a", "opus"); wait != 10*time.Second || why != runtime.QuotaBackoff {
				t.Errorf("concurrent retry changed hold: %s %s", wait, why)
			}
		}()
	}
	for range cap(done) {
		<-done
	}
}

func TestCodexAccountRecoveryDoesNotClearImageBackoff(t *testing.T) {
	m, c := testQuotaMonitor()
	m.Refused("other", "codex-image", time.Time{})
	if _, held := m.Hold("other", "chat"); held {
		t.Fatal("image refusal blocked chat")
	}
	m.Refused("other", "", time.Time{})
	m.Refused("other", "", time.Time{})
	if wait, held := m.Hold("other", "chat"); !held || wait != time.Minute {
		t.Fatalf("account delay: %v", wait)
	}
	m.Succeeded("other", "", c.now.Add(-time.Second))
	c.now = c.now.Add(time.Minute)
	m.Refused("other", "", time.Time{})
	if wait, _ := m.Hold("other", "chat"); wait != 2*time.Minute {
		t.Fatalf("streak lost, wait=%v", wait)
	}
	c.now = c.now.Add(2 * time.Minute)
	m.Succeeded("other", "", c.now)
	m.Refused("other", "", time.Time{})
	m.Refused("other", "codex-image", time.Time{})
	if wait, _ := m.Hold("other", "chat"); wait != time.Minute {
		t.Fatalf("account streak not cleared: %v", wait)
	}
	if wait, _ := m.Hold("other", "codex-image"); wait != 2*time.Minute {
		t.Fatalf("image streak lost: %v", wait)
	}
}
