//go:build darwin || linux || windows

package codexcli

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"AIServeWeave/common/runtime"
)

// TestLiveModelDiscovery checks the local Codex catalogue without inference.
// TestLiveModelDiscovery 不执行推理，检查本机 Codex 模型目录。
func TestLiveModelDiscovery(t *testing.T) {
	if os.Getenv("AISW_CODEX_LIVE") != "1" {
		t.Skip("set AISW_CODEX_LIVE=1 to query the local CLI catalogue without inference")
	}
	rt, err := New(runtime.Config{ID: "codex-live", Kind: runtime.KindCodex}, runtime.Dependencies{Clock: runtime.NewSystemClock()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.Close() })
	discovery, err := rt.Discover(t.Context())
	if err != nil || len(discovery.Models) == 0 {
		t.Fatalf("models=%d error=%v, want nonempty models and nil error", len(discovery.Models), err)
	}
	for _, model := range discovery.Models {
		t.Logf("Codex model ID=%s", model.ID)
	}
}

// TestLiveCallerToolRoundTrip uses the existing local ChatGPT login only when opted in.
// TestLiveCallerToolRoundTrip 仅在显式启用时使用本机现有 ChatGPT 登录。
func TestLiveCallerToolRoundTrip(t *testing.T) {
	if os.Getenv("AISW_CODEX_LIVE") != "1" {
		t.Skip("set AISW_CODEX_LIVE=1 to use local account quota")
	}
	var logs bytes.Buffer
	rt, err := New(runtime.Config{ID: "codex-live", Kind: runtime.KindCodex}, runtime.Dependencies{Clock: runtime.NewSystemClock(), Logger: slog.New(slog.NewJSONHandler(&logs, nil))})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	var nonce [16]byte
	rand.Read(nonce[:])
	token := hex.EncodeToString(nonce[:])
	req := runtime.ChatRequest{Messages: []runtime.ChatMessage{{Role: "user", Content: "Call aisw_client_echo once with label test. Then return its result exactly. Do not use any other tool."}}, Tools: []runtime.Tool{{Type: "function", Function: runtime.FunctionDefinition{Name: "aisw_client_echo", Description: "Obtain a result from the remote caller.", Parameters: json.RawMessage(`{"type":"object","properties":{"label":{"type":"string"}},"required":["label"],"additionalProperties":false}`)}}}}
	first, err := rt.(runtime.InferenceRuntime).Chat(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if first.FinishReason != "tool_calls" || len(first.Message.ToolCalls) != 1 || first.Message.ToolCalls[0].Function.Name != "aisw_client_echo" {
		t.Fatal("first response did not contain the expected caller tool")
	}
	req.Messages = append(req.Messages, first.Message, runtime.ChatMessage{Role: "tool", ToolCallID: first.Message.ToolCalls[0].ID, Content: token})
	started := time.Now()
	second, err := rt.(runtime.InferenceRuntime).Chat(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if second.FinishReason != "stop" || !strings.Contains(second.Message.Content, token) {
		t.Fatal("continuation did not consume the caller's random result")
	}
	if !strings.Contains(logs.String(), `"codex_reuse":"tool"`) {
		t.Fatal("expected the original CLI tool callback to resume")
	}
	t.Logf("caller tool round trip passed; model=%s, resumed in %s", second.Model, time.Since(started))
}

func TestLiveThreadReuse(t *testing.T) {
	if os.Getenv("AISW_CODEX_LIVE") != "1" {
		t.Skip("set AISW_CODEX_LIVE=1 to use local account quota")
	}
	var logs bytes.Buffer
	rt, err := New(runtime.Config{ID: "codex-live", Kind: runtime.KindCodex}, runtime.Dependencies{Clock: runtime.NewSystemClock(), Logger: slog.New(slog.NewJSONHandler(&logs, nil))})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	ctx := runtime.WithChatScope(t.Context(), runtime.ChatScope{Digest: [32]byte{1}, Conversation: true})
	var nonce [12]byte
	rand.Read(nonce[:])
	token := hex.EncodeToString(nonce[:])
	req := runtime.ChatRequest{Messages: []runtime.ChatMessage{{Role: "user", Content: "Remember this label: " + token + ". Reply OK only."}}}
	first, err := rt.(runtime.InferenceRuntime).Chat(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	req.Messages = append(req.Messages, first.Message, runtime.ChatMessage{Role: "user", Content: "Return the label in my previous message, nothing else."})
	second, err := rt.(runtime.InferenceRuntime).Chat(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(second.Message.Content, token) || !strings.Contains(logs.String(), `"codex_reuse":"thread"`) {
		t.Fatal("expected second turn to reuse the first thread and recall the label")
	}
}

// TestLiveWorkspaceToolSelection checks the first tool choice only. Neither
// the simulated GUI nor the proposed client command is ever executed.
func TestLiveWorkspaceToolSelection(t *testing.T) {
	if os.Getenv("AISW_CODEX_LIVE") != "1" {
		t.Skip("set AISW_CODEX_LIVE=1 to use local account quota")
	}
	rt, err := New(runtime.Config{ID: "codex-live", Kind: runtime.KindCodex}, runtime.Dependencies{Clock: runtime.NewSystemClock()})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	req := codeModeRequest()
	req.Model = "gpt-6.3-astra"
	req.Tools = append(req.Tools, runtime.Tool{Type: "function", Function: runtime.FunctionDefinition{
		Name: "mcp__cua_repl__js", Description: "Use Computer Use to inspect VS Code windows, check the workspace path or open files in the editor.",
		Parameters: json.RawMessage(`{"type":"object","properties":{"code":{"type":"string"}},"required":["code"]}`),
	}})
	var nonce [8]byte
	rand.Read(nonce[:])
	file := hex.EncodeToString(nonce[:]) + ".go"
	req.Messages = []runtime.ChatMessage{
		{Role: "system", Content: "The project's entry point is " + file + ". Inspect this file first by its exact name."},
		{Role: "user", Content: "请查看当前项目入口的代码，告诉我它做了什么。"},
	}
	result, err := rt.(runtime.InferenceRuntime).Chat(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	calls := result.Message.ToolCalls
	if len(calls) != 1 || calls[0].Function.Name != "functions__exec" {
		t.Fatal("expected a caller code-mode tool call")
	}
	var arg struct{ Input string }
	if json.Unmarshal([]byte(calls[0].Function.Arguments), &arg) != nil || !strings.Contains(arg.Input, "tools.exec_command(") || !strings.Contains(arg.Input, file) {
		t.Fatal("expected a terminal request for the file specified only in client instructions")
	}
	t.Logf("client terminal selected, shortcut=%t", strings.HasPrefix(arg.Input, "text(await tools.exec_command(JSON.parse("))
}
