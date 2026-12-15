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
	"AIServeWeave/service/aiServeWeaveGateway/internal/gatewaytest"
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
		apiOnly                        bool
		status                         int
		want                           string
	}{
		{"title", dsh, "", title, rt.KindAnthropic, true, 200, "answer to: Generate a title"},
		{"streamed tool call", "DeepSeek-Harness/0.3.0-rc.1", "", main, rt.KindAnthropicCompatible, true, 200, "call_abc"},
		{"plugin", cli, dsh, title, rt.KindAnthropic, false, 200, "msg_1"},
		{"subscription only", dsh, "", title, "", false, 200, "msg_1"},
		{"subscription only stream", dsh, "", strings.Replace(main, "get_weather", "read", 1), "", false, 200, `"name":"read"`},
		{"both routes", dsh, "", title, rt.KindAnthropic, false, 200, "msg_1"},
		{"CLI unaffected", cli, "", title, rt.KindAnthropic, false, 200, "msg_1"},
		{"SDK unaffected", "other-deepseek-harness/1", "", title, rt.KindAnthropic, false, 200, "msg_1"},
		{"unrelated attribution", cli, "other-product/1", title, rt.KindAnthropic, false, 200, "msg_1"},
		{"unknown model", dsh, "", strings.Replace(title, model, "unknown", 1), "", false, 404, "not available"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, h := newServer(t, httpapi.Config{Verifier: acceptingVerifier()})
			if !tc.apiOnly {
				sub := nativeSnapshot("subscription", model, true)
				sub.Descriptor.Kind = rt.KindClaude
				sub.Discovery.Models[0].Capabilities[rt.CapabilityMessagesProtocolHeaders] = rt.CapabilityEvidence{Level: rt.SupportSupported}
				events, _, _, _ := nativeScenario(1)
				handle := messagesEventsHandler(events, nil, nil)
				connectNode(t, h, "cli", "subscription", sub, func(req *tunnelv1.RequestHeaders, body [][]byte, reply func(*tunnelv1.AgentFrame) error) error {
					got, err := tunnelwire.UnmarshalMessagesRequest(req.Payload)
					if err != nil || !got.Native || len(got.Headers) != 0 || strings.Contains(string(got.JSON), "private-marker") {
						return errors.New("caller metadata or headers reached the subscription")
					}
					if strings.Contains(tc.body, `"tools"`) {
						for _, want := range []string{`"name":"read"`, `"system":"custom"`, `"type":"adaptive"`, `"effort":"high"`} {
							if !strings.Contains(string(got.JSON), want) {
								return errors.New("subscription lost tool or inference fields")
							}
						}
					}
					return handle(req, body, reply)
				})
			}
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
			input := tc.body
			if !tc.apiOnly {
				input = strings.Replace(input, "{", `{"metadata":{"user_id":"private-marker"},`, 1)
			}
			req, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/messages", strings.NewReader(input))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("X-API-Key", goodKey)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("User-Agent", tc.agent)
			req.Header.Set("Anthropic-Client-Ip", "private-marker")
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

func TestHarnessOtherEndpointsUseSubscription(t *testing.T) {
	for _, path := range []string{"/v1/v1/messages/count_tokens", "/v1/chat/completions", "/v1/responses"} {
		t.Run(path, func(t *testing.T) {
			srv, h := newServer(t, httpapi.Config{Verifier: acceptingVerifier(), MessagesSessions: discardingStore{}})
			sub := nativeSnapshot("subscription", "claude-x", true)
			sub.Descriptor.Kind = rt.KindClaude
			events, _, _, _ := nativeScenario(1)
			handler := messagesEventsHandler(events, nil, nil)
			want := "toolu_1"
			if strings.HasSuffix(path, "count_tokens") {
				// Only runtimes explicitly advertising token counting are eligible.
				sub.Discovery.Models[0].Capabilities[rt.CapabilityMessagesTokenCount] = rt.CapabilityEvidence{Level: rt.SupportSupported}
				want = `"input_tokens":23`
				handler = func(req *tunnelv1.RequestHeaders, _ [][]byte, reply func(*tunnelv1.AgentFrame) error) error {
					if req.Operation != tunnelv1.Operation_OPERATION_MESSAGES_COUNT_TOKENS {
						return errors.New("expected token count")
					}
					payload, err := tunnelwire.MarshalMessagesTokenCount(rt.MessagesTokenCount{InputTokens: 23})
					if err != nil {
						return err
					}
					return reply(gatewaytest.DataFrame(payload))
				}
			}
			connectNode(t, h, "cli", "subscription", sub, handler)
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
			if err != nil || resp.StatusCode != 200 || !strings.Contains(string(b), want) {
				t.Fatalf("unexpected result %d %s %v", resp.StatusCode, clip(string(b)), err)
			}
		})
	}
}
