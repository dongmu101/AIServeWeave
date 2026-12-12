package cliprocess

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"AIServeWeave/common/runtime"
)

func TestAccountConcurrency(t *testing.T) {
	for configured, want := range map[int]int{-1: 8, 0: 8, 1: 1, 4: 4, 8: 8, 12: 8} {
		if got := AccountConcurrency(configured); got != want {
			t.Errorf("AccountConcurrency(%d) = %d, want %d", configured, got, want)
		}
	}
}

func TestAcquireAccountConcurrentAliases(t *testing.T) {
	dir := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(dir, alias); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	type result struct {
		release func()
		err     error
	}
	const attempts = 24
	results := make(chan result, attempts)
	start := make(chan struct{})
	for i := range attempts {
		go func() {
			<-start
			path := dir
			if i%2 == 0 {
				path = alias
			}
			release, err := AcquireAccount(runtime.KindCodex, path)
			results <- result{release, err}
		}()
	}
	close(start)
	var slots []func()
	for range attempts {
		r := <-results
		if r.err == nil {
			slots = append(slots, r.release)
			defer r.release()
			continue
		}
		var re *runtime.RuntimeError
		if !errors.As(r.err, &re) || re.Code != runtime.ErrorBackpressure || !re.Retryable || !errors.Is(re, runtime.ErrConcurrencyLimit) {
			t.Errorf("unexpected refusal: %v", r.err)
		}
	}
	if len(slots) != 8 {
		t.Fatalf("acquired %d slots across aliases, want 8", len(slots))
	}
	release, err := AcquireAccount(runtime.KindAntigravity, dir)
	if err != nil {
		t.Fatalf("another CLI kind: %v", err)
	}
	defer release()
	slots[0]()
	slots[0]()
	replacement, err := AcquireAccount(runtime.KindCodex, dir)
	if err != nil {
		t.Fatalf("after release: %v", err)
	}
	defer replacement()
	if extra, err := AcquireAccount(runtime.KindCodex, alias); !errors.Is(err, runtime.ErrConcurrencyLimit) {
		if extra != nil {
			extra()
		}
		t.Fatalf("double release created extra capacity: %v", err)
	}
}
