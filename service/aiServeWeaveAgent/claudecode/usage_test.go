package claudecode

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/cliusage"
)

// No settings page, manual refresh or inference should be needed after an empty reply.
// CLI 首次返回空窗口时，无需打开设置页、手动刷新或执行推理即可恢复。
func TestClaudeEmptyWindowsRecoverInBackground(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const empty = `{"type":"control_response","response":{"subtype":"success","request_id":"aisw_account_usage","response":{"rate_limits_available":true,"rate_limits":{"five_hour":null,"seven_day":null}}}}`
		const weekly = `{"type":"control_response","response":{"subtype":"success","request_id":"aisw_account_usage","response":{"rate_limits_available":true,"rate_limits":{"five_hour":null,"seven_day":{"utilization":60,"resets_at":"2026-12-16T23:59:59.886579+00:00"}}}}}`
		var calls int
		monitor := cliusage.NewMonitor(runtime.NewSystemClock(), []cliusage.Provider{{
			Kind: runtime.KindClaude, RuntimeID: "claude-local",
			Read: func(context.Context) (cliusage.Account, error) {
				calls++
				if calls <= 2 {
					return parseAccountUsage([]byte(empty))
				}
				return parseAccountUsage([]byte(weekly))
			},
		}})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go monitor.Run(ctx, time.Hour)
		synctest.Wait()
		if got := monitor.Snapshot()[0]; got.Status != "unavailable" || len(got.Windows) != 0 {
			t.Fatalf("unexpected initial quota: %+v", got)
		}
		time.Sleep(3 * time.Minute)
		synctest.Wait()
		got := monitor.Snapshot()[0]
		if calls != 3 || got.Status != "ready" || !got.CheckedAt.Equal(time.Now()) || len(got.Windows) != 1 ||
			got.Windows[0].Name != "seven_day" || got.Windows[0].UsedPercent != 60 {
			t.Fatalf("after 3 minutes: calls=%d quota=%+v, want fresh weekly quota", calls, got)
		}
	})
}

// TestParseAccountUsage validates only correlated, explicitly available subscription windows.
// TestParseAccountUsage 只接受请求匹配且明确可用的订阅窗口。
func TestParseAccountUsage(t *testing.T) {
	wrap := func(data string) string {
		return `{"type":"control_response","response":{"subtype":"success","request_id":"aisw_account_usage","response":` + data + `}}`
	}
	for _, tc := range []struct {
		name, data string
		wantCount  int
		wantUsed   float64
		wantError  bool
	}{
		{"real windows", wrap(`{"rate_limits_available":true,"rate_limits":{"five_hour":{"utilization":25.5,"resets_at":"2027-01-15T12:00:00Z"},"seven_day":{"utilization":0,"resets_at":"2027-01-21T12:00:00Z"}}}`), 2, 25.5, false},
		{"not available", wrap(`{"rate_limits_available":false,"rate_limits":null}`), 0, 0, true},
		{"nullable optional windows and model scope", wrap(`{"rate_limits_available":true,"rate_limits":{"five_hour":{"utilization":25,"resets_at":"2027-01-15T12:00:00Z"},"seven_day":null,"seven_day_opus":null,"model_scoped":[]}}`), 1, 25, false},
		{"over limit stays observable", wrap(`{"rate_limits_available":true,"rate_limits":{"five_hour":{"utilization":109,"resets_at":"2027-01-15T12:00:00Z"}}}`), 1, 109, false},
		{"partial windows preserve known quota", wrap(`{"rate_limits_available":true,"rate_limits":{"five_hour":{"utilization":25,"resets_at":"2027-01-15T12:00:00Z"},"seven_day":{"utilization":null,"resets_at":null}}}`), 1, 25, false},
		{"malformed optional window", wrap(`{"rate_limits_available":true,"rate_limits":{"five_hour":null,"seven_day":{"utilization":30,"resets_at":"2027-01-21T12:00:00Z"},"seven_day_opus":{"utilization":"invalid"}}}`), 1, 30, false},
		{"missing utilization", wrap(`{"rate_limits_available":true,"rate_limits":{"five_hour":{"resets_at":"2027-01-15T12:00:00Z"}}}`), 0, 0, true},
		{"invalid reset", wrap(`{"rate_limits_available":true,"rate_limits":{"five_hour":{"utilization":20,"resets_at":"bad"}}}`), 0, 0, true},
		{"wrong request", `{"type":"control_response","response":{"subtype":"success","request_id":"other","response":{}}}`, 0, 0, true},
		{"raw error withheld", `{"type":"control_response","response":{"subtype":"error","request_id":"aisw_account_usage","error":"SECRET"}}`, 0, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseAccountUsage([]byte(tc.data))
			if (err != nil) != tc.wantError || len(got.Windows) != tc.wantCount {
				t.Fatalf("account=%+v error=%v, want %d windows and error=%t", got, err, tc.wantCount, tc.wantError)
			}
			if tc.wantCount > 0 && got.Windows[0].UsedPercent != tc.wantUsed {
				t.Fatalf("usage=%v, want %v", got.Windows[0].UsedPercent, tc.wantUsed)
			}
		})
	}
}

func TestUsageDiagnosticsWithholdCLIOutput(t *testing.T) {
	var logs bytes.Buffer
	guard := &accountGuard{logger: slog.New(slog.NewJSONHandler(&logs, nil))}
	for _, tc := range []struct{ data, reason string }{
		{`{"type":"control_response","response":{"subtype":"error","request_id":"aisw_account_usage","error":"SECRET"}}`, "get_usage_rejected"},
		{`{"type":"control_response","response":{"subtype":"success","request_id":"aisw_account_usage","response":{"rate_limits_available":false}}}`, "rate_limits_unavailable"},
		{`{"type":"control_response","response":{"subtype":"success","request_id":"aisw_account_usage","response":{"rate_limits_available":true,"rate_limits":{}}}}`, "no_valid_windows"},
		{`{"type":"control_response","response":{"subtype":"success","request_id":"aisw_account_usage","response":"SECRET"}}`, "invalid_response"},
		{"SECRET", "missing_response"},
	} {
		logs.Reset()
		_, err := parseAccountUsage([]byte(tc.data))
		guard.logUsageFailure(err)
		if err == nil || strings.Contains(logs.String(), "SECRET") || !strings.Contains(logs.String(), `"reason":"`+tc.reason+`"`) {
			t.Fatalf("unexpected quota diagnostic for %s", tc.reason)
		}
	}
}

func TestUsageWindowFailureDetails(t *testing.T) {
	var logs bytes.Buffer
	guard := &accountGuard{logger: slog.New(slog.NewJSONHandler(&logs, nil))}
	for _, tc := range []struct{ limits, detail string }{
		{`null`, "null_rate_limits"},
		{`{}`, "empty_rate_limits"},
		{`{"SECRET":{}}`, "unknown_windows"},
		{`{"seven_day":null}`, "null_windows"},
		{`{"five_hour":{"utilization":null,"resets_at":null}}`, "missing_fields"},
		{`{"seven_day":{"utilization":"SECRET"}}`, "invalid_fields"},
		{`{"seven_day":{"utilization":10,"resets_at":"SECRET"}}`, "invalid_fields"},
	} {
		logs.Reset()
		_, err := parseAccountUsage([]byte(`{"type":"control_response","response":{"subtype":"success","request_id":"aisw_account_usage","response":{"rate_limits_available":true,"rate_limits":` + tc.limits + `}}}`))
		guard.logUsageFailure(err)
		if !strings.Contains(logs.String(), `"reason":"no_valid_windows"`) || !strings.Contains(logs.String(), `"detail":"`+tc.detail+`"`) || strings.Contains(logs.String(), "SECRET") {
			t.Fatalf("want safe detail %s, got %s", tc.detail, logs.String())
		}
	}
}
