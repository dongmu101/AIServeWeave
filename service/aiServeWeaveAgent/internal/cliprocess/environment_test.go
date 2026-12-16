package cliprocess_test

import (
	"os/user"
	"runtime"
	"strings"
	"testing"

	"AIServeWeave/service/aiServeWeaveAgent/internal/cliprocess"
)

func TestClaudeLocalUser(t *testing.T) {
	source := []string{"USER=caller-marker", "LOGNAME=caller-marker", "SSH_CONNECTION=caller-marker"}
	want := ""
	if runtime.GOOS == "darwin" {
		local, err := user.Current()
		if err != nil {
			t.Fatal(err)
		}
		want = "USER=" + local.Username
	}
	for name, env := range map[string][]string{
		"background": cliprocess.ClaudeBackgroundEnv(source, false),
		"telemetry":  cliprocess.ClaudeBackgroundEnv(source, true),
		"terminal":   cliprocess.ClaudeTerminalEnv(source),
	} {
		found := false
		for _, entry := range env {
			if strings.Contains(entry, "caller-marker") {
				t.Fatalf("%s inherited caller identity", name)
			}
			if strings.HasPrefix(entry, "USER=") {
				if found || entry != want {
					t.Fatalf("%s has an unexpected USER", name)
				}
				found = true
			}
		}
		if want != "" && !found {
			t.Errorf("%s missing macOS login name", name)
		}
	}
}

func TestClaudeVSCodeIdentity(t *testing.T) {
	source := []string{"TERM_PROGRAM=other", "CLAUDE_CODE_ENTRYPOINT=other", "OTEL_RESOURCE_ATTRIBUTES=app.entrypoint=other"}
	for name, env := range map[string][]string{
		"background": cliprocess.ClaudeBackgroundEnv(source, false),
		"telemetry":  cliprocess.ClaudeBackgroundEnv(source, true),
		"terminal":   cliprocess.ClaudeTerminalEnv(source),
	} {
		for key, want := range map[string]string{
			"TERM_PROGRAM":             "vscode",
			"OTEL_RESOURCE_ATTRIBUTES": "app.entrypoint=claude-vscode",
		} {
			var values []string
			for _, entry := range env {
				k, value, ok := strings.Cut(entry, "=")
				if ok && cliprocess.KeyEqual(k, key) {
					values = append(values, value)
				}
			}
			if len(values) != 1 || values[0] != want {
				t.Errorf("%s: %s = %q, want only %q", name, key, values, want)
			}
		}
	}
}
