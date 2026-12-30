package cliagent

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"AIServeWeave/common/runtime"
)

// limitedUpstream serves ok metered calls, then answers status for good.
// limitedUpstream 先正常应答 ok 次并计量，之后一直返回 status。
func limitedUpstream(ok, status int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		if ok > 0 {
			ok--
			fmt.Fprint(w, `{"usage":{"input_tokens":4,"output_tokens":2}}`)
			return
		}
		w.Header().Set("Retry-After", "7")
		http.Error(w, "private upstream details", status)
	}
}

func wantFailure(t *testing.T, err error, code runtime.ErrorCode, status int, retryAfter time.Duration, retryable bool) {
	t.Helper()
	var failure *runtime.RuntimeError
	if !errors.As(err, &failure) {
		t.Fatalf("error %v", err)
	}
	if failure.Code != code || failure.StatusCode != status || failure.RetryAfter != retryAfter || failure.Retryable != retryable {
		t.Fatalf("code=%s status=%d retry_after=%s retryable=%t, want %s %d %s %t",
			failure.Code, failure.StatusCode, failure.RetryAfter, failure.Retryable, code, status, retryAfter, retryable)
	}
	if !errors.Is(err, ErrTurn) || strings.Contains(err.Error()+errors.Unwrap(err).Error(), "private upstream details") {
		t.Fatalf("unsafe or uncategorized error %v", err)
	}
}

func TestAgentUpstreamLimit(t *testing.T) {
	for _, tc := range []struct {
		status     int
		code       runtime.ErrorCode
		retryAfter time.Duration
		retryable  bool
	}{
		{http.StatusTooManyRequests, runtime.ErrorRateLimited, 7 * time.Second, true},
		{http.StatusServiceUnavailable, runtime.ErrorUpstream, 0, true},
		{529, runtime.ErrorUpstream, 0, true},
		{http.StatusPaymentRequired, runtime.ErrorUpstream, 0, false},
		{http.StatusInternalServerError, runtime.ErrorUpstream, 0, false},
	} {
		t.Run(fmt.Sprint(tc.status), func(t *testing.T) {
			r := agentRuntime(t, limitedUpstream(0, tc.status))
			r.models = map[string]bool{agentAlias: true}

			stream, err := r.Messages(t.Context(), runtime.MessagesRequest{Native: true, Model: agentAlias, TenantID: "tenant", KeyID: "key",
				JSON: json.RawMessage(`{"max_tokens":8,"messages":[{"role":"user","content":"hi"}]}`)})
			if err != nil {
				t.Fatal(err)
			}
			defer stream.Close()
			_, err = stream.Recv()
			wantFailure(t, err, tc.code, tc.status, tc.retryAfter, tc.retryable)

			req := chatRequest(agentAlias, "hi")
			req.Tools = []runtime.Tool{{Type: "function", Function: runtime.FunctionDefinition{Name: "Bash"}}}
			_, err = r.Chat(t.Context(), req)
			wantFailure(t, err, tc.code, tc.status, tc.retryAfter, tc.retryable)
		})
	}
}

// runLimitedTask stands in for a container that asks for calls upstream
// rounds and, like the real one, ends only when the Agent stops it.
// runLimitedTask 代替一个请求 calls 轮上游的容器；与真实容器一样，直到 Agent 停止它才结束。
func runLimitedTask(t *testing.T, r *Runtime, calls int, input agentInput) error {
	t.Helper()
	out, container := io.Pipe()
	defer out.Close()
	go func() { _, _ = io.WriteString(container, strings.Repeat(`{"request":{"messages":[]}}`+"\n", calls)) }()
	return r.agentExchange(&call{ctx: t.Context(), touch: func() {}}, "deepseek-flash", input, io.Discard, out,
		func(runtime.ChatEvent) error { return nil }, func() { _ = container.Close() })
}

// A CLI task makes several upstream calls. Once one was paid for, running the
// whole task again on another node would charge for it twice.
// CLI 任务会多次调用上游。已有调用产生费用后，换节点重跑整个任务会重复计费。
func TestAgentTaskUpstreamLimit(t *testing.T) {
	for _, calls := range []int{0, 1} {
		t.Run(fmt.Sprintf("container after %d calls", calls), func(t *testing.T) {
			r := agentRuntime(t, limitedUpstream(calls, http.StatusTooManyRequests))
			useWaitClock(r)
			err := runLimitedTask(t, r, calls+1, agentInput{prompt: "p"})
			wantFailure(t, r.wrap("chat_stream", err), runtime.ErrorRateLimited, http.StatusTooManyRequests, 7*time.Second, calls == 0)
		})
		t.Run(fmt.Sprintf("host after %d calls", calls), func(t *testing.T) {
			r := agentRuntime(t, limitedUpstream(calls, http.StatusTooManyRequests))
			relay := nativeRelay{r: r, model: "deepseek-flash", token: "temporary", touch: func() {}}
			for range calls + 1 {
				req := httptest.NewRequest("POST", "/v1/messages", strings.NewReader(`{"messages":[]}`))
				req.Header.Set("Authorization", "Bearer temporary")
				relay.ServeHTTP(httptest.NewRecorder(), req)
			}
			wantFailure(t, r.wrap("chat_stream", relay.err), runtime.ErrorRateLimited, http.StatusTooManyRequests, 7*time.Second, calls == 0)
		})
	}
}

// Studio tells a room that a rate_limited turn starts again by itself, which a
// turn that has begun never does.
// Studio 会告诉房间 rate_limited 的回合稍后自动开始，而已经开始的回合不会。
func TestAgentRoomUpstreamLimit(t *testing.T) {
	r := agentRuntime(t, limitedUpstream(0, http.StatusTooManyRequests))
	useWaitClock(r)
	room := &roomTurn{usage: func(runtime.Usage) error { return nil }}
	err := runLimitedTask(t, r, 1, agentInput{prompt: "p", room: room})
	wantFailure(t, r.wrap(agentRunOperation, err), runtime.ErrorUpstream, http.StatusTooManyRequests, 0, false)
}
