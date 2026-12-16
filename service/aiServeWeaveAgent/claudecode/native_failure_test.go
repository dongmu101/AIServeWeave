package claudecode

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"AIServeWeave/common/runtime"
)

func TestNativeStructuredFailures(t *testing.T) {
	for _, tc := range []struct {
		kind   string
		status int
		code   runtime.ErrorCode
	}{
		{"overloaded_error", 529, runtime.ErrorUpstream},
		{"rate_limit_error", 429, runtime.ErrorRateLimited},
		{"authentication_error", 401, runtime.ErrorUpstream},
		{"permission_error", 403, runtime.ErrorUpstream},
		{"timeout_error", 504, runtime.ErrorTimeout},
		{"request_too_large", 413, runtime.ErrorCapability},
		{"invalid_request_error", 400, runtime.ErrorCapability},
	} {
		for _, source := range []string{"stream", "synthetic", "result"} {
			t.Run(tc.kind+"/"+source, func(t *testing.T) {
				var b bytes.Buffer
				switch source {
				case "stream":
					emitFixture(&b, map[string]any{"type": "error", "error": map[string]string{"type": tc.kind, "message": "PRIVATE_MARKER"}})
				case "synthetic":
					fmt.Fprintf(&b, `{"type":"assistant","error":"unknown","is_api_error_message":true,"api_error_status":%d,"message":{"model":"<synthetic>","content":[{"type":"text","text":"PRIVATE_MARKER"}]}}`+"\n", tc.status)
					fmt.Fprintln(&b, `{"type":"result","is_error":true}`)
				case "result":
					fmt.Fprintf(&b, `{"type":"result","is_error":true,"api_error_status":%d,"result":"PRIVATE_MARKER"}`+"\n", tc.status)
				}
				s, out, err := runBridge(t, nativeRequest(), b.String())
				var logs bytes.Buffer
				r := &Runtime{bridge: newMessagesBridge("unused", "sonnet", nil, runtime.NewSystemClock()), logger: slog.New(slog.NewTextHandler(&logs, nil))}
				failure := r.roundError(err)
				var re *runtime.RuntimeError
				if !errors.As(failure, &re) || re.Code != tc.code || re.Retryable != (tc.status == 429) || (tc.status != 429 && re.StatusCode != tc.status) || (tc.status == 429 && re.RetryAfter <= 0) {
					t.Fatalf("wrong failure: %+v", failure)
				}
				if tc.status == 429 {
					want := map[string]string{"synthetic": "assistant_rate_limit", "result": "result_status", "stream": "stream_error"}
					if !strings.Contains(logs.String(), "limit_source="+want[source]) {
						t.Fatal("wrong quota source")
					}
				}
				if (tc.status == 401 || tc.status == 403) && s.authStatus != tc.status {
					t.Fatal("lost login/model pause")
				}
				if strings.Contains(out+logs.String()+failure.Error()+err.Error(), "PRIVATE_MARKER") {
					t.Fatal("raw payload escaped")
				}
			})
		}
	}
}

func TestNativeResetSurvivesLessSpecificErrors(t *testing.T) {
	var holds int
	s := &messagesSession{ctx: t.Context(), request: nativeRequest(), quotaRefused: func(scope string, reset time.Time) { holds++ }}
	wire := `{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","rateLimitType":"five_hour","resetsAt":2000000000}}
{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","rateLimitType":"five_hour"}}
{"type":"result","is_error":true,"api_error_status":429}
`
	_, err := bridgeEvents(strings.NewReader(wire), s)
	var q *quotaError
	if !errors.As(err, &q) || q.resetsAt.Unix() != 2000000000 || holds != 1 {
		t.Fatalf("lost reset or applied hold twice: holds=%d", holds)
	}
}

func TestNativeStatusInOrdinaryTextIsNotAnError(t *testing.T) {
	_, _, err := runBridge(t, nativeRequest(), nativeTextRound(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"API Error: 429 overloaded_error 401"}]}}
`, "end_turn")+`{"type":"result","subtype":"success","api_error_status":429}
`)
	if err != nil {
		t.Fatalf("model prose changed terminal status: %v", err)
	}
}
