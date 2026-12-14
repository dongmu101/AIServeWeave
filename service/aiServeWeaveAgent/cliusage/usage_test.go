package cliusage

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"AIServeWeave/common/runtime"
)

// TestMonitorCachesAndExpires exercises real refreshes without advancing wall time.
// TestMonitorCachesAndExpires 不推进真实时间，验证刷新缓存与过期处理。
func TestMonitorCachesAndExpires(t *testing.T) {
	now := time.Unix(1800000000, 0)
	clock := &usageClock{now: now}
	var calls atomic.Int32
	m := NewMonitor(clock, []Provider{{Kind: runtime.KindCodex, Read: func(context.Context) (Account, error) {
		calls.Add(1)
		return Account{Windows: []Window{{Name: "primary", UsedPercent: 25, ResetsAt: now.Add(time.Hour)}}}, nil
	}}})
	if got := m.Snapshot(); len(got) != 1 || got[0].Status != "pending" {
		t.Fatalf("snapshot=%+v, want one pending account", got)
	}
	m.Refresh(t.Context())
	m.Refresh(t.Context())
	got := m.Snapshot()
	if calls.Load() != 1 || got[0].Status != "ready" || got[0].Windows[0].UsedPercent != 25 {
		t.Fatalf("calls=%d snapshot=%+v, want one query and 25%% used", calls.Load(), got)
	}
	got[0].Windows[0].UsedPercent = 99
	if got := m.Snapshot()[0].Windows[0].UsedPercent; got != 25 {
		t.Fatalf("cached use=%v, want 25 after modifying returned snapshot", got)
	}
	clock.now = now.Add(10 * time.Minute)
	if m.Snapshot()[0].Stale {
		t.Fatal("data should remain fresh through a page refresh interval")
	}
	clock.now = now.Add(15*time.Minute + time.Second)
	if got := m.Snapshot()[0]; !got.Stale {
		t.Fatalf("snapshot=%+v, want stale after fifteen minutes", got)
	}
	m.Refresh(t.Context())
	if calls.Load() != 2 || m.Snapshot()[0].Stale {
		t.Fatalf("calls=%d snapshot=%+v, want second query and fresh data", calls.Load(), m.Snapshot())
	}
}

// TestMonitorFailuresClearPreviousQuota prevents stale successes appearing current.
// TestMonitorFailuresClearPreviousQuota 防止查询失败后旧额度仍被显示为当前值。
func TestMonitorFailuresClearPreviousQuota(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"login required", ErrUnauthorized, "unauthorized"},
		{"unavailable quota", ErrUnavailable, "unavailable"},
		{"safe failure", errors.New("SECRET raw CLI error"), "error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clock := &usageClock{now: time.Unix(1800000000, 0)}
			m := NewMonitor(clock, []Provider{{Kind: runtime.KindClaude, Read: func(context.Context) (Account, error) {
				return Account{Windows: []Window{{UsedPercent: 50}}}, tc.err
			}}})
			m.Refresh(t.Context())
			got := m.Snapshot()[0]
			if got.Status != tc.want || len(got.Windows) != 0 || got.CheckedAt.IsZero() {
				t.Fatalf("snapshot=%+v, want status=%s, no windows and checked timestamp", got, tc.want)
			}
		})
	}
}

type usageClock struct {
	runtime.Clock
	now time.Time
}

func (c *usageClock) Now() time.Time { return c.now }

// TestMonitorCoalescesConcurrentQueries rejects overlapping and duplicate-provider queries.
// TestMonitorCoalescesConcurrentQueries 阻止并发重入及重复供应方查询。
func TestMonitorCoalescesConcurrentQueries(t *testing.T) {
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	p := Provider{Kind: runtime.KindCodex, Read: func(context.Context) (Account, error) {
		calls.Add(1)
		close(entered)
		<-release
		return Account{}, ErrUnavailable
	}}
	m := NewMonitor(runtime.NewSystemClock(), []Provider{p, p})
	go func() { defer close(done); m.Refresh(t.Context()) }()
	<-entered
	m.Refresh(t.Context())
	close(release)
	<-done
	if calls.Load() != 1 || len(m.Snapshot()) != 1 {
		t.Fatalf("queries=%d accounts=%d, want one query for one shared CLI account", calls.Load(), len(m.Snapshot()))
	}
}

// TestMonitorExpiredWindowsRemainUnknown waits for no real time and preserves reset semantics.
// TestMonitorExpiredWindowsRemainUnknown 不等待真实时间，验证到期窗口保持未知。
func TestMonitorExpiredWindowsRemainUnknown(t *testing.T) {
	clock := &usageClock{now: time.Unix(1800000000, 0)}
	m := NewMonitor(clock, []Provider{{Kind: runtime.KindCodex, Read: func(context.Context) (Account, error) {
		return Account{Windows: []Window{{UsedPercent: 25, ResetsAt: clock.now.Add(time.Hour)}}}, nil
	}}})
	m.Refresh(t.Context())
	clock.now = clock.now.Add(time.Hour)
	if got := m.Snapshot()[0].Windows[0]; !got.Expired || got.UsedPercent != 25 {
		t.Fatalf("window=%+v, want expired with last reported usage preserved", got)
	}
}

// tickClock hands out timers the test fires by hand, so Run is driven without
// real waiting.
// tickClock 发放由测试手动触发的定时器，让 Run 不必真实等待。
type tickClock struct {
	runtime.Clock
	now    time.Time
	timers chan usageTimer
}

type usageTimer struct {
	delay time.Duration
	fire  chan time.Time
}

func (c *tickClock) Now() time.Time { return c.now }

func (c *tickClock) NewTimer(delay time.Duration) (<-chan time.Time, func() bool) {
	ch := make(chan time.Time, 1)
	c.timers <- usageTimer{delay, ch}
	return ch, func() bool { return true }
}

// TestMonitorRunRefreshesImmediatelyAndOnEveryTick checks Run's first pass is
// immediate, later passes follow the timer, and cancellation ends it.
// TestMonitorRunRefreshesImmediatelyAndOnEveryTick 验证 Run 首轮立即执行，之后随定时器
// 触发，取消后结束。
func TestMonitorRunRefreshesImmediatelyAndOnEveryTick(t *testing.T) {
	clock := &tickClock{now: time.Unix(1800000000, 0), timers: make(chan usageTimer, 1)}
	var calls atomic.Int32
	m := NewMonitor(clock, []Provider{{Kind: runtime.KindCodex, Read: func(context.Context) (Account, error) {
		calls.Add(1)
		return Account{Windows: []Window{{UsedPercent: 25, ResetsAt: clock.now.Add(time.Hour)}}}, nil
	}}})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); m.Run(ctx, time.Hour) }()

	first := <-clock.timers
	if got := calls.Load(); got != 1 {
		t.Fatalf("queries after start = %d, want 1", got)
	}
	if first.delay != time.Hour {
		t.Fatalf("normal interval = %s, want 1h", first.delay)
	}
	clock.now = clock.now.Add(first.delay)
	first.fire <- clock.now
	<-clock.timers
	if got := calls.Load(); got != 2 {
		t.Fatalf("queries after one tick = %d, want 2", got)
	}
	cancel()
	<-done
}

// TestMonitorRunReturnsWithoutProviders checks a node with no declared CLI
// never starts a refresh loop.
// TestMonitorRunReturnsWithoutProviders 验证没有声明 CLI 的节点不会启动刷新循环。
func TestMonitorRunReturnsWithoutProviders(t *testing.T) {
	m := NewMonitor(&usageClock{now: time.Unix(1800000000, 0)}, nil)
	m.Run(t.Context(), time.Minute)
}

// TestMonitorKeepsSupportedKinds checks which CLI kinds get a quota account:
// Codex, Claude Code and Antigravity, and no other.
// TestMonitorKeepsSupportedKinds 检查哪些 CLI 种类会得到额度账户：Codex、Claude Code 与
// Antigravity，其他都不会。
func TestMonitorKeepsSupportedKinds(t *testing.T) {
	read := func(context.Context) (Account, error) { return Account{}, ErrUnavailable }
	m := NewMonitor(&usageClock{now: time.Unix(1800000000, 0)}, []Provider{
		{RuntimeID: "a", Kind: runtime.KindAntigravity, Read: read},
		{RuntimeID: "g", Kind: runtime.KindGrok, Read: read},
		{RuntimeID: "c", Kind: runtime.KindClaude, Read: read},
	})
	got := m.Snapshot()
	if len(got) != 2 || got[0].Kind != runtime.KindAntigravity || got[1].Kind != runtime.KindClaude {
		t.Fatalf("snapshot = %+v, want the Antigravity and Claude accounts only", got)
	}
}
func TestMonitorReportsHoldWithoutWaitingForQuotaRefresh(t *testing.T) {
	clock := &usageClock{now: time.Unix(1800000000, 0)}
	var held time.Time
	var reads atomic.Int32
	m := NewMonitor(clock, []Provider{{Kind: runtime.KindClaude, RuntimeID: "a", RestrictedAt: func() time.Time { return held }, Read: func(context.Context) (Account, error) {
		reads.Add(1)
		return Account{Windows: []Window{{Name: "five_hour", UsedPercent: 38}}}, nil
	}}})
	m.Refresh(t.Context())
	held = clock.now
	if got := m.Snapshot()[0]; got.Status != "restricted" || len(got.Windows) != 0 || got.CheckedAt != held {
		t.Fatalf("stale quota after hold: %+v", got)
	}
	clock.now = clock.now.Add(time.Hour)
	m.Refresh(t.Context())
	if reads.Load() != 1 || m.Snapshot()[0].Stale {
		t.Fatal("a restricted account was polled or expired")
	}
}

func TestPageRefreshReschedulesQuotaPolling(t *testing.T) {
	clock := &tickClock{now: time.Unix(1800000000, 0), timers: make(chan usageTimer, 1)}
	used := 79.99
	m := NewMonitor(clock, []Provider{{Kind: runtime.KindClaude, Read: func(context.Context) (Account, error) {
		return Account{Windows: []Window{{UsedPercent: used, ResetsAt: clock.now.Add(time.Hour)}}}, nil
	}}})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); m.Run(ctx, time.Hour) }()
	defer func() { cancel(); <-done }()
	for i, tc := range []struct {
		percent float64
		want    time.Duration
	}{{79.99, time.Hour}, {80, 10 * time.Minute}, {99.99, 10 * time.Minute}, {100, time.Hour}} {
		if i != 0 {
			clock.now = clock.now.Add(time.Minute)
			used = tc.percent
			m.Refresh(ctx)
		}
		select {
		case timer := <-clock.timers:
			if timer.delay != tc.want {
				t.Fatalf("used=%v%%: interval=%s, want %s", tc.percent, timer.delay, tc.want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("used=%v%%: refresh did not schedule next poll", tc.percent)
		}
	}
}

func TestClaudeQuotaRetrySchedule(t *testing.T) {
	clock := &tickClock{now: time.Unix(1800000000, 0), timers: make(chan usageTimer, 1)}
	var claude, healthy atomic.Int32
	m := NewMonitor(clock, []Provider{
		{Kind: runtime.KindClaude, Read: func(context.Context) (Account, error) {
			if claude.Add(1) <= 4 {
				return Account{}, ErrUnavailable
			}
			return Account{Windows: []Window{{UsedPercent: 25, ResetsAt: clock.now.Add(time.Hour)}}}, nil
		}},
		{Kind: runtime.KindCodex, Read: func(context.Context) (Account, error) {
			healthy.Add(1)
			return Account{Windows: []Window{{UsedPercent: 20, ResetsAt: clock.now.Add(time.Hour)}}}, nil
		}},
	})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); m.Run(ctx, time.Hour) }()
	defer func() { cancel(); <-done }()
	// Claude polls at 0, 5, 15, 35, 95 and 155 minutes. Codex stays hourly.
	for _, step := range []struct{ minutes, queries, other int }{
		{5, 1, 1}, {10, 2, 1}, {20, 3, 1}, {25, 4, 1}, {35, 4, 2}, {25, 5, 2}, {35, 5, 3}, {25, 6, 3},
	} {
		select {
		case timer := <-clock.timers:
			if timer.delay != time.Duration(step.minutes)*time.Minute || int(claude.Load()) != step.queries || int(healthy.Load()) != step.other {
				t.Fatalf("delay=%v claude=%d codex=%d, want %+v", timer.delay, claude.Load(), healthy.Load(), step)
			}
			if step.queries == 6 {
				return
			}
			clock.now = clock.now.Add(timer.delay)
			timer.fire <- clock.now
		case <-time.After(2 * time.Second):
			t.Fatal("missing poll timer")
		}
	}
}

func TestClaudeEmptyWindowRetryIsBoundedAndPerAccount(t *testing.T) {
	clock := &usageClock{now: time.Unix(1800000000, 0)}
	var empty, healthy int
	m := NewMonitor(clock, []Provider{
		{Kind: runtime.KindClaude, RuntimeID: "empty", Read: func(context.Context) (Account, error) {
			empty++
			if empty <= 5 {
				return Account{}, ErrNoValidWindows
			}
			return Account{Windows: []Window{{UsedPercent: 10, ResetsAt: clock.now.Add(time.Hour)}}}, nil
		}},
		{Kind: runtime.KindClaude, RuntimeID: "healthy", Read: func(context.Context) (Account, error) {
			healthy++
			return Account{Windows: []Window{{UsedPercent: 20, ResetsAt: clock.now.Add(time.Hour)}}}, nil
		}},
	})
	m.Refresh(t.Context())
	for i, minutes := range []int{1, 2, 5, 10, 10} {
		delay := m.nextInterval(time.Hour)
		if delay != time.Duration(minutes)*time.Minute {
			t.Fatalf("after failure %d: delay=%s, want %dm", i+1, delay, minutes)
		}
		clock.now = clock.now.Add(delay)
		m.refresh(t.Context(), time.Hour, "scheduled")
	}
	// Recovery at minute 28 leaves the other account due at minute 60.
	// 第 28 分钟恢复后，另一账户仍在第 60 分钟到期。
	if got := m.Snapshot()[0]; empty != 6 || healthy != 1 || got.Status != "ready" || m.nextInterval(time.Hour) != 32*time.Minute {
		t.Fatalf("empty calls=%d healthy calls=%d recovered=%+v next=%s", empty, healthy, got, m.nextInterval(time.Hour))
	}
}

func TestClaudeVerifiedFailurePreservesRetryAndClearsOtherLogin(t *testing.T) {
	clock := &usageClock{now: time.Unix(1800000000, 0)}
	last := Account{CheckedAt: clock.now.Add(-time.Hour), Windows: []Window{{Name: "seven_day", UsedPercent: 60, ResetsAt: clock.now.Add(time.Hour)}}}
	m := NewMonitor(clock, []Provider{{Kind: runtime.KindClaude, Read: func(context.Context) (Account, error) {
		return Account{}, &VerifiedFailure{Cause: ErrNoValidWindows, Previous: last}
	}}})
	m.Refresh(t.Context())
	if got := m.Snapshot()[0]; got.Status != "ready" || !got.Stale || got.CheckedAt != last.CheckedAt || m.nextInterval(time.Hour) != time.Minute {
		t.Fatalf("stale quota must keep the original time and retry: %+v", got)
	}
	clock.now = clock.now.Add(time.Minute)
	last = Account{}
	m.Refresh(t.Context())
	if got := m.Snapshot()[0]; got.Status != "unavailable" || len(got.Windows) != 0 {
		t.Fatalf("reused another login's quota: %+v", got)
	}
}

func TestClaudeQuotaKeepsLastSuccessUntilLogoutOrSourceChange(t *testing.T) {
	clock := &usageClock{now: time.Unix(1800000000, 0)}
	var failure error
	p := Provider{Kind: runtime.KindClaude, Source: "first", Read: func(context.Context) (Account, error) {
		if failure != nil {
			return Account{}, failure
		}
		return Account{Windows: []Window{{UsedPercent: 85, ResetsAt: clock.now.Add(time.Hour)}}}, nil
	}}
	m := NewMonitor(clock, []Provider{p})
	m.Refresh(t.Context())
	checked := clock.now
	for _, err := range []error{ErrNoValidWindows, ErrUnavailable, errors.New("temporary")} {
		clock.now = clock.now.Add(time.Minute)
		failure = err
		m.Refresh(t.Context())
		got := m.Snapshot()[0]
		if got.Status != "ready" || !got.Stale || got.CheckedAt != checked || len(got.Windows) != 1 || got.Windows[0].UsedPercent != 85 {
			t.Fatalf("lost last success: %+v", got)
		}
	}
	clock.now = clock.now.Add(time.Minute)
	failure = nil
	m.Refresh(t.Context())
	if got := m.Snapshot()[0]; got.Stale || got.CheckedAt != clock.now || m.nextInterval(time.Hour) != HotInterval {
		t.Fatalf("recovery: %+v", got)
	}
	clock.now = clock.now.Add(time.Minute)
	failure = ErrUnauthorized
	m.Refresh(t.Context())
	if got := m.Snapshot()[0]; got.Status != "unauthorized" || len(got.Windows) != 0 || m.nextInterval(time.Hour) != time.Hour {
		t.Fatalf("logout: %+v", got)
	}
	clock.now = clock.now.Add(time.Minute)
	failure = ErrUnavailable
	m.Refresh(t.Context())
	p.Source = "second"
	m.Replace([]Provider{p})
	clock.now = clock.now.Add(time.Minute)
	m.Refresh(t.Context())
	if got := m.Snapshot()[0]; got.Status != "unavailable" || m.nextInterval(time.Hour) != 5*time.Minute {
		t.Fatalf("new login inherited previous retries: %+v", got)
	}
}
