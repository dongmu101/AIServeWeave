package httpapi_test

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	tunnelv1 "AIServeWeave/api/proto/tunnel/v1"
	"AIServeWeave/common/runtime"
	"AIServeWeave/common/tunnelwire"
	"AIServeWeave/service/aiServeWeaveGateway/httpapi"
	"AIServeWeave/service/aiServeWeaveGateway/internal/gatewaytest"
)

func postGemini(t *testing.T, url, path, body string) *http.Response {
	t.Helper()
	resp, err := http.Post(url+path, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	return resp
}

type geminiTestResponse struct {
	Candidates []struct {
		Content struct {
			Role  string `json:"role"`
			Parts []struct {
				Text         *string `json:"text"`
				Thought      bool    `json:"thought"`
				FunctionCall *struct {
					ID   string          `json:"id"`
					Name string          `json:"name"`
					Args json.RawMessage `json:"args"`
				} `json:"functionCall"`
			} `json:"parts"`
		} `json:"content"`
		FinishReason string `json:"finishReason"`
	} `json:"candidates"`
	UsageMetadata *struct {
		PromptTokenCount     int `json:"promptTokenCount"`
		CandidatesTokenCount int `json:"candidatesTokenCount"`
		TotalTokenCount      int `json:"totalTokenCount"`
	} `json:"usageMetadata"`
}

func decodeGemini(t *testing.T, resp *http.Response) geminiTestResponse {
	t.Helper()
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, want 200, body = %s", resp.StatusCode, body)
	}
	var out geminiTestResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decoding response: %v", err)
	}
	return out
}

// geminiEchoRequestHandler answers Chat by echoing the canonical request it
// received, including each tool's parameters and the sampling settings, so a
// test asserts on what crossed the tunnel.
func geminiEchoRequestHandler(req *tunnelv1.RequestHeaders, body [][]byte, reply func(*tunnelv1.AgentFrame) error) error {
	in, err := tunnelwire.UnmarshalChatRequest(req.GetPayload())
	if err != nil {
		return err
	}
	var lines []string
	lines = append(lines, "model="+in.Model)
	for _, tool := range in.Tools {
		lines = append(lines, "tool="+tool.Function.Name+" "+string(tool.Function.Parameters))
	}
	lines = append(lines, "tool_choice="+in.ToolChoice)
	if in.MaxTokens != nil {
		lines = append(lines, "max_tokens="+jsonText(*in.MaxTokens))
	}
	if in.Reasoning != nil {
		lines = append(lines, "reasoning="+jsonText(*in.Reasoning))
	}
	if in.ResponseFormat != nil {
		line := "response_format=" + in.ResponseFormat.Type
		if in.ResponseFormat.JSONSchema != nil {
			line += " " + string(in.ResponseFormat.JSONSchema.Schema)
		}
		lines = append(lines, line)
	}
	for _, m := range in.Messages {
		line := m.Role + ":" + m.Content
		for _, p := range m.ContentParts {
			switch {
			case p.ImageURL != nil:
				line += "[image:" + p.ImageURL.URL + "]"
			case p.File != nil:
				line += "[file:" + p.File.URL + "]"
			case p.Audio != nil:
				line += "[audio:" + p.Audio.Format + "]"
			default:
				line += "[text:" + p.Text + "]"
			}
		}
		if m.ToolCallID != "" {
			line += "[tool_call_id:" + m.ToolCallID + "]"
		}
		for _, c := range m.ToolCalls {
			line += "[call:" + c.ID + "/" + c.Function.Name + "/" + c.Function.Arguments + "]"
		}
		lines = append(lines, line)
	}
	payload, err := tunnelwire.MarshalChatResponse(runtime.ChatResponse{
		ID:           "chat-1",
		Model:        in.Model,
		Message:      runtime.ChatMessage{Role: "assistant", Content: strings.Join(lines, "\n")},
		FinishReason: "stop",
		Usage:        runtime.Usage{PromptTokens: 3, CompletionTokens: 5, TotalTokens: 8},
	})
	if err != nil {
		return err
	}
	return reply(gatewaytest.DataFrame(payload))
}

func jsonText(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestGeminiGenerateContentNonStreaming(t *testing.T) {
	srv, h := newServer(t, httpapi.Config{})
	connectNode(t, h, "node-a", "backend-1", chatCapableSnapshot("backend-1", "qwen3:8b"), chatHandler)

	// The model's own colon must survive: the action is split at the last one.
	out := decodeGemini(t, postGemini(t, srv.URL, "/v1beta/models/qwen3:8b:generateContent",
		`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`))
	if len(out.Candidates) != 1 {
		t.Fatalf("candidates = %+v, want one", out.Candidates)
	}
	c := out.Candidates[0]
	if c.Content.Role != "model" || len(c.Content.Parts) != 1 || c.Content.Parts[0].Text == nil || *c.Content.Parts[0].Text != "answer to: hello" {
		t.Errorf("content = %+v, want one model text part %q", c.Content, "answer to: hello")
	}
	if c.FinishReason != "STOP" {
		t.Errorf("finishReason = %q, want STOP", c.FinishReason)
	}
	if u := out.UsageMetadata; u == nil || u.PromptTokenCount != 3 || u.CandidatesTokenCount != 5 || u.TotalTokenCount != 8 {
		t.Errorf("usageMetadata = %+v, want 3/5/8", u)
	}
}

// TestGeminiRequestTranslates covers the request side in one round trip:
// snake_case and camelCase field names, the system instruction, Gemini's
// upper-case schema types, a single allowed function under mode ANY, the
// thinking budget, inline image data, and a function call without an id whose
// response is matched to it by name.
func TestGeminiRequestTranslates(t *testing.T) {
	srv, h := newServer(t, httpapi.Config{})
	connectNode(t, h, "node-a", "backend-1", chatCapableSnapshot("backend-1", "qwen3:8b"), geminiEchoRequestHandler)

	out := decodeGemini(t, postGemini(t, srv.URL, "/v1beta/models/qwen3:8b:generateContent", `{
		"system_instruction":{"parts":[{"text":"be brief"}]},
		"tools":[{"function_declarations":[{"name":"get_weather","description":"weather",
			"parameters":{"type":"OBJECT","properties":{"city_name":{"type":"STRING"},"type":{"type":"STRING"}},"required":["city_name"]}}]}],
		"tool_config":{"function_calling_config":{"mode":"ANY","allowed_function_names":["get_weather"]}},
		"generationConfig":{"maxOutputTokens":64,"thinkingConfig":{"thinkingBudget":2048}},
		"contents":[
			{"role":"user","parts":[{"text":"what is this"},{"inline_data":{"mime_type":"image/png","data":"AAAA"}}]},
			{"role":"model","parts":[{"text":"thinking","thought":true},{"functionCall":{"name":"get_weather","args":{"city_name":"Beijing","n":1.50}}}]},
			{"role":"user","parts":[{"functionResponse":{"name":"get_weather","response":{"output":"72F"}}}]}
		]}`))

	want := strings.Join([]string{
		"model=qwen3:8b",
		`tool=get_weather {"properties":{"city_name":{"type":"string"},"type":{"type":"string"}},"required":["city_name"],"type":"object"}`,
		`tool_choice={"function":{"name":"get_weather"},"type":"function"}`,
		"max_tokens=64",
		`reasoning={"Enabled":true,"Effort":"","BudgetTokens":2048}`,
		"system:be brief",
		"user:[text:what is this][image:data:image/png;base64,AAAA]",
		`assistant:[call:call_gemini_1/get_weather/{"city_name":"Beijing","n":1.50}]`,
		"tool:72F[tool_call_id:call_gemini_1]",
	}, "\n")
	got := *out.Candidates[0].Content.Parts[0].Text
	if got != want {
		t.Errorf("echoed request =\n%s\nwant\n%s", got, want)
	}
}

func TestGeminiResponseSchemaAndModelSuffix(t *testing.T) {
	srv, h := newServer(t, httpapi.Config{})
	connectNode(t, h, "node-a", "backend-1", chatCapableSnapshot("backend-1", "qwen3:8b"), geminiEchoRequestHandler)

	out := decodeGemini(t, postGemini(t, srv.URL, "/v1beta/models/qwen3:8b(high):generateContent", `{
		"generationConfig":{"responseMimeType":"application/json","responseSchema":{"type":"ARRAY","items":{"type":"STRING"}}},
		"contents":[{"parts":[{"text":"list"}]}]}`))
	got := *out.Candidates[0].Content.Parts[0].Text
	for _, want := range []string{
		"model=qwen3:8b",
		`reasoning={"Enabled":true,"Effort":"high","BudgetTokens":0}`,
		`response_format=json_schema {"items":{"type":"string"},"type":"array"}`,
		"user:list",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("echoed request =\n%s\nmissing %q", got, want)
		}
	}
}

func TestGeminiRendersFunctionCall(t *testing.T) {
	srv, h := newServer(t, httpapi.Config{})
	connectNode(t, h, "node-a", "backend-1", chatCapableSnapshot("backend-1", "qwen3:8b"), toolCallingHandler)

	out := decodeGemini(t, postGemini(t, srv.URL, "/v1beta/models/qwen3:8b:generateContent", `{
		"tools":[{"functionDeclarations":[{"name":"get_weather"}]}],
		"contents":[{"role":"user","parts":[{"text":"weather?"}]}]}`))
	parts := out.Candidates[0].Content.Parts
	if len(parts) != 1 || parts[0].FunctionCall == nil {
		t.Fatalf("parts = %+v, want one functionCall part", parts)
	}
	fc := parts[0].FunctionCall
	if fc.ID != "call_abc" || fc.Name != "get_weather" || string(fc.Args) != `{"city":"Beijing"}` {
		t.Errorf("functionCall = %+v, want call_abc/get_weather/{\"city\":\"Beijing\"}", fc)
	}
	if out.Candidates[0].FinishReason != "STOP" {
		t.Errorf("finishReason = %q, want STOP", out.Candidates[0].FinishReason)
	}
}

// readGeminiSSE collects the data payloads of an SSE response.
func readGeminiSSE(t *testing.T, resp *http.Response) []geminiTestResponse {
	t.Helper()
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, want 200, body = %s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Errorf("Content-Type = %q, want text/event-stream", ct)
	}
	var chunks []geminiTestResponse
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		data, ok := strings.CutPrefix(line, "data: ")
		if !ok {
			continue
		}
		var chunk geminiTestResponse
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			t.Fatalf("decoding %q: %v", data, err)
		}
		chunks = append(chunks, chunk)
	}
	return chunks
}

func TestGeminiStreamGenerateContentSSE(t *testing.T) {
	srv, h := newServer(t, httpapi.Config{})
	connectNode(t, h, "node-a", "backend-1", chatCapableSnapshot("backend-1", "qwen3:8b"), chatHandler)

	chunks := readGeminiSSE(t, postGemini(t, srv.URL, "/v1beta/models/qwen3:8b:streamGenerateContent?alt=sse",
		`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
	var text strings.Builder
	for _, c := range chunks {
		for _, p := range c.Candidates[0].Content.Parts {
			if p.Text != nil {
				text.WriteString(*p.Text)
			}
		}
	}
	if text.String() != "Hello" {
		t.Errorf("streamed text = %q, want Hello", text.String())
	}
	last := chunks[len(chunks)-1]
	if last.Candidates[0].FinishReason != "STOP" || last.UsageMetadata == nil {
		t.Errorf("last chunk = %+v, want finishReason STOP with usage", last)
	}
}

// TestGeminiStreamFunctionCall proves streamed argument fragments are sent as
// one whole functionCall in the final chunk.
func TestGeminiStreamFunctionCall(t *testing.T) {
	srv, h := newServer(t, httpapi.Config{})
	connectNode(t, h, "node-a", "backend-1", chatCapableSnapshot("backend-1", "qwen3:8b"), toolCallStreamHandler)

	chunks := readGeminiSSE(t, postGemini(t, srv.URL, "/v1beta/models/qwen3:8b:streamGenerateContent?alt=sse",
		`{"tools":[{"functionDeclarations":[{"name":"get_weather"}]}],"contents":[{"parts":[{"text":"weather?"}]}]}`))
	if len(chunks) != 1 {
		t.Fatalf("chunks = %d, want one final chunk", len(chunks))
	}
	parts := chunks[0].Candidates[0].Content.Parts
	if len(parts) != 1 || parts[0].FunctionCall == nil {
		t.Fatalf("parts = %+v, want one functionCall", parts)
	}
	if fc := parts[0].FunctionCall; fc.ID != "call_abc" || fc.Name != "get_weather" || string(fc.Args) != `{"city":"Beijing"}` {
		t.Errorf("functionCall = %+v", fc)
	}
	if u := chunks[0].UsageMetadata; u == nil || u.PromptTokenCount != 3 {
		t.Errorf("usageMetadata = %+v, want prompt 3", u)
	}
}

// TestGeminiStreamJSONArray covers streamGenerateContent without alt=sse,
// which Gemini answers with one JSON array.
func TestGeminiStreamJSONArray(t *testing.T) {
	srv, h := newServer(t, httpapi.Config{})
	connectNode(t, h, "node-a", "backend-1", chatCapableSnapshot("backend-1", "qwen3:8b"), chatHandler)

	resp := postGemini(t, srv.URL, "/v1beta/models/qwen3:8b:streamGenerateContent",
		`{"contents":[{"parts":[{"text":"hi"}]}]}`)
	defer resp.Body.Close()
	var chunks []geminiTestResponse
	if err := json.NewDecoder(resp.Body).Decode(&chunks); err != nil {
		t.Fatalf("decoding array: %v", err)
	}
	if len(chunks) != 3 || *chunks[0].Candidates[0].Content.Parts[0].Text != "Hel" || chunks[2].Candidates[0].FinishReason != "STOP" {
		t.Errorf("chunks = %+v, want Hel, lo, then a STOP chunk", chunks)
	}
}

func TestGeminiRejectsUnsupportedRequests(t *testing.T) {
	srv, h := newServer(t, httpapi.Config{})
	connectNode(t, h, "node-a", "backend-1", chatCapableSnapshot("backend-1", "qwen3:8b"), chatHandler)

	tests := []struct {
		name, path, body, want string
		status                 int
	}{
		{"built-in tool", "/v1beta/models/qwen3:8b:generateContent",
			`{"tools":[{"google_search":{}}],"contents":[{"parts":[{"text":"hi"}]}]}`, "tools[0].googleSearch", 400},
		{"several candidates", "/v1beta/models/qwen3:8b:generateContent",
			`{"generationConfig":{"candidateCount":2},"contents":[{"parts":[{"text":"hi"}]}]}`, "candidateCount", 400},
		{"cached content", "/v1beta/models/qwen3:8b:generateContent",
			`{"cachedContent":"cachedContents/1","contents":[{"parts":[{"text":"hi"}]}]}`, "cachedContent", 400},
		{"image output", "/v1beta/models/qwen3:8b:generateContent",
			`{"generationConfig":{"responseModalities":["IMAGE"]},"contents":[{"parts":[{"text":"hi"}]}]}`, "responseModalities", 400},
		{"orphan function response", "/v1beta/models/qwen3:8b:generateContent",
			`{"contents":[{"parts":[{"functionResponse":{"name":"f","response":{}}}]}]}`, "does not answer", 400},
		{"empty contents", "/v1beta/models/qwen3:8b:generateContent", `{"contents":[]}`, "contents", 400},
		{"count tokens", "/v1beta/models/qwen3:8b:countTokens", `{"contents":[]}`, "countTokens", 501},
		{"unknown action", "/v1beta/models/qwen3:8b:predict", `{}`, "predict", 404},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := postGemini(t, srv.URL, tt.path, tt.body)
			defer resp.Body.Close()
			var body struct {
				Error struct {
					Code    int    `json:"code"`
					Message string `json:"message"`
					Status  string `json:"status"`
				} `json:"error"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
				t.Fatalf("decoding error: %v", err)
			}
			if resp.StatusCode != tt.status || body.Error.Code != tt.status || body.Error.Status == "" {
				t.Errorf("status = %d, body = %+v, want %d", resp.StatusCode, body.Error, tt.status)
			}
			if !strings.Contains(body.Error.Message, tt.want) {
				t.Errorf("message = %q, want it to mention %q", body.Error.Message, tt.want)
			}
		})
	}
}

func TestGeminiUnknownModelIsNotFound(t *testing.T) {
	srv, h := newServer(t, httpapi.Config{})
	connectNode(t, h, "node-a", "backend-1", chatCapableSnapshot("backend-1", "qwen3:8b"), chatHandler)

	resp := postGemini(t, srv.URL, "/v1beta/models/gemini-2.5-pro:generateContent", `{"contents":[{"parts":[{"text":"hi"}]}]}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("status = %d, want 404", resp.StatusCode)
	}
}

func TestGeminiEmbedContent(t *testing.T) {
	srv, h := newServer(t, httpapi.Config{})
	connectNode(t, h, "node-a", "backend-1", chatCapableSnapshot("backend-1", "nomic-embed"), chatHandler)

	resp := postGemini(t, srv.URL, "/v1beta/models/nomic-embed:embedContent",
		`{"model":"models/nomic-embed","content":{"parts":[{"text":"hello"}]}}`)
	defer resp.Body.Close()
	var single struct {
		Embedding struct{ Values []float32 } `json:"embedding"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&single); err != nil {
		t.Fatalf("decoding: %v", err)
	}
	if len(single.Embedding.Values) != 2 || single.Embedding.Values[0] != 0.5 {
		t.Errorf("embedding = %+v, want [0.5 -0.25]", single.Embedding.Values)
	}

	resp = postGemini(t, srv.URL, "/v1beta/models/nomic-embed:batchEmbedContents",
		`{"requests":[{"model":"models/other","content":{"parts":[{"text":"a"}]}}]}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("batch with a different model: status = %d, want 400", resp.StatusCode)
	}
}

func TestGeminiModelList(t *testing.T) {
	srv, h := newServer(t, httpapi.Config{})
	connectNode(t, h, "node-a", "backend-1", chatCapableSnapshot("backend-1", "qwen3:8b"), chatHandler)

	resp, err := http.Get(srv.URL + "/v1beta/models")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var list struct {
		Models []struct {
			Name                       string   `json:"name"`
			SupportedGenerationMethods []string `json:"supportedGenerationMethods"`
		} `json:"models"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		t.Fatalf("decoding: %v", err)
	}
	if len(list.Models) != 1 || list.Models[0].Name != "models/qwen3:8b" {
		t.Errorf("models = %+v, want models/qwen3:8b", list.Models)
	}

	one, err := http.Get(srv.URL + "/v1beta/models/qwen3:8b")
	if err != nil {
		t.Fatal(err)
	}
	one.Body.Close()
	if one.StatusCode != http.StatusOK {
		t.Errorf("GET one model: status = %d, want 200", one.StatusCode)
	}
}

// TestGeminiAcceptsGoogleAPIKey covers the two ways Gemini clients present a
// key: the x-goog-api-key header and the key query parameter.
func TestGeminiAcceptsGoogleAPIKey(t *testing.T) {
	srv, h := newServer(t, httpapi.Config{APIKeys: []string{"secret"}})
	connectNode(t, h, "node-a", "backend-1", chatCapableSnapshot("backend-1", "qwen3:8b"), chatHandler)
	body := `{"contents":[{"parts":[{"text":"hi"}]}]}`

	send := func(path string, header string) int {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+path, strings.NewReader(body))
		if header != "" {
			req.Header.Set("x-goog-api-key", header)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if got := send("/v1beta/models/qwen3:8b:generateContent", "secret"); got != http.StatusOK {
		t.Errorf("x-goog-api-key: status = %d, want 200", got)
	}
	if got := send("/v1beta/models/qwen3:8b:generateContent?key=secret", ""); got != http.StatusOK {
		t.Errorf("?key=: status = %d, want 200", got)
	}
	if got := send("/v1beta/models/qwen3:8b:generateContent", "wrong"); got != http.StatusUnauthorized {
		t.Errorf("wrong key: status = %d, want 401", got)
	}
	// The Google header is only read on the Gemini routes.
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/chat/completions",
		strings.NewReader(`{"model":"qwen3:8b","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("x-goog-api-key", "secret")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("x-goog-api-key on Chat Completions: status = %d, want 401", resp.StatusCode)
	}
}

// TestGeminiServesClaudeCLIModels covers a model that publishes only
// Messages, as Claude CLI does: the Gemini front door reaches it through the
// native Messages bridge, streamed and not, instead of answering 404.
func TestGeminiServesClaudeCLIModels(t *testing.T) {
	events, _, _, _ := nativeScenario(2)
	for _, path := range []string{":generateContent", ":streamGenerateContent?alt=sse"} {
		t.Run(path, func(t *testing.T) {
			srv, h := newServer(t, httpapi.Config{Verifier: acceptingVerifier(), MessagesSessions: discardingStore{}})
			connectNode(t, h, "node-a", "backend-1", nativeSnapshot("backend-1", "claude-x", false), messagesEventsHandler(events, nil, nil))

			req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1beta/models/claude-x"+path,
				strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":[{"functionDeclarations":[{"name":"read"}]}]}`))
			req.Header.Set("x-goog-api-key", goodKey)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			var chunks []geminiTestResponse
			if strings.Contains(path, "alt=sse") {
				chunks = readGeminiSSE(t, resp)
			} else {
				chunks = []geminiTestResponse{decodeGemini(t, resp)}
			}
			var text strings.Builder
			var call *struct {
				ID   string          `json:"id"`
				Name string          `json:"name"`
				Args json.RawMessage `json:"args"`
			}
			for _, c := range chunks {
				for _, p := range c.Candidates[0].Content.Parts {
					if p.Thought {
						t.Errorf("thought part sent without includeThoughts: %+v", p)
					}
					if p.Text != nil {
						text.WriteString(*p.Text)
					}
					if p.FunctionCall != nil {
						call = p.FunctionCall
					}
				}
			}
			last := chunks[len(chunks)-1]
			if text.String() != "w0 w1 " || call == nil || call.ID != "toolu_1" || string(call.Args) != `{"path":"/a"}` {
				t.Fatalf("text=%q call=%+v, want the bridged text and the read call", text.String(), call)
			}
			if last.Candidates[0].FinishReason != "STOP" || last.UsageMetadata == nil || last.UsageMetadata.PromptTokenCount != 12 {
				t.Fatalf("last chunk = %+v, want STOP with usage", last)
			}
		})
	}
}
