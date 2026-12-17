package claudecode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
)

// Drive the real stream parser and response writer. Only the CLI stdout is synthetic.
func TestCLIUsageReconciliation(t *testing.T) {
	for _, tc := range []struct {
		name, start, delta, result, want string
		fallback, mismatch               bool
	}{
		{"result fills missing fields", `{"input_tokens":120,"output_tokens":1}`, `{}`,
			`"usage":{"input_tokens":120,"output_tokens":25,"cache_read_input_tokens":300,"cache_creation_input_tokens":80,"cache_creation":{"ephemeral_1h_input_tokens":60,"ephemeral_5m_input_tokens":20},"private":"SECRET"}`,
			`{"input_tokens":120,"output_tokens":25,"cache_read_input_tokens":300,"cache_creation_input_tokens":80,"cache_creation":{"ephemeral_1h_input_tokens":60,"ephemeral_5m_input_tokens":20}}`, true, false},
		{"missing start usage and delta usage", "", "",
			`"modelUsage":{"sonnet":{"inputTokens":12,"outputTokens":7,"cacheReadInputTokens":4,"cacheCreationInputTokens":9,"cacheCreationEphemeral1hInputTokens":9,"maxOutputTokens":300,"costUSD":5,"private":"SECRET"}}`,
			`{"input_tokens":12,"output_tokens":7,"cache_read_input_tokens":4,"cache_creation_input_tokens":9,"cache_creation":{"ephemeral_1h_input_tokens":9}}`, true, false},
		{"do not sum or replace valid zero", `{"input_tokens":3,"output_tokens":1,"cache_creation_input_tokens":0,"cache_read_input_tokens":0}`, `{"output_tokens":0,"future":true}`,
			`"usage":{"input_tokens":9,"output_tokens":7,"cache_read_input_tokens":10},"modelUsage":{"sonnet":{"inputTokens":55,"outputTokens":77}}`,
			`{"input_tokens":3,"output_tokens":0,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"future":true}`, false, true},
		{"per field priority", `{"input_tokens":8}`, `{"output_tokens":11,"future":null,"cache_read_input_tokens":null}`,
			`"usage":{"cache_creation_input_tokens":3},"modelUsage":{"sonnet":{"cacheCreationInputTokens":5,"cacheReadInputTokens":100}}`,
			`{"input_tokens":8,"output_tokens":11,"cache_creation_input_tokens":3,"cache_read_input_tokens":100,"future":null}`, true, true},
		{"ambiguous models and inconsistent cache split", `{"input_tokens":8}`, `{"output_tokens":11}`,
			`"usage":{"cache_creation_input_tokens":3,"cache_creation":{"ephemeral_1h_input_tokens":8}},"modelUsage":{"sonnet":{"cacheReadInputTokens":5},"other":{"cacheReadInputTokens":8}}`,
			`{"input_tokens":8,"output_tokens":11,"cache_creation_input_tokens":3}`, true, false},
		{"iterations stay authoritative", `{"input_tokens":3}`, `{"iterations":[{"input_tokens":2,"output_tokens":4}],"output_tokens":4}`,
			`"usage":{"cache_read_input_tokens":50,"output_tokens":9}`,
			`{"input_tokens":3,"iterations":[{"input_tokens":2,"output_tokens":4}],"output_tokens":4}`, false, false},
		{"unusable counters", `{"input_tokens":4}`, `{}`,
			`"usage":{"output_tokens":-1,"cache_read_input_tokens":1.2,"cache_creation_input_tokens":999999999999999999999},"modelUsage":{"other":{"outputTokens":40}}`,
			`{"input_tokens":4}`, false, false},
		{"missing result usage", `{"input_tokens":4}`, `{"output_tokens":8}`, `"result":"SECRET"`,
			`{"input_tokens":4,"output_tokens":8}`, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, stream := range []bool{false, true} {
				var wire bytes.Buffer
				msg := map[string]any{"model": "sonnet", "id": "msg_fixture", "content": []any{}}
				if tc.start != "" {
					msg["usage"] = json.RawMessage(tc.start)
				}
				emitFixture(&wire, map[string]any{"type": "message_start", "message": msg})
				delta := map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": "end_turn", "future": true}, "extra": "keep"}
				if tc.delta != "" {
					delta["usage"] = json.RawMessage(tc.delta)
				}
				emitFixture(&wire, delta)
				emitFixture(&wire, map[string]string{"type": "message_stop"})
				fmt.Fprintf(&wire, `{"type":"result","subtype":"success",%s}`+"\n", tc.result)
				s := &messagesSession{ctx: t.Context(), request: testMessagesRequest(), events: make(chan bridgeEvent, 8), changed: make(chan struct{})}
				s.request.native = true
				final, err := bridgeEvents(&wire, s)
				if err != nil {
					t.Fatal(err)
				}
				if err = s.send(final, nil); err != nil {
					t.Fatal(err)
				}
				rec := httptest.NewRecorder()
				if err = (&messagesBridge{}).respond(t.Context(), rec, s, stream); err != nil {
					t.Fatal(err)
				}
				if strings.Contains(rec.Body.String(), "SECRET") {
					t.Fatal("CLI-only metadata exposed")
				}
				var resp struct{ Usage map[string]any }
				if stream {
					var kinds []string
					for _, line := range strings.Split(rec.Body.String(), "\n") {
						data, ok := strings.CutPrefix(line, "data: ")
						if !ok {
							continue
						}
						var item struct {
							Type, Extra string
							Message     struct{ Usage map[string]any }
							Usage       map[string]any
						}
						if err := json.Unmarshal([]byte(data), &item); err != nil {
							t.Fatal(err)
						}
						kinds = append(kinds, item.Type)
						switch item.Type {
						case "message_start":
							resp.Usage = item.Message.Usage
						case "message_delta":
							if item.Extra != "keep" || resp.Usage == nil {
								t.Fatalf("missing extension or usage: %s", data)
							}
							for k, v := range item.Usage {
								resp.Usage[k] = v
							}
						}
					}
					if strings.Join(kinds, ",") != "message_start,message_delta,message_stop" {
						t.Fatalf("events %v", kinds)
					}
				} else if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
					t.Fatal(err)
				}
				if canonical(resp.Usage) != canonical(json.RawMessage(tc.want)) {
					t.Fatalf("stream=%v usage=%v, want %s", stream, resp.Usage, tc.want)
				}
				attrs := fmt.Sprint(s.takeStats().report(nil, "fixture", nil))
				if strings.Contains(attrs, "cli_usage_fallback") != tc.fallback || strings.Contains(attrs, "cli_usage_mismatch") != tc.mismatch {
					t.Fatalf("diagnostics %s", attrs)
				}
			}
		})
	}
}

func TestCLIUsageDoesNotReplayToolRounds(t *testing.T) {
	var wire bytes.Buffer
	fixtureRound(&wire, "tool-1", "")
	fixtureRound(&wire, "", "done")
	fmt.Fprintln(&wire, `{"type":"result","subtype":"success","usage":{"input_tokens":6,"output_tokens":14,"cache_read_input_tokens":500},"modelUsage":{"fixture":{"cacheReadInputTokens":500}}}`)
	s := &messagesSession{ctx: context.Background(), request: testMessagesRequest(), events: make(chan bridgeEvent, 32), pending: map[string]*pendingTool{}, changed: make(chan struct{})}
	if _, err := bridgeEvents(&wire, s); err != nil {
		t.Fatal(err)
	}
	close(s.events)
	for item := range s.events {
		// A generated tool ID can also contain the digits 500.
		type usage struct {
			CacheRead int `json:"cache_read_input_tokens"`
		}
		var event struct {
			Usage   usage
			Message struct{ Usage usage }
		}
		if err := json.Unmarshal(item.data, &event); err != nil {
			t.Fatal(err)
		}
		if event.Usage.CacheRead != 0 || event.Message.Usage.CacheRead != 0 {
			t.Fatal("process totals attributed to a single public round")
		}
	}
}

func TestCLIUsageDoesNotTurnFailureIntoSuccess(t *testing.T) {
	var wire bytes.Buffer
	fixtureRound(&wire, "", "partial")
	fmt.Fprintln(&wire, `{"type":"result","subtype":"error_during_execution","is_error":true,"usage":{"input_tokens":100}}`)
	s := &messagesSession{ctx: t.Context(), request: testMessagesRequest(), events: make(chan bridgeEvent, 8), changed: make(chan struct{})}
	if _, err := bridgeEvents(&wire, s); !errors.Is(err, errCLIResult) {
		t.Fatal(err)
	}
}
