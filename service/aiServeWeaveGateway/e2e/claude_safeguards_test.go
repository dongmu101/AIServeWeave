//go:build darwin || linux

package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/claudecode"
	"AIServeWeave/service/aiServeWeaveGateway/httpapi"
	"AIServeWeave/service/aiServeWeaveGateway/scheduler"
)

func claudeFixtureExtraBody() []byte {
	for i := 1; i+1 < len(os.Args); i++ {
		if os.Args[i] != "--settings" {
			continue
		}
		data, err := os.ReadFile(os.Args[i+1])
		if err != nil {
			break
		}
		var settings struct {
			Env map[string]string `json:"env"`
		}
		if json.Unmarshal(data, &settings) == nil && settings.Env["CLAUDE_CODE_EXTRA_BODY"] != "" {
			return []byte(settings.Env["CLAUDE_CODE_EXTRA_BODY"])
		}
	}
	return []byte(os.Getenv("CLAUDE_CODE_EXTRA_BODY"))
}

func claudeSafeguardsProcessFixture(_ []byte, extra map[string]json.RawMessage) {
	prompt := []byte(extra["messages"])
	var betas []string
	var guards []struct {
		Type    string `json:"type"`
		Context struct {
			Round   int               `json:"fixture_round"`
			Outcome string            `json:"fixture_outcome"`
			Roots   map[string]string `json:"rule_roots"`
		} `json:"classifier_context"`
	}
	if json.Unmarshal(extra["betas"], &betas) != nil || !slices.Contains(betas, "future-feature-2099-01-01") || json.Unmarshal(extra["safeguards"], &guards) != nil || len(guards) != 1 || guards[0].Type != "dangerous_tool_use" || !strings.Contains(os.Getenv("ANTHROPIC_CUSTOM_HEADERS"), "anthropic-version: 2023-06-01") {
		os.Exit(3)
	}
	if guards[0].Context.Round > 0 && (guards[0].Context.Roots["session"] != "/work" || extra["context_management"] != nil || !slices.Contains(betas, "dangerous-tool-use-2026-09-03")) {
		os.Exit(3)
	}
	emit := func(event any) {
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"type": "stream_event", "event": event})
	}
	if strings.HasPrefix(guards[0].Context.Outcome, "rejected_") {
		message := "context_management: Extra inputs are not permitted PRIVATE_UPSTREAM_MARKER"
		if guards[0].Context.Outcome == "rejected_beta" {
			message = "Unexpected value(s) future-feature-2099-01-01 for anthropic-beta PRIVATE_UPSTREAM_MARKER"
		}
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"type": "assistant", "error": "unknown", "is_api_error_message": true, "api_error_status": 400, "message": map[string]any{"model": "<synthetic>", "content": []any{map[string]string{"type": "text", "text": "API Error: 400 " + message}}}})
		fmt.Println(`{"type":"result","subtype":"success","is_error":true}`)
		return
	}
	emit(map[string]any{"type": "message_start", "message": map[string]any{"id": "msg_guarded", "type": "message", "role": "assistant", "model": "fixture", "content": []any{}, "usage": map[string]int{"input_tokens": 3, "output_tokens": 0}}})
	if strings.HasPrefix(guards[0].Context.Outcome, "compaction_") {
		var thinking struct{ Type string }
		if json.Unmarshal(extra["thinking"], &thinking) != nil || thinking.Type != "adaptive" {
			os.Exit(3)
		}
		block := map[string]any{"type": "compaction", "content": "original summary", "signature": "original-signature"}
		if guards[0].Context.Outcome == "compaction_threshold" {
			block["content"] = nil
		} else if string(extra["compaction"]) != `{"type":"summarize"}` {
			os.Exit(3)
		}
		emit(map[string]any{"type": "content_block_start", "index": 0, "content_block": block})
		if guards[0].Context.Outcome == "compaction_threshold" {
			emit(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "compaction_delta", "content": "original summary", "encrypted_content": "opaque-summary"}})
		}
		emit(map[string]any{"type": "content_block_stop", "index": 0})
		emit(map[string]any{"type": "message_delta", "delta": map[string]string{"stop_reason": "compaction"}, "usage": map[string]int{"output_tokens": 7}})
		emit(map[string]string{"type": "message_stop"})
		return
	}
	stop := "end_turn"
	calls := map[string]any{}
	if guards[0].Context.Round == 1 {
		var tools []struct{ Name string }
		if json.Unmarshal(extra["tools"], &tools) != nil || len(tools) != 1 || tools[0].Name != "read_file" {
			os.Exit(3)
		}
		emit(map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "tool_use", "id": "guarded-upstream-id", "name": "read_file", "input": map[string]any{}, "caller": map[string]string{"type": "direct"}}})
		emit(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "input_json_delta", "partial_json": `{"path":"caller-only.txt"}`}})
		stop = "tool_use"
		calls["guarded-upstream-id"] = map[string]any{"type": "evaluated", "outcome": guards[0].Context.Outcome, "opaque": "upstream-verdict"}
	} else {
		text := "caller-safe-result"
		if guards[0].Context.Outcome == "flagged" {
			text = "caller-denied"
		}
		if guards[0].Context.Round != 2 || !bytes.Contains(prompt, []byte(text)) {
			os.Exit(3)
		}
		emit(map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "text", "text": ""}})
		emit(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]string{"type": "text_delta", "text": text}})
		for _, cited := range []string{"first-citation", "second-citation"} {
			emit(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "citations_delta", "citation": map[string]any{"type": "char_location", "cited_text": cited, "document_index": 0, "start_char_index": 0, "end_char_index": 1}}})
		}
	}
	emit(map[string]any{"type": "content_block_stop", "index": 0})
	emit(map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": stop, "future_delta": true, "safeguard_results": []any{map[string]any{"type": "dangerous_tool_use", "status": map[string]any{"type": "available", "tool_uses": calls}}}}, "context_management": map[string]any{"applied_edits": []any{}}, "usage": map[string]int{"output_tokens": 7}})
	emit(map[string]string{"type": "message_stop"})
	if stop == "tool_use" {
		time.Sleep(30 * time.Second)
		return
	}
	// Cache counts are available only in the CLI summary, after message_stop.
	fmt.Println(`{"type":"result","subtype":"success","usage":{"input_tokens":3,"output_tokens":7,"cache_read_input_tokens":123},"modelUsage":{"fixture":{"cacheCreationInputTokens":45}}}`)
}

func TestClaudeSafeguardsNativeRecoveryThroughTunnel(t *testing.T) {
	f := newFleetWithBackend(t, 2, runtime.KindClaude, claudecode.NewFactory(os.Args[0]))
	f.awaitReady(f.replicas...)
	var servers []*httptest.Server
	for _, replica := range f.replicas {
		api := httpapi.New(scheduler.New(replica.server, scheduler.Config{}), httpapi.Config{Verifier: claudeLiveVerifier{}})
		t.Cleanup(api.Close)
		server := httptest.NewServer(api)
		t.Cleanup(server.Close)
		servers = append(servers, server)
	}
	for _, outcome := range []string{"compaction_threshold", "compaction_on_demand", "rejected_context", "rejected_beta"} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%t", outcome, stream), func(t *testing.T) {
				doc := map[string]any{
					"model": "claude-sonnet-4-6(high)", "max_tokens": 128, "stream": stream,
					"thinking":   map[string]string{"type": "adaptive"},
					"messages":   []any{map[string]string{"role": "user", "content": "summarize the original conversation"}},
					"safeguards": []any{map[string]any{"type": "dangerous_tool_use", "classifier_context": map[string]any{"fixture_outcome": outcome}}},
				}
				if outcome == "compaction_on_demand" {
					doc["compaction"] = map[string]string{"type": "summarize"}
				}
				body, _ := json.Marshal(doc)
				for _, server := range servers {
					req, err := http.NewRequestWithContext(t.Context(), "POST", server.URL+"/v1/messages", bytes.NewReader(body))
					if err != nil {
						t.Fatal(err)
					}
					req.Header.Set("Content-Type", "application/json")
					req.Header.Set("X-Api-Key", "claude-live-first")
					req.Header.Set("User-Agent", "claude-cli/fixture")
					req.Header.Set("Anthropic-Version", "2023-06-01")
					req.Header.Set("Anthropic-Beta", "future-feature-2099-01-01,compact-2026-09-04")
					resp, err := http.DefaultClient.Do(req)
					if err != nil {
						t.Fatal(err)
					}
					data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
					_ = resp.Body.Close()
					if err != nil {
						t.Fatal(err)
					}
					if strings.HasPrefix(outcome, "rejected_") {
						want := "context_management: Extra inputs are not permitted"
						if outcome == "rejected_beta" {
							want = "capability_rejected: beta_header:future-feature-2099-01-01"
						}
						if resp.StatusCode != 400 || !bytes.Contains(data, []byte(want)) || bytes.Contains(data, []byte("PRIVATE_UPSTREAM_MARKER")) {
							t.Fatalf("rejection lost or leaked: %d %s", resp.StatusCode, data)
						}
						continue
					}
					if resp.StatusCode != 200 || bytes.Contains(data, []byte("event: error")) || !bytes.Contains(data, []byte("original summary")) || !bytes.Contains(data, []byte("original-signature")) || !bytes.Contains(data, []byte(`"stop_reason":"compaction"`)) {
						t.Fatalf("compaction failed: %d %s", resp.StatusCode, data)
					}
					if outcome == "compaction_threshold" && !bytes.Contains(data, []byte("opaque-summary")) {
						t.Fatalf("encrypted compaction lost: %s", data)
					}
				}
			})
		}
	}
}

func TestClaudeSafeguardsThroughTunnel(t *testing.T) {
	f := newFleetWithBackend(t, 2, runtime.KindClaude, claudecode.NewFactory(os.Args[0]))
	f.awaitReady(f.replicas...)

	var servers []*httptest.Server
	for _, replica := range f.replicas {
		api := httpapi.New(scheduler.New(replica.server, scheduler.Config{}), httpapi.Config{Verifier: claudeLiveVerifier{}})
		t.Cleanup(api.Close)
		server := httptest.NewServer(api)
		t.Cleanup(server.Close)
		servers = append(servers, server)
	}
	for _, tc := range []struct {
		name, outcome string
		stream        bool
	}{
		{"JSON allow", "not_flagged", false}, {"SSE deny", "flagged", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			messages := []any{map[string]any{"role": "user", "content": "request caller tool with server safeguards"}}
			post := func(replica, round int, key string) (int, []byte) {
				classifier := map[string]any{
					"v": 1, "fixture_round": round, "fixture_outcome": tc.outcome,
					"rule_roots": map[string]string{"session": "/work"},
				}
				body, _ := json.Marshal(map[string]any{
					"model": "claude-sonnet-4-6", "max_tokens": 1024, "stream": tc.stream, "messages": messages,
					"tools":      []any{map[string]any{"name": "read_file", "input_schema": map[string]any{"type": "object", "properties": map[string]any{"path": map[string]string{"type": "string"}}}}},
					"safeguards": []any{map[string]any{"type": "dangerous_tool_use", "classifier_context": classifier}},
				})
				req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, servers[replica].URL+"/v1/messages?beta=true", bytes.NewReader(body))
				req.Header.Set("X-Api-Key", key)
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("User-Agent", "claude-cli/fixture")
				req.Header.Set("Anthropic-Version", "2023-06-01")
				req.Header.Set("Anthropic-Beta", "dangerous-tool-use-2026-09-03, future-feature-2099-01-01")
				response, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer response.Body.Close()
				data, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
				return response.StatusCode, data
			}
			status, first := post(0, 1, "claude-live-first")
			if status != 200 {
				t.Fatalf("status/body=%d/%s, want 200 and reviewed tool", status, first)
			}
			var response struct {
				Future  bool             `json:"future_delta"`
				Context json.RawMessage  `json:"context_management"`
				Content []map[string]any `json:"content"`
				Results []struct {
					Status struct {
						Calls map[string]map[string]any `json:"tool_uses"`
					} `json:"status"`
				} `json:"safeguard_results"`
			}
			if tc.stream {
				for _, line := range strings.Split(string(first), "\n") {
					if !strings.HasPrefix(line, "data: ") {
						continue
					}
					var event struct {
						Type  string
						Block map[string]any `json:"content_block"`
						Delta json.RawMessage
					}
					_ = json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event)
					if event.Type == "content_block_start" {
						event.Block["input"] = map[string]string{"path": "caller-only.txt"}
						response.Content = append(response.Content, event.Block)
					}
					if event.Type == "message_delta" {
						_ = json.Unmarshal(event.Delta, &response)
						if bytes.Contains(first, []byte(`"context_management"`)) {
							response.Context = json.RawMessage(`{}`)
						}
					}
				}
			} else if err := json.Unmarshal(first, &response); err != nil {
				t.Fatal(err)
			}
			if len(response.Content) != 1 || len(response.Results) != 1 {
				t.Fatalf("missing tool or safeguard verdict: %s", first)
			}
			if !response.Future || len(response.Context) == 0 || response.Content[0]["caller"] == nil {
				t.Fatalf("native response extensions lost: %s", first)
			}
			id, _ := response.Content[0]["id"].(string)
			if id != "guarded-upstream-id" || response.Results[0].Status.Calls[id]["outcome"] != tc.outcome || response.Results[0].Status.Calls[id]["opaque"] != "upstream-verdict" {
				t.Fatalf("wrong tool/verdict association: id=%s response=%s", id, first)
			}
			result := "caller-safe-result"
			if tc.outcome == "flagged" {
				result = "caller-denied"
			}
			messages = append(messages, map[string]any{"role": "assistant", "content": response.Content}, map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": id, "content": result, "is_error": tc.outcome == "flagged"}}})
			if status, body := post(1, 2, "claude-live-second"); status != 200 || !bytes.Contains(body, []byte(result)) {
				t.Fatalf("authenticated stateless request status=%d body=%s", status, body)
			}
			if status, final := post(1, 2, "claude-live-first"); status != 200 || !bytes.Contains(final, []byte(result)) || !bytes.Contains(final, []byte("safeguard_results")) {
				t.Fatalf("fresh-context continuation status/body=%d/%s", status, final)
			} else if bytes.Count(final, []byte(`"cache_read_input_tokens":123`)) != 1 || bytes.Count(final, []byte(`"cache_creation_input_tokens":45`)) != 1 {
				t.Fatalf("expected one set of cache counts from CLI summary: %s", final)
			} else if tc.stream {
				if !bytes.Contains(final, []byte(`"type":"citations_delta"`)) || !bytes.Contains(final, []byte("second-citation")) {
					t.Fatalf("native citation stream lost: %s", final)
				}
			} else {
				var cited struct {
					Content []struct {
						Citations []struct {
							Text string `json:"cited_text"`
						}
					}
				}
				if json.Unmarshal(final, &cited) != nil || len(cited.Content) != 1 || len(cited.Content[0].Citations) != 2 || cited.Content[0].Citations[1].Text != "second-citation" {
					t.Fatalf("native JSON citations lost: %s", final)
				}
			}
			if status, body := post(0, 2, "claude-live-first"); status != 200 || !bytes.Contains(body, []byte(result)) {
				t.Fatalf("stateless retry status=%d body=%s", status, body)
			}
		})
	}
}
