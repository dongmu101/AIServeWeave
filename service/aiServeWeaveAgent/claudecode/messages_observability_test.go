package claudecode

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"AIServeWeave/common/reqid"
	"AIServeWeave/common/runtime"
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
		s := &messagesSession{ctx: t.Context(), request: testMessagesRequest(), events: make(chan bridgeEvent, 4)}
		_, cause := bridgeEvents(strings.NewReader(tc.event+"\n"+`{"type":"result","is_error":true}`+"\n"), s)
		public := r.roundError(cause)
		r.Close()
		var log map[string]any
		if !errors.Is(public, &runtime.RuntimeError{Code: runtime.ErrorRateLimited}) || json.Unmarshal(logs.Bytes(), &log) != nil ||
			log["reason"] != "quota_exhausted" || log["limit_source"] != tc.source || log["limit_window"] != tc.window ||
			log["hold_scope"] != tc.scope || log["reset_known"] != tc.reset || (log["resets_at"] != nil) != tc.reset || strings.Contains(logs.String(), "private-marker") {
			t.Fatalf("quota diagnostic=%s, error=%v", &logs, public)
		}
	}
}
