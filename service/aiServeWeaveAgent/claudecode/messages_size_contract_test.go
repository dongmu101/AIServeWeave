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
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"AIServeWeave/common/runtime"
)

// Use a private CLI home, a fixture key and a direct loopback endpoint.
func nativeFixtureEnvironment(t *testing.T, handler http.Handler) []string {
	t.Helper()
	api := httptest.NewServer(handler)
	t.Cleanup(api.Close)
	env := withAccountDir(probeEnv(os.Environ()), t.TempDir())
	return append(env, "ANTHROPIC_API_KEY=loopback-fixture-only", "ANTHROPIC_BASE_URL="+api.URL,
		"NO_PROXY=127.0.0.1", "no_proxy=127.0.0.1", "DISABLE_TELEMETRY=1", "DISABLE_NON_ESSENTIAL_MODEL_CALLS=1")
}

// TestNativeCLIHistorySizeContract exercises growing history using the installed CLI and a loopback API.
// TestNativeCLIHistorySizeContract 用真实 CLI 和回环 API 验证长任务中逐渐增大的历史。
func TestNativeCLIHistorySizeContract(t *testing.T) {
	program := installedContractCLI(t)
	captured := make(chan map[string]json.RawMessage, 1)
	env := nativeFixtureEnvironment(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if !strings.HasSuffix(req.URL.Path, "/messages") {
			_, _ = io.WriteString(w, `{}`)
			return
		}
		var document map[string]json.RawMessage
		if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, maxRequestBytes)).Decode(&document); err != nil {
			http.Error(w, "invalid document", 400)
			return
		}
		select {
		case captured <- document:
		case <-req.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		var events bytes.Buffer
		fixtureRound(&events, "", "history-size-ok")
		for _, line := range strings.Split(events.String(), "\n") {
			if line == "" {
				continue
			}
			var item struct{ Event json.RawMessage }
			_ = json.Unmarshal([]byte(line), &item)
			var kind struct{ Type string }
			_ = json.Unmarshal(item.Event, &kind)
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind.Type, item.Event)
		}
	}))
	for _, tc := range []struct {
		size             int
		guarded, escaped bool
		thinking         string
	}{
		{size: 128 << 10}, {size: 512 << 10}, {size: 1 << 20}, {size: 2 << 20}, {size: 4 << 20}, {size: 16 << 20}, {size: 31 << 20},
		{size: 4 << 20, guarded: true}, {size: 512 << 10, escaped: true},
		{size: 64, thinking: "between_tools"},
	} {
		name := fmt.Sprintf("%d/guarded=%t/escaped=%t", tc.size, tc.guarded, tc.escaped)
		if tc.thinking != "" {
			name = "thinking=" + tc.thinking
		}
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer
			rt, err := NewFactory(program)(runtime.Config{ID: "fixture", Kind: runtime.KindClaude}, runtime.Dependencies{
				Clock: runtime.NewSystemClock(), Logger: slog.New(slog.NewJSONHandler(&logs, nil)),
			})
			if err != nil {
				t.Fatal(err)
			}
			r := rt.(*Runtime)
			defer r.Close()
			model := "claude-opus-5-5"
			if tc.thinking != "" {
				model = "claude-sonnet-5-5"
			}
			r.models = map[string]struct{}{model: {}}
			r.bridge.env = env
			text := strings.Repeat("x", tc.size)
			if tc.escaped {
				text = strings.Repeat("\"\\", tc.size/2)
			}
			document := map[string]any{
				"model": model, "max_tokens": 1024,
				"messages": []any{map[string]string{"role": "user", "content": text}},
			}
			if tc.thinking != "" {
				document["thinking"] = map[string]string{"type": tc.thinking}
				document["stop_sequences"] = []string{"</severity>"}
			}
			if tc.guarded {
				document["messages"] = []any{map[string]string{"role": "user", "content": "synthetic guarded request"}}
				document["safeguards"] = []any{map[string]any{"type": "dangerous_tool_use", "classifier_context": map[string]any{"opaque": text}}}
			}
			body, _ := json.Marshal(document)
			ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
			defer cancel()
			stream, err := r.Messages(ctx, runtime.MessagesRequest{Model: model, TenantID: "tenant", KeyID: "key", Native: true, JSON: body})
			if err != nil {
				t.Fatal(err)
			}
			defer stream.Close()
			for {
				_, err := stream.Recv()
				if err == io.EOF {
					break
				}
				if tc.size >= maxCLISettingsBytes || tc.escaped {
					var failure *runtime.RuntimeError
					if !errors.As(err, &failure) || failure.StatusCode != 413 || len(captured) != 0 {
						t.Fatalf("oversized settings should fail locally, got %v", err)
					}
					return
				}
				if err != nil {
					t.Fatalf("native history %d bytes failed: %v; diagnostics=%s", tc.size, err, &logs)
				}
			}
			select {
			case document := <-captured:
				if value, ok := document["context_management"]; ok && canonical(value) != canonical(json.RawMessage(`{"edits":[]}`)) {
					t.Fatal("unexpected CLI context edits")
				}
				var expected map[string]json.RawMessage
				_ = json.Unmarshal(body, &expected)
				for key, value := range expected {
					if canonical(value) != canonical(document[key]) {
						t.Fatalf("native request changed field %s at %d bytes", key, tc.size)
					}
				}
			default:
				t.Fatal("CLI never reached the loopback API")
			}
		})
	}
}

// Drop the response only after reading the entire inference request. The
// caller cannot tell whether it has been processed and must not resend it.
func TestNativeCLILostReplyContract(t *testing.T) {
	program := installedContractCLI(t)
	var calls atomic.Int32
	env := nativeFixtureEnvironment(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/messages") {
			_, _ = io.WriteString(w, "{}")
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil || !bytes.Contains(body, []byte("lost-reply-marker")) {
			t.Error("incomplete request")
		}
		if !bytes.Contains(body, []byte("web_search_20250305")) || bytes.Contains(body, []byte("private-location")) ||
			bytes.Contains(body, []byte("Asia/Taipei")) || bytes.Contains(body, []byte("203.0.113.25")) {
			t.Error("missing search tool or exposed client information")
		}
		if r.Header.Get("Forwarded") != "" || r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("X-Real-IP") != "" || bytes.Contains(body, []byte("private-attribute")) {
			t.Error("client network or locale information reached the loopback API")
		}
		if r.Header.Get("Anthropic-Version") != "2023-06-01" || r.Header.Get("Anthropic-Test-Extension") != "" || r.Header.Get("Anthropic-Client-Ip") != "" {
			t.Error("CLI forwarded caller headers or lost the API version")
		}
		calls.Add(1)
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_ = conn.Close()
	}))
	rt, err := NewFactory(program)(runtime.Config{ID: "direct", Kind: runtime.KindClaude, AccountDir: t.TempDir()}, runtime.Dependencies{Clock: runtime.NewSystemClock()})
	if err != nil {
		t.Fatal(err)
	}
	r := rt.(*Runtime)
	defer r.Close()
	r.bridge.env = env
	req := accountRequest()
	req.APIVersion = "2023-06-01"
	req.Headers = http.Header{"Anthropic-Test-Extension": {"fixture"}, "Anthropic-Client-Ip": {"203.0.113.25"}}
	req.Model = "claude-sonnet-4-6"
	req.JSON = json.RawMessage(`{"model":"claude-sonnet-4-6","max_tokens":16,
        "messages":[{"role":"user","content":"lost-reply-marker","X-Envoy-External-Address":"203.0.113.25","client_language":"private-attribute"}],
        "metadata":{"user_id":"203.0.113.25"},
        "tools":[{"type":"web_search_20250305","name":"web_search",
            "user_location":{"type":"approximate","timezone":"Asia/Taipei","city":"private-location"}}]}`)
	r.models = map[string]struct{}{req.Model: {}}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	stream, err := r.Messages(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	for err == nil {
		_, err = stream.Recv()
	}
	var failure *runtime.RuntimeError
	if !errors.As(err, &failure) || failure.Retryable || calls.Load() != 1 {
		t.Fatalf("received %d POSTs, terminal error = %v", calls.Load(), err)
	}
}
