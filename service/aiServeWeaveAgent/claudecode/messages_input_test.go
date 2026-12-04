package claudecode

import (
	"bytes"
	"compress/gzip"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"AIServeWeave/common/runtime"
)

func TestNativeSettingsSizeBoundary(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		inline     bool
	}{
		{"small", strings.Repeat("x", 128<<10), true},
		{"large history", strings.Repeat("x", 2<<20), false},
		{"escaped tool output", strings.Repeat("\"\\", 300<<10), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			extra := map[string]any{"stream": true, "model": "fixture", "messages": []any{map[string]string{"role": "user", "content": tc.text}}, "betas": []string{"feature-a"}}
			settings, request, err := nativeInputSettings(extra)
			if err != nil || len(settings) > maxCLISettingsBytes || request == nil {
				t.Fatalf("settings/request/error = %d/%t/%v", len(settings), request != nil, err)
			}
			var parsed struct{ Env map[string]string }
			if json.Unmarshal(settings, &parsed) != nil {
				t.Fatal("invalid settings JSON")
			}
			var body map[string]json.RawMessage
			if json.Unmarshal([]byte(parsed.Env["CLAUDE_CODE_EXTRA_BODY"]), &body) != nil || canonical(body["betas"]) != canonical(extra["betas"]) {
				t.Fatal("lost protocol selectors")
			}
			if history, present := body["messages"]; present != tc.inline || present && canonical(history) != canonical(extra["messages"]) {
				t.Fatal("unexpected history in CLI settings")
			}
			var relay map[string]json.RawMessage
			if json.Unmarshal(request, &relay) != nil {
				t.Fatal("invalid relay document")
			}
			if _, exists := relay["betas"]; exists {
				t.Fatal("SDK header selector entered API JSON")
			}
			if canonical(relay["messages"]) != canonical(extra["messages"]) {
				t.Fatal("native history changed")
			}
		})
	}
}

func TestNativeProxyForwarding(t *testing.T) {
	for _, kind := range []string{"small", "stream", "gzip", "gzip-case", "side-call"} {
		t.Run(kind, func(t *testing.T) {
			type received struct {
				body   []byte
				header http.Header
			}
			seen := make(chan received, 1)
			env := nativeFixtureEnvironment(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(io.LimitReader(r.Body, maxRequestBytes))
				seen <- received{body, r.Header.Clone()}
				_, _ = io.WriteString(w, `{"ok":true}`)
			}))
			history := "caller history"
			if kind != "small" {
				history = strings.Repeat("history", 400<<10)
			}
			cache5m := json.RawMessage(`{"type":"ephemeral","ttl":"5m"}`)
			cache1h := json.RawMessage(`{"type":"ephemeral","ttl":"1h"}`)
			original := map[string]any{
				"model": "fixture", "stream": true,
				"tools":  []map[string]any{{"name": "caller_tool", "input_schema": map[string]string{"type": "object"}, "cache_control": cache1h}},
				"system": []map[string]any{{"type": "text", "text": "caller system", "cache_control": cache5m}},
				"messages": []map[string]any{{"role": "user", "content": []map[string]any{
					{"type": "text", "text": history, "cache_control": cache5m},
				}}},
				"safeguards": json.RawMessage(`[{"type":"dangerous_tool_use","classifier_context":{"origin":"caller"}}]`),
			}
			if kind == "gzip" {
				original["cache_control"] = cache5m
			}
			_, payload, err := nativeInputSettings(original)
			if err != nil || payload == nil {
				t.Fatal("expected a native request")
			}
			proxy, err := startUpstreamProxy(&upstreamCapture{}, env, nil, payload)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(proxy.close)
			roots := x509.NewCertPool()
			roots.AppendCertsFromPEM(proxy.caPEM)
			endpoint, _ := url.Parse(proxy.proxyURL)
			transport := &http.Transport{Proxy: http.ProxyURL(endpoint), TLSClientConfig: &tls.Config{RootCAs: roots}}
			t.Cleanup(transport.CloseIdleConnections)
			seed := map[string]any{
				"stream": kind != "side-call",
				"tools":  []map[string]any{{"name": "cli_tool", "input_schema": map[string]string{"type": "object"}}},
				"messages": []map[string]any{{"role": "user", "content": []map[string]any{
					{"type": "text", "text": "CLI seed", "cache_control": cache1h},
				}}},
				"cache_control":      cache1h,
				"safeguards":         json.RawMessage(`[{"type":"dangerous_tool_use","classifier_context":{"origin":"cli"}}]`),
				"metadata":           map[string]bool{"generated": true},
				"context_management": json.RawMessage(`{"edits":[{"type":"clear_thinking_20251015","keep":"all"}]}`),
			}
			data, _ := json.Marshal(seed)
			if strings.HasPrefix(kind, "gzip") {
				var compressed bytes.Buffer
				writer := gzip.NewWriter(&compressed)
				_, _ = writer.Write(data)
				_ = writer.Close()
				data = compressed.Bytes()
			}
			req, _ := http.NewRequestWithContext(t.Context(), "POST", "https://"+upstreamAPIHost+"/v1/messages", bytes.NewReader(data))
			req.Header.Set("Authorization", "Bearer fixture-only")
			req.Header.Set("Anthropic-Beta", "feature-a")
			if strings.HasPrefix(kind, "gzip") {
				req.Header.Set("Content-Encoding", "gzip")
				if kind == "gzip-case" {
					req.Header.Set("Content-Encoding", "GZip")
				}
			}
			response, err := (&http.Client{Transport: transport}).Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = io.Copy(io.Discard, response.Body)
			_ = response.Body.Close()
			if response.StatusCode != 200 {
				t.Fatalf("relay returned %d", response.StatusCode)
			}
			actual := <-seen
			var body map[string]json.RawMessage
			_ = json.Unmarshal(actual.body, &body)
			want := original
			if kind == "side-call" {
				want = seed
			}
			for key, value := range want {
				if canonical(body[key]) != canonical(value) {
					t.Errorf("changed field %s", key)
				}
			}
			if _, present := body["cache_control"]; kind != "side-call" && kind != "gzip" && present {
				t.Error("CLI automatic cache control leaked into the caller's request")
			}
			if _, ok := body["context_management"]; kind != "side-call" && ok {
				t.Fatal("CLI context edits leaked into the caller's request")
			}
			if canonical(body["metadata"]) != canonical(seed["metadata"]) || actual.header.Get("Authorization") != req.Header.Get("Authorization") || actual.header.Get("Anthropic-Beta") != "feature-a" || actual.header.Get("Content-Encoding") != "" {
				t.Fatal("relay changed authentication/selectors/metadata or retained stale compression")
			}
		})
	}
}

func TestLocalCLIFailureIsBackendFailure(t *testing.T) {
	r := &Runtime{cfg: runtime.Config{ID: "fixture"}, logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	for _, cause := range []error{errMissingResult, errCLIExit, errCLIProtocol, errCLIResult, errUnsafeTools, errCLIStart, errProbeSetup} {
		var failure *runtime.RuntimeError
		if !errors.As(r.roundError(cause), &failure) || failure.Code != runtime.ErrorUpstream || failure.RuntimeID != "fixture" {
			t.Fatalf("local CLI failure incorrectly reported as client error: %+v", failure)
		}
	}
}
