//go:build darwin || linux

package e2e

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/cliagent"
	"AIServeWeave/service/aiServeWeaveGateway/httpapi"
	"AIServeWeave/service/aiServeWeaveGateway/scheduler"
)

// Verify that a caller can return its tool result through a different Gateway
// replica. agy receives a new prompt with the full tool history on that round.
func TestAntigravityCallerToolsThroughTunnel(t *testing.T) {
	const fake = `#!/bin/sh
case "$1" in
  models) printf 'agy-model\tAntigravity Model\n'; exit ;;
esac
case "$*" in
  *--json-schema*) ;;
  *) exit 1 ;;
esac
prompt=$(cat)
case "$prompt" in
  *unique-caller-result*) payload='{"content":"unique-caller-result"}' ;;
  *) payload='{"tool_call":{"name":"read_file","arguments":{"path":"caller-only.txt"}}}' ;;
esac
printf '{"event":"result","result":{"status":"SUCCESS","structured_output":%s,"usage":{"input_tokens":4,"output_tokens":3}}}\n' "$payload"
`
	program := filepath.Join(t.TempDir(), "agy")
	if err := os.WriteFile(program, []byte(fake), 0o700); err != nil {
		t.Fatal(err)
	}
	f := newFleetWithBackend(t, 2, runtime.KindAntigravity, cliagent.NewFactory(program))
	f.awaitReady(f.replicas...)
	var urls []string
	for _, replica := range f.replicas {
		api := httpapi.New(scheduler.New(replica.server, scheduler.Config{}), httpapi.Config{Verifier: claudeLiveVerifier{}})
		t.Cleanup(api.Close)
		server := httptest.NewServer(api)
		t.Cleanup(server.Close)
		urls = append(urls, server.URL)
	}
	for _, tc := range []struct {
		name   string
		stream bool
	}{{"JSON", false}, {"SSE", true}} {
		t.Run(tc.name, func(t *testing.T) {
			tools := []any{json.RawMessage(`{"type":"function","function":{"name":"read_file","parameters":{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}}}`)}
			messages := []claudeChatMessage{{Role: "user", Content: "Read caller-only.txt using read_file."}}
			first, finish := postAgentChat(t, urls[0], "claude-live-first", "agy-model", messages, tools, tc.stream, 200, false)
			if finish != "tool_calls" || len(first.ToolCalls) != 1 || first.ToolCalls[0].Function.Name != "read_file" {
				t.Fatalf("first response = %+v, finish reason = %q", first, finish)
			}
			messages = append(messages, first, claudeChatMessage{Role: "tool", ToolCallID: first.ToolCalls[0].ID, Content: "unique-caller-result"})
			last, finish := postAgentChat(t, urls[1], "claude-live-first", "agy-model", messages, tools, tc.stream, 200, false)
			if last.Content != "unique-caller-result" || finish != "stop" {
				t.Fatalf("continuation = %+v, finish reason = %q", last, finish)
			}
		})
	}
}
