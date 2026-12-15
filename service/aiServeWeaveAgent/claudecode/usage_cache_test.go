package claudecode

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"AIServeWeave/service/aiServeWeaveAgent/cliusage"
	"AIServeWeave/service/aiServeWeaveAgent/internal/localstate"
)

func TestUsageCacheRequiresVerifiedLoginAndLiveWindows(t *testing.T) {
	now := time.Unix(1800000000, 0).UTC()
	login := authStatus{Email: "test@example.test", OrgID: "test-org"}
	fresh := cliusage.Account{Windows: []cliusage.Window{
		{Name: "five_hour", UsedPercent: 100, ResetsAt: now.Add(time.Minute)},
		{Name: "seven_day", UsedPercent: 0, ResetsAt: now.Add(time.Hour)},
	}}
	for _, tc := range []struct {
		name  string
		login authStatus
		after time.Duration
		want  int
	}{
		{"after short reset", login, time.Minute, 1},
		{"after both resets", login, time.Hour, 0},
		{"future reading", login, -time.Minute, 0},
		{"org changed", authStatus{Email: login.Email, OrgID: "other"}, time.Minute, 0},
		{"no email", authStatus{OrgID: login.OrgID}, time.Minute, 0},
		{"no organization", authStatus{Email: login.Email}, time.Minute, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cache := usageCache{path: filepath.Join(t.TempDir(), "usage.json")}
			if _, err := cache.record(cache.loginDigest(login), fresh, nil, now); err != nil {
				t.Fatal(err)
			}
			if err := localstate.CheckPrivate(cache.path, true); err != nil {
				t.Fatal(err)
			}
			cache.last = usageRecord{}
			_, err := cache.record(cache.loginDigest(tc.login), cliusage.Account{}, windowFailure("null_rate_limits"), now.Add(tc.after))
			var failed *cliusage.VerifiedFailure
			if !errors.Is(err, cliusage.ErrNoValidWindows) || !errors.As(err, &failed) || len(failed.Previous.Windows) != tc.want {
				t.Fatalf("invalid fallback or retry cause: %v %+v", err, failed)
			}
			if tc.want == 1 && (failed.Previous.Windows[0].Name != "seven_day" || failed.Previous.Windows[0].UsedPercent != 0 || !failed.Previous.CheckedAt.Equal(now)) {
				t.Fatalf("bad fallback: %+v", failed.Previous)
			}
		})
	}
}

func TestUsageCacheIgnoresCorruptFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.json")
	for _, data := range [][]byte{[]byte("{"), make([]byte, 8193)} {
		if err := localstate.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		var r usageRecord
		if err := readUsageRecord(path, &r); err == nil {
			t.Fatal("accepted invalid quota file")
		}
	}
	if runtime.GOOS != "windows" {
		if err := localstate.WriteFile(path, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := readUsageRecord(path, &usageRecord{}); err == nil {
			t.Fatal("accepted a public quota file")
		}
	}
}
