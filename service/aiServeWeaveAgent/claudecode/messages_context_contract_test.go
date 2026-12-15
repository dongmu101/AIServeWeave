package claudecode

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"AIServeWeave/common/runtime"
)

func TestNativeCLIOmittedContextContract(t *testing.T) {
	program := installedContractCLI(t)
	const policy = `[{"type":"dangerous_tool_use","classifier_context":{"rule_roots":{"session":"/work"}}}]`
	const clearThinking = `,"context_management":{"edits":[{"type":"clear_thinking_20251015","keep":"all"}]}`
	for _, tc := range []struct{ name, fields, beta string }{
		{"omitted", "", ""},
		{"tool overrides", `,"tools":[{"type":"mcp_toolset","mcp_server_name":"demo","configs":{"session":{"enabled":false},"location":{"defer_loading":true}}}]`, ""},
		{"disabled", `,"thinking":{"type":"disabled"}`, "effort-2025-11-24"},
		{"enabled", `,"thinking":{"type":"enabled","budget_tokens":1024}`, ""},
		{"between tools", `,"thinking":{"type":"between_tools"}`, ""},
		{"adaptive", `,"thinking":{"type":"adaptive"}`, "context-management-2025-06-27"},
		{"guarded", `,"safeguards":` + policy, "future-feature-2099-01-01"},
		{"explicit", `,"context_management":{"edits":[]}`, "context-management-2025-06-27"},
		{"explicit empty without selector", `,"context_management":{"edits":[]}`, "effort-2025-11-24"},
		{"client default", clearThinking + `,"thinking":{"type":"adaptive"}`, "context-management-2025-06-27"},
		{"no selectors", clearThinking, ""},
		{"tool clearing", `,"context_management":{"edits":[{"type":"clear_tool_uses_20250919"}]}`, "effort-2025-11-24"},
		{"missing selector", clearThinking, "effort-2025-11-24"},
		{"guarded missing selector", clearThinking + `,"safeguards":` + policy, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte(`{"model":"claude-opus-5-5","messages":[{"role":"user","content":"hello"}],"max_tokens":4096` + tc.fields + `}`)
			var want map[string]json.RawMessage
			if err := json.Unmarshal(raw, &want); err != nil {
				t.Fatal(err)
			}
			var calls atomic.Int32
			env := nativeFixtureEnvironment(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !strings.HasSuffix(r.URL.Path, "/messages") {
					io.WriteString(w, "{}")
					return
				}
				calls.Add(1)
				var doc map[string]json.RawMessage
				if json.NewDecoder(r.Body).Decode(&doc) != nil {
					t.Error("invalid JSON")
					return
				}
				context, has := doc["context_management"]
				wantContext, provided := want["context_management"]
				betas := strings.Split(r.Header.Get("anthropic-beta"), ",")
				thinking, hasThinking := doc["thinking"]
				expected, wantThinking := want["thinking"]
				if (wantThinking || !provided) && (hasThinking != wantThinking || canonical(thinking) != canonical(expected)) {
					t.Error("CLI changed the requested thinking mode or supplied a missing one")
				}
				if tools, ok := want["tools"]; ok && canonical(doc["tools"]) != canonical(tools) {
					t.Error("CLI changed the caller's tool configuration")
				}
				if tc.beta != "" && !slices.Contains(betas, tc.beta) {
					t.Error("lost beta")
				}
				if want["safeguards"] != nil && (!slices.Contains(betas, "dangerous-tool-use-2026-09-03") || canonical(doc["safeguards"]) != canonical(json.RawMessage(policy))) {
					t.Error("lost safeguard policy or beta")
				}
				if provided && canonical(context) != canonical(wantContext) {
					t.Error("changed caller policy")
				}
				if provided && !slices.Contains(betas, "context-management-2025-06-27") {
					t.Error("context editing sent without its beta header")
				}
				if has && !provided {
					t.Error("unexpected context_management on the wire")
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(400)
					io.WriteString(w, `{"type":"error","error":{"type":"invalid_request_error","message":"context_management: Extra inputs are not permitted"}}`)
					return
				}
				writeNativeContractRound(w, 0, 1)
			}))
			r := contextContractRuntime(t, program, env)
			model := "claude-opus-5-5"
			stream, err := r.Messages(t.Context(), runtime.MessagesRequest{Model: model, Native: true, JSON: raw, TenantID: "tenant", KeyID: "key", BetaFeatures: tc.beta})
			if err != nil {
				t.Fatal(err)
			}
			defer stream.Close()
			for {
				_, err := stream.Recv()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			if calls.Load() != 1 {
				t.Fatalf("expected one upstream request, got %d", calls.Load())
			}
		})
	}
}

func contextContractRuntime(t *testing.T, program string, env []string) *Runtime {
	t.Helper()
	rt, err := NewFactory(program)(runtime.Config{ID: "fixture", Kind: runtime.KindClaude}, runtime.Dependencies{Clock: runtime.NewSystemClock()})
	if err != nil {
		t.Fatal(err)
	}
	r := rt.(*Runtime)
	t.Cleanup(func() { r.Close() })
	model := "claude-opus-5-5"
	r.models = map[string]struct{}{model: {}}
	r.bridge.env = env
	return r
}

// The client owns the retry. Exercise both actual CLIs with an upstream
// that rejects context editing, then accepts the client's reduced request.
// 让上游拒绝上下文编辑，验证原版客户端自行降级后，Agent 不会恢复已去掉的策略。
func TestNativeCLIClientContextRetryContract(t *testing.T) {
	program := installedContractCLI(t)
	const model = "claude-opus-5-5"
	for _, mode := range []string{"default", "disabled"} {
		t.Run(mode, func(t *testing.T) {
			var rejected, accepted, attempts atomic.Int32
			upstream := nativeFixtureEnvironment(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if !strings.HasSuffix(req.URL.Path, "/messages") {
					io.WriteString(w, "{}")
					return
				}
				var body struct {
					Context json.RawMessage `json:"context_management"`
				}
				if json.NewDecoder(req.Body).Decode(&body) != nil {
					t.Error("invalid upstream request")
					return
				}
				if len(body.Context) > 0 {
					rejected.Add(1)
					messagesError(w, 400, "context_management: Extra inputs are not permitted")
					return
				}
				accepted.Add(1)
				writeNativeContractRound(w, 0, 1)
			}))
			r := contextContractRuntime(t, program, upstream)
			client := nativeFixtureEnvironment(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if !strings.HasSuffix(req.URL.Path, "/messages") {
					io.WriteString(w, "{}")
					return
				}
				n := attempts.Add(1)
				data, err := io.ReadAll(http.MaxBytesReader(w, req.Body, maxRequestBytes))
				if err != nil {
					t.Error("invalid client request")
					return
				}
				var body map[string]json.RawMessage
				betas := strings.Join(req.Header.Values("Anthropic-Beta"), ",")
				want := mode == "default" && n == 1
				if json.Unmarshal(data, &body) != nil || (body["context_management"] != nil) != want || slices.Contains(strings.Split(betas, ","), "context-management-2025-06-27") != want {
					t.Errorf("unexpected context policy or beta on client attempt %d", n)
				}
				stream, err := r.Messages(req.Context(), runtime.MessagesRequest{Model: model, Native: true, JSON: data, TenantID: "tenant", KeyID: "key", BetaFeatures: betas, APIVersion: req.Header.Get("Anthropic-Version")})
				if err != nil {
					t.Errorf("client request rejected: %v", err)
					messagesError(w, 400, "invalid request")
					return
				}
				defer stream.Close()
				for {
					ev, err := stream.Recv()
					if err == io.EOF {
						return
					}
					if err != nil {
						if runtime.MessagesRejectionReason(err) != "context_management" {
							t.Errorf("unexpected rejection: %v", err)
						}
						messagesError(w, 400, runtime.MessagesRejectionMessage(err))
						return
					}
					var event struct{ Type string }
					if json.Unmarshal(ev.JSON, &event) != nil {
						t.Error("invalid stream event")
						return
					}
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event.Type, ev.JSON)
				}
			}))
			if mode == "disabled" {
				client = append(client, "CLAUDE_CODE_DISABLE_EXPERIMENTAL_BETAS=1")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, program, "--bare", "--print", "--model", model, "--tools", "", "--strict-mcp-config", "--setting-sources", "", "--no-session-persistence", "--system-prompt", "fixture", "hello")
			cmd.Env, cmd.Dir = client, t.TempDir()
			out, err := cmd.Output()
			if err != nil || strings.TrimSpace(string(out)) != "contract-complete" || accepted.Load() != 1 ||
				(mode == "default" && (attempts.Load() != 2 || rejected.Load() == 0)) ||
				(mode == "disabled" && (attempts.Load() != 1 || rejected.Load() != 0)) {
				t.Fatalf("client error=%v, attempts=%d, upstream rejected=%d accepted=%d", err, attempts.Load(), rejected.Load(), accepted.Load())
			}
		})
	}
}
