package httpapi_test

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	tunnelv1 "AIServeWeave/api/proto/tunnel/v1"
	rt "AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveGateway/httpapi"
	"AIServeWeave/service/aiServeWeaveGateway/internal/gatewaytest"
)

func TestNativeRoundLogsStayLocal(t *testing.T) {
	for _, tc := range []struct {
		name            string
		kind            rt.Kind
		guarded, stream bool
	}{
		{"normal", rt.KindClaude, false, false}, {"guarded", rt.KindClaude, true, true}, {"api", rt.KindOllama, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			srv, h := newImagesServer(t, httpapi.Config{Verifier: acceptingVerifier(), Logger: slog.New(slog.NewJSONHandler(&logs, nil))})
			snap := nativeSnapshot("backend", "claude-x", true)
			snap.Descriptor.Kind = tc.kind
			events, _, _, _ := nativeScenario(1)
			events[0] = strings.Replace(events[0], `"input_tokens":12`, `"input_tokens":2,"cache_read_input_tokens":6,"cache_creation_input_tokens":2,"cache_creation":{"ephemeral_5m_input_tokens":2,"ephemeral_1h_input_tokens":0}`, 1)
			handler := messagesEventsHandler(events, nil, nil)
			sent := make(chan string, 1)
			connectNode(t, h, "node", "backend", snap, func(headers *tunnelv1.RequestHeaders, data [][]byte, reply func(*tunnelv1.AgentFrame) error) error {
				sent <- string(headers.Payload) + string(bytes.Join(data, nil))
				return handler(headers, data, reply)
			})
			req := nativeMessagesRequest(t, srv.URL, tc.stream)
			setClaudeClientHeaders(req.Header)
			req.Header.Set("X-Claude-Code-Agent-Id", "PRIVATE_SESSION_AGENT")
			req.Header.Set("X-Claude-Code-Parent-Agent-Id", "PRIVATE_SESSION_PARENT")
			if tc.guarded {
				const guarded = `{"model":"claude-x","max_tokens":1024,"stream":true,"safeguards":[{"type":"dangerous_tool_use","classifier_context":{"hint":"PRIVATE_POLICY"}}],"messages":[{"role":"user","content":"hi"}]}`
				req.Body = io.NopCloser(strings.NewReader(guarded))
				req.ContentLength = int64(len(guarded))
			}
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(res.Body)
			res.Body.Close()
			srv.Close()
			if res.StatusCode != 200 || err != nil {
				t.Fatalf("HTTP %d", res.StatusCode)
			}
			if tc.stream && (strings.Count(string(data), "event: message_stop") != 1 || strings.Contains(string(data), "event: error")) {
				t.Fatal("missing or duplicated terminal event")
			}
			var tunnel string
			select {
			case tunnel = <-sent:
			case <-time.After(gatewaytest.Timeout):
				t.Fatal("no tunnel request")
			}
			if strings.Contains(logs.String(), "PRIVATE_") || strings.Contains(tunnel, "PRIVATE_SESSION") ||
				strings.Contains(logs.String(), clientSessionID) || strings.Contains(tunnel, clientSessionID) {
				t.Fatal("private scope escaped")
			}
			count := 0
			for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
				var entry map[string]any
				if json.Unmarshal([]byte(line), &entry) != nil || entry["msg"] != "Claude native round" {
					continue
				}
				count++
				tag, _ := entry["native_session"].(string)
				if len(tag) != 32 || strings.Contains(string(data)+tunnel, tag) || entry["completed"] != true || entry["guarded"] != tc.guarded || entry["cache_read_ratio"] != 0.6 || entry["first_content_ms"] == nil || entry["tool_call_count"] != float64(1) {
					t.Fatal("missing metrics or non-local label")
				}
			}
			if (tc.kind == rt.KindClaude && count != 1) || (tc.kind != rt.KindClaude && count != 0) {
				t.Fatalf("round logs=%d", count)
			}
		})
	}
}
