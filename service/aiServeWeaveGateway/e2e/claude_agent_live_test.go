//go:build darwin || linux

package e2e

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/cliagent"
	"AIServeWeave/service/aiServeWeaveGateway/httpapi"
	"AIServeWeave/service/aiServeWeaveGateway/routing"
	"AIServeWeave/service/aiServeWeaveGateway/scheduler"
)

// TestLiveClaudeCodeAgentThroughTunnel uses an isolated fixture Gateway, mTLS
// Agent and Docker image. Only the sample workspace is exposed to the model.
func TestLiveClaudeCodeAgentThroughTunnel(t *testing.T) {
	if os.Getenv("AISW_DEEPSEEK_LIVE") != "1" {
		t.Skip("requires Docker image and paid DeepSeek API access")
	}
	key := os.Getenv("AISW_DEEPSEEK_KEY")
	if key == "" {
		t.Log("Waiting for test key on stdin")
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		key = strings.TrimSpace(line)
	}
	if key == "" {
		t.Fatal("missing test key")
	}
	observer := &agentObserver{t: t}
	f := newFleetWithBackend(t, 1, runtime.KindClaudeCodeAgent, func(cfg runtime.Config, deps runtime.Dependencies) (runtime.Runtime, error) {
		cfg.APIKey = key
		cfg.AgentMaxTurns = 5
		deps.HTTPClient = &http.Client{Transport: observer}
		return cliagent.New(cfg, deps)
	})
	f.awaitReady(f.replicas...)
	api := httpapi.New(scheduler.New(f.replicas[0].server, scheduler.Config{}), httpapi.Config{APIKeys: []string{"fixture"}})
	defer api.Close()
	s := httptest.NewServer(api)
	defer s.Close()
	const model = "deepseek-flash-agent"
	b, _ := json.Marshal(map[string]any{"model": model, "messages": []claudeChatMessage{{Role: "user", Content: "Use Bash exactly once to execute node -p \"require('node:crypto').randomUUID()\" in this disposable project. Reply only with the UUID printed by that command."}}})
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, s.URL+"/v1/chat/completions", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer fixture")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal("gateway transport failed")
	}
	defer resp.Body.Close()
	var result struct {
		Model   string
		Choices []struct{ Message claudeChatMessage }
		Usage   struct {
			Total int `json:"total_tokens"`
		}
	}
	if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&result) != nil || result.Model != model || len(result.Choices) != 1 {
		t.Fatalf("Gateway status %d or invalid response", resp.StatusCode)
	}
	observer.mu.Lock()
	defer observer.mu.Unlock()
	if observer.uuid == "" || !strings.Contains(result.Choices[0].Message.Content, observer.uuid) || result.Usage.Total == 0 {
		t.Fatal("missing evidence of local tool execution or usage")
	}
	t.Logf("verified Bash-generated UUID via Gateway, upstream requests=%d, total tokens=%d", observer.calls, result.Usage.Total)
}

type agentObserver struct {
	t     *testing.T
	mu    sync.Mutex
	uuid  string
	calls int
}

func (o *agentObserver) RoundTrip(req *http.Request) (*http.Response, error) {
	b, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	req.Body = io.NopCloser(bytes.NewReader(b))
	var data struct {
		Messages []struct{ Content json.RawMessage }
	}
	_ = json.Unmarshal(b, &data)
	o.mu.Lock()
	o.calls++
	for _, m := range data.Messages {
		var blocks []struct {
			Type    string
			Content json.RawMessage
		}
		_ = json.Unmarshal(m.Content, &blocks)
		for _, block := range blocks {
			if block.Type == "tool_result" {
				if id := regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[0-9a-f]{4}-[0-9a-f]{12}`).Find(block.Content); id != nil {
					o.uuid = string(id)
				}
			}
		}
	}
	o.mu.Unlock()
	resp, err := http.DefaultTransport.RoundTrip(req)
	if resp != nil {
		o.t.Logf("DeepSeek status %d", resp.StatusCode)
	} else {
		o.t.Log("DeepSeek transport failed")
	}
	return resp, err
}

// Verify public names across mTLS without sending anything to a paid provider.
func TestClaudeAgentAliasThroughTunnel(t *testing.T) {
	if os.Getenv("AISW_CLAUDE_AGENT_TEST") != "1" {
		t.Skip("requires local Claude Code container image")
	}
	testClaudeAgentAliasThroughTunnel(t, runtime.AgentModeDocker)
}

func TestNativeClaudeAgentAliasThroughTunnel(t *testing.T) {
	if os.Getenv("AISW_NATIVE_CLAUDE_TEST") != "1" {
		t.Skip("requires local Claude Code CLI")
	}
	testClaudeAgentAliasThroughTunnel(t, runtime.AgentModeNative)
}

func testClaudeAgentAliasThroughTunnel(t *testing.T, mode string) {
	aliases := []string{"claude-opus-5-5", "claude-sonnet-5-5"}
	provider := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var data struct{ Model string }
		if json.NewDecoder(req.Body).Decode(&data) != nil || data.Model != "deepseek-flash" {
			t.Error("unexpected upstream model")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, payload := range []string{
			`{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"deepseek-flash","content":[],"stop_reason":null,"usage":{"input_tokens":8,"output_tokens":0}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"alias confirmed"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`,
			`{"type":"message_stop"}`,
		} {
			var event struct{ Type string }
			_ = json.Unmarshal([]byte(payload), &event)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event.Type, payload)
		}
	}))
	defer provider.Close()
	f := newFleetWithBackend(t, 1, runtime.KindClaudeCodeAgent, func(cfg runtime.Config, deps runtime.Dependencies) (runtime.Runtime, error) {
		cfg.AgentMode = mode
		cfg.BaseURL = provider.URL
		cfg.ModelAliases = map[string][]string{"deepseek-flash": aliases}
		deps.HTTPClient = provider.Client()
		return cliagent.New(cfg, deps)
	})
	f.awaitReady(f.replicas...)
	api := httpapi.New(scheduler.New(f.replicas[0].server, scheduler.Config{}), httpapi.Config{APIKeys: []string{"fixture"}})
	defer api.Close()
	server := httptest.NewServer(api)
	defer server.Close()
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+"/v1/models", nil)
	req.Header.Set("Authorization", "Bearer fixture")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var list struct{ Data []struct{ ID string } }
	if json.NewDecoder(resp.Body).Decode(&list) != nil || len(list.Data) != len(aliases) {
		t.Fatalf("unexpected model list: %+v", list)
	}
	for _, alias := range aliases {
		if !slices.ContainsFunc(list.Data, func(m struct{ ID string }) bool { return m.ID == alias }) {
			t.Fatalf("missing %s in model list: %+v", alias, list)
		}
		msg, reason := postAgentChat(t, server.URL, "fixture", alias, []claudeChatMessage{{Role: "user", Content: "check"}}, nil, false, 200, false)
		if msg.Content != "alias confirmed" || reason != "stop" {
			t.Fatalf("unexpected reply for %s: %+v", alias, msg)
		}
	}
}

// TestClaudeAgentAPIRoutes verifies early CLI delivery, the two client tool
// protocols and their ownership across a real Gateway and Agent tunnel.
func TestClaudeAgentAPIRoutes(t *testing.T) {
	if os.Getenv("AISW_CLAUDE_AGENT_TEST") != "1" {
		t.Skip("requires local Claude Code container image")
	}
	testClaudeAgentAPIRoutes(t, runtime.AgentModeDocker)
}

func TestNativeClaudeAgentAPIRoutes(t *testing.T) {
	if os.Getenv("AISW_NATIVE_CLAUDE_TEST") != "1" {
		t.Skip("requires local Claude Code CLI")
	}
	testClaudeAgentAPIRoutes(t, runtime.AgentModeNative)
}

func testClaudeAgentAPIRoutes(t *testing.T, mode string) {
	const policy = `[{"type":"dangerous_tool_use","classifier_context":{"opaque":"keep"}}]`
	const results = `[{"type":"dangerous_tool_use","status":{"type":"available","tool_uses":{"tool_1":{"type":"evaluated","outcome":"flagged"}}}}]`
	first := make(chan struct{})
	provider := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		var body struct {
			Model  string
			Stream bool
			Tools  []struct{ Name string }
		}
		if json.Unmarshal(b, &body) != nil || body.Model != "deepseek-flash" || !body.Stream {
			t.Error("wrong upstream model or stream")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Request-Id", "provider-private-id")
		w.Header().Set("X-Ratelimit-Model", "deepseek-flash")
		send := func(kind, fields string) { fmt.Fprintf(w, "event: %s\ndata: {\"type\":%q%s}\n\n", kind, kind, fields) }
		send("message_start", `,"message":{"id":"msg_stream","type":"message","role":"assistant","model":"deepseek-flash","content":[],"stop_reason":null,"usage":{"input_tokens":8,"output_tokens":0}}`)
		stop := "end_turn"
		switch {
		case bytes.Contains(b, []byte("inline-test")):
			if !bytes.Contains(b, []byte("当前会话的模型 ID 是 **public-fast**")) {
				t.Error("CLI prompt lost public model ID")
			}
			if mode == runtime.AgentModeNative && (len(body.Tools) != 0 || bytes.Contains(b, []byte("workspace-check"))) {
				t.Error("native runtime exposed workspace tools or skills")
			}
			if mode == runtime.AgentModeDocker && !bytes.Contains(b, []byte("workspace-check")) {
				t.Error("missing container workspace skill")
			}
			for _, want := range []string{`"type":"image"`, `image/png`, "hello-doc"} {
				if !bytes.Contains(b, []byte(want)) {
					t.Errorf("missing %s in CLI request", want)
				}
			}
			send("content_block_start", `,"index":0,"content_block":{"type":"text","text":""}`)
			send("content_block_delta", `,"index":0,"delta":{"type":"text_delta","text":"first-token"}`)
			w.(http.Flusher).Flush()
			select {
			case <-first:
			case <-time.After(8 * time.Second):
				t.Error("CLI held the first delta until the end")
			}
			send("content_block_delta", `,"index":0,"delta":{"type":"text_delta","text":"second-token"}`)
		case bytes.Contains(b, []byte("client-value")):
			if !bytes.Contains(b, []byte(`"tool_use_id":"tool_1"`)) || bytes.Contains(b, []byte("workspace-check")) {
				t.Error("invalid tool result continuation")
			}
			send("content_block_start", `,"index":0,"content_block":{"type":"text","text":""}`)
			send("content_block_delta", `,"index":0,"delta":{"type":"text_delta","text":"accepted"}`)
		default:
			if len(body.Tools) != 1 || body.Tools[0].Name != "Bash" || bytes.Contains(b, []byte("workspace-check")) {
				t.Error("caller tools mixed with local tools")
			}
			if bytes.Contains(b, []byte("native-check")) && !bytes.Contains(b, []byte("当前会话的模型 ID 是 **public-tools**")) {
				t.Error("native prompt lost the selected alias")
			}
			if bytes.Contains(b, []byte("native-check")) && (req.Header.Get("Anthropic-Beta") != "test-beta" || !bytes.Contains(b, []byte("native-doc"))) {
				t.Error("native selectors or document lost")
			}
			stop = "tool_use"
			send("content_block_start", `,"index":0,"content_block":{"type":"tool_use","name":"Bash","id":"tool_1","input":{}}`)
			send("content_block_delta", `,"index":0,"delta":{"type":"input_json_delta","partial_json":"{\"x\":"}`)
			send("content_block_delta", `,"index":0,"delta":{"type":"input_json_delta","partial_json":"1}"}`)
		}
		send("content_block_stop", `,"index":0`)
		if bytes.Contains(b, []byte("guarded-check")) {
			if !bytes.Contains(b, []byte(policy)) || !bytes.Contains(b, []byte(`"system":"guarded-check"`)) || req.Header.Get("Anthropic-Beta") != "test-beta" {
				t.Error("guarded document changed")
			}
			send("message_delta", `,"delta":{"stop_reason":"tool_use","safeguard_results":`+results+`},"usage":{"output_tokens":2}`)
		} else {
			send("message_delta", fmt.Sprintf(`,"delta":{"stop_reason":%q},"usage":{"output_tokens":2}`, stop))
		}
		send("message_stop", "")
	}))
	defer provider.Close()
	f := newFleetWithBackend(t, 1, runtime.KindClaudeCodeAgent, func(cfg runtime.Config, deps runtime.Dependencies) (runtime.Runtime, error) {
		cfg.AgentMode = mode
		cfg.BaseURL = provider.URL
		cfg.SupportsSafeguards = true
		cfg.ModelAliases = map[string][]string{"deepseek-flash": {"runtime-fast", "runtime-tools"}}
		deps.HTTPClient = provider.Client()
		return cliagent.New(cfg, deps)
	})
	f.awaitReady(f.replicas...)
	table, err := routing.New([]routing.Route{
		{Model: "public-fast", Targets: []routing.Target{{RuntimeModel: "runtime-fast"}}},
		{Model: "public-tools", Targets: []routing.Target{{RuntimeModel: "runtime-tools"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	api := httpapi.New(scheduler.New(f.replicas[0].server, scheduler.Config{Routes: table}), httpapi.Config{Verifier: claudeLiveVerifier{}})
	defer api.Close()
	server := httptest.NewServer(api)
	defer server.Close()
	post := func(path, body string) string {
		t.Helper()
		req, _ := http.NewRequestWithContext(t.Context(), "POST", server.URL+"/v1/"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer claude-live-first")
		req.Header.Set("Content-Type", "application/json")
		if path == "messages" {
			req.Header.Set("Anthropic-Beta", "test-beta")
			req.Header.Set("Anthropic-Version", "2023-06-01")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.Header.Get("Request-Id") == "provider-private-id" || resp.Header.Get("X-Ratelimit-Model") != "" {
			t.Error("provider headers exposed")
		}
		if strings.Contains(body, "inline-test") && resp.Header.Get("Warning") != `299 - "output token limit is not enforced"` {
			t.Errorf("unexpected warning: %s", resp.Header.Get("Warning"))
		}
		var out strings.Builder
		scan := bufio.NewScanner(resp.Body)
		for scan.Scan() {
			line := scan.Text()
			if strings.Contains(line, "first-token") {
				select {
				case <-first:
				default:
					close(first)
				}
			}
			out.WriteString(line)
		}
		if scan.Err() != nil || resp.StatusCode != 200 || strings.Contains(out.String(), "deepseek-flash") || strings.Contains(out.String(), "runtime-fast") || strings.Contains(out.String(), "runtime-tools") {
			t.Fatalf("%s HTTP %d %s %v", path, resp.StatusCode, out.String(), scan.Err())
		}
		return out.String()
	}
	chat := post("chat/completions", `{"model":"public-fast","max_tokens":128,"stream":true,"messages":[{"role":"user","content":[{"type":"text","text":"inline-test"},{"type":"image_url","image_url":{"url":"data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="}},{"type":"file","file":{"filename":"a.txt","file_data":"data:text/plain;base64,aGVsbG8tZG9j"}}]}]}`)
	if !strings.Contains(chat, "public-fast") || strings.Count(chat, "first-token") != 1 || strings.Count(chat, "second-token") != 1 || !strings.Contains(chat, "[DONE]") {
		t.Fatal(chat)
	}
	tools := post("chat/completions", `{"model":"public-fast","messages":[{"role":"user","content":"client-tool"}],"tools":[{"type":"function","function":{"name":"Bash","parameters":{"type":"object"}}}],"tool_choice":"required"}`)
	for _, want := range []string{"public-fast", "tool_calls", "tool_1", `"arguments":"{\"x\":1}"`} {
		if !strings.Contains(tools, want) {
			t.Fatal(tools)
		}
	}
	result := post("chat/completions", `{"model":"public-fast","messages":[{"role":"user","content":"go"},{"role":"assistant","tool_calls":[{"id":"tool_1","type":"function","function":{"name":"Bash","arguments":"{\"x\":1}"}}]},{"role":"tool","tool_call_id":"tool_1","content":"client-value"}]}`)
	if !strings.Contains(result, "accepted") {
		t.Fatal(result)
	}
	responses := post("responses", `{"model":"public-fast","store":false,"stream":true,"input":[{"role":"user","content":[{"type":"input_file","filename":"info.txt","file_data":"data:text/plain;base64,aGVsbG8tZG9j"}]}],"tools":[{"type":"function","name":"Bash","parameters":{"type":"object"}}]}`)
	for _, want := range []string{"public-fast", "response.function_call_arguments.delta", "tool_1", "response.completed"} {
		if !strings.Contains(responses, want) {
			t.Fatal(responses)
		}
	}
	native := post("messages", `{"model":"public-tools","max_tokens":100,"system":"native-check","messages":[{"role":"user","content":[{"type":"document","source":{"type":"text","media_type":"text/plain","data":"native-doc"}}]}],"tools":[{"name":"Bash","input_schema":{"type":"object"}}]}`)
	for _, want := range []string{"public-tools", "tool_use", "tool_1", `"x":1`} {
		if !strings.Contains(native, want) {
			t.Fatal(native)
		}
	}
	for _, stream := range []string{"false", "true"} {
		guarded := post("messages", `{"model":"public-tools","max_tokens":100,"stream":`+stream+`,"system":"guarded-check","safeguards":`+policy+`,"messages":[{"role":"user","content":"go"}],"tools":[{"name":"Bash","input_schema":{"type":"object"}}]}`)
		for _, want := range []string{"public-tools", "tool_1", "safeguard_results", "flagged"} {
			if !strings.Contains(guarded, want) {
				t.Fatal(guarded)
			}
		}
	}
	streamed := post("messages", `{"model":"public-tools","max_tokens":100,"stream":true,"messages":[{"role":"user","content":"go"},{"role":"assistant","content":[{"type":"tool_use","id":"tool_1","name":"Bash","input":{"x":1}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"tool_1","content":"client-value"}]}]}`)
	if !strings.Contains(streamed, "accepted") || !strings.Contains(streamed, "message_stop") {
		t.Fatal(streamed)
	}
}

func TestClaudeAgentToolHistoryRejectionThroughTunnel(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/claude", []byte("#!/bin/sh\necho 'Claude Code 2.1.351'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	var calls atomic.Int32
	provider := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		data, _ := io.ReadAll(req.Body)
		if strings.Count(string(data), "changed_id") != 2 {
			t.Error("changed caller tool IDs")
		}
		calls.Add(1)
		http.Error(w, "private provider details", http.StatusBadRequest)
	}))
	defer provider.Close()
	f := newFleetWithBackend(t, 1, runtime.KindClaudeCodeAgent, func(cfg runtime.Config, deps runtime.Dependencies) (runtime.Runtime, error) {
		cfg.AgentMode = runtime.AgentModeNative
		cfg.BaseURL = provider.URL
		cfg.ModelAliases = map[string][]string{"deepseek-flash": {"runtime-tools"}}
		deps.HTTPClient = provider.Client()
		return cliagent.New(cfg, deps)
	})
	f.awaitReady(f.replicas...)
	api := httpapi.New(scheduler.New(f.replicas[0].server, scheduler.Config{}), httpapi.Config{Verifier: claudeLiveVerifier{}})
	defer api.Close()
	for _, stream := range []bool{false, true} {
		body := fmt.Sprintf(`{"model":"runtime-tools","stream":%t,"max_tokens":2048,"thinking":{"type":"enabled","budget_tokens":1024},
	"messages":[{"role":"user","content":"read"},
	{"role":"assistant","content":[{"type":"tool_use","id":"changed_id","name":"Read","input":{}}]},
	{"role":"user","content":[{"type":"tool_result","tool_use_id":"changed_id","content":"ok"}]}]}`, stream)
		req := httptest.NewRequest("POST", "/v1/messages", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer claude-live-first")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Anthropic-Version", "2023-06-01")
		w := httptest.NewRecorder()
		api.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "invalid_request_error") || strings.Contains(w.Body.String(), "private provider details") {
			t.Fatalf("stream=%t: %d %s", stream, w.Code, w.Body.String())
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("got %d upstream requests, want 2", calls.Load())
	}
}
