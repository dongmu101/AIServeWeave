package httpapi_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	tunnelv1 "AIServeWeave/api/proto/tunnel/v1"
	rt "AIServeWeave/common/runtime"
	"AIServeWeave/common/runtime/anthropic"
	"AIServeWeave/common/tunnelwire"
	"AIServeWeave/service/aiServeWeaveGateway/httpapi"
	"AIServeWeave/service/aiServeWeaveGateway/internal/gatewaytest"
	"AIServeWeave/service/aiServeWeaveGateway/messagesession"
	"AIServeWeave/service/aiServeWeaveGateway/scheduler"
)

func TestClaudeMessagesRouting(t *testing.T) {
	const model = "claude-opus-5-5"
	const title = `{"model":"claude-opus-5-5","system":[{"type":"text","text":"Generate a title"}],"max_tokens":4096,"messages":[{"role":"user","content":"hello"}]}`
	const main = `{"model":"claude-opus-5-5","system":"custom","max_tokens":4096,"stream":true,"thinking":{"type":"adaptive"},"output_config":{"effort":"high"},"tools":[{"name":"get_weather","input_schema":{"type":"object"}}],"messages":[{"role":"user","content":"hello"}]}`
	const dsh = "deepseek-harness/0.3.0-rc.2 (+https://example.org) dsh-profile/web"
	const cli = "claude-cli/2.1.347 (external, cli)"
	for _, tc := range []struct {
		name, agent, attribution, body string
		api                            rt.Kind
		apiOnly, bridge                bool
		status                         int
		want                           string
	}{
		{"title", dsh, "", title, rt.KindAnthropic, true, false, 200, "answer to: Generate a title"},
		{"streamed tool call", "DeepSeek-Harness/0.3.0-rc.1", "", main, rt.KindAnthropicCompatible, true, false, 200, "call_abc"},
		{"plugin", cli, dsh, title, rt.KindAnthropic, false, true, 200, "msg_1"},
		{"subscription only", dsh, "", title, "", false, true, 200, "msg_1"},
		{"subscription only stream", dsh, "", strings.Replace(main, "get_weather", "read", 1), "", false, true, 200, `"name":"read"`},
		{"both routes", dsh, "", title, rt.KindAnthropic, false, true, 200, "msg_1"},
		{"CLI unaffected", cli, "", title, rt.KindAnthropic, false, false, 200, "msg_1"},
		{"VS Code", "claude-cli/2.1.347 (external, claude-vscode)", "", title, "", false, false, 200, "msg_1"},
		{"Cline", "Cline/3", "", title, "", false, true, 200, "msg_1"},
		{"Roo Code", "Roo-Code/3", "", title, "", false, true, 200, "msg_1"},
		{"OpenCode", "opencode/1", "", strings.Replace(main, "get_weather", "read", 1), "", false, true, 200, `"name":"read"`},
		{"Anthropic SDK", "Anthropic/Python 0.72", "", title, rt.KindAnthropic, false, true, 200, "msg_1"},
		{"SDK API only", "Anthropic/JS 0.63", "", title, rt.KindAnthropic, true, false, 200, "answer to: Generate a title"},
		{"no user agent", "", "", title, "", false, true, 200, "msg_1"},
		{"not official", "other-claude-cli/1", "", title, "", false, true, 200, "msg_1"},
		{"unknown client defaults to bridge", "future-assistant/1", "", title, "", false, true, 200, "msg_1"},
		{"empty safeguards", dsh, "", strings.Replace(title, "{", `{"safeguards":[],`, 1), "", false, true, 200, "msg_1"},
		{"null safeguards", dsh, "", strings.Replace(title, "{", `{"safeguards":null,`, 1), "", false, true, 200, "msg_1"},
		{"malformed safeguards", dsh, "", strings.Replace(title, "{", `{"safeguards":[{}],`, 1), "", false, false, 400, "safeguards must contain"},
		{"Harness plugin with context", cli, dsh, strings.Replace(title, "{", `{"context_management":{"edits":[]},`, 1), "", false, false, 200, "msg_1"},
		{"guarded", "cline/3", "", strings.Replace(title, "{", `{"safeguards":[{"type":"dangerous_tool_use","classifier_context":{}}],`, 1), "", false, false, 200, "msg_1"},
		{"historical tool no longer declared", "Cline/3", "", strings.Replace(title, `"messages":[`, `"messages":[{"role":"assistant","content":[{"type":"tool_use","name":"old","id":"toolu_old","input":{}}]},`, 1), "", false, false, 200, "msg_1"},
		{"native history", "opencode/1", "", strings.Replace(title, `"messages":[`, `"messages":[{"role":"assistant","content":[{"type":"server_tool_use","name":"web_search","id":"srvtoolu_1","input":{}}]},`, 1), "", false, false, 200, "msg_1"},
		{"citations", "Anthropic/JS 1", "", strings.Replace(title, `"hello"`, `[{"type":"text","text":"hello","citations":[]}]`, 1), "", false, false, 200, "msg_1"},
		{"VS Code product", "Claude-VSCode/2", "", title, "", false, false, 200, "msg_1"},
		{"unrelated attribution", cli, "other-product/1", title, rt.KindAnthropic, false, false, 200, "msg_1"},
		{"unknown model", dsh, "", strings.Replace(title, model, "unknown", 1), "", false, false, 404, "not available"},
		{"structured output stays native", "Anthropic/JS 1", "", strings.Replace(title, "{", `{"output_config":{"format":{"type":"json_schema","schema":{"type":"object"}}},`, 1), "", false, false, 200, "msg_1"},
		{"context edits stay native", dsh, "", strings.Replace(title, "{", `{"context_management":{"edits":[]},`, 1), "", false, false, 200, "msg_1"},
		{"server tool stays native", dsh, "", strings.Replace(title, "{", `{"tools":[{"type":"web_search_20250305","name":"web_search"}],`, 1), "", false, false, 200, "msg_1"},
		{"native tool result", dsh, "", strings.Replace(title, `"hello"`, `[{"type":"tool_result","tool_use_id":"toolu_old","content":"ok"}]`, 1), "", false, false, 200, "msg_1"},
		{"forced tool", dsh, "", strings.Replace(title, "{", `{"tool_choice":{"type":"any"},`, 1), "", false, false, 200, "msg_1"},
		{"strict tool", dsh, "", strings.Replace(main, `"name":"get_weather"`, `"name":"read","strict":true`, 1), "", false, false, 200, "msg_1"},
		{"deferred tool", dsh, "", strings.Replace(main, `"name":"get_weather"`, `"name":"read","defer_loading":true`, 1), "", false, false, 200, "msg_1"},
		{"cache hint", dsh, "", strings.Replace(title, "{", `{"cache_control":{"type":"ephemeral"},`, 1), "", false, true, 200, "msg_1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, h := newServer(t, httpapi.Config{Verifier: acceptingVerifier(), MessagesSessions: discardingStore{}})
			if !tc.apiOnly {
				sub := nativeSnapshot("subscription", model, true)
				sub.Descriptor.Kind = rt.KindClaude
				sub.Discovery.Models[0].Capabilities[rt.CapabilityMessagesProtocolHeaders] = rt.CapabilityEvidence{Level: rt.SupportSupported}
				events, _, _, _ := nativeScenario(1)
				handle := messagesEventsHandler(events, nil, nil)
				connectNode(t, h, "cli", "subscription", sub, func(req *tunnelv1.RequestHeaders, body [][]byte, reply func(*tunnelv1.AgentFrame) error) error {
					got, err := tunnelwire.UnmarshalMessagesRequest(req.Payload)
					if err != nil || len(got.Headers) != 0 || strings.Contains(string(got.JSON), "private-marker") {
						return errors.New("caller metadata or headers reached the subscription")
					}
					guarded := strings.Contains(tc.body, `"dangerous_tool_use"`)
					if guarded != strings.Contains(string(got.JSON), `"safeguards"`) || got.Native != (!tc.bridge && !guarded) {
						return errors.New("wrong Claude execution path or lost safeguards")
					}
					if strings.Contains(tc.body, `"context_management"`) && !strings.Contains(string(got.JSON), `"context_management":{"edits":[]}`) {
						return errors.New("lost caller context policy")
					}
					if tc.bridge && (strings.Contains(string(got.JSON), "aisw_chat_completions") || strings.Contains(string(got.JSON), "cache_control")) {
						return errors.New("unexpected Chat marker or cache policy")
					}
					if tc.bridge && strings.Contains(tc.body, `"tools"`) {
						for _, want := range []string{`"name":"read"`, `"system":"custom"`, `"type":"enabled"`, `"effort":"high"`} {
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
				input = strings.Replace(input, "{", `{"metadata":{"user_id":"private-marker","aisw_chat_completions":true},`, 1)
			}
			req, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/messages?beta=true", strings.NewReader(input))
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

// A Chat-only API does not compete for Messages. An API advertising
// Messages, however, must never receive the subscription bridge document.
func TestClaudeMessagesRoutingMixedCandidates(t *testing.T) {
	const model = "claude-x"
	srv, h := newServer(t, httpapi.Config{Verifier: acceptingVerifier(), MessagesSessions: discardingStore{}})
	events, _, _, _ := nativeScenario(1)
	handle := messagesEventsHandler(events, nil, nil)
	for _, kind := range []rt.Kind{rt.KindClaude, rt.KindAnthropic} {
		id := string(kind)
		snapshot := nativeSnapshot(id, model, true)
		snapshot.Descriptor.Kind = kind
		connectNode(t, h, id, id, snapshot, func(headers *tunnelv1.RequestHeaders, body [][]byte, reply func(*tunnelv1.AgentFrame) error) error {
			got, err := tunnelwire.UnmarshalMessagesRequest(headers.Payload)
			if err != nil || !got.Native || !strings.Contains(string(got.JSON), `"cache_control"`) {
				return errors.New("mixed Messages request was converted to the CLI bridge")
			}
			return handle(headers, body, reply)
		})
	}
	const body = `{"model":"claude-x","max_tokens":128,"messages":[{"role":"user","content":"hello"}],"cache_control":{"type":"ephemeral"}}`
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/messages", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-API-Key", goodKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "future-assistant/1")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("mixed Messages route returned HTTP %d", resp.StatusCode)
	}
}

func TestHarnessRateLimitDoesNotSwitchPaths(t *testing.T) {
	for _, native := range []bool{false, true} {
		var logs strings.Builder
		cfg := httpapi.Config{Verifier: acceptingVerifier(), Logger: slog.New(slog.NewJSONHandler(&logs, nil))}
		path, reason := "native", "no_session_store"
		if !native {
			cfg.MessagesSessions = discardingStore{}
			path, reason = "mcp_bridge", "claude_bridge"
		}
		srv, h := newServer(t, cfg)
		sub := nativeSnapshot("subscription", "claude-opus-5-5", true)
		sub.Descriptor.Kind = rt.KindClaude
		var calls atomic.Int32
		connectNode(t, h, "cli", "subscription", sub, func(req *tunnelv1.RequestHeaders, _ [][]byte, _ func(*tunnelv1.AgentFrame) error) error {
			calls.Add(1)
			got, err := tunnelwire.UnmarshalMessagesRequest(req.Payload)
			if err != nil || got.Native != native {
				return errors.New("wrong Claude execution path")
			}
			return &gatewaytest.WireError{Code: string(rt.ErrorRateLimited), Message: rt.ClaudeTemporaryLimit, Retryable: true}
		})
		req, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/messages", strings.NewReader(`{"model":"claude-opus-5-5","max_tokens":128,"messages":[{"role":"user","content":"hello"}]}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-API-Key", goodKey)
		req.Header.Set("User-Agent", "deepseek-harness/0.3.0-rc.2 private-marker")
		req.Header.Set("Content-Type", "application/json")
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		srv.Close()
		if !strings.Contains(logs.String(), `"path":"`+path+`"`) || !strings.Contains(logs.String(), `"reason":"`+reason+`"`) || strings.Contains(logs.String(), "private-marker") {
			t.Fatalf("missing route reason %q or leaked client information", reason)
		}
		if err != nil || resp.StatusCode != 429 || !strings.Contains(string(data), "rate_limit_error") || calls.Load() != 1 {
			t.Fatalf("native=%t: calls=%d, HTTP %d, result=%s err=%v", native, calls.Load(), resp.StatusCode, data, err)
		}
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
			eventsHandler := messagesEventsHandler(events, nil, nil)
			handler := func(req *tunnelv1.RequestHeaders, body [][]byte, reply func(*tunnelv1.AgentFrame) error) error {
				got, err := tunnelwire.UnmarshalMessagesRequest(req.Payload)
				if err != nil || got.Native {
					return errors.New("expected CLI bridge")
				}
				return eventsHandler(req, body, reply)
			}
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

type pinnedToolStore struct {
	discardingStore
	finished chan bool
	expired  bool
}

func (s pinnedToolStore) Claim(_ context.Context, ids []string, tenant, key, model string) (messagesession.Record, func(context.Context, bool) error, error) {
	if s.expired {
		return messagesession.Record{}, nil, messagesession.ErrExpired
	}
	c := scheduler.Candidate{NodeID: "cli", RuntimeID: "subscription", Kind: rt.KindClaude, Model: model}
	return messagesession.Record{TenantID: tenant, KeyID: key, Model: model, IDs: ids, Candidate: c}, func(_ context.Context, committed bool) error { s.finished <- committed; return nil }, nil
}

func TestBridgeContinuationDeliveryOnRateLimit(t *testing.T) {
	const body = `{"model":"claude-opus-5-5","max_tokens":128,"tools":[{"name":"Read","input_schema":{"type":"object"}}],"messages":[{"role":"user","content":"hello"},{"role":"assistant","content":[{"type":"tool_use","id":"toolu_aisw_one","name":"Read","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_aisw_one","content":"result"},{"type":"text","text":"more"}]}]}`
	for _, tc := range []struct {
		name    string
		state   rt.ToolDelivery
		expired bool
		commit  bool
	}{
		{"old_agent", rt.ToolDeliveryUnknown, false, true},
		{"held", rt.ToolNotApplied, false, false},
		{"already_applied", rt.ToolApplied, false, true},
		{"expired_mixed", rt.ToolDeliveryUnknown, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := pinnedToolStore{finished: make(chan bool, 2), expired: tc.expired}
			srv, h := newServer(t, httpapi.Config{Verifier: acceptingVerifier(), MessagesSessions: store})
			sub := nativeSnapshot("subscription", "claude-opus-5-5", true)
			sub.Descriptor.Kind = rt.KindClaude
			var calls atomic.Int32
			connectNode(t, h, "cli", "subscription", sub, func(*tunnelv1.RequestHeaders, [][]byte, func(*tunnelv1.AgentFrame) error) error {
				calls.Add(1)
				return &gatewaytest.WireError{Code: string(rt.ErrorRateLimited), Message: rt.ClaudeTemporaryLimit, Retryable: true, ToolDelivery: tunnelv1.ToolDelivery(tc.state)}
			})
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/messages", strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("X-API-Key", goodKey)
			req.Header.Set("Content-Type", "application/json")
			resp, err := srv.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			_, _ = io.Copy(io.Discard, resp.Body)
			srv.Close()
			if tc.expired {
				if resp.StatusCode != 409 || calls.Load() != 0 || len(store.finished) != 0 {
					t.Fatalf("expired mixed continuation: HTTP %d, calls %d", resp.StatusCode, calls.Load())
				}
			} else if resp.StatusCode != 429 || calls.Load() != 1 || len(store.finished) != 1 || <-store.finished != tc.commit {
				t.Fatalf("incorrect rate limit/lease: HTTP %d, calls %d", resp.StatusCode, calls.Load())
			}
		})
	}
}

// All three front doors must stop after the first Claude refusal, even
// when a second eligible subscription is ready.
func TestClaudeLimitAcrossConversationEndpoints(t *testing.T) {
	for path, body := range map[string]string{
		"/v1/messages":         `{"model":"claude-x","max_tokens":128,"messages":[{"role":"user","content":"hello"}]}`,
		"/v1/chat/completions": `{"model":"claude-x","messages":[{"role":"user","content":"hello"}]}`,
		"/v1/responses":        `{"model":"claude-x","input":"hello","store":false}`,
	} {
		t.Run(path, func(t *testing.T) {
			srv, h := newServer(t, httpapi.Config{Verifier: acceptingVerifier(), MessagesSessions: discardingStore{}})
			var calls atomic.Int32
			for _, id := range []string{"primary", "secondary"} {
				snap := nativeSnapshot(id, "claude-x", true)
				snap.Descriptor.Kind = rt.KindClaude
				connectNode(t, h, id, id, snap, func(*tunnelv1.RequestHeaders, [][]byte, func(*tunnelv1.AgentFrame) error) error {
					calls.Add(1)
					return &gatewaytest.WireError{Code: string(rt.ErrorRateLimited), Message: rt.ClaudeTemporaryLimit, Retryable: true}
				})
			}
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+path, strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+goodKey)
			req.Header.Set("Content-Type", "application/json")
			resp, err := srv.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			data, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != 429 || calls.Load() != 1 {
				t.Fatalf("HTTP %d calls=%d, %s", resp.StatusCode, calls.Load(), clip(string(data)))
			}
		})
	}
}
