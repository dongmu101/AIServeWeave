package claudecode

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/cliusage"
	"AIServeWeave/service/aiServeWeaveAgent/internal/cliprocess"
)

func usageProcessFixture() {
	for _, key := range []string{"DISABLE_TELEMETRY", "DISABLE_ERROR_REPORTING", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC"} {
		if os.Getenv(key) != "1" {
			os.Exit(4)
		}
	}
	if os.Args[1] == "auth" {
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"loggedIn": os.Getenv("TEST_LOGIN") != "logout",
			"authMethod": "claude.ai", "email": os.Getenv("TEST_LOGIN"), "orgId": "SECRET_ORG"})
		return
	}
	decoder := json.NewDecoder(os.Stdin)
	for _, subtype := range []string{"initialize", "get_usage"} {
		var request struct {
			Type    string `json:"type"`
			ID      string `json:"request_id"`
			Request struct {
				Subtype string          `json:"subtype"`
				Skip    json.RawMessage `json:"skip_behaviors"`
			} `json:"request"`
		}
		if decoder.Decode(&request) != nil || request.Type != "control_request" || request.Request.Subtype != subtype {
			os.Exit(3)
		}
		if subtype == "get_usage" {
			if request.Request.Skip != nil {
				os.Exit(3)
			}
			var limits map[string]any
			if os.Getenv("TEST_EMPTY") == "" {
				limits = map[string]any{"five_hour": map[string]any{"utilization": 25.5, "resets_at": time.Now().Add(time.Hour).Format(time.RFC3339)}}
			}
			_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"type": "control_response", "response": map[string]any{
				"subtype": "success", "request_id": request.ID, "response": map[string]any{
					"rate_limits_available": true, "rate_limits": limits,
				},
			}})
		}
	}
}

func TestClaudeQuotaRestartAndLogout(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir := t.TempDir()
	query := func(login, empty string) cliusage.Account {
		// Recreate both the login guard and monitor to exercise only disk state.
		// 重建账户保护器和监视器，确保只能从磁盘恢复。
		accounts.Delete(cliprocess.CanonicalDir(dir))
		guard := guardFor(dir)
		env := append(probeEnv(os.Environ()), "AISW_CLAUDE_USAGE_FIXTURE=1", "TEST_LOGIN="+login, "TEST_EMPTY="+empty)
		m := cliusage.NewMonitor(runtime.NewSystemClock(), []cliusage.Provider{{
			Kind: runtime.KindClaude, RuntimeID: "test", Read: func(ctx context.Context) (cliusage.Account, error) {
				return guard.readUsage(ctx, os.Args[0], env)
			},
		}})
		m.Refresh(t.Context())
		return m.Snapshot()[0]
	}
	first := query("SECRET_EMAIL", "")
	if first.Status != "ready" || first.Stale {
		t.Fatalf("first query: %+v", first)
	}
	path := guardFor(dir).usage.path
	data, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(data), "SECRET") || strings.Contains(string(data), dir) {
		t.Fatal("missing or unsafe cache")
	}
	got := query("SECRET_EMAIL", "yes")
	if got.Status != "ready" || !got.Stale || !got.CheckedAt.Equal(first.CheckedAt) || len(got.Windows) != 1 || got.Windows[0].UsedPercent != 25.5 {
		t.Fatalf("expected original timestamp and stale quota: %+v", got)
	}
	if got := query("another", "yes"); got.Status != "unavailable" || len(got.Windows) != 0 {
		t.Fatalf("another login inherited quota: %+v", got)
	}
	query("another", "")
	if got := query("logout", "yes"); got.Status != "unauthorized" || len(got.Windows) != 0 {
		t.Fatalf("logout: %+v", got)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("logout did not remove quota file")
	}
}

// TestReadAccountUsage queries the real process boundary without sending a user prompt.
// TestReadAccountUsage 验证真实进程边界，不发送用户提示词。
func TestReadAccountUsage(t *testing.T) {
	account, err := (&accountGuard{}).readUsage(t.Context(), os.Args[0], append(probeEnv(os.Environ()), "AISW_CLAUDE_USAGE_FIXTURE=1"))
	if err != nil || len(account.Windows) != 1 || account.Windows[0].UsedPercent != 25.5 {
		t.Fatalf("account=%+v error=%v, want five-hour window at 25.5%% and nil error", account, err)
	}
}
