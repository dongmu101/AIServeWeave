package claudecode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"AIServeWeave/common/runtime"
)

func TestBridgeCallIdentityAndRoundLimit(t *testing.T) {
	s := &messagesSession{ctx: t.Context(), request: testMessagesRequest(), events: make(chan bridgeEvent, 256), pending: map[string]*pendingTool{}, changed: make(chan struct{})}
	var wire bytes.Buffer
	emitFixture(&wire, map[string]any{"type": "message_start"})
	for i := 0; i <= runtime.MaxBridgeToolsPerRound; i++ {
		block := messageBlock{Type: "tool_use", Name: "mcp__aisw_bridge__Read", ID: fmt.Sprintf("upstream-%d", i), Input: json.RawMessage("{}")}
		emitFixture(&wire, map[string]any{"type": "content_block_start", "index": i, "content_block": block})
		emitFixture(&wire, map[string]any{"type": "content_block_stop", "index": i})
	}
	if _, err := bridgeEvents(&wire, s); runtime.MessagesRejectionReason(err) != "tool_round_limit" || len(s.pending) != runtime.MaxBridgeToolsPerRound {
		t.Fatalf("limit: %d pending, err=%v", len(s.pending), err)
	}
	if _, err := s.callTool(t.Context(), "read_file", json.RawMessage("{}")); !errors.Is(err, errCallRejected) {
		t.Fatal("ambiguous callback without identity accepted")
	}
	if _, err := s.callToolID(t.Context(), "read_file", json.RawMessage(`{"path":"other"}`), "upstream-0"); !errors.Is(err, errCallRejected) {
		t.Fatal("wrong arguments accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.callToolID(ctx, "read_file", json.RawMessage("{}"), "upstream-0"); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled callback reserved result")
	}
	for _, p := range s.pending {
		if p.claimed {
			t.Fatal("invalid callback changed ownership")
		}
		p.result <- toolResult{Content: []messageBlock{{Type: "text", Text: p.upstreamID}}}
	}
	for i := runtime.MaxBridgeToolsPerRound - 1; i >= 0; i-- {
		id := fmt.Sprintf("upstream-%d", i)
		result, err := s.callToolID(t.Context(), "read_file", json.RawMessage("{}"), id)
		if err != nil || len(result.Content) != 1 || result.Content[0].Text != id {
			t.Fatalf("wrong mailbox for %s", id)
		}
	}
}

func TestBridgeMixedAdmissionPreservesOriginalSession(t *testing.T) {
	owner := principal{"tenant", "key"}
	b := newMessagesBridge("unused", "sonnet", map[string]principal{"first": owner}, runtime.NewSystemClock())
	defer b.close()
	b.account = &accountGuard{login: loginCheck{digest: "original"}, sessions: make(map[*messagesSession]chan struct{})}
	b.start = fixtureStart
	req := testMessagesRequest()
	req.Tools = append(req.Tools, bridgeTool{Name: "other", InputSchema: json.RawMessage(`{"type":"object"}`)})
	req = continuation(t, req, sendMessages(b, req, "first"), "already executed")
	mixed := req
	mixed.Messages = append([]bridgeMessage(nil), req.Messages...)
	last := &mixed.Messages[len(mixed.Messages)-1]
	results, _ := blocks(last.Content)
	add := func(text string) { last.Content = mustMarshal(append(results, messageBlock{Type: "text", Text: text})) }
	add("additional instructions")
	reject := func(who principal, bad messagesRequest) {
		t.Helper()
		if _, err := b.acquire(who, bad); !errors.Is(err, errCallRejected) {
			t.Fatalf("unsafe rebuild accepted: %v", err)
		}
	}
	reject(principal{"other", "key"}, mixed)
	reject(principal{"tenant", "other"}, mixed)
	changed := mixed
	changed.Model = "other"
	reject(owner, changed)
	changed = mixed
	changed.Tools = []bridgeTool{req.Tools[1], req.Tools[0]}
	reject(owner, changed)
	changed.Tools = []bridgeTool{req.Tools[0], req.Tools[1]}
	changed.Tools[1].Description = "changed definition"
	reject(owner, changed)
	changed = mixed
	changed.Messages = append([]bridgeMessage(nil), mixed.Messages...)
	changed.Messages[0].Content = mustMarshal("changed history")
	reject(owner, changed)
	for _, digest := range []string{"", "switched", "original"} {
		b.account.mu.Lock()
		b.account.login.digest = digest
		b.account.mu.Unlock()
		if digest != "original" {
			reject(owner, mixed)
		}
	}
	add(strings.Repeat("x", maxPipedTextBytes+1))
	if _, err := b.acquire(owner, mixed); runtime.MessagesRejectionReason(err) != "prompt_too_long" {
		t.Fatalf("large rebuild: %v", err)
	}
	if w := sendMessages(b, req, "first"); w.Code != 200 || !strings.Contains(w.Body.String(), "already executed") {
		t.Fatalf("original session lost after rejected rebuild: HTTP %d", w.Code)
	}
}

func TestBridgeSessionLoadCountsSharedAccountAndSkipsContendedSamples(t *testing.T) {
	b := newMessagesBridge("unused", "sonnet", nil, runtime.NewSystemClock())
	b.capacity = maxSessions
	b.account = &accountGuard{sessions: make(map[*messagesSession]chan struct{})}
	for range maxSessions - 1 {
		b.account.sessions[&messagesSession{ctx: t.Context()}] = nil
	}
	closed, cancel := context.WithCancel(t.Context())
	cancel()
	for _, s := range []*messagesSession{{ctx: t.Context()}, {ctx: t.Context(), initialized: true}, {ctx: t.Context(), waiting: true}, {ctx: t.Context(), busy: true, waiting: true}, {ctx: closed}} {
		b.sessions[s] = true
	}
	r := &Runtime{bridge: b}
	want := runtime.CLISessionLoad{Starting: 1, Generating: 1, WaitingTool: 2, Reclaimable: 1, Closing: 1, Available: 1}
	if l, ok := r.CLISessionLoad(); !ok || l != want {
		t.Fatalf("load %+v, ok=%t", l, ok)
	}
	b.account.mu.Lock()
	_, ok := r.CLISessionLoad()
	b.account.mu.Unlock()
	if ok {
		t.Fatal("contended sample reported as available")
	}
	b.account.sessions[&messagesSession{ctx: t.Context()}] = nil
	if l, ok := r.CLISessionLoad(); !ok || l.Available != 0 {
		t.Fatalf("shared account limit lost: %+v", l)
	}
}

func TestBridgeSharedCapacityReclaimsOnlyOwnIdleSession(t *testing.T) {
	b := newMessagesBridge("unused", "sonnet", nil, runtime.NewSystemClock())
	b.capacity = maxSessions
	b.account = &accountGuard{sessions: make(map[*messagesSession]chan struct{})}
	b.start = func(s *messagesSession) { <-s.ctx.Done() }
	defer b.close()
	for range maxSessions - 2 {
		b.account.sessions[&messagesSession{ctx: t.Context()}] = make(chan struct{})
	}
	owner := principal{"tenant", "key"}
	busy, err := b.acquire(owner, testMessagesRequest())
	if err != nil {
		t.Fatal(err)
	}
	waiting, err := b.acquire(owner, testMessagesRequest())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.acquire(owner, testMessagesRequest()); !errors.Is(err, errCapacity) {
		t.Fatalf("overcommitted login: %v", err)
	}
	waiting.mu.Lock()
	waiting.busy, waiting.waiting = false, true
	waiting.mu.Unlock()
	if _, err := b.acquire(owner, testMessagesRequest()); err != nil {
		t.Fatalf("did not reclaim the waiting session: %v", err)
	}
	if busy.ctx.Err() != nil || waiting.ctx.Err() == nil {
		t.Fatal("wrong session evicted")
	}
}

func TestBridgeRebuildRechecksLoginBeforeInference(t *testing.T) {
	b := newMessagesBridge(os.Args[0], "sonnet", nil, runtime.NewSystemClock())
	b.account = &accountGuard{}
	b.env = append(probeEnv(os.Environ()), "AISW_CLAUDE_USAGE_FIXTURE=1", "TEST_LOGIN=changed")
	digest := b.account.usage.loginDigest(authStatus{Email: "original", OrgID: "SECRET_ORG"})
	b.account.login = loginCheck{digest: digest}
	s := &messagesSession{ctx: t.Context(), request: testMessagesRequest(), loginDigest: digest, rebuild: true, prepared: &bridgeInput{prompt: "private fixture"}}
	var failure *runtime.RuntimeError
	if err := b.runProcess(s); !errors.As(err, &failure) || failure.Code != runtime.ErrorUpstream || failure.Operation != "account" {
		t.Fatalf("changed login was not blocked: %v", err)
	}
}
