//go:build darwin || linux

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	goruntime "runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/codexcli"
	"AIServeWeave/service/aiServeWeaveGateway/httpapi"
	"AIServeWeave/service/aiServeWeaveGateway/scheduler"
)

type codexRounds struct{ cold, tool, thread atomic.Int32 }

func (c *codexRounds) Write(data []byte) (int, error) {
	var rec struct {
		Mode string `json:"codex_reuse"`
	}
	_ = json.Unmarshal(data, &rec)
	switch rec.Mode {
	case "cold":
		c.cold.Add(1)
	case "tool":
		c.tool.Add(1)
	case "thread":
		c.thread.Add(1)
	}
	return len(data), nil
}

func (c *codexRounds) observe(factory runtime.Factory) runtime.Factory {
	return func(cfg runtime.Config, deps runtime.Dependencies) (runtime.Runtime, error) {
		deps.Logger = slog.New(slog.NewJSONHandler(c, nil))
		return factory(cfg, deps)
	}
}

// TestMain supplies offline CLI subprocesses and verifies package goroutine cleanup.
// TestMain 提供离线 CLI 子进程，并统一验证包的协程回收。
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && (os.Args[1] == "-v" || os.Args[1] == "-nostdin" || os.Args[1] == "-m" || os.Args[1] == "-f" || os.Args[1] == "-enc" || os.Args[1] == "-isodates" || strings.HasPrefix(os.Args[1], "-env:")) {
		attachmentConverterFixture()
		os.Exit(0)
	}
	if len(os.Args) > 1 && (os.Args[1] == "auth" || os.Args[1] == "--print") {
		claudeProcessFixture()
		os.Exit(0)
	}
	if len(os.Args) > 1 && os.Args[1] == "app-server" {
		codexServerFixture()
		os.Exit(0)
	}
	before := goruntime.NumGoroutine()
	code := m.Run()
	deadline := time.Now().Add(3 * time.Second)
	for code == 0 && goruntime.NumGoroutine() > before {
		if time.Now().After(deadline) {
			fmt.Fprintln(os.Stderr, "goroutines remain, want initial count")
			code = 1
			break
		}
		goruntime.Gosched()
	}
	os.Exit(code)
}

func codexServerFixture() {
	dec, enc := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	send := func(v any) {
		if enc.Encode(v) != nil {
			os.Exit(2)
		}
	}
	var output string
	var hasTools bool
	for {
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if dec.Decode(&msg) != nil {
			return
		}
		switch msg.Method {
		case "initialized":
			continue
		case "account/read":
			send(map[string]any{"id": msg.ID, "result": map[string]any{"account": map[string]string{"type": "chatgpt"}}})
		case "model/list":
			send(map[string]any{"id": msg.ID, "result": map[string]any{"data": []any{map[string]string{"model": "codex-fixture"}}, "nextCursor": nil}})
		case "config/read":
			send(map[string]any{"id": msg.ID, "result": map[string]any{"config": map[string]any{}}})
		case "thread/start":
			var params struct {
				DynamicTools []json.RawMessage `json:"dynamicTools"`
			}
			if json.Unmarshal(msg.Params, &params) != nil {
				os.Exit(2)
			}
			hasTools = len(params.DynamicTools) > 0
			send(map[string]any{"id": msg.ID, "result": map[string]any{"thread": map[string]string{"id": "thread1"}, "model": "codex-fixture", "instructionSources": []string{}}})
		case "thread/inject_items":
			var p struct {
				Items []struct {
					Type   string `json:"type"`
					Output string `json:"output"`
				} `json:"items"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			for _, item := range p.Items {
				if item.Type == "function_call_output" {
					output = item.Output
				}
			}
			send(map[string]any{"id": msg.ID, "result": map[string]any{}})
		case "turn/start":
			send(map[string]any{"id": msg.ID, "result": map[string]any{"turn": map[string]string{"id": "turn1"}}})
			if output == "" && hasTools {
				send(map[string]any{"id": "request1", "method": "item/tool/call", "params": map[string]any{"threadId": "thread1", "turnId": "turn1", "callId": "call1", "tool": "echo", "arguments": map[string]any{}}})
				var reply struct {
					ID     string
					Result struct {
						Success      bool
						ContentItems []struct{ Text string }
					}
				}
				if dec.Decode(&reply) != nil || reply.ID != "request1" || !reply.Result.Success || len(reply.Result.ContentItems) != 1 {
					return
				}
				output = reply.Result.ContentItems[0].Text
			}
			if output == "" {
				output = "Hello world"
			}
			// A final agentMessage may carry text absent from the streamed prefix.
			// 完成事件中的正文可能比增量多出一段。
			prefix, _, _ := strings.Cut(output, "-")
			send(map[string]any{"method": "item/agentMessage/delta", "params": map[string]any{"threadId": "thread1", "turnId": "turn1", "itemId": "message1", "delta": prefix}})
			send(map[string]any{"method": "item/completed", "params": map[string]any{"threadId": "thread1", "turnId": "turn1", "item": map[string]string{"type": "agentMessage", "id": "message1", "text": output}}})
			send(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": "thread1", "turn": map[string]string{"id": "turn1", "status": "completed"}}})
		default:
			send(map[string]any{"id": msg.ID, "result": map[string]any{}})
		}
	}
}

// TestCodexResponsesThroughTunnel verifies authenticated caller tool loops over real mTLS.
// TestCodexResponsesThroughTunnel 验证已鉴权调用方经真实 mTLS 隧道完成工具循环。
func TestCodexResponsesThroughTunnel(t *testing.T) {
	var rounds codexRounds
	f := newFleetWithBackend(t, 1, runtime.KindCodex, rounds.observe(codexcli.NewFactory(os.Args[0])))
	f.awaitReady(f.replicas...)
	api := httpapi.New(scheduler.New(f.replicas[0].server, scheduler.Config{}), httpapi.Config{APIKeys: []string{"test-key"}})
	defer api.Close()
	server := httptest.NewServer(api)
	defer server.Close()
	var wg sync.WaitGroup
	for _, stream := range []bool{false, true} {
		wg.Go(func() {
			input := []any{map[string]any{"role": "user", "content": "call echo then return the caller result"}}
			tools := []any{map[string]any{"type": "function", "name": "echo", "parameters": map[string]any{"type": "object", "properties": map[string]any{}}}}
			post := func(body any) []byte {
				data, _ := json.Marshal(body)
				req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+"/v1/responses", bytes.NewReader(data))
				req.Header.Set("Authorization", "Bearer test-key")
				req.Header.Set("Content-Type", "application/json")
				resp, err := server.Client().Do(req)
				if err != nil {
					t.Error(err)
					return nil
				}
				defer resp.Body.Close()
				data, _ = io.ReadAll(resp.Body)
				if resp.StatusCode != 200 {
					t.Errorf("status=%d body=%s, want 200", resp.StatusCode, data)
					return nil
				}
				return data
			}
			first := post(map[string]any{"model": "codex-fixture", "input": input, "tools": tools, "store": false})
			var obj struct {
				Output []json.RawMessage `json:"output"`
			}
			if json.Unmarshal(first, &obj) != nil || len(obj.Output) != 1 {
				t.Errorf("response=%s, want one tool item", first)
				return
			}
			var call struct {
				CallID string `json:"call_id"`
				Type   string `json:"type"`
			}
			_ = json.Unmarshal(obj.Output[0], &call)
			if call.Type != "function_call" || !strings.HasPrefix(call.CallID, "call_") {
				t.Errorf("call=%+v, want correlated function call", call)
				return
			}
			token := fmt.Sprintf("caller-result-stream-%t", stream)
			input = append(input, obj.Output[0], map[string]any{"type": "function_call_output", "call_id": call.CallID, "output": token})
			second := post(map[string]any{"model": "codex-fixture", "input": input, "tools": tools, "store": false, "stream": stream})
			if !strings.Contains(string(second), token) {
				t.Errorf("response=%s, want caller token %s", second, token)
			}
			if stream && (!strings.Contains(string(second), "response.output_text.delta") || !strings.Contains(string(second), "response.completed")) {
				t.Errorf("response=%s, want delta and completed events", second)
			}
		})
	}
	wg.Wait()
	if rounds.tool.Load() != 2 || rounds.cold.Load() != 2 {
		t.Fatalf("tool=%d cold=%d, want two independent continuations", rounds.tool.Load(), rounds.cold.Load())
	}
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+"/v1/responses", strings.NewReader(`{"model":"codex-fixture","input":"SECRET"}`))
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("unauthorized status=%d, want 401", resp.StatusCode)
	}
}

type codexVerifier struct{}

func (codexVerifier) Verify(_ context.Context, key string) (httpapi.Identity, error) {
	switch key {
	case "tenant-b":
		return httpapi.Identity{TenantID: "tenant-b", KeyID: "one"}, nil
	case "one", "two":
		return httpapi.Identity{TenantID: "tenant-a", KeyID: key}, nil
	}
	return httpapi.Identity{}, httpapi.ErrKeyRejected
}

func TestCodexThreadIsolationThroughTunnel(t *testing.T) {
	var rounds codexRounds
	f := newFleetWithBackend(t, 1, runtime.KindCodex, rounds.observe(codexcli.NewFactory(os.Args[0])))
	f.awaitReady(f.replicas...)
	api := httpapi.New(scheduler.New(f.replicas[0].server, scheduler.Config{}), httpapi.Config{Verifier: codexVerifier{}})
	defer api.Close()
	server := httptest.NewServer(api)
	defer server.Close()
	ask := func(key, session, input string) {
		t.Helper()
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+"/v1/responses", strings.NewReader(`{"model":"codex-fixture","input":`+input+`}`))
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Session_id", session)
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 || !strings.Contains(string(body), "Hello world") {
			t.Fatalf("status=%d body=%s", resp.StatusCode, body)
		}
	}
	ask("one", "a", `"hello"`)
	const next = `[{"role":"user","content":"hello"},{"role":"assistant","content":"Hello world"},{"role":"user","content":"next"}]`
	ask("two", "a", next)
	ask("tenant-b", "a", next)
	ask("one", "b", next)
	if rounds.thread.Load() != 0 {
		t.Fatal("reused across tenants, keys or conversations")
	}
	ask("one", "a", next)
	if rounds.thread.Load() != 1 {
		t.Fatalf("expected authenticated thread reuse, cold=%d", rounds.cold.Load())
	}
}
