//go:build darwin || linux

package e2e

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"

	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/cliagent"
	"AIServeWeave/service/aiServeWeaveGateway/httpapi"
	"AIServeWeave/service/aiServeWeaveGateway/scheduler"
)

// TestLiveClaudeCodeAgentThroughTunnel uses an isolated fixture Gateway, mTLS
// Agent and Docker image. Only the sample workspace is exposed to the model.
func TestLiveClaudeCodeAgentThroughTunnel(t *testing.T) {
	if os.Getenv("AISW_DEEPSEEK_LIVE") != "1" {
		t.Skip("requires Docker image and paid DeepSeek API access")
	}
	key := os.Getenv("AISW_DEEPSEEK_KEY")
	if key == "" {
		t.Log("Waiting for test key on stdin")
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		key = strings.TrimSpace(line)
	}
	if key == "" {
		t.Fatal("missing test key")
	}
	observer := &agentObserver{t: t}
	f := newFleetWithBackend(t, 1, runtime.KindClaudeCodeAgent, func(cfg runtime.Config, deps runtime.Dependencies) (runtime.Runtime, error) {
		cfg.APIKey = key
		cfg.AgentMaxTurns = 5
		deps.HTTPClient = &http.Client{Transport: observer}
		return cliagent.New(cfg, deps)
	})
	f.awaitReady(f.replicas...)
	api := httpapi.New(scheduler.New(f.replicas[0].server, scheduler.Config{}), httpapi.Config{APIKeys: []string{"fixture"}})
	defer api.Close()
	s := httptest.NewServer(api)
	defer s.Close()
	const model = "deepseek-flash-agent"
	b, _ := json.Marshal(map[string]any{"model": model, "messages": []claudeChatMessage{{Role: "user", Content: "Use Bash exactly once to execute node -p \"require('node:crypto').randomUUID()\" in this disposable project. Reply only with the UUID printed by that command."}}})
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, s.URL+"/v1/chat/completions", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer fixture")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal("gateway transport failed")
	}
	defer resp.Body.Close()
	var result struct {
		Model   string
		Choices []struct{ Message claudeChatMessage }
		Usage   struct {
			Total int `json:"total_tokens"`
		}
	}
	if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&result) != nil || result.Model != model || len(result.Choices) != 1 {
		t.Fatalf("Gateway status %d or invalid response", resp.StatusCode)
	}
	observer.mu.Lock()
	defer observer.mu.Unlock()
	if observer.uuid == "" || !strings.Contains(result.Choices[0].Message.Content, observer.uuid) || result.Usage.Total == 0 {
		t.Fatal("missing evidence of local tool execution or usage")
	}
	t.Logf("verified Bash-generated UUID via Gateway, upstream requests=%d, total tokens=%d", observer.calls, result.Usage.Total)
}

type agentObserver struct {
	t     *testing.T
	mu    sync.Mutex
	uuid  string
	calls int
}

func (o *agentObserver) RoundTrip(req *http.Request) (*http.Response, error) {
	b, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	req.Body = io.NopCloser(bytes.NewReader(b))
	var data struct {
		Messages []struct{ Content json.RawMessage }
	}
	_ = json.Unmarshal(b, &data)
	o.mu.Lock()
	o.calls++
	for _, m := range data.Messages {
		var blocks []struct {
			Type    string
			Content json.RawMessage
		}
		_ = json.Unmarshal(m.Content, &blocks)
		for _, block := range blocks {
			if block.Type == "tool_result" {
				if id := regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[0-9a-f]{4}-[0-9a-f]{12}`).Find(block.Content); id != nil {
					o.uuid = string(id)
				}
			}
		}
	}
	o.mu.Unlock()
	resp, err := http.DefaultTransport.RoundTrip(req)
	if resp != nil {
		o.t.Logf("DeepSeek status %d", resp.StatusCode)
	} else {
		o.t.Log("DeepSeek transport failed")
	}
	return resp, err
}
