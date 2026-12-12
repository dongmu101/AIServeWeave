package cliagent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"AIServeWeave/common/pricing"
	"AIServeWeave/common/runtime"
)

const fakeConversation = "6aab0f1c-90af-42e4-a0d4-3b0139b54445"

// fakeAgy stands in for agy: `models` prints a listing (or the signed-out
// message when $HOME/signedout exists), `conversations` succeeds, and any
// other invocation saves stdin and replays $HOME/turn.jsonl. Every argv is
// appended to $HOME/args.log.
//
// fakeAgy 替代 agy：`models` 输出模型列表（$HOME/signedout 存在时输出未登录提示），
// `conversations` 直接成功，其余调用保存 stdin 并回放 $HOME/turn.jsonl。每次的
// argv 都追加到 $HOME/args.log。
const fakeAgy = `#!/bin/sh
echo "$*" >> "$HOME/args.log"
echo "AGY_CLI_DISABLE_AUTO_UPDATE=$AGY_CLI_DISABLE_AUTO_UPDATE" >> "$HOME/env.log"
case "$1" in
models)
  if [ -f "$HOME/signedout" ]; then echo "Error: Please sign in to view available models. Launch the CLI without arguments to sign in."; exit 0; fi
  echo "Fetching available models..."
  printf 'gem-low\tGem (Low)\n'
  printf 'gem-high\tGem (High)\n'
  exit 0;;
conversations) exit 0;;
esac
while [ "$#" -gt 0 ]; do
  if [ "$1" = --json-schema ]; then
    cp "$2" "$HOME/schema.json"
    break
  fi
  shift
done
cat > "$HOME/stdin.json"
cat "$HOME/turn.jsonl"
if [ -f "$HOME/turn.err" ]; then cat "$HOME/turn.err" >&2; exit 1; fi
`

// Event lines captured from agy 1.5.25, conversation IDs aside.
// 采集自 agy 1.5.25 的事件行，会话 ID 除外。
var (
	agyInit   = `{"event":"init","conversation_id":"` + fakeConversation + `","init":{"model":"gem-low","tools":["run_command"],"permission_mode":"strict"}}`
	agyUser   = `{"event":"step_update","step_update":{"conversation_id":"` + fakeConversation + `","step_index":0,"state":"DONE","step_type":"user_input"}}`
	agyDelta  = `{"event":"step_update","step_update":{"conversation_id":"` + fakeConversation + `","step_index":1,"state":"ACTIVE","step_type":"agent_response","text_delta":"pong"}}`
	agyDone   = `{"event":"step_update","step_update":{"conversation_id":"` + fakeConversation + `","step_index":1,"state":"DONE","step_type":"agent_response","text_delta":"\n","usage":{"input_tokens":2321,"output_tokens":276,"thinking_tokens":142,"cache_read_tokens":8517,"total_tokens":2597}}}`
	agyResult = `{"event":"result","result":{"conversation_id":"` + fakeConversation + `","status":"SUCCESS","response":"pong\n","num_turns":1,"usage":{"input_tokens":2321,"output_tokens":276,"thinking_tokens":142,"cache_read_tokens":8517,"total_tokens":2597}}}`
	agyTool   = `{"event":"step_update","step_update":{"conversation_id":"` + fakeConversation + `","step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"read_file","tool_info":{"name":"read_file","parameters":{"Path":"/x"}}}}`
)

// newFakeAntigravity installs fakeAgy, points HOME at a fresh directory with
// a saved transcript for fakeConversation, and returns a discovered runtime.
// newFakeAntigravity 安装 fakeAgy，把 HOME 指向一个新目录（其中有 fakeConversation
// 的已保存转录），并返回已完成模型发现的运行时。
func newFakeAntigravity(t *testing.T, turn ...string) (*Runtime, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	exe := filepath.Join(t.TempDir(), "agy")
	if err := os.WriteFile(exe, []byte(fakeAgy), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "turn.jsonl"), []byte(strings.Join(turn, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	brain := filepath.Join(home, ".gemini", "antigravity-cli", "brain", fakeConversation)
	if err := os.MkdirAll(brain, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(brain, "transcript.jsonl"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rt, err := NewFactory(exe)(runtime.Config{ID: "agy-local", Kind: runtime.KindAntigravity}, runtime.Dependencies{Clock: runtime.NewSystemClock()})
	if err != nil {
		t.Fatal(err)
	}
	r := rt.(*Runtime)
	t.Cleanup(func() { _ = r.Close() })
	return r, home
}

func TestAntigravityAccountConcurrency(t *testing.T) {
	r, _ := newFakeAntigravity(t, agyInit, agyUser, agyDelta, agyDone, agyResult)
	rt, err := NewFactory(r.executable)(runtime.Config{ID: "alias", Kind: runtime.KindAntigravity, MaxConcurrent: -1}, r.deps)
	if err != nil {
		t.Fatal(err)
	}
	alias := rt.(*Runtime)
	defer alias.Close()
	if got := alias.Descriptor().MaxConcurrent; got != 8 {
		t.Errorf("advertised capacity = %d, want 8", got)
	}
	for _, instance := range []*Runtime{r, alias} {
		if _, err := instance.Discover(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	req := chatRequest("gem-low", "hi")
	for i := range 8 {
		if _, err := r.ChatStream(t.Context(), req); err != nil {
			t.Fatalf("stream %d: %v", i+1, err)
		}
	}
	if _, err := alias.ChatStream(t.Context(), req); !errors.Is(err, runtime.ErrConcurrencyLimit) {
		t.Fatalf("ninth stream through alias: %v, want backpressure", err)
	}
	if _, err := AntigravityUsageReader(r.executable)(t.Context()); !errors.Is(err, runtime.ErrConcurrencyLimit) {
		t.Errorf("usage at capacity: %v", err)
	}
	if _, err := alias.Discover(t.Context()); !errors.Is(err, runtime.ErrConcurrencyLimit) {
		t.Errorf("discovery at capacity: %v", err)
	}
	if h, err := alias.Health(t.Context()); err != nil || h.State != runtime.StateHealthy {
		t.Errorf("health at capacity: %+v, %v", h, err)
	}
	_ = r.Close()
	if _, err := alias.ChatStream(t.Context(), req); err != nil {
		t.Fatalf("after closing original runtime: %v", err)
	}
}

func chatRequest(model, text string) runtime.ChatRequest {
	return runtime.ChatRequest{Model: model, Messages: []runtime.ChatMessage{{Role: "user", Content: text}}}
}

// assertForgotten checks the turn's conversation was cleaned and its
// transcript directory removed.
// assertForgotten 检查回合的会话已被清理、转录目录已被删除。
func assertForgotten(t *testing.T, home string) {
	t.Helper()
	args, _ := os.ReadFile(filepath.Join(home, "args.log"))
	if !strings.Contains(string(args), "conversations clean --yes "+fakeConversation) {
		t.Errorf("conversation not cleaned; argv log:\n%s", args)
	}
	if _, err := os.Stat(filepath.Join(home, ".gemini", "antigravity-cli", "brain", fakeConversation)); !os.IsNotExist(err) {
		t.Errorf("transcript directory still present: %v", err)
	}
}

func TestAntigravityDiscoverReadsTabSeparatedModels(t *testing.T) {
	r, _ := newFakeAntigravity(t)
	models, err := r.ListModels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, m := range models {
		ids = append(ids, m.ID)
	}
	if strings.Join(ids, ",") != "gem,gem-low,gem-high" {
		t.Fatalf("models = %v, want [gem gem-low gem-high]: the banner dropped, the level-free base offered", ids)
	}
}

func TestAntigravityDiscoverSignedOut(t *testing.T) {
	r, home := newFakeAntigravity(t)
	if err := os.WriteFile(filepath.Join(home, "signedout"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := r.ListModels(context.Background())
	var re *runtime.RuntimeError
	if !errors.As(err, &re) || re.Code != runtime.ErrorUnauthorized {
		t.Fatalf("err = %v, want unauthorized", err)
	}
}

func TestAntigravityChatStreamsReplyAndForgetsConversation(t *testing.T) {
	r, home := newFakeAntigravity(t, agyInit, agyUser, agyDelta, agyDone, agyResult)
	if _, err := r.ListModels(context.Background()); err != nil {
		t.Fatal(err)
	}
	const secret = "say pong, secret-prompt-text"
	resp, err := r.Chat(context.Background(), chatRequest("gem-low", secret))
	if err != nil {
		t.Fatal(err)
	}
	if resp.Message.Content != "pong\n" || resp.Message.ReasoningContent != "" {
		t.Fatalf("message = %+v, want reply \"pong\\n\" and no reasoning", resp.Message)
	}
	// Cache reads count toward the prompt; output already includes thinking.
	// 缓存读取计入 prompt；output 已包含思考。
	if resp.Usage.PromptTokens != 2321+8517 || resp.Usage.CompletionTokens != 276 || resp.Usage.Details[pricing.MeterCacheRead] != 8517 {
		t.Fatalf("usage = %+v", resp.Usage)
	}

	args, _ := os.ReadFile(filepath.Join(home, "args.log"))
	if strings.Contains(string(args), "secret-prompt-text") {
		t.Fatal("the prompt must not appear in argv")
	}
	envLog, _ := os.ReadFile(filepath.Join(home, "env.log"))
	if strings.Contains(string(envLog), "AGY_CLI_DISABLE_AUTO_UPDATE=\n") || !strings.Contains(string(envLog), "AGY_CLI_DISABLE_AUTO_UPDATE=1") {
		t.Fatalf("every agy process must run with auto-update disabled; env log:\n%s", envLog)
	}
	for _, want := range []string{"--input-format stream-json", "--output-format stream-json", "--disable-slash-commands", "--model gem-low", `"toolPermission":"strict"`, `"agentMode":""`} {
		if !strings.Contains(string(args), want) {
			t.Errorf("argv lacks %q:\n%s", want, args)
		}
	}
	var input struct {
		Event   string `json:"event"`
		Message struct {
			Role    string `json:"role"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"message"`
	}
	raw, _ := os.ReadFile(filepath.Join(home, "stdin.json"))
	if err := json.Unmarshal(raw, &input); err != nil {
		t.Fatalf("stdin = %q: %v", raw, err)
	}
	if input.Event != "user" || input.Message.Role != "user" || len(input.Message.Content) != 1 ||
		input.Message.Content[0].Type != "text" || !strings.Contains(input.Message.Content[0].Text, secret) {
		t.Fatalf("stdin message = %+v", input)
	}
	assertForgotten(t, home)
}

func agyStructuredResult(output string) string {
	return `{"event":"result","result":{"status":"SUCCESS","structured_output":` + output + `,"usage":{"input_tokens":4,"output_tokens":3}}}`
}

func TestAntigravityStructuredOutputUsesTerminalResult(t *testing.T) {
	r, home := newFakeAntigravity(t, agyInit, agyDelta, agyStructuredResult(`{"answer":42}`))
	discovery, err := r.Discover(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, capability := range []runtime.Capability{runtime.CapabilityStructuredOutput, runtime.CapabilityTools} {
		if err := discovery.Capabilities.Require(capability); err != nil {
			t.Fatal(err)
		}
	}
	schema := json.RawMessage(`{"type":"object","properties":{"answer":{"type":"integer"}},"required":["answer"]}`)
	req := chatRequest("gem-low", "answer")
	req.ResponseFormat = &runtime.ResponseFormat{
		Type: "json_schema", JSONSchema: &runtime.JSONSchemaFormat{Schema: schema},
	}
	resp, err := r.Chat(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Message.Content != `{"answer":42}` || resp.Usage.TotalTokens != 7 || resp.FinishReason != "stop" {
		t.Fatalf("structured response = %+v", resp)
	}
	copied, err := os.ReadFile(filepath.Join(home, "schema.json"))
	if err != nil || string(copied) != string(schema) {
		t.Fatalf("the CLI did not receive the caller's schema: %v", err)
	}
	assertForgotten(t, home)
}

func TestAntigravityCallerToolAndResult(t *testing.T) {
	r, home := newFakeAntigravity(t, agyInit, agyDelta,
		agyStructuredResult(`{"tool_call":{"name":"lookup","arguments":{"name":"case"}}}`))
	if _, err := r.ListModels(context.Background()); err != nil {
		t.Fatal(err)
	}
	req := chatRequest("gem-low", "Look up case")
	req.Tools = []runtime.Tool{{Type: "function", Function: runtime.FunctionDefinition{
		Name: "lookup", Parameters: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"}},"required":["name"]}`),
	}}}
	req.ToolChoice = `{"type":"function","function":{"name":"lookup"}}`
	resp, err := r.Chat(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.FinishReason != "tool_calls" || resp.Message.Content != "" || len(resp.Message.ToolCalls) != 1 {
		t.Fatalf("tool response = %+v", resp)
	}
	call := resp.Message.ToolCalls[0]
	if call.ID == "" || call.Function.Name != "lookup" || call.Function.Arguments != `{"name":"case"}` {
		t.Fatalf("call = %+v", call)
	}
	req.Messages = append(req.Messages, resp.Message, runtime.ChatMessage{Role: "tool", ToolCallID: call.ID, Content: "found it"})
	req.ToolChoice = "auto"
	if err := os.WriteFile(filepath.Join(home, "turn.jsonl"), []byte(agyInit+"\n"+agyStructuredResult(`{"content":"Done"}`)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	resp, err = r.Chat(context.Background(), req)
	if err != nil || resp.Message.Content != "Done" || resp.FinishReason != "stop" {
		t.Fatalf("continuation = %+v, %v", resp, err)
	}
	in, err := os.ReadFile(filepath.Join(home, "stdin.json"))
	if err != nil {
		t.Fatal(err)
	}
	var event struct {
		Message struct {
			Content []struct{ Text string }
		}
	}
	if err := json.Unmarshal(in, &event); err != nil {
		t.Fatal(err)
	}
	prompt := event.Message.Content[0].Text
	if strings.Count(prompt, call.ID) != 2 || !strings.Contains(prompt, "found it") {
		t.Fatal("the tool call and its result were not both included in the next round")
	}
}

func TestAntigravityBadStructuredResultDoesNotStreamText(t *testing.T) {
	r, _ := newFakeAntigravity(t, agyInit, agyDelta, agyResult)
	if _, err := r.ListModels(context.Background()); err != nil {
		t.Fatal(err)
	}
	req := chatRequest("gem-low", "reply with JSON")
	req.ResponseFormat = &runtime.ResponseFormat{Type: "json_object"}
	stream, err := r.ChatStream(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if event, err := stream.Recv(); !errors.Is(err, ErrProtocol) {
		t.Fatalf("unexpected first event %+v, %v", event, err)
	}
}

func TestAntigravityToolStepAbortsAndStillForgets(t *testing.T) {
	r, home := newFakeAntigravity(t, agyInit, agyUser, agyTool, agyDelta, agyResult)
	if _, err := r.ListModels(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, err := r.Chat(context.Background(), chatRequest("gem-low", "read a file"))
	var re *runtime.RuntimeError
	if !errors.As(err, &re) || re.Code != runtime.ErrorProtocol || !errors.Is(err, ErrUnexpectedTool) {
		t.Fatalf("err = %v, want a protocol error for the tool step", err)
	}
	assertForgotten(t, home)
}

func TestAntigravityAuthenticationRequired(t *testing.T) {
	// agy 1.5.25, empty login directory. The diagnostic belongs to stderr.
	// agy 1.5.25 在空登录目录下通过 stderr 报告未登录。
	const failed = `{"event":"result","result":{"conversation_id":"","status":"ERROR","response":"","error":"authentication failed or timed out"}}`
	r, home := newFakeAntigravity(t, failed)
	if _, err := r.ListModels(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "turn.err"), []byte("Error: authentication required. Run 'agy' to log in, then retry.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := r.Chat(t.Context(), chatRequest("gem-low", "hi"))
	var re *runtime.RuntimeError
	if !errors.As(err, &re) || re.Code != runtime.ErrorUnauthorized {
		t.Fatalf("expected authentication failure, got %v", err)
	}
}

func TestAntigravityRunBoundaries(t *testing.T) {
	other := "c3b66b04-872b-4fbe-a3a4-058a026ef20a"
	const child = `{"event":"step_update","step_update":{"state":"ACTIVE","step_type":"agent_response","text_delta":"private","subagent_info":{"subagents":[{"role":"worker"}]}}}`
	for _, tc := range []struct {
		name  string
		lines []string
		want  error
	}{
		{"subagent", []string{agyInit, child, agyResult}, ErrUnexpectedTool},
		{"wrong permission", []string{strings.Replace(agyInit, "strict", "always-proceed", 1), agyDelta, agyResult}, ErrProtocol},
		{"duplicate init", []string{agyInit, agyInit, agyResult}, ErrProtocol},
		{"cross step", []string{agyInit, strings.Replace(agyDelta, fakeConversation, other, 1), agyResult}, ErrProtocol},
		{"cross result", []string{agyInit, strings.Replace(agyResult, fakeConversation, other, 1)}, ErrProtocol},
		{"after result", []string{agyInit, agyResult, agyDelta}, ErrProtocol},
		{"duplicate result", []string{agyInit, agyResult, agyResult}, ErrProtocol},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &antigravityParser{}
			var reply strings.Builder
			out := sink{text: func(s string) error { reply.WriteString(s); return nil }}
			var err error
			for _, line := range tc.lines {
				if _, err = p.line([]byte(line), out); err != nil {
					break
				}
			}
			if !errors.Is(err, tc.want) || p.conversation != fakeConversation || p.cleanupID != fakeConversation || (reply.String() != "" && reply.String() != "pong\n") {
				t.Fatalf("err=%v, conversation=%q, reply=%q", err, p.conversation, reply.String())
			}
		})
	}
}

func TestAntigravityFailedResultIsTurnError(t *testing.T) {
	failed := `{"event":"result","result":{"conversation_id":"` + fakeConversation + `","status":"ERROR","response":"","error":"boom"}}`
	r, home := newFakeAntigravity(t, agyInit, failed)
	if _, err := r.ListModels(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, err := r.Chat(context.Background(), chatRequest("gem-low", "hi"))
	var re *runtime.RuntimeError
	if !errors.As(err, &re) || re.Code != runtime.ErrorUpstream {
		t.Fatalf("err = %v, want upstream", err)
	}
	assertForgotten(t, home)
}

func TestAntigravityResultAloneCannotSelectCleanupTarget(t *testing.T) {
	r, home := newFakeAntigravity(t, agyResult)
	if _, err := r.ListModels(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Chat(t.Context(), chatRequest("gem-low", "hi")); err != nil {
		t.Fatal(err)
	}
	args, err := os.ReadFile(filepath.Join(home, "args.log"))
	if err != nil || strings.Contains(string(args), "conversations clean") {
		t.Fatalf("unexpected cleanup, args=%q, err=%v", args, err)
	}
	if _, err := os.Stat(filepath.Join(home, ".gemini", "antigravity-cli", "brain", fakeConversation, "transcript.jsonl")); err != nil {
		t.Fatal(err)
	}
}

func TestAntigravityParserRejectsUnsafeConversationID(t *testing.T) {
	out := sink{text: func(string) error { return nil }, reasoning: func(string) error { return nil }}
	for _, id := range []string{"--yes", "../../etc", "6aab0f1c-90af-42e4-a0d4-3b0139b54445/x"} {
		p := &antigravityParser{}
		if _, err := p.line([]byte(`{"event":"init","conversation_id":"`+id+`","init":{}}`), out); !errors.Is(err, ErrProtocol) || p.conversation != "" {
			t.Fatalf("conversation = %q, err = %v", p.conversation, err)
		}
	}
}

// The Antigravity app strips the level suffix and sends the level as a
// thinking setting; the base name must run the variant that level names.
// Antigravity 应用会去掉档位后缀、把档位作为思考设置发送；基础名必须运行该档位对应的变体。
func TestAntigravityBaseModelRunsRequestedVariant(t *testing.T) {
	r, home := newFakeAntigravity(t, agyInit, agyUser, agyDelta, agyDone, agyResult)
	if _, err := r.ListModels(context.Background()); err != nil {
		t.Fatal(err)
	}
	req := chatRequest("gem", "hi")
	req.Reasoning = &runtime.ReasoningConfig{Enabled: true, Effort: runtime.ReasoningEffortHigh}
	resp, err := r.Chat(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Model != "gem" {
		t.Fatalf("response model = %q, want the requested base name", resp.Model)
	}
	args, _ := os.ReadFile(filepath.Join(home, "args.log"))
	if !strings.Contains(string(args), "--model gem-high") {
		t.Fatalf("argv lacks --model gem-high:\n%s", args)
	}
}

func TestEffortVariants(t *testing.T) {
	ids, variants := effortVariants([]string{"a-low", "a-high", "plain", "b", "b-low", "c-turbo"})
	if got := strings.Join(ids, ","); got != "a,a-low,a-high,plain,b,b-low,c-turbo" {
		t.Fatalf("ids = %s", got)
	}
	if len(variants) != 1 || variants["a"]["low"] != "a-low" || variants["a"]["high"] != "a-high" {
		t.Fatalf("variants = %v, want only a: a real ID (b) and a non-level suffix (c-turbo) gain no base", variants)
	}
	if ids, variants := effortVariants([]string{"x", "y"}); len(ids) != 2 || variants != nil {
		t.Fatalf("catalogue without variants changed: %v %v", ids, variants)
	}
}

func TestPickVariant(t *testing.T) {
	levels := map[string]string{"low": "m-low", "high": "m-high", "xhigh": "m-xhigh"}
	cases := []struct {
		name      string
		reasoning *runtime.ReasoningConfig
		want      string
	}{
		{"no hint: medium, tie goes higher", nil, "m-high"},
		{"exact level", &runtime.ReasoningConfig{Enabled: true, Effort: "low"}, "m-low"},
		{"above the top", &runtime.ReasoningConfig{Enabled: true, Effort: "ultra"}, "m-xhigh"},
		{"thinking off: lowest", &runtime.ReasoningConfig{}, "m-low"},
		{"budget maps to a level", &runtime.ReasoningConfig{Enabled: true, BudgetTokens: 2000}, "m-low"},
		{"enabled without level: medium", &runtime.ReasoningConfig{Enabled: true}, "m-high"},
	}
	for _, c := range cases {
		if got := pickVariant(levels, c.reasoning); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}
