package httpapi_test

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tunnelv1 "AIServeWeave/api/proto/tunnel/v1"
	rt "AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveGateway/httpapi"
	"AIServeWeave/service/aiServeWeaveGateway/internal/gatewaytest"
)

func TestNativeStreamFailureStages(t *testing.T) {
	for _, tc := range []struct {
		name               string
		status             int
		content, heartbeat bool
		kind               string
	}{
		{"before", 429, false, false, "rate_limit_error"}, {"ping", 429, false, true, "rate_limit_error"}, {"partial", 429, true, false, "rate_limit_error"},
		{"legacy", 500, false, false, "api_error"},
		{"trailing", 429, true, false, "rate_limit_error"},
		{"busy", 529, false, false, "overloaded_error"}, {"busy_partial", 529, true, false, "overloaded_error"}, {"auth", 401, false, false, "api_error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			srv, h := newImagesServer(t, httpapi.Config{Verifier: acceptingVerifier(), Logger: slog.New(slog.NewJSONHandler(&logs, nil))})
			code := rt.ErrorUpstream
			if tc.status == 429 {
				code = rt.ErrorRateLimited
			}
			var calls atomic.Int32
			ready := make(chan struct{})
			var events []string
			if tc.content {
				events, _, _, _ = nativeScenario(1)
				if tc.name != "trailing" {
					events = events[:6]
				}
			}
			for _, id := range []string{"a", "b"} {
				snap := nativeSnapshot(id, "claude-x", true)
				snap.Descriptor.Kind = rt.KindClaude
				kind, op := string(rt.KindClaude), "messages"
				if tc.name == "legacy" {
					kind, op = "", ""
				}
				handler := messagesEventsHandler(events, nil, &gatewaytest.WireError{Kind: kind, Operation: op, Code: string(code), Message: "PRIVATE_MARKER", StatusCode: int32(tc.status), Retryable: tc.status == 429 || tc.status == 529, RetryAfter: 1500 * time.Millisecond})
				connectNode(t, h, id, id, snap, func(req *tunnelv1.RequestHeaders, body [][]byte, reply func(*tunnelv1.AgentFrame) error) error {
					calls.Add(1)
					if tc.heartbeat {
						select {
						case <-ready:
						case <-time.After(gatewaytest.Timeout):
						}
					}
					return handler(req, body, reply)
				})
			}
			base := h.Clock.PendingTimers()
			req := nativeMessagesRequest(t, srv.URL, true)
			req.Header.Set("User-Agent", "claude-cli/fixture")
			type result struct {
				resp *http.Response
				err  error
			}
			done := make(chan result, 1)
			go func() { resp, err := srv.Client().Do(req); done <- result{resp, err} }()
			if tc.heartbeat {
				gatewaytest.WaitFor(t, "timer", func() bool { return h.Clock.PendingTimers() == base+1 && calls.Load() > 0 })
				h.Clock.Advance(15 * time.Second)
			}
			got := <-done
			close(ready)
			if got.err != nil {
				t.Fatal(got.err)
			}
			data, err := io.ReadAll(got.resp.Body)
			got.resp.Body.Close()
			srv.Close()
			if err != nil {
				t.Fatal(err)
			}
			text := string(data)
			if calls.Load() != 1 || strings.Contains(text+logs.String(), "PRIVATE_MARKER") || !strings.Contains(text, tc.kind) {
				t.Fatalf("calls=%d status=%d lost classification or privacy", calls.Load(), got.resp.StatusCode)
			}
			want := tc.status
			if want == 500 {
				want = 502
			}
			if want == 401 {
				want = 503
			}
			if tc.content || tc.heartbeat {
				want = 200
				if strings.Count(text, "event: error") != 1 || strings.Contains(text, "event: message_stop") || tc.heartbeat != strings.Contains(text, "event: ping") || tc.content != strings.Contains(text, "event: content_block_delta") {
					t.Fatal("unexpected SSE sequence")
				}
			}
			if got.resp.StatusCode != want {
				t.Fatalf("HTTP %d want %d", got.resp.StatusCode, want)
			}
			if tc.status == 429 && (!strings.Contains(text, "retry in 2s") || (want == 429) != (got.resp.Header.Get("Retry-After") == "2")) {
				t.Fatal("retry delay lost")
			}
		})
	}
}
