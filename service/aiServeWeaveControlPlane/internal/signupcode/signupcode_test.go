package signupcode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) NewTimer(time.Duration) (<-chan time.Time, func() bool) {
	return make(chan time.Time), func() bool { return true }
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// wrongCode returns a well-formed code that differs from code.
func wrongCode(code string) string {
	if code == "000000" {
		return "000001"
	}
	return "000000"
}

func TestMemoryStore(t *testing.T) {
	runStoreTests(t, func(t *testing.T, clock *fakeClock) Store { return NewMemory(clock) }, false)
}

// TestLiveRedisStore runs the same behaviour against a real Redis. Expiry
// there follows Redis's own clock, so the expiry cases are skipped.
//
// TestLiveRedisStore 对真实 Redis 运行同一组行为。那里的过期由 Redis 自己的时钟决定，因此
// 跳过与过期相关的用例。
func TestLiveRedisStore(t *testing.T) {
	addr := os.Getenv("AISW_REDIS_TEST_ADDR")
	if addr == "" {
		t.Skip("AISW_REDIS_TEST_ADDR is not set")
	}
	client := redis.NewClient(&redis.Options{Addr: addr})
	t.Cleanup(func() { _ = client.Close() })
	if err := client.Ping(context.Background()).Err(); err != nil {
		t.Fatalf("Ping: %v", err)
	}
	runStoreTests(t, func(t *testing.T, clock *fakeClock) Store {
		// A fresh window per test keeps runs independent of each other.
		clock.now = time.Unix(time.Now().UnixNano()%(1<<40)*int64(time.Hour/time.Second), 0)
		return NewRedis(client, clock)
	}, true)
}

func runStoreTests(t *testing.T, build func(*testing.T, *fakeClock) Store, live bool) {
	ctx := context.Background()
	unique := func(t *testing.T) string {
		return fmt.Sprintf("%s-%d@example.com", t.Name(), time.Now().UnixNano())
	}
	newStore := func(t *testing.T) (Store, *fakeClock) {
		clock := &fakeClock{now: time.Unix(1_700_000_000, 0)}
		return build(t, clock), clock
	}

	t.Run("correct code is accepted once", func(t *testing.T) {
		store, _ := newStore(t)
		email := unique(t)
		code, err := store.Issue(ctx, email)
		if err != nil {
			t.Fatalf("Issue: %v", err)
		}
		if !wellFormed(code) {
			t.Fatalf("code %q is not %d digits", code, CodeLength)
		}
		if err := store.Consume(ctx, email, code); err != nil {
			t.Fatalf("Consume: %v", err)
		}
		if err := store.Consume(ctx, email, code); !errors.Is(err, ErrMismatch) {
			t.Fatalf("second Consume = %v, want ErrMismatch", err)
		}
	})

	t.Run("code is bound to its address", func(t *testing.T) {
		store, _ := newStore(t)
		email := unique(t)
		code, err := store.Issue(ctx, email)
		if err != nil {
			t.Fatalf("Issue: %v", err)
		}
		if err := store.Consume(ctx, "other-"+email, code); !errors.Is(err, ErrMismatch) {
			t.Fatalf("Consume for another address = %v, want ErrMismatch", err)
		}
	})

	t.Run("attempts run out", func(t *testing.T) {
		store, _ := newStore(t)
		email := unique(t)
		code, err := store.Issue(ctx, email)
		if err != nil {
			t.Fatalf("Issue: %v", err)
		}
		for i := 0; i < MaxAttempts; i++ {
			if err := store.Consume(ctx, email, wrongCode(code)); !errors.Is(err, ErrMismatch) {
				t.Fatalf("wrong guess %d = %v, want ErrMismatch", i, err)
			}
		}
		if err := store.Consume(ctx, email, code); !errors.Is(err, ErrMismatch) {
			t.Fatalf("correct code after %d wrong guesses = %v, want ErrMismatch", MaxAttempts, err)
		}
	})

	t.Run("malformed guess spends no attempt", func(t *testing.T) {
		store, _ := newStore(t)
		email := unique(t)
		code, err := store.Issue(ctx, email)
		if err != nil {
			t.Fatalf("Issue: %v", err)
		}
		for i := 0; i < MaxAttempts+2; i++ {
			if err := store.Consume(ctx, email, "12ab"); !errors.Is(err, ErrMismatch) {
				t.Fatalf("malformed guess = %v, want ErrMismatch", err)
			}
		}
		if err := store.Consume(ctx, email, code); err != nil {
			t.Fatalf("Consume after malformed guesses: %v", err)
		}
	})

	t.Run("cooldown refuses a second send and Discard lifts it", func(t *testing.T) {
		store, _ := newStore(t)
		email := unique(t)
		first, err := store.Issue(ctx, email)
		if err != nil {
			t.Fatalf("Issue: %v", err)
		}
		if _, err := store.Issue(ctx, email); !errors.Is(err, ErrCooldown) {
			t.Fatalf("second Issue = %v, want ErrCooldown", err)
		}
		if err := store.Discard(ctx, email); err != nil {
			t.Fatalf("Discard: %v", err)
		}
		if err := store.Consume(ctx, email, first); !errors.Is(err, ErrMismatch) {
			t.Fatalf("Consume after Discard = %v, want ErrMismatch", err)
		}
		second, err := store.Issue(ctx, email)
		if err != nil {
			t.Fatalf("Issue after Discard: %v", err)
		}
		if err := store.Consume(ctx, email, second); err != nil {
			t.Fatalf("Consume new code: %v", err)
		}
	})

	if live {
		return
	}

	t.Run("code expires and cooldown ends", func(t *testing.T) {
		store, clock := newStore(t)
		email := unique(t)
		code, err := store.Issue(ctx, email)
		if err != nil {
			t.Fatalf("Issue: %v", err)
		}
		clock.advance(Cooldown)
		replacement, err := store.Issue(ctx, email)
		if err != nil {
			t.Fatalf("Issue after cooldown: %v", err)
		}
		if code != replacement {
			if err := store.Consume(ctx, email, code); !errors.Is(err, ErrMismatch) {
				t.Fatalf("replaced code = %v, want ErrMismatch", err)
			}
		}
		clock.advance(TTL)
		if err := store.Consume(ctx, email, replacement); !errors.Is(err, ErrMismatch) {
			t.Fatalf("expired code = %v, want ErrMismatch", err)
		}
	})

	t.Run("window bounds deployment-wide sends", func(t *testing.T) {
		store, clock := newStore(t)
		clock.now = time.Unix(1_700_000_000/3600*3600, 0)
		for i := 0; i < MaxSendsPerWindow; i++ {
			if _, err := store.Issue(ctx, fmt.Sprintf("w%d@example.com", i)); err != nil {
				t.Fatalf("Issue %d: %v", i, err)
			}
		}
		if _, err := store.Issue(ctx, "over@example.com"); !errors.Is(err, ErrWindowFull) {
			t.Fatalf("Issue over the bound = %v, want ErrWindowFull", err)
		}
		clock.advance(Window)
		if _, err := store.Issue(ctx, "next@example.com"); err != nil {
			t.Fatalf("Issue in the next window: %v", err)
		}
	})
}
