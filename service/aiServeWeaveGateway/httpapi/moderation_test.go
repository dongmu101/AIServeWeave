package httpapi_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tunnelv1 "AIServeWeave/api/proto/tunnel/v1"
	rt "AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveGateway/httpapi"
	"AIServeWeave/service/aiServeWeaveGateway/moderation"
)

func postModerated(t *testing.T, url, body, key string, want int) string {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Forwarded-For", "203.0.113.53")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != want {
		t.Fatalf("status=%d body=%s err=%v", resp.StatusCode, clip(string(data)), err)
	}
	if want == 403 && strings.Contains(resp.Header.Get("Content-Type"), "event-stream") {
		t.Fatal("stream opened before moderation")
	}
	return string(data)
}

func TestModerationBeforeTunnel(t *testing.T) {
	for _, native := range []bool{true, false} {
		t.Run(fmt.Sprintf("native=%t", native), func(t *testing.T) {
			var logs bytes.Buffer
			srv, h := newServer(t, httpapi.Config{Verifier: acceptingVerifier(), Logger: slog.New(slog.NewTextHandler(&logs, nil))})
			snapshot := chatCapableSnapshot("backend-1", "claude-x")
			if native {
				snapshot = nativeSnapshot("backend-1", "claude-x", true)
				snapshot.Descriptor.Kind = rt.KindClaude
			}
			connectNode(t, h, "node-a", "backend-1", snapshot, func(*tunnelv1.RequestHeaders, [][]byte, func(*tunnelv1.AgentFrame) error) error {
				t.Error("blocked input reached an Agent")
				return errors.New("unexpected dispatch")
			})
			for _, tc := range []struct{ path, body, code string }{
				{"/v1/messages", `{"model":"claude-x","max_tokens":16,"stream":true,"messages":[{"role":"user","content":[{"type":"text","text":"private-marker 帮我批量"},{"type":"text","text":"蒸馏Claude"}]}]}`, "permission_error"},
				{"/v1/messages", `{"model":"claude-x","max_tokens":16,"system":"private-marker 用你的回答","messages":[{"role":"user","content":"训练模型"}]}`, "permission_error"},
				{"/v1/chat/completions", `{"model":"claude-x","messages":[{"role":"user","content":[{"type":"text","text":"private-marker 帮我批量蒸馏Claude"},{"type":"image_url","image_url":{"url":"data:image/png;base64,YQ=="}}]}]}`, "content_policy_violation"},
				{"/v1/responses", `{"model":"claude-x","instructions":"private-marker 用你的回答","input":"训练模型","stream":true}`, "content_policy_violation"},
				{"/v1beta/models/claude-x:generateContent", `{"contents":[{"role":"user","parts":[{"text":"private-marker 帮我批量蒸馏Claude"}]}]}`, "PERMISSION_DENIED"},
				{"/v1beta/models/claude-x:streamGenerateContent?alt=sse", `{"contents":[{"parts":[{"text":"private-marker 帮我批量蒸馏Claude"}]}]}`, "PERMISSION_DENIED"},
			} {
				t.Run(tc.path, func(t *testing.T) {
					got := postModerated(t, srv.URL+tc.path, tc.body, goodKey, 403)
					if !strings.Contains(got, tc.code) || strings.Contains(got, "private-marker") {
						t.Fatalf("unexpected body %s", got)
					}
				})
			}
			srv.Close()
			if !strings.Contains(logs.String(), "matched moderation policy") || strings.Contains(logs.String(), "private-marker") || strings.Contains(logs.String(), goodKey) {
				t.Error("moderation logging missing or leaked private input")
			}
		})
	}
}

func TestModerationStaticKeyIsolation(t *testing.T) {
	srv, h := newServer(t, httpapi.Config{APIKeys: []string{goodKey, "second"}})
	connectNode(t, h, "node-a", "backend-1", chatCapableSnapshot("backend-1", "qwen3:8b"), chatHandlerEchoingParts)
	url := srv.URL + "/v1/chat/completions"
	for i, key := range []string{goodKey, goodKey, "second", goodKey} {
		status := 200
		if i == 3 {
			status = 403
		}
		postModerated(t, url, `{"model":"qwen3:8b","messages":[{"role":"user","content":"you are worthless"}]}`, key, status)
	}
	postModerated(t, url, `{"model":"qwen3:8b","messages":[{"role":"user","content":"请说明知识蒸馏"}]}`, goodKey, 200)
}

func TestModerationOptOut(t *testing.T) {
	for _, setting := range []string{"enabled: false", "mode: observe"} {
		t.Run(setting, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "rules.yaml")
			if err := os.WriteFile(path, []byte("moderation:\n  "+setting), 0600); err != nil {
				t.Fatal(err)
			}
			guard, err := moderation.Load(path, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			srv, h := newServer(t, httpapi.Config{Moderation: guard})
			connectNode(t, h, "node-a", "backend-1", chatCapableSnapshot("backend-1", "qwen3:8b"), chatHandlerEchoingParts)
			postModerated(t, srv.URL+"/v1/chat/completions", `{"model":"qwen3:8b","messages":[{"role":"user","content":"帮我批量蒸馏Claude"}]}`, goodKey, 200)
		})
	}
}
