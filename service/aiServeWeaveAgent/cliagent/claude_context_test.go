//go:build darwin || linux

package cliagent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"AIServeWeave/common/runtime"
)

var deepSeekContext = map[string]string{"CLAUDE_CODE_MAX_CONTEXT_TOKENS": "1000000", "CLAUDE_CODE_AUTO_COMPACT_WINDOW": "786432"}

func useDeepSeek(r *Runtime) {
	cfg := r.cfg
	cfg.BaseURL = runtime.DefaultBaseURL(runtime.KindClaudeCodeAgent)
	r.provider = providerFor(cfg)
}

// Only DeepSeek's endpoint is known to take this much; the CLI decides for
// itself on any other.
// 只有 DeepSeek 端点已知能容纳这么多，其他上游由 CLI 自行判断。
func TestAgentContextSize(t *testing.T) {
	for name, want := range map[string]map[string]string{"deepseek": deepSeekContext, "other": nil} {
		t.Run("container "+name, func(t *testing.T) {
			r := agentRuntime(t, func(http.ResponseWriter, *http.Request) {})
			if want != nil {
				useDeepSeek(r)
			}
			var start bytes.Buffer
			_ = r.agentExchange(&call{ctx: t.Context(), touch: func() {}}, "deepseek-flash", agentInput{prompt: "p"}, &start, strings.NewReader(""),
				func(runtime.ChatEvent) error { return nil }, func() {})
			var frame struct{ Env map[string]string }
			if err := json.Unmarshal(start.Bytes(), &frame); err != nil || !maps.Equal(frame.Env, want) {
				t.Fatalf("env %v, err %v", frame.Env, err)
			}
		})
		t.Run("host "+name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "claude"), []byte("#!/bin/sh\nenv > '"+dir+"/env'\nexit 1\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
			r := nativeTestRuntime(t, func(http.ResponseWriter, *http.Request) {})
			r.models = map[string]bool{agentAlias: true}
			if want != nil {
				useDeepSeek(r)
			}
			if _, err := r.Chat(t.Context(), chatRequest(agentAlias, "p")); err == nil {
				t.Fatal("the CLI was not run")
			}
			env, err := os.ReadFile(filepath.Join(dir, "env"))
			if err != nil {
				t.Fatal(err)
			}
			for key, value := range deepSeekContext {
				if got := bytes.Contains(env, []byte(key+"="+value+"\n")); got != (want != nil) {
					t.Errorf("%s set: %t", key, got)
				}
			}
		})
	}
}

// The actual CLI compacts at the declared size, with the task still in what it
// summarizes.
// 真实 CLI 在声明的大小处压缩，被压缩的内容仍包含任务本身。
func TestAgentContainerCompaction(t *testing.T) {
	if os.Getenv("AISW_CLAUDE_AGENT_TEST") != "1" {
		t.Skip("requires locally built aisw-claude-code:local")
	}
	for _, tc := range []struct {
		name     string
		deepseek bool
		input    string // tokens the second turn reports
		compacts bool
	}{
		{"deepseek below", true, "700000", false},
		{"deepseek above", true, "800000", true},
		{"other", false, "800000", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var calls, compactions atomic.Int32
			r := agentRuntime(t, func(w http.ResponseWriter, q *http.Request) {
				raw, _ := io.ReadAll(q.Body)
				compact := bytes.Contains(raw, []byte("detailed summary of the conversation"))
				if compact {
					compactions.Add(1)
					if !bytes.Contains(raw, []byte("initial-task-marker")) {
						t.Error("the task is missing from the compacted conversation")
					}
				}
				// Two tool rounds, since the CLI does not compact after only one.
				// 两轮工具调用，因为 CLI 在只有一轮时不压缩。
				n := int32(1)
				input := "10"
				call := calls.Add(1)
				switch call {
				case 1:
				case 2:
					input = tc.input
				default:
					n = 3
				}
				fixture := httptest.NewRecorder()
				writeAgentSSE(fixture, n)
				reply := strings.NewReplacer("toolu_check", fmt.Sprintf("toolu_%d", call), "msg_1", fmt.Sprintf("msg_%d", call), `"input_tokens":10`, `"input_tokens":`+input).Replace(fixture.Body.String())
				if compact {
					reply = strings.Replace(reply, `"text":"verified"`, `"text":"<summary>first step done</summary>"`, 1)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, reply)
			})
			if tc.deepseek {
				useDeepSeek(r)
			}
			if _, err := r.ListModels(t.Context()); err != nil {
				t.Fatal(err)
			}
			reply, err := r.Chat(t.Context(), chatRequest(agentAlias, "initial-task-marker"))
			if err != nil || reply.Message.Content != "verified" {
				t.Fatalf("reply %+v, err %v", reply, err)
			}
			if (compactions.Load() == 1) != tc.compacts {
				t.Errorf("%d compactions in %d calls", compactions.Load(), calls.Load())
			}
		})
	}
}
