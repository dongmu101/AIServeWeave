package codexcli

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"time"

	"AIServeWeave/common/idgen"
	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/internal/cliphase"
)

// Only an exact continuation can take a parked process. A detached worker
// has no inference in flight: it is waiting for a tool result or a user.
const (
	sessionIdle      = 90 * time.Second
	maxIdleSessions  = 4
	maxSessionRounds = 64
)

type chatSession struct {
	*serverProcess
	thread chatThread
	cancel context.CancelFunc
	rounds int
	parked time.Time
	timer  *time.Timer
}

func (s *chatSession) dispose(err error) error {
	err = s.close(err)
	s.cancel()
	_ = os.RemoveAll(s.dir)
	return err
}

type sessionKey [sha256.Size]byte

// Include both names and wire definitions: aliases alone do not identify a
// client's tool set. Never index on a prompt or caller-provided session ID alone.
func continuationKey(scope [32]byte, req runtime.ChatRequest, in chatInput, history []any) sessionKey {
	h := sha256.New()
	enc := json.NewEncoder(h)
	// All fields have passed prepareChat's JSON and size checks.
	_ = enc.Encode([]any{scope, req.PublicModel, req.Model, req.ToolChoice, in.tools, in.original, in.schema, in.effort, in.summary})
	_ = enc.Encode(history)
	return sessionKey(h.Sum(nil))
}

func (r *Runtime) takeSession(key sessionKey) *chatSession {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.sessions[key]
	if s == nil || !s.timer.Stop() {
		return nil
	}
	delete(r.sessions, key)
	return s
}

// The timer and the next request compete for exclusive ownership under mu.
// Each process holds one wg reference from launch until it is reaped.
func (r *Runtime) parkSession(s *chatSession, key sessionKey, ttl time.Duration) bool {
	r.mu.Lock()
	if r.closed || r.sessions[key] != nil {
		r.mu.Unlock()
		return false
	}
	if r.sessions == nil {
		r.sessions = make(map[sessionKey]*chatSession)
	}
	var victim *chatSession
	if len(r.sessions) >= min(r.cfg.MaxConcurrent, maxIdleSessions) {
		var oldest sessionKey
		for k, v := range r.sessions {
			if victim == nil || v.parked.Before(victim.parked) {
				oldest, victim = k, v
			}
		}
		if !victim.timer.Stop() {
			r.mu.Unlock()
			return false
		}
		delete(r.sessions, oldest)
	}
	s.parked = time.Now()
	r.sessions[key] = s
	s.timer = time.AfterFunc(ttl, func() {
		r.mu.Lock()
		delete(r.sessions, key)
		r.mu.Unlock()
		r.reapSession(s)
	})
	r.mu.Unlock()
	if victim != nil {
		r.reapSession(victim)
	}
	return true
}

func (r *Runtime) reapSession(s *chatSession) {
	_ = s.dispose(nil)
	r.wg.Done()
}

// Called after Close sets closed, so no more sessions can be parked.
func (r *Runtime) drainSessions() {
	r.mu.Lock()
	var idle []*chatSession
	for key, s := range r.sessions {
		if s.timer.Stop() {
			delete(r.sessions, key)
			idle = append(idle, s)
		}
	}
	r.mu.Unlock()
	for _, s := range idle {
		r.reapSession(s)
	}
}

func (r *Runtime) runChatRound(ctx context.Context, req runtime.ChatRequest, in chatInput, round *cliphase.Round, touch func(), emit func(runtime.ChatEvent) error) (mode, code string, err error) {
	scope := runtime.ChatScopeFrom(ctx)
	scoped := scope.Conversation
	last := in.items[len(in.items)-1].(map[string]any)
	var s *chatSession
	mode = "cold"
	if len(in.items) > 1 && (last["type"] == "function_call_output" || (scoped && last["role"] == "user")) {
		key := continuationKey(scope.Digest, req, in, in.items[:len(in.items)-1])
		s = r.takeSession(key)
		if s != nil {
			mode = "thread"
			if len(s.thread.callback) > 0 {
				mode = "tool"
			}
		}
	}
	code, err = r.serveSession(ctx, s, req, in, round, touch, emit)
	// A dead child's first write did not reach the CLI. Never replay after
	// a partial write, a submitted turn, or an emitted event.
	if s != nil && errors.Is(err, errNotSent) && ctx.Err() == nil {
		mode = "restart"
		code, err = r.serveSession(ctx, nil, req, in, round, touch, emit)
	}
	return mode, code, err
}

func (r *Runtime) serveSession(ctx context.Context, s *chatSession, req runtime.ChatRequest, in chatInput, round *cliphase.Round, touch func(), emit func(runtime.ChatEvent) error) (code string, err error) {
	scope := runtime.ChatScopeFrom(ctx)
	if s == nil {
		lifetime, cancel := context.WithCancel(r.root)
		proc, startErr := launchServer(lifetime, r.executable, r.env, false, round.Timeline)
		if startErr != nil {
			cancel()
			return "", startErr
		}
		s = &chatSession{serverProcess: proc, cancel: cancel}
		r.wg.Add(1)
	}
	kept := false
	defer func() {
		if !kept {
			err = s.dispose(err)
			r.wg.Done()
		}
	}()
	p := s.p
	p.round, p.phases, p.activity = round, round.Timeline, touch
	p.retries = 0
	p.report = Report{}
	stop := context.AfterFunc(ctx, s.cancel)
	defer stop()
	var text strings.Builder
	var call *runtime.ToolCallDelta
	// A resumed tool is still in the same CLI turn, but belongs to a new
	// Chat Completions response. Keep the CLI turn ID for protocol checks.
	var responseID string
	if len(s.thread.callback) != 0 {
		responseID = idgen.New()
	}
	err = s.thread.run(p, s.dir, req, in, accountInstructions(r.env), func(event runtime.ChatEvent) error {
		if responseID != "" {
			event.ID = responseID
		}
		text.WriteString(event.Delta.Content)
		if len(event.Delta.ToolCalls) == 1 {
			// A fresh single-use handle also isolates legacy Gateways without a
			// trusted session scope. The CLI's RPC id remains private to this process.
			var token [16]byte
			rand.Read(token[:])
			event.Delta.ToolCalls[0].ID = "call_" + hex.EncodeToString(token[:])
			c := event.Delta.ToolCalls[0]
			call = &c
		}
		return emit(event)
	})
	round.Retries = p.retries
	code = p.report.FailureCode
	s.rounds++
	if !stop() || ctx.Err() != nil || err != nil || s.rounds >= maxSessionRounds || (call == nil && (!scope.Conversation || text.Len() == 0)) {
		return code, err
	}
	expected := in.items
	if text.Len() != 0 {
		expected = append(expected, map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]string{"type": "output_text", "text": text.String()}}})
	}
	if call != nil {
		expected = append(expected, map[string]any{"type": "function_call", "call_id": call.ID, "name": wireToolName(call.Function.Name), "arguments": call.Function.Arguments})
	}
	p.round, p.phases, p.activity = nil, nil, nil
	kept = r.parkSession(s, continuationKey(scope.Digest, req, in, expected), sessionIdle)
	return code, nil
}
