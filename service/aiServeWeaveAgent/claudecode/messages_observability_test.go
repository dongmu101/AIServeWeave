package claudecode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"AIServeWeave/common/reqid"
	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/cliusage"
)

// TestMessagesRoundDiagnostics checks delivered results and bounded, non-secret logs together.
// TestMessagesRoundDiagnostics 同时验证结果透传与有界、无敏感内容的运行日志。
func TestMessagesRoundDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		name, results, status string
		guarded, fail         bool
	}{
		{name: "compatibility", status: "not_requested"},
		{name: "missing", guarded: true, status: "missing"},
		{name: "available", guarded: true, results: `[{"type":"dangerous_tool_use","status":{"type":"available","tool_uses":{"private-marker-id":{"type":"evaluated","outcome":"not_flagged"}}}}]`, status: "available"},
		{name: "unavailable", guarded: true, results: `[{"type":"dangerous_tool_use","status":{"type":"unavailable","reason":"private-marker-reason"}}]`, status: "unavailable"},
		{name: "unsupported", guarded: true, results: `[{"type":"dangerous_tool_use","status":{"type":"unsupported"}}]`, status: "unsupported"},
		{name: "future status", guarded: true, results: `[{"type":"dangerous_tool_use","status":{"type":"private-marker-future"}}]`, status: "unknown"},
		{name: "future kind", guarded: true, results: `[{"type":"private-marker-kind","opaque":"private-marker"}]`, status: "missing"},
		{name: "null", guarded: true, results: `null`, status: "missing"},
		{name: "invalid", guarded: true, results: `{"private-marker":"invalid"}`, status: "invalid"},
		{name: "failed after verdict", guarded: true, fail: true, results: `[{"type":"dangerous_tool_use","status":{"type":"unavailable"}}]`, status: "unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			rt, err := NewFactory("unused")(runtime.Config{ID: "local", Kind: runtime.KindClaude}, runtime.Dependencies{
				Clock: runtime.NewSystemClock(), Logger: slog.New(slog.NewJSONHandler(&logs, nil)),
			})
			if err != nil {
				t.Fatal(err)
			}
			r := rt.(*Runtime)
			defer r.Close()
			r.models = map[string]struct{}{"sonnet": {}}
			r.bridge.start = func(s *messagesSession) {
				_ = s.send(json.RawMessage(`{"type":"message_start","message":{"id":"private-marker-message","type":"message","role":"assistant","content":[],"usage":{}}}`), nil)
				delta := map[string]any{"stop_reason": "end_turn"}
				if tc.results != "" {
					delta["safeguard_results"] = json.RawMessage(tc.results)
				}
				event, _ := json.Marshal(map[string]any{"type": "message_delta", "delta": delta})
				_ = s.send(event, nil)
				if tc.fail {
					_ = s.send(nil, errCLIExit)
				} else {
					_ = s.send(json.RawMessage(`{"type":"message_stop"}`), nil)
				}
			}
			req := testMessagesRequest()
			req.System = json.RawMessage(`"private-marker-system"`)
			if tc.guarded {
				req.Safeguards = guardedRequest().Safeguards
			}
			body, _ := json.Marshal(req)
			stream, err := r.Messages(reqid.WithValue(t.Context(), "test-id"), runtime.MessagesRequest{Model: req.Model, TenantID: "private-marker-tenant", KeyID: "private-marker-key", JSON: body})
			if err != nil {
				t.Fatal(err)
			}
			var delivered bytes.Buffer
			for {
				item, err := stream.Recv()
				if err != nil {
					if err != io.EOF && !tc.fail {
						t.Fatal(err)
					}
					break
				}
				delivered.Write(item.JSON)
			}
			_ = stream.Close()
			if tc.results != "" && !bytes.Contains(delivered.Bytes(), []byte(tc.results)) {
				t.Fatal("diagnostics changed the upstream result")
			}
			decoder := json.NewDecoder(&logs)
			var started, finished map[string]any
			for decoder.More() {
				var record map[string]any
				if err := decoder.Decode(&record); err != nil {
					t.Fatal(err)
				}
				data, _ := json.Marshal(record)
				if bytes.Contains(data, []byte("private-marker")) {
					t.Fatal("request or upstream payload reached diagnostic logs")
				}
				switch record["msg"] {
				case "Claude Messages round started":
					started = record
				case "Claude Messages round failed":
					if record["request_id"] != "test-id" || record["round_id"] != started["round_id"] {
						t.Fatal("uncorrelated failure")
					}
				case "Claude Messages round finished":
					finished = record
				}
			}
			path := "mcp_bridge"
			if tc.guarded {
				path = "native_safeguards"
			}
			outcome := "completed"
			if tc.fail {
				outcome = "failed"
			}
			if started["request_id"] != "test-id" || finished["request_id"] != "test-id" || finished["model"] != "sonnet" {
				t.Fatal("missing correlation fields")
			}
			if started["message_path"] != path || finished["message_path"] != path || started["round_id"] == "" || started["round_id"] != finished["round_id"] || finished["safeguard_status"] != tc.status || finished["outcome"] != outcome {
				t.Fatalf("round diagnostics = %v / %v", started, finished)
			}
		})
	}
}

func TestMessagesQuotaDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		event, source, window, scope string
		reset                        bool
	}{
		{`{"type":"assistant","error":"rate_limit","message":{"content":"private-marker"}}`, "assistant_rate_limit", "unknown", "model", false},
		{`{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","rateLimitType":"five_hour","resetsAt":2000000000}}`, "rate_limit_event", "five_hour", "account", true},
		{`{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","rateLimitType":"seven_day_opus"}}`, "rate_limit_event", "seven_day_opus", "model", false},
		{`{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","rateLimitType":"private-marker"}}`, "rate_limit_event", "unknown", "model", false},
	} {
		var logs bytes.Buffer
		rt, err := NewFactory("unused")(runtime.Config{ID: "local", Kind: runtime.KindClaude}, runtime.Dependencies{Clock: runtime.NewSystemClock(), Logger: slog.New(slog.NewJSONHandler(&logs, nil))})
		if err != nil {
			t.Fatal(err)
		}
		r := rt.(*Runtime)
		s := &messagesSession{ctx: t.Context(), request: testMessagesRequest(), events: make(chan bridgeEvent, 4), changed: make(chan struct{})}
		_, cause := bridgeEvents(strings.NewReader(tc.event+"\n"+`{"type":"result","is_error":true}`+"\n"), s)
		public := r.roundError(cause)
		r.Close()
		wantReason := "temporary_rate_limit"
		if tc.reset {
			wantReason = "upstream_rate_limit"
		}
		var failure *runtime.RuntimeError
		if !errors.As(public, &failure) || failure.RetryAfter <= 0 || (!tc.reset && failure.RetryAfter != 5*time.Second) {
			t.Fatalf("missing retry delay: %+v", failure)
		}
		var log map[string]any
		if !errors.Is(public, &runtime.RuntimeError{Code: runtime.ErrorRateLimited}) || json.Unmarshal(logs.Bytes(), &log) != nil ||
			log["reason"] != wantReason || log["limit_source"] != tc.source || log["limit_window"] != tc.window ||
			log["hold_scope"] != tc.scope || log["reset_known"] != tc.reset || (log["resets_at"] != nil) != tc.reset || strings.Contains(logs.String(), "private-marker") {
			t.Fatalf("quota diagnostic=%s, error=%v", &logs, public)
		}
	}
}

type quotaTurnClock struct {
	runtime.Clock
	now time.Time
}

func (c *quotaTurnClock) Now() time.Time { return c.now }

func TestClaudeTurnBackoffAndRecovery(t *testing.T) {
	clock := &quotaTurnClock{runtime.NewSystemClock(), time.Unix(1800000000, 0)}
	guard := cliusage.NewMonitor(clock, []cliusage.Provider{{RuntimeID: "local", Kind: runtime.KindClaude, Read: func(context.Context) (cliusage.Account, error) { return cliusage.Account{}, nil }}})
	rt, err := NewFactory("unused")(runtime.Config{ID: "local", Kind: runtime.KindClaude}, runtime.Dependencies{Clock: clock, Quota: guard, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	r := rt.(*Runtime)
	defer r.Close()
	req := testMessagesRequest()
	body, _ := json.Marshal(req)
	r.models = map[string]struct{}{req.Model: {}}
	call := func() error {
		stream, err := r.Messages(t.Context(), runtime.MessagesRequest{Model: req.Model, JSON: body, TenantID: "tenant", KeyID: "key", Native: true})
		if err != nil {
			return err
		}
		defer stream.Close()
		for {
			_, err = stream.Recv()
			if err == io.EOF {
				return nil
			}
			if err != nil {
				return err
			}
		}
	}
	check := func(err error, want string, wait time.Duration) {
		t.Helper()
		var e *runtime.RuntimeError
		if !errors.As(err, &e) || e.Code != runtime.ErrorRateLimited || e.Message != want || e.RetryAfter != wait {
			t.Fatalf("got %+v, want %s %s", err, want, wait)
		}
		if (e.ToolDelivery == runtime.ToolNotApplied) != (want == string(runtime.QuotaBackoff)) {
			t.Fatal("only a pre-dispatch hold can acknowledge non-delivery")
		}
	}
	reject := func(s *messagesSession) {
		_, err := bridgeEvents(strings.NewReader(`{"type":"rate_limit_event","rate_limit_info":{"status":"rejected"}}`+"\n"+`{"type":"result","is_error":true}`+"\n"), s)
		_ = s.send(nil, err)
	}
	r.bridge.start = reject
	check(call(), runtime.ClaudeTemporaryLimit, 5*time.Second)
	clock.now = clock.now.Add(time.Second)
	check(call(), string(runtime.QuotaBackoff), 4*time.Second)
	clock.now = clock.now.Add(4 * time.Second)
	check(call(), runtime.ClaudeTemporaryLimit, 10*time.Second)
	clock.now = clock.now.Add(10 * time.Second)
	r.bridge.start = func(s *messagesSession) {
		_ = s.send(json.RawMessage(`{"type":"message_start","message":{"role":"assistant","content":[],"usage":{}}}`), nil)
		_ = s.send(json.RawMessage(`{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`), nil)
		_ = s.send(json.RawMessage(`{"type":"message_stop"}`), nil)
	}
	if err := call(); err != nil {
		t.Fatal(err)
	}
	r.bridge.start = reject
	check(call(), runtime.ClaudeTemporaryLimit, 5*time.Second)
}

func TestBridgeRateLimitAfterToolDelivery(t *testing.T) {
	var logs bytes.Buffer
	rt, err := NewFactory("unused")(runtime.Config{ID: "local", Kind: runtime.KindClaude}, runtime.Dependencies{Clock: runtime.NewSystemClock(), Logger: slog.New(slog.NewJSONHandler(&logs, nil))})
	if err != nil {
		t.Fatal(err)
	}
	r := rt.(*Runtime)
	defer r.Close()
	r.models = map[string]struct{}{"sonnet": {}}
	r.bridge.keys = map[string]principal{"first": {"tenant", "key"}}
	r.bridge.start = func(s *messagesSession) {
		var wire bytes.Buffer
		fixtureRound(&wire, "upstream-1", "")
		if _, err := bridgeEvents(&wire, s); err != nil && !errors.Is(err, errMissingResult) {
			_ = s.send(nil, err)
			return
		}
		if _, err := s.callToolID(s.ctx, "read_file", json.RawMessage(`{"path":"caller-only.txt"}`), "upstream-1"); err != nil {
			_ = s.send(nil, err)
			return
		}
		_ = s.send(nil, &quotaError{scope: "sonnet"})
	}
	req := testMessagesRequest()
	req = continuation(t, req, sendMessages(r.bridge, req, "first"), "secret-result")
	stream, err := r.Messages(t.Context(), runtime.MessagesRequest{Model: req.Model, TenantID: "tenant", KeyID: "key", JSON: mustMarshal(req)})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	_, err = stream.Recv()
	var failure *runtime.RuntimeError
	if !errors.As(err, &failure) || failure.Code != runtime.ErrorRateLimited || failure.ToolDelivery != runtime.ToolApplied {
		t.Fatalf("wrong failure after delivery: %+v", err)
	}
	if strings.Contains(logs.String(), "secret-result") || !strings.Contains(logs.String(), "bridge_delivery_ms") || !strings.Contains(logs.String(), "bridge_tool_wait_ms") {
		t.Fatal("missing bridge timings or leaked result")
	}
}
