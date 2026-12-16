package httpapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"AIServeWeave/common/metrics/metricstest"
	"AIServeWeave/common/runtime"
)

func TestOutcomeForStatusIsAClosedMapping(t *testing.T) {
	tests := []struct {
		name   string
		status int
		want   string
	}{
		{name: "200 is ok", status: 200, want: OutcomeOK},
		{name: "201 is ok", status: 201, want: OutcomeOK},
		{name: "400 is invalid_request", status: 400, want: OutcomeInvalidRequest},
		{name: "401 is unauthorized", status: 401, want: OutcomeUnauthorized},
		{name: "403 is forbidden", status: 403, want: OutcomeForbidden},
		{name: "404 is not_found", status: 404, want: OutcomeNotFound},
		{name: "429 is rate_limited", status: 429, want: OutcomeRateLimited},
		{name: "500 is internal", status: 500, want: OutcomeInternal},
		{name: "502 is upstream_unavailable", status: 502, want: OutcomeUpstreamUnavailable},
		{name: "503 is upstream_unavailable", status: 503, want: OutcomeUpstreamUnavailable},
		{name: "504 is upstream_unavailable", status: 504, want: OutcomeUpstreamUnavailable},
		{name: "an unrecognized status falls back to error", status: 418, want: OutcomeError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := outcomeForStatus(tt.status); got != tt.want {
				t.Fatalf("outcomeForStatus(%d) = %q, want %q", tt.status, got, tt.want)
			}
		})
	}
}

func TestRequestLogEndpointMatchesFrontDoorRoutes(t *testing.T) {
	tests := []struct {
		name   string
		path   string
		wantEP string
		wantOK bool
	}{
		{name: "models", path: "/v1/models", wantEP: "models", wantOK: true},
		{name: "chat completions", path: "/v1/chat/completions", wantEP: "chat", wantOK: true},
		{name: "embeddings", path: "/v1/embeddings", wantEP: "embeddings", wantOK: true},
		{name: "responses", path: "/v1/responses", wantEP: "responses", wantOK: true},
		{name: "native messages", path: "/v1/messages", wantEP: "messages", wantOK: true},
		{name: "native token count", path: "/v1/messages/count_tokens", wantEP: "messages_count", wantOK: true},
		{name: "job status is out of scope", path: "/v1/jobs/job_1", wantOK: false},
		{name: "workflow run submission is out of scope", path: "/v1/workflows/wf_1/runs", wantOK: false},
		{name: "an unrecognized path is out of scope", path: "/wp-admin.php", wantOK: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotEP, gotOK := requestLogEndpoint(tt.path)
			if gotOK != tt.wantOK || (gotOK && gotEP != tt.wantEP) {
				t.Fatalf("requestLogEndpoint(%q) = (%q, %v), want (%q, %v)", tt.path, gotEP, gotOK, tt.wantEP, tt.wantOK)
			}
		})
	}
}

type fakeRequestLogSink struct {
	records []RequestLogRecord
}

func (s *fakeRequestLogSink) enqueue(r RequestLogRecord) bool {
	s.records = append(s.records, r)
	return true
}

type failingFlushWriter struct{ *httptest.ResponseRecorder }

func (w failingFlushWriter) FlushError() error { return io.ErrClosedPipe }

func TestStreamLogDistinguishesFailedFlushAndClientCancellation(t *testing.T) {
	for _, tc := range []struct {
		name, result, code string
		flushFails         bool
	}{
		{name: "flush failed", result: "write_error", code: "stream_write_error", flushFails: true},
		{name: "client cancelled", result: "client_cancelled", code: "stream_client_cancelled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sink, metrics := &fakeRequestLogSink{}, metricstest.New()
			h := &handlers{requestLogs: sink, metrics: newRecorder(metrics), clock: runtime.NewSystemClock()}
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			ctx, cancel := context.WithCancel(context.WithValue(req.Context(), identityKey{}, Identity{TenantID: "tenant"}))
			defer cancel()
			response := httptest.NewRecorder()
			var w http.ResponseWriter = response
			if tc.flushFails {
				w = failingFlushWriter{response}
			}
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				stream := h.observeInferenceStream(w, r, EndpointChatCompletions, "model", time.Now())
				defer stream.finish()
				stream.WriteHeader(http.StatusOK)
				if tc.flushFails {
					_, _ = io.WriteString(stream, "data: text\n\n")
					stream.Flush()
					stream.content()
					stream.end(streamCompleted)
				} else {
					cancel()
					stream.fail(context.Canceled)
				}
			})
			h.requestLogMiddleware(next).ServeHTTP(w, req.WithContext(ctx))
			if got := sink.records; len(got) != 1 || got[0].StatusCode != 200 || got[0].Outcome != OutcomeError || got[0].ErrorCode != tc.code {
				t.Fatalf("request log = %+v, want HTTP 200 with %s", got, tc.code)
			}
			if metrics.SeriesCount(MetricStreamFirstContentSeconds) != 0 || metrics.Sum(MetricStreamResultsTotal, map[string]string{"result": tc.result, "content": "missing"}) != 1 {
				t.Fatalf("unexpected metrics: %v", metrics.All())
			}
		})
	}
}

func TestRequestLogMiddlewareRecordsOnlyAuthenticatedFrontDoorRequests(t *testing.T) {
	tests := []struct {
		name         string
		path         string
		withIdentity bool
		wantRecorded bool
	}{
		{name: "an authenticated chat request is recorded", path: "/v1/chat/completions", withIdentity: true, wantRecorded: true},
		{name: "no identity in context means no tenant, so nothing is recorded", path: "/v1/chat/completions", withIdentity: false, wantRecorded: false},
		{name: "an authenticated job route is out of scope", path: "/v1/jobs/job_1", withIdentity: true, wantRecorded: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sink := &fakeRequestLogSink{}
			h := &handlers{requestLogs: sink, metrics: newRecorder(nil), clock: runtime.NewSystemClock()}
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })

			req := httptest.NewRequest(http.MethodPost, tt.path, nil)
			req.Header.Set("Authorization", "Bearer aisw-testkeyplaintextvalue")
			ctx := req.Context()
			if tt.withIdentity {
				ctx = context.WithValue(ctx, identityKey{}, Identity{TenantID: "tnt_1", KeyID: "key_1"})
			}
			rec := httptest.NewRecorder()
			h.requestLogMiddleware(next).ServeHTTP(rec, req.WithContext(ctx))

			if got := len(sink.records) == 1; got != tt.wantRecorded {
				t.Fatalf("recorded a request = %v (records=%v), want %v", got, sink.records, tt.wantRecorded)
			}
		})
	}
}

func TestRequestLogMiddlewareFieldsMatchTheRequest(t *testing.T) {
	sink := &fakeRequestLogSink{}
	h := &handlers{requestLogs: sink, metrics: newRecorder(nil), clock: runtime.NewSystemClock()}
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusTooManyRequests) })

	req := httptest.NewRequest(http.MethodPost, "/v1/embeddings", nil)
	req.Header.Set("Authorization", "Bearer aisw-abcdefgh12345678")
	ctx := context.WithValue(req.Context(), identityKey{}, Identity{TenantID: "tnt_9", KeyID: "key_9"})
	rec := httptest.NewRecorder()
	h.requestLogMiddleware(next).ServeHTTP(rec, req.WithContext(ctx))

	if len(sink.records) != 1 {
		t.Fatalf("got %d records, want 1", len(sink.records))
	}
	got := sink.records[0]
	if got.TenantID != "tnt_9" {
		t.Errorf("TenantID = %q, want tnt_9", got.TenantID)
	}
	if got.Endpoint != requestLogEndpointEmbeddings {
		t.Errorf("Endpoint = %q, want %q", got.Endpoint, requestLogEndpointEmbeddings)
	}
	if got.StatusCode != http.StatusTooManyRequests {
		t.Errorf("StatusCode = %d, want %d", got.StatusCode, http.StatusTooManyRequests)
	}
	if got.Outcome != OutcomeRateLimited {
		t.Errorf("Outcome = %q, want %q", got.Outcome, OutcomeRateLimited)
	}
	if got.KeyDisplay == "" || got.KeyDisplay == "aisw-abcdefgh12345678" {
		t.Errorf("KeyDisplay = %q, want a non-empty display form that is not the full plaintext key", got.KeyDisplay)
	}
}

func TestRequestLogMiddlewareRecordsModelOnSuccess(t *testing.T) {
	sink := &fakeRequestLogSink{}
	h := &handlers{requestLogs: sink, metrics: newRecorder(nil), clock: runtime.NewSystemClock()}
	wantModel := strings.Repeat("a", requestLogModelMax-1)
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		noteRequestModel(r.Context(), wantModel+"模型")
		w.WriteHeader(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ctx := context.WithValue(req.Context(), identityKey{}, Identity{TenantID: "tnt_1"})
	h.requestLogMiddleware(next).ServeHTTP(httptest.NewRecorder(), req.WithContext(ctx))

	if len(sink.records) != 1 {
		t.Fatalf("got %d records, want 1", len(sink.records))
	}
	got := sink.records[0]
	if got.Model != wantModel || got.ErrorCode != "" || got.ErrorMessage != "" || got.ErrorDetail != "" {
		t.Fatalf("successful request log = %+v, want the truncated model and empty error fields", got)
	}
}

func TestGatewayRequestLogCorrelatesWithIngress(t *testing.T) {
	const edgeID = "0123456789abcdef0123456789abcdef"
	for _, tc := range []struct {
		name   string
		values []string
		want   string
	}{
		{name: "ingress", values: []string{edgeID}, want: edgeID},
		{name: "direct"},
		{name: "invalid length", values: []string{edgeID + "0"}},
		{name: "non-hexadecimal", values: []string{edgeID[:31] + "z"}},
		{name: "duplicate", values: []string{edgeID, edgeID}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, nil))
			req := httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			for _, value := range tc.values {
				req.Header.Add("X-Edge-Request-Id", value)
			}
			rec := httptest.NewRecorder()
			var handlerID string
			withLogging(logger, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				handlerID = requestIDFrom(r.Context())
				w.WriteHeader(http.StatusBadRequest)
			})).ServeHTTP(rec, req)

			var entry struct {
				RequestID     string  `json:"request_id"`
				EdgeRequestID *string `json:"edge_request_id"`
				Status        int     `json:"status"`
			}
			if err := json.Unmarshal(logs.Bytes(), &entry); err != nil {
				t.Fatal(err)
			}
			if entry.RequestID == "" || entry.RequestID == edgeID || entry.RequestID != handlerID || entry.RequestID != rec.Header().Get("X-Request-Id") {
				t.Fatalf("Gateway request ID does not match the handler and response: %s", logs.String())
			}
			if entry.Status != http.StatusBadRequest {
				t.Fatalf("logged status = %d, want 400", entry.Status)
			}
			if tc.want == "" {
				if entry.EdgeRequestID != nil {
					t.Fatalf("unexpected edge request ID %q", *entry.EdgeRequestID)
				}
			} else if entry.EdgeRequestID == nil || *entry.EdgeRequestID != tc.want {
				t.Fatalf("missing or incorrect edge request ID: %s", logs.String())
			}
		})
	}
}

func TestMessagesRequestLogRecordsJSONFailure(t *testing.T) {
	const privateMarker = "PRIVATE_MARKER"
	for _, tc := range []struct {
		name, encoding, detail string
		body                   io.Reader
		wireBody               string
		status                 int
	}{
		{name: "empty", body: strings.NewReader(""), detail: "Messages request body is empty", status: 400},
		{name: "truncated", body: strings.NewReader(`{"model":`), detail: "Messages request JSON ended unexpectedly (read 9 of 9 declared bytes)", status: 400},
		{name: "short HTTP body", wireBody: "Content-Length: 40\r\n\r\n" + `{"model":`, detail: "Messages HTTP request body ended unexpectedly (read 9 of 40 declared bytes)", status: 400},
		{name: "incomplete chunked body after JSON", wireBody: "Transfer-Encoding: chunked\r\n\r\n2\r\n{}\r\n", detail: "Messages HTTP request body ended unexpectedly (read 2 bytes)", status: 400},
		{name: "syntax", body: strings.NewReader(`{"model":PRIVATE_MARKER}`), detail: "Messages request JSON syntax error at byte ", status: 400},
		{name: "gzip", encoding: "GZip", body: strings.NewReader("\x1f\x8b"), detail: "Messages request JSON syntax error at byte 1 (Content-Encoding: gzip)", status: 400},
		{name: "type", body: strings.NewReader(`{"model":"fixture","max_tokens":"PRIVATE_MARKER"}`), detail: "Messages request JSON type mismatch at byte ", status: 400},
		{name: "multiple values", body: strings.NewReader(`{} {}`), detail: "Messages request body contains more than one JSON value", status: 400},
		{name: "read error", body: iotest.ErrReader(errors.New(privateMarker)), detail: "Messages request body could not be read", status: 400},
		{name: "size limit after first value", body: io.MultiReader(strings.NewReader(`{}`), iotest.ErrReader(&http.MaxBytesError{Limit: maxMessagesRequestBytes})), detail: "Messages request body exceeds the size limit", status: 413},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sink := &fakeRequestLogSink{}
			h := &handlers{requestLogs: sink, metrics: newRecorder(nil), clock: runtime.NewSystemClock()}
			req := httptest.NewRequest(http.MethodPost, "/v1/messages", tc.body)
			if tc.wireBody != "" {
				wire := "POST /v1/messages HTTP/1.1\r\nHost: example.test\r\n" + tc.wireBody
				var err error
				req, err = http.ReadRequest(bufio.NewReader(strings.NewReader(wire)))
				if err != nil {
					t.Fatal(err)
				}
				defer req.Body.Close()
			}
			req.Header.Set("Content-Encoding", tc.encoding)
			ctx := context.WithValue(req.Context(), identityKey{}, Identity{TenantID: "tnt_1"})
			rec := httptest.NewRecorder()
			handler := withLogging(slog.New(slog.DiscardHandler), h.requestLogMiddleware(http.HandlerFunc(h.anthropicMessages)))
			handler.ServeHTTP(rec, req.WithContext(ctx))

			if rec.Code != tc.status || len(sink.records) != 1 {
				t.Fatalf("status %d, records %d", rec.Code, len(sink.records))
			}
			got := sink.records[0]
			if !strings.HasPrefix(got.ErrorDetail, tc.detail) || strings.Contains(got.ErrorDetail, privateMarker) {
				t.Fatalf("unexpected error detail %q", got.ErrorDetail)
			}
			wantCode, wantMessage := "invalid_request_error", "the request body is not valid JSON"
			if tc.status == http.StatusRequestEntityTooLarge {
				wantCode, wantMessage = "request_too_large", "the request body exceeds the size limit"
			}
			if got.ErrorCode != wantCode || got.ErrorMessage != wantMessage || strings.Contains(rec.Body.String(), got.ErrorDetail) {
				t.Fatalf("unexpected public error %s", rec.Body)
			}
		})
	}
}

func TestRequestLogMiddlewareIsANoOpWhenNoSinkIsConfigured(t *testing.T) {
	h := &handlers{requestLogs: nil, metrics: newRecorder(nil), clock: runtime.NewSystemClock()}
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ctx := context.WithValue(req.Context(), identityKey{}, Identity{TenantID: "tnt_1"})
	rec := httptest.NewRecorder()
	// Must not panic with a nil sink — this is the "no control plane
	// configured" degrade path every other background feature in this
	// package already follows.
	h.requestLogMiddleware(next).ServeHTTP(rec, req.WithContext(ctx))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (the wrapped handler must still run)", rec.Code)
	}
}

func TestNativeFailureSearchLog(t *testing.T) {
	for _, tc := range []struct {
		status  int
		code    runtime.ErrorCode
		message string
		outcome string
	}{
		{400, runtime.ErrorCapability, "capability_rejected: beta_header:PRIVATE_MARKER", OutcomeInvalidRequest},
		{413, runtime.ErrorCapability, "capability_rejected: prompt_too_long", OutcomeInvalidRequest},
		{422, runtime.ErrorCapability, "capability_rejected: invalid_request", OutcomeInvalidRequest},
		{529, runtime.ErrorUpstream, "PRIVATE_MARKER", OutcomeUpstreamUnavailable},
	} {
		sink := &fakeRequestLogSink{}
		h := &handlers{requestLogs: sink, metrics: newRecorder(nil), clock: runtime.NewSystemClock()}
		next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			handleAnthropicDispatchError(w, slog.New(slog.DiscardHandler), &runtime.RuntimeError{Kind: runtime.KindClaude, Operation: "messages", StatusCode: tc.status, Code: tc.code, Message: tc.message})
		})
		req := httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		ctx := context.WithValue(req.Context(), identityKey{}, Identity{TenantID: "t", KeyID: "k"})
		rec := httptest.NewRecorder()
		h.requestLogMiddleware(next).ServeHTTP(rec, req.WithContext(ctx))
		if rec.Code != tc.status || len(sink.records) != 1 {
			t.Fatalf("status=%d records=%d", rec.Code, len(sink.records))
		}
		got := sink.records[0]
		if strings.Contains(got.ErrorDetail+got.ErrorMessage, "PRIVATE_MARKER") || got.Outcome != tc.outcome {
			t.Errorf("status=%d wrong outcome %s or unsafe detail", tc.status, got.Outcome)
		}
	}
}
