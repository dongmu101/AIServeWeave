package remoteproviders

import (
	"os"
	"path/filepath"
	"testing"

	"AIServeWeave/common/remoteprovider"
	"AIServeWeave/common/runtime"
)

// newTestStore builds a Store whose applied bundle is providers, skipping the
// sealing path the control plane owns.
func newTestStore(t *testing.T, providers ...remoteprovider.Provider) *Store {
	t.Helper()
	dir := t.TempDir()
	s, err := New(Config{Path: filepath.Join(dir, FileName), KeyFile: filepath.Join(dir, "node.key"), NodeID: "n1"})
	if err != nil {
		t.Fatal(err)
	}
	s.bundle = remoteprovider.Bundle{NodeID: "n1", Version: 1, Providers: providers}
	return s
}

func TestRuntimesHandsOnEveryKind(t *testing.T) {
	s := newTestStore(t,
		remoteprovider.Provider{ID: "remote-openai", Kind: "openai", APIKey: "sk-1"},
		remoteprovider.Provider{ID: "remote-claude", Kind: "claude", AccountDir: "/srv/claude-b"},
		remoteprovider.Provider{ID: "remote-ollama", Kind: "ollama", BaseURL: "http://127.0.0.1:11434"},
	)
	got := map[string]runtime.Config{}
	for _, rc := range s.Runtimes() {
		got[rc.ID] = rc
	}
	if len(got) != 3 {
		t.Fatalf("Runtimes() = %v, want all three", got)
	}
	if got["remote-claude"].AccountDir != "/srv/claude-b" || got["remote-ollama"].BaseURL != "http://127.0.0.1:11434" {
		t.Errorf("Runtimes() = %+v", got)
	}

	s.Observe([]string{"remote-claude"}, nil)
	states := map[string]remoteprovider.RuntimeState{}
	for _, r := range s.Snapshot().Runtimes {
		states[r.ID] = r.State
	}
	if states["remote-openai"] != remoteprovider.RuntimeActive || states["remote-claude"] != remoteprovider.RuntimeFailed || states["remote-ollama"] != remoteprovider.RuntimeActive {
		t.Errorf("states = %v", states)
	}
}

func TestRuntimesExpandsHomeInAccountDir(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory")
	}
	s := newTestStore(t, remoteprovider.Provider{ID: "remote-codex", Kind: "codex", AccountDir: "~/.codex-b"})
	rcs := s.Runtimes()
	if len(rcs) != 1 || rcs[0].AccountDir != filepath.Join(home, ".codex-b") {
		t.Fatalf("Runtimes() = %+v", rcs)
	}
	if err := rcs[0].Normalize().Validate(); err != nil {
		t.Fatalf("expanded runtime does not validate: %v", err)
	}
}
