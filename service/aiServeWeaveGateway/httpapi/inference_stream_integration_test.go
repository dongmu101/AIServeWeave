package httpapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	tunnelv1 "AIServeWeave/api/proto/tunnel/v1"
	"AIServeWeave/common/metrics/metricstest"
	"AIServeWeave/common/runtime"
	"AIServeWeave/common/tunnelwire"
	"AIServeWeave/service/aiServeWeaveGateway/httpapi"
	"AIServeWeave/service/aiServeWeaveGateway/internal/gatewaytest"
	"AIServeWeave/service/aiServeWeaveGateway/routing"
	"AIServeWeave/service/aiServeWeaveGateway/scheduler"
	"AIServeWeave/service/aiServeWeaveGateway/tunnelserver"
)

type streamLogBatches chan []httpapi.RequestLogRecord

func (b streamLogBatches) PushRequestLogs(ctx context.Context, records []httpapi.RequestLogRecord) error {
	select {
	case b <- records:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestInferenceStreamRecordsDelivery(t *testing.T) {
	metadata := runtime.ChatEvent{Delta: runtime.ChatMessageDelta{Role: "assistant", ToolCalls: []runtime.ToolCallDelta{{Index: 0, Type: "function"}}}, Usage: &runtime.Usage{PromptTokens: 5}}
	text := runtime.ChatEvent{Delta: runtime.ChatMessageDelta{Content: "some text"}}
	timeout := &gatewaytest.WireError{Code: "timeout", Message: "upstream timeout"}
	for _, tc := range []struct {
		name, path, body, endpoint   string
		events                       []runtime.ChatEvent
		native                       []string
		failure                      error
		status                       int
		result, outcome, code, route string
		hasContent                   bool
	}{
		{name: "complete", path: "/v1/chat/completions", endpoint: httpapi.EndpointChatCompletions,
			body:   `{"model":"alias","stream":true,"messages":[{"role":"user","content":"hi"}]}`,
			events: []runtime.ChatEvent{metadata, text, text}, status: 200, result: "completed", outcome: "ok", route: "alias", hasContent: true},
		{name: "timeout after metadata", path: "/v1/chat/completions", endpoint: httpapi.EndpointChatCompletions,
			body:   `{"model":"alias","stream":true,"messages":[{"role":"user","content":"hi"}]}`,
			events: []runtime.ChatEvent{metadata}, failure: timeout, status: 200, result: "timeout", outcome: "upstream_unavailable", code: "stream_timeout", route: "alias"},
		{name: "timeout before headers", path: "/v1/chat/completions", endpoint: httpapi.EndpointChatCompletions,
			body:    `{"model":"alias","stream":true,"messages":[{"role":"user","content":"hi"}]}`,
			failure: timeout, status: 504, result: "timeout", outcome: "upstream_unavailable", code: "timeout", route: "alias"},
		{name: "responses stream interrupted", path: "/v1/responses", endpoint: httpapi.EndpointResponses,
			body: `{"model":"alias","stream":true,"input":"hi"}`, events: []runtime.ChatEvent{text},
			failure: &gatewaytest.WireError{Code: "upstream_error", Message: "private upstream detail"},
			status:  200, result: "upstream_error", outcome: "upstream_unavailable", code: "stream_upstream_error", route: "alias", hasContent: true},
		{name: "responses incomplete", path: "/v1/responses", endpoint: httpapi.EndpointResponses,
			body: `{"model":"alias","stream":true,"input":"hi"}`, events: []runtime.ChatEvent{text, {FinishReason: "length"}},
			status: 200, result: "incomplete", outcome: "error", code: "stream_incomplete", route: "alias", hasContent: true},
		{name: "Gemini flushes tool call at completion", path: "/v1beta/models/alias:streamGenerateContent?alt=sse", endpoint: httpapi.EndpointGeminiGenerate,
			body: `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`,
			events: []runtime.ChatEvent{{Delta: runtime.ChatMessageDelta{ToolCalls: []runtime.ToolCallDelta{{
				ID: "call_1", Function: runtime.FunctionCallDelta{Name: "look_up", Arguments: `{"query":"hi"}`},
			}}}}}, status: 200, result: "completed", outcome: "ok", route: "alias", hasContent: true},
		{name: "native stream ends without message_stop", path: "/v1/messages", endpoint: httpapi.EndpointAnthropicMessages,
			body: `{"model":"alias","stream":true,"max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`,
			native: []string{
				`{"type":"message_start","message":{"id":"msg_1","content":[],"usage":{"input_tokens":5}}}`,
				`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
				`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":""}}`,
			}, status: 200, result: "upstream_error", outcome: "upstream_unavailable", code: "stream_upstream_error", route: "alias"},
		{name: "unknown alias is aggregated", path: "/v1/chat/completions", endpoint: httpapi.EndpointChatCompletions,
			body:   `{"model":"caller-supplied","stream":true,"messages":[{"role":"user","content":"hi"}]}`,
			status: 404, result: "rejected", outcome: "not_found", code: "model_not_found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := gatewaytest.NewHarness(t, tunnelserver.Config{})
			routes, err := routing.New([]routing.Route{{Model: "alias", Targets: []routing.Target{{RuntimeModel: "real-model"}}}})
			if err != nil {
				t.Fatal(err)
			}
			sched := scheduler.New(h.Srv, scheduler.Config{Clock: h.Clock, Routes: routes})
			metrics := metricstest.New()
			logs := make(streamLogBatches, 1)
			front := httpapi.New(sched, httpapi.Config{Verifier: acceptingVerifier(), Metrics: metrics, RequestLogClient: logs, RequestLogBatchSize: 1})
			t.Cleanup(front.Close)
			if tc.native != nil {
				connectNode(t, h, "node", "runtime", nativeSnapshot("runtime", "real-model", true), messagesEventsHandler(tc.native, nil, tc.failure))
			} else {
				connectNode(t, h, "node", "runtime", chatCapableSnapshot("runtime", "real-model"),
					func(_ *tunnelv1.RequestHeaders, _ [][]byte, reply func(*tunnelv1.AgentFrame) error) error {
						for _, event := range tc.events {
							payload, err := tunnelwire.MarshalChatEvent(event)
							if err != nil {
								return err
							}
							if err := reply(gatewaytest.DataFrame(payload)); err != nil {
								return err
							}
						}
						return tc.failure
					})
			}

			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Authorization", "Bearer "+goodKey)
			w := httptest.NewRecorder()
			front.ServeHTTP(w, req)
			if w.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", w.Code, tc.status, w.Body)
			}

			content := "missing"
			if tc.hasContent {
				content = "flushed"
			}
			labels := map[string]string{"endpoint": tc.endpoint, "route": tc.route}
			first := metrics.Find(httpapi.MetricStreamFirstContentSeconds, labels)
			if tc.hasContent && (first == nil || first.Count() != 1) || !tc.hasContent && metrics.SeriesCount(httpapi.MetricStreamFirstContentSeconds) != 0 {
				t.Fatalf("first content series = %v, want one observation: %v", first, tc.hasContent)
			}
			labels["result"], labels["content"] = tc.result, content
			if got := metrics.Sum(httpapi.MetricStreamResultsTotal, labels); got != 1 {
				t.Fatalf("terminal count = %v for %v, want 1", got, labels)
			}

			select {
			case batch := <-logs:
				if len(batch) != 1 || batch[0].StatusCode != tc.status || batch[0].Outcome != tc.outcome || batch[0].ErrorCode != tc.code {
					t.Fatalf("request log = %+v, want status %d, outcome %s, code %s", batch, tc.status, tc.outcome, tc.code)
				}
				if tc.code != "" && batch[0].ErrorMessage == "" || strings.Contains(batch[0].ErrorDetail+batch[0].ErrorMessage, "private upstream detail") {
					t.Fatalf("unexpected request log error details: %+v", batch[0])
				}
			case <-time.After(gatewaytest.Timeout):
				t.Fatal("request log was not pushed")
			}
		})
	}
}
