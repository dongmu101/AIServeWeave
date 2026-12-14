package claudecode

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"time"

	"AIServeWeave/service/aiServeWeaveAgent/cliusage"
	"AIServeWeave/service/aiServeWeaveAgent/internal/cliprocess"
)

const accountUsageID = "aisw_account_usage"

var (
	errUsageRejected   = fmt.Errorf("get_usage rejected: %w", cliusage.ErrUnavailable)
	errUsageNoResponse = fmt.Errorf("missing get_usage response: %w", cliusage.ErrUnavailable)
)

type windowFailure string

func (e windowFailure) Error() string { return cliusage.ErrNoValidWindows.Error() }
func (e windowFailure) Unwrap() error { return cliusage.ErrNoValidWindows }

var usageWindowNames = []string{"five_hour", "seven_day", "seven_day_sonnet", "seven_day_opus"}

// Never log the CLI payload, account directory or raw error.
// 只记录固定原因，不输出 CLI 响应、账号目录或原始错误。
func (a *accountGuard) logUsageFailure(err error) {
	a.mu.Lock()
	logger := a.logger
	a.mu.Unlock()
	if logger == nil {
		logger = slog.Default()
	}
	reason := "query_failed"
	switch {
	case errors.Is(err, errCapacity):
		reason = "busy"
	case errors.Is(err, cliusage.ErrUnauthorized):
		reason = "unauthorized"
	case errors.Is(err, errUsageRejected):
		reason = "get_usage_rejected"
	case errors.Is(err, cliusage.ErrNoValidWindows):
		reason = "no_valid_windows"
	case errors.Is(err, errUsageNoResponse):
		reason = "missing_response"
	case errors.Is(err, cliusage.ErrUnavailable):
		reason = "rate_limits_unavailable"
	case errors.Is(err, errCLIProtocol):
		reason = "invalid_response"
	case errors.Is(err, context.DeadlineExceeded):
		reason = "timeout"
	}
	attrs := []any{"reason", reason}
	var detail windowFailure
	if errors.As(err, &detail) {
		attrs = append(attrs, "detail", string(detail))
	}
	var failure *cliusage.VerifiedFailure
	if errors.As(err, &failure) && len(failure.Previous.Windows) > 0 {
		attrs = append(attrs, "last_success", failure.Previous.CheckedAt)
	}
	logger.Warn("Claude Code quota query failed", attrs...)
}

// AccountRestriction reads the local hold for the same login as AccountUsageReader.
// AccountRestriction 读取与 AccountUsageReader 同一登录的本地停用时间。
func AccountRestriction(accountDir string) func() time.Time {
	return guardFor(accountDir).restrictedAt
}

// ReadAccountUsage uses Claude Code's native get_usage control request without inference.
// ReadAccountUsage 通过 Claude Code 原生 get_usage 控制请求查询额度，不执行推理。
func ReadAccountUsage(ctx context.Context) (cliusage.Account, error) {
	return AccountUsageReader("")(ctx)
}

// AccountUsageReader is ReadAccountUsage for the login under accountDir
// (runtime.Config.AccountDir); an empty accountDir reads the Agent's own.
//
// AccountUsageReader 是针对 accountDir（runtime.Config.AccountDir）下那份登录的
// ReadAccountUsage；accountDir 为空时读取 Agent 自己的登录。
//
// Authentication and get_usage always run with telemetry off.
// 认证与 get_usage 始终关闭遥测，独立于推理运行时的本地设置。
func AccountUsageReader(accountDir string) func(context.Context) (cliusage.Account, error) {
	env := withAccountDir(probeEnv(os.Environ()), accountDir)
	account := guardFor(accountDir)
	return func(ctx context.Context) (cliusage.Account, error) {
		ctx, release, err := account.beginCheck(ctx)
		if err != nil {
			if errors.Is(err, errCapacity) {
				account.logUsageFailure(err)
			}
			return cliusage.Account{}, err
		}
		defer release()
		result, err := account.readUsage(ctx, "claude", env)
		if errors.Is(err, errAccountRestricted) {
			account.restrict()
			return cliusage.Account{}, loginRestricted()
		}
		if err != nil {
			if ctx.Err() != nil {
				account.logUsageFailure(ctx.Err())
			} else {
				account.logUsageFailure(err)
			}
		}
		return result, err
	}
}

func (a *accountGuard) readUsage(ctx context.Context, program string, env []string) (cliusage.Account, error) {
	var status authStatus
	if err := checkAuthStatus(ctx, program, env, &status); err != nil {
		if errors.Is(err, errLoginRequired) {
			a.usage.clear()
			return cliusage.Account{}, cliusage.ErrUnauthorized
		}
		if errors.Is(err, errAccountRestricted) {
			a.usage.clear()
		}
		return cliusage.Account{}, err
	}
	result, err := queryAccountUsage(ctx, program, env)
	if errors.Is(err, errAccountRestricted) {
		a.usage.clear()
		return cliusage.Account{}, err
	}
	return a.usage.record(status, result, err, time.Now().UTC())
}

func queryAccountUsage(ctx context.Context, program string, env []string) (cliusage.Account, error) {
	dir, err := os.MkdirTemp("", "aisw-claude-usage-")
	if err != nil {
		return cliusage.Account{}, errProbeSetup
	}
	defer os.RemoveAll(dir)
	args := []string{"--print", "--output-format", "stream-json", "--input-format", "stream-json", "--verbose",
		"--restricted", "--tools", "", "--strict-mcp-config", "--mcp-config", `{"mcpServers":{}}`,
		"--setting-sources", "", "--settings", `{"disableAllHooks":true,"autoMemoryEnabled":false}`,
		"--disable-slash-commands", "--no-chrome", "--no-session-persistence"}
	var requests bytes.Buffer
	encoder := json.NewEncoder(&requests)
	_ = encoder.Encode(map[string]any{"type": "control_request", "request_id": "aisw_usage_init", "request": map[string]any{"subtype": "initialize"}})
	_ = encoder.Encode(map[string]any{"type": "control_request", "request_id": accountUsageID, "request": map[string]any{"subtype": "get_usage", "skip_behaviors": true}})
	cmd := exec.CommandContext(ctx, program, args...)
	output := boundedCapture{limit: maxEventBytes}
	cmd.Dir, cmd.Env, cmd.Stdin = dir, env, &requests
	cmd.WaitDelay = time.Second
	if cliprocess.Configure(cmd) != nil {
		return cliusage.Account{}, errCLIStart
	}
	defer func() { _ = cmd.Cancel() }()
	if err := runCheck(cmd, &output); err == errAccountRestricted {
		return cliusage.Account{}, err
	} else if err != nil {
		return cliusage.Account{}, errCLIExit
	}
	return parseAccountUsage(output.buffer.Bytes())
}

func parseAccountUsage(data []byte) (cliusage.Account, error) {
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 4096), maxEventBytes+1)
	for scanner.Scan() {
		var event struct {
			Type     string `json:"type"`
			Response struct {
				Subtype   string          `json:"subtype"`
				RequestID string          `json:"request_id"`
				Response  json.RawMessage `json:"response"`
			} `json:"response"`
		}
		if json.Unmarshal(scanner.Bytes(), &event) != nil || event.Type != "control_response" || event.Response.RequestID != accountUsageID {
			continue
		}
		if event.Response.Subtype != "success" {
			return cliusage.Account{}, errUsageRejected
		}
		var result struct {
			Available bool            `json:"rate_limits_available"`
			Windows   json.RawMessage `json:"rate_limits"`
		}
		if json.Unmarshal(event.Response.Response, &result) != nil {
			return cliusage.Account{}, errCLIProtocol
		}
		if !result.Available {
			return cliusage.Account{}, cliusage.ErrUnavailable
		}
		return parseUsageWindows(result.Windows)
	}
	if scanner.Err() != nil {
		return cliusage.Account{}, errCLIProtocol
	}
	return cliusage.Account{}, errUsageNoResponse
}

// Decode each window separately so a malformed optional window cannot hide the others.
// 每个窗口独立解析，避免可选窗口格式异常时丢掉其他有效额度。
func parseUsageWindows(data json.RawMessage) (cliusage.Account, error) {
	var account cliusage.Account
	var windows map[string]json.RawMessage
	switch {
	case data == nil:
		return account, windowFailure("missing_rate_limits")
	case json.Unmarshal(data, &windows) != nil:
		return account, errCLIProtocol
	case windows == nil:
		return account, windowFailure("null_rate_limits")
	case len(windows) == 0:
		return account, windowFailure("empty_rate_limits")
	}
	detail := windowFailure("unknown_windows")
	for _, name := range usageWindowNames {
		var w struct {
			Used  *float64 `json:"utilization"`
			Reset string   `json:"resets_at"`
		}
		raw := windows[name]
		if raw == nil {
			continue
		}
		if bytes.Equal(raw, []byte("null")) {
			if detail == "unknown_windows" {
				detail = "null_windows"
			}
			continue
		}
		if json.Unmarshal(raw, &w) != nil {
			detail = "invalid_fields"
			continue
		}
		if w.Used == nil || w.Reset == "" {
			if detail != "invalid_fields" {
				detail = "missing_fields"
			}
			continue
		}
		reset, err := time.Parse(time.RFC3339, w.Reset)
		if *w.Used < 0 || err != nil {
			detail = "invalid_fields"
			continue
		}
		account.Windows = append(account.Windows, cliusage.Window{Name: name, UsedPercent: *w.Used, ResetsAt: reset})
	}
	if len(account.Windows) == 0 {
		return account, detail
	}
	return account, nil
}
