package agentconfig

import (
	"AIServeWeave/service/aiServeWeaveAgent/attachments"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestAttachmentConfigRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.yaml")
	want := attachments.Config{LibreOfficePath: os.Args[0], PDFInfoPath: os.Args[0], FFmpegPath: os.Args[0], WhisperPath: os.Args[0], WhisperModelPath: filepath.Join(t.TempDir(), "model.bin"), MaxConcurrent: 2, MaxVideoFrames: 12, MaxFileBytes: 1024, Timeout: "45s"}
	if err := Save(path, &Config{Attachments: want}); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Attachments != want {
		t.Fatalf("attachment settings lost: %+v", got.Attachments)
	}
}

func TestLoadParsesGatewayAndRuntimes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "agent.yaml")
	yaml := `
gateway:
  endpoints:
    - gw-1.example.com:8443
    - gw-2.example.com:8443
  registry: registry.example.com:9443
  node_id: node-a
  cert_file: /etc/aisw/cert.pem
  key_file: /etc/aisw/key.pem
  ca_file: /etc/aisw/ca.pem
  allowed_runtimes:
    - ollama-local
  labels:
    region: local
    gpu: "4090"
  max_gateways: 4
runtimes:
  - id: ollama-local
    kind: ollama
    base_url: http://127.0.0.1:11434
  - id: vllm-local
    kind: vllm
    base_url: http://127.0.0.1:8000
auto_discover: false
auto_discover_interval: 45s
metrics_addr: 127.0.0.1:9091
log_level: debug
`
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	// Older files may still contain the retired setting. A save must drop it.
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "allowed_runtimes") {
		t.Fatal("saved obsolete runtime filter")
	}
	wantEndpoints := []string{"gw-1.example.com:8443", "gw-2.example.com:8443"}
	if len(cfg.Gateway.Endpoints) != len(wantEndpoints) {
		t.Fatalf("Endpoints = %v, want %v", cfg.Gateway.Endpoints, wantEndpoints)
	}
	for i, want := range wantEndpoints {
		if cfg.Gateway.Endpoints[i] != want {
			t.Errorf("Endpoints[%d] = %q, want %q", i, cfg.Gateway.Endpoints[i], want)
		}
	}
	if cfg.Gateway.Registry != "registry.example.com:9443" {
		t.Errorf("Registry = %q, want %q", cfg.Gateway.Registry, "registry.example.com:9443")
	}
	if cfg.Gateway.NodeID != "node-a" {
		t.Errorf("NodeID = %q, want %q", cfg.Gateway.NodeID, "node-a")
	}
	if cfg.Gateway.MaxGateways != 4 {
		t.Errorf("MaxGateways = %d, want 4", cfg.Gateway.MaxGateways)
	}
	if cfg.Gateway.Labels["region"] != "local" || cfg.Gateway.Labels["gpu"] != "4090" {
		t.Errorf("Labels = %v, want region=local,gpu=4090", cfg.Gateway.Labels)
	}
	if len(cfg.Runtimes) != 2 {
		t.Fatalf("Runtimes = %v, want 2 entries", cfg.Runtimes)
	}
	if !reflect.DeepEqual(cfg.Runtimes[0], RuntimeConfig{ID: "ollama-local", Kind: "ollama", BaseURL: "http://127.0.0.1:11434"}) {
		t.Errorf("Runtimes[0] = %+v, want ollama-local/ollama", cfg.Runtimes[0])
	}
	if cfg.AutoDiscover == nil || *cfg.AutoDiscover != false {
		t.Errorf("AutoDiscover = %v, want pointer to false", cfg.AutoDiscover)
	}
	if cfg.AutoDiscoverInterval != "45s" {
		t.Errorf("AutoDiscoverInterval = %q, want %q", cfg.AutoDiscoverInterval, "45s")
	}
	if cfg.MetricsAddr == nil || *cfg.MetricsAddr != "127.0.0.1:9091" {
		t.Errorf("MetricsAddr = %v, want pointer to 127.0.0.1:9091", cfg.MetricsAddr)
	}
	if cfg.LogLevel != "debug" {
		t.Errorf("LogLevel = %q, want %q", cfg.LogLevel, "debug")
	}
}

func TestLoadMissingFile(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
		t.Fatal("Load of a missing file returned no error")
	}
}

func TestLoadMalformedYAML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.yaml")
	if err := os.WriteFile(path, []byte("gateway: [this is not a mapping"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("Load of malformed YAML returned no error")
	}
}

// TestSaveLoadRoundTrip pins that whatever configui's local setup page
// writes with Save can be read back byte-for-byte-equivalent with Load —
// the whole point of a single YAML contract shared by both directions.
//
// TestSaveLoadRoundTrip 钉住 configui 本地设置页面用 Save 写下的内容，能被
// Load 原样读回——这正是两个方向共用同一份 YAML 契约的全部意义。
func TestSaveLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "agent.yaml")

	autoDiscover := true
	metricsAddr := "127.0.0.1:9091"
	want := &Config{
		Gateway: GatewayConfig{
			Endpoints: []string{"gw-1.example.com:8443"},
			Registry:  "registry.example.com:9443",
			NodeID:    "node-a",
			Labels:    map[string]string{"region": "local"},
		},
		Runtimes: []RuntimeConfig{
			{ID: "ollama-local", Kind: "ollama", BaseURL: "http://127.0.0.1:11434"},
			{ID: "sandbox", Kind: "claude_code_agent", APIKey: "fixture", Models: "deepseek-flash", AgentImage: "custom:1", AgentMaxTurns: 5, RequestTimeout: "20m"},
		},
		AutoDiscover: &autoDiscover,
		MetricsAddr:  &metricsAddr,
		LogLevel:     "info",
	}

	if err := Save(path, want); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if len(got.Gateway.Endpoints) != 1 || got.Gateway.Endpoints[0] != "gw-1.example.com:8443" {
		t.Errorf("Endpoints = %v, want [gw-1.example.com:8443]", got.Gateway.Endpoints)
	}
	if got.Gateway.NodeID != want.Gateway.NodeID {
		t.Errorf("NodeID = %q, want %q", got.Gateway.NodeID, want.Gateway.NodeID)
	}
	if !reflect.DeepEqual(got.Runtimes, want.Runtimes) {
		t.Errorf("Runtimes = %v, want %v", got.Runtimes, want.Runtimes)
	}
	if got.AutoDiscover == nil || *got.AutoDiscover != true {
		t.Errorf("AutoDiscover = %v, want pointer to true", got.AutoDiscover)
	}
	if got.MetricsAddr == nil || *got.MetricsAddr != "127.0.0.1:9091" {
		t.Errorf("MetricsAddr = %v, want pointer to 127.0.0.1:9091", got.MetricsAddr)
	}
}

func TestRequestTimeout(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.yaml")
	for value, want := range map[string]time.Duration{
		"": 0, "90s": 90 * time.Second, "30m": MaxRequestTimeout,
		"30m1s": -1, "0s": -1, "-5m": -1, "20": -1, "soon": -1,
	} {
		if err := os.WriteFile(path, []byte("runtimes:\n  - id: ds\n    kind: claude_code_agent\n    request_timeout: \""+value+"\"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(path)
		if want < 0 {
			if err == nil || !strings.Contains(err.Error(), "request_timeout") {
				t.Errorf("%q: %v", value, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: %v", value, err)
		} else if got, err := cfg.Runtimes[0].RequestTimeoutDuration(); got != want || err != nil {
			t.Errorf("%q: %s %v", value, got, err)
		}
	}
}

func TestModelAliases(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.yaml")
	const prefix = "runtimes:\n  - id: ds\n    kind: claude_code_agent\n    models: [DeepSeek-Flash, pro]\n    model_aliases: "
	read := func(aliases string) (*Config, error) {
		if err := os.WriteFile(path, []byte(prefix+aliases+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		return Load(path)
	}
	cfg, err := read("\n      DeepSeek-Flash: 7x-ops-Flash")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg.Runtimes[0].ModelAliases["DeepSeek-Flash"], []string{"7x-ops-Flash"}) {
		t.Fatal("model spelling lost")
	}
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	again, err := Load(path)
	if err != nil || !reflect.DeepEqual(again.Runtimes, cfg.Runtimes) {
		t.Fatalf("round trip: %v", err)
	}
	cfg, err = read("\n      DeepSeek-Flash:\n        - claude-opus-5-5\n        - claude-sonnet-5-5\n      pro: Pro")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{"DeepSeek-Flash": {"claude-opus-5-5", "claude-sonnet-5-5"}, "pro": {"Pro"}}
	if !reflect.DeepEqual(cfg.Runtimes[0].ModelAliases, want) {
		t.Fatalf("mixed aliases: %v", cfg.Runtimes[0].ModelAliases)
	}
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	again, err = Load(path)
	if err != nil || !reflect.DeepEqual(again.Runtimes, cfg.Runtimes) {
		t.Fatalf("list round trip: %v", err)
	}
	for _, bad := range []string{
		"{pro: []}", "{pro: [a, a]}", "{pro: [a, 3]}", "{pro: [a, default]}",
		"{pro: [x,y], DeepSeek-Flash: y}", "{pro: 'x,y'}", "{missing: other}", "{pro: default}", "{pro: 'bad alias'}", "{pro: ''}", "{pro: 123}",
		"{pro: x, DeepSeek-Flash: x}", "{DeepSeek-Flash: pro-agent}", "[foo]",
	} {
		if _, err := read(bad); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestInlineKeyDiagnostics(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.yaml")
	const raw = "runtimes:\n  - id: test\n    kind: deepseek\n    api_key: 'sk-Demo: #123'\n"
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Runtimes[0].APIKey != "sk-Demo: #123" {
		t.Fatal("quoted key changed")
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(fmt.Sprintf("%+v %#v %s", cfg, cfg, data), "sk-Demo") {
		t.Fatal("key leaked in diagnostics")
	}
}

func TestSafeguardsRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.yaml")
	if err := Save(path, &Config{Runtimes: []RuntimeConfig{{ID: "api", Kind: "claude_code_agent", Models: "claude-opus-5-5", SupportsSafeguards: true}}}); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Runtimes) != 1 || !cfg.Runtimes[0].SupportsSafeguards {
		t.Fatal("lost supports_safeguards")
	}
}

func TestDeepSeekOptionsRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.yaml")
	if err := os.WriteFile(path, []byte("runtimes:\n  - id: ds\n    kind: claude_code_agent\n    models: [deepseek-flash]\n    deepseek:\n      thinking: disabled\n      tool_continuity: true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		cfg, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		options := cfg.Runtimes[0].DeepSeek
		if options.Thinking != "disabled" || !options.ToolContinuity {
			t.Fatalf("lost options: %+v", options)
		}
		if err := Save(path, cfg); err != nil {
			t.Fatal(err)
		}
	}
}
