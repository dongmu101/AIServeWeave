package configui

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"AIServeWeave/service/aiServeWeaveAgent/agentconfig"
	"AIServeWeave/service/aiServeWeaveAgent/attachments"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestMetricsAddressFormDefaultsAndOverrides(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.yaml")
	if got := formValuesFromFile(path).MetricsAddr; got != "127.0.0.1:9092" {
		t.Fatalf("new configuration metrics address = %q", got)
	}
	disabled, custom := "", "127.0.0.1:9091"
	for _, tc := range []struct {
		addr *string
		want string
	}{{nil, "127.0.0.1:9092"}, {&disabled, ""}, {&custom, custom}} {
		form := formValuesFromConfig(&agentconfig.Config{MetricsAddr: tc.addr})
		if got := form.toConfig().MetricsAddr; got == nil || *got != tc.want {
			t.Fatalf("metrics address displayed as %q, want %q after save", form.MetricsAddr, tc.want)
		}
	}
}

func TestValidateLoopback(t *testing.T) {
	tests := []struct {
		name    string
		addr    string
		wantErr bool
	}{
		{name: "127.0.0.1 with port", addr: "127.0.0.1:8080", wantErr: false},
		{name: "IPv6 loopback", addr: "[::1]:8080", wantErr: false},
		{name: "localhost by name", addr: "localhost:8080", wantErr: false},
		{name: "bare port binds every interface", addr: ":8080", wantErr: true},
		{name: "a public IP is refused", addr: "0.0.0.0:8080", wantErr: true},
		{name: "an arbitrary hostname is refused", addr: "example.com:8080", wantErr: true},
		{name: "a routable IP is refused", addr: "10.0.0.5:8080", wantErr: true},
		{name: "missing port is a parse error", addr: "127.0.0.1", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateLoopback(tt.addr)
			if (err != nil) != tt.wantErr {
				t.Errorf("validateLoopback(%q) error = %v, wantErr %v", tt.addr, err, tt.wantErr)
			}
		})
	}
}

func TestServeRejectsNonLoopback(t *testing.T) {
	if err := Serve(t.Context(), discardLogger(), "0.0.0.0:0", filepath.Join(t.TempDir(), "agent.yaml"), Sources{}); err == nil {
		t.Fatal("Serve on a non-loopback address returned no error")
	}
}

func TestServeRejectsEmptyConfigPath(t *testing.T) {
	if err := Serve(t.Context(), discardLogger(), "127.0.0.1:0", "", Sources{}); err == nil {
		t.Fatal("Serve with an empty configPath returned no error")
	}
}

func TestServeLifecycle(t *testing.T) {
	tests := []struct {
		name            string
		cancelBeforeRun bool
	}{
		{name: "serves the page until canceled"},
		{name: "canceled before startup", cancelBeforeRun: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if tt.cancelBeforeRun {
				cancel()
			}
			logReader, logWriter := io.Pipe()
			defer logReader.Close()
			logger := slog.New(slog.NewJSONHandler(logWriter, nil))
			done := make(chan error, 1)
			configPath := filepath.Join(t.TempDir(), "agent.yaml")
			go func() {
				done <- Serve(ctx, logger, "127.0.0.1:0", configPath, Sources{})
				_ = logWriter.Close()
			}()
			var entry struct{ Addr string }
			line, err := bufio.NewReader(logReader).ReadBytes('\n')
			if err != nil {
				t.Fatalf("listening log read error = %v, want nil", err)
			}
			if err := json.Unmarshal(line, &entry); err != nil {
				t.Fatalf("listening log decode error = %v, want nil", err)
			}
			if !tt.cancelBeforeRun {
				client := &http.Client{Timeout: 5 * time.Second}
				defer client.CloseIdleConnections()
				res, err := client.Get("http://" + entry.Addr + "/")
				if err != nil {
					t.Fatalf("GET page error = %v, want nil", err)
				}
				_ = res.Body.Close()
				if res.StatusCode != http.StatusOK {
					t.Errorf("GET status = %d, want %d", res.StatusCode, http.StatusOK)
				}
				statusURL := "http://" + entry.Addr + "/status/gateway"
				status, err := client.Get(statusURL)
				if err != nil {
					t.Fatalf("GET Gateway status error = %v, want nil", err)
				}
				body, err := io.ReadAll(status.Body)
				_ = status.Body.Close()
				if err != nil || status.StatusCode != http.StatusOK || !strings.Contains(string(body), "仅配置模式") {
					t.Errorf("Gateway status/body/error = %d/%s/%v, want 200 containing setup mode and nil", status.StatusCode, body, err)
				}
				post, err := client.Post(statusURL, "application/x-www-form-urlencoded", strings.NewReader("endpoints=unexpected:8443"))
				if err != nil {
					t.Fatalf("POST Gateway status error = %v, want nil", err)
				}
				_ = post.Body.Close()
				if post.StatusCode != http.StatusMethodNotAllowed {
					t.Errorf("POST Gateway status = %d, want %d", post.StatusCode, http.StatusMethodNotAllowed)
				}
				if _, err := os.Stat(configPath); !os.IsNotExist(err) {
					t.Errorf("status requests created configuration, stat error = %v, want not exist", err)
				}
				cancel()
			}
			if err := <-done; err != nil {
				t.Fatalf("Serve after cancellation error = %v, want nil", err)
			}
			listener, err := net.Listen("tcp", entry.Addr)
			if err != nil {
				t.Fatalf("rebind after shutdown error = %v, want nil", err)
			}
			_ = listener.Close()
		})
	}
}

func TestServeOccupiedPort(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	var logs strings.Builder
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	err = Serve(t.Context(), logger, listener.Addr().String(), filepath.Join(t.TempDir(), "agent.yaml"), Sources{})
	if err == nil {
		t.Fatal("Serve error = nil, want occupied-port error")
	}
	if logs.Len() != 0 {
		t.Errorf("failed listener logs = %q, want empty", logs.String())
	}
}

func TestParseRuntimesDropsMalformedLines(t *testing.T) {
	got := parseRuntimes("ollama-local,ollama,http://127.0.0.1:11434\nmissing-fields,ollama\n\nvllm-local,vllm,http://127.0.0.1:8000")
	want := []agentconfig.RuntimeConfig{
		{ID: "ollama-local", Kind: "ollama", BaseURL: "http://127.0.0.1:11434"},
		{ID: "vllm-local", Kind: "vllm", BaseURL: "http://127.0.0.1:8000"},
	}
	if len(got) != len(want) {
		t.Fatalf("parseRuntimes() = %v, want %v", got, want)
	}
	for i := range want {
		if !reflect.DeepEqual(got[i], want[i]) {
			t.Errorf("parseRuntimes()[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestParseLabelsDropsMalformedLines(t *testing.T) {
	got := parseLabels("region=local\njustakey\ngpu=4090\n")
	if len(got) != 2 || got["region"] != "local" || got["gpu"] != "4090" {
		t.Errorf("parseLabels() = %v, want region=local,gpu=4090", got)
	}
}

// TestIndexHandlerSaveAndReload exercises the whole HTTP round trip a
// browser would drive: GET the empty form, POST a filled-in form, then GET
// again and check the saved values come back pre-filled — the same
// round-trip TestSaveLoadRoundTrip pins at the agentconfig layer, but here
// through the HTTP handler an operator actually uses.
//
// TestIndexHandlerSaveAndReload 走一遍浏览器会走的完整 HTTP 往返：GET 空表
// 单、POST 一份填好的表单、再 GET 一次检查保存的值被正确回显——与
// agentconfig 层的 TestSaveLoadRoundTrip 是同一种往返，只是这里走的是操作
// 者实际使用的 HTTP handler。
func TestIndexHandlerSaveAndReload(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "agent.yaml")
	attachmentConfig := attachments.Config{FFmpegPath: os.Args[0], WhisperModelPath: filepath.Join(t.TempDir(), "model.bin"), MaxVideoFrames: 12}
	if err := agentconfig.Save(configPath, &agentconfig.Config{Attachments: attachmentConfig}); err != nil {
		t.Fatal(err)
	}
	handler := newIndexHandler(discardLogger(), configPath, Sources{})

	getRec := httptest.NewRecorder()
	handler(getRec, httptest.NewRequest(http.MethodGet, "/", nil))
	if getRec.Code != http.StatusOK {
		t.Fatalf("initial GET status = %d, want 200", getRec.Code)
	}

	form := url.Values{
		"endpoints":        {"gw-1.example.com:8443, gw-2.example.com:8443"},
		"registry":         {"registry.example.com:9443"},
		"node_id":          {"node-a"},
		"labels":           {"region=local\ngpu=4090"},
		"runtimes":         {"ollama-local,ollama,http://127.0.0.1:11434\ncodex-local,codex,"},
		"allowed_runtimes": {"ollama-local,codex-local"},
		"auto_discover":    {"1"},
		"metrics_addr":     {"127.0.0.1:9091"},
		"log_level":        {"debug"},
	}
	postReq := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form.Encode()))
	postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postRec := httptest.NewRecorder()
	handler(postRec, postReq)
	if postRec.Code != http.StatusOK {
		t.Fatalf("POST status = %d, want 200, body: %s", postRec.Code, postRec.Body.String())
	}
	if !strings.Contains(postRec.Body.String(), "已保存") {
		t.Errorf("POST response does not confirm the save: %s", postRec.Body.String())
	}

	if _, err := os.Stat(configPath); err != nil {
		t.Fatalf("config file not written: %v", err)
	}
	saved, err := agentconfig.Load(configPath)
	if err != nil {
		t.Fatalf("Load after save: %v", err)
	}
	if saved.Gateway.NodeID != "node-a" {
		t.Errorf("saved NodeID = %q, want %q", saved.Gateway.NodeID, "node-a")
	}
	if saved.Attachments != attachmentConfig {
		t.Fatal("saving the setup page discarded local attachment settings")
	}
	if len(saved.Runtimes) != 2 || saved.Runtimes[0].ID != "ollama-local" || !reflect.DeepEqual(saved.Runtimes[1], agentconfig.RuntimeConfig{ID: "codex-local", Kind: "codex"}) {
		t.Errorf("saved Runtimes = %v, want ollama-local and local-only codex-local", saved.Runtimes)
	}
	if got := strings.Join(saved.Gateway.AllowedRuntimes, ","); got != "ollama-local,codex-local" {
		t.Errorf("saved allowed runtimes = %q, want ollama-local,codex-local", got)
	}

	reGetRec := httptest.NewRecorder()
	handler(reGetRec, httptest.NewRequest(http.MethodGet, "/", nil))
	if !strings.Contains(reGetRec.Body.String(), "node-a") {
		t.Errorf("reloaded form does not show the saved node_id: %s", reGetRec.Body.String())
	}
	if !strings.Contains(reGetRec.Body.String(), "codex-local,codex,") {
		t.Error("reloaded form omitted Codex runtime, want codex-local,codex,")
	}
}

func TestIndexHandlerRejectsOtherMethods(t *testing.T) {
	handler := newIndexHandler(discardLogger(), filepath.Join(t.TempDir(), "agent.yaml"), Sources{})
	rec := httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodDelete, "/", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("DELETE status = %d, want %d", rec.Code, http.StatusMethodNotAllowed)
	}
}

// TestParseCodexRuntime accepts a local CLI declaration with no HTTP address.
// TestParseCodexRuntime 接受不含 HTTP 地址的本地 CLI 声明。
func TestParseCodexRuntime(t *testing.T) {
	got := parseRuntimes("codex-local,codex,\nclaude-local,claude,\ninvalid-http,ollama,")
	want := []agentconfig.RuntimeConfig{{ID: "codex-local", Kind: "codex"}, {ID: "claude-local", Kind: "claude"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("runtimes=%+v, want %+v", got, want)
	}
}

// TestGeminiImageConfigRoundTrip keeps the image backend local and address-free when saved.
// TestGeminiImageConfigRoundTrip 确保保存生图后端时保留本地类型与空地址。
func TestGeminiImageConfigRoundTrip(t *testing.T) {
	cfg := (formValues{Runtimes: "gemini-local,gemini-cli,"}).toConfig()
	path := filepath.Join(t.TempDir(), "agent.yaml")
	if err := agentconfig.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	loaded, err := agentconfig.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	want := agentconfig.RuntimeConfig{ID: "gemini-local", Kind: "gemini-cli"}
	if len(loaded.Runtimes) != 1 || !reflect.DeepEqual(loaded.Runtimes[0], want) {
		t.Fatalf("saved runtimes=%+v, want %+v", loaded.Runtimes, want)
	}
	if got := formValuesFromConfig(loaded).Runtimes; got != "gemini-local,gemini-cli," {
		t.Fatalf("reloaded declaration=%q, want gemini-local,gemini-cli,", got)
	}
}

func TestClaudeCodeAgentSettingsRoundTrip(t *testing.T) {
	cfg := &agentconfig.Config{Runtimes: []agentconfig.RuntimeConfig{{ID: "local", Kind: "claude_code_agent", Models: "deepseek-flash", ModelAliases: map[string]string{"deepseek-flash": "7x-ops-Flash"}, AgentMaxTurns: 6, AgentImage: "custom:local", APIKeyFile: "secret.key"}}}
	next := parseRuntimes(formValuesFromConfig(cfg).Runtimes)
	keepFileOnlyRuntimeFields(next, cfg.Runtimes)
	if err := applyAPIKeys("", next, url.Values{}); err != nil {
		t.Fatal(err)
	}
	if len(next) != 1 || !reflect.DeepEqual(next[0], cfg.Runtimes[0]) {
		t.Errorf("lost settings: %+v", next)
	}
}

func TestInlineKeySettings(t *testing.T) {
	cfg := &agentconfig.Config{Runtimes: []agentconfig.RuntimeConfig{{ID: "local", Kind: "claude_code_agent", Models: "deepseek-flash", APIKey: "sk-ui-test"}}}
	form := formValuesFromConfig(cfg)
	if strings.Contains(form.Runtimes, "sk-ui-test") || !reflect.DeepEqual(form.KeyedRuntimes, []string{"local"}) {
		t.Fatal("expected saved key indicator only")
	}
	for _, action := range []string{"keep", "clear", "replace", "change-url"} {
		t.Run(action, func(t *testing.T) {
			next := parseRuntimes(form.Runtimes)
			values := url.Values{}
			switch action {
			case "change-url":
				next[0].BaseURL = "https://other.example"
			case "clear":
				values.Set(apiKeyClearField+"local", "1")
			case "replace":
				values.Set(apiKeyField+"local", "replacement")
			}
			keepFileOnlyRuntimeFields(next, cfg.Runtimes)
			if err := applyAPIKeys(filepath.Join(t.TempDir(), "agent.yaml"), next, values); err != nil {
				t.Fatal(err)
			}
			if action == "keep" {
				if next[0].APIKey != "sk-ui-test" {
					t.Fatal("inline key lost")
				}
			} else if next[0].APIKey != "" {
				t.Fatal("stale inline key retained")
			}
			if action == "replace" {
				if key, err := agentconfig.ReadAPIKeyFile(next[0].APIKeyFile); err != nil || key != "replacement" {
					t.Fatal("missing replacement")
				}
			}
		})
	}
}

func TestNativeClaudeSettings(t *testing.T) {
	for _, mode := range []string{"native", "docker", ""} {
		cfg := &agentconfig.Config{Runtimes: []agentconfig.RuntimeConfig{{ID: "deepseek-agent", Kind: "claude_code_agent", AgentMode: mode, Models: "deepseek-flash", ModelAliases: map[string]string{"deepseek-flash": "7x-ops-Flash"}}}}
		path := filepath.Join(t.TempDir(), "agent.yaml")
		next := formValuesFromConfig(cfg).toConfig()
		keepFileOnlyRuntimeFields(next.Runtimes, cfg.Runtimes)
		if err := agentconfig.Save(path, next); err != nil {
			t.Fatal(err)
		}
		reloaded, err := agentconfig.Load(path)
		if err != nil || !reflect.DeepEqual(reloaded.Runtimes, cfg.Runtimes) {
			t.Fatalf("lost mode %q or model aliases: %v", mode, err)
		}
	}
}
