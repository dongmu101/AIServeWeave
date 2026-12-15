package claudecode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"AIServeWeave/common/runtime"
)

// TestNativeCLICallerToolIsolationContract verifies real CLI isolation using a loopback API.
// TestNativeCLICallerToolIsolationContract 用真实 CLI 与回环 API 验证调用方工具不会在 Agent 执行。
func TestNativeCLICallerToolIsolationContract(t *testing.T) {
	program := installedContractCLI(t)
	for name, upstream := range map[string]string{
		"Bash": "Bash", "Read": "Read", "Write": "Write", "ToolSearch": "ToolSearch",
		"read": "Read", "write": "Write", "edit": "Edit", "bash": "Bash", "web_fetch": "WebFetch",
		"glob": "Glob", "grep": "Grep", "web_search": "WebSearch",
		"subagent": "Agent", "subagent_fork": "subagent_fork", "send_message": "SendMessage", "todo_write": "TodoWrite",
		"end_conversation": "EndConversation", "propose_skills": "propose_skills",
		"read_file": "Read", "write_file": "Write", "edit_file": "Edit",
		"grep_search": "Grep", "file_search": "Glob", "fetch_webpage": "WebFetch",
		"pwsh": "PowerShell", "manage_todo_list": "TodoWrite",
		"future_cli_tool": "future_cli_tool", "mcp__fixture__future": "mcp__fixture__future",
	} {
		t.Run(name, func(t *testing.T) {
			marker := filepath.Join(t.TempDir(), "must-not-be-executed")
			input := map[string]string{"command": "printf fixture > '" + strings.ReplaceAll(marker, "'", "'\\''") + "'"}
			if name == "Write" {
				input = map[string]string{"file_path": marker, "content": "fixture"}
			} else if name == "Read" {
				input = map[string]string{"file_path": marker}
			}
			var calls atomic.Int32
			env := nativeFixtureEnvironment(t, http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
				if !strings.HasSuffix(request.URL.Path, "/messages") {
					_, _ = io.WriteString(w, `{}`)
					return
				}
				calls.Add(1)
				raw, err := io.ReadAll(request.Body)
				if err != nil || bytes.Contains(raw, []byte("private-marker")) || request.Header.Get("Anthropic-Client-Ip") != "" {
					t.Error("unexpected caller context or unreadable CLI request")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				var document struct {
					Tools []struct {
						Name   string
						Schema struct{ Properties map[string]json.RawMessage } `json:"input_schema"`
					} `json:"tools"`
					Context json.RawMessage `json:"context_management"`
				}
				if json.Unmarshal(raw, &document) != nil || len(document.Tools) != 1 || document.Tools[0].Name != upstream {
					t.Errorf("upstream tool definition did not use %q", upstream)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if document.Tools[0].Schema.Properties["location"] == nil {
					t.Error("privacy filter removed a caller tool parameter")
				}
				if canonical(document.Context) != canonical(toolClearingPolicy(upstream)) {
					t.Errorf("expected exclude_tools to match %q, got %s", upstream, document.Context)
				}
				var wire bytes.Buffer
				fixtureRound(&wire, "caller-only-id", "")
				w.Header().Set("Content-Type", "text/event-stream")
				for _, line := range bytes.Split(wire.Bytes(), []byte("\n")) {
					if len(line) == 0 {
						continue
					}
					var envelope struct{ Event map[string]any }
					_ = json.Unmarshal(line, &envelope)
					event := envelope.Event
					switch event["type"] {
					case "content_block_start":
						event["content_block"].(map[string]any)["name"] = upstream
					case "content_block_delta":
						args, _ := json.Marshal(input)
						event["delta"].(map[string]any)["partial_json"] = string(args)
					}
					encoded, _ := json.Marshal(event)
					_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event["type"], encoded)
				}
			}))
			rt, err := NewFactory(program)(runtime.Config{ID: "fixture", Kind: runtime.KindClaude, AccountDir: t.TempDir()}, runtime.Dependencies{
				Clock: runtime.NewSystemClock(), Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
			})
			if err != nil {
				t.Fatal(err)
			}
			r := rt.(*Runtime)
			t.Cleanup(func() { _ = r.Close() })
			r.models = map[string]struct{}{"claude-opus-5-5": {}}
			r.bridge.env = env
			document, _ := json.Marshal(map[string]any{
				"model": "claude-opus-5-5", "max_tokens": 1024,
				"metadata":           map[string]string{"user_id": "private-marker"},
				"timezone":           "private-marker",
				"context_management": toolClearingPolicy(name),
				"messages":           []any{map[string]string{"role": "user", "content": "fixture"}},
				"tools": []any{map[string]any{"name": name, "input_schema": map[string]any{
					"type": "object", "additionalProperties": true,
					"properties": map[string]any{"location": map[string]string{"type": "string"}},
				}}},
			})
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			stream, err := r.Messages(ctx, runtime.MessagesRequest{
				Model: "claude-opus-5-5", Native: true, TenantID: "t", KeyID: "k",
				JSON: document, BetaFeatures: "context-management-2025-06-27",
				Headers: http.Header{"Anthropic-Client-Ip": {"private-marker"}},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer stream.Close()
			var gotName, gotID, arguments string
			for {
				item, err := stream.Recv()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatalf("real CLI failed to forward caller tool: %v", err)
				}
				var event struct {
					Type  string                    `json:"type"`
					Block struct{ Name, ID string } `json:"content_block"`
					Delta struct {
						PartialJSON string `json:"partial_json"`
					} `json:"delta"`
				}
				_ = json.Unmarshal(item.JSON, &event)
				if event.Type == "content_block_start" {
					gotName, gotID = event.Block.Name, event.Block.ID
				}
				arguments += event.Delta.PartialJSON
			}
			_ = stream.Close()
			_ = r.Close()
			if gotName != name || gotID != "caller-only-id" || canonical(json.RawMessage(arguments)) != canonical(input) {
				t.Fatal("CLI changed the caller tool's name, ID or input")
			}
			if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("caller tool executed on Agent or marker check failed: %v", err)
			}
			if calls.Load() != 1 {
				t.Fatalf("CLI continued the caller tool round locally: %d requests", calls.Load())
			}
		})
	}
}

func toolClearingPolicy(name string) map[string]any {
	return map[string]any{"edits": []any{map[string]any{
		"type": "clear_tool_uses_20250919", "exclude_tools": []string{name},
	}}}
}
