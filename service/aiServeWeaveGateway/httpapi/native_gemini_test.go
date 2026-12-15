package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"AIServeWeave/common/runtime"
)

// geminiNative converts a Gemini request body to the native Messages document
// the Claude CLI path would send.
func geminiNative(t *testing.T, body string) (anthropicMessagesRequest, error) {
	t.Helper()
	var req geminiGenerateRequest
	if err := json.Unmarshal([]byte(body), &req); err != nil {
		t.Fatal(err)
	}
	conv, err := req.toRuntime("claude-x")
	if err != nil {
		t.Fatal(err)
	}
	chat, err := geminiNativeChat(conv.chat, false)
	if err != nil {
		return anthropicMessagesRequest{}, err
	}
	return chat.toNativeMessages()
}

// TestGeminiNativeValidation checks what a Claude CLI model refuses, in
// Gemini's field names, before any CLI is started.
func TestGeminiNativeValidation(t *testing.T) {
	text := `"contents":[{"role":"user","parts":[{"text":"hi"}]}]`
	for _, tc := range []struct{ name, body, want string }{
		{"text", `{` + text + `}`, ""},
		{"gemini cli sampling defaults", `{"generationConfig":{"temperature":0,"topP":1,"thinkingConfig":{"includeThoughts":true,"thinkingBudget":-1}},` + text + `}`, ""},
		{"top p", `{"generationConfig":{"topP":0.5},` + text + `}`, "topP"},
		{"hot temperature", `{"generationConfig":{"temperature":1.5},` + text + `}`, "temperature"},
		{"stop sequences", `{"generationConfig":{"stopSequences":["x"]},` + text + `}`, "stopSequences"},
		{"json output", `{"generationConfig":{"responseMimeType":"application/json"},` + text + `}`, "responseMimeType"},
		{"forced function", `{"tools":[{"functionDeclarations":[{"name":"f"}]}],"toolConfig":{"functionCallingConfig":{"mode":"ANY"}},` + text + `}`, "mode AUTO"},
		{"image", `{"contents":[{"parts":[{"text":"what"},{"inlineData":{"mimeType":"image/png","data":"AAAA"}}]}]}`, "text parts only"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := geminiNative(t, tc.body)
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

// TestGeminiNativeKeepsActiveToolLoop checks that a tool continuation reaches
// the CLI as exact tool_use and tool_result blocks with the CLI's own id.
func TestGeminiNativeKeepsActiveToolLoop(t *testing.T) {
	native, err := geminiNative(t, `{
		"systemInstruction":{"parts":[{"text":"be brief"}]},
		"tools":[{"functionDeclarations":[{"name":"read","parametersJsonSchema":{"type":"object"}}]}],
		"contents":[
			{"role":"user","parts":[{"text":"read a"}]},
			{"role":"model","parts":[{"functionCall":{"id":"toolu_aisw_1","name":"read","args":{"path":"a"}}}]},
			{"role":"user","parts":[{"functionResponse":{"id":"toolu_aisw_1","name":"read","response":{"output":"42"}}}]}
		]}`)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(native.Messages)
	for _, want := range []string{`"type":"tool_use","id":"toolu_aisw_1","name":"read","input":{"path":"a"}`, `"type":"tool_result","tool_use_id":"toolu_aisw_1","content":"42"`} {
		if !strings.Contains(string(got), want) {
			t.Errorf("messages = %s, missing %s", got, want)
		}
	}
	if string(native.System) != `"be brief"` || len(native.Tools) != 1 {
		t.Errorf("system = %s tools = %+v", native.System, native.Tools)
	}
}

func geminiChunks(t *testing.T, body string) []geminiResponse {
	t.Helper()
	var out []geminiResponse
	for _, line := range strings.Split(body, "\n") {
		data, ok := strings.CutPrefix(strings.TrimRight(line, "\r"), "data: ")
		if !ok {
			continue
		}
		var chunk geminiResponse
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			t.Fatalf("decoding %q: %v", data, err)
		}
		out = append(out, chunk)
	}
	return out
}

var geminiNativeEvents = []string{
	`{"type":"message_start","message":{"id":"msg-test"}}`,
	`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
	`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"hmm"}}`,
	`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig"}}`,
	`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`,
	`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"checking"}}`,
	`{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"toolu_aisw_1","name":"read","input":{ }}}`,
	`{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"path\":"}}`,
	`{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"\"a\"}"}}`,
	`{"type":"content_block_start","index":3,"content_block":{"type":"tool_use","id":"toolu_aisw_2","name":"ping","input":{}}}`,
}

// TestGeminiNativeStream renders a native stream as Gemini SSE: text at once,
// thinking only when asked for, every function call whole in the last chunk.
func TestGeminiNativeStream(t *testing.T) {
	for _, include := range []bool{false, true} {
		w := httptest.NewRecorder()
		o := &nativeGeminiOutput{w: w, model: "claude-x", includeThoughts: include, stream: &geminiStreamWriter{w: w, sse: true}}
		for _, event := range geminiNativeEvents {
			if err := o.event(decodeNativeEvent(t, event)); err != nil {
				t.Fatal(err)
			}
		}
		o.finish(map[string]any{"id": "msg-test", "stop_reason": "tool_use"}, nil, runtime.Usage{PromptTokens: 3, CompletionTokens: 7, TotalTokens: 10}, true)
		chunks := geminiChunks(t, w.Body.String())
		text, thought := "", ""
		for _, c := range chunks[:len(chunks)-1] {
			for _, p := range c.Candidates[0].Content.Parts {
				if p.Thought {
					thought += *p.Text
				} else if p.Text != nil {
					text += *p.Text
				}
			}
		}
		last := chunks[len(chunks)-1]
		parts := last.Candidates[0].Content.Parts
		if text != "checking" || (thought == "hmm") != include || last.Candidates[0].FinishReason != "STOP" || last.UsageMetadata == nil || last.UsageMetadata.TotalTokenCount != 10 {
			t.Fatalf("include=%t text=%q thought=%q last=%+v", include, text, thought, last)
		}
		if len(parts) != 2 || parts[0].FunctionCall.ID != "toolu_aisw_1" || string(parts[0].FunctionCall.Args) != `{"path":"a"}` || parts[1].FunctionCall.Name != "ping" || string(parts[1].FunctionCall.Args) != "{}" {
			t.Fatalf("final parts = %s", jsonText(parts))
		}
		if last.ResponseID != "msg-test" {
			t.Fatalf("responseId = %q, want msg-test", last.ResponseID)
		}
	}
}

// TestGeminiNativeJSONArrayAndKeepAlive covers the JSON-array framing: a
// heartbeat is an empty chunk inside the array, and the array is closed.
func TestGeminiNativeJSONArrayAndKeepAlive(t *testing.T) {
	w := httptest.NewRecorder()
	o := &nativeGeminiOutput{w: w, model: "claude-x", stream: &geminiStreamWriter{w: w}}
	if err := o.keepAlive(); err != nil {
		t.Fatal(err)
	}
	if err := o.event(decodeNativeEvent(t, `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hi"}}`)); err != nil {
		t.Fatal(err)
	}
	o.finish(map[string]any{"stop_reason": "max_tokens"}, nil, runtime.Usage{}, true)
	var chunks []geminiResponse
	if err := json.Unmarshal(w.Body.Bytes(), &chunks); err != nil {
		t.Fatalf("body %q is not a JSON array: %v", w.Body.String(), err)
	}
	if len(chunks) != 3 || len(chunks[0].Candidates[0].Content.Parts) != 0 || chunks[2].Candidates[0].FinishReason != "MAX_TOKENS" {
		t.Fatalf("chunks = %s", jsonText(chunks))
	}
}

func TestGeminiNativeFailure(t *testing.T) {
	w := httptest.NewRecorder()
	o := &nativeGeminiOutput{w: w, stream: &geminiStreamWriter{w: w, sse: true}}
	o.fail(503, "api_error", "session_unavailable", "session unavailable")
	var body geminiErrorBody
	if json.Unmarshal(w.Body.Bytes(), &body) != nil || w.Code != 503 || body.Error.Status != "UNAVAILABLE" {
		t.Fatalf("status=%d body=%s, want a 503 Gemini error", w.Code, w.Body.String())
	}

	w = httptest.NewRecorder()
	o = &nativeGeminiOutput{w: w, stream: &geminiStreamWriter{w: w, sse: true}}
	_ = o.keepAlive()
	o.fail(502, "api_error", "upstream_protocol", "stream failed")
	if !strings.Contains(w.Body.String(), `"status":"UNAVAILABLE"`) || strings.Contains(w.Body.String(), `"finishReason"`) {
		t.Fatalf("body=%s, want an error element and no finish", w.Body.String())
	}
}

func jsonText(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestGeminiNativeStreamRejectsTruncatedToolInput(t *testing.T) {
	w := httptest.NewRecorder()
	o := &nativeGeminiOutput{w: w, stream: &geminiStreamWriter{w: w, sse: true}}
	for _, data := range []string{
		`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"first","name":"read","input":{}}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"path\":"}}`,
		`{"type":"content_block_stop","index":0}`,
	} {
		if err := o.event(decodeNativeEvent(t, data)); err != nil {
			t.Fatal(err)
		}
	}
	o.finish(map[string]any{"stop_reason": "tool_use"}, nil, runtime.Usage{}, true)
	if w.Code != 502 || strings.Contains(w.Body.String(), "functionCall") {
		t.Fatalf("truncated input became a tool call: %d %s", w.Code, w.Body.String())
	}
}
