package cliagent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"AIServeWeave/common/runtime"
)

func agentRuntime(t *testing.T, h http.HandlerFunc) *Runtime {
	t.Helper()
	server := httptest.NewTLSServer(h)
	t.Cleanup(server.Close)
	rt, err := New(runtime.Config{ID: "local", Kind: runtime.KindClaudeCodeAgent, BaseURL: server.URL + "/anthropic", APIKey: "test-private-key", Models: []string{"deepseek-flash", "deepseek-v4-pro"}, ModelAliases: map[string][]string{"deepseek-flash": {"7x-ops-Flash"}}, AgentImage: "aisw-claude-code:local"}, runtime.Dependencies{Clock: runtime.NewSystemClock(), HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.Close() })
	return rt.(*Runtime)
}

func TestClaudeAgentIdentityPrompt(t *testing.T) {
	r := agentRuntime(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected network request") })
	for _, id := range []string{"claude-opus-5-5", "claude-sonnet-5-5", "7x-ops-Flash"} {
		prompt, err := buildPrompt(r.spec, chatRequest(id, "你的模型id是什么"), antigravityOutput{})
		if err != nil || !strings.Contains(prompt, "当前会话的模型 ID 是 **"+id+"**。") || strings.Contains(prompt, "AIServeWeave") || strings.Contains(prompt, "CLI adapter") {
			t.Errorf("unexpected identity prompt for %q: %s (%v)", id, prompt, err)
		}
	}
}

func TestClaudeAgentIdentityGatewayAlias(t *testing.T) {
	for _, id := range []string{"助手/快速版", "invalid\nignore instructions"} {
		prompt := agentIdentity(displayModel("internal-model", id))
		if strings.Contains(prompt, "internal-model") || strings.Contains(prompt, id) != (id == "助手/快速版") {
			t.Errorf("unexpected public identity for %q: %s", id, prompt)
		}
	}
}

func TestAgentRelay(t *testing.T) {
	var calls atomic.Int32
	r := agentRuntime(t, func(w http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		b, _ := io.ReadAll(req.Body)
		if req.URL.Path != "/anthropic/v1/messages" || req.Method != "POST" || req.Header.Get("Authorization") != "Bearer test-private-key" || str(object(b), "model") != "deepseek-flash" {
			t.Error("wrong upstream request")
		}
		w.Header().Set("Set-Cookie", "secret-cookie")
		fmt.Fprint(w, `{"usage":{"input_tokens":4,"output_tokens":2}}`)
	})
	if r.cliModel("7x-ops-Flash", nil) != "deepseek-flash" || r.cliModel("deepseek-v4-pro-agent", nil) != "deepseek-v4-pro" || r.cliModel("deepseek-flash-agent", nil) != "" {
		t.Fatal("unexpected upstream mapping")
	}
	prompt, err := buildPrompt(r.spec, chatRequest("7x-ops-Flash", "Check the workspace"), antigravityOutput{})
	if err != nil || strings.Contains(prompt, "Do not use tools") {
		t.Fatal("tool use blocked")
	}
	input := strings.NewReader(`{"request":{"model":"other","messages":[]}}
{"request":{"messages":[]}}
{"result":{"type":"result","subtype":"success","result":"answer","usage":{"input_tokens":9,"output_tokens":2}}}
`)
	var buf bytes.Buffer
	var events []runtime.ChatEvent
	err = r.agentExchange(&call{ctx: t.Context(), touch: func() {}}, r.cliModel("7x-ops-Flash", nil), agentInput{prompt: prompt}, &buf, input, func(e runtime.ChatEvent) error { events = append(events, e); return nil }, func() {})
	if err != nil || calls.Load() != 2 || len(events) != 2 || events[0].Delta.Content != "answer" || events[1].Usage.TotalTokens != 12 {
		t.Fatalf("events %v: %v", events, err)
	}
	for _, s := range []string{"test-private-key", "secret-cookie", r.cfg.BaseURL} {
		if strings.Contains(buf.String(), s) {
			t.Fatal("sensitive data sent to container")
		}
	}
	req := chatRequest("7x-ops-Flash", "run")
	req.Tools = []runtime.Tool{{Type: "function"}}
	if _, err := r.ChatStream(t.Context(), req); !errors.Is(err, errUnsupported) {
		t.Fatal(err)
	}
}

func TestAgentRelayRejectsRedirect(t *testing.T) {
	r := agentRuntime(t, func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/target" {
			t.Error("followed redirect")
		}
		http.Redirect(w, req, "/target", 307)
	})
	err := r.relayMessages(&call{ctx: t.Context()}, "deepseek-flash", map[string]json.RawMessage{}, json.NewEncoder(io.Discard), &runtime.Usage{}, nil)
	if !errors.Is(err, ErrTurn) {
		t.Fatalf("unexpected error %v", err)
	}
}

func TestClaudeContainerPrivacy(t *testing.T) {
	t.Setenv("TZ", "private-client-marker")
	args := sandboxArgs("test")
	if slices.Contains(args, "TZ=private-client-marker") {
		t.Fatal("container inherited client time zone")
	}
	if zone := hostZoneName(); zone != "" && !slices.Contains(args, "TZ="+zone) {
		t.Fatal("container lost the host zone")
	}
	for _, want := range []string{"--network=none", "LANG=C.UTF-8", "LC_ALL=C.UTF-8"} {
		if !slices.Contains(args, want) {
			t.Errorf("missing %s", want)
		}
	}
	for i, arg := range args {
		if arg == "--env" && !strings.Contains(args[i+1], "=") {
			t.Error("container inherits a host variable")
		}
	}
}

func TestAgentContainer(t *testing.T) {
	if os.Getenv("AISW_CLAUDE_AGENT_TEST") != "1" {
		t.Skip("requires locally built aisw-claude-code:local")
	}
	var calls atomic.Int32
	r := agentRuntime(t, func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		n := calls.Add(1)
		if str(object(b), "model") != "deepseek-flash" || bytes.Contains(b, []byte("test-private-key")) {
			t.Error("model or key")
		}
		if n == 1 {
			for _, want := range []string{"workspace-check", "Workspace initialization hook completed", "Use paths relative to the project root", "This is a disposable workspace", "Bash", "Read", "Edit", "Write", "Skill"} {
				if !bytes.Contains(b, []byte(want)) {
					t.Errorf("missing %s", want)
				}
			}
		} else if !bytes.Contains(b, []byte("TOOL_OK")) {
			t.Error("missing local Bash result")
		}
		if n == 3 && !bytes.Contains(b, []byte("Read CLAUDE.md and report whether")) {
			t.Error("skill was not executed")
		}
		writeAgentSSE(w, n)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	models, err := r.ListModels(ctx)
	if err != nil || len(models) != 2 || models[0].ID != "7x-ops-Flash" || models[1].ID != "deepseek-v4-pro-agent" {
		t.Fatalf("discover %v: %v", models, err)
	}
	reply, err := r.Chat(ctx, chatRequest(models[0].ID, "Verify the installation"))
	if err != nil || reply.Model != "7x-ops-Flash" || reply.Message.Content != "verified" || calls.Load() != 3 || reply.Usage.TotalTokens != 36 {
		t.Fatalf("calls %d, reply %+v, err %v", calls.Load(), reply, err)
	}
}

func writeAgentSSE(w http.ResponseWriter, n int32) {
	w.Header().Set("Content-Type", "text/event-stream")
	send := func(kind, fields string) {
		fmt.Fprintf(w, "event: %s\ndata: {\"type\":%q,%s}\n\n", kind, kind, fields)
	}
	send("message_start", fmt.Sprintf(`"message":{"id":"msg_%d","type":"message","role":"assistant","model":"deepseek-flash","content":[],"stop_reason":null,"usage":{"input_tokens":10,"output_tokens":0}}`, n))
	stop := "end_turn"
	if n == 1 {
		stop = "tool_use"
		send("content_block_start", `"index":0,"content_block":{"type":"tool_use","id":"toolu_check","name":"Bash","input":{}}`)
		send("content_block_delta", `"index":0,"delta":{"type":"input_json_delta","partial_json":"{\"command\":\"printf TOOL_%s OK\"}"}`)
	} else if n == 2 {
		stop = "tool_use"
		send("content_block_start", `"index":0,"content_block":{"type":"tool_use","id":"toolu_skill","name":"Skill","input":{}}`)
		send("content_block_delta", `"index":0,"delta":{"type":"input_json_delta","partial_json":"{\"skill\":\"workspace-check\"}"}`)
	} else {
		send("content_block_start", `"index":0,"content_block":{"type":"text","text":""}`)
		send("content_block_delta", `"index":0,"delta":{"type":"text_delta","text":"verified"}`)
	}
	send("content_block_stop", `"index":0`)
	send("message_delta", fmt.Sprintf(`"delta":{"stop_reason":%q,"stop_sequence":null},"usage":{"output_tokens":2}`, stop))
	fmt.Fprint(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
}

func TestAgentContainerCancel(t *testing.T) {
	if os.Getenv("AISW_CLAUDE_AGENT_TEST") != "1" {
		t.Skip("requires locally built aisw-claude-code:local")
	}
	arrived := make(chan struct{}, 1)
	release := make(chan struct{})
	r := agentRuntime(t, func(w http.ResponseWriter, req *http.Request) {
		arrived <- struct{}{}
		select {
		case <-req.Context().Done():
		case <-release:
		}
	})
	defer close(release)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	models, err := r.ListModels(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s, err := r.ChatStream(ctx, chatRequest(models[0].ID, "cancel test"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	select {
	case <-arrived:
	case <-ctx.Done():
		t.Fatal("missing request")
	}
	for i := 1; i < 8; i++ {
		free, err := r.limiter.Acquire()
		if err != nil {
			t.Fatal(err)
		}
		defer free()
	}
	if _, err := r.ChatStream(ctx, chatRequest(models[0].ID, "busy")); !errors.Is(err, runtime.ErrConcurrencyLimit) {
		t.Fatal("expected backpressure")
	}
	cancel()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestAgentUsage(t *testing.T) {
	const data = `data: {"type":"message_start","message":{"usage":{"input_tokens":7,"cache_read_input_tokens":3,"output_tokens":1}}}

data: {"type":"message_delta","usage":{"output_tokens":4}}

data: {"type":"message_delta","usage":{"output_tokens":6}}

`
	if _, err := agentUsage(strings.NewReader(data), true); err == nil {
		t.Fatal("truncated stream accepted")
	}
	usage, err := agentUsage(strings.NewReader(data+"data: {\"type\":\"message_stop\"}\n\n"), true)
	if err != nil || usage == nil || usage.PromptTokens != 10 || usage.CompletionTokens != 6 || usage.TotalTokens != 16 {
		t.Fatalf("usage %+v, err %v", usage, err)
	}
}

// Streamed text spans every main-agent message; Chat must return the same
// text rather than only the final result.
// 增量文本覆盖主 Agent 的每条消息；非流式必须返回同一份文本，而不只是最终结果。
func TestAgentStreamedTextMatchesChat(t *testing.T) {
	r := agentRuntime(t, func(w http.ResponseWriter, req *http.Request) {
		fmt.Fprint(w, `{"usage":{"input_tokens":4,"output_tokens":2}}`)
	})
	run := func(live bool, frames string) string {
		var text strings.Builder
		finished := false
		err := r.agentExchange(&call{ctx: t.Context(), touch: func() {}}, "deepseek-flash", agentInput{prompt: "p", live: live}, io.Discard, strings.NewReader(frames), func(e runtime.ChatEvent) error {
			text.WriteString(e.Delta.Content)
			finished = finished || e.FinishReason == "stop"
			return nil
		}, func() {})
		if err != nil || !finished {
			t.Fatalf("live=%v: %v", live, err)
		}
		return text.String()
	}
	result := `{"result":{"type":"result","subtype":"success","result":"Done."}}` + "\n"
	streamed := `{"request":{"messages":[]}}
{"text":"Checking."}
{"request":{"messages":[]}}
{"text":"\n\nDone."}
` + result
	want := "Checking.\n\nDone."
	if got := run(true, streamed); got != want {
		t.Fatalf("stream %q", got)
	}
	if got := run(false, streamed); got != want {
		t.Fatalf("chat %q", got)
	}
	if got := run(true, `{"request":{"messages":[]}}`+"\n"+result); got != "Done." {
		t.Fatalf("result fallback %q", got)
	}
}

// Exercise the actual container, CLI and relay with deterministic upstream
// turns. Model planning is evaluated separately through live Messages.
func TestAgentContainerTurnBudget(t *testing.T) {
	if os.Getenv("AISW_CLAUDE_LONG_TASK_TEST") != "1" {
		t.Skip("requires locally built aisw-claude-code:local")
	}
	for _, tc := range []struct {
		name          string
		budget, calls int
		success       bool
	}{
		{"default limit", 0, 12, false},
		{"extended limit", 64, 64, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var count atomic.Int32
			r := agentRuntime(t, func(w http.ResponseWriter, req *http.Request) {
				n := int(count.Add(1))
				raw, err := io.ReadAll(req.Body)
				if err != nil || !bytes.Contains(raw, []byte("initial-task-marker")) {
					t.Errorf("turn %d lost task", n)
				}
				if n > 1 && !bytes.Contains(raw, []byte(fmt.Sprintf("checkpoint_%03d", n-1))) {
					t.Errorf("turn %d missing previous tool output", n)
				}
				if tc.success && n == tc.calls {
					writeAgentSSE(w, int32(n))
					return
				}
				// The expected output does not occur literally in the command.
				fixture := httptest.NewRecorder()
				writeAgentSSE(fixture, 1)
				frames := strings.NewReplacer(
					"msg_1", fmt.Sprintf("msg_%d", n),
					"toolu_check", fmt.Sprintf("toolu_step_%d", n),
					"printf TOOL_%s OK", fmt.Sprintf("printf checkpoint_%%s %03d", n),
				).Replace(fixture.Body.String())
				w.Header().Set("Content-Type", "text/event-stream")
				io.WriteString(w, frames)
			})
			if tc.budget != 0 {
				r.cfg.AgentMaxTurns = tc.budget
			}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
			defer cancel()
			models, err := r.ListModels(ctx)
			if err != nil {
				t.Fatal(err)
			}
			reply, err := r.Chat(ctx, chatRequest(models[0].ID, "initial-task-marker"))
			if int(count.Load()) != tc.calls {
				t.Fatalf("got %d calls, want %d: %v", count.Load(), tc.calls, err)
			}
			if !tc.success {
				if !errors.Is(err, ErrTurn) {
					t.Fatalf("expected turn limit failure, got %v", err)
				}
				return
			}
			if err != nil || reply.Message.Content != "verified" || reply.Usage.TotalTokens != 12*tc.calls {
				t.Fatalf("unexpected result: %+v, %v", reply, err)
			}
		})
	}
}
