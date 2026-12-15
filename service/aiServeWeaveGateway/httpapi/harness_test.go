package httpapi_test

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	tunnelv1 "AIServeWeave/api/proto/tunnel/v1"
	rt "AIServeWeave/common/runtime"
	"AIServeWeave/common/runtime/anthropic"
	"AIServeWeave/common/tunnelwire"
	"AIServeWeave/service/aiServeWeaveGateway/httpapi"
)

func TestHarnessMessagesRouting(t *testing.T) {
	const model = "claude-opus-5-5"
	const title = `{"model":"claude-opus-5-5","system":[{"type":"text","text":"Generate a title"}],"max_tokens":4096,"messages":[{"role":"user","content":"hello"}]}`
	const main = `{"model":"claude-opus-5-5","system":"custom","max_tokens":4096,"stream":true,"thinking":{"type":"adaptive"},"output_config":{"effort":"high"},"tools":[{"name":"get_weather","input_schema":{"type":"object"}}],"messages":[{"role":"user","content":"hello"}]}`
	const dsh = "deepseek-harness/0.3.0-rc.2 (+https://example.org) dsh-profile/web"
	const cli = "claude-cli/2.1.347 (external, cli)"
	for _, tc := range []struct {
		name, agent, attribution, body string
		api                            rt.Kind
		status                         int
		want                           string
	}{
		{"title", dsh, "", title, rt.KindAnthropic, 200, "answer to: Generate a title"},
		{"streamed tool call", "DeepSeek-Harness/0.3.0-rc.1", "", main, rt.KindAnthropicCompatible, 200, "call_abc"},
		{"plugin", cli, dsh, title, rt.KindAnthropic, 200, "answer to: Generate a title"},
		{"subscription only", dsh, "", title, "", 400, "API route"},
		{"subscription only stream", dsh, "", main, "", 400, "API route"},
		{"CLI unaffected", cli, "", title, rt.KindAnthropic, 200, "msg_1"},
		{"SDK unaffected", "other-deepseek-harness/1", "", title, rt.KindAnthropic, 200, "msg_1"},
		{"unrelated attribution", cli, "other-product/1", title, rt.KindAnthropic, 200, "msg_1"},
		{"unknown model", dsh, "", strings.Replace(title, model, "unknown", 1), "", 404, "not available"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, h := newServer(t, httpapi.Config{Verifier: acceptingVerifier()})
			sub := nativeSnapshot("subscription", model, true)
			sub.Descriptor.Kind = rt.KindClaude
			events, _, _, _ := nativeScenario(1)
			connectNode(t, h, "cli", "subscription", sub, messagesEventsHandler(events, nil, nil))
			if tc.api != "" {
				api := chatCapableSnapshot("api", model)
				api.Descriptor.Kind = tc.api
				handler := chatHandler
				if tc.body == main {
					api.Discovery.Models[0].Capabilities[rt.CapabilityTools] = rt.CapabilityEvidence{Level: rt.SupportSupported}
					handler = harnessAPIStream
				}
				connectNode(t, h, "key", "api", api, handler)
			}
			req, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/messages", strings.NewReader(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("X-API-Key", goodKey)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("User-Agent", tc.agent)
			if tc.attribution != "" {
				req.Header.Set("X-DSH-Attribution", tc.attribution)
			}
			resp, err := srv.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			b, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != tc.status || !strings.Contains(string(b), tc.want) || resp.Header.Get("Retry-After") != "" {
				t.Fatalf("status %d, retry %q, response %s", resp.StatusCode, resp.Header.Get("Retry-After"), clip(string(b)))
			}
		})
	}
}

// Rebuild the actual Anthropic API request after tunnel serialization.
func harnessAPIStream(req *tunnelv1.RequestHeaders, body [][]byte, reply func(*tunnelv1.AgentFrame) error) error {
	if req.Operation != tunnelv1.Operation_OPERATION_CHAT_STREAM {
		return errors.New("unexpected operation")
	}
	chat, err := tunnelwire.UnmarshalChatRequest(req.Payload)
	if err != nil {
		return err
	}
	doc, err := anthropic.BuildStreamRequest(chat)
	if err != nil {
		return err
	}
	if string(doc["thinking"]) != `{"type":"adaptive"}` || string(doc["output_config"]) != `{"effort":"high"}` ||
		string(doc["system"]) != `"custom"` || !strings.Contains(string(doc["tools"]), "get_weather") {
		return errors.New("lost thinking, effort, system or tools")
	}
	return toolCallStreamHandler(req, body, reply)
}

func TestHarnessOtherEndpointsSkipSubscription(t *testing.T) {
	srv, h := newServer(t, httpapi.Config{Verifier: acceptingVerifier()})
	sub := nativeSnapshot("subscription", "claude-x", true)
	sub.Descriptor.Kind = rt.KindClaude
	sub.Discovery.Models[0].Capabilities[rt.CapabilityMessagesTokenCount] = rt.CapabilityEvidence{Level: rt.SupportSupported}
	connectNode(t, h, "cli", "subscription", sub, chatHandler)
	for _, path := range []string{"/v1/v1/messages/count_tokens", "/v1/chat/completions", "/v1/responses"} {
		t.Run(path, func(t *testing.T) {
			body := `{"model":"claude-x","messages":[{"role":"user","content":"hi"}]}`
			if path == "/v1/responses" {
				body = `{"model":"claude-x","input":"hi"}`
			}
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+path, strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+goodKey)
			req.Header.Set("User-Agent", "deepseek-harness/0.3.0")
			resp, err := srv.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			b, err := io.ReadAll(resp.Body)
			if err != nil || resp.StatusCode != 400 || !strings.Contains(string(b), "API route") {
				t.Fatalf("unexpected result %d %s %v", resp.StatusCode, clip(string(b)), err)
			}
		})
	}
}
