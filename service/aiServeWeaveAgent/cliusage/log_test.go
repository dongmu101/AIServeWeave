package cliusage

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"AIServeWeave/common/runtime"
)

type queryLines chan string

func (l queryLines) Write(p []byte) (int, error) {
	l <- string(p)
	return len(p), nil
}

func TestClaudeQueryLog(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		lines := make(queryLines, 16)
		logger := slog.New(slog.NewJSONHandler(lines, nil))
		start := time.Now()
		calls := 0
		providers := []Provider{
			{Kind: runtime.KindClaude, RuntimeID: "claude-local", Source: "SECRET_DIR", Read: func(context.Context) (Account, error) {
				calls++
				time.Sleep(30 * time.Millisecond)
				switch calls {
				case 1:
					return Account{}, &VerifiedFailure{Cause: ErrNoValidWindows, Previous: Account{
						CheckedAt: start.Add(-time.Hour), Windows: []Window{{UsedPercent: 20, ResetsAt: start.Add(time.Hour)}}}}
				case 3:
					return Account{}, errors.New("SECRET_RAW_ERROR")
				default:
					return Account{Windows: []Window{{UsedPercent: 25, ResetsAt: start.Add(time.Hour)}}}, nil
				}
			}},
			{Kind: runtime.KindCodex, RuntimeID: "codex-local", Read: func(context.Context) (Account, error) {
				time.Sleep(60 * time.Millisecond)
				return Account{Windows: []Window{{UsedPercent: 85, ResetsAt: start.Add(time.Hour)}}}, nil
			}},
		}
		m := NewMonitorWithLogger(runtime.NewSystemClock(), providers, logger)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go m.Run(ctx, time.Hour)
		check := func(trigger, status string, cached bool, next time.Duration) {
			t.Helper()
			synctest.Wait()
			if len(lines) != 1 {
				t.Fatalf("%s: got %d log lines, want one", trigger, len(lines))
			}
			line := <-lines
			var got struct {
				Msg, Level, Trigger, Status string
				RuntimeID                   string    `json:"runtime_id"`
				Duration                    int64     `json:"duration_ms"`
				Cache                       bool      `json:"used_cache"`
				Next                        time.Time `json:"next_query_at"`
				Checked                     time.Time `json:"checked_at"`
			}
			if json.Unmarshal([]byte(line), &got) != nil || strings.Contains(line, "SECRET") ||
				got.Msg != "Claude Code quota query finished" || got.Level != "INFO" || got.RuntimeID != "claude-local" ||
				got.Trigger != trigger || got.Status != status || got.Cache != cached || got.Duration != 30 || !got.Next.Equal(start.Add(next)) ||
				!got.Checked.Equal(m.Snapshot()[0].CheckedAt) {
				t.Fatalf("unexpected %s log: %s", trigger, line)
			}
		}
		time.Sleep(time.Second)
		check("startup", "unavailable", true, time.Minute)
		m.Refresh(ctx)
		m.Snapshot()
		if len(lines) != 0 {
			t.Fatal("throttled refresh or snapshot logged a query")
		}
		time.Sleep(time.Minute)
		check("retry", "ready", false, 11*time.Minute)
		m.Nudge()
		time.Sleep(time.Minute)
		check("limit_event", "error", true, 7*time.Minute)
		time.Sleep(time.Minute - time.Second)
		m.Refresh(ctx)
		check("settings", "ready", false, 13*time.Minute)
		time.Sleep(10 * time.Minute)
		check("scheduled", "ready", false, 23*time.Minute)
	})
}
