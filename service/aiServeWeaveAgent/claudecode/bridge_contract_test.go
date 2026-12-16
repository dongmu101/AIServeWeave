package claudecode

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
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

// Compare the same bridge request with the production defaults and the
// installed CLI's default caching. Only the local fixture unsets the flag.
// 仅回环对照组移除缓存开关，生产没有可由请求控制的开关。
func TestBridgeCacheCLIContract(t *testing.T) {
	program := installedContractCLI(t)
	if goruntime.GOOS == "windows" {
		t.Skip("control fixture requires POSIX sh")
	}
	program, err := exec.LookPath(program)
	if err != nil {
		t.Fatal(err)
	}
	const model = "claude-sonnet-4-6"
	for _, control := range []bool{false, true} {
		t.Run(fmt.Sprintf("cli_default_%t", control), func(t *testing.T) {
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
				if got := bytes.Contains(data, []byte("\"cache_control\"")); got != control {
					t.Errorf("cache_control present=%t, want %t", got, control)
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
			if control {
				b.program = filepath.Join(t.TempDir(), "fixture")
				if err := os.WriteFile(b.program, []byte("#!/bin/sh\nunset DISABLE_PROMPT_CACHING\nexec \"$FIXTURE_PROGRAM\" \"$@\"\n"), 0700); err != nil {
					t.Fatal(err)
				}
				b.env = append(b.env, "FIXTURE_PROGRAM="+program)
			}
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
		})
	}
}
