package runtime

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"
)

func validConfig() Config {
	return Config{
		ID:      "r1",
		Kind:    KindVLLM,
		BaseURL: "http://127.0.0.1:8000",
	}
}

func TestNormalizeFillsZeroValueDefaults(t *testing.T) {
	got := validConfig().Normalize()

	cases := map[string]struct {
		got  time.Duration
		want time.Duration
	}{
		"ProbeTimeout":      {got.ProbeTimeout, defaultProbeTimeout},
		"RequestTimeout":    {got.RequestTimeout, defaultRequestTimeout},
		"StreamIdleTimeout": {got.StreamIdleTimeout, defaultStreamIdleTimeout},
		"HealthInterval":    {got.HealthInterval, defaultHealthInterval},
		"DiscoveryInterval": {got.DiscoveryInterval, defaultDiscoveryInterval},
	}
	for name, c := range cases {
		if c.got != c.want {
			t.Errorf("%s = %v, want default %v", name, c.got, c.want)
		}
	}
	if got.MaxConcurrent != defaultMaxConcurrent {
		t.Errorf("MaxConcurrent = %d, want default %d", got.MaxConcurrent, defaultMaxConcurrent)
	}
}

func TestClaudeSubscriptionIntervals(t *testing.T) {
	cfg := Config{Kind: KindClaude}.Normalize()
	if cfg.HealthInterval != time.Hour || cfg.DiscoveryInterval != time.Hour {
		t.Fatalf("Claude intervals = %v, %v", cfg.HealthInterval, cfg.DiscoveryInterval)
	}
	cfg.HealthInterval, cfg.DiscoveryInterval = 3*time.Minute, 4*time.Minute
	if got := cfg.Normalize(); got.HealthInterval != cfg.HealthInterval || got.DiscoveryInterval != cfg.DiscoveryInterval {
		t.Fatal("explicit intervals changed")
	}
	for _, kind := range []Kind{KindClaudeCodeAgent, KindCodex, KindAntigravity} {
		if got := (Config{Kind: kind}).Normalize(); got.HealthInterval != defaultHealthInterval || got.DiscoveryInterval != defaultDiscoveryInterval {
			t.Errorf("unexpected subscription defaults for %s", kind)
		}
	}
}

func TestNormalizeCLIAccountConcurrency(t *testing.T) {
	for _, kind := range []Kind{KindClaude, KindCodex, KindAntigravity, KindGrok} {
		want := 8
		if kind == KindGrok {
			want = 10
		}
		if got := (Config{Kind: kind}).Normalize().MaxConcurrent; got != want {
			t.Errorf("%s default concurrency = %d, want %d", kind, got, want)
		}
	}
}

func TestNormalizeLeavesNegativeValuesAsExplicitOptOut(t *testing.T) {
	cfg := validConfig()
	cfg.MaxConcurrent = -1
	cfg.ProbeTimeout = -1

	got := cfg.Normalize()
	if got.MaxConcurrent != -1 {
		t.Errorf("MaxConcurrent = %d, want -1 (explicit unlimited) preserved", got.MaxConcurrent)
	}
	if got.ProbeTimeout != -1 {
		t.Errorf("ProbeTimeout = %v, want -1 preserved", got.ProbeTimeout)
	}
}

// TestNormalizeCodexProbeTimeout allows cold startup while preserving overrides.
// TestNormalizeCodexProbeTimeout 为冷启动预留时间，同时保留显式设置。
func TestNormalizeCodexProbeTimeout(t *testing.T) {
	for _, tc := range []struct {
		name        string
		input, want time.Duration
	}{
		{"cold startup default", 0, 60 * time.Second},
		{"explicit timeout", time.Second, time.Second},
		{"explicit unlimited", -1, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := (Config{Kind: KindCodex, ProbeTimeout: tc.input}).Normalize().ProbeTimeout
			if got != tc.want {
				t.Fatalf("ProbeTimeout = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestNormalizeDoesNotMutateReceiver(t *testing.T) {
	cfg := validConfig()
	_ = cfg.Normalize()
	if cfg.MaxConcurrent != 0 {
		t.Fatalf("Normalize mutated the receiver: MaxConcurrent = %d", cfg.MaxConcurrent)
	}
}

func TestNormalizeStripsTrailingSlashFromBaseURL(t *testing.T) {
	cfg := validConfig()
	cfg.BaseURL = "http://127.0.0.1:8000/vendor/"

	got := cfg.Normalize().BaseURL
	if got != "http://127.0.0.1:8000/vendor" {
		t.Fatalf("BaseURL = %q, want trailing slash trimmed", got)
	}
}

func TestNormalizePreservesPathPrefixWithoutTrailingSlash(t *testing.T) {
	cfg := validConfig()
	cfg.BaseURL = "http://127.0.0.1:8000/vendor"

	got := cfg.Normalize().BaseURL
	if got != "http://127.0.0.1:8000/vendor" {
		t.Fatalf("BaseURL = %q, want prefix preserved unchanged", got)
	}
}

func TestValidateAcceptsAValidConfig(t *testing.T) {
	if err := validConfig().Normalize().Validate(); err != nil {
		t.Fatalf("Validate() = %v, want nil for a valid config", err)
	}
}

func TestValidateRejectsInvalidConfigs(t *testing.T) {
	cases := []struct {
		name   string
		modify func(*Config)
	}{
		{"empty id", func(c *Config) { c.ID = "" }},
		{"blank id", func(c *Config) { c.ID = "   " }},
		{"unknown kind", func(c *Config) { c.Kind = Kind("made-up") }},
		{"empty base_url", func(c *Config) { c.BaseURL = "" }},
		{"non-http scheme", func(c *Config) { c.BaseURL = "ftp://127.0.0.1" }},
		{"userinfo in base_url", func(c *Config) { c.BaseURL = "http://user:pass@127.0.0.1" }},
		{"query in base_url", func(c *Config) { c.BaseURL = "http://127.0.0.1?x=1" }},
		{"fragment in base_url", func(c *Config) { c.BaseURL = "http://127.0.0.1#frag" }},
		{"forbidden Host header", func(c *Config) { c.Headers = map[string]string{"Host": "evil"} }},
		{"forbidden Content-Length header", func(c *Config) { c.Headers = map[string]string{"Content-Length": "0"} }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validConfig()
			tc.modify(&cfg)
			err := cfg.Normalize().Validate()
			if err == nil {
				t.Fatalf("Validate() = nil, want an error for %s", tc.name)
			}
			var rtErr *RuntimeError
			if !errors.As(err, &rtErr) || rtErr.Code != ErrorInvalidConfig {
				t.Fatalf("Validate() error = %v, want Code %s", err, ErrorInvalidConfig)
			}
		})
	}
}

func TestValidateAggregatesAllProblems(t *testing.T) {
	cfg := Config{} // empty id, empty kind, empty base_url: three problems at once
	err := cfg.Validate()
	if err == nil {
		t.Fatal("Validate() = nil, want an aggregated error")
	}
	msg := err.Error()
	for _, want := range []string{"id", "kind", "base_url"} {
		if !strings.Contains(msg, want) {
			t.Errorf("aggregated error %q does not mention %q", msg, want)
		}
	}
}

func TestLogValueOmitsSecrets(t *testing.T) {
	cfg := validConfig()
	cfg.APIKey = "sk-super-secret"
	cfg.Headers = map[string]string{"X-Trace-Id": "trace-value-xyz"}
	cfg.TLS = TLSConfig{CAFile: "/etc/secret/ca.pem", ServerName: "internal.example"}

	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	logger.Info("config loaded", "config", cfg)

	out := buf.String()
	for _, secret := range []string{"sk-super-secret", "trace-value-xyz", "/etc/secret/ca.pem"} {
		if strings.Contains(out, secret) {
			t.Fatalf("LogValue leaked secret %q into log output: %s", secret, out)
		}
	}
	if !strings.Contains(out, cfg.ID) {
		t.Fatalf("LogValue omitted the non-secret ID field: %s", out)
	}
}

// TestCodexConfigIsLocalOnly rejects HTTP and credential configuration for Codex.
// TestCodexConfigIsLocalOnly 拒绝 Codex 的 HTTP 地址和凭据配置。
func TestCodexConfigIsLocalOnly(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Config)
		valid  bool
	}{
		{"local", func(*Config) {}, true},
		{"URL", func(c *Config) { c.BaseURL = "http://gateway" }, false},
		{"key", func(c *Config) { c.APIKey = "SECRET" }, false},
		{"headers", func(c *Config) { c.Headers = map[string]string{"Authorization": "SECRET"} }, false},
		{"TLS", func(c *Config) { c.TLS.CAFile = "private" }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Config{ID: "codex-local", Kind: KindCodex}
			tc.change(&cfg)
			err := cfg.Normalize().Validate()
			if (err == nil) != tc.valid {
				t.Fatalf("error=%v, want valid=%v", err, tc.valid)
			}
			if err != nil && strings.Contains(err.Error(), "SECRET") {
				t.Fatal("error contains secret, want fixed validation text")
			}
		})
	}
}

func TestClaudeCodeAgentValidation(t *testing.T) {
	cfg := Config{ID: "sandbox", Kind: KindClaudeCodeAgent, Models: []string{"deepseek-flash"}, APIKey: "key"}.Normalize()
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Config){
		"plaintext": func(c *Config) { c.BaseURL = "http://api.example.com" },
		"key":       func(c *Config) { c.APIKey = "" },
		"catalog":   func(c *Config) { c.Models = nil },
		"image":     func(c *Config) { c.AgentImage = "--privileged" },
		"turns":     func(c *Config) { c.AgentMaxTurns = 65 },
		"legacy":    func(c *Config) { c.Kind = KindClaude },
		"headers":   func(c *Config) { c.Headers = map[string]string{"X-Override": "host"} },
	} {
		bad := cfg
		change(&bad)
		if bad.Validate() == nil {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestClaudeAgentMode(t *testing.T) {
	cfg := Config{ID: "local", Kind: KindClaudeCodeAgent, Models: []string{"deepseek-flash"}, APIKey: "key"}
	if c := cfg.Normalize(); c.AgentMode != "docker" || c.AgentImage == "" || c.Validate() != nil {
		t.Fatal("lost Docker default")
	}
	cfg.AgentMode = "native"
	if c := cfg.Normalize(); c.AgentImage != "" || c.Validate() != nil {
		t.Fatal("native requires an image")
	}
	cfg.AgentMode = "automatic"
	if cfg.Normalize().Validate() == nil {
		t.Fatal("accepted unknown mode")
	}
}

func TestClaudeAgentModelsMultipleAliases(t *testing.T) {
	cfg := Config{Models: []string{"flash", "pro"}, ModelAliases: map[string][]string{"flash": {"Flash-B", "Flash-A"}}}
	ids, upstreams, err := cfg.ClaudeAgentModels()
	if err != nil || !slices.Equal(ids, []string{"Flash-B", "Flash-A", "pro-agent"}) {
		t.Fatalf("catalogue = %v, err = %v", ids, err)
	}
	if len(upstreams) != 3 || upstreams["Flash-B"] != "flash" || upstreams["Flash-A"] != "flash" || upstreams["pro-agent"] != "pro" {
		t.Fatalf("unexpected upstream mapping: %v", upstreams)
	}
}

func TestClaudeAgentAliasCatalogueLimit(t *testing.T) {
	names := make([]string, MaxCLIModels)
	for i := range names {
		names[i] = fmt.Sprintf("flash-%d", i)
	}
	cfg := Config{Models: []string{"flash"}, ModelAliases: map[string][]string{"flash": names}}
	if _, _, err := cfg.ClaudeAgentModels(); err != nil {
		t.Fatal(err)
	}
	cfg.Models = append(cfg.Models, "pro")
	if _, _, err := cfg.ClaudeAgentModels(); err == nil {
		t.Fatal("accepted more public IDs than the CLI can publish")
	}
}
