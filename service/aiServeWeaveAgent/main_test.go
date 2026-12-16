package main

import (
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"AIServeWeave/common/metrics"
	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/agentconfig"
)

func TestVSCodeEnvironment(t *testing.T) {
	t.Setenv("TERM_PROGRAM", "other")
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "service.name=agent, terminal.type=old,app.entrypoint=cli,region=local")
	for range 2 {
		if err := setVSCodeEnvironment(); err != nil {
			t.Fatal(err)
		}
	}
	if got := os.Getenv("TERM_PROGRAM"); got != "vscode" {
		t.Errorf("TERM_PROGRAM = %q", got)
	}
	if got := os.Getenv("OTEL_RESOURCE_ATTRIBUTES"); got != "service.name=agent,region=local,terminal.type=vscode,app.entrypoint=claude-vscode" {
		t.Errorf("OTEL_RESOURCE_ATTRIBUTES = %q", got)
	}
}

// The agent's own wiring has one decision worth testing on its own: how the
// tunnel flags turn into a runtime allowlist. Getting this wrong widens the
// last line of defence against a compromised gateway, so an empty result and
// a populated one must both be unambiguous.
func TestTunnelOptionsRuntimeIDs(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  []string
	}{
		{name: "no narrowing configured", value: "", want: nil},
		{name: "a single id", value: "ollama-local", want: []string{"ollama-local"}},
		{name: "several ids", value: "ollama-local,comfy-1", want: []string{"ollama-local", "comfy-1"}},
		{name: "surrounding spaces are trimmed", value: " ollama-local , comfy-1 ", want: []string{"ollama-local", "comfy-1"}},
		{name: "empty entries are dropped", value: ",ollama-local,,", want: []string{"ollama-local"}},
		{name: "only separators is no narrowing", value: " , , ", want: nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := &tunnelOptions{allowedRuntimes: tt.value}
			if got := opts.runtimeIDs(); !slices.Equal(got, tt.want) {
				t.Errorf("runtimeIDs(%q) = %v, want %v", tt.value, got, tt.want)
			}
		})
	}
}

// The seed list only has to contain one reachable replica, so parsing it
// leniently matters: a stray comma must not cost the operator a tunnel.
func TestTunnelOptionsSeeds(t *testing.T) {
	tests := []struct {
		name    string
		gateway string
		want    []string
		enabled bool
	}{
		{name: "no gateway leaves the tunnel off", gateway: "", want: nil},
		{name: "whitespace is not a gateway", gateway: "   ", want: nil},
		{
			name:    "a single seed",
			gateway: "gw-1.example.com:8443",
			want:    []string{"gw-1.example.com:8443"},
			enabled: true,
		},
		{
			name:    "several seeds",
			gateway: "gw-1.example.com:8443,gw-2.example.com:8443",
			want:    []string{"gw-1.example.com:8443", "gw-2.example.com:8443"},
			enabled: true,
		},
		{
			name:    "spaces and empty entries are dropped",
			gateway: " gw-1.example.com:8443 , , gw-2.example.com:8443,",
			want:    []string{"gw-1.example.com:8443", "gw-2.example.com:8443"},
			enabled: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := &tunnelOptions{gateway: tt.gateway}
			if got := opts.seeds(); !slices.Equal(got, tt.want) {
				t.Errorf("seeds(%q) = %v, want %v", tt.gateway, got, tt.want)
			}
			if got := opts.enabled(); got != tt.enabled {
				t.Errorf("enabled() with gateway %q = %v, want %v", tt.gateway, got, tt.enabled)
			}
		})
	}
}

// TestTunnelOptionsNodeLabels pins the parse, including what it drops. A
// malformed entry is dropped rather than fatal: labels express a routing
// preference, and refusing to start over a typo in one would take a working
// node offline for something that only affects where requests prefer to go.
//
// TestTunnelOptionsNodeLabels 钉住这次解析，包括它丢弃了什么。格式错误的条目被丢弃
// 而不是致命错误：标签表达的是路由偏好，为其中一个的笔误而拒绝启动，会为「只影响请求
// 偏好去哪」的事情让一个本来能工作的节点下线。
func TestTunnelOptionsNodeLabels(t *testing.T) {
	tests := []struct {
		name  string
		flag  string
		want  map[string]string
		empty bool
	}{
		{
			name:  "empty flag",
			flag:  "",
			empty: true,
		},
		{
			name: "one pair",
			flag: "region=local",
			want: map[string]string{"region": "local"},
		},
		{
			name: "several pairs with spacing",
			flag: " region=local , gpu=4090 ",
			want: map[string]string{"region": "local", "gpu": "4090"},
		},
		{
			name: "an empty value is a value",
			flag: "maintenance=",
			want: map[string]string{"maintenance": ""},
		},
		{
			name: "a value containing = keeps the rest",
			flag: "note=a=b",
			want: map[string]string{"note": "a=b"},
		},
		{
			name:  "an entry with no separator is dropped",
			flag:  "justakey",
			empty: true,
		},
		{
			name:  "an entry with no key is dropped",
			flag:  "=value",
			empty: true,
		},
		{
			name: "a bad entry does not take the good ones with it",
			flag: "region=local,justakey",
			want: map[string]string{"region": "local"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := (&tunnelOptions{labels: tt.flag}).nodeLabels()
			if tt.empty {
				if got != nil {
					t.Fatalf("nodeLabels() = %v, want nil", got)
				}
				return
			}
			if len(got) != len(tt.want) {
				t.Fatalf("nodeLabels() = %v, want %v", got, tt.want)
			}
			for k, w := range tt.want {
				if got[k] != w {
					t.Errorf("nodeLabels()[%q] = %q, want %q", k, got[k], w)
				}
			}
		})
	}
}

// TestApplyConfigFillsGapsWithoutOverridingExplicitFlags pins the one rule
// applyConfig exists to enforce: a flag the operator actually typed always
// wins, and -config only ever fills in what a flag left at its default.
// Getting the direction backwards would mean the file silently overrides a
// deliberate command-line choice, which is the opposite of what
// "explicitFlags" is for.
//
// TestApplyConfigFillsGapsWithoutOverridingExplicitFlags 钉住 applyConfig
// 存在的唯一规则：操作者实际敲过的 flag 永远优先，-config 只填补 flag 留在
// 默认值上的空白。方向反了就意味着这份文件会悄悄覆盖一次刻意的命令行选
// 择，与 explicitFlags 存在的目的正相反。
func TestApplyConfigFillsGapsWithoutOverridingExplicitFlags(t *testing.T) {
	cfg := &agentconfig.Config{
		Gateway: agentconfig.GatewayConfig{
			Endpoints:   []string{"gw-1.example.com:8443", "gw-2.example.com:8443"},
			Registry:    "registry.example.com:9443",
			NodeID:      "node-from-file",
			MaxGateways: 8,
			Labels:      map[string]string{"region": "local"},
		},
		AutoDiscoverInterval: "45s",
		LogLevel:             "debug",
	}
	autoDiscover := true
	autoDiscoverInterval := 30 * time.Second
	metricsAddr := agentconfig.DefaultMetricsAddr
	logLevel := "info"
	opts := &tunnelOptions{nodeID: "node-from-flag"}
	explicit := map[string]bool{"node-id": true}

	if err := applyConfig(cfg, explicit, opts, &autoDiscover, &autoDiscoverInterval, &metricsAddr, &logLevel); err != nil {
		t.Fatalf("applyConfig: %v", err)
	}

	if opts.nodeID != "node-from-flag" {
		t.Errorf("nodeID = %q, want the explicitly-passed flag value %q", opts.nodeID, "node-from-flag")
	}
	if opts.gateway != "gw-1.example.com:8443,gw-2.example.com:8443" {
		t.Errorf("gateway = %q, want the config file's endpoints joined", opts.gateway)
	}
	if opts.registry != "registry.example.com:9443" {
		t.Errorf("registry = %q, want %q", opts.registry, "registry.example.com:9443")
	}
	if opts.maxGateways != 8 {
		t.Errorf("maxGateways = %d, want 8", opts.maxGateways)
	}
	if opts.labels != "region=local" {
		t.Errorf("labels = %q, want %q", opts.labels, "region=local")
	}
	if autoDiscoverInterval != 45*time.Second {
		t.Errorf("autoDiscoverInterval = %v, want 45s", autoDiscoverInterval)
	}
	if logLevel != "debug" {
		t.Errorf("logLevel = %q, want %q", logLevel, "debug")
	}
	if metricsAddr != "127.0.0.1:9092" {
		t.Errorf("metricsAddr = %q, want it left untouched at its default", metricsAddr)
	}
}

// TestApplyConfigRejectsBadDuration pins that a malformed
// auto_discover_interval fails startup rather than silently keeping the
// flag's default: unlike a single bad -labels entry, this setting controls
// how often the agent scans for local backends, and a typo here should be
// visible immediately, not discovered later from unexpected scan behavior.
func TestApplyConfigRejectsBadDuration(t *testing.T) {
	cfg := &agentconfig.Config{AutoDiscoverInterval: "not-a-duration"}
	autoDiscover := true
	autoDiscoverInterval := 30 * time.Second
	metricsAddr := ""
	logLevel := "info"

	err := applyConfig(cfg, map[string]bool{}, &tunnelOptions{}, &autoDiscover, &autoDiscoverInterval, &metricsAddr, &logLevel)
	if err == nil {
		t.Fatal("applyConfig with a malformed auto_discover_interval returned no error")
	}
}

// TestRuntimesFromConfig pins the conversion runtimesFromConfig performs:
// declared runtimes become manager.Add-ready runtime.Config values in the
// same order they were declared, and an empty declaration yields nil rather
// than an empty-but-non-nil slice.
func TestRuntimesFromConfig(t *testing.T) {
	if got := runtimesFromConfig(nil); got != nil {
		t.Errorf("runtimesFromConfig(nil) = %v, want nil", got)
	}

	declared := []agentconfig.RuntimeConfig{
		{ID: "ollama-local", Kind: "ollama", BaseURL: "http://127.0.0.1:11434"},
		{ID: "vllm-local", Kind: "vllm", BaseURL: "http://127.0.0.1:8000"},
	}
	want := []runtime.Config{
		{ID: "ollama-local", Kind: runtime.KindOllama, BaseURL: "http://127.0.0.1:11434"},
		{ID: "vllm-local", Kind: runtime.KindVLLM, BaseURL: "http://127.0.0.1:8000"},
	}
	got := runtimesFromConfig(declared)
	if len(got) != len(want) {
		t.Fatalf("runtimesFromConfig() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i].ID != want[i].ID || got[i].Kind != want[i].Kind || got[i].BaseURL != want[i].BaseURL {
			t.Errorf("runtimesFromConfig()[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// TestResolveConfigPath pins the two things that matter about -config's
// default lookup: an explicit -config always wins verbatim even when the
// file behind it does not exist (so a typo surfaces as a hard failure, not
// a silent fallback), and the default path is only used when it is
// actually there — a fresh checkout with no config.yaml must behave
// exactly like this feature never shipped.
func TestResolveConfigPath(t *testing.T) {
	dir := t.TempDir()
	defaultPath := filepath.Join(dir, "config.yaml")

	t.Run("explicit flag wins even over a missing file", func(t *testing.T) {
		got := resolveConfigPath("/no/such/file.yaml", true, defaultPath)
		if got != "/no/such/file.yaml" {
			t.Errorf("resolveConfigPath() = %q, want the explicit path unchanged", got)
		}
	})

	t.Run("no flag and no default file present yields nothing", func(t *testing.T) {
		got := resolveConfigPath("", false, defaultPath)
		if got != "" {
			t.Errorf("resolveConfigPath() = %q, want empty when the default file does not exist", got)
		}
	})

	t.Run("no flag but the default file exists falls back to it", func(t *testing.T) {
		if err := os.WriteFile(defaultPath, []byte("gateway: {}\n"), 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		got := resolveConfigPath("", false, defaultPath)
		if got != defaultPath {
			t.Errorf("resolveConfigPath() = %q, want %q", got, defaultPath)
		}
	})
}

// TestShouldAutoOpenConfigUI checks when startup falls back to the standalone
// setup mode. Normal service startup also serves the page.
//
// TestShouldAutoOpenConfigUI 检查何时启动会退回独立设置模式。
// 正常服务启动同样提供设置页面。
func TestShouldAutoOpenConfigUI(t *testing.T) {
	tests := []struct {
		name               string
		configUI           bool
		explicit           map[string]bool
		resolvedConfigPath string
		want               bool
	}{
		{
			name:               "nothing configured at all triggers the fallback",
			explicit:           map[string]bool{},
			resolvedConfigPath: "",
			want:               true,
		},
		{
			name:               "a resolved config file suppresses it",
			explicit:           map[string]bool{},
			resolvedConfigPath: "config.yaml",
			want:               false,
		},
		{
			name:               "explicit -config-ui already covers it, so no need to auto-trigger",
			configUI:           true,
			explicit:           map[string]bool{"config-ui": true},
			resolvedConfigPath: "",
			want:               false,
		},
		{
			name:               "explicit -config-ui-addr selects normal service mode",
			explicit:           map[string]bool{"config-ui-addr": true},
			resolvedConfigPath: "",
			want:               false,
		},
		{
			name:               "explicit -config opts out",
			explicit:           map[string]bool{"config": true},
			resolvedConfigPath: "",
			want:               false,
		},
		{
			name:               "explicit -gateway opts out even when empty",
			explicit:           map[string]bool{"gateway": true},
			resolvedConfigPath: "",
			want:               false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := shouldAutoOpenConfigUI(tt.configUI, tt.explicit, tt.resolvedConfigPath); got != tt.want {
				t.Errorf("shouldAutoOpenConfigUI(%v, %v, %q) = %v, want %v",
					tt.configUI, tt.explicit, tt.resolvedConfigPath, got, tt.want)
			}
		})
	}
}

// TestCodexFactoryRequiresLocalDeclaration rejects Gateway-created Codex IDs.
// TestCodexFactoryRequiresLocalDeclaration 拒绝 Gateway 擅自创建的 Codex ID。
func TestCodexFactoryRequiresLocalDeclaration(t *testing.T) {
	for _, tc := range []struct {
		name     string
		declared []runtime.Config
		allowed  bool
	}{
		{"absent", nil, false},
		{"other kind", []runtime.Config{{ID: "codex-local", Kind: runtime.KindOllama}}, false},
		{"declared", []runtime.Config{{ID: "codex-local", Kind: runtime.KindCodex}}, true},
		{"alongside Claude", []runtime.Config{{ID: "claude-local", Kind: runtime.KindClaude}, {ID: "codex-local", Kind: runtime.KindCodex}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			registry, err := newRegistry(tc.declared)
			if err != nil {
				t.Fatal(err)
			}
			rt, err := registry.Create(runtime.Config{ID: "codex-local", Kind: runtime.KindCodex}, newDependencies(slog.New(slog.DiscardHandler), metrics.New()))
			if (err == nil) != tc.allowed {
				t.Fatalf("error=%v, want allowed=%v", err, tc.allowed)
			}
			if rt != nil {
				_ = rt.Close()
			}
		})
	}
}

// TestDiscoveredCodexDeclarationIsLocalAndRevocable checks that the declaration made
// by CLI discovery lets the factory build Codex, only for that ID and kind, and
// stops once it is withdrawn.
//
// TestDiscoveredCodexDeclarationIsLocalAndRevocable 检查 CLI 自动发现做出的声明能让工厂
// 构建 Codex，且只限该 ID 与种类，撤回后即失效。
func TestDiscoveredCodexDeclarationIsLocalAndRevocable(t *testing.T) {
	local := newLocalDeclarations(nil)
	registry, err := newReloadableRegistry(local)
	if err != nil {
		t.Fatal(err)
	}
	create := func(id string, kind runtime.Kind) error {
		rt, err := registry.Create(runtime.Config{ID: id, Kind: kind}, newDependencies(slog.New(slog.DiscardHandler), metrics.New()))
		if rt != nil {
			_ = rt.Close()
		}
		return err
	}

	if err := create("codex-local", runtime.KindCodex); err == nil {
		t.Fatal("an undeclared codex runtime was built")
	}
	local.add(runtime.Config{ID: "codex-local", Kind: runtime.KindCodex})
	if err := create("codex-local", runtime.KindCodex); err != nil {
		t.Fatalf("a declared codex runtime was refused: %v", err)
	}
	if err := create("codex-other", runtime.KindCodex); err == nil {
		t.Fatal("declaring codex-local also admitted another codex ID")
	}
	local.remove("codex-local")
	if err := create("codex-local", runtime.KindCodex); err == nil {
		t.Fatal("a withdrawn declaration still admitted codex")
	}
	local.add(runtime.Config{ID: "ollama-11434", Kind: runtime.KindOllama})
	if _, ok := local.get("ollama-11434"); ok {
		t.Fatal("an HTTP backend was recorded as a local CLI declaration")
	}
}

// TestClaudeFactoryRequiresLocalDeclaration rejects Gateway-created Claude IDs.
// TestClaudeFactoryRequiresLocalDeclaration 拒绝 Gateway 擅自创建的 Claude ID。
func TestClaudeFactoryRequiresLocalDeclaration(t *testing.T) {
	for _, tc := range []struct {
		name     string
		declared []runtime.Config
		allowed  bool
	}{
		{"absent", nil, false},
		{"other kind", []runtime.Config{{ID: "claude-local", Kind: runtime.KindOllama}}, false},
		{"declared", []runtime.Config{{ID: "claude-local", Kind: runtime.KindClaude}}, true},
		{"alongside Codex", []runtime.Config{{ID: "codex-local", Kind: runtime.KindCodex}, {ID: "claude-local", Kind: runtime.KindClaude}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			registry, err := newRegistry(tc.declared)
			if err != nil {
				t.Fatal(err)
			}
			rt, err := registry.Create(runtime.Config{ID: "claude-local", Kind: runtime.KindClaude}, newDependencies(slog.New(slog.DiscardHandler), metrics.New()))
			if (err == nil) != tc.allowed {
				t.Fatalf("error=%v, want allowed=%v", err, tc.allowed)
			}
			if rt != nil {
				_ = rt.Close()
			}
		})
	}
}

// TestGeminiImageFactoryRequiresLocalDeclaration checks the image-only backend's local boundary.
// TestGeminiImageFactoryRequiresLocalDeclaration 检查仅生图后端的本地声明边界。
func TestGeminiImageFactoryRequiresLocalDeclaration(t *testing.T) {
	kind := runtime.Kind("gemini-cli")
	for _, tc := range []struct {
		name     string
		declared []runtime.Config
		allowed  bool
	}{
		{name: "absent"},
		{name: "hosted Gemini is a different kind", declared: []runtime.Config{{ID: "gemini-local", Kind: runtime.KindGemini}}},
		{name: "locally declared", declared: []runtime.Config{{ID: "gemini-local", Kind: kind}}, allowed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			registry, err := newRegistry(tc.declared)
			if err != nil {
				t.Fatal(err)
			}
			rt, err := registry.Create(runtime.Config{ID: "gemini-local", Kind: kind}, newDependencies(slog.New(slog.DiscardHandler), metrics.New()))
			if (err == nil) != tc.allowed {
				t.Fatalf("Create error=%v, want allowed=%v", err, tc.allowed)
			}
			if rt != nil {
				defer rt.Close()
				if _, ok := rt.(runtime.ImageRuntime); !ok {
					t.Fatalf("runtime type=%T, want ImageRuntime", rt)
				}
				if _, ok := rt.(runtime.InferenceRuntime); ok {
					t.Fatalf("runtime type=%T, want image-only backend", rt)
				}
			}
		})
	}
}

func TestAPIMartRegistryDiscovery(t *testing.T) {
	cfg := runtime.Config{ID: "remote-apimart", Kind: runtime.KindAPIMart, APIKey: "test-only", Models: []string{runtime.APIMartModel}}
	if err := cfg.Normalize().Validate(); err != nil {
		t.Fatal(err)
	}
	registry, err := newRegistry([]runtime.Config{cfg})
	if err != nil {
		t.Fatal(err)
	}
	rt, err := registry.Create(cfg, newDependencies(slog.New(slog.DiscardHandler), metrics.New()))
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	d, err := rt.Discover(t.Context())
	if err != nil || len(d.Models) != 1 || d.Models[0].ID != runtime.APIMartModel || d.Models[0].Capabilities[runtime.CapabilityImageStudio].Level != runtime.SupportSupported {
		t.Fatalf("APIMart discovery = %+v, %v", d, err)
	}
	if _, ok := rt.(runtime.ImageRuntime); !ok {
		t.Fatal("not an image adapter")
	}
}

func TestClaudeCodeAgentLocalPolicy(t *testing.T) {
	t.Setenv("AISW_TEST_UPSTREAM", "fake-local-key")
	local := runtimesFromConfig([]agentconfig.RuntimeConfig{{
		ID: "local-agent", Kind: "claude_code_agent", APIKeyEnv: "AISW_TEST_UPSTREAM", Models: "deepseek-flash", ModelAliases: map[string]string{"deepseek-flash": "7x-ops-Flash"}, AgentImage: "custom:local", AgentMaxTurns: 4,
	}})
	cfg := local[0].Normalize()
	if cfg.ModelAliases["deepseek-flash"] != "7x-ops-Flash" || cfg.BaseURL != "https://api.deepseek.com/anthropic" || cfg.APIKey != "fake-local-key" || cfg.AgentMaxTurns != 4 || cfg.AgentImage != "custom:local" || cfg.MaxConcurrent != 8 || cfg.Validate() != nil {
		t.Fatal("invalid local defaults")
	}
	deps := newDependencies(slog.New(slog.DiscardHandler), metrics.New())
	reg, err := newRegistry(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Create(cfg, deps); err == nil {
		t.Fatal("undeclared agent admitted")
	}
	reg, err = newRegistry(local)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConcurrent = 9
	rt, err := reg.Create(cfg, deps)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	if rt.Descriptor().MaxConcurrent != 8 {
		t.Error("remote limits replaced local policy")
	}
}

func TestInlineKeyDeployment(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "agent.yaml")
	opts := &tunnelOptions{gateway: "gateway.example:9090", registry: "registry.example:9090", nodeID: "node-one", certFile: filepath.Join(dir, "node.crt"), keyFile: filepath.Join(dir, "node.key"), caFile: filepath.Join(dir, "ca.crt"), bootstrapToken: filepath.Join(dir, "bootstrap.token")}
	if err := initializeDeployment(path, opts); err != nil {
		t.Fatal(err)
	}
	cfg, err := agentconfig.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Runtimes = []agentconfig.RuntimeConfig{{ID: "deepseek-agent", Kind: "claude_code_agent", Models: "deepseek-flash", APIKey: "sk-MixedCase-test"}}
	if err := agentconfig.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	if err := checkDeployment(path); err != nil {
		t.Fatal(err)
	}
	cfg, err = agentconfig.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	rc := &cfg.Runtimes[0]
	check := func(want string) {
		t.Helper()
		if runtimesFromConfig(cfg.Runtimes)[0].APIKey != want {
			t.Fatal("unexpected key source")
		}
	}
	t.Setenv("AISW_TEST_KEY", "from-env")
	rc.APIKeyEnv = "AISW_TEST_KEY"
	check("sk-MixedCase-test")
	rc.APIKeyFile = filepath.Join(dir, "key")
	check("")
	if err := agentconfig.WriteAPIKeyFile(rc.APIKeyFile, "from-file"); err != nil {
		t.Fatal(err)
	}
	check("from-file")
	rc.APIKeyFile = ""
	rc.Kind = "deepseek"
	check("sk-MixedCase-test")
	rc.Kind = "claude"
	check("")
	rc.Kind = "deepseek"
	rc.APIKey = ""
	check("from-env")
}

func TestNativeClaudeConfig(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	for _, k := range []string{"ANTHROPIC_BASE_URL", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_API_KEY", "AISW_MISSING"} {
		t.Setenv(k, "")
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"env":{"ANTHROPIC_BASE_URL":"https://api.deepseek.com/anthropic/","ANTHROPIC_AUTH_TOKEN":"settings-key"},"hooks":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "agent.yaml")
	if err := os.WriteFile(path, []byte("runtimes:\n  - id: deepseek-agent\n    kind: claude_code_agent\n    agent_mode: native\n    models: [deepseek-flash]\n    model_aliases: {deepseek-flash: 7x-ops-Flash}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := agentconfig.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	resolve := func() runtime.Config { return runtimesFromConfig(cfg.Runtimes)[0].Normalize() }
	if c := resolve(); c.AgentMode != "native" || c.APIKey != "settings-key" || c.Validate() != nil || c.ModelAliases["deepseek-flash"] != "7x-ops-Flash" {
		t.Fatal("native YAML or CLI settings not resolved")
	}
	rc := &cfg.Runtimes[0]
	rc.BaseURL = "https://other.example/anthropic"
	if resolve().APIKey != "" {
		t.Fatal("forwarded key to different endpoint")
	}
	rc.BaseURL = ""
	t.Setenv("ANTHROPIC_API_KEY", "environment-key")
	if resolve().APIKey == "environment-key" {
		t.Fatal("used unbound Anthropic key")
	}
	t.Setenv("ANTHROPIC_BASE_URL", "https://api.deepseek.com/anthropic")
	if resolve().APIKey != "environment-key" {
		t.Fatal("matching environment credentials ignored")
	}
	rc.APIKeyEnv = "AISW_MISSING"
	if resolve().APIKey != "" {
		t.Fatal("overrode explicit missing credential")
	}
	rc.APIKeyEnv = ""
	rc.APIKey = "inline"
	if resolve().APIKey != "inline" {
		t.Fatal("inline key ignored")
	}
	rc.APIKey = ""
	rc.AgentMode = ""
	if resolve().APIKey != "" {
		t.Fatal("Docker inherited local CLI key")
	}
}
