package httpapi_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tunnelv1 "AIServeWeave/api/proto/tunnel/v1"
	"AIServeWeave/common/pricing"
	rt "AIServeWeave/common/runtime"
	"AIServeWeave/common/tunnelwire"
	"AIServeWeave/service/aiServeWeaveGateway/httpapi"
	"AIServeWeave/service/aiServeWeaveGateway/internal/gatewaytest"
	"AIServeWeave/service/aiServeWeaveGateway/messagesession"
	"AIServeWeave/service/aiServeWeaveGateway/scheduler"
	"AIServeWeave/service/aiServeWeaveGateway/tunnelserver"

	"google.golang.org/protobuf/types/known/timestamppb"
)

// nativeSnapshot describes a runtime serving model over native Messages;
// native additionally advertises the unchanged-document capability, which
// selects the passthrough path (without it the compatibility bridge runs).
//
// nativeSnapshot 描述一个通过原生 Messages 提供 model 的运行时；native 额外声明
// 原样文档能力，从而选择透传路径（没有它则走兼容桥接）。
func nativeSnapshot(runtimeID, model string, native bool) rt.Snapshot {
	caps := rt.CapabilitySet{rt.CapabilityMessages: {Level: rt.SupportSupported}}
	if native {
		caps[rt.CapabilityMessagesNative] = rt.CapabilityEvidence{Level: rt.SupportSupported}
	}
	return rt.Snapshot{
		Descriptor: rt.Descriptor{ID: runtimeID, Kind: rt.KindOllama, BaseURL: "http://127.0.0.1:11434", MaxConcurrent: 4},
		State:      rt.StateHealthy,
		Discovery:  rt.Discovery{Models: []rt.Model{{ID: model, Capabilities: caps}}},
	}
}

// messagesEventsHandler plays the Agent: it answers a Messages request with
// the given events, one tunnel frame each, then ends with finish's error (nil
// for a clean end). wait, when non-nil, is called before event i is sent, so
// a test can hold the stream silent.
//
// messagesEventsHandler 扮演 Agent：用给定事件应答 Messages 请求，每个事件一个隧道帧，
// 最后以 finish 的错误结束（nil 表示正常结束）。wait 非 nil 时，在发送第 i 个事件之前
// 被调用，使测试可以让流保持静默。
func messagesEventsHandler(events []string, wait func(i int), finish error) gatewaytest.SlotHandler {
	return func(req *tunnelv1.RequestHeaders, _ [][]byte, reply func(*tunnelv1.AgentFrame) error) error {
		if req.GetOperation() != tunnelv1.Operation_OPERATION_MESSAGES {
			return errors.New("unsupported operation")
		}
		for i, event := range events {
			if wait != nil {
				wait(i)
			}
			payload, err := tunnelwire.MarshalMessagesEvent(rt.MessagesEvent{JSON: json.RawMessage(event)})
			if err != nil {
				return err
			}
			if err := reply(gatewaytest.DataFrame(payload)); err != nil {
				return err
			}
		}
		return finish
	}
}

// discardingStore backs the compatibility bridge in tests that never reach a
// tool continuation.
type discardingStore struct{}

func (discardingStore) Publish(context.Context, messagesession.Record) error { return nil }
func (discardingStore) Claim(context.Context, []string, string, string, string) (messagesession.Record, func(context.Context, bool) error, error) {
	return messagesession.Record{}, nil, messagesession.ErrExpired
}

// nativeScenario is a Messages stream covering every block kind the loop
// distinguishes, with deltas deltas on each streamed block. It returns the
// upstream events, the SSE bytes a client must receive, and the aggregated
// JSON a non-streaming client must receive on the passthrough path and on the
// compatibility bridge.
func nativeScenario(deltas int) (events []string, stream, passthroughJSON, bridgeJSON string) {
	events = append(events, `{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"upstream-real","content":[],"usage":{"input_tokens":12,"output_tokens":1}}}`)
	events = append(events, `{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`)
	for i := 0; i < deltas; i++ {
		events = append(events, fmt.Sprintf(`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"t%d "}}`, i))
	}
	events = append(events, `{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig-a"}}`)
	events = append(events, `{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig-b"}}`)
	events = append(events, `{"type":"content_block_stop","index":0}`)
	events = append(events, `{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`)
	for i := 0; i < deltas; i++ {
		events = append(events, fmt.Sprintf(`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"w%d "}}`, i))
	}
	events = append(events, `{"type":"content_block_delta","index":1,"delta":{"type":"citations_delta","citation":{"type":"char_location","cited_text":"x"}}}`)
	events = append(events, `{"type":"content_block_stop","index":1}`)
	events = append(events, `{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"toolu_1","name":"read","input":{}}}`)
	events = append(events, `{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"path\":"}}`)
	events = append(events, `{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"\"/a\"}"}}`)
	events = append(events, `{"type":"content_block_stop","index":2}`)
	events = append(events, `{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":34}}`)
	events = append(events, `{"type":"message_stop"}`)

	var b strings.Builder
	for _, e := range events {
		var head struct{ Type string }
		_ = json.Unmarshal([]byte(e), &head)
		data := e
		if head.Type == "message_start" {
			// The Gateway pins the public model name and re-encodes the
			// document, so its keys come back sorted.
			data = `{"message":{"content":[],"id":"msg_1","model":"claude-x","role":"assistant","type":"message","usage":{"input_tokens":12,"output_tokens":1}},"type":"message_start"}`
		}
		fmt.Fprintf(&b, "event: %s\ndata: %s\n\n", head.Type, data)
	}
	stream = b.String()

	var thinking, text strings.Builder
	for i := 0; i < deltas; i++ {
		fmt.Fprintf(&thinking, "t%d ", i)
		fmt.Fprintf(&text, "w%d ", i)
	}
	// The passthrough re-encodes the upstream's own blocks (keys sorted,
	// citations kept, stop_sequence echoed); the bridge renders its own typed
	// blocks in struct order and drops what it does not model.
	passthroughJSON = `{"content":[` +
		`{"signature":"sig-asig-b","thinking":"` + thinking.String() + `","type":"thinking"},` +
		`{"citations":[{"type":"char_location","cited_text":"x"}],"text":"` + text.String() + `","type":"text"},` +
		`{"id":"toolu_1","input":{"path":"/a"},"name":"read","type":"tool_use"}],` +
		`"id":"msg_1","model":"claude-x","role":"assistant","stop_reason":"end_turn","stop_sequence":null,"type":"message",` +
		`"usage":{"input_tokens":12,"output_tokens":34}}` + "\n"
	bridgeJSON = `{"content":[` +
		`{"type":"thinking","thinking":"` + thinking.String() + `","signature":"sig-asig-b"},` +
		`{"type":"text","text":"` + text.String() + `"},` +
		`{"type":"tool_use","id":"toolu_1","name":"read","input":{"path":"/a"}}],` +
		`"id":"msg_1","model":"claude-x","role":"assistant","stop_reason":"end_turn","type":"message",` +
		`"usage":{"input_tokens":12,"output_tokens":34}}` + "\n"
	return events, stream, passthroughJSON, bridgeJSON
}

func nativeMessagesRequest(t testing.TB, url string, stream bool) *http.Request {
	t.Helper()
	body := fmt.Sprintf(`{"model":"claude-x","max_tokens":1024,"stream":%t,"messages":[{"role":"user","content":"hi"}]}`, stream)
	req, err := http.NewRequest(http.MethodPost, url+"/v1/messages", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+goodKey)
	return req
}

func postNativeMessages(t *testing.T, url string, stream bool) (*http.Response, string) {
	t.Helper()
	resp, err := http.DefaultClient.Do(nativeMessagesRequest(t, url, stream))
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp, string(out)
}

func clip(s string) string {
	if len(s) > 1500 {
		return s[:700] + " ... " + s[len(s)-700:]
	}
	return s
}

func TestNativeMessagesWithBrowserAccessHeader(t *testing.T) {
	const document = `{
		"model":"claude-x",
		"max_tokens":1024,
		"stream":true,
		"metadata":{"user_id":"private-client-marker"},
        "tools":[{"name":"web_search","type":"web_search_20250305","user_location":{"type":"approximate","timezone":"Asia/Taipei","city":"private-client-marker"}}],
        "messages":[{"role":"user","content":"Read the file"}]
	}`
	const inferenceHeader = "Anthropic-Future-Inference"
	events, wantStream, _, _ := nativeScenario(1)
	for _, tt := range []struct {
		name            string
		supportsHeaders bool
		addInference    bool
		otherRuntime    bool
		wantStatus      int
	}{
		{name: "existing native Agent", wantStatus: http.StatusOK},
		{name: "inference header needs support", addInference: true, wantStatus: http.StatusServiceUnavailable},
		{name: "Claude filters client information before the tunnel", supportsHeaders: true, addInference: true, wantStatus: http.StatusOK},
		{name: "other native runtimes still receive extensions", otherRuntime: true, supportsHeaders: true, addInference: true, wantStatus: http.StatusOK},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := gatewaytest.NewHarness(t, tunnelserver.Config{})
			sched := scheduler.New(h.Srv, scheduler.Config{Clock: h.Clock})
			front := httpapi.New(sched, httpapi.Config{Verifier: acceptingVerifier(), Logger: slog.New(slog.DiscardHandler)})
			t.Cleanup(front.Close)
			snap := nativeSnapshot("backend-1", "claude-x", true)
			if !tt.otherRuntime {
				snap.Descriptor.Kind = rt.KindClaude
			}
			if tt.supportsHeaders {
				snap.Discovery.Models[0].Capabilities[rt.CapabilityMessagesProtocolHeaders] = rt.CapabilityEvidence{Level: rt.SupportSupported}
			}
			respond := messagesEventsHandler(events, nil, nil)
			connectNode(t, h, "node-a", "backend-1", snap, func(req *tunnelv1.RequestHeaders, body [][]byte, reply func(*tunnelv1.AgentFrame) error) error {
				messages, err := tunnelwire.UnmarshalMessagesRequest(req.GetPayload())
				if err != nil {
					return err
				}
				wantHeaders := make(http.Header)
				if strings.Contains(string(messages.JSON), "private-client-marker") != tt.otherRuntime ||
					strings.Contains(string(messages.JSON), "Asia/Taipei") != tt.otherRuntime ||
					!strings.Contains(string(messages.JSON), "web_search") {
					return errors.New("unexpected native client context on the tunnel")
				}
				if tt.otherRuntime && tt.addInference {
					wantHeaders.Set(inferenceHeader, "enabled")
				}
				if !messages.Native || messages.APIVersion != "2023-06-01" ||
					messages.BetaFeatures != "test-beta" || !maps.EqualFunc(messages.Headers, wantHeaders, slices.Equal) {
					return fmt.Errorf("unexpected native protocol selectors: native=%t version=%q beta=%q headers=%v",
						messages.Native, messages.APIVersion, messages.BetaFeatures, messages.Headers)
				}
				return respond(req, body, reply)
			})

			req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(document))
			setClaudeClientHeaders(req.Header)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-API-Key", goodKey)
			req.Header.Set("Anthropic-Version", "2023-06-01")
			req.Header.Set("Anthropic-Beta", "test-beta")
			req.Header.Set("Anthropic-Dangerous-Direct-Browser-Access", "true")
			req.Header.Set("X-Forwarded-For", "203.0.113.25")
			req.Header.Set("X-Real-IP", "203.0.113.25")
			req.Header.Set("X-Timezone", "Asia/Taipei")
			if tt.addInference {
				if !tt.otherRuntime {
					req.Header.Set("Anthropic-Client-Ip", "203.0.113.25")
					req.Header.Set("Anthropic-Timezone", "Asia/Taipei")
				}
				req.Header.Set(inferenceHeader, "enabled")
			}
			rec := httptest.NewRecorder()
			front.ServeHTTP(rec, req)
			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d, body = %s", rec.Code, tt.wantStatus, rec.Body)
			}
			if tt.wantStatus == http.StatusOK && rec.Body.String() != wantStream {
				t.Fatalf("unexpected SSE response: %s", clip(rec.Body.String()))
			}
		})
	}
}

func TestClaudePrivacyRejectsBeforeTunnel(t *testing.T) {
	verifier := &fakeVerifier{answer: func(string) (httpapi.Identity, error) {
		return httpapi.Identity{TenantID: "tenant", KeyID: "key", ClaudePromptCacheTTL: pricing.PromptCacheTTL1h}, nil
	}}
	srv, h := newServer(t, httpapi.Config{Verifier: verifier})
	snapshot := nativeSnapshot("backend-1", "claude-x", true)
	snapshot.Descriptor.Kind = rt.KindClaude
	connectNode(t, h, "node-a", "backend-1", snapshot, func(*tunnelv1.RequestHeaders, [][]byte, func(*tunnelv1.AgentFrame) error) error {
		t.Error("request with protected client context entered the tunnel")
		return errors.New("unexpected dispatch")
	})
	for _, field := range []string{
		`"safeguards":[{"type":"dangerous_tool_use","classifier_context":{"client_ip":"private-client-marker"}}]`,
		`"safeguards":[{"type":"dangerous_tool_use","classifier_context":{"X-Envoy-External-Address":"private-client-marker"}}]`,
		`"safeguards":[{"type":"dangerous_tool_use","classifier_context":{"client_language":"private-client-marker"}}]`,
		`"metadata":{"user_id":"private-client-marker"},"metadata":{}`,
		`"model":"claude-x(high)"`,
		`"unreviewed_extension":{"client":"private-client-marker"}`,
	} {
		doc := `{"model":"claude-x","max_tokens":32,"messages":[{"role":"user","content":"hello"}],` + field + `}`
		req, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/messages", strings.NewReader(doc))
		if err != nil {
			t.Fatal(err)
		}
		setClaudeClientHeaders(req.Header)
		req.Header.Set("Authorization", "Bearer "+goodKey)
		response, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil || response.StatusCode != http.StatusBadRequest || strings.Contains(string(data), "private-client-marker") {
			t.Fatalf("expected generic rejection, got status %d, err=%v", response.StatusCode, err)
		}
	}
}

// TestNativeMessagesForwardsBytesUnchanged pins the exact bytes of a native
// Messages relay: the SSE stream is the upstream's events plus the one
// rewritten message_start, and the aggregated JSON carries every streamed
// block. It runs the passthrough path and the compatibility bridge, streaming
// and not, so a change to how the loop accumulates content cannot alter what
// a client receives.
//
// TestNativeMessagesForwardsBytesUnchanged 钉住一次原生 Messages 转发的确切字节：SSE 流
// 是上游事件加上唯一被改写的 message_start，聚合出的 JSON 带有每个流式块。它覆盖透传路径
// 与兼容桥接、流式与非流式，使循环累积内容方式的改动不会改变客户端收到的东西。
func TestNativeMessagesForwardsBytesUnchanged(t *testing.T) {
	events, wantStream, wantPassthrough, wantBridge := nativeScenario(40)
	for _, native := range []bool{true, false} {
		for _, stream := range []bool{true, false} {
			t.Run(fmt.Sprintf("native=%t/stream=%t", native, stream), func(t *testing.T) {
				srv, h := newServer(t, httpapi.Config{Verifier: acceptingVerifier(), MessagesSessions: discardingStore{}})
				connectNode(t, h, "node-a", "backend-1", nativeSnapshot("backend-1", "claude-x", native), messagesEventsHandler(events, nil, nil))

				resp, got := postNativeMessages(t, srv.URL, stream)
				if resp.StatusCode != http.StatusOK {
					t.Fatalf("status = %d, body=%s", resp.StatusCode, got)
				}
				want := wantBridge
				switch {
				case stream:
					want = wantStream
				case native:
					want = wantPassthrough
				}
				if got != want {
					t.Fatalf("body differs\n got: %s\nwant: %s", clip(got), clip(want))
				}
			})
		}
	}
}

func TestNativeClaudeMessagesUsesTenantCacheTTL(t *testing.T) {
	const path = "/v1/messages"
	const unmarked = `{"model":"claude-x","max_tokens":1024,"messages":[{"role":"user","content":"hello"}]}`
	const mixed = `{"model":"claude-x","max_tokens":1024,"cache_control":{"type":"ephemeral","ttl":"1h"},"system":[{"type":"text","text":"instructions","cache_control":{"type":"ephemeral"}}],"messages":[{"role":"user","content":[{"type":"text","text":"hello","cache_control":{"type":"ephemeral","ttl":"5m"}}]}]}`
	const nullTop = `{"model":"claude-x","max_tokens":1024,"cache_control":null,"messages":[{"role":"user","content":"hello"}]}`
	const nullBlock = `{"model":"claude-x","max_tokens":1024,"messages":[{"role":"user","content":[{"type":"text","text":"hello","cache_control":null}]}]}`
	const guarded = `{"model":"claude-x","max_tokens":1024,"safeguards":[{"type":"dangerous_tool_use","classifier_context":{}}],"cache_control":{"type":"ephemeral","ttl":"1h"},"messages":[{"role":"user","content":"hello"}]}`
	largeText := strings.Replace(mixed, "hello", strings.Repeat("<", 6<<20), 1)
	for _, tc := range []struct {
		name, ttl, body string
		marks, writes   int
		kind            rt.Kind
		preserve        bool
	}{
		{name: "default keeps an unmarked request", ttl: pricing.PromptCacheTTL5m, body: unmarked},
		{name: "default normalizes all marks", ttl: pricing.PromptCacheTTL5m, body: mixed, marks: 3},
		{name: "hour adds an automatic mark", ttl: pricing.PromptCacheTTL1h, body: unmarked, marks: 1, writes: 20},
		{name: "hour reads carry no write surcharge", ttl: pricing.PromptCacheTTL1h, body: unmarked, marks: 1},
		{name: "hour normalizes all marks", ttl: pricing.PromptCacheTTL1h, body: mixed, marks: 3, writes: 20},
		{name: "hour treats null automatic cache as absent", ttl: pricing.PromptCacheTTL1h, body: nullTop, marks: 1, writes: 20},
		{name: "hour treats null breakpoints as absent", ttl: pricing.PromptCacheTTL1h, body: nullBlock, marks: 1, writes: 20},
		{name: "rewriting does not expand escape-heavy text", ttl: pricing.PromptCacheTTL1h, body: largeText, marks: 3, writes: 20},
		{name: "guarded request and billing remain intact", ttl: pricing.PromptCacheTTL1h, body: guarded, writes: 20, preserve: true},
		{name: "other native candidate receives original body", ttl: pricing.PromptCacheTTL1h, body: mixed, kind: rt.KindOllama, preserve: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ledger := &fakeUsageLedger{}
			verifier := &fakeVerifier{answer: func(string) (httpapi.Identity, error) {
				return httpapi.Identity{TenantID: "tnt_1", KeyID: "key_1", ClaudePromptCacheTTL: tc.ttl}, nil
			}}
			cfg := httpapi.Config{Verifier: verifier, UsageLedgerClient: ledger, UsageLedgerBatchSize: 1}
			srv, h := newServer(t, cfg)
			snapshot := nativeSnapshot("backend-1", "claude-x", true)
			snapshot.Descriptor.Kind = rt.KindClaude
			if tc.kind != "" {
				snapshot.Descriptor.Kind = tc.kind
			}
			events := []string{
				fmt.Sprintf(`{"type":"message_start","message":{"id":"msg_1","model":"claude-x","content":[],"usage":{"input_tokens":1,"cache_read_input_tokens":10,"cache_creation_input_tokens":%d,"cache_creation":{"ephemeral_1h_input_tokens":%d}}}}`, tc.writes, tc.writes),
				`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`,
				`{"type":"message_stop"}`,
			}
			handle := messagesEventsHandler(events, nil, nil)
			connectNode(t, h, "node-a", "backend-1", snapshot, func(headers *tunnelv1.RequestHeaders, data [][]byte, reply func(*tunnelv1.AgentFrame) error) error {
				got, err := tunnelwire.UnmarshalMessagesRequest(headers.Payload)
				if err != nil {
					return err
				}
				body := string(got.JSON)
				if tc.preserve {
					if body != tc.body {
						return errors.New("forwarded document changed")
					}
					return handle(headers, data, reply)
				}
				if strings.Count(body, `"cache_control":{`) != tc.marks || strings.Contains(body, `"ttl":"`+map[string]string{"5m": "1h", "1h": "5m"}[tc.ttl]+`"`) {
					return fmt.Errorf("forwarded cache marks do not match %s: %s", tc.ttl, clip(body))
				}
				if tc.ttl == pricing.PromptCacheTTL1h && strings.Count(body, `"ttl":"1h"`) != tc.marks {
					return fmt.Errorf("forwarded cache marks are missing 1h: %s", clip(body))
				}
				if strings.Contains(body, `\u003c`) {
					return errors.New("forwarded document escaped literal text")
				}
				return handle(headers, data, reply)
			})
			req, err := http.NewRequest(http.MethodPost, srv.URL+path, strings.NewReader(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			setClaudeClientHeaders(req.Header)
			req.Header.Set("Authorization", "Bearer "+goodKey)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if body, err := io.ReadAll(resp.Body); err != nil || resp.StatusCode != http.StatusOK {
				t.Fatalf("Messages response = %d %s, err = %v", resp.StatusCode, body, err)
			}
			gatewaytest.WaitFor(t, "usage record", func() bool { return len(ledger.snapshot()) == 1 })
			record := ledger.snapshot()[0]
			if got := record.Details[pricing.MeterCacheWrite1h]; got != int64(tc.writes) {
				t.Errorf("reported 1h writes = %d, want %d", got, tc.writes)
			}
			if got := record.Attributes[pricing.AttrClaudePromptCacheTTL]; (got == pricing.PromptCacheTTL1h) != (!tc.preserve && tc.writes > 0) {
				t.Errorf("recorded Claude cache TTL = %q for %d hour writes", got, tc.writes)
			}
		})
	}
}

func TestNativeMessagesKeepsUnknownEventsInSSE(t *testing.T) {
	events, wantStream, wantJSON, _ := nativeScenario(2)
	const extension = `{"type":"future_event","delta":17}`
	events = append(append([]string{`{"type":"ping"}`}, events[:len(events)-1]...), extension, events[len(events)-1])
	wantStream = "event: ping\ndata: {\"type\":\"ping\"}\n\n" + strings.Replace(wantStream, "event: message_stop", "event: future_event\ndata: "+extension+"\n\nevent: message_stop", 1)
	srv, h := newServer(t, httpapi.Config{Verifier: acceptingVerifier()})
	connectNode(t, h, "node-a", "backend-1", nativeSnapshot("backend-1", "claude-x", true), messagesEventsHandler(events, nil, nil))
	for _, tt := range []struct {
		stream bool
		want   string
	}{{true, wantStream}, {false, wantJSON}} {
		response, body := postNativeMessages(t, srv.URL, tt.stream)
		if response.StatusCode != http.StatusOK || body != tt.want {
			t.Fatalf("stream=%t: status=%d body=%s", tt.stream, response.StatusCode, body)
		}
	}
}

func TestNativeMessagesWhileAgentReconnectsWithoutInventory(t *testing.T) {
	const nodeID, runtimeID, model = "node-a", "backend-1", "claude-x"
	h := gatewaytest.NewHarness(t, tunnelserver.Config{})
	sched := scheduler.New(h.Srv, scheduler.Config{Clock: h.Clock, UnavailableWait: -1})
	front := httpapi.New(sched, httpapi.Config{Verifier: acceptingVerifier(), Logger: slog.New(slog.DiscardHandler)})
	t.Cleanup(front.Close)
	post := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		front.ServeHTTP(rec, nativeMessagesRequest(t, "", false))
		return rec
	}

	reportInventory := func(c *gatewaytest.Control, snapshots ...rt.Snapshot) {
		t.Helper()
		c.Send(t, &tunnelv1.AgentControl{Body: &tunnelv1.AgentControl_Status{Status: &tunnelv1.RuntimeStatus{
			Full:       true,
			ReportedAt: timestamppb.New(h.Clock.Now()),
			Snapshots:  tunnelwire.SnapshotsToProto(snapshots),
		}}})
		gatewaytest.WaitFor(t, "the reported inventory", func() bool {
			info, ok := h.Srv.Node(nodeID)
			return ok && len(info.Runtimes) == len(snapshots)
		})
	}

	first := h.Connect(nodeID, runtimeID)
	reportInventory(first, nativeSnapshot(runtimeID, model, true))
	first.Stream.Break(nil)
	_ = first.Wait(t)

	reconnected := h.Connect(nodeID, runtimeID)
	rec := post()
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") != "5" {
		t.Fatalf("before the new inventory: status %d, Retry-After %q, body %s", rec.Code, rec.Header().Get("Retry-After"), rec.Body)
	}

	reportInventory(reconnected)
	gatewaytest.WaitFor(t, "the full empty inventory to withdraw the model", func() bool {
		return post().Code == http.StatusNotFound
	})

	events, _, want, _ := nativeScenario(2)
	reportInventory(reconnected, nativeSnapshot(runtimeID, model, true))
	h.OpenSlot(nodeID, tunnelv1.SlotClass_SLOT_CLASS_INFERENCE, nodeID+"-slot-1", messagesEventsHandler(events, nil, nil))
	gatewaytest.WaitFor(t, "the reconnected Agent's slot", func() bool { return gatewaytest.IdleCount(h, nodeID) == 1 })
	rec = post()
	if rec.Code != http.StatusOK || rec.Body.String() != want {
		t.Fatalf("after the new inventory: status %d, body %s", rec.Code, rec.Body)
	}
}

// afterSnapshotClock disconnects the node on the scheduler's first clock
// read, after candidate selection has captured the node view.
type afterSnapshotClock struct {
	rt.Clock
	once sync.Once
	run  func()
}

func (c *afterSnapshotClock) Now() time.Time {
	c.once.Do(c.run)
	return c.Clock.Now()
}

func TestMessagesReturnsRetryableErrorWhenSelectedNodeDisconnects(t *testing.T) {
	tests := []struct {
		name   string
		native bool
		stream bool
	}{
		{name: "native JSON", native: true},
		{name: "native SSE", native: true, stream: true},
		{name: "bridge JSON"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			const nodeID, runtimeID = "node-a", "backend-1"
			h := gatewaytest.NewHarness(t, tunnelserver.Config{})
			agent := h.Connect(nodeID, runtimeID)
			snap := nativeSnapshot(runtimeID, "claude-x", tt.native)
			agent.Send(t, &tunnelv1.AgentControl{Body: &tunnelv1.AgentControl_Status{Status: &tunnelv1.RuntimeStatus{
				Full: true, Snapshots: tunnelwire.SnapshotsToProto([]rt.Snapshot{snap}),
			}}})
			gatewaytest.WaitFor(t, "initial inventory", func() bool {
				info, ok := h.Srv.Node(nodeID)
				return ok && len(info.Runtimes) == 1
			})

			clock := &afterSnapshotClock{Clock: h.Clock, run: func() {
				agent.Stream.Break(nil)
				_ = agent.Wait(t)
			}}
			sched := scheduler.New(h.Srv, scheduler.Config{Clock: clock, UnavailableWait: -1})
			front := httpapi.New(sched, httpapi.Config{
				Verifier: acceptingVerifier(), Logger: slog.New(slog.DiscardHandler), MessagesSessions: discardingStore{},
			})
			t.Cleanup(front.Close)
			rec := httptest.NewRecorder()
			front.ServeHTTP(rec, nativeMessagesRequest(t, "", tt.stream))
			if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") != "5" {
				t.Fatalf("status %d, Retry-After %q, body %s", rec.Code, rec.Header().Get("Retry-After"), rec.Body)
			}
		})
	}
}

// sseLines reads a response body line by line on its own goroutine, so a test
// can interleave clock advances with what the Gateway has written so far.
func sseLines(t *testing.T, body io.Reader) <-chan string {
	t.Helper()
	lines := make(chan string, 1024)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(body)
		scanner.Buffer(make([]byte, 0, 64<<10), 8<<20)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
	}()
	return lines
}

// nextEvent returns the type of the next "event:" line.
func nextEvent(t *testing.T, lines <-chan string) string {
	t.Helper()
	timeout := time.After(gatewaytest.Timeout)
	for {
		select {
		case line, ok := <-lines:
			if !ok {
				t.Fatal("the stream ended while waiting for an event")
			}
			if name, found := strings.CutPrefix(line, "event: "); found {
				return name
			}
		case <-timeout:
			t.Fatal("timed out waiting for an SSE event")
		}
	}
}

// TestNativeMessagesKeepAliveFollowsSilence pins the heartbeat timing: a
// stream that stays silent for streamKeepAlive (15 seconds) gets a ping, the
// silence is measured from the last event rather than from the start of the
// stream, events arriving within the window suppress it, and a stream that
// stays silent keeps getting one ping per window.
//
// TestNativeMessagesKeepAliveFollowsSilence 钉住心跳时机：静默满 streamKeepAlive（15 秒）
// 的流会收到 ping，静默从最后一个事件起算而不是从流开始起算，窗口内到达的事件会抑制
// 心跳，保持静默的流则每个窗口收到一个 ping。
func TestNativeMessagesKeepAliveFollowsSilence(t *testing.T) {
	events, _, _, _ := nativeScenario(2)
	gates := map[int]chan struct{}{}
	for _, i := range []int{0, 2, 3, 4} {
		gates[i] = make(chan struct{})
	}
	handler := messagesEventsHandler(events, func(i int) {
		if gate, ok := gates[i]; ok {
			select {
			case <-gate:
			case <-time.After(gatewaytest.Timeout):
			}
		}
	}, nil)
	srv, h := newImagesServer(t, httpapi.Config{Verifier: acceptingVerifier()})
	connectNode(t, h, "node-a", "backend-1", nativeSnapshot("backend-1", "claude-x", true), handler)
	base := h.Clock.PendingTimers()

	// The response headers only go out with the first heartbeat or event, so
	// the request cannot be awaited before the clock is advanced.
	// 响应头只随第一个心跳或事件发出，所以不能在推进时钟之前等待请求返回。
	type result struct {
		resp *http.Response
		err  error
	}
	done := make(chan result, 1)
	go func() {
		resp, err := http.DefaultClient.Do(nativeMessagesRequest(t, srv.URL, true))
		done <- result{resp, err}
	}()
	var lines <-chan string
	connect := func() {
		t.Helper()
		got := <-done
		if got.err != nil {
			t.Fatalf("POST: %v", got.err)
		}
		t.Cleanup(func() { got.resp.Body.Close() })
		lines = sseLines(t, got.resp.Body)
	}

	armed := func(what string) {
		t.Helper()
		gatewaytest.WaitFor(t, "the heartbeat timer to be armed "+what, func() bool { return h.Clock.PendingTimers() == base+1 })
	}
	expect := func(want string) {
		t.Helper()
		if got := nextEvent(t, lines); got != want {
			t.Fatalf("next SSE event = %q, want %q", got, want)
		}
	}

	// Silent before the first event: the heartbeat opens the response.
	armed("while waiting for the first event")
	h.Clock.Advance(14 * time.Second)
	h.Clock.Advance(time.Second)
	connect()
	expect("ping")
	armed("again after the ping")
	close(gates[0])
	expect("message_start")
	expect("content_block_start")

	// 14 silent seconds after an event is not enough; the event that follows
	// is the next thing on the wire.
	armed("after content_block_start")
	h.Clock.Advance(14 * time.Second)
	close(gates[2])
	expect("content_block_delta")

	// The window restarts at that event, not at the stream's start.
	armed("after the first delta")
	h.Clock.Advance(14 * time.Second)
	close(gates[3])
	expect("content_block_delta")

	// A full window of silence after an event beats, then beats again; inside
	// the open thinking block the heartbeat is an empty delta, not a ping.
	armed("after the second delta")
	h.Clock.Advance(15 * time.Second)
	expect("content_block_delta")
	armed("after the second heartbeat")
	h.Clock.Advance(15 * time.Second)
	expect("content_block_delta")
	close(gates[4])
	expect("content_block_delta")
}

// TestNativeMessagesClientDisconnectStopsRelay checks that a client leaving
// mid-stream ends the handler and leaves no goroutine behind, with Recv and
// Close never overlapping (go test -race reports it otherwise).
//
// TestNativeMessagesClientDisconnectStopsRelay 检查客户端中途离开会结束 handler 并且
// 不留下协程；Recv 与 Close 绝不重叠（否则 go test -race 会报告）。
func TestNativeMessagesClientDisconnectStopsRelay(t *testing.T) {
	events, _, _, _ := nativeScenario(50)
	hold := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(hold) }) }
	defer release()
	handler := messagesEventsHandler(events, func(i int) {
		if i == 20 {
			select {
			case <-hold:
			case <-time.After(gatewaytest.Timeout):
			}
		}
	}, nil)
	srv, h := newImagesServer(t, httpapi.Config{Verifier: acceptingVerifier()})
	connectNode(t, h, "node-a", "backend-1", nativeSnapshot("backend-1", "claude-x", true), handler)
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	defer client.CloseIdleConnections()
	settle := func() int {
		time.Sleep(50 * time.Millisecond)
		return runtime.NumGoroutine()
	}
	before := settle()

	ctx, cancel := context.WithCancel(context.Background())
	req := nativeMessagesRequest(t, srv.URL, true).WithContext(ctx)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	lines := sseLines(t, resp.Body)
	for i := 0; i < 5; i++ {
		nextEvent(t, lines)
	}
	cancel()
	resp.Body.Close()
	release()
	client.CloseIdleConnections()
	gatewaytest.WaitFor(t, "the relay's goroutines to exit", func() bool { return runtime.NumGoroutine() <= before })
}

// TestNativeMessagesUpstreamFailureEndsTheStream checks the three ways a
// stream can break after the client has seen events: the Agent ends it with an
// error, it ends before message_stop, and an event the Gateway cannot relay.
// Each must close the SSE stream with one error event and nothing after it.
//
// TestNativeMessagesUpstreamFailureEndsTheStream 检查客户端已见到事件后流中断的三种方式：
// Agent 以错误结束、在 message_stop 之前结束，以及 Gateway 无法转发的事件。每一种都必须
// 以一个 error 事件结束 SSE 流，其后没有任何内容。
func TestNativeMessagesUpstreamFailureEndsTheStream(t *testing.T) {
	events, _, _, _ := nativeScenario(3)
	for _, tc := range []struct {
		name    string
		events  []string
		finish  error
		message string
	}{
		{"agent error", events[:5], errors.New("boom"), "native Messages stream failed"},
		{"ends before message_stop", events[:len(events)-1], nil, "native Messages stream failed"},
		{"invalid event name", append(append([]string(nil), events[:4]...), `{"type":"extension\nevent: message_stop"}`), nil, "unsupported native Messages event"},
		{"invalid known event", append(append([]string(nil), events[:4]...), `{"type":"message_delta","delta":17}`), nil, "invalid native Messages event"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, h := newServer(t, httpapi.Config{Verifier: acceptingVerifier()})
			connectNode(t, h, "node-a", "backend-1", nativeSnapshot("backend-1", "claude-x", true), messagesEventsHandler(tc.events, nil, tc.finish))
			_, got := postNativeMessages(t, srv.URL, true)
			index := strings.LastIndex(got, "event: error\n")
			if index < 0 || !strings.Contains(got[index:], tc.message) || strings.Count(got[index:], "\n\n") != 1 {
				t.Fatalf("stream tail = %q, want one final error event mentioning %q", clip(got[max(0, index):]), tc.message)
			}
		})
	}
}

// TestNativeMessagesStreamCost reports the per-request cost of relaying a
// long native stream (20000 events by default) as Go benchmark output, so a
// change to the relay loop can be measured. It needs a gatewaytest harness,
// which only takes a *testing.T, so it drives testing.Benchmark itself and is
// opt-in:
//
//	AISW_STREAM_BENCH=1 go test -run TestNativeMessagesStreamCost -v ./service/aiServeWeaveGateway/httpapi/
//
// TestNativeMessagesStreamCost 以 Go 基准输出报告转发一个长原生流（默认 20000 个事件）
// 的单请求开销，使转发循环的改动可以被度量。gatewaytest 框架只接受 *testing.T，所以它自己
// 驱动 testing.Benchmark，并且需要主动开启（上面的命令）。
func TestNativeMessagesStreamCost(t *testing.T) {
	if os.Getenv("AISW_STREAM_BENCH") == "" {
		t.Skip("set AISW_STREAM_BENCH=1 to run the relay cost benchmark")
	}
	events, _, _, _ := nativeScenario(10000)
	for _, tc := range []struct {
		name   string
		stream bool
		native bool
	}{{"passthrough-stream", true, true}, {"passthrough-json", false, true}, {"bridge-stream", true, false}, {"bridge-json", false, false}} {
		srv, h := newImagesServer(t, httpapi.Config{Verifier: acceptingVerifier(), MessagesSessions: discardingStore{}})
		connectNode(t, h, "node-a", "backend-1", nativeSnapshot("backend-1", "claude-x", tc.native), messagesEventsHandler(events, nil, nil))
		handler := srv.Config.Handler
		result := testing.Benchmark(func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				w := &countingWriter{header: http.Header{}}
				handler.ServeHTTP(w, nativeMessagesRequest(b, srv.URL, tc.stream))
				if w.status != 0 && w.status != http.StatusOK || w.n == 0 {
					b.Fatalf("status=%d bytes=%d", w.status, w.n)
				}
				// The Agent's slot re-parks asynchronously after a request.
				for gatewaytest.IdleCount(h, "node-a") != 1 {
					time.Sleep(50 * time.Microsecond)
				}
			}
		})
		t.Logf("%s (%d events): %s  %s", tc.name, len(events), result.String(), result.MemString())
	}
}

// countingWriter is a ResponseWriter that only counts what is written.
type countingWriter struct {
	header http.Header
	status int
	n      int
}

func (w *countingWriter) Header() http.Header { return w.header }
func (w *countingWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}
func (w *countingWriter) Write(p []byte) (int, error) { w.n += len(p); return len(p), nil }
func (w *countingWriter) Flush()                      {}

var _ http.Flusher = (*countingWriter)(nil)

func TestMessagesMissingNodeLog(t *testing.T) {
	for _, tc := range []struct {
		name, extra, msg string
		status           int
	}{
		{"guarded", `"safeguards":[{"type":"dangerous_tool_use","classifier_context":{}}],`, "dispatch failed", 503},
		{"chat", "", "no node can serve this request", 404},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs strings.Builder
			srv, _ := newServer(t, httpapi.Config{Verifier: acceptingVerifier(), Logger: slog.New(slog.NewJSONHandler(&logs, nil))})
			doc := `{"model":"claude-x","max_tokens":32,"stream":true,` + tc.extra + `"messages":[{"role":"user","content":"private-marker"}]}`
			req, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/messages", strings.NewReader(doc))
			if err != nil {
				t.Fatal(err)
			}
			setClaudeClientHeaders(req.Header)
			req.Header.Set("X-API-Key", goodKey)
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			srv.Close()
			id := res.Header.Get("X-Request-Id")
			if id == "" || res.StatusCode != tc.status {
				t.Fatalf("unexpected response status=%d, id=%q", res.StatusCode, id)
			}
			if strings.Contains(logs.String(), "private-marker") || strings.Contains(logs.String(), goodKey) {
				t.Fatal("request data in logs")
			}
			for line := range strings.SplitSeq(logs.String(), "\n") {
				var record map[string]any
				if json.Unmarshal([]byte(line), &record) != nil || record["msg"] != tc.msg || record["request_id"] != id || record["model"] != "claude-x" {
					continue
				}
				if tc.status == 503 && (record["stage"] != "gateway_schedule" || record["code"] != "node_unavailable" || record["guarded"] != true) {
					t.Fatal("missing native routing diagnostics")
				}
				return
			}
			t.Fatal("missing request-correlated diagnostic")
		})
	}
}

func TestClaudeFilterLogCorrelatesWithHTTPResponse(t *testing.T) {
	var logs strings.Builder
	srv, h := newServer(t, httpapi.Config{Verifier: acceptingVerifier(), Logger: slog.New(slog.NewJSONHandler(&logs, nil))})
	snapshot := nativeSnapshot("backend-1", "claude-x", true)
	snapshot.Descriptor.Kind = rt.KindClaude
	connectNode(t, h, "node-a", "backend-1", snapshot, func(*tunnelv1.RequestHeaders, [][]byte, func(*tunnelv1.AgentFrame) error) error {
		t.Error("unexpected dispatch")
		return errors.New("unexpected dispatch")
	})
	doc := `{"model":"claude-x","max_tokens":32,"messages":[{"role":"user","content":"private-marker"}],"safeguards":[{"type":"dangerous_tool_use","classifier_context":{"rule_roots":{"session":{"ip":"private-marker"}}}}]}`
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/messages", strings.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	setClaudeClientHeaders(req.Header)
	req.Header.Set("Authorization", "Bearer "+goodKey)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(res.Body)
	res.Body.Close()
	srv.Close()
	id := res.Header.Get("X-Request-Id")
	if err != nil || id == "" || res.StatusCode != 400 || !strings.Contains(string(data), "the selected model does not support this request") || strings.Contains(string(data), "rule_roots") {
		t.Fatalf("unexpected response status=%d, id=%q, error=%v", res.StatusCode, id, err)
	}
	if strings.Contains(logs.String(), "private-marker") || strings.Contains(logs.String(), goodKey) {
		t.Fatal("request data in logs")
	}
	for line := range strings.SplitSeq(logs.String(), "\n") {
		var record map[string]any
		if json.Unmarshal([]byte(line), &record) == nil && record["msg"] == "dispatch failed" && record["request_id"] == id && record["stage"] == "gateway_filter" && record["filter_reason"] == "safeguards_rule_roots_session" && record["model"] == "claude-x" {
			return
		}
	}
	t.Fatalf("missing filter diagnostic: %s", &logs)
}

func TestOpusAPISafeguards(t *testing.T) {
	const model = "claude-opus-5-5"
	const policy = `[{"type":"dangerous_tool_use","classifier_context":{"hint":"opaque"}}]`
	for _, tc := range []struct {
		name                                                    string
		enabled, headers, needHeaders, thirdParty, subscription bool
		want                                                    int
	}{
		{name: "disabled", headers: true, want: 400},
		{name: "disabled third party", thirdParty: true, want: 400},
		{name: "headers cannot bypass disabled policy", headers: true, needHeaders: true, want: 400},
		{name: "missing both requirements", needHeaders: true, want: 503},
		{name: "missing headers", enabled: true, needHeaders: true, want: 503},
		{name: "vscode", enabled: true, headers: true, want: 200},
		{name: "vscode with headers", enabled: true, headers: true, needHeaders: true, want: 200},
		{name: "third party", enabled: true, thirdParty: true, want: 200},
		{name: "same name legacy subscription", subscription: true, headers: true, want: 200},
		{name: "cannot combine separate nodes", subscription: true, headers: true, needHeaders: true, want: 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := gatewaytest.NewHarness(t, tunnelserver.Config{})
			sched := scheduler.New(h.Srv, scheduler.Config{Clock: h.Clock})
			front := httpapi.New(sched, httpapi.Config{Verifier: acceptingVerifier(), Logger: slog.New(slog.DiscardHandler)})
			defer front.Close()
			snap := nativeSnapshot("claude", model, true)
			snap.Descriptor.Kind = rt.KindClaudeCodeAgent
			caps := snap.Discovery.Models[0].Capabilities
			delete(caps, rt.CapabilityMessages)
			supported := rt.CapabilityEvidence{Level: rt.SupportSupported}
			caps[rt.CapabilityChatStream] = supported
			if tc.enabled {
				caps[rt.CapabilityMessagesSafeguards] = supported
			}
			if tc.headers {
				caps[rt.CapabilityMessagesProtocolHeaders] = supported
			}
			events, _, _, _ := nativeScenario(1)
			respond := messagesEventsHandler(events, nil, nil)
			if tc.subscription {
				sub := nativeSnapshot("claude", model, true)
				sub.Descriptor.Kind = rt.KindClaude
				connectNode(t, h, "node-b", "claude", sub, respond)
			}
			connectNode(t, h, "node-a", "claude", snap, func(req *tunnelv1.RequestHeaders, body [][]byte, reply func(*tunnelv1.AgentFrame) error) error {
				m, err := tunnelwire.UnmarshalMessagesRequest(req.GetPayload())
				if tc.want == 400 {
					if err != nil || !m.Native || strings.Contains(string(m.JSON), "safeguards") {
						t.Error("expected only an unguarded client retry")
					}
				} else if err != nil || !tc.enabled || !strings.Contains(string(m.JSON), policy) || (m.Headers.Get("Anthropic-Future-Inference") == "enabled") != tc.needHeaders {
					t.Error("incorrect guarded dispatch")
				}
				return respond(req, body, reply)
			})
			req := httptest.NewRequest("POST", "/v1/messages", strings.NewReader(`{"safeguards":`+policy+`,"model":"`+model+`","max_tokens":1024,"stream":true,"messages":[{"role":"user","content":"hi"}]}`))
			if !tc.thirdParty {
				setClaudeClientHeaders(req.Header)
				req.Header.Set("User-Agent", "claude-vscode/1")
			}
			req.Header.Set("X-API-Key", goodKey)
			req.Header.Set("Content-Type", "application/json")
			if tc.needHeaders {
				req.Header.Set("Anthropic-Future-Inference", "enabled")
			}
			w := httptest.NewRecorder()
			front.ServeHTTP(w, req)
			if w.Code != tc.want || (tc.want == 503 && (!strings.Contains(w.Body.String(), "safeguards") || strings.Contains(w.Body.String(), "opaque") || tc.needHeaders && !strings.Contains(w.Body.String(), "protocol_headers"))) {
				t.Fatalf("status %d: %.150s", w.Code, w.Body.String())
			}
			if tc.want == 400 {
				var failure struct {
					Error struct{ Type, Message string }
				}
				if json.Unmarshal(w.Body.Bytes(), &failure) != nil || failure.Error.Type != "invalid_request_error" || !strings.Contains(failure.Error.Message, "safeguards") || strings.Contains(w.Body.String(), "opaque") || w.Header().Get("Retry-After") != "" {
					t.Fatalf("invalid fallback: %s", w.Body)
				}
				if gatewaytest.IdleCount(h, "node-a") != 1 {
					t.Fatal("guarded request used a slot")
				}
				retry := httptest.NewRequest("POST", "/v1/messages", strings.NewReader(`{"model":"`+model+`","max_tokens":1024,"stream":true,"messages":[{"role":"user","content":"hi"}]}`))
				retry.Header = req.Header.Clone()
				rec := httptest.NewRecorder()
				front.ServeHTTP(rec, retry)
				if rec.Code != 200 || !strings.Contains(rec.Body.String(), "message_stop") {
					t.Fatalf("client retry: %d %.150s", rec.Code, rec.Body.String())
				}
			}

		})
	}
}

// Exercise the installed client against a local Gateway and simulated API node only.
func TestClaudeClientSafeguardsFallback(t *testing.T) {
	if os.Getenv("AISW_NATIVE_CLAUDE_TEST") != "1" {
		t.Skip("requires local Claude Code CLI")
	}
	const model = "claude-opus-5-5"
	h := gatewaytest.NewHarness(t, tunnelserver.Config{})
	sched := scheduler.New(h.Srv, scheduler.Config{Clock: h.Clock})
	front := httpapi.New(sched, httpapi.Config{Verifier: acceptingVerifier(), Logger: slog.New(slog.DiscardHandler)})
	defer front.Close()
	snap := nativeSnapshot("claude", model, true)
	snap.Descriptor.Kind = rt.KindClaudeCodeAgent
	caps := snap.Discovery.Models[0].Capabilities
	delete(caps, rt.CapabilityMessages)
	caps[rt.CapabilityMessagesProtocolHeaders] = rt.CapabilityEvidence{Level: rt.SupportSupported}
	events := []string{
		`{"type":"message_start","message":{"id":"msg_demo","type":"message","role":"assistant","model":"claude-opus-5-5","content":[],"usage":{"input_tokens":10,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"fallback-confirmed"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":3}}`,
		`{"type":"message_stop"}`,
	}
	connectNode(t, h, "node-a", "claude", snap, messagesEventsHandler(events, nil, nil))
	var mu sync.Mutex
	var attempts []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			http.NotFound(w, r)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var doc struct{ Safeguards []json.RawMessage }
		_ = json.Unmarshal(raw, &doc)
		r.Body = io.NopCloser(strings.NewReader(string(raw)))
		rec := httptest.NewRecorder()
		front.ServeHTTP(rec, r)
		mu.Lock()
		attempts = append(attempts, fmt.Sprintf("guarded=%t status=%d", len(doc.Safeguards) > 0, rec.Code))
		mu.Unlock()
		maps.Copy(w.Header(), rec.Header())
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body.Bytes())
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "claude", "--restricted", "-p", "--model", model, "--permission-mode", "auto", "--tools", "Read", "--setting-sources", "", "--strict-mcp-config", "--settings", `{"disableAllHooks":true,"autoMemoryEnabled":false}`, "--no-session-persistence", "--no-chrome", "--disable-slash-commands", "Say hello")
	cmd.Dir = t.TempDir()
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + cmd.Dir, "CLAUDE_CONFIG_DIR=" + cmd.Dir, "ANTHROPIC_BASE_URL=" + server.URL, "ANTHROPIC_API_KEY=" + goodKey, "CLAUDE_CODE_AUTO_MODE_SERVER=1", "DISABLE_TELEMETRY=1", "DISABLE_NON_ESSENTIAL_MODEL_CALLS=1", "ANTHROPIC_DEFAULT_HAIKU_MODEL=" + model, "ANTHROPIC_DEFAULT_SONNET_MODEL=" + model}
	output, err := cmd.Output()
	mu.Lock()
	defer mu.Unlock()
	t.Log(attempts)
	if err != nil || !strings.Contains(string(output), "fallback-confirmed") || !slices.Equal(attempts, []string{"guarded=true status=400", "guarded=false status=200"}) {
		t.Fatalf("expected classifier fallback, exit error: %v", err)
	}
}
