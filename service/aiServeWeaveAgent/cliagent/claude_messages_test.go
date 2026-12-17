package cliagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"AIServeWeave/common/runtime"
)

const agentAlias = "7x-ops-Flash"

func TestAgentNativeMessages(t *testing.T) {
	r := agentRuntime(t, func(w http.ResponseWriter, req *http.Request) {
		raw, _ := io.ReadAll(req.Body)
		doc := object(raw)
		if str(doc, "model") != "deepseek-flash" || string(doc["stream"]) != "true" || req.Header.Get("Anthropic-Version") != "2023-06-01" || req.Header.Get("Anthropic-Beta") != "test" || req.Header.Get("Anthropic-Client") != "sample" {
			t.Error("selectors, stream or model not forwarded")
		}
		if !strings.Contains(string(doc["messages"]), "toolu_check") || !strings.HasPrefix(str(doc, "system"), "test instructions\n\n") || !strings.Contains(str(doc, "system"), "当前会话的模型 ID 是 **"+agentAlias+"**") {
			t.Error("native history changed")
		}
		w.Header().Set("Set-Cookie", "secret")
		w.Header().Set("Request-Id", "req-x")
		w.Header().Set("X-Secret", "test-private-key")
		writeAgentSSE(w, 3)
	})
	r.models = map[string]bool{agentAlias: true}
	req := runtime.MessagesRequest{TenantID: "tenant", KeyID: "key", Model: agentAlias, Native: true, BetaFeatures: "test", Headers: http.Header{"Anthropic-Client": {"sample"}}, JSON: json.RawMessage(`{"model":"other","max_tokens":20,"system":"test instructions","messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_check","content":"response"}]}]}`)}
	stream, err := r.Messages(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	first, err := stream.Recv()
	if err != nil || len(first.Header) != 0 || str(object(object(first.JSON)["message"]), "model") != agentAlias {
		t.Fatalf("bad first event %v %v", first, err)
	}
	for {
		ev, err := stream.Recv()
		if err == io.EOF {
			break
		}
		if err != nil || len(ev.Header) > 0 {
			t.Fatalf("later event %v: %v", ev, err)
		}
	}
	for _, change := range []func(*runtime.MessagesRequest){
		func(q *runtime.MessagesRequest) { q.Native = false },
		func(q *runtime.MessagesRequest) { q.KeyID = "" },
		func(q *runtime.MessagesRequest) { q.Model = "deepseek-flash" },
		func(q *runtime.MessagesRequest) { q.Headers = http.Header{"Authorization": {"Bearer other"}} },
		func(q *runtime.MessagesRequest) {
			q.JSON = json.RawMessage(`{"messages":[{}],"max_tokens":1,"base_url":"https://other"}`)
		},
	} {
		bad := req
		change(&bad)
		if s, err := r.Messages(t.Context(), bad); err == nil {
			_ = s.Close()
			t.Fatal("accepted invalid native request")
		}
	}
}

func TestAgentCallerTools(t *testing.T) {
	r := agentRuntime(t, func(w http.ResponseWriter, req *http.Request) {
		raw, _ := io.ReadAll(req.Body)
		body := object(raw)
		if !strings.Contains(string(body["system"]), agentAlias) || str(body, "model") != "deepseek-flash" || strings.Count(str(body, "system"), agentToolInstructions) != 1 {
			t.Error("missing caller-tool instructions or changed upstream model")
		}
		if str(object(body["tool_choice"]), "name") != "Bash" || str(object(body["tool_choice"]), "type") != "tool" || string(body["max_tokens"]) != "200" || !strings.Contains(string(raw), "doc.txt") {
			t.Error("tool choice, limit or file lost")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, ev := range []string{
			`{"type":"message_start","message":{"id":"msg","model":"deepseek-flash","usage":{"input_tokens":5}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"private"}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"deepseek-flash"}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","name":"Bash","id":"t1","input":{}}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"id\":"}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"1}"}}`,
			`{"type":"content_block_stop","index":1}`,
			`{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","name":"Bash","id":"t2","input":{}}}`,
			`{"type":"content_block_stop","index":2}`,
			`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":2}}`,
			`{"type":"message_stop"}`,
		} {
			fmt.Fprintf(w, "data: %s\n\n", ev)
		}
	})
	r.models = map[string]bool{agentAlias: true}
	maxTokens := 200
	req := runtime.ChatRequest{Model: agentAlias, MaxTokens: &maxTokens, Tools: []runtime.Tool{{Type: "function", Function: runtime.FunctionDefinition{Name: "Bash"}}}, ToolChoice: `{"type":"function","function":{"name":"Bash"}}`, Messages: []runtime.ChatMessage{{Role: "user", ContentParts: []runtime.ContentPart{{Type: "file", File: &runtime.ContentFile{URL: "data:text/plain;base64,aGk=", Filename: "doc.txt"}}}}}}
	res, err := r.Chat(t.Context(), req)
	if res.Message.ReasoningContent != "" || len(res.Message.ReasoningBlocks) > 0 {
		t.Error("private reasoning returned")
	}
	calls := res.Message.ToolCalls
	if err != nil || res.Usage.TotalTokens != 7 || res.Model != agentAlias || res.FinishReason != "tool_calls" || len(calls) != 2 || calls[0].ID != "t1" || calls[0].Function.Arguments != `{"id":1}` || calls[1].ID != "t2" || calls[1].Function.Arguments != "{}" {
		t.Fatalf("bad response %+v, error %v", res, err)
	}
	if req.Messages[0].ContentParts[0].Type != "file" {
		t.Error("mutated input")
	}
}

func TestAgentSharedAdmission(t *testing.T) {
	r := agentRuntime(t, func(w http.ResponseWriter, req *http.Request) { t.Error("unexpected upstream call") })
	r.models = map[string]bool{agentAlias: true}
	if r.Descriptor().MaxConcurrent != 8 {
		t.Fatal("wrong default")
	}
	for range 8 {
		free, err := r.limiter.Acquire()
		if err != nil {
			t.Fatal(err)
		}
		defer free()
	}
	req := runtime.MessagesRequest{TenantID: "t", KeyID: "k", Model: agentAlias, Native: true, JSON: json.RawMessage(`{"messages":[{"role":"user","content":"go"}],"max_tokens":10}`)}
	if _, err := r.Messages(t.Context(), req); !errors.Is(err, runtime.ErrConcurrencyLimit) {
		t.Fatal(err)
	}
	chat := chatRequest(agentAlias, "go")
	chat.ToolChoice = "none"
	if _, err := r.ChatStream(t.Context(), chat); !errors.Is(err, runtime.ErrConcurrencyLimit) {
		t.Fatal(err)
	}
}

func TestAgentDocumentBlocks(t *testing.T) {
	r := agentRuntime(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected upstream call") })
	r.cfg.BaseURL = runtime.DefaultBaseURL(runtime.KindClaudeCodeAgent)
	r.provider = providerFor(r.cfg)
	doc := map[string]json.RawMessage{}
	msg := json.RawMessage(`{"role":"user","content":[{"type":"tool_result","tool_use_id":"id1","content":[{"type":"document","source":{"type":"base64","media_type":"text/plain","data":"aGk="},"cache_control":{"type":"ephemeral"}}]},{"type":"image","source":{"type":"file","file_id":"img"}}]}`)
	if err := r.nativeDocuments(context.Background(), runtime.MessagesRequest{}, []json.RawMessage{msg}, doc); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"id1", "ephemeral", "hi", "file_id"} {
		if !strings.Contains(string(doc["messages"]), want) {
			t.Fatalf("missing %s", want)
		}
	}
	for _, bad := range []string{"data:image/png;base64,?", "data:text/plain;base64,aGk=", "file:///etc/hosts"} {
		if _, err := imageBlock(bad); err == nil {
			t.Error("accepted invalid image")
		}
	}
}

func TestAgentCallerToolsUpstreamError(t *testing.T) {
	r := agentRuntime(t, func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"type\":\"message_start\",\"message\":{\"id\":\"msg\",\"usage\":{\"input_tokens\":5}}}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\",\"message\":\"busy test-private-key\"}}\n\n")
	})
	r.models = map[string]bool{agentAlias: true}
	req := runtime.ChatRequest{Model: agentAlias, Tools: []runtime.Tool{{Type: "function", Function: runtime.FunctionDefinition{Name: "Bash"}}}, Messages: []runtime.ChatMessage{{Role: "user", Content: "hi"}}}
	_, err := r.Chat(t.Context(), req)
	var failure *runtime.RuntimeError
	if !errors.As(err, &failure) || failure.Code != runtime.ErrorUpstream || !errors.Is(err, ErrTurn) {
		t.Fatalf("error %v", err)
	}
	if detail := errors.Unwrap(err).Error(); !strings.Contains(detail, "overloaded_error") || strings.Contains(detail, "test-private-key") || strings.Contains(err.Error(), "overloaded") {
		t.Fatalf("detail %q", detail)
	}
}

func TestDirectIdentityPreservesSystemBlocks(t *testing.T) {
	r := agentRuntime(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected network request") })
	raw := json.RawMessage(`[{"type":"text","text":"caller","cache_control":{"type":"ephemeral"}}]`)
	doc := map[string]json.RawMessage{"system": raw}
	r.addDirectInstructions(doc, "deepseek-v4-pro-agent", "")
	if string(doc["system"]) != string(raw) {
		t.Fatal("changed system without an explicit alias")
	}
	r.addDirectInstructions(doc, agentAlias, "")
	var blocks []json.RawMessage
	if json.Unmarshal(doc["system"], &blocks) != nil || len(blocks) != 2 || string(blocks[0]) != string(raw[1:len(raw)-1]) || !strings.Contains(string(blocks[1]), agentAlias) || strings.Contains(string(blocks[1]), "Claude Code") {
		t.Fatal("incorrect direct identity or modified caller block")
	}
}

func TestNativePublicBlocks(t *testing.T) {
	r := agentRuntime(t, func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, data := range []string{
			`{"type":"message_start","message":{"id":"msg","model":"deepseek-flash","reasoning_content":"private","content":[]}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"private"}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"private"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"content_block_start","index":1,"content_block":{"type":"redacted_thinking","data":"private"}}`,
			`{"type":"content_block_stop","index":1}`,
			`{"type":"content_block_start","index":2,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","index":2,"delta":{"type":"text_delta","text":"visible","reasoning_content":"private"}}`,
			`{"type":"content_block_stop","index":2}`,
			`{"type":"provider_debug","model":"private"}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":9}}`,
			`{"type":"message_stop"}`,
		} {
			fmt.Fprintf(w, "data: %s\n\n", data)
		}
	})
	r.models = map[string]bool{agentAlias: true}
	stream, err := r.Messages(t.Context(), runtime.MessagesRequest{Model: agentAlias, PublicModel: "catalog-id", Native: true, TenantID: "tenant", KeyID: "key", JSON: json.RawMessage(`{"messages":[{"role":"user","content":"test"}],"max_tokens":50}`)})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	var result strings.Builder
	for {
		ev, err := stream.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		result.Write(ev.JSON)
	}
	out := result.String()
	for _, bad := range []string{"private", "deepseek-flash", "thinking", "provider_debug", agentAlias} {
		if strings.Contains(out, bad) {
			t.Errorf("unexpected %s in %s", bad, out)
		}
	}
	if strings.Count(out, `"index":0`) != 3 || !strings.Contains(out, "visible") || !strings.Contains(out, "catalog-id") || !strings.Contains(out, `"output_tokens":9`) {
		t.Fatal(out)
	}
}

func TestAgentMessagesSafeguards(t *testing.T) {
	const policy = `[{"type":"dangerous_tool_use","classifier_context":{"opaque":"policy"}}]`
	const verdict = `[{"type":"dangerous_tool_use","status":{"type":"available","tool_uses":{"toolu_1":{"outcome":"flagged"}}}}]`
	r := agentRuntime(t, func(w http.ResponseWriter, req *http.Request) {
		raw, _ := io.ReadAll(req.Body)
		doc := object(raw)
		if doc["system"] != nil || string(doc["safeguards"]) != policy || req.Header.Get("Anthropic-Beta") != "test" || str(doc, "model") != "deepseek-flash" {
			t.Error("upstream policy, beta or model changed")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: "+`{"type":"message_start","message":{"id":"msg_1"}}`+"\n\n"+
			"data: "+`{"type":"message_delta","delta":{"stop_reason":"end_turn","safeguard_results":`+verdict+`}}`+"\n\n"+
			"data: "+`{"type":"message_stop"}`+"\n\n")
	})
	r.models = map[string]bool{agentAlias: true}
	req := runtime.MessagesRequest{TenantID: "t", KeyID: "k", Model: agentAlias, BetaFeatures: "test", JSON: json.RawMessage(`{"max_tokens":10,"messages":[{"role":"user","content":"hi"}],"tools":[{"name":"Read","input_schema":{"type":"object"}}],"safeguards":` + policy + `}`)}
	if r.capabilities().Require(runtime.CapabilityMessagesSafeguards) == nil {
		t.Fatal("unexpected default support")
	}
	reject := func(q runtime.MessagesRequest) {
		t.Helper()
		if stream, err := r.Messages(t.Context(), q); err == nil {
			stream.Close()
			t.Fatal("unexpected dispatch")
		}
	}
	reject(req)
	r.cfg.SupportsSafeguards = true
	if err := r.capabilities().Require(runtime.CapabilityMessagesSafeguards); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"[]", "null", "[{}]"} {
		q := req
		q.JSON = json.RawMessage(strings.Replace(string(q.JSON), policy, bad, 1))
		reject(q)
	}
	stream, err := r.Messages(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	var got string
	for {
		ev, err := stream.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if delta := object(object(ev.JSON)["delta"]); delta != nil {
			got = string(delta["safeguard_results"])
		}
	}
	if got != verdict {
		t.Fatalf("changed upstream verdict: %s", got)
	}
}

func TestDeepSeekPrivateToolReplay(t *testing.T) {
	r := agentRuntime(t, func(w http.ResponseWriter, q *http.Request) {
		raw, _ := io.ReadAll(q.Body)
		doc := object(raw)
		if str(object(doc["thinking"]), "type") != "enabled" {
			t.Error("missing thinking policy")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if strings.Contains(string(raw), "tool_result") {
			if !strings.Contains(string(raw), "fixture-signature") {
				t.Error("lost private block")
			}
			writeAgentSSE(w, 3)
			return
		}
		for _, s := range []string{
			`{"type":"message_start","message":{"id":"test"}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"private","signature":"fixture-signature"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"tool_1","name":"Read","input":{}}}`,
			`{"type":"content_block_stop","index":1}`,
			`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":5}}`,
			`{"type":"message_stop"}`,
		} {
			fmt.Fprintf(w, "data: %s\n\n", s)
		}
	})
	r.models = map[string]bool{agentAlias: true}
	cfg := r.cfg
	cfg.DeepSeek.Thinking = "enabled"
	cfg.DeepSeek.ToolContinuity = true
	if providerFor(cfg).prepare != nil || cfg.Validate() == nil {
		t.Fatal("other provider inherited DeepSeek options")
	}
	cfg.BaseURL = runtime.DefaultBaseURL(runtime.KindClaudeCodeAgent)
	r.provider = providerFor(cfg) // Keep the actual HTTP transport on the fixture.
	for _, extra := range []string{"", `,{"role":"assistant","content":[{"type":"tool_use","id":"tool_1","name":"Read","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"tool_1","content":"ok"}]}`} {
		req := runtime.MessagesRequest{Native: true, Model: agentAlias, TenantID: "tenant", KeyID: "key", JSON: json.RawMessage(`{"max_tokens":50,"messages":[{"role":"user","content":"read"}` + extra + `]}`)}
		stream, err := r.Messages(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		for {
			event, err := stream.Recv()
			if err == io.EOF {
				break
			}
			if err != nil || strings.Contains(string(event.JSON), "fixture-signature") || strings.Contains(string(event.JSON), "private") {
				t.Fatalf("unsafe public event or error: %v", err)
			}
		}
		stream.Close()
	}
}

func TestAgentNativeToolHistoryRejection(t *testing.T) {
	for _, tc := range []struct {
		status int
		want   runtime.ErrorCode
	}{
		{400, runtime.ErrorInvalidConfig},
		{422, runtime.ErrorInvalidConfig},
		{500, runtime.ErrorUpstream},
	} {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			r := agentRuntime(t, func(w http.ResponseWriter, q *http.Request) {
				raw, _ := io.ReadAll(q.Body)
				if strings.Count(string(raw), "changed_id") != 2 || str(object(object(raw)["thinking"]), "type") != "enabled" {
					t.Error("tool IDs or thinking policy changed")
				}
				http.Error(w, "private upstream details", tc.status)
			})
			r.models = map[string]bool{agentAlias: true}
			cfg := r.cfg
			cfg.BaseURL = runtime.DefaultBaseURL(runtime.KindClaudeCodeAgent)
			cfg.DeepSeek.ToolContinuity = true
			cfg.DeepSeek.Thinking = "auto"
			r.provider = providerFor(cfg)
			req := runtime.MessagesRequest{Native: true, Model: agentAlias, TenantID: "tenant", KeyID: "key", JSON: json.RawMessage(`{
				"max_tokens":2048,"thinking":{"type":"enabled","budget_tokens":1024},
				"messages":[{"role":"user","content":"read"},
				{"role":"assistant","content":[{"type":"tool_use","id":"changed_id","name":"Read","input":{}}]},
				{"role":"user","content":[{"type":"tool_result","tool_use_id":"changed_id","content":"ok"}]}]}`)}
			stream, err := r.Messages(t.Context(), req)
			if err != nil {
				t.Fatal(err)
			}
			defer stream.Close()
			_, err = stream.Recv()
			var failure *runtime.RuntimeError
			if !errors.As(err, &failure) || failure.Code != tc.want || strings.Contains(err.Error(), "private upstream details") {
				t.Fatalf("want safe %s, got %v", tc.want, err)
			}
		})
	}
}

func TestAgentToolInstructionsStableAcrossTurns(t *testing.T) {
	r := agentRuntime(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected network request") })
	var first string
	for _, history := range []string{
		`[{"role":"user","content":"inspect callers"}]`,
		`[{"role":"user","content":"inspect callers"},{"role":"assistant","content":[{"type":"tool_use","id":"r","name":"Read","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"r","content":"source"}]}]`,
	} {
		doc := object([]byte(`{"system":"Do not edit.","tools":[{"name":"Read","input_schema":{"type":"object"}}]}`))
		doc["messages"] = json.RawMessage(history)
		r.addDirectInstructions(doc, agentAlias, "")
		system := str(doc, "system")
		if !strings.HasPrefix(system, "Do not edit.\n\n") || !strings.Contains(system, agentAlias) ||
			strings.Count(system, codingGuidance) != 1 || strings.Count(system, toolRecovery) != 1 {
			t.Fatal("lost caller instructions or duplicated tool guidance")
		}
		if (first != "" && system != first) || string(doc["messages"]) != history {
			t.Fatal("tool history changed the system prefix or was rewritten")
		}
		first = system
	}
}

func TestAgentRecoveryInstructions(t *testing.T) {
	r := agentRuntime(t, func(w http.ResponseWriter, req *http.Request) {
		raw, _ := io.ReadAll(req.Body)
		doc := object(raw)
		var system []map[string]json.RawMessage
		if json.Unmarshal(doc["system"], &system) != nil || len(system) != 2 ||
			str(system[0], "text") != "Never retry." || system[0]["cache_control"] == nil ||
			str(system[1], "text") != agentToolInstructions {
			t.Errorf("expected original system and tool guidance without identity: %s", doc["system"])
		}
		writeAgentSSE(w, 3)
	})
	const model = "deepseek-v4-pro-agent"
	r.models = map[string]bool{model: true}
	req := runtime.MessagesRequest{Native: true, KeyID: "key", TenantID: "tenant", Model: model, JSON: json.RawMessage(`{
		"max_tokens":128,"system":[{"type":"text","text":"Never retry.","cache_control":{"type":"ephemeral"}}],
		"tools":[{"name":"Lookup","input_schema":{"type":"object"}}],
		"messages":[{"role":"user","content":"lookup"}]}`)}
	stream, err := r.Messages(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	for {
		_, err = stream.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, input := range []string{`{}`, `{"tools":[]}`, `{"tools":[{"name":"Read"}],"tool_choice":{"type":"none"}}`} {
		doc := object([]byte(input))
		r.addDirectInstructions(doc, model, "")
		if doc["system"] != nil {
			t.Errorf("unexpected instructions for %s", input)
		}
	}
	for _, enabled := range []bool{false, true} {
		spec := *r.spec
		spec.WorkspaceTools = enabled
		prompt, err := buildPrompt(&spec, chatRequest(agentAlias, "check"), antigravityOutput{})
		if err != nil || strings.Contains(prompt, toolRecovery) != enabled || strings.Contains(prompt, codingGuidance) != enabled {
			t.Errorf("workspace tools=%v: %v, %s", enabled, err, prompt)
		}
	}
}
