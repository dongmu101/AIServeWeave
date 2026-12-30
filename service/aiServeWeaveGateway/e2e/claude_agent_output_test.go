//go:build darwin || linux

package e2e

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/cliagent"
	"AIServeWeave/service/aiServeWeaveGateway/httpapi"
	"AIServeWeave/service/aiServeWeaveGateway/scheduler"
)

// The effort and output limit of a public request arrive at DeepSeek as the
// caller set them, and an unset limit leaves room for thinking.
// 公开请求中的思考强度和输出上限按调用方的设置到达 DeepSeek，没有设置上限时为思考留出空间。
func TestClaudeAgentOutputThroughTunnel(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/claude", []byte("#!/bin/sh\necho 'Claude Code 2.1.351'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	provider := continuityTransport{make(chan string, 1)}
	f := newFleetWithBackend(t, 1, runtime.KindClaudeCodeAgent, func(cfg runtime.Config, deps runtime.Dependencies) (runtime.Runtime, error) {
		cfg.AgentMode = runtime.AgentModeNative
		cfg.BaseURL = runtime.DefaultBaseURL(runtime.KindClaudeCodeAgent)
		cfg.ModelAliases = map[string][]string{"deepseek-flash": {"runtime-tools"}}
		deps.HTTPClient = &http.Client{Transport: provider}
		return cliagent.New(cfg, deps)
	})
	f.awaitReady(f.replicas...)
	handler := httpapi.New(scheduler.New(f.replicas[0].server, scheduler.Config{}), httpapi.Config{Verifier: claudeLiveVerifier{}})
	defer handler.Close()
	const chatTools = `"tools":[{"type":"function","function":{"name":"Read","parameters":{"type":"object"}}}]`
	const chatFirst = `"messages":[{"role":"user","content":"start"}],` + chatTools
	const chatSecond = `"messages":[{"role":"user","content":"start"},` +
		`{"role":"assistant","content":null,"tool_calls":[{"id":"id1","type":"function","function":{"name":"Read","arguments":"{}"}}]},` +
		`{"role":"tool","tool_call_id":"id1","content":"one"}],` + chatTools
	const responses = `"input":"start","tools":[{"type":"function","name":"Read","parameters":{"type":"object"}}]`
	for _, tc := range []struct{ name, path, fields, limit, config string }{
		{"chat", "/v1/chat/completions", chatFirst, "65536", ""},
		{"chat max", "/v1/chat/completions", `"reasoning_effort":"max",` + chatFirst, "131072", `{"effort":"max"}`},
		{"chat after a tool call", "/v1/chat/completions", `"stream":true,"reasoning_effort":"max",` + chatSecond, "131072", `{"effort":"max"}`},
		{"chat limited", "/v1/chat/completions", `"max_tokens":512,"reasoning_effort":"low",` + chatFirst, "512", `{"effort":"low"}`},
		{"responses", "/v1/responses", `"reasoning":{"effort":"high"},` + responses, "65536", `{"effort":"high"}`},
		{"responses limited", "/v1/responses", `"stream":true,"max_output_tokens":600,` + responses, "600", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("POST", tc.path, strings.NewReader(`{"model":"runtime-tools",`+tc.fields+`}`))
			req.Header.Set("Authorization", "Bearer claude-live-first")
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			if w.Code != 200 || !strings.Contains(w.Body.String(), "Read") || strings.Contains(w.Body.String(), "private-") {
				t.Fatalf("unexpected answer %d: %s", w.Code, w.Body)
			}
			var doc map[string]json.RawMessage
			select {
			case raw := <-provider.received:
				if err := json.Unmarshal([]byte(raw), &doc); err != nil {
					t.Fatal(err)
				}
			default:
				t.Fatal("no upstream request")
			}
			if string(doc["max_tokens"]) != tc.limit || string(doc["output_config"]) != tc.config {
				t.Fatalf("max_tokens=%s output_config=%s, want %s %s", doc["max_tokens"], doc["output_config"], tc.limit, tc.config)
			}
		})
	}
}
