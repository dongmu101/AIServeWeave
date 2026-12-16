//go:build darwin || linux

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/cliagent"
	"AIServeWeave/service/aiServeWeaveGateway/httpapi"
	"AIServeWeave/service/aiServeWeaveGateway/routing"
	"AIServeWeave/service/aiServeWeaveGateway/scheduler"
)

type quotaClaude struct {
	scriptedRuntime
	calls *atomic.Int32
}

func (r *quotaClaude) Discover(context.Context) (runtime.Discovery, error) {
	caps := runtime.CapabilitySet{
		runtime.CapabilityMessages:       {Level: runtime.SupportSupported},
		runtime.CapabilityMessagesNative: {Level: runtime.SupportSupported},
	}
	return runtime.Discovery{Capabilities: caps, Models: []runtime.Model{{ID: "claude-opus", Capabilities: caps}}}, nil
}

func (r *quotaClaude) Messages(_ context.Context, req runtime.MessagesRequest) (runtime.Stream[runtime.MessagesEvent], error) {
	r.calls.Add(1)
	if bytes.Contains(req.JSON, []byte("exhaust-claude")) {
		return nil, &runtime.RuntimeError{Code: runtime.ErrorRateLimited, Retryable: true, RetryAfter: time.Minute}
	}
	events := []string{
		`{"type":"message_start","message":{"id":"msg_claude","type":"message","role":"assistant","model":"claude-opus","content":[],"usage":{"input_tokens":2,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Claude served"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":4}}`,
		`{"type":"message_stop"}`,
	}
	stream := runtime.NewChanStream[runtime.MessagesEvent](len(events))
	for _, event := range events {
		stream.Send(runtime.MessagesEvent{JSON: []byte(event)})
	}
	stream.CloseWithError(nil)
	return stream, nil
}

func TestClaudeAntigravityQuotaFailoverThroughTunnel(t *testing.T) {
	const agy = `#!/bin/sh
case "$1" in
  models) printf 'agy-opus\tAntigravity Opus\n'; exit ;;
esac
printf '.\n' >> "$0.calls"
prompt=$(cat)
case "$prompt" in
  *late-agy*)
    printf '{"event":"step_update","step_update":{"step_type":"agent_response","state":"ACTIVE","text_delta":"Antigravity partial"}}\n'
    printf '{"event":"result","result":{"status":"ERROR"}}\n'
    printf 'AGY_ERROR: {"status":"RESOURCE_EXHAUSTED","http_status":429}\n' >&2
    exit 3 ;;
  *exhaust-agy*)
    printf '{"event":"result","result":{"status":"ERROR"}}\n'
    printf 'AGY_ERROR: {"status":"RESOURCE_EXHAUSTED","http_status":429}\n' >&2
    exit 3 ;;
  *healthy-result*)
    printf '{"event":"result","result":{"status":"SUCCESS","structured_output":{"content":"Antigravity continued"}}}\n'
    exit ;;
  *agy-call-tool*)
    printf '{"event":"result","result":{"status":"SUCCESS","structured_output":{"tool_call":{"name":"lookup","arguments":{}}}}}\n'
    exit ;;
esac
printf '{"event":"result","result":{"status":"SUCCESS","response":"Antigravity served","usage":{"input_tokens":4,"cache_read_tokens":2,"output_tokens":3}}}\n'
`
	for _, tc := range []struct {
		name, first, second, spent, served string
		tool                               bool
	}{
		{"Claude holds original route", "claude-opus", "agy-opus", "exhaust-claude", "Antigravity served", false},
		{"Antigravity to Claude", "agy-opus", "claude-opus", "exhaust-agy", "Claude served", false},
		{"Antigravity quota after output", "agy-opus", "claude-opus", "late-agy", "Claude served", false},
		{"Keep Antigravity tool results on Antigravity", "agy-opus", "claude-opus", "exhaust-agy", "Claude served", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var claudeCalls atomic.Int32
			program := filepath.Join(t.TempDir(), "agy")
			if err := os.WriteFile(program, []byte(agy), 0o700); err != nil {
				t.Fatal(err)
			}
			f := newFleetWithBackend(t, 1, runtime.KindClaude,
				func(cfg runtime.Config, deps runtime.Dependencies) (runtime.Runtime, error) {
					return &quotaClaude{scriptedRuntime{cfg: cfg, clock: deps.Clock}, &claudeCalls}, nil
				}, fleetBackend{runtime.KindAntigravity, cliagent.NewFactory(program)})
			f.awaitReady(f.replicas...)
			routes, err := routing.New([]routing.Route{{Model: "claude-opus-5-5", Targets: []routing.Target{
				{RuntimeModel: tc.first, Priority: 1}, {RuntimeModel: tc.second, Priority: 2},
			}}})
			if err != nil {
				t.Fatal(err)
			}
			sched := scheduler.New(f.replicas[0].server, scheduler.Config{})
			sched.SetRoutes(routes)
			api := httpapi.New(sched, httpapi.Config{Verifier: claudeLiveVerifier{}})
			t.Cleanup(api.Close)
			server := httptest.NewServer(api)
			t.Cleanup(server.Close)

			if tc.tool {
				assertAntigravityContinuation(t, server.URL, sched, routes)
				if claudeCalls.Load() != 0 {
					t.Fatalf("Claude handled %d requests, want no tool continuation", claudeCalls.Load())
				}
				return
			}
			if tc.spent == "late-agy" {
				status, body := postMixedMessages(t, server.URL, tc.spent, true, false)
				if status != 200 || !strings.Contains(body, "Antigravity partial") || !strings.Contains(body, "event: error") || claudeCalls.Load() != 0 {
					t.Fatalf("switched a committed stream: status=%d body=%s Claude calls=%d", status, body, claudeCalls.Load())
				}
			}
			for _, streaming := range []bool{false, true} {
				status, body := postMixedMessages(t, server.URL, tc.spent, streaming, false)
				if tc.spent != "late-agy" && !streaming {
					if status != 429 || strings.Contains(body, "Antigravity served") {
						t.Fatalf("CLI limit rerouted: status=%d body=%s", status, body)
					}
					continue
				}
				if status != 200 || !strings.Contains(body, tc.served) || strings.Contains(body, "node_unavailable") {
					t.Fatalf("stream=%v status=%d body=%s", streaming, status, body)
				}
				if streaming && (!strings.Contains(body, "event: message_stop") || strings.Count(body, "event: message_start") != 1) {
					t.Fatalf("invalid stream after failover: %s", body)
				}
			}
			calls, _ := os.ReadFile(program + ".calls")
			wantClaude, wantAgy := int32(1), 1
			if tc.spent == "late-agy" {
				wantClaude, wantAgy = 2, 1
			}
			if claudeCalls.Load() != wantClaude || bytes.Count(calls, []byte("\n")) != wantAgy {
				t.Fatalf("expected the spent runtime to be skipped on the second request")
			}
			if tc.first == "claude-opus" {
				status, body := postMixedMessages(t, server.URL, tc.spent, false, true)
				if status != 429 || strings.Contains(body, "Antigravity served") {
					t.Fatalf("native safeguards used the fallback: status=%d body=%s", status, body)
				}
			}
		})
	}
}

func postMixedMessages(t *testing.T, url, prompt string, streaming, guarded bool) (int, string) {
	t.Helper()
	document := map[string]any{"model": "claude-opus-5-5", "max_tokens": 32, "stream": streaming,
		"messages": []map[string]string{{"role": "user", "content": prompt}}}
	if guarded {
		document["safeguards"] = []map[string]any{{"type": "dangerous_tool_use", "classifier_context": map[string]any{}}}
	}
	return postMixedDocument(t, url, document)
}

func assertAntigravityContinuation(t *testing.T, url string, sched *scheduler.Scheduler, mixed *routing.Table) {
	t.Helper()
	user := map[string]any{"role": "user", "content": "agy-call-tool"}
	document := map[string]any{
		"model": "claude-opus-5-5", "max_tokens": 32, "messages": []any{user},
		"tools": json.RawMessage(`[{"name":"lookup","input_schema":{"type":"object","additionalProperties":false}}]`),
	}
	status, body := postMixedDocument(t, url, document)
	var reply struct {
		Content []json.RawMessage
		Stop    string `json:"stop_reason"`
	}
	if status != 200 || json.Unmarshal([]byte(body), &reply) != nil || reply.Stop != "tool_use" {
		t.Fatalf("Antigravity did not return its tool call: status=%d body=%s", status, body)
	}
	var id string
	for _, block := range reply.Content {
		var call struct{ Type, ID string }
		if json.Unmarshal(block, &call) == nil && call.Type == "tool_use" {
			id = call.ID
		}
	}
	if !strings.HasPrefix(id, "toolu_agy_") {
		t.Fatalf("invalid Antigravity tool ID: %q", id)
	}
	document["messages"] = []any{
		user, map[string]any{"role": "assistant", "content": reply.Content},
		map[string]any{"role": "user", "content": []map[string]string{{"type": "tool_result", "tool_use_id": id, "content": "exhaust-agy"}}},
	}
	result := document["messages"].([]any)[2].(map[string]any)["content"].([]map[string]string)[0]
	result["content"] = "healthy-result"
	for _, tc := range []struct {
		model string
		want  int
	}{{"agy-opus", 200}, {"claude-opus", 503}} {
		routes, err := routing.New([]routing.Route{{Model: "claude-opus-5-5", Targets: []routing.Target{{RuntimeModel: tc.model, Priority: 1}}}})
		if err != nil {
			t.Fatal(err)
		}
		sched.SetRoutes(routes)
		status, body = postMixedDocument(t, url, document)
		if status != tc.want || status == 200 && !strings.Contains(body, "Antigravity continued") {
			t.Fatalf("only %s: status=%d body=%s", tc.model, status, body)
		}
	}
	sched.SetRoutes(mixed)
	result["content"] = "exhaust-agy"
	for range 2 {
		status, body = postMixedDocument(t, url, document)
		if status != 429 || strings.Contains(body, "Claude served") {
			t.Fatalf("Antigravity continuation: status=%d body=%s", status, body)
		}
	}
	last := document["messages"].([]any)[2].(map[string]any)
	last["content"] = append(last["content"].([]map[string]string), map[string]string{"type": "tool_result", "tool_use_id": "toolu_aisw_conflict", "content": "other"})
	if status, _ = postMixedDocument(t, url, document); status != 400 {
		t.Fatalf("mixed IDs: %d", status)
	}
}

func postMixedDocument(t *testing.T, url string, document map[string]any) (int, string) {
	t.Helper()
	payload, _ := json.Marshal(document)
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url+"/v1/messages", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("User-Agent", "claude-cli/fixture")
	request.Header.Set("x-api-key", "claude-live-first")
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, string(body)
}
