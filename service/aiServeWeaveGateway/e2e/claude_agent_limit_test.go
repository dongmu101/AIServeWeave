//go:build darwin || linux

package e2e

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/cliagent"
	"AIServeWeave/service/aiServeWeaveGateway/httpapi"
	"AIServeWeave/service/aiServeWeaveGateway/routing"
	"AIServeWeave/service/aiServeWeaveGateway/scheduler"
)

// One upstream model is busy, the other answers. A caller of the busy one
// learns when to come back, and a route with both moves on to the other.
// 一个上游模型繁忙，另一个正常。直接请求繁忙模型时返回等待时间，配置了两者的路由改用另一个。
func TestClaudeAgentUpstreamLimitThroughTunnel(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/claude", []byte("#!/bin/sh\necho 'Claude Code 2.1.351'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	var status, busy, spare atomic.Int32
	provider := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		if strings.Contains(string(body), `"model":"busy"`) {
			busy.Add(1)
			w.Header().Set("Retry-After", "7")
			http.Error(w, "private provider details", int(status.Load()))
			return
		}
		spare.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range []string{
			`{"type":"message_start","message":{"id":"msg","type":"message","role":"assistant","content":[],"usage":{"input_tokens":1}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"spare served"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`,
			`{"type":"message_stop"}`,
		} {
			_, _ = io.WriteString(w, "data: "+event+"\n\n")
		}
	}))
	defer provider.Close()
	f := newFleetWithBackend(t, 1, runtime.KindClaudeCodeAgent, func(cfg runtime.Config, deps runtime.Dependencies) (runtime.Runtime, error) {
		cfg.AgentMode = runtime.AgentModeNative
		cfg.BaseURL = provider.URL
		cfg.Models = []string{"busy", "spare"}
		cfg.ModelAliases = map[string][]string{"busy": {"runtime-tools"}, "spare": {"runtime-spare"}}
		deps.HTTPClient = provider.Client()
		return cliagent.New(cfg, deps)
	})
	f.awaitReady(f.replicas...)
	routes, err := routing.New([]routing.Route{{Model: "both", Targets: []routing.Target{
		{RuntimeModel: "runtime-tools", Priority: 1}, {RuntimeModel: "runtime-spare", Priority: 2},
	}}, {Model: "one", Targets: []routing.Target{{RuntimeModel: "runtime-tools", Priority: 1}}}})
	if err != nil {
		t.Fatal(err)
	}
	const tools = `"tools":[{"type":"function","function":{"name":"lookup","parameters":{"type":"object"}}}],`
	for _, api := range []struct{ name, path, fields string }{
		{"messages", "/v1/messages", `"max_tokens":8,`},
		{"messages stream", "/v1/messages", `"max_tokens":8,"stream":true,`},
		{"chat", "/v1/chat/completions", tools},
		{"chat stream", "/v1/chat/completions", tools + `"stream":true,`},
	} {
		for _, tc := range []struct{ upstream, answer int32 }{{429, 429}, {529, 502}} {
			t.Run(api.name+" "+http.StatusText(int(tc.answer)), func(t *testing.T) {
				status.Store(tc.upstream)
				busy.Store(0)
				spare.Store(0)
				// A new scheduler starts with no cooldowns.
				sched := scheduler.New(f.replicas[0].server, scheduler.Config{})
				sched.SetRoutes(routes)
				handler := httpapi.New(sched, httpapi.Config{Verifier: claudeLiveVerifier{}})
				defer handler.Close()
				post := func(model string) *httptest.ResponseRecorder {
					req := httptest.NewRequest("POST", api.path, strings.NewReader(`{"model":"`+model+`",`+api.fields+`"messages":[{"role":"user","content":"hi"}]}`))
					req.Header.Set("Authorization", "Bearer claude-live-first")
					req.Header.Set("Content-Type", "application/json")
					req.Header.Set("Anthropic-Version", "2023-06-01")
					w := httptest.NewRecorder()
					handler.ServeHTTP(w, req)
					if strings.Contains(w.Body.String(), "private provider details") {
						t.Fatalf("upstream document returned: %s", w.Body)
					}
					return w
				}
				if w := post("both"); w.Code != 200 || !strings.Contains(w.Body.String(), "spare served") || busy.Load() != 1 || spare.Load() != 1 {
					t.Fatalf("no failover: %d %s busy=%d spare=%d", w.Code, w.Body, busy.Load(), spare.Load())
				}
				limited := tc.upstream == 429
				w := post("one")
				if w.Code != int(tc.answer) || (w.Header().Get("Retry-After") != "") != limited {
					t.Fatalf("answer %d Retry-After=%q: %s", w.Code, w.Header().Get("Retry-After"), w.Body)
				}
				// The limited model rests until its Retry-After. An overloaded one is asked again.
				want := int32(2)
				if limited {
					want = 1
				}
				if busy.Load() != want {
					t.Fatalf("the busy model was asked %d times, want %d", busy.Load(), want)
				}
			})
		}
	}
}
