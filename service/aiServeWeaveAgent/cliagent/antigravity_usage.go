package cliagent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"strings"
	"time"
	"unicode"

	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/cliusage"
)

// maxAntigravityUsageBytes bounds the output of one `agy usage --json`.
// maxAntigravityUsageBytes 限制一次 `agy usage --json` 的输出大小。
const maxAntigravityUsageBytes = 256 << 10

// Bounds on what one usage report may carry; a larger one is a protocol error.
// 一次额度报告可携带内容的上限；超过即视为协议错误。
const (
	maxAntigravityGroups  = 16
	maxAntigravityBuckets = 16
)

// antigravityWindows maps agy's window names onto the window names the
// Agent's settings page, the Console and the Gateway already know, with their
// lengths. agy 1.5.25 reports "weekly" and "5h"; any other window is skipped,
// since nothing could say how long it runs or what it limits.
//
// antigravityWindows 把 agy 的窗口名映射为 Agent 设置页、Console 与 Gateway 已认识的窗口
// 名及其时长。agy 1.5.25 上报 "weekly" 与 "5h"；其他窗口跳过，因为无从得知它有多长、
// 限制什么。
var antigravityWindows = map[string]struct {
	name    string
	minutes int64
}{
	"5h":     {"five_hour", 5 * 60},
	"weekly": {"seven_day", 7 * 24 * 60},
}

// AntigravityUsageReader reads the signed-in Antigravity account's quota with
// `agy usage --json`, which runs no inference. executable is the agy binary
// to run; empty finds it as the runtime does. agy keeps one login per HOME,
// so every Antigravity runtime on an Agent reads the same account.
//
// AntigravityUsageReader 用 `agy usage --json` 读取已登录 Antigravity 账户的额度，
// 不执行推理。executable 为要运行的 agy；为空时按运行时的方式查找。agy 每个 HOME 一份
// 登录，因此同一 Agent 上的所有 Antigravity 运行时读到的是同一个账户。
func AntigravityUsageReader(executable string) func(context.Context) (cliusage.Account, error) {
	spec := specs[runtime.KindAntigravity]
	source := os.Environ()
	return func(ctx context.Context) (cliusage.Account, error) {
		release, err := acquireAntigravityAccount(source)
		if err != nil {
			return cliusage.Account{}, err
		}
		defer release()
		var account cliusage.Account
		err = withHome(spec, executable, source, func(c *call) error {
			c.ctx = ctx
			var out []byte
			signedOut := false
			diag, err := c.run([]string{"usage", "--json"}, nil, func(line []byte) (bool, error) {
				if len(out)+len(line) > maxAntigravityUsageBytes {
					return false, ErrProtocol
				}
				signedOut = signedOut || c.signedOut(line)
				out = append(append(out, line...), '\n')
				return false, nil
			})
			switch {
			case signedOut || c.signedOut(diag):
				return cliusage.ErrUnauthorized
			case errors.Is(err, errExit) && bytes.Contains(bytes.ToLower(diag), []byte("no quota summary")):
				// An account agy has no quota summary for, such as one without
				// a subscription tier, exits 1 with this on stderr.
				// agy 没有额度摘要的账户（例如没有订阅档位的账户）以退出码 1 结束，并在
				// stderr 打印这句话。
				return cliusage.ErrUnavailable
			case err != nil:
				return err
			}
			account, err = parseAntigravityUsage(out)
			return err
		})
		return account, err
	}
}

// antigravityUsageResponse is the stream-json result `agy usage --json`
// prints, read from agy 1.5.25: the quota is under command.data, as groups of
// models that share buckets. remaining_fraction is a pointer because agy omits
// it when it is zero, which is a spent bucket, not an unknown one.
//
// antigravityUsageResponse 是 `agy usage --json` 打印的 stream-json 结果，取自 agy
// 1.5.25：额度位于 command.data 下，按共享桶的模型分组。remaining_fraction 用指针，因为
// 它为零时 agy 会省略该字段，这表示桶已用完，而不是未知。
type antigravityUsageResponse struct {
	Status  string `json:"status"`
	Command struct {
		Name string `json:"name"`
		Data struct {
			Groups []struct {
				Name    string `json:"name"`
				Buckets []struct {
					ID                string   `json:"id"`
					Window            string   `json:"window"`
					RemainingFraction *float64 `json:"remaining_fraction"`
					ResetTime         string   `json:"reset_time"`
				} `json:"buckets"`
			} `json:"groups"`
		} `json:"data"`
	} `json:"command"`
}

// parseAntigravityUsage reads the result line of `agy usage --json` into
// windows: each bucket becomes a five_hour or seven_day window whose Bucket is
// its model group, used percent being 100 × (1 − remaining_fraction).
//
// parseAntigravityUsage 把 `agy usage --json` 的结果行读成窗口：每个桶成为一个
// five_hour 或 seven_day 窗口，Bucket 为其模型分组，已用百分比为
// 100 × (1 − remaining_fraction)。
func parseAntigravityUsage(out []byte) (cliusage.Account, error) {
	var response *antigravityUsageResponse
	for _, line := range bytes.Split(out, []byte("\n")) {
		line = bytes.TrimSpace([]byte(ansi.ReplaceAllString(string(line), "")))
		if len(line) == 0 || line[0] != '{' {
			continue // a banner or progress line / 横幅或进度行
		}
		var candidate antigravityUsageResponse
		if json.Unmarshal(line, &candidate) != nil {
			return cliusage.Account{}, ErrProtocol
		}
		if candidate.Command.Name == "usage" {
			response = &candidate
		}
	}
	if response == nil {
		return cliusage.Account{}, ErrProtocol
	}
	if response.Status != "SUCCESS" {
		return cliusage.Account{}, ErrRPC
	}
	groups := response.Command.Data.Groups
	if len(groups) > maxAntigravityGroups {
		return cliusage.Account{}, ErrProtocol
	}
	var account cliusage.Account
	for _, group := range groups {
		name := strings.TrimSpace(group.Name)
		if name == "" || len(name) > 128 || strings.IndexFunc(name, unicode.IsControl) >= 0 || len(group.Buckets) > maxAntigravityBuckets {
			return cliusage.Account{}, ErrProtocol
		}
		for _, bucket := range group.Buckets {
			window, known := antigravityWindows[bucket.Window]
			if !known {
				continue
			}
			remaining := 0.0
			if bucket.RemainingFraction != nil {
				remaining = *bucket.RemainingFraction
			}
			if math.IsNaN(remaining) || remaining < 0 || remaining > 1 {
				return cliusage.Account{}, ErrProtocol
			}
			resets, err := time.Parse(time.RFC3339, bucket.ResetTime)
			if err != nil || resets.Year() > 9999 {
				return cliusage.Account{}, ErrProtocol
			}
			account.Windows = append(account.Windows, cliusage.Window{
				Name:            window.name,
				Bucket:          name,
				UsedPercent:     math.Round((1-remaining)*100*100) / 100,
				DurationMinutes: window.minutes,
				ResetsAt:        resets.UTC(),
			})
		}
	}
	if len(account.Windows) == 0 {
		return account, cliusage.ErrUnavailable
	}
	return account, nil
}
