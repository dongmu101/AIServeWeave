package cliagent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"AIServeWeave/common/runtime"
)

// waitClock passes every wait for a busy upstream at once and records it. The
// timers of keepAwake never fire.
// waitClock 让等待繁忙上游的时间立即过去并记录时长。keepAwake 的定时器从不触发。
type waitClock struct {
	mu    sync.Mutex
	now   time.Time
	waits []time.Duration
	awake time.Duration
}

func useWaitClock(r *Runtime) *waitClock {
	c := &waitClock{now: time.Unix(1e9, 0), awake: r.cfg.StreamIdleTimeout / 3}
	r.deps.Clock = c
	return c
}

func (c *waitClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *waitClock) NewTimer(d time.Duration) (<-chan time.Time, func() bool) {
	stop := func() bool { return true }
	if d == c.awake {
		return nil, stop
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	c.waits = append(c.waits, d)
	fired := make(chan time.Time, 1)
	fired <- c.now
	return fired, stop
}

// Once a task's calls were paid for, a busy upstream makes it wait instead of
// losing the work done so far.
// 任务的调用已产生费用后，上游繁忙时任务会等待，而不是丢掉已完成的工作。
func TestAgentTaskWaitsForBusyUpstream(t *testing.T) {
	const done = `{"result":{"type":"result","subtype":"success","result":"Done."}}` + "\n"
	for _, tc := range []struct {
		name       string
		status     int
		refusals   int // before the upstream answers again
		retryAfter string
		left       time.Duration // until the task's deadline
		first      bool          // the busy call is the task's first
		room       bool
		code       runtime.ErrorCode // empty for success
		wantAfter  time.Duration
		waits      int
	}{
		{name: "short limit", status: 429, refusals: 3, waits: 3},
		{name: "overload", status: 529, refusals: 1, waits: 1},
		{name: "unavailable", status: 503, refusals: 1, waits: 1},
		{name: "told how long", status: 429, refusals: 1, retryAfter: "90", waits: 1},
		{name: "first call", status: 429, refusals: 1, first: true, code: runtime.ErrorRateLimited},
		{name: "first call of a room", status: 429, refusals: 1, first: true, room: true, waits: 1},
		{name: "broken upstream", status: 500, refusals: 1, code: runtime.ErrorUpstream},
		{name: "too long", status: 429, refusals: 1, retryAfter: "301", code: runtime.ErrorRateLimited, wantAfter: 301 * time.Second},
		{name: "past the deadline", status: 429, refusals: 1, retryAfter: "60", left: 59 * time.Second, code: runtime.ErrorRateLimited, wantAfter: time.Minute},
		{name: "lasting limit", status: 429, refusals: 1000, code: runtime.ErrorRateLimited, waits: 7}, // or 8, by the random part
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			begun := int32(1)
			if tc.first {
				begun = 0
			}
			r := agentRuntime(t, func(w http.ResponseWriter, q *http.Request) {
				raw, _ := io.ReadAll(q.Body)
				if str(object(raw), "task") != "same" {
					t.Error("the repeated request changed")
				}
				if n := calls.Add(1); n > begun && int(n-begun) <= tc.refusals {
					if tc.retryAfter != "" {
						w.Header().Set("Retry-After", tc.retryAfter)
					}
					http.Error(w, "private upstream details", tc.status)
					return
				}
				fmt.Fprint(w, `{"usage":{"input_tokens":4,"output_tokens":2}}`)
			})
			clock := useWaitClock(r)
			if tc.left == 0 {
				tc.left = 20 * time.Minute
			}
			input := agentInput{prompt: "p"}
			if tc.room {
				input.room = &roomTurn{usage: func(runtime.Usage) error { return nil }}
			}
			out, container := io.Pipe()
			defer out.Close()
			go func() {
				_, _ = io.WriteString(container, strings.Repeat(`{"request":{"task":"same"}}`+"\n", int(begun)+1)+done)
			}()
			var usage int
			err := r.agentExchange(&call{ctx: t.Context(), touch: func() {}, deadline: clock.Now().Add(tc.left)}, "deepseek-flash", input, io.Discard, out,
				func(e runtime.ChatEvent) error {
					if e.Usage != nil {
						usage = e.Usage.TotalTokens
					}
					return nil
				}, func() { _ = container.Close() })
			if n := len(clock.waits); n != tc.waits && (tc.waits != 7 || n != 8) {
				t.Errorf("waited %v, want %d times", clock.waits, tc.waits)
			}
			if tc.code != "" {
				var failure *runtime.RuntimeError
				if err = r.wrap("chat_stream", err); !errors.As(err, &failure) || failure.Code != tc.code || failure.RetryAfter != tc.wantAfter || failure.Retryable != tc.first {
					t.Fatalf("error %+v", failure)
				}
			} else if err != nil {
				t.Fatal(err)
			} else if !tc.room && usage != 12 {
				t.Errorf("usage %d includes a refused call", usage)
			}
			var total time.Duration
			for i, wait := range clock.waits {
				total += wait
				least := min(busyFirstWait<<i, busyMaxWait)
				if tc.retryAfter != "" {
					least = 90 * time.Second
				}
				if wait < least || wait > least+least/4 {
					t.Errorf("wait %d was %s, want about %s", i, wait, least)
				}
			}
			if total > busyPatience {
				t.Errorf("waited %s in total", total)
			}
		})
	}
}

func TestAgentTaskStopsWaiting(t *testing.T) {
	refused := make(chan struct{}, 1)
	r := agentRuntime(t, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "busy", http.StatusTooManyRequests)
		refused <- struct{}{}
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { <-refused; cancel() }()
	_, err := r.postPatiently(&call{ctx: ctx, touch: func() {}}, "deepseek-flash", map[string]json.RawMessage{}, new(atomic.Bool))
	// The request may still have been in flight when it was cancelled.
	// 取消时请求可能仍在途中。
	if !errors.Is(err, context.Canceled) && !errors.Is(err, ErrTurn) {
		t.Fatal(err)
	}
}

// A tool may run silently for longer than the idle limit. A silent upstream
// may not.
// 工具可以静默运行超过空闲时限，上游不可以。
func TestAgentTaskIdleLimit(t *testing.T) {
	const idle = 600 * time.Millisecond
	for _, tc := range []struct {
		name           string
		tool, upstream time.Duration
		want           error
	}{
		{"quiet tool", 5 * idle / 2, 0, nil},
		{"quiet upstream", 0, 10 * time.Second, context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := agentRuntime(t, func(w http.ResponseWriter, q *http.Request) {
				_, _ = io.ReadAll(q.Body)
				select {
				case <-q.Context().Done():
				case <-time.After(tc.upstream):
				}
				fmt.Fprint(w, `{"usage":{"input_tokens":4,"output_tokens":2}}`)
			})
			r.cfg.StreamIdleTimeout = idle
			ctx, finish, touch, err := r.operation(t.Context(), 0, idle)
			if err != nil {
				t.Fatal(err)
			}
			defer finish()
			out, container := io.Pipe()
			defer out.Close()
			stop := context.AfterFunc(ctx, func() { _ = container.Close() })
			defer stop()
			go func() {
				_, _ = io.WriteString(container, `{"request":{}}`+"\n")
				time.Sleep(tc.tool)
				_, _ = io.WriteString(container, `{"result":{"type":"result","subtype":"success","result":"Done."}}`+"\n")
			}()
			err = r.agentExchange(&call{ctx: ctx, touch: touch}, "deepseek-flash", agentInput{prompt: "p"}, io.Discard, out,
				func(runtime.ChatEvent) error { return nil }, func() { _ = container.Close() })
			if (err == nil) != (tc.want == nil) || context.Cause(ctx) != tc.want {
				t.Fatalf("err %v, cause %v, want %v", err, context.Cause(ctx), tc.want)
			}
		})
	}
}

func TestAgentContainerStopsAfterTheTask(t *testing.T) {
	r := agentRuntime(t, func(http.ResponseWriter, *http.Request) {})
	r.cfg.RequestTimeout = 20 * time.Minute
	var start bytes.Buffer
	_ = r.agentExchange(&call{ctx: t.Context(), touch: func() {}}, "deepseek-flash", agentInput{prompt: "p"}, &start, strings.NewReader(""),
		func(runtime.ChatEvent) error { return nil }, func() {})
	if got := string(object(start.Bytes())["timeout"]); got != "1230000" {
		t.Fatalf("container timeout %s ms", got)
	}
}

// The actual container, CLI and relay sit through a tool and a rate limit that
// both last longer than the idle limit.
// 真实的容器、CLI 与中继经历比空闲时限更长的工具运行和上游限流。
func TestAgentContainerWaits(t *testing.T) {
	if os.Getenv("AISW_CLAUDE_AGENT_TEST") != "1" {
		t.Skip("requires locally built aisw-claude-code:local")
	}
	var calls atomic.Int32
	r := agentRuntime(t, func(w http.ResponseWriter, q *http.Request) {
		raw, _ := io.ReadAll(q.Body)
		switch calls.Add(1) {
		case 1:
			fixture := httptest.NewRecorder()
			writeAgentSSE(fixture, 1)
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, strings.Replace(fixture.Body.String(), "printf TOOL_%s OK", "sleep 5; printf TOOL_%s OK", 1))
		case 2:
			w.Header().Set("Retry-After", "5")
			http.Error(w, "busy", http.StatusTooManyRequests)
		default:
			if !bytes.Contains(raw, []byte("TOOL_OK")) {
				t.Error("missing local Bash result")
			}
			writeAgentSSE(w, 3)
		}
	})
	if _, err := r.ListModels(t.Context()); err != nil {
		t.Fatal(err)
	}
	r.cfg.StreamIdleTimeout = 3 * time.Second
	reply, err := r.Chat(t.Context(), chatRequest(agentAlias, "Verify the installation"))
	if err != nil || reply.Message.Content != "verified" || calls.Load() != 3 || reply.Usage.TotalTokens != 24 {
		t.Fatalf("calls %d, reply %+v, err %v", calls.Load(), reply, err)
	}
}
