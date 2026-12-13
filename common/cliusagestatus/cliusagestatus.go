// Package cliusagestatus is the credential-free shape of a local CLI's
// subscription quota, shared by the Agent that reads it and the tunnel codec
// that carries it to the Gateway. It holds only what the upstream reported —
// percentages, window names and timestamps — never an account name, token or
// credential, and never a token-count estimate.
//
// cliusagestatus 是本地 CLI 订阅额度的不含凭据形状，由读取它的 Agent 与把它送往
// Gateway 的隧道编解码共用。它只保存上游报告的内容——百分比、窗口名与时间戳——
// 绝不含账户名、token 或任何凭据，也不含 token 数量推算值。
package cliusagestatus

import (
	"strings"
	"time"

	"AIServeWeave/common/runtime"
)

// Window contains one upstream-reported quota window, never a token estimate.
// Window 保存一个上游报告的额度窗口，不包含 token 推算值。
type Window struct {
	Name            string    // fixed window identifier / 固定窗口标识
	Bucket          string    // validated Codex metering bucket, or Antigravity model group / 经校验的 Codex 计量桶，或 Antigravity 模型分组
	UsedPercent     float64   // reported usage, including a real zero / 上报的已用比例，包括真实零值
	DurationMinutes int64     // zero means the duration was not reported / 零表示未报告窗口时长
	ResetsAt        time.Time // upstream reset timestamp / 上游重置时间
	Expired         bool      // snapshot time has reached the reset boundary / 快照时间已到重置边界
}

// Supported reports whether kind is a local CLI whose subscription quota an
// Agent reads and a Gateway ranks by: Codex, Claude Code and Antigravity.
// Supported 报告 kind 是否为 Agent 会读取、Gateway 会据以排序其订阅额度的本地 CLI：
// Codex、Claude Code 与 Antigravity。
func Supported(kind runtime.Kind) bool {
	return kind == runtime.KindCodex || kind == runtime.KindClaude || kind == runtime.KindAntigravity
}

// StatusRestricted is an operator-cleared hold, independent of quota windows.
// StatusRestricted 表示须手工解除的账户停用，与额度窗口无关。
const StatusRestricted = "restricted"

// Account is a safe projection of one CLI account's subscription quota.
// Account 是一个 CLI 账户订阅额度的安全投影。
type Account struct {
	RuntimeID string       // locally declared runtime owning this login; empty from older Agents / 持有该登录的本地运行时，旧版 Agent 为空
	Kind      runtime.Kind // locally declared provider / 本地声明的供应方
	Status    string       // pending, ready, restricted, unauthorized, unavailable or error / 待查询、可用、已停用、未登录、未提供或失败
	Windows   []Window     // bounded upstream quota windows / 有界的上游额度窗口
	CheckedAt time.Time    // when Status and Windows were read; a ready account whose later queries failed keeps its last success / Status 与 Windows 的读取时间；之后查询失败的 ready 账户保留上次成功的时间
	Stale     bool         // local display freshness limit exceeded / 已超过本地显示的有效期
}

// Applies reports whether w limits requests for model on an account of kind.
// Claude's five-hour and seven-day windows cover every model; its per-family
// weekly windows cover only that family, so a spent Opus allowance says
// nothing about Sonnet. Codex reports windows per metering bucket; only the
// general "codex" bucket is known to cover every model, so other buckets
// apply to none — acting on a guessed mapping would move or refuse traffic
// for no reason. Antigravity reports its windows per model group ("Gemini
// Models"); a group covers the models whose ID contains the group name's
// first word ("gemini"), and an empty model matches no group. An empty model
// asks which windows limit every model.
//
// Applies 报告 w 是否限制 kind 账户上 model 的请求。Claude 的五小时与七天窗口覆盖所有
// 模型；按模型系列划分的周窗口只覆盖该系列，因此 Opus 额度用完对 Sonnet 没有影响。Codex
// 按计量桶上报窗口；只知道通用的 "codex" 桶覆盖所有模型，其他桶不适用于任何模型——依据
// 猜测的映射行事，只会无谓地迁移或拒绝流量。Antigravity 按模型分组（"Gemini Models"）
// 上报窗口；一个分组覆盖 ID 含分组名第一个词（"gemini"）的模型，model 为空时不匹配任何
// 分组。model 为空时，询问的是限制所有模型的窗口。
func (w Window) Applies(kind runtime.Kind, model string) bool {
	if kind == runtime.KindCodex {
		return w.Bucket == "" || w.Bucket == "codex"
	}
	if kind == runtime.KindAntigravity {
		family, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(w.Bucket)), " ")
		return family != "" && model != "" && strings.Contains(strings.ToLower(model), family)
	}
	switch w.Name {
	case "five_hour", "seven_day":
		return true
	case "seven_day_sonnet":
		return strings.Contains(strings.ToLower(model), "sonnet")
	case "seven_day_opus":
		return strings.Contains(strings.ToLower(model), "opus")
	}
	return false
}
