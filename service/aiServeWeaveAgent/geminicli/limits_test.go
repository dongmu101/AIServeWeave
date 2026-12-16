package geminicli

import (
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/internal/cliprocess"
)

func TestExtensionErrorCategories(t *testing.T) {
	for _, tc := range []struct {
		message string
		want    error
	}{
		{"file429.jpg /tmp/request429", errUpstream},
		{"original prompt: quota exceeded", errUpstream},
		{`{"message":"quota exceeded"}`, errUpstream},
		{`{"error":{"code":429}}`, errRateLimited},
		{`{"error":{"status":"RESOURCE_EXHAUSTED"}}`, errRateLimited},
		{`{"code":503}`, cliprocess.ErrOverloaded},
		{`{"error":{"code":401}}`, errAuthentication},
	} {
		if got := upstreamError(tc.message); !errors.Is(got, tc.want) {
			t.Fatalf("%s: %v", tc.message, got)
		}
	}
	if err := (&protocol{output: io.Discard}).write(strings.Repeat("x", maxFrameBytes)); !errors.Is(err, cliprocess.ErrRequestTooLarge) {
		t.Fatal(err)
	}
}

type imageClock struct {
	runtime.Clock
	now time.Time
}

func (c *imageClock) Now() time.Time { return c.now }
func TestImageCooldown(t *testing.T) {
	clock := &imageClock{now: time.Unix(1800000000, 0)}
	r := &Runtime{clock: clock}
	for _, minutes := range []int{1, 2, 4, 8, 16, 32, 60, 60} {
		want := time.Duration(minutes) * time.Minute
		if got := r.cooldown(true); got != want {
			t.Fatalf("wait=%s want %s", got, want)
		}
		clock.now = clock.now.Add(time.Second)
		if got := r.cooldown(true); got != want-time.Second {
			t.Fatalf("concurrent refusal extended cooldown: %v", got)
		}
		clock.now = clock.now.Add(want - time.Second)
	}
}
