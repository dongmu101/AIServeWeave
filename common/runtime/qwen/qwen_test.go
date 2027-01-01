package qwen

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"AIServeWeave/common/runtime"
)

const testKey = "sk-test-secret-key"

// fake is a TLS stand-in for Model Studio. handle sees every request with its
// body already read.
// fake 是百炼的 TLS 替身。handle 能看到每个请求，其请求体已经读出。
type fake struct {
	*httptest.Server
	mu     sync.Mutex
	calls  []call
	handle func(w http.ResponseWriter, c call)
}

type call struct {
	Method, Path string
	Header       http.Header
	Body         string
}

func newFake(t *testing.T, handle func(http.ResponseWriter, call)) *fake {
	t.Helper()
	f := &fake{handle: handle}
	f.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		c := call{r.Method, r.URL.Path, r.Header.Clone(), string(body)}
		f.mu.Lock()
		f.calls = append(f.calls, c)
		f.mu.Unlock()
		if c.Path == "/compatible-mode/v1/models" && c.Method == http.MethodGet {
			reply(w, 200, `{"object":"list","data":[{"id":"qwen-plus"},{"id":"qwen-plus"},{"id":"text-embedding-v4"},{"id":"qwen3-rerank"},{"id":"qwen-image-2.0-pro"},{"id":"wan2.7-t2v"},{"id":"qwen3-tts-flash"},{"id":"qwen-vl-ocr"}]}`)
			return
		}
		f.handle(w, c)
	}))
	t.Cleanup(f.Close)
	return f
}

func reply(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

// served returns the requests other than model listings.
// served 返回除列出模型之外的请求。
func (f *fake) served() []call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(f.calls), func(c call) bool { return c.Path == "/compatible-mode/v1/models" })
}

func (f *fake) runtime(t *testing.T, edit func(*runtime.Config)) *Runtime {
	t.Helper()
	cfg := runtime.Config{ID: "bailian", Kind: runtime.KindQwen, BaseURL: f.URL + compatiblePath, APIKey: testKey}
	if edit != nil {
		edit(&cfg)
	}
	rt, err := New(cfg, runtime.Dependencies{HTTPClient: f.Client()})
	if err != nil {
		t.Fatal(err)
	}
	r := rt.(*Runtime)
	download := *f.Client()
	download.CheckRedirect = r.download.CheckRedirect
	r.download = &download
	t.Cleanup(func() { _ = r.Close() })
	if _, err := r.Discover(context.Background()); err != nil {
		t.Fatal(err)
	}
	return r
}

func declare(models ...string) func(*runtime.Config) {
	return func(c *runtime.Config) { c.Models = models }
}

func sameJSON(t *testing.T, got, want string) {
	t.Helper()
	var g, w any
	if err := json.Unmarshal([]byte(got), &g); err != nil {
		t.Fatalf("not JSON: %s", got)
	}
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(g, w) {
		t.Errorf("body\n got %s\nwant %s", got, want)
	}
}

func wantCode(t *testing.T, err error, code runtime.ErrorCode) *runtime.RuntimeError {
	t.Helper()
	var rerr *runtime.RuntimeError
	if !errors.As(err, &rerr) || rerr.Code != code {
		t.Fatalf("err = %v, want code %s", err, code)
	}
	if strings.Contains(err.Error(), testKey) {
		t.Errorf("the error carries the key: %v", err)
	}
	if rerr.RuntimeID != "bailian" || rerr.Kind != runtime.KindQwen || rerr.Operation == "" {
		t.Errorf("the error lacks identity: %+v", rerr)
	}
	return rerr
}

func TestDiscoverClassifiesModels(t *testing.T) {
	f := newFake(t, nil)
	supported := func(m runtime.Model) []string {
		var out []string
		for c, ev := range m.Capabilities {
			if ev.Level == runtime.SupportSupported {
				out = append(out, string(c))
			}
		}
		slices.Sort(out)
		return out
	}
	chat := []string{"chat", "chat_stream", "tools"}
	check := func(r *Runtime, want map[string][]string) runtime.Discovery {
		t.Helper()
		d, err := r.Discover(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		got := map[string][]string{}
		for _, m := range d.Models {
			got[m.ID] = supported(m)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("models\n got %v\nwant %v", got, want)
		}
		return d
	}

	// A catalogue never offers paid media on its own, nor speech models.
	// 目录从不自行提供付费的媒体模型，也不提供语音模型。
	check(f.runtime(t, nil), map[string][]string{"qwen-plus": chat, "text-embedding-v4": {"embeddings"}, "qwen3-rerank": {"rerank"}})

	media := []string{"image_edit", "image_generation"}
	d := check(f.runtime(t, declare("qwen-plus", "qwen-image-2.0", "wan2.7-image-pro", "wan2.7-i2v-2026-04-25", "qwen-vl-ocr", "wanx2.1-t2i-turbo")), map[string][]string{
		"qwen-plus": chat, "qwen-image-2.0": media, "wan2.7-image-pro": media, "wan2.7-i2v-2026-04-25": {"video_generation"}, "qwen-vl-ocr": chat,
	})
	if len(d.Warnings) != 1 || !strings.Contains(d.Warnings[0], "wanx2.1-t2i-turbo") {
		t.Errorf("warnings = %q", d.Warnings)
	}

	// Media this adapter has no client for is never taken for a chat model.
	// 本适配器没有客户端的媒体模型绝不能被当作聊天模型。
	d2 := check(f.runtime(t, declare("happywan", "wan3.0-video-prime", "happyhorse-1.1-t2v")), map[string][]string{
		"happywan": {"video_generation"}, "wan3.0-video-prime": {"video_generation"},
	})
	if len(d2.Warnings) != 1 || !strings.Contains(d2.Warnings[0], "happyhorse-1.1-t2v") {
		t.Errorf("warnings = %q", d2.Warnings)
	}

	// Workflows must never be routed here.
	// 工作流绝不能路由到这里。
	if d.Capabilities.Require(runtime.CapabilityWorkflowExecution) == nil {
		t.Error("workflow_execution was published")
	}

	// A proxy base URL has no known native address.
	// 代理 base URL 没有已知的原生接口地址。
	proxied := newFake(t, nil)
	proxied.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { reply(w, 404, `{}`) })
	r := proxied.runtime(t, func(c *runtime.Config) {
		c.BaseURL = proxied.URL + "/v1"
		c.Models = []string{"qwen-plus", "text-embedding-v4", "qwen3-rerank", "qwen-image-2.0"}
	})
	check(r, map[string][]string{"qwen-plus": chat, "text-embedding-v4": {"embeddings"}})
}

// HappyWan is not served on the shared DashScope domains, so a node there
// says what to change instead of offering a model that always fails.
//
// 共用的 DashScope 域名不提供 HappyWan，因此使用它们的节点会说明应如何修改，而不是提供
// 一个必然失败的模型。
func TestHappyWanNeedsAWorkspaceDomain(t *testing.T) {
	f := newFake(t, nil)
	// Every host is answered by the fake, so nothing leaves this machine.
	// 每个主机名都由模拟服务作答，因此不会有请求离开本机。
	transport := f.Client().Transport.(*http.Transport).Clone()
	transport.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", f.Listener.Addr().String())
	}
	transport.TLSClientConfig.InsecureSkipVerify = true
	for base, want := range map[string]bool{
		"": false, "https://dashscope.aliyuncs.com/compatible-mode/v1": false, "https://dashscope-intl.aliyuncs.com/compatible-mode/v1": false,
		"https://cn-hongkong.dashscope.aliyuncs.com/compatible-mode/v1": false,
		"https://ws-1.cn-beijing.maas.aliyuncs.com/compatible-mode/v1":  true, "https://proxy.example.com/compatible-mode/v1": true,
	} {
		r, err := New(runtime.Config{ID: "bailian", Kind: runtime.KindQwen, BaseURL: base, APIKey: testKey, Models: []string{"happywan", "wan3.0-video-prime"}},
			runtime.Dependencies{HTTPClient: &http.Client{Transport: transport}})
		if err != nil {
			t.Fatal(err)
		}
		d, err := r.Discover(context.Background())
		_ = r.Close()
		if err != nil {
			t.Fatal(err)
		}
		got := slices.ContainsFunc(d.Models, func(m runtime.Model) bool { return m.ID == "happywan" })
		warned := slices.ContainsFunc(d.Warnings, func(w string) bool {
			return strings.Contains(w, "happywan") && strings.Contains(w, "maas.aliyuncs.com")
		})
		if got != want || warned == want || len(d.Models) == 0 {
			t.Errorf("%q: happywan published = %v, warnings = %q", base, got, d.Warnings)
		}
	}
}

func TestDiscoverHonoursOverrides(t *testing.T) {
	f := newFake(t, nil)
	r := f.runtime(t, func(c *runtime.Config) {
		c.Models = []string{"qwen-vl-max", "qwen-image-2.0"}
		c.CapabilityOverrides = map[runtime.Capability]runtime.SupportLevel{
			runtime.CapabilityVision: runtime.SupportSupported, runtime.CapabilityImageEdit: runtime.SupportUnsupported,
		}
	})
	if err := r.base.CapabilitiesFor("qwen-vl-max").Require(runtime.CapabilityVision); err != nil {
		t.Error(err)
	}
	image := r.base.CapabilitiesFor("qwen-image-2.0")
	if image.Require(runtime.CapabilityVision) == nil || image.Require(runtime.CapabilityImageEdit) == nil || image.Require(runtime.CapabilityImageGeneration) != nil {
		t.Errorf("image capabilities = %v", image)
	}
}

func TestChat(t *testing.T) {
	// None of these may reach Alibaba Cloud.
	// 以下任何一项都不得到达阿里云。
	t.Setenv("OPENAI_API_KEY", "sk-openai-env")
	t.Setenv("OPENAI_BASE_URL", "https://elsewhere.invalid/v1")
	t.Setenv("OPENAI_ORG_ID", "org-env")
	t.Setenv("OPENAI_PROJECT_ID", "proj-env")
	f := newFake(t, func(w http.ResponseWriter, c call) {
		reply(w, 200, `{"id":"c1","model":"qwen-plus","created":1700000000,"object":"chat.completion","choices":[{"index":0,"finish_reason":"tool_calls",
			"message":{"role":"assistant","content":"hi","reasoning_content":"think","tool_calls":[{"id":"t1","type":"function","function":{"name":"f","arguments":"{\"a\":1}"}}]}}],
			"usage":{"prompt_tokens":100,"completion_tokens":20,"total_tokens":120,"prompt_tokens_details":{"cached_tokens":40},"completion_tokens_details":{"reasoning_tokens":5}}}`)
	})
	r := f.runtime(t, func(c *runtime.Config) {
		c.Headers = map[string]string{"X-DashScope-WorkSpace": "ws-1"}
		c.CapabilityOverrides = map[runtime.Capability]runtime.SupportLevel{runtime.CapabilityVision: runtime.SupportSupported, runtime.CapabilityStructuredOutput: runtime.SupportSupported}
	})
	temperature, seed, maxTokens := 0.0, int64(7), 64
	resp, err := r.Chat(context.Background(), runtime.ChatRequest{
		Model: "qwen-plus", Temperature: &temperature, Seed: &seed, MaxTokens: &maxTokens, Stop: []string{"END"},
		ToolChoice: `{"type":"function","function":{"name":"f"}}`,
		Messages: []runtime.ChatMessage{
			{Role: "system", Content: "be brief"},
			{Role: "user", ContentParts: []runtime.ContentPart{{Type: "text", Text: "look"}, {Type: "image_url", ImageURL: &runtime.ContentImageURL{URL: "data:image/png;base64,AA=="}}}},
			{Role: "assistant", ReasoningContent: "must not be replayed", ToolCalls: []runtime.ToolCall{{ID: "t0", Type: "function", Function: runtime.FunctionCall{Name: "f", Arguments: "{}"}}}},
			{Role: "tool", ToolCallID: "t0", ContentParts: []runtime.ContentPart{{Type: "image_url", ImageURL: &runtime.ContentImageURL{URL: "https://x.example/a.png"}}}},
		},
		Tools:          []runtime.Tool{{Type: "function", Function: runtime.FunctionDefinition{Name: "f", Description: "d", Parameters: json.RawMessage(`{"z":1,"a":9007199254740993}`)}}},
		ResponseFormat: &runtime.ResponseFormat{Type: "json_schema", JSONSchema: &runtime.JSONSchemaFormat{Name: "s", Strict: true, Schema: json.RawMessage(`{"type":"object"}`)}},
		Reasoning:      &runtime.ReasoningConfig{Enabled: true, BudgetTokens: 2048},
		Extra:          map[string]json.RawMessage{"enable_search": json.RawMessage(`true`), "dotted.key": json.RawMessage(`1`)},
	})
	if err != nil {
		t.Fatal(err)
	}
	c := f.served()[0]
	if c.Path != "/compatible-mode/v1/chat/completions" || c.Header.Get("Authorization") != "Bearer "+testKey || c.Header.Get("X-DashScope-WorkSpace") != "ws-1" {
		t.Errorf("request = %s %v", c.Path, c.Header)
	}
	for name, values := range c.Header {
		if strings.HasPrefix(name, "X-Stainless") || strings.HasPrefix(name, "Openai-") || strings.Contains(strings.Join(values, ""), "env") {
			t.Errorf("unexpected header %s: %v", name, values)
		}
	}
	if !strings.Contains(c.Body, `"parameters":{"z":1,"a":9007199254740993}`) {
		t.Errorf("the tool schema was rewritten: %s", c.Body)
	}
	sameJSON(t, c.Body, `{"model":"qwen-plus","temperature":0,"seed":7,"max_tokens":64,"stop":["END"],
		"tool_choice":{"type":"function","function":{"name":"f"}},
		"messages":[
			{"role":"system","content":"be brief"},
			{"role":"user","content":[{"type":"text","text":"look"},{"type":"image_url","image_url":{"url":"data:image/png;base64,AA=="}}]},
			{"role":"assistant","content":"","tool_calls":[{"id":"t0","type":"function","function":{"name":"f","arguments":"{}"}}]},
			{"role":"tool","tool_call_id":"t0","content":[{"type":"image_url","image_url":{"url":"https://x.example/a.png"}}]}],
		"tools":[{"type":"function","function":{"name":"f","description":"d","parameters":{"z":1,"a":9007199254740993}}}],
		"response_format":{"type":"json_schema","json_schema":{"name":"s","strict":true,"schema":{"type":"object"}}},
		"enable_thinking":true,"thinking_budget":2048,"enable_search":true,"dotted.key":1}`)

	want := runtime.ChatResponse{ID: "c1", Model: "qwen-plus", FinishReason: "tool_calls", CreatedAt: time.Unix(1700000000, 0).UTC(),
		Message: runtime.ChatMessage{Role: "assistant", Content: "hi", ReasoningContent: "think", ToolCalls: []runtime.ToolCall{{ID: "t1", Type: "function", Function: runtime.FunctionCall{Name: "f", Arguments: `{"a":1}`}}}},
		Usage:   runtime.Usage{PromptTokens: 100, CompletionTokens: 20, TotalTokens: 120, ReasoningTokens: 5, Details: map[string]int64{"input.cache_read": 40}}}
	if !reflect.DeepEqual(resp, want) {
		t.Errorf("response\n got %+v\nwant %+v", resp, want)
	}
}

func TestChatRefusesBeforeSending(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, _ call) { reply(w, 200, `{}`) })
	r := f.runtime(t, nil)
	user := []runtime.ChatMessage{{Role: "user", Content: "hi"}}
	for name, req := range map[string]runtime.ChatRequest{
		"extra collides": {Model: "qwen-plus", Messages: user, Extra: map[string]json.RawMessage{"enable_thinking": json.RawMessage(`true`)}},
		"unknown role":   {Model: "qwen-plus", Messages: []runtime.ChatMessage{{Role: "narrator"}}},
	} {
		_, err := r.Chat(context.Background(), req)
		if wantCode(t, err, runtime.ErrorInvalidConfig); len(f.served()) != 0 {
			t.Errorf("%s: the request was sent", name)
		}
	}
	_, err := r.Chat(context.Background(), runtime.ChatRequest{Model: "text-embedding-v4", Messages: user})
	wantCode(t, err, runtime.ErrorCapability)
}

func TestFailuresAreClassifiedAndNeverRetried(t *testing.T) {
	var status int
	var body string
	header := http.Header{}
	f := newFake(t, func(w http.ResponseWriter, _ call) {
		for k, v := range header {
			w.Header()[k] = v
		}
		if status == 0 {
			panic(http.ErrAbortHandler)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	})
	r := f.runtime(t, nil)
	chat := func() error {
		_, err := r.Chat(context.Background(), runtime.ChatRequest{Model: "qwen-plus", Messages: []runtime.ChatMessage{{Role: "user", Content: "hi"}}})
		return err
	}
	for _, tc := range []struct {
		name, body string
		status     int
		header     http.Header
		code       runtime.ErrorCode
		message    string
	}{
		{"rate limited", `{"error":{"code":"limit_requests","message":"slow down"}}`, 429, http.Header{"Retry-After": {"7"}}, runtime.ErrorRateLimited, "slow down"},
		{"native shape", `{"code":"InternalError","message":"oops","request_id":"r"}`, 500, nil, runtime.ErrorUpstream, "oops"},
		{"proxy page", `<html>bad gateway</html>`, 502, nil, runtime.ErrorUpstream, "the provider refused the request"},
		{"bad key", `{"error":{"code":"invalid_api_key","message":"Incorrect API key provided: ` + testKey + `"}}`, 401, nil, runtime.ErrorUnauthorized, "[REDACTED]"},
		{"arrears", `{"error":{"code":"Arrearage","message":"overdue"}}`, 400, nil, runtime.ErrorUnauthorized, "overdue"},
		{"invalid", `{"error":{"code":"invalid_parameter_error","message":"bad n"}}`, 400, nil, runtime.ErrorProtocol, "bad n"},
		{"redirect", ``, 307, http.Header{"Location": {"https://attacker.invalid/"}}, runtime.ErrorProtocol, "redirect not followed"},
		{"not JSON", `hello`, 200, http.Header{"Content-Type": {"text/plain"}}, runtime.ErrorProtocol, "could not be read"},
		{"too large", `{"id":"` + strings.Repeat("x", maxResponseBytes) + `"}`, 200, http.Header{"Content-Type": {"application/json"}}, runtime.ErrorResponseTooLarge, "maximum"},
		{"dropped", ``, 0, nil, runtime.ErrorConnection, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, body, header = tc.status, tc.body, tc.header
			before := len(f.served())
			rerr := wantCode(t, chat(), tc.code)
			if !strings.Contains(rerr.Message, tc.message) {
				t.Errorf("message = %q", rerr.Message)
			}
			if tc.status >= 300 && rerr.StatusCode != tc.status {
				t.Errorf("status = %d", rerr.StatusCode)
			}
			if tc.status == 429 && rerr.RetryAfter != 7*time.Second {
				t.Errorf("retry after = %s", rerr.RetryAfter)
			}
			if n := len(f.served()) - before; n != 1 {
				t.Errorf("sent %d times", n)
			}
		})
	}
}

func sse(w http.ResponseWriter, chunks ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, c := range chunks {
		fmt.Fprintf(w, "data: %s\n\n", c)
		w.(http.Flusher).Flush()
	}
}

func drain[T any](s runtime.Stream[T]) (out []T, err error) {
	for {
		item, err := s.Recv()
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return out, err
		}
		out = append(out, item)
	}
}

func TestChatStream(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, c call) {
		sse(w,
			`{"id":"c1","model":"qwen-plus","choices":[{"index":0,"delta":{"role":"assistant","content":null,"reasoning_content":"th"},"finish_reason":null}],"usage":null}`,
			`{"id":"c1","model":"qwen-plus","choices":[{"index":0,"delta":{"content":"hi","reasoning_content":null,"tool_calls":[{"index":1,"id":"t1","type":"function","function":{"name":"f","arguments":"{"}}]},"finish_reason":"tool_calls"}]}`,
			`{"id":"c1","model":"qwen-plus","choices":[],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`,
			`[DONE]`)
	})
	r := f.runtime(t, func(c *runtime.Config) { c.MaxConcurrent = 1 })
	req := runtime.ChatRequest{Model: "qwen-plus", Messages: []runtime.ChatMessage{{Role: "user", Content: "hi"}}, Reasoning: &runtime.ReasoningConfig{}}
	s, err := r.ChatStream(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	events, err := drain(s)
	if err != nil {
		t.Fatal(err)
	}
	want := []runtime.ChatEvent{
		{ID: "c1", Model: "qwen-plus", Delta: runtime.ChatMessageDelta{Role: "assistant", ReasoningContent: "th"}},
		{ID: "c1", Model: "qwen-plus", FinishReason: "tool_calls", Delta: runtime.ChatMessageDelta{Content: "hi",
			ToolCalls: []runtime.ToolCallDelta{{Index: 1, ID: "t1", Type: "function", Function: runtime.FunctionCallDelta{Name: "f", Arguments: "{"}}}}},
		{ID: "c1", Model: "qwen-plus", Usage: &runtime.Usage{PromptTokens: 3, CompletionTokens: 2, TotalTokens: 5}},
	}
	if !reflect.DeepEqual(events, want) {
		t.Errorf("events\n got %+v\nwant %+v", events, want)
	}
	sameJSON(t, f.served()[0].Body, `{"model":"qwen-plus","messages":[{"role":"user","content":"hi"}],"stream":true,"stream_options":{"include_usage":true},"enable_thinking":false}`)

	// The slot is held until Close, and given back exactly once.
	// 槽位一直占用到 Close，且恰好归还一次。
	_, err = r.ChatStream(context.Background(), req)
	wantCode(t, err, runtime.ErrorBackpressure)
	_, _ = s.Close(), s.Close()
	if s, err = r.ChatStream(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
}

func TestChatStreamFailures(t *testing.T) {
	first := `{"id":"c1","model":"m","choices":[{"index":0,"delta":{"content":"a"}}]}`
	stalled := make(chan struct{})
	defer close(stalled)
	mode := ""
	f := newFake(t, func(w http.ResponseWriter, _ call) {
		switch mode {
		case "refused":
			reply(w, 429, `{"error":{"code":"Throttling.RateQuota","message":"busy"}}`)
		case "in band":
			sse(w, first, `{"error":{"code":"Throttling.AllocationQuota","message":"quota"},"request_id":"r"}`)
		case "stall":
			sse(w, first)
			<-stalled
		}
	})
	r := f.runtime(t, func(c *runtime.Config) { c.StreamIdleTimeout = 50 * time.Millisecond })
	req := runtime.ChatRequest{Model: "qwen-plus", Messages: []runtime.ChatMessage{{Role: "user", Content: "hi"}}}

	mode = "refused"
	_, err := r.ChatStream(context.Background(), req)
	wantCode(t, err, runtime.ErrorRateLimited)

	for _, tc := range []struct {
		mode string
		code runtime.ErrorCode
	}{{"in band", runtime.ErrorRateLimited}, {"stall", runtime.ErrorTimeout}} {
		mode = tc.mode
		s, err := r.ChatStream(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		events, err := drain(s)
		if len(events) != 1 {
			t.Errorf("%s: %d events before the failure", tc.mode, len(events))
		}
		wantCode(t, err, tc.code)
		_ = s.Close()
	}
}

func TestEmbedSplitsIntoBatches(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, c call) {
		var req struct{ Input []string }
		_ = json.Unmarshal([]byte(c.Body), &req)
		var data []string
		for i := len(req.Input) - 1; i >= 0; i-- { // out of order on purpose / 故意乱序
			data = append(data, fmt.Sprintf(`{"index":%d,"embedding":[%s,0.5]}`, i, req.Input[i]))
		}
		reply(w, 200, fmt.Sprintf(`{"model":"text-embedding-v4","data":[%s],"usage":{"prompt_tokens":%d,"total_tokens":%d}}`, strings.Join(data, ","), len(req.Input), len(req.Input)))
	})
	r := f.runtime(t, nil)
	input := make([]string, 23)
	for i := range input {
		input[i] = fmt.Sprint(i)
	}
	dims := 64
	resp, err := r.Embed(context.Background(), runtime.EmbeddingRequest{Model: "text-embedding-v4", Input: input, Dimensions: &dims})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.served()) != 3 || len(resp.Data) != 23 || resp.Usage.PromptTokens != 23 || resp.Usage.TotalTokens != 23 {
		t.Fatalf("%d calls, %d vectors, usage %+v", len(f.served()), len(resp.Data), resp.Usage)
	}
	for _, e := range resp.Data {
		if int(e.Vector[0]) != e.Index {
			t.Errorf("index %d holds the vector of input %v", e.Index, e.Vector[0])
		}
	}
	sameJSON(t, f.served()[2].Body, `{"model":"text-embedding-v4","input":["20","21","22"],"dimensions":64,"encoding_format":"float"}`)
}

func TestRerank(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, _ call) {
		reply(w, 200, `{"object":"list","results":[{"index":1,"relevance_score":0.9},{"index":0,"relevance_score":0.1}],"model":"qwen3-rerank","usage":{"total_tokens":79}}`)
	})
	top := 2
	resp, err := f.runtime(t, nil).Rerank(context.Background(), runtime.RerankRequest{Model: "qwen3-rerank", Query: "q", Documents: []string{"a", "b"}, TopN: &top})
	if err != nil {
		t.Fatal(err)
	}
	want := runtime.RerankResponse{Model: "qwen3-rerank", Results: []runtime.RerankResult{{Index: 1, Score: 0.9}, {Index: 0, Score: 0.1}}, Usage: runtime.Usage{PromptTokens: 79, TotalTokens: 79}}
	if !reflect.DeepEqual(resp, want) {
		t.Errorf("got %+v", resp)
	}
	c := f.served()[0]
	if c.Path != rerankPath || c.Header.Get("Authorization") != "Bearer "+testKey {
		t.Errorf("request = %s %v", c.Path, c.Header)
	}
	sameJSON(t, c.Body, `{"model":"qwen3-rerank","query":"q","documents":["a","b"],"top_n":2}`)
}

var png = append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 600<<10)...)

func TestGenerateImage(t *testing.T) {
	downloads := 0
	var f *fake
	f = newFake(t, func(w http.ResponseWriter, c call) {
		if c.Path == "/result.png" {
			if c.Header.Get("Authorization") != "" {
				t.Error("the key was sent to the download host")
			}
			if downloads++; downloads == 1 {
				w.WriteHeader(500)
				return
			}
			_, _ = w.Write(png)
			return
		}
		reply(w, 200, `{"output":{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":[{"image":"`+f.URL+`/result.png?Expires=1","type":"image"}]}}]},"usage":{"image_count":1,"input_tokens":10867,"total_tokens":10869}}`)
	})
	r := f.runtime(t, declare("qwen-image-2.0-pro", "wan2.7-image-pro"))
	s, err := r.GenerateImage(context.Background(), runtime.ImageRequest{Model: "wan2.7-image-pro", Prompt: "a cat", Size: "1920x1080", Images: []runtime.ImageInput{{ContentType: "image/png", Data: png[:16]}}})
	if err != nil {
		t.Fatal(err)
	}
	events, err := drain(s)
	if err != nil {
		t.Fatal(err)
	}
	meta := events[0].Meta
	if meta == nil || meta.ContentType != "image/png" || meta.Size != int64(len(png)) || !reflect.DeepEqual(*meta.Usage, runtime.Usage{Details: map[string]int64{"image": 1}}) {
		t.Fatalf("meta = %+v", meta)
	}
	var data []byte
	for _, e := range events[1:] {
		if len(e.Data) > runtime.MaxImageChunkBytes {
			t.Errorf("a chunk of %d bytes", len(e.Data))
		}
		data = append(data, e.Data...)
	}
	if string(data) != string(png) || downloads != 2 {
		t.Errorf("%d bytes after %d downloads", len(data), downloads)
	}
	if generations := slices.DeleteFunc(f.served(), func(c call) bool { return c.Path != imagePath }); len(generations) != 1 {
		t.Errorf("%d generations", len(generations))
	}
	sameJSON(t, f.served()[0].Body, `{"model":"wan2.7-image-pro","input":{"messages":[{"role":"user","content":[{"image":"data:image/png;base64,`+base64.StdEncoding.EncodeToString(png[:16])+`"},{"text":"a cat"}]}]},"parameters":{"size":"1920*1088","n":1,"watermark":false}}`)
}

func TestGenerateImageRefusals(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, _ call) {
		reply(w, 400, `{"request_id":"r","code":"DataInspectionFailed","message":"Input 'a secret prompt' is not allowed"}`)
	})
	r := f.runtime(t, declare("qwen-image-2.0", "qwen-plus"))
	ref := runtime.ImageInput{ContentType: "image/png", Data: png[:16]}
	for name, req := range map[string]runtime.ImageRequest{
		"empty prompt":    {Model: "qwen-image-2.0"},
		"too many images": {Model: "qwen-image-2.0", Prompt: "p", Images: []runtime.ImageInput{ref, ref, ref, ref}},
		"mask":            {Model: "qwen-image-2.0", Prompt: "p", Mask: []byte{1}},
		"gif":             {Model: "qwen-image-2.0", Prompt: "p", Images: []runtime.ImageInput{{ContentType: "image/gif", Data: []byte("GIF89a\x01\x00\x01\x00")}}},
	} {
		_, err := r.GenerateImage(context.Background(), req)
		if wantCode(t, err, runtime.ErrorInvalidConfig); len(f.served()) != 0 {
			t.Errorf("%s: the request was sent", name)
		}
	}
	_, err := r.GenerateImage(context.Background(), runtime.ImageRequest{Model: "qwen-plus", Prompt: "p"})
	wantCode(t, err, runtime.ErrorCapability)

	_, err = r.GenerateImage(context.Background(), runtime.ImageRequest{Model: "qwen-image-2.0", Prompt: "a secret prompt"})
	if rerr := wantCode(t, err, runtime.ErrorProtocol); rerr.Message != runtime.VideoContentRejected || strings.Contains(err.Error(), "secret prompt") {
		t.Errorf("err = %v", err)
	}
	if len(f.served()) != 1 {
		t.Errorf("sent %d times", len(f.served()))
	}
}

func TestFitSize(t *testing.T) {
	standard, pro := imageLimitsFor("qwen-image-2.0"), imageLimitsFor("wan2.7-image-pro")
	for _, tc := range []struct {
		size       string
		limits     imageLimits
		references bool
		want       string
	}{
		{"", standard, false, ""},
		{"1024x1024", standard, false, "1024*1024"},
		{"1920x1080", standard, false, "1920*1088"},
		{"64x64", standard, false, "512*512"},
		{"4096x4096", standard, false, "2048*2048"},
		{"4096x4096", pro, false, "4096*4096"},
		{"4096x4096", pro, true, "2048*2048"},
	} {
		if got := fitSize(tc.size, tc.limits, tc.references); got != tc.want {
			t.Errorf("fitSize(%q) = %q, want %q", tc.size, got, tc.want)
		}
	}
	for _, size := range []string{"16384x1", "1x16384", "300x2000", "16384x16384", "513x511"} {
		var w, h int
		if _, err := fmt.Sscanf(fitSize(size, standard, false), "%d*%d", &w, &h); err != nil || w%16 != 0 || h%16 != 0 || w*h < 512*512 || w*h > 2048*2048 || w > 8*h || h > 8*w {
			t.Errorf("fitSize(%q) = %dx%d, %v", size, w, h, err)
		}
	}
}

func submit(r *Runtime, req runtime.VideoRequest) (runtime.WorkflowRun, error) {
	template, _ := json.Marshal(req)
	return r.Submit(context.Background(), runtime.WorkflowRequest{Template: template})
}

func TestVideoSubmit(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, _ call) {
		reply(w, 200, `{"output":{"task_status":"PENDING","task_id":"0385dc79-5ff8-4d82-bcb6-aaaaaa"},"request_id":"r"}`)
	})
	r := f.runtime(t, declare("wan2.7-t2v", "wan2.7-i2v-2026-04-25", "wan2.7-r2v", "wan3.0-video-prime", "happywan"))
	for _, tc := range []struct {
		req  runtime.VideoRequest
		want string
	}{
		{runtime.VideoRequest{Model: "wan2.7-t2v", Prompt: "p", Resolution: "720p", Ratio: "9:16", Duration: 5, ReferenceAudios: []string{"https://x.example/a.mp3"}},
			`{"model":"wan2.7-t2v","input":{"prompt":"p","audio_url":"https://x.example/a.mp3"},"parameters":{"resolution":"720P","ratio":"9:16","duration":5,"watermark":false}}`},
		{runtime.VideoRequest{Model: "wan2.7-i2v-2026-04-25", FirstFrame: "data:a", LastFrame: "data:b", ReferenceAudios: []string{"https://x.example/a.mp3"}, Watermark: true},
			`{"model":"wan2.7-i2v-2026-04-25","input":{"media":[{"type":"first_frame","url":"data:a"},{"type":"last_frame","url":"data:b"},{"type":"driving_audio","url":"https://x.example/a.mp3"}]},"parameters":{"watermark":true}}`},
		{runtime.VideoRequest{Model: "wan2.7-r2v", Prompt: "p", ReferenceImages: []string{"data:a", "data:b"}, ReferenceVideos: []string{"https://x.example/v.mp4"}, Duration: 10},
			`{"model":"wan2.7-r2v","input":{"prompt":"p","media":[{"type":"reference_image","url":"data:a"},{"type":"reference_image","url":"data:b"},{"type":"reference_video","url":"https://x.example/v.mp4"}]},"parameters":{"duration":10,"watermark":false}}`},
		{runtime.VideoRequest{Model: "wan3.0-video-prime", Prompt: "p", FirstFrame: "data:a", LastFrame: "data:b", Resolution: "480p", Ratio: "adaptive", Duration: 30, Silent: true},
			`{"model":"wan3.0-video-prime","input":{"prompt":"p","media":[{"type":"first_frame","url":"data:a"},{"type":"last_frame","url":"data:b"}]},"parameters":{"resolution":"480P","ratio":"adaptive","duration":30,"watermark":false,"audio":false}}`},
		{runtime.VideoRequest{Model: "happywan", Prompt: "p", ReferenceImages: []string{"data:a"}, ReferenceVideos: []string{"https://x.example/v.mp4"}, ReferenceAudios: []string{"https://x.example/a.mp3", "https://x.example/b.mp3"}, Resolution: "720p", Duration: runtime.VideoDurationAuto},
			`{"model":"happywan","input":{"prompt":"p","media":[{"type":"reference_image","url":"data:a"},{"type":"reference_video","url":"https://x.example/v.mp4"},{"type":"reference_audio","url":"https://x.example/a.mp3"},{"type":"reference_audio","url":"https://x.example/b.mp3"}]},"parameters":{"resolution":"720P","duration":-1,"watermark":false}}`},
	} {
		run, err := submit(r, tc.req)
		if err != nil {
			t.Fatal(err)
		}
		if run.ID != "0385dc79-5ff8-4d82-bcb6-aaaaaa" || run.RuntimeID != "bailian" {
			t.Errorf("run = %+v", run)
		}
		served := f.served()
		c := served[len(served)-1]
		if c.Path != videoPath || c.Header.Get("X-DashScope-Async") != "enable" {
			t.Errorf("request = %s %v", c.Path, c.Header)
		}
		sameJSON(t, c.Body, tc.want)
	}

	before := len(f.served())
	_, err := submit(r, runtime.VideoRequest{Model: "wan2.7-t2v", Prompt: "p", Resolution: "4k"})
	wantCode(t, err, runtime.ErrorInvalidConfig)
	_, err = submit(r, runtime.VideoRequest{Model: "wan2.7-t2v-2026-06-12", Prompt: "p"}) // not declared / 未声明
	wantCode(t, err, runtime.ErrorCapability)
	_, err = submit(r, runtime.VideoRequest{Model: "qwen-plus", Prompt: "p"})
	wantCode(t, err, runtime.ErrorCapability)
	_, err = r.Submit(context.Background(), runtime.WorkflowRequest{Template: []byte(`{"3":{"class_type":"KSampler"}}`)})
	wantCode(t, err, runtime.ErrorInvalidConfig)
	if len(f.served()) != before {
		t.Error("a refused request was sent")
	}
}

func TestVideoSubmitFailureIsNotRetried(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, _ call) { reply(w, 500, `{"code":"InternalError","message":"p"}`) })
	r := f.runtime(t, declare("wan2.7-t2v"))
	_, err := submit(r, runtime.VideoRequest{Model: "wan2.7-t2v", Prompt: "p"})
	wantCode(t, err, runtime.ErrorUpstream)
	if len(f.served()) != 1 {
		t.Errorf("sent %d times", len(f.served()))
	}
}

func TestVideoTask(t *testing.T) {
	const id = "0385dc79-5ff8-4d82-bcb6-aaaaaa"
	var answer string
	cancelStatus := 200
	var f *fake
	f = newFake(t, func(w http.ResponseWriter, c call) {
		switch {
		case c.Path == "/v.mp4":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = io.WriteString(w, "video bytes")
		case c.Method == http.MethodGet && c.Path == tasksPath+id:
			reply(w, 200, answer)
		case c.Method == http.MethodPost && c.Path == tasksPath+id+"/cancel":
			reply(w, cancelStatus, `{"code":"UnsupportedOperation","message":"only pending"}`)
		default:
			t.Errorf("unexpected %s %s", c.Method, c.Path)
		}
	})
	r := f.runtime(t, declare("wan2.7-t2v"))
	ctx := context.Background()
	succeeded := `{"output":{"task_id":"` + id + `","task_status":"SUCCEEDED","video_url":"` + f.URL + `/v.mp4?Expires=1"},"usage":{"duration":%s,"output_video_duration":10,"video_count":1,"SR":%s}}`
	usage := func(meter string, n int64) *runtime.Usage {
		return &runtime.Usage{Details: map[string]int64{"video_second": n, meter: n}}
	}
	for _, tc := range []struct {
		answer string
		want   runtime.WorkflowStatus
	}{
		{`{"output":{"task_status":"PENDING"}}`, runtime.WorkflowStatus{State: runtime.WorkflowPending}},
		{`{"output":{"task_status":"RUNNING"}}`, runtime.WorkflowStatus{State: runtime.WorkflowRunning}},
		{`{"output":{"task_status":"CANCELED"}}`, runtime.WorkflowStatus{State: runtime.WorkflowCancelled}},
		{`{"output":{"task_status":"UNKNOWN"}}`, runtime.WorkflowStatus{State: runtime.WorkflowFailed, ErrorSummary: "task_unknown"}},
		{`{"output":{"task_status":"FAILED","code":"InvalidParameter","message":"the prompt"}}`, runtime.WorkflowStatus{State: runtime.WorkflowFailed, ErrorSummary: "input_rejected: InvalidParameter"}},
		{`{"output":{"task_status":"FAILED","code":"InternalError.Algo"}}`, runtime.WorkflowStatus{State: runtime.WorkflowFailed, ErrorSummary: "InternalError.Algo"}},
		{`{"output":{"task_status":"SUCCEEDED"},"usage":{"served_model":"wan3.0-video","video_count":1,"duration":5.0,"SR":480,"output_video_duration":5.0,"input_video_duration":0.0,"fps":30,"ratio":"16:9"}}`,
			runtime.WorkflowStatus{State: runtime.WorkflowSucceeded, Usage: usage("video_second.480p", 5)}},
		{`{"output":{"task_status":"FAILED","code":"DataInspectionFailed"}}`, runtime.WorkflowStatus{State: runtime.WorkflowFailed, ErrorSummary: runtime.VideoContentRejected}},
		{fmt.Sprintf(succeeded, "15", "720"), runtime.WorkflowStatus{State: runtime.WorkflowSucceeded, Usage: usage("video_second.720p", 15)}},
		{fmt.Sprintf(succeeded, "4.2", `"1080P"`), runtime.WorkflowStatus{State: runtime.WorkflowSucceeded, Usage: usage("video_second.1080p", 5)}},
		{fmt.Sprintf(succeeded, "5", "null"), runtime.WorkflowStatus{State: runtime.WorkflowSucceeded, Usage: usage("video_second", 5)}},
		{fmt.Sprintf(succeeded, "0", "720"), runtime.WorkflowStatus{State: runtime.WorkflowSucceeded}},
	} {
		answer = tc.answer
		got, err := r.Status(ctx, id)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s\n got %+v, %v\nwant %+v", tc.answer, got, err, tc.want)
		}
	}

	answer = fmt.Sprintf(succeeded, "5", "720")
	refs, err := r.Artifacts(ctx, id)
	if err != nil || !reflect.DeepEqual(refs, []runtime.ArtifactRef{runtime.VideoArtifact(id)}) {
		t.Fatalf("artifacts = %v, %v", refs, err)
	}
	artifact, err := r.OpenArtifact(ctx, refs[0])
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(artifact.Body)
	_ = artifact.Body.Close()
	if string(data) != "video bytes" || artifact.ContentType != "video/mp4" || artifact.Size != 11 {
		t.Errorf("artifact = %+v %q", artifact, data)
	}

	if err := r.Cancel(ctx, id); err != nil {
		t.Error(err)
	}
	cancelStatus = 400
	err = r.Cancel(ctx, id)
	if wantCode(t, err, runtime.ErrorCancelUnsupported); !errors.Is(err, runtime.ErrCancelUnsupported) {
		t.Errorf("err = %v", err)
	}

	before := len(f.served())
	_, err = r.Status(ctx, "../../services/aigc")
	wantCode(t, err, runtime.ErrorInvalidConfig)
	wantCode(t, r.Cancel(ctx, "a/b"), runtime.ErrorInvalidConfig)
	_, err = r.OpenArtifact(ctx, runtime.ArtifactRef{RunID: id, Filename: "other"})
	wantCode(t, err, runtime.ErrorInvalidConfig)
	if len(f.served()) != before {
		t.Error("an invalid id reached the provider")
	}
}

func TestClosed(t *testing.T) {
	r := newFake(t, nil).runtime(t, declare("wan2.7-t2v"))
	_ = r.Close()
	_, err := r.Status(context.Background(), "a")
	wantCode(t, err, runtime.ErrorClosed)
	_, err = submit(r, runtime.VideoRequest{Model: "wan2.7-t2v", Prompt: "p"})
	wantCode(t, err, runtime.ErrorClosed)
}
