// Package clidiscovery registers the subscription CLIs (Codex, Claude Code,
// Antigravity) that are already installed and signed in on this machine, so a
// node whose owner has run `codex login`, `claude` /login or `agy` sign-in does
// not also have to hand-write a runtime declaration.
//
// It lives in the Agent, not in common/localdiscovery: that scanner is shared
// with the Gateway and only probes loopback HTTP backends, while a CLI runtime
// spends the local subscription account and must stay an Agent-only decision.
// The runtime is still declared locally (by this process, never by a Gateway),
// and it honors the local runtime allowlist, so the local-only rules for CLI
// runtimes hold.
//
// Package clidiscovery 在本机已安装并登录订阅 CLI（Codex、Claude Code、Antigravity）
// 时自动注册它们，节点所有者登录过这些 CLI 之后不必再手写运行时声明。
//
// 它放在 Agent 而不是 common/localdiscovery：后者与 Gateway 共用，只探测回环 HTTP 后端，
// 而 CLI 运行时会消耗本机订阅账户，必须只由 Agent 决定。运行时仍是本地声明（由本进程而非
// Gateway 声明），并遵守本地运行时白名单，因此 CLI 运行时只能本地声明的约束依然成立。
package clidiscovery

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"

	"AIServeWeave/common/runtime"
)

const (
	// CodexID is the runtime id a discovered Codex CLI is registered under.
	//
	// CodexID 是被发现的 Codex CLI 注册时使用的运行时 id。
	CodexID = "codex-local"

	// ClaudeID is the runtime id a discovered Claude Code CLI is registered under.
	//
	// ClaudeID 是被发现的 Claude Code CLI 注册时使用的运行时 id。
	ClaudeID = "claude-local"

	// AntigravityID is the runtime id a discovered Antigravity CLI is
	// registered under.
	//
	// AntigravityID 是被发现的 Antigravity CLI 注册时使用的运行时 id。
	AntigravityID = "antigravity-local"

	// DefaultInterval is how often a scan retries. Registering runs a real
	// probe against the CLI, so it is far slower than the loopback scan.
	//
	// DefaultInterval 是扫描重试的间隔。注册会对 CLI 做一次真实探测，因此比回环扫描慢得多。
	DefaultInterval = 2 * time.Minute
)

// target is one CLI the scanner looks for. executable is looked up on the
// Agent's PATH and, when homeBin is set, then in $HOME/<homeBin>: the same
// places the runtime itself resolves it from, so the scanner never registers
// a CLI the runtime could not start, nor misses one it could.
//
// target 是扫描器查找的一种 CLI。executable 先在 Agent 的 PATH 中查找，homeBin 非空时
// 再查 $HOME/<homeBin>：与运行时自己解析可执行文件的位置一致，因此扫描器既不会注册运行时
// 启动不了的 CLI，也不会漏掉它能启动的。
type target struct {
	id         string
	kind       runtime.Kind
	label      string
	executable string
	homeBin    string
}

// targets are scanned in this order. Claude Code resolves `claude` on PATH
// only (claudecode runs it by name); Antigravity also looks in ~/.local/bin,
// where its installer puts `agy` (cliagent's HomeBin).
//
// targets 按此顺序扫描。Claude Code 只在 PATH 中解析 `claude`（claudecode 按名称运行它）；
// Antigravity 还会查 ~/.local/bin，即其安装器放置 `agy` 的位置（cliagent 的 HomeBin）。
var targets = []target{
	{id: CodexID, kind: runtime.KindCodex, label: "Codex", executable: "codex"},
	{id: ClaudeID, kind: runtime.KindClaude, label: "Claude Code", executable: "claude"},
	{id: AntigravityID, kind: runtime.KindAntigravity, label: "Antigravity", executable: "agy", homeBin: ".local/bin"},
}

// Config configures a Scanner. Manager and Declare are required.
//
// Config 配置 Scanner。Manager 与 Declare 必填。
type Config struct {
	// Manager registers the discovered runtime.
	//
	// Manager 注册被发现的运行时。
	Manager runtime.Manager

	// Declare records cfg as a locally declared runtime before it is added;
	// the registry only builds CLI runtimes that were declared locally.
	// Undeclare withdraws it again when the add fails.
	//
	// Declare 在添加之前把 cfg 记为本地声明的运行时；注册表只构建本地声明过的 CLI 运行时。
	// 添加失败时 Undeclare 再把它撤回。
	Declare   func(cfg runtime.Config)
	Undeclare func(id string)
	// Registered, when set, is called after cfg has been added, so the
	// caller can start what follows a declared CLI, such as its quota query.
	//
	// Registered 非空时在 cfg 添加成功后调用，使调用方能启动已声明 CLI 的后续工作，
	// 例如额度查询。
	Registered func(cfg runtime.Config)

	// Keep an already restricted login visible as unhealthy after restart.
	// 重启后保留已停用登录的不可调度状态，供运维查看。
	ClaudeRestricted func() bool

	// AllowedRuntimes is the Agent's runtime allowlist. When it is not empty,
	// a CLI whose id (CodexID, ClaudeID, AntigravityID) it does not list is not
	// registered, because the tunnel would refuse every request for it anyway.
	//
	// AllowedRuntimes 是 Agent 的运行时白名单。非空时，不注册 id（CodexID、ClaudeID、
	// AntigravityID）不在其中的 CLI，因为隧道本来就会拒绝对它的所有请求。
	AllowedRuntimes []string

	// Interval is how often a scan runs. Zero uses DefaultInterval.
	//
	// Interval 是扫描间隔。零值使用 DefaultInterval。
	Interval time.Duration

	// Clock supplies the scan timer. Nil uses the system clock.
	//
	// Clock 提供扫描定时器。nil 使用系统时钟。
	Clock runtime.Clock

	// LookPath finds the executable on the Agent's PATH. Nil uses
	// exec.LookPath; tests inject a stub.
	//
	// LookPath 在 Agent 的 PATH 中查找可执行文件。nil 使用 exec.LookPath；测试注入桩。
	LookPath func(file string) (string, error)

	// Home is the home directory a CLI's homeBin fallback is resolved under.
	// Empty uses $HOME, as the CLI runtimes do.
	//
	// Home 是解析 CLI 的 homeBin 备选位置所用的主目录。为空时使用 $HOME，与 CLI 运行时一致。
	Home string

	// Logger receives one line per registration. Nil discards them.
	//
	// Logger 接收每次注册的一行日志。nil 则丢弃。
	Logger *slog.Logger
}

// Scanner periodically looks for logged-in CLIs and registers them. The zero
// value is not usable; construct one with New.
//
// Scanner 定期查找已登录的 CLI 并注册它们。零值不可用，用 New 构造。
type Scanner struct {
	cfg             Config
	nextClaudeProbe time.Time
}

// New validates cfg and returns a Scanner ready to Run.
//
// New 校验 cfg 并返回可 Run 的 Scanner。
func New(cfg Config) (*Scanner, error) {
	if cfg.Manager == nil {
		return nil, errors.New("clidiscovery: Manager is required")
	}
	if cfg.Declare == nil || cfg.Undeclare == nil {
		return nil, errors.New("clidiscovery: Declare and Undeclare are required")
	}
	if cfg.Interval <= 0 {
		cfg.Interval = DefaultInterval
	}
	if cfg.Clock == nil {
		cfg.Clock = runtime.NewSystemClock()
	}
	if cfg.LookPath == nil {
		cfg.LookPath = exec.LookPath
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	if cfg.Home == "" {
		cfg.Home = os.Getenv("HOME")
	}
	return &Scanner{cfg: cfg}, nil
}

// Run scans immediately, then again every interval, until ctx is canceled.
//
// Run 立即扫描一次，之后每隔一个间隔再扫描，直到 ctx 被取消。
func (s *Scanner) Run(ctx context.Context) error {
	s.scanOnce(ctx)

	ch, stop := s.cfg.Clock.NewTimer(s.cfg.Interval)
	defer stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ch:
			s.scanOnce(ctx)
			ch, stop = s.cfg.Clock.NewTimer(s.cfg.Interval)
		}
	}
}

// scanOnce tries every target in turn (see register).
//
// scanOnce 依次尝试每个 target（见 register）。
func (s *Scanner) scanOnce(ctx context.Context) {
	present := make(map[runtime.Kind]bool)
	for _, snap := range s.cfg.Manager.Snapshot() {
		present[snap.Descriptor.Kind] = true
	}
	for _, t := range targets {
		if present[t.kind] {
			continue // declared or already discovered / 已声明或已发现
		}
		s.register(ctx, t)
	}
}

// register registers t when the allowlist permits it, the executable is
// found and the probe (which needs the CLI's subscription login) succeeds.
// The executable is checked first and costs no process, so a node without
// the CLI pays nothing per scan.
//
// register 在白名单允许、找到可执行文件、且探测（需要该 CLI 的订阅登录）成功时注册 t。
// 先检查可执行文件，这一步不启动进程，因此没有该 CLI 的节点每轮扫描都没有开销。
func (s *Scanner) register(ctx context.Context, t target) {
	if len(s.cfg.AllowedRuntimes) > 0 && !slices.Contains(s.cfg.AllowedRuntimes, t.id) {
		return
	}
	// An installed but logged-out CLI must not run auth status every scan.
	if t.kind == runtime.KindClaude && s.cfg.Clock.Now().Before(s.nextClaudeProbe) {
		return
	}
	if !s.found(t) {
		return
	}

	cfg := runtime.Config{ID: t.id, Kind: t.kind}
	cfg.AllowUnavailable = t.kind == runtime.KindClaude && s.cfg.ClaudeRestricted != nil && s.cfg.ClaudeRestricted()
	s.cfg.Declare(cfg)
	if err := s.cfg.Manager.Add(ctx, cfg); err != nil {
		// Installed but not logged in is the usual reason; the next scan
		// retries once the owner has signed in.
		// 通常是已安装但未登录；所有者登录后，下一轮扫描会重试。
		if t.kind == runtime.KindClaude {
			s.nextClaudeProbe = s.cfg.Clock.Now().Add(cfg.Normalize().HealthInterval)
		}
		s.cfg.Undeclare(t.id)
		s.cfg.Logger.Debug("cli discovery: cli did not register",
			slog.String("id", t.id), slog.String("kind", string(t.kind)), slog.String("error", err.Error()))
		return
	}
	s.cfg.Logger.Info("auto-discovered a local "+t.label+" CLI",
		slog.String("id", t.id), slog.String("kind", string(t.kind)))
	if s.cfg.Registered != nil {
		s.cfg.Registered(cfg)
	}
}

// found reports whether t's executable is on PATH or, failing that, in
// $HOME/<homeBin>. LookPath given a path checks that file directly.
//
// found 报告 t 的可执行文件是否在 PATH 中，或退而在 $HOME/<homeBin> 中。LookPath
// 收到路径时直接检查该文件。
func (s *Scanner) found(t target) bool {
	if _, err := s.cfg.LookPath(t.executable); err == nil {
		return true
	}
	if t.homeBin == "" || s.cfg.Home == "" {
		return false
	}
	_, err := s.cfg.LookPath(filepath.Join(s.cfg.Home, t.homeBin, t.executable))
	return err == nil
}
