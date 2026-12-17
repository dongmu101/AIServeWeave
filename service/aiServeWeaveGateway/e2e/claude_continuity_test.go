//go:build darwin || linux

package e2e

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"AIServeWeave/common/runtime"
	"AIServeWeave/common/runtime/deepseek"
	"AIServeWeave/service/aiServeWeaveAgent/cliagent"
	"AIServeWeave/service/aiServeWeaveGateway/httpapi"
	"AIServeWeave/service/aiServeWeaveGateway/scheduler"
)

// Intercept the official endpoint in memory. No provider credentials or network.
type continuityTransport struct{ received chan string }

func (p continuityTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	defer req.Body.Close()
	raw, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	var doc struct{ Messages []json.RawMessage }
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	select {
	case p.received <- string(raw):
	default:
		return nil, fmt.Errorf("unexpected duplicate request")
	}
	n := len(doc.Messages)/2 + 1
	var s strings.Builder
	send := func(event string) { fmt.Fprintf(&s, "data: %s\n\n", event) }
	send(`{"type":"message_start","message":{"id":"msg_test","type":"message","role":"assistant","content":[],"usage":{"input_tokens":1}}}`)
	send(`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"private-"}}`)
	send(fmt.Sprintf(`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"%d"}}`, n))
	send(`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"signed-"}}`)
	send(fmt.Sprintf(`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"%d"}}`, n))
	send(`{"type":"content_block_stop","index":0}`)
	send(fmt.Sprintf(`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"id%d","name":"Read","input":{}}}`, n))
	send(`{"type":"content_block_stop","index":1}`)
	send(`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":5}}`)
	send(`{"type":"message_stop"}`)
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(s.String()))}, nil
}

func TestDeepSeekContinuityThroughTunnel(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/claude", []byte("#!/bin/sh\necho 'Claude Code 2.1.351'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	provider := continuityTransport{make(chan string, 1)}
	f := newFleetWithBackend(t, 1, runtime.KindClaudeCodeAgent, func(cfg runtime.Config, deps runtime.Dependencies) (runtime.Runtime, error) {
		cfg.AgentMode = runtime.AgentModeNative
		cfg.BaseURL = runtime.DefaultBaseURL(runtime.KindClaudeCodeAgent)
		cfg.ModelAliases = map[string][]string{"deepseek-flash": {"runtime-tools"}}
		cfg.DeepSeek = deepseek.Options{Thinking: "auto", ToolContinuity: true, Cache: deepseek.CacheOptions{
			Enabled: true, Diagnostics: true, StableHistory: true, StableSystem: true, StableTools: true,
			CompactToolResults: true, CompactBash: true, CompactGrep: true, CompactJSON: true, DiffReads: true,
		}}
		deps.HTTPClient = &http.Client{Transport: provider}
		return cliagent.New(cfg, deps)
	})
	f.awaitReady(f.replicas...)
	api := httpapi.New(scheduler.New(f.replicas[0].server, scheduler.Config{}), httpapi.Config{Verifier: claudeLiveVerifier{}})
	defer api.Close()
	const first = `{"role":"user","content":"start"}`
	const one = first + `,{"role":"assistant","content":[{"type":"tool_use","id":"id1","name":"Read","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"id1","content":"one"}]}`
	const two = one + `,{"role":"assistant","content":[{"type":"tool_use","id":"id2","name":"Read","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"id2","content":"two"}]}`
	for _, tc := range []struct {
		name, history, session, key, mode string
		stream                            bool
		want                              int
	}{
		{"seed", first, "A", "first", "enabled", true, 0},
		{"second", one, "A", "first", "enabled", false, 1},
		{"third", two, "A", "first", "enabled", true, 2},
		{"other session", two, "B", "first", "enabled", true, 0},
		{"other tenant", two, "A", "second", "enabled", false, 0},
		{"other first message", strings.Replace(two, "start", "changed", 1), "A", "first", "enabled", false, 0},
		{"changed last tool ID", strings.ReplaceAll(two, "id2", "newID"), "A", "first", "enabled", false, 1},
		{"changed tool name", strings.ReplaceAll(one, "Read", "List"), "A", "first", "enabled", true, 0},
		{"caller thinking", strings.Replace(one, `{"type":"tool_use"`, `{"type":"thinking","thinking":"caller","signature":"original"},{"type":"tool_use"`, 1), "A", "first", "enabled", false, 0},
		{"disabled", two, "A", "first", "disabled", true, 0},
		{"repeat", two, "A", "first", "enabled", false, 2},
	} {
		t.Log(tc.name)
		body := fmt.Sprintf(`{"model":"runtime-tools","stream":%t,"max_tokens":2048,"thinking":{"type":"%s"},"messages":[%s]}`, tc.stream, tc.mode, tc.history)
		req := httptest.NewRequest("POST", "/v1/messages", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer claude-live-"+tc.key)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Anthropic-Version", "2023-06-01")
		req.Header.Set("X-Claude-Code-Session-Id", tc.session)
		w := httptest.NewRecorder()
		api.ServeHTTP(w, req)
		out := w.Body.String()
		if w.Code != 200 || !strings.Contains(out, "tool_use") || strings.Contains(out, "private-") || strings.Contains(out, "signed-") || strings.Contains(out, "signature_delta") || strings.Contains(out, "thinking_delta") {
			t.Fatalf("unexpected public response %d: %s", w.Code, out)
		}
		var raw string
		select {
		case raw = <-provider.received:
		default:
			t.Fatal("no upstream request")
		}
		if strings.Count(raw, "private-") != tc.want || strings.Count(raw, "signed-") != tc.want {
			t.Fatalf("expected %d restored blocks, got %s", tc.want, raw)
		}
		if tc.name == "caller thinking" && (!strings.Contains(raw, `"thinking":"caller"`) || !strings.Contains(raw, `"signature":"original"`)) {
			t.Fatal("caller-supplied thinking or signature lost")
		}
		var doc struct {
			Messages []struct{ Content json.RawMessage }
		}
		if err := json.Unmarshal([]byte(raw), &doc); err != nil {
			t.Fatal(err)
		}
		for i := 1; i <= tc.want; i++ {
			var blocks []struct{ Type, Thinking, Signature, ID string }
			if json.Unmarshal(doc.Messages[2*i-1].Content, &blocks) != nil || len(blocks) != 2 || blocks[0].Type != "thinking" || blocks[0].Thinking != fmt.Sprintf("private-%d", i) || blocks[0].Signature != fmt.Sprintf("signed-%d", i) || blocks[1].ID != fmt.Sprintf("id%d", i) {
				t.Fatalf("incorrect replay at turn %d", i)
			}
		}
	}
}
