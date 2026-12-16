//go:build darwin || linux

package cliagent

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"AIServeWeave/common/runtime"
)

func nativeTestRuntime(t *testing.T, handler http.HandlerFunc) *Runtime {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	cfg := runtime.Config{ID: "deepseek-agent", Kind: runtime.KindClaudeCodeAgent, AgentMode: "native", BaseURL: server.URL + "/anthropic", APIKey: "private-native-test-key", Models: []string{"deepseek-flash"}, ModelAliases: map[string][]string{"deepseek-flash": {"7x-ops-Flash"}}}
	rt, err := New(cfg, runtime.Dependencies{Clock: runtime.NewSystemClock(), HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.Close() })
	return rt.(*Runtime)
}

func TestNativeAgentProbe(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("HOME", dir)
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "private")
	t.Setenv("CLAUDE_CONFIG_DIR", "/private-profile")
	t.Setenv("HTTPS_PROXY", "http://proxy.invalid")
	r := nativeTestRuntime(t, func(http.ResponseWriter, *http.Request) { t.Error("probe contacted upstream") })
	if _, err := r.Discover(t.Context()); err == nil {
		t.Fatal("reported model without CLI")
	}
	script := `#!/bin/sh
[ "$1" = "--version" ] && [ "$HOME" -ef . ] && [ "$CLAUDE_CONFIG_DIR" = "$HOME/.claude" ] || exit 1
[ -z "$ANTHROPIC_AUTH_TOKEN$HTTPS_PROXY" ] || exit 2
echo '2.1.348 (Claude Code)'
`
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	d, err := r.Discover(t.Context())
	if err != nil || len(d.Models) != 1 || d.Models[0].ID != "7x-ops-Flash" {
		t.Fatalf("discover: %v %v", d, err)
	}
	if h, err := r.Health(t.Context()); err != nil || h.State != runtime.StateHealthy {
		t.Fatal("native unhealthy", err)
	}
}

func TestNativeAgentInstalledCLI(t *testing.T) {
	if os.Getenv("AISW_NATIVE_CLAUDE_TEST") != "1" {
		t.Skip("requires local Claude Code CLI, uses a synthetic TLS upstream")
	}
	var calls atomic.Int32
	r := nativeTestRuntime(t, func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		body := object(b)
		if req.URL.Path != "/anthropic/v1/messages" || req.Header.Get("Authorization") != "Bearer private-native-test-key" || str(body, "model") != "deepseek-flash" || bytes.Contains(b, []byte("private-native-test-key")) || !bytes.Contains(b, []byte("native-test-prompt")) || !bytes.Contains(b, []byte("当前会话的公开模型 ID 是 **7x-ops-Flash**")) {
			t.Error("incorrect upstream request")
		}
		if raw := body["tools"]; len(raw) > 0 && string(raw) != "[]" {
			t.Error("local tools enabled")
		}
		calls.Add(1)
		writeAgentSSE(w, 3)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	models, err := r.ListModels(ctx)
	if err != nil || len(models) != 1 || models[0].ID != "7x-ops-Flash" {
		t.Fatal("discovery", err)
	}
	reply, err := r.Chat(ctx, chatRequest("7x-ops-Flash", "native-test-prompt"))
	if err != nil || reply.Model != "7x-ops-Flash" || reply.Message.Content != "verified" || reply.Usage.TotalTokens != 12 || calls.Load() != 1 {
		t.Fatalf("calls=%d err=%v", calls.Load(), err)
	}
}

func TestNativeAgentRelayBoundary(t *testing.T) {
	var calls atomic.Int32
	r := nativeTestRuntime(t, func(w http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		if req.Header.Get("Authorization") != "Bearer private-native-test-key" || req.Header.Get("X-Test") != "" {
			t.Error("untrusted headers reached provider")
		}
		body, _ := io.ReadAll(req.Body)
		if str(object(body), "model") != "deepseek-flash" {
			t.Error("upstream model override")
		}
		w.Header().Set("X-Test", "private")
		writeAgentSSE(w, 3)
	})
	for _, tc := range []struct {
		name, token, body string
		status            int
	}{
		{"unauthenticated", "", "{}", 404},
		{"tools", "temporary", `{"tools":[{"name":"Bash"}]}`, 400},
		{"ok", "temporary", `{"model":"other","messages":[]}`, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			relay := nativeRelay{r: r, model: "deepseek-flash", token: "temporary", touch: func() {}}
			req := httptest.NewRequest("POST", "/v1/messages", bytes.NewBufferString(tc.body))
			req.Header.Set("Authorization", "Bearer "+tc.token)
			req.Header.Set("X-Test", "injected")
			rec := httptest.NewRecorder()
			relay.ServeHTTP(rec, req)
			if rec.Code != tc.status || rec.Header().Get("X-Test") != "" {
				t.Fatal("unexpected relay response", rec.Code)
			}
			if tc.status == 200 && relay.usage.TotalTokens != 12 {
				t.Fatal("upstream usage lost")
			}
		})
	}
	if calls.Load() != 1 {
		t.Fatal("unexpected upstream call count")
	}
}

func TestNativeAgentCancel(t *testing.T) {
	if os.Getenv("AISW_NATIVE_CLAUDE_TEST") != "1" {
		t.Skip("requires local Claude Code CLI")
	}
	arrived := make(chan struct{}, 1)
	stopped := make(chan struct{}, 1)
	release := make(chan struct{})
	defer close(release)
	r := nativeTestRuntime(t, func(w http.ResponseWriter, req *http.Request) {
		_, _ = io.Copy(io.Discard, req.Body)
		arrived <- struct{}{}
		select {
		case <-req.Context().Done():
			stopped <- struct{}{}
		case <-release:
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := r.ListModels(ctx); err != nil {
		t.Fatal(err)
	}
	s, err := r.ChatStream(ctx, chatRequest("7x-ops-Flash", "cancel"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	select {
	case <-arrived:
	case <-ctx.Done():
		t.Fatal("CLI did not contact relay")
	}
	cancel()
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("upstream request not cancelled")
	}
}
