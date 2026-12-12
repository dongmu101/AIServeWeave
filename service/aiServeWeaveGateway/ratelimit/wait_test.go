package ratelimit_test

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"AIServeWeave/common/quota"
	"AIServeWeave/service/aiServeWeaveGateway/ratelimit"
)

func TestConcurrencyWaitWakesOnReleaseWithoutSpendingRPM(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		base := ratelimit.NewMemory(ratelimit.MemoryConfig{})
		l := ratelimit.WithConcurrencyWait(base, ratelimit.DefaultTenantWait, ratelimit.DefaultTenantWaiters)
		limits := quota.Limits{MaxConcurrent: 1, RequestsPerMinute: 2}
		first, err := l.Acquire(t.Context(), "a", limits)
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			second, err := l.Acquire(t.Context(), "a", limits)
			if err == nil {
				second.Release(t.Context(), 0)
			}
			done <- err
		}()
		synctest.Wait()
		time.Sleep(1100 * time.Millisecond)
		other, err := l.Acquire(t.Context(), "b", limits)
		if err != nil {
			t.Fatal(err)
		}
		other.Release(t.Context(), 0)
		if len(done) != 0 {
			t.Fatal("waiter finished before its tenant released a lease")
		}
		start := time.Now()
		first.Release(t.Context(), 0)
		if err := <-done; err != nil || time.Since(start) != 0 {
			t.Fatalf("wake after release: %v, delay %v", err, time.Since(start))
		}
		_, err = l.Acquire(t.Context(), "a", limits)
		if rejection(t, err).Reason != ratelimit.ReasonRequests || time.Since(start) != 0 {
			t.Fatal("RPM refusal should be immediate")
		}
	})
}

func TestConcurrencyWaitBoundedByTenantAndRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := ratelimit.WithConcurrencyWait(ratelimit.NewMemory(ratelimit.MemoryConfig{}), ratelimit.DefaultTenantWait, ratelimit.DefaultTenantWaiters)
		limits := quota.Limits{MaxConcurrent: 1}
		first, err := l.Acquire(t.Context(), "a", limits)
		if err != nil {
			t.Fatal(err)
		}
		defer first.Release(t.Context(), 0)
		start := time.Now()
		done := make(chan error, 8)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		for i := range 8 {
			waitCtx := t.Context()
			if i == 0 {
				waitCtx = ctx
			}
			go func() {
				_, err := l.Acquire(waitCtx, "a", limits)
				done <- err
			}()
			synctest.Wait()
		}
		_, err = l.Acquire(t.Context(), "a", limits)
		if rejection(t, err).Reason != ratelimit.ReasonConcurrency || time.Since(start) != 0 || len(done) > 0 {
			t.Fatal("only the ninth waiter should be rejected immediately")
		}
		cancel()
		if err = <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("waiting on a canceled request: %v", err)
		}
		short, stop := context.WithTimeout(t.Context(), 2*time.Second)
		defer stop()
		if _, err := l.Acquire(short, "a", limits); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("request deadline: %v", err)
		}
		for range 7 {
			rejected := rejection(t, <-done)
			if rejected.Reason != ratelimit.ReasonConcurrency || rejected.RetryAfter != time.Second || time.Since(start) != 10*time.Second {
				t.Fatalf("unexpected timeout: %v at %s", rejected, time.Since(start))
			}
		}
	})
}

func TestConcurrencyWaitReplicaBound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := ratelimit.WithConcurrencyWait(ratelimit.NewMemory(ratelimit.MemoryConfig{}), time.Minute, 8)
		limits := quota.Limits{MaxConcurrent: 1}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 128)
		for i := range 17 {
			tenant := strconv.Itoa(i)
			first, err := l.Acquire(t.Context(), tenant, limits)
			if err != nil {
				t.Fatal(err)
			}
			defer first.Release(t.Context(), 0)
			if i == 16 {
				break
			}
			for range 8 {
				go func() {
					_, err := l.Acquire(ctx, tenant, limits)
					done <- err
				}()
			}
		}
		synctest.Wait()
		start := time.Now()
		_, err := l.Acquire(t.Context(), "16", limits)
		if rejection(t, err).Reason != ratelimit.ReasonConcurrency || time.Since(start) != 0 || len(done) != 0 {
			t.Fatal("replica should admit 128 waiters and refuse the next one immediately")
		}
		cancel()
		for range 128 {
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		}
	})
}

func TestConcurrencyWaitSeesAnotherReplicasRelease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := ratelimit.NewMemory(ratelimit.MemoryConfig{})
		local := ratelimit.WithConcurrencyWait(store, time.Second, 1)
		remote := ratelimit.WithConcurrencyWait(store, time.Second, 1)
		limits := quota.Limits{MaxConcurrent: 1, TokensPerMinute: 10}
		first, err := remote.Acquire(t.Context(), "a", limits)
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		time.AfterFunc(100*time.Millisecond, func() { first.Release(t.Context(), 0) })
		next, err := local.Acquire(t.Context(), "a", limits)
		if err != nil || time.Since(start) != 250*time.Millisecond {
			t.Fatalf("remote release: %v after %s", err, time.Since(start))
		}
		next.Release(t.Context(), 10)
		start = time.Now()
		_, err = local.Acquire(t.Context(), "a", limits)
		if rejection(t, err).Reason != ratelimit.ReasonTokens || time.Since(start) != 0 {
			t.Fatal("TPM refusal should be immediate")
		}
	})
}
