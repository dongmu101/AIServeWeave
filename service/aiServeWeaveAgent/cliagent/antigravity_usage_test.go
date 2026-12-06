package cliagent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"AIServeWeave/common/cliusagestatus"
	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/cliusage"
)

// agyUsageJSON is `agy usage --json` as agy 1.5.25 printed it for an account
// with a quota summary.
// agyUsageJSON 是 agy 1.5.25 为有额度摘要的账户打印的 `agy usage --json`。
const agyUsageJSON = `{"conversation_id":"","status":"SUCCESS","response":"Gemini Models\tWeekly Limit Remaining\t99%\t2026-12-13T01:12:20Z\nGemini Models\tFive Hour Limit Remaining\t98%\t2026-12-06T06:12:20Z\n","duration_seconds":0,"num_turns":0,"usage":{"input_tokens":0,"output_tokens":0,"thinking_tokens":0,"cache_read_tokens":0,"total_tokens":0},"command":{"name":"usage","data":{"description":"Within each group, models share a weekly limit and a 5-hour limit.","groups":[{"name":"Gemini Models","description":"Models within this group: Gemini 4 Hydrogen","buckets":[{"id":"gemini-weekly","name":"Weekly Limit Remaining","description":"You have used some of your weekly limit, it will fully refresh in 6 days, 20 hours.","window":"weekly","remaining_fraction":0.9871354699134827,"reset_time":"2026-12-13T01:12:20Z"},{"id":"gemini-5h","name":"Five Hour Limit Remaining","description":"You have used some of your 5-hour limit, it will fully refresh in 1 hour, 32 minutes.","window":"5h","remaining_fraction":0.9785419702529907,"reset_time":"2026-12-06T06:12:20Z"}]}]}}}`

func TestParseAntigravityUsage(t *testing.T) {
	account, err := parseAntigravityUsage([]byte(agyUsageJSON + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := []cliusage.Window{
		{Name: "seven_day", Bucket: "Gemini Models", UsedPercent: 1.29, DurationMinutes: 7 * 24 * 60, ResetsAt: time.Date(2026, 12, 13, 1, 12, 20, 0, time.UTC)},
		{Name: "five_hour", Bucket: "Gemini Models", UsedPercent: 2.15, DurationMinutes: 5 * 60, ResetsAt: time.Date(2026, 12, 6, 6, 12, 20, 0, time.UTC)},
	}
	if len(account.Windows) != len(want) {
		t.Fatalf("windows = %+v, want %+v", account.Windows, want)
	}
	for i, w := range want {
		if account.Windows[i] != w {
			t.Errorf("window %d = %+v, want %+v", i, account.Windows[i], w)
		}
	}
}

// TestParseAntigravityUsageSpentBucket covers agy omitting remaining_fraction
// when it is zero: the bucket is spent, not unknown.
func TestParseAntigravityUsageSpentBucket(t *testing.T) {
	out := `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[` +
		`{"id":"gemini-5h","window":"5h","reset_time":"2026-12-06T06:12:20Z"},` +
		`{"id":"gemini-monthly","window":"monthly","remaining_fraction":0.5,"reset_time":"2026-12-31T00:00:00Z"}]}]}}}`
	account, err := parseAntigravityUsage([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	if len(account.Windows) != 1 || account.Windows[0].Name != "five_hour" || account.Windows[0].UsedPercent != 100 {
		t.Fatalf("windows = %+v, want one spent five_hour window and the unknown window skipped", account.Windows)
	}
}

func TestParseAntigravityUsageRejectsBadOutput(t *testing.T) {
	for name, tc := range map[string]struct {
		out  string
		want error
	}{
		"no result line":     {"Fetching quota...\n", ErrProtocol},
		"not json":           {"{not json", ErrProtocol},
		"failed":             {`{"status":"ERROR","command":{"name":"usage"}}`, ErrRPC},
		"fraction above one": {`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"G","buckets":[{"window":"5h","remaining_fraction":1.5,"reset_time":"2026-12-06T06:12:20Z"}]}]}}}`, ErrProtocol},
		"bad reset":          {`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"G","buckets":[{"window":"5h","remaining_fraction":0.5,"reset_time":"soon"}]}]}}}`, ErrProtocol},
		"no windows":         {`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[]}}}`, cliusage.ErrUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parseAntigravityUsage([]byte(tc.out)); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

// fakeAgyUsage answers `usage --json` with $HOME/usage.out on stdout,
// $HOME/usage.err on stderr and exit code $HOME/usage.code.
const fakeAgyUsage = `#!/bin/sh
echo "$*" >> "$HOME/args.log"
[ -f "$HOME/usage.out" ] && cat "$HOME/usage.out"
[ -f "$HOME/usage.err" ] && cat "$HOME/usage.err" >&2
exit "$(cat "$HOME/usage.code" 2>/dev/null || echo 0)"
`

func readFakeAgyUsage(t *testing.T, stdout, stderr, code string) (cliusage.Account, error, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	exe := filepath.Join(t.TempDir(), "agy")
	if err := os.WriteFile(exe, []byte(fakeAgyUsage), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"usage.out": stdout, "usage.err": stderr, "usage.code": code} {
		if err := os.WriteFile(filepath.Join(home, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	account, err := AntigravityUsageReader(exe)(ctx)
	args, _ := os.ReadFile(filepath.Join(home, "args.log"))
	return account, err, string(args)
}

func TestAntigravityUsageReader(t *testing.T) {
	account, err, args := readFakeAgyUsage(t, agyUsageJSON+"\n", "", "0")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(args) != "usage --json" {
		t.Errorf("argv = %q, want usage --json", args)
	}
	if len(account.Windows) != 2 {
		t.Errorf("windows = %+v, want two", account.Windows)
	}
}

// TestAntigravityUsageReaderWithoutSummary covers what agy 1.5.25 does for an
// account it has no quota summary for: exit 1 with the reason on stderr.
func TestAntigravityUsageReaderWithoutSummary(t *testing.T) {
	_, err, _ := readFakeAgyUsage(t, "", "Error: no quota summary is available for this account\n", "1")
	if !errors.Is(err, cliusage.ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
}

func TestAntigravityUsageReaderSignedOut(t *testing.T) {
	_, err, _ := readFakeAgyUsage(t, "Error: Please sign in to view your quota.\n", "", "0")
	if !errors.Is(err, cliusage.ErrUnauthorized) {
		t.Fatalf("err = %v, want ErrUnauthorized", err)
	}
}

// TestAntigravityWindowsApplyByModelGroup checks that the Gateway reads a
// group's windows as limiting only that group's models.
func TestAntigravityWindowsApplyByModelGroup(t *testing.T) {
	w := cliusagestatus.Window{Name: "five_hour", Bucket: "Gemini Models"}
	for model, want := range map[string]bool{
		"gemini-4-hydrogen-high": true,
		"claude-opus-5-5":        false,
		"":                       false,
	} {
		if got := w.Applies(runtime.KindAntigravity, model); got != want {
			t.Errorf("Applies(%q) = %v, want %v", model, got, want)
		}
	}
}
