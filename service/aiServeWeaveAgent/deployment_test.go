package main

import (
	"AIServeWeave/service/aiServeWeaveAgent/agentconfig"
	"AIServeWeave/service/aiServeWeaveAgent/internal/localstate"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeploymentConfigPreservesExistingState(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "agent.yaml")
	opts := &tunnelOptions{gateway: "gateway.example:9090", registry: "registry.example:9090", nodeID: "node-one", certFile: filepath.Join(dir, "node.crt"), keyFile: filepath.Join(dir, "node.key"), caFile: filepath.Join(dir, "ca.crt"), bootstrapToken: filepath.Join(dir, "bootstrap.token")}
	if err := initializeDeployment(path, opts); err != nil {
		t.Fatal(err)
	}
	if err := checkDeployment(path); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	opts.nodeID = "different-node"
	if err := initializeDeployment(path, opts); err == nil {
		t.Fatal("second initialization succeeded, want existing configuration error")
	}
	after, _ := os.ReadFile(path)
	if string(after) != string(before) {
		t.Fatal("existing configuration changed")
	}
}

func TestPrivateEnvironmentLoadsWithoutEchoingValues(t *testing.T) {
	path := filepath.Join(t.TempDir(), "environment.json")
	t.Setenv("AISW_DEPLOYMENT_FIXTURE_KEY", "")
	if err := localstate.WriteFile(path, []byte(`{"AISW_DEPLOYMENT_FIXTURE_KEY":"private-value"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := loadEnvironment(path); err != nil {
		t.Fatal(err)
	}
	if got := os.Getenv("AISW_DEPLOYMENT_FIXTURE_KEY"); got != "private-value" {
		t.Fatalf("environment value was not loaded")
	}
	if err := localstate.WriteFile(path, []byte(`{"BAD=KEY":"secret-fixture"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := loadEnvironment(path); err == nil || strings.Contains(err.Error(), "secret-fixture") {
		t.Fatalf("invalid environment error=%v, want generic failure", err)
	}
}

func TestNativeClaudeDeployment(t *testing.T) {
	dir := t.TempDir()
	for _, k := range []string{"HOME", "USERPROFILE"} {
		t.Setenv(k, dir)
	}
	for _, k := range []string{"ANTHROPIC_BASE_URL", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_API_KEY", "CLAUDE_CONFIG_DIR"} {
		t.Setenv(k, "")
	}
	path := filepath.Join(dir, "agent.yaml")
	opts := &tunnelOptions{gateway: "gateway.example:9090", registry: "registry.example:9090", nodeID: "node-one", certFile: filepath.Join(dir, "node.crt"), keyFile: filepath.Join(dir, "node.key"), caFile: filepath.Join(dir, "ca.crt"), bootstrapToken: filepath.Join(dir, "bootstrap.token")}
	if err := initializeDeployment(path, opts); err != nil {
		t.Fatal(err)
	}
	cfg, err := agentconfig.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Runtimes = []agentconfig.RuntimeConfig{{ID: "deepseek-agent", Kind: "claude_code_agent", AgentMode: "native", Models: "deepseek-flash"}}
	if err := agentconfig.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	if err := checkDeployment(path); err == nil || !strings.Contains(err.Error(), "api_key") {
		t.Fatal("missing native credentials not diagnosed")
	}
	profile := filepath.Join(dir, ".claude")
	if err := os.Mkdir(profile, 0700); err != nil {
		t.Fatal(err)
	}
	settings := `{"env":{"ANTHROPIC_BASE_URL":"https://api.deepseek.com/anthropic","ANTHROPIC_API_KEY":"fixture-credential"}}`
	if err := os.WriteFile(filepath.Join(profile, "settings.json"), []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}
	if err := checkDeployment(path); err == nil {
		t.Fatal("unexpected settings.json fallback")
	}
	t.Setenv("ANTHROPIC_BASE_URL", "https://api.deepseek.com/anthropic")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "env-fixture")
	if err := checkDeployment(path); err == nil {
		t.Fatal("unexpected environment fallback")
	}
	cfg.Runtimes[0].APIKey = "yaml-fixture"
	if err := agentconfig.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	if err := checkDeployment(path); err != nil {
		t.Fatal(err)
	}
}
