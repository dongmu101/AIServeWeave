//go:build darwin || linux || windows

package codexcli

import (
	"context"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"AIServeWeave/common/runtime"
)

func onlyIdle(t *testing.T, r *Runtime) (sessionKey, *chatSession) {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.sessions) != 1 {
		t.Fatalf("idle=%d want 1", len(r.sessions))
	}
	for k, s := range r.sessions {
		return k, s
	}
	panic("unreachable")
}

func TestSessionLifecycle(t *testing.T) {
	r := fixtureRuntime(t)
	req := chatRequest()
	if _, err := r.Chat(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	if len(r.sessions) != 0 {
		t.Fatal("anonymous completed thread retained")
	}
	ctx := runtime.WithChatScope(t.Context(), runtime.ChatScope{Digest: [32]byte{1}, Conversation: true})
	first, err := r.Chat(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	_, s := onlyIdle(t, r)
	req.Messages = append(req.Messages, first.Message, runtime.ChatMessage{Role: "user", Content: "next"})
	if _, err := r.Chat(ctx, req); err != nil {
		t.Fatal(err)
	}
	key, next := onlyIdle(t, r)
	if s != next || next.rounds != 2 {
		t.Fatal("expected process and thread reuse")
	}
	if r.takeSession(key) != s {
		t.Fatal("missing session")
	}
	if !r.parkSession(s, key, time.Millisecond) {
		t.Fatal("unable to park")
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(s.dir); os.IsNotExist(err) {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("expired process directory remains")
}

func TestSessionBinding(t *testing.T) {
	r := fixtureRuntime(t)
	req := chatRequest()
	req.Model = "tool-model"
	first, err := r.Chat(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	k, s := onlyIdle(t, r)
	req.Messages = append(req.Messages, first.Message)
	key := func(scope [32]byte) sessionKey {
		in, err := prepareChat(req)
		if err != nil {
			t.Fatal(err)
		}
		return continuationKey(scope, req, in, in.items[:len(in.items)-1])
	}
	req.Messages = append(req.Messages, runtime.ChatMessage{Role: "tool", ToolCallID: first.Message.ToolCalls[0].ID, Content: "done"})
	if key([32]byte{}) != k || key([32]byte{1}) == k {
		t.Fatal("wrong scope binding")
	}
	req.Messages[0].Content = "other"
	if key([32]byte{}) == k {
		t.Fatal("history not bound")
	}
	req.Messages[0].Content = "Hello"
	req.Model = "changed"
	if key([32]byte{}) == k {
		t.Fatal("model not bound")
	}
	req.Model = "tool-model"
	req.Tools[0].Function.Description = "new schema"
	if key([32]byte{}) == k {
		t.Fatal("tool set not bound")
	}
	req.Tools[0].Function.Description = ""
	req.Messages[1].ToolCalls[0].Function.Arguments = `{"x":1}`
	if key([32]byte{}) == k {
		t.Fatal("arguments not bound")
	}
	var claims atomic.Int32
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			if r.takeSession(k) != nil {
				claims.Add(1)
			}
		})
	}
	wg.Wait()
	if claims.Load() != 1 {
		t.Fatalf("claims=%d", claims.Load())
	}
	r.reapSession(s)
}

func TestSessionCapacityAndClose(t *testing.T) {
	r := fixtureRuntime(t)
	req := chatRequest()
	req.Model = "tool-model"
	var firstDir string
	for i := 0; i < maxIdleSessions+1; i++ {
		if _, err := r.Chat(t.Context(), req); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			_, s := onlyIdle(t, r)
			firstDir = s.dir
		}
	}
	if len(r.sessions) != maxIdleSessions {
		t.Fatalf("idle=%d", len(r.sessions))
	}
	if _, err := os.Stat(firstDir); !os.IsNotExist(err) {
		t.Fatal("oldest session not reclaimed")
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if len(r.sessions) != 0 {
		t.Fatal("runtime leaked idle sessions")
	}
}

func TestResumedStreamCancellation(t *testing.T) {
	r := fixtureRuntime(t)
	req := chatRequest()
	req.Model = "tool-model"
	first, err := r.Chat(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	_, s := onlyIdle(t, r)
	req.Messages = append(req.Messages, first.Message, runtime.ChatMessage{Role: "tool", ToolCallID: first.Message.ToolCalls[0].ID, Content: "resumed"})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stream, err := r.ChatStream(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := stream.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.dir); !os.IsNotExist(err) {
		t.Fatal("canceled reused process not reaped")
	}
}

type brokenPipe int

func (w brokenPipe) Write([]byte) (int, error) { return int(w), os.ErrClosed }

func TestDeadToolSession(t *testing.T) {
	for _, written := range []brokenPipe{0, 1} {
		r := fixtureRuntime(t)
		req := chatRequest()
		req.Model = "tool-model"
		first, err := r.Chat(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		_, s := onlyIdle(t, r)
		s.p.output = written
		req.Messages = append(req.Messages, first.Message, runtime.ChatMessage{Role: "tool", ToolCallID: first.Message.ToolCalls[0].ID, Content: "result"})
		result, err := r.Chat(t.Context(), req)
		if written == 0 && (err != nil || result.Message.Content != "result") {
			t.Fatalf("cold fallback failed: %v", err)
		}
		if written > 0 && err == nil {
			t.Fatal("retried after an ambiguous write")
		}
	}
}

func TestConsecutiveToolRounds(t *testing.T) {
	r := fixtureRuntime(t)
	req := chatRequest()
	req.Model = "tool-model"
	seen := map[string]bool{}
	var first *chatSession
	for i := range 10 {
		response, err := r.Chat(t.Context(), req)
		if err != nil || len(response.Message.ToolCalls) != 1 {
			t.Fatalf("round %d: %v", i, err)
		}
		_, s := onlyIdle(t, r)
		if i == 0 {
			first = s
		}
		id := response.Message.ToolCalls[0].ID
		if seen[id] || s != first || s.rounds != i+1 {
			t.Fatalf("round %d lost process or repeated a handle", i)
		}
		seen[id] = true
		output := "request next tool"
		if i == 9 {
			output = "answer"
		}
		req.Messages = append(req.Messages, response.Message, runtime.ChatMessage{Role: "tool", ToolCallID: id, Content: output})
	}
	response, err := r.Chat(t.Context(), req)
	if err != nil || response.Message.Content != "answer" || len(r.sessions) != 0 {
		t.Fatalf("did not finish original turn: %v", err)
	}
}
