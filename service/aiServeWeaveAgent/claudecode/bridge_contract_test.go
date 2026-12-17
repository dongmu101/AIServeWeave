package claudecode

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"AIServeWeave/common/runtime"
)

// Use the installed, unmodified CLI, an isolated config and a loopback API.
// 真实 CLI 的两次同名同参调用必须收到各自对应的结果。
func TestBridgeParallelCLIContract(t *testing.T) {
	program := installedContractCLI(t)
	const model = "claude-sonnet-4-6"
	b := newMessagesBridge(program, model, map[string]principal{"first": {"tenant", "key"}}, runtime.NewSystemClock())
	var calls atomic.Int32
	b.env = nativeFixtureEnvironment(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/messages") {
			io.WriteString(w, "{}")
			return
		}
		var doc struct {
			Messages []bridgeMessage
			Tools    []struct{ Name string }
		}
		if json.NewDecoder(r.Body).Decode(&doc) != nil || len(doc.Messages) == 0 {
			t.Error("invalid request")
			w.WriteHeader(400)
			return
		}
		var wire bytes.Buffer
		switch calls.Add(1) {
		case 1:
			fixtureRound(&wire, "toolu_A", "")
		case 2:
			var blocks []messageBlock
			if json.Unmarshal(doc.Messages[len(doc.Messages)-1].Content, &blocks) != nil {
				t.Error("missing tool results")
			}
			matched := 0
			for _, b := range blocks {
				if b.Type != "tool_result" {
					continue
				}
				if b.IsError || !strings.Contains(string(b.Content), "result-for-"+b.ToolUseID) {
					t.Error("tool result mismatch")
				}
				matched++
			}
			if matched != 2 {
				t.Errorf("got %d results", matched)
			}
			fixtureRound(&wire, "", "both matched")
		default:
			t.Error("unexpected request")
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		lines := bytes.Split(bytes.TrimSpace(wire.Bytes()), []byte("\n"))
		if calls.Load() == 1 {
			copyBlock := bytes.Join(lines[1:4], []byte("\n"))
			copyBlock = bytes.ReplaceAll(copyBlock, []byte("toolu_A"), []byte("toolu_B"))
			copyBlock = bytes.ReplaceAll(copyBlock, []byte(`"index":0`), []byte(`"index":1`))
			lines = append(lines[:4:4], append(bytes.Split(copyBlock, []byte("\n")), lines[4:]...)...)
		}
		for _, line := range lines {
			var envelope struct{ Event json.RawMessage }
			_ = json.Unmarshal(line, &envelope)
			var event struct{ Type string }
			_ = json.Unmarshal(envelope.Event, &event)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event.Type, envelope.Event)
		}
	}))
	defer b.close()
	req := testMessagesRequest()
	req.Model = model
	first := sendMessages(b, req, "first")
	var msg struct{ Content []messageBlock }
	if first.Code != 200 || json.Unmarshal(first.Body.Bytes(), &msg) != nil || len(msg.Content) != 2 {
		t.Fatalf("expected two tools, got HTTP %d", first.Code)
	}
	results := []messageBlock{}
	for i := 1; i >= 0; i-- {
		if msg.Content[i].Name != "read_file" {
			t.Fatal("tool name not restored")
		}
		results = append(results, messageBlock{Type: "tool_result", ToolUseID: msg.Content[i].ID, Content: mustMarshal("result-for-" + []string{"toolu_A", "toolu_B"}[i])})
	}
	req.Messages = append(req.Messages, bridgeMessage{Role: "assistant", Content: mustMarshal(msg.Content)}, bridgeMessage{Role: "user", Content: mustMarshal(results)})
	second := sendMessages(b, req, "first")
	if second.Code != 200 || !strings.Contains(second.Body.String(), "both matched") || calls.Load() != 2 {
		t.Fatalf("unexpected status=%d, rounds=%d", second.Code, calls.Load())
	}
}

// The bridge leaves the CLI's default prompt caching on: a retained CLI resends
// its whole context every tool round, and the cache marks let the upstream
// reuse that prefix instead of billing it again.
// 桥接保留 CLI 默认的提示缓存：常驻 CLI 每个工具回合都会重发完整上下文，缓存标记让上游复用
// 这段前缀，而不是重新计量。
func TestBridgeCacheCLIContract(t *testing.T) {
	program := installedContractCLI(t)
	const model = "claude-sonnet-4-6"
	var calls atomic.Int32
	env := nativeFixtureEnvironment(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/messages") {
			io.WriteString(w, "{}")
			return
		}
		data, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBytes))
		if err != nil || !json.Valid(data) {
			t.Error("invalid loopback request")
			w.WriteHeader(400)
			return
		}
		calls.Add(1)
		if !bytes.Contains(data, []byte("\"cache_control\"")) {
			t.Error("bridge request carries no cache_control")
		}
		var wire bytes.Buffer
		fixtureRound(&wire, "", "fixture complete")
		w.Header().Set("Content-Type", "text/event-stream")
		for _, line := range bytes.Split(bytes.TrimSpace(wire.Bytes()), []byte("\n")) {
			var envelope struct{ Event json.RawMessage }
			_ = json.Unmarshal(line, &envelope)
			var event struct{ Type string }
			_ = json.Unmarshal(envelope.Event, &event)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event.Type, envelope.Event)
		}
	}))
	b := newMessagesBridge(program, model, map[string]principal{"first": {"tenant", "key"}}, runtime.NewSystemClock())
	defer b.close()
	b.env = env
	req := testMessagesRequest()
	req.Model = model
	for range 2 {
		if w := sendMessages(b, req, "first"); w.Code != 200 || !strings.Contains(w.Body.String(), "fixture complete") {
			t.Fatalf("bridge HTTP %d", w.Code)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("got %d upstream requests", calls.Load())
	}
}
