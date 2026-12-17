package claudecode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"AIServeWeave/common/metrics"
	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/internal/cliphase"
)

func TestBridgeStdinLimit(t *testing.T) {
	// A missing executable makes any attempt to spawn the CLI observable.
	r, err := NewFactory("missing-claude-fixture")(runtime.Config{ID: "fixture", Kind: runtime.KindClaude}, runtime.Dependencies{Clock: runtime.NewSystemClock()})
	if err != nil {
		t.Fatal(err)
	}
	rt := r.(*Runtime)
	defer rt.Close()
	rt.models = map[string]struct{}{"sonnet": {}}
	for _, tc := range []struct {
		name   string
		size   int
		folded bool
		want   int
	}{
		{"exact", 10 << 20, false, 0}, {"over", (10 << 20) + 1, false, 413}, {"history", 10 << 20, true, 413},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := testMessagesRequest()
			req.Messages[0].Content = json.RawMessage(`"` + strings.Repeat("a", tc.size) + `"`)
			if tc.folded {
				req.Messages = append(req.Messages, bridgeMessage{Role: "user", Content: json.RawMessage(`"more"`)})
			}
			body, _ := json.Marshal(req)
			stream, err := rt.Messages(t.Context(), runtime.MessagesRequest{TenantID: "t", KeyID: "k", Model: "sonnet", JSON: body})
			if err == nil {
				defer stream.Close()
				_, err = stream.Recv()
			}
			var failure *runtime.RuntimeError
			if !errors.As(err, &failure) || failure.StatusCode != tc.want || failure.Retryable {
				t.Fatalf("unexpected error: %+v", err)
			}
			if tc.want == 413 && runtime.MessagesRejectionMessage(err) != "capability_rejected: prompt_too_long" {
				t.Fatal(err)
			}
			if tc.want == 0 && failure.Code != runtime.ErrorUpstream {
				t.Fatal(err)
			}
		})
	}
}

func TestBridgePromptTooLong(t *testing.T) {
	const synthetic = `{"type":"assistant","error":"invalid_request","is_api_error_message":true,"message":{"model":"<synthetic>","content":[{"type":"text","text":"Prompt is too long"}]}}`
	for _, tc := range []struct {
		name, wire string
		reject     bool
	}{
		{"local", synthetic, true}, {"ordinary text", strings.Replace(synthetic, "<synthetic>", "sonnet", 1), false}, {"unrelated", strings.Replace(synthetic, "invalid_request", "server_error", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &messagesSession{ctx: t.Context(), request: testMessagesRequest()}
			_, err := bridgeEvents(strings.NewReader(tc.wire+"\n"+`{"type":"result","subtype":"success","is_error":true}`), s)
			if tc.reject {
				var e *runtime.RuntimeError
				if !errors.As(err, &e) || e.StatusCode != 400 || runtime.MessagesRejectionMessage(err) != "capability_rejected: prompt_too_long" {
					t.Fatal(err)
				}
			} else if !errors.Is(err, errCLIResult) {
				t.Fatal(err)
			}
		})
	}
}

func TestHeadlessRejectsSubagentEvents(t *testing.T) {
	for _, kind := range []string{"user", "assistant", "stream_event"} {
		t.Run(kind, func(t *testing.T) {
			var input bytes.Buffer
			fmt.Fprintf(&input, `{"type":%q,"parent_tool_use_id":"PRIVATE"}`+"\n", kind)
			fixtureRound(&input, "", "answer")
			fmt.Fprintln(&input, `{"type":"result","subtype":"success"}`)
			s := &messagesSession{ctx: t.Context(), request: testMessagesRequest(), events: make(chan bridgeEvent, 16), changed: make(chan struct{})}
			_, err := bridgeEvents(&input, s)
			if !errors.Is(err, errUnsafeTools) || strings.Contains(err.Error(), "PRIVATE") || len(s.events) != 0 {
				t.Fatalf("err=%v, events=%d", err, len(s.events))
			}
		})
	}
}

func TestToolFreeInitRefusesLocalBridge(t *testing.T) {
	s := &messagesSession{}
	if err := s.checkInit([]byte(`{"mcp_servers":[]}`), nil, 1); err != nil {
		t.Fatal(err)
	}
	if err := s.checkInit([]byte(`{"mcp_servers":[{"name":"aisw_bridge","status":"connected"}]}`), nil, 1); !errors.Is(err, errUnsafeTools) {
		t.Fatalf("accepted unrequested server: %v", err)
	}
}

func TestHeadlessInit(t *testing.T) {
	for _, tc := range []struct{ name, fields, reason string }{
		{"bypass", `"permissionMode":"bypassPermissions","mcp_servers":[{"name":"aisw_bridge","status":"connected"}]`, "unexpected_permission_mode"},
		{"connected", `"permissionMode":"dontAsk","mcp_servers":[{"name":"aisw_bridge","status":"connected"}]`, ""},
		{"pending", `"mcp_servers":[{"name":"aisw_bridge","status":"pending"}]`, ""},
		{"missing", `"mcp_servers":[]`, "mcp_bridge_missing"},
		{"no registrations", `"tools":[]`, "mcp_bridge_missing"},
		{"broken", `"mcp_servers":[{"name":"aisw_bridge","status":"failed"}]`, "mcp_bridge_unavailable"},
		{"skipped", `"mcp_server_errors":[{"name":"aisw_bridge","message":"PRIVATE"}]`, "mcp_bridge_invalid"},
		{"unexpected", `"mcp_servers":[{"name":"PRIVATE","status":"pending"}]`, "unexpected_mcp_server"},
		{"legacy", `"tools":["mcp__aisw_bridge__Read"]`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var input bytes.Buffer
			fmt.Fprintf(&input, `{"type":"system","subtype":"init",%s}`+"\n", tc.fields)
			fixtureRound(&input, "", "answer")
			fmt.Fprintln(&input, `{"type":"result","subtype":"success"}`)
			s := &messagesSession{ctx: t.Context(), request: testMessagesRequest(), events: make(chan bridgeEvent, 16), changed: make(chan struct{})}
			_, err := bridgeEvents(&input, s)
			var e *cliEventError
			if tc.reason == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if !errors.As(err, &e) || e.reason != tc.reason || strings.Contains(err.Error(), "PRIVATE") {
				t.Fatalf("unexpected init outcome: %#v", err)
			}
		})
	}
}

func TestHeadlessRetryDiagnostics(t *testing.T) {
	var logs bytes.Buffer
	registry := metrics.New(cliphase.Descriptions())
	rt, err := NewFactory(os.Args[0])(runtime.Config{ID: "fixture", Kind: runtime.KindClaude}, runtime.Dependencies{Clock: runtime.NewSystemClock(), Metrics: registry, Logger: slog.New(slog.NewJSONHandler(&logs, nil))})
	if err != nil {
		t.Fatal(err)
	}
	r := rt.(*Runtime)
	defer r.Close()
	r.models = map[string]struct{}{"sonnet": {}}
	r.bridge.start = func(s *messagesSession) {
		var wire bytes.Buffer
		fmt.Fprintln(&wire, `{"type":"system","subtype":"api_retry","error_status":429,"attempt":2,"retry_delay_ms":500,"session_id":"PRIVATE"}`)
		fmt.Fprintln(&wire, `{"type":"system","subtype":"api_retry","error_status":529,"retry_delay_ms":250}`)
		fmt.Fprintln(&wire, `{"type":"system","subtype":"api_retry","error":"PRIVATE","retry_delay_ms":-1}`)
		fmt.Fprintln(&wire, `{"type":"system","subtype":"api_retry","error":"authentication_failed","retry_delay_ms":0}`)
		fixtureRound(&wire, "", "answer")
		fmt.Fprintln(&wire, `{"type":"result","subtype":"success"}`)
		final, err := bridgeEvents(&wire, s)
		_ = s.send(final, err)
	}
	body, _ := json.Marshal(testMessagesRequest())
	var timing runtime.RequestTiming
	ctx := runtime.WithRequestTimingObserver(context.Background(), func(v runtime.RequestTiming) { timing = v })
	stream, err := r.Messages(ctx, runtime.MessagesRequest{Model: "sonnet", JSON: body, TenantID: "tenant", KeyID: "key"})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	for {
		_, e := stream.Recv()
		if e == io.EOF {
			break
		}
		if e != nil {
			t.Fatal(e)
		}
	}
	var out strings.Builder
	if err := registry.Render(&out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), `"cli_api_retries":4`) || !strings.Contains(logs.String(), `"cli_retry_delay_ms":750`) || strings.Contains(logs.String()+out.String(), "PRIVATE") {
		t.Fatalf("diagnostics: %s %s", &logs, out.String())
	}
	for _, cause := range []string{"rate_limit", "overloaded", "authentication", "other"} {
		if !strings.Contains(out.String(), `reason="`+cause+`"`) {
			t.Errorf("missing %s: %s", cause, out.String())
		}
	}
	if timing.ClaudeRetries != 4 || timing.ClaudeRetryDelay != 750*time.Millisecond {
		t.Fatalf("timing=%v", timing)
	}
}

func TestHeadlessRoundIsolation(t *testing.T) {
	s := &messagesSession{request: testMessagesRequest()}
	s.request.cliModel = "sonnet"
	if err := s.checkInit([]byte(`{"model":"PRIVATE","plugin_errors":[{"message":"PRIVATE"}],"mcp_servers":[{"name":"aisw_bridge","status":"connected"}],"capabilities":["future"]}`), nil, 1); err != nil {
		t.Fatal(err)
	}
	s.noteRetry([]byte(`{"error_status":502,"retry_delay_ms":300}`))
	first := s.takeStats()
	s.noteRetry([]byte(`{"error":"rate_limit","retry_delay_ms":40}`))
	second := s.takeStats()
	if first.retries["server_error"] != 1 || first.count != 1 || first.delay != 300*time.Millisecond || !first.modelMismatch || first.pluginErrors != 1 {
		t.Fatal(first)
	}
	if second.retries["rate_limit"] != 1 || second.count != 1 || second.delay != 40*time.Millisecond || second.modelMismatch || second.pluginErrors != 0 {
		t.Fatal(second)
	}
	if strings.Contains(fmt.Sprint(first.report(nil, "", nil)), "PRIVATE") {
		t.Fatal("CLI metadata leaked")
	}
}

func TestHeadlessLocalLimitContract(t *testing.T) {
	program := installedContractCLI(t)
	env := nativeFixtureEnvironment(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/messages") {
			t.Error("local rejection reached API")
		}
		_, _ = io.WriteString(w, "{}")
	}))
	b := newMessagesBridge(program, "claude-opus-5-5", nil, runtime.NewSystemClock())
	b.env = env
	defer b.close()
	req := testMessagesRequest()
	req.Model = b.model
	req.Messages[0].Content = json.RawMessage(`"` + strings.Repeat("x", 9<<20) + `"`)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	s := &messagesSession{ctx: ctx, request: req, messages: req.Messages, processor: b.processor, events: make(chan bridgeEvent, 16), changed: make(chan struct{})}
	if err := b.runProcess(s); runtime.MessagesRejectionMessage(err) != "capability_rejected: prompt_too_long" {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestHeadlessNegotiation(t *testing.T) {
	for _, tc := range []struct {
		name        string
		ok, enabled bool
	}{{"new", true, true}, {"old", true, false}, {"broken", false, false}} {
		t.Run(tc.name, func(t *testing.T) {
			b := newMessagesBridge(os.Args[0], "sonnet", nil, runtime.NewSystemClock())
			defer b.close()
			b.env = append(probeEnv(os.Environ()), "AISW_CLAUDE_OPTIONS_FIXTURE="+tc.name)
			models, err := b.discoverModels(t.Context())
			if (err == nil) != tc.ok || (len(models) > 0) != tc.ok || b.noPermissionPrompts.Load() != tc.enabled {
				t.Fatalf("models=%v err=%v enabled=%v", models, err, b.noPermissionPrompts.Load())
			}
			if !tc.ok && !errors.Is(err, errRequiredOption) {
				t.Fatal(err)
			}
		})
	}
}

func TestHeadlessUpgradeRecovery(t *testing.T) {
	rt, err := NewFactory(os.Args[0])(runtime.Config{ID: "fixture", Kind: runtime.KindClaude}, runtime.Dependencies{Clock: runtime.NewSystemClock()})
	if err != nil {
		t.Fatal(err)
	}
	r := rt.(*Runtime)
	defer r.Close()
	if _, err := r.Discover(t.Context()); err != nil {
		t.Fatal(err)
	}
	original := r.bridge.cliEnv()
	r.bridge.env = append(original, "AISW_CLAUDE_OPTIONS_FIXTURE=broken")
	if _, err := r.Discover(t.Context()); err == nil || strings.Contains(err.Error(), "PRIVATE") {
		t.Fatalf("expected sanitized failure: %v", err)
	}
	if state, err := r.Health(t.Context()); err == nil || state.State != runtime.StateUnhealthy {
		t.Fatalf("incompatible CLI remained healthy: %v", err)
	}
	if session, err := r.bridge.acquire(principal{"t", "k"}, testMessagesRequest()); err == nil || session != nil {
		t.Fatal("incompatible CLI admitted a new session")
	}
	r.bridge.env = original
	if _, err := r.Discover(t.Context()); err != nil {
		t.Fatal(err)
	}
	if state, err := r.Health(t.Context()); err != nil || state.State != runtime.StateHealthy {
		t.Fatalf("compatible CLI remained blocked: %v", err)
	}
}

func TestHeadlessMCPContract(t *testing.T) {
	program := installedContractCLI(t)
	var calls atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/messages") {
			_, _ = io.WriteString(w, "{}")
			return
		}
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		var wire bytes.Buffer
		switch calls.Add(1) {
		case 1:
			if !bytes.Contains(raw, []byte("mcp__aisw_bridge__Read")) {
				t.Error("caller tool absent")
			}
			fixtureRound(&wire, "call-1", "")
		case 2:
			if !bytes.Contains(raw, []byte("fixture-result")) {
				t.Error("caller tool result absent")
			}
			fixtureRound(&wire, "", "fixture-complete")
		default:
			t.Error("unexpected inference")
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for line := range bytes.Lines(wire.Bytes()) {
			var envelope struct{ Event json.RawMessage }
			_ = json.Unmarshal(line, &envelope)
			var event struct{ Type string }
			_ = json.Unmarshal(envelope.Event, &event)
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event.Type, envelope.Event)
		}
	}))
	defer api.Close()
	b := newMessagesBridge(program, "claude-sonnet-4-6", map[string]principal{"fixture": {"tenant", "key"}}, runtime.NewSystemClock())
	defer b.close()
	b.env = append(withAccountDir(probeEnv(os.Environ()), t.TempDir()), "ANTHROPIC_API_KEY=loopback-fixture-only", "ANTHROPIC_BASE_URL="+api.URL, "DISABLE_TELEMETRY=1", "DISABLE_NON_ESSENTIAL_MODEL_CALLS=1")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if _, err := b.discoverModels(ctx); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 0 {
		t.Fatal("initialize made an inference request")
	}
	t.Logf("permission_prompts_none=%t", b.noPermissionPrompts.Load())
	req := testMessagesRequest()
	req.Model = b.model
	send := func() *httptest.ResponseRecorder {
		body, _ := json.Marshal(req)
		r := httptest.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1/v1/messages", bytes.NewReader(body))
		r.Header.Set("X-Api-Key", "fixture")
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		b.ServeHTTP(w, r)
		return w
	}
	req = continuation(t, req, send(), "fixture-result")
	if w := send(); w.Code != 200 || !strings.Contains(w.Body.String(), "fixture-complete") || calls.Load() != 2 {
		t.Fatalf("continuation status=%d calls=%d", w.Code, calls.Load())
	}
}
