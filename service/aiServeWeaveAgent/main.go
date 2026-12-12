// Command aiserveweave-agent runs the node-side agent: it manages the local
// inference runtimes (Ollama, vLLM, SGLang, TensorRT-LLM, TokenSpeed,
// ComfyUI) and will dial out to the Gateway over the tunnel. The agent never
// listens on a public port.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"slices"
	"sync/atomic"
	"syscall"
	"time"

	"AIServeWeave/common/flaghelp"
	"AIServeWeave/common/metrics"
	"AIServeWeave/common/runtime"
	"AIServeWeave/common/runtime/workflow/comfyui"
	"AIServeWeave/service/aiServeWeaveAgent/admission"
	"AIServeWeave/service/aiServeWeaveAgent/agentconfig"
	"AIServeWeave/service/aiServeWeaveAgent/attachments"
	"AIServeWeave/service/aiServeWeaveAgent/comfyuimanaged"
	"AIServeWeave/service/aiServeWeaveAgent/configui"
	"AIServeWeave/service/aiServeWeaveAgent/internal/cliphase"
	"AIServeWeave/service/aiServeWeaveAgent/internal/cliterminal"
	"AIServeWeave/service/aiServeWeaveAgent/internal/localcontrol"
	"AIServeWeave/service/aiServeWeaveAgent/internal/rotatelog"
	"AIServeWeave/service/aiServeWeaveAgent/localdiscovery"
	"AIServeWeave/service/aiServeWeaveAgent/tunnel"
)

// version is reported in the tunnel handshake and to the Registry, and
// printed by -version. It is stamped at build time via
// -ldflags="-X main.version=...", see the root Dockerfile and
// scripts/build-release.sh; "dev" is what a plain `go build` produces.
//
// version 在隧道握手中上报给 Registry，也是 -version 打印的内容。构建时通过
// -ldflags="-X main.version=..." 注入，见根 Dockerfile 与
// scripts/build-release.sh；直接 `go build` 得到的就是 "dev"。
var version = "dev"

// agentUpgradePublicKeyHex is the hex-encoded Ed25519 public key (64 hex
// characters) that authenticates -agent-upgrade-manifest (STATUS.md's P2
// Agent auto-upgrade subtask 2). Stamped at build time via
// -ldflags="-X main.agentUpgradePublicKeyHex=...", the same mechanism as
// version; empty (the `go build` default) disables the feature entirely —
// agentupgrade.LoadManifest refuses to trust any manifest without a
// correctly sized public key, so a node built without this flag can never
// execute a downloaded binary no matter what a manifest file on disk says.
// The matching private key's custody is a maintainer decision this
// codebase does not make (design doc section 六): it must never be
// reachable from any Agent's runtime environment.
//
// agentUpgradePublicKeyHex 是为 -agent-upgrade-manifest 做身份验证的十六进
// 制编码 Ed25519 公钥（64 个十六进制字符，STATUS.md P2 Agent 自动升级子任
// 务二）。构建时通过 -ldflags="-X main.agentUpgradePublicKeyHex=..." 注
// 入，与 version 同一种机制；留空（`go build` 的默认值）会彻底关闭这个功
// 能——agentupgrade.LoadManifest 拒绝信任任何没有正确长度公钥的清单，因此
// 一个没带这个 flag 构建出来的节点，无论磁盘上的清单文件写了什么，都永远
// 不可能执行任何下载到的二进制。对应私钥归谁保管是本代码库不代为决定的维
// 护者裁决（设计文档第六节）：它绝不能被任何 Agent 的运行环境触及。
var agentUpgradePublicKeyHex = ""

const (
	// The service manager kills the process 25 seconds after asking it to
	// stop (TimeoutStopSec, ExitTimeOut; the Windows script waits as long), so
	// everything below counts from that moment and ends before it.
	//
	// 服务管理器在要求停止 25 秒后强制结束进程（TimeoutStopSec、ExitTimeOut；Windows 脚本
	// 等待同样长），因此以下时限都从那一刻起算，并在其之前结束。

	// tunnelDrainTimeout bounds the wait for in-flight requests to finish.
	// tunnelDrainTimeout 限定等待在途请求完成的时长。
	tunnelDrainTimeout = 18 * time.Second
	// tunnelStopTimeout additionally covers the tunnels closing once that
	// wait is over.
	// tunnelStopTimeout 还包含等待结束之后隧道关闭的时间。
	tunnelStopTimeout = 20 * time.Second
	// shutdownTimeout bounds the whole shutdown, and hardExitTimeout ends the
	// process when a stuck backend outlasts it.
	// shutdownTimeout 限定整个停止过程；卡住的后端超出它时，hardExitTimeout 结束进程。
	shutdownTimeout = 23 * time.Second
	hardExitTimeout = 24 * time.Second

	// dialTimeout and responseHeaderTimeout bound how long the agent waits to
	// reach a local backend and to see its response headers. They are set on
	// the transport rather than as http.Client.Timeout on purpose: a client
	// deadline also covers reading the body, which would truncate long-lived
	// SSE streams. Per-request deadlines come from the caller's context.
	//
	// responseHeaderTimeout is 5 minutes because a large local model may queue
	// behind another request or load from disk before its first byte.
	// responseHeaderTimeout 取 5 分钟：大模型在本机可能要排队或从磁盘加载，
	// 之后才会吐出第一个字节。
	dialTimeout           = 10 * time.Second
	responseHeaderTimeout = 5 * time.Minute
)

func main() {
	section := flaghelp.Sections(flag.CommandLine)
	section("Startup and local configuration / 启动与本地配置")
	configPath := flag.String("config", "",
		"path to a YAML config file for the gateway connection and local runtime declarations (see the agentconfig package doc); "+
			"a flag explicitly passed on the command line always overrides the same setting from this file; "+
			"if left empty, the agent looks for \""+defaultConfigPath+"\" in the working directory and loads it if present, otherwise runs on flags alone")
	environmentFile := flag.String("env-file", "", "private JSON environment file for background API/CLI settings")
	configUI := flag.Bool("config-ui", false,
		"instead of starting the agent, serve a local setup page (see -config-ui-addr) for editing -config")
	configUIAddr := flag.String("config-ui-addr", defaultConfigUIAddr,
		"loopback address the local setup page listens on; the page starts alongside the agent by default, -config-ui runs only the page")
	initConfig := flag.Bool("init-config", false, "create deployment YAML once from connection flags; never overwrite")
	checkConfig := flag.Bool("check-config", false, "validate deployment YAML and exit without networking")
	control := flag.String("control", "", "same-user local maintenance action: status, stop or reload")
	var ptyCLI string
	flag.Func("pty", "standalone local interactive terminal for `cli` (claude, codex or antigravity, Ctrl-] to close, no other flags)", func(value string) error {
		if value == "" || ptyCLI != "" {
			return errors.New("specify one CLI name")
		}
		ptyCLI = value
		return nil
	})
	showVersion := flag.Bool("version", false, "print the version and exit")

	section("Gateway connection and node identity / 网关连接与节点身份")
	opts := registerTunnelFlags()

	section("Runtime discovery / 运行时发现")
	autoDiscover := flag.Bool("auto-discover", true,
		"probe 127.0.0.1's well-known Ollama/vLLM/TensorRT-LLM/TokenSpeed/SGLang ports and register whatever answers, and register signed-in Codex, Claude Code and Antigravity CLIs found on PATH; never touches any other host")
	autoDiscoverInterval := flag.Duration("auto-discover-interval", localdiscovery.DefaultInterval,
		"how often auto-discovery looks for a newly appeared local instance")
	ollamaID := flag.String("ollama-id", "ollama", "runtime id to register the Ollama instance under")
	ollamaURL := flag.String("ollama-url", "",
		"base URL of a local Ollama instance to register, e.g. http://127.0.0.1:11434; empty registers no runtime")

	section("Concurrency, queues and resource limits / 并发、排队与资源保护")
	admOpts := registerAdmissionFlags()

	section("Logs and metrics / 日志与指标")
	logLevel := flag.String("log-level", "info", "log level: debug, info, warn, error")
	logFile := flag.String("log-file", "", "optional private log file, rotated at 10 MiB with two backups")
	metricsAddr := flag.String("metrics-addr", "127.0.0.1:9091",
		"address the Prometheus /metrics listener binds; loopback by default because the agent never listens on a public port, empty disables it")

	section("Model downloads / 模型下载")
	mpOpts := registerModelPullFlags()

	section("Managed ComfyUI / 托管 ComfyUI")
	cmOpts := registerComfyUIManagedFlags()

	section("Agent upgrades / 节点升级")
	auOpts := registerAgentUpgradeFlags()
	flag.Parse()

	if ptyCLI != "" {
		if flag.NFlag() != 1 || flag.NArg() != 0 {
			fmt.Fprintln(os.Stderr, "-pty is a standalone command and takes only a CLI name")
			os.Exit(2)
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
		err := cliterminal.Attach(ctx, ptyCLI, os.Stdin, os.Stdout)
		stop()
		if err != nil {
			fmt.Fprintln(os.Stderr, "-pty:", err)
			os.Exit(1)
		}
		return
	}

	if *showVersion {
		os.Stdout.WriteString("aiserveweave-agent " + version + "\n")
		return
	}

	if *initConfig || *checkConfig || *control != "" {
		var err error
		if *configPath == "" {
			err = errors.New("an explicit -config path is required")
		} else {
			switch {
			case *initConfig:
				err = initializeDeployment(*configPath, opts)
			case *checkConfig:
				err = checkDeployment(*configPath)
			default:
				err = controlCommand(*configPath, *control)
			}
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "agent:", err)
			os.Exit(2)
		}
		return
	}
	if *environmentFile != "" {
		if err := loadEnvironment(*environmentFile); err != nil {
			fmt.Fprintln(os.Stderr, "agent:", err)
			os.Exit(2)
		}
	}

	if *logFile != "" {
		output, err := rotatelog.Open(*logFile, 10<<20, 2)
		if err != nil {
			fmt.Fprintln(os.Stderr, "agent: cannot open log file")
			os.Exit(2)
		}
		defer output.Close()
		logOutput = output
	}

	explicit := explicitFlagNames()
	resolvedConfigPath := resolveConfigPath(*configPath, explicit["config"], defaultConfigPath)
	uiConfigPath := *configPath
	if !explicit["config"] {
		uiConfigPath = defaultConfigPath
	}

	autoConfigUI := shouldAutoOpenConfigUI(*configUI, explicit, resolvedConfigPath)

	if *configUI || autoConfigUI {
		logger, err := newLogger(*logLevel)
		if err != nil {
			os.Stderr.WriteString("agent: " + err.Error() + "\n")
			os.Exit(2)
		}
		if autoConfigUI {
			logger.Info("no -gateway and no config file found; opening the local setup page instead of running with the tunnel disabled",
				slog.String("addr", *configUIAddr), slog.String("config_path", uiConfigPath))
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if err := configui.Serve(ctx, logger, *configUIAddr, uiConfigPath, configui.Sources{}); err != nil {
			logger.Error("config setup page exited with error", slog.Any("error", err))
			os.Exit(1)
		}
		return
	}

	var declaredRuntimes []runtime.Config
	reload := reloadSource{path: resolvedConfigPath}
	if reload.path == "" {
		// The setup page may create the file after startup; a reload then
		// reads what it saved.
		// 设置页面可能在启动之后才创建这份文件；此时重新加载读取它保存的内容。
		reload.path = uiConfigPath
	}
	if resolvedConfigPath != "" {
		cfg, err := agentconfig.Load(resolvedConfigPath)
		if err != nil {
			os.Stderr.WriteString("agent: config: " + err.Error() + "\n")
			os.Exit(2)
		}
		if err := applyConfig(cfg, explicit, opts, autoDiscover, autoDiscoverInterval, metricsAddr, logLevel); err != nil {
			os.Stderr.WriteString("agent: config: " + err.Error() + "\n")
			os.Exit(2)
		}
		if err := admOpts.apply(cfg.Admission, explicit); err != nil {
			os.Stderr.WriteString("agent: config: " + err.Error() + "\n")
			os.Exit(2)
		}
		declaredRuntimes = runtimesFromConfig(cfg.Runtimes)
		reload.attachments = cfg.Attachments
	}
	if err := admOpts.validate(); err != nil {
		os.Stderr.WriteString("agent: " + err.Error() + "\n")
		os.Exit(2)
	}
	if *ollamaURL != "" {
		ollama := runtime.Config{ID: *ollamaID, Kind: runtime.KindOllama, BaseURL: *ollamaURL}
		declaredRuntimes = append(declaredRuntimes, ollama)
		reload.extra = []runtime.Config{ollama}
	}

	logger, err := newLogger(*logLevel)
	if err != nil {
		// The logger is not usable yet, so report the failure directly.
		// 日志记录器尚不可用，直接报告失败。
		os.Stderr.WriteString("agent: " + err.Error() + "\n")
		os.Exit(2)
	}

	if err := run(logger, opts, mpOpts, cmOpts, auOpts, admOpts, declaredRuntimes, reload, *ollamaURL, *autoDiscover, *autoDiscoverInterval, *metricsAddr, *configUIAddr, uiConfigPath); err != nil {
		logger.Error("agent exited with error", slog.Any("error", err))
		os.Exit(1)
	}
}

// run serves the local setup page alongside the runtime manager and tunnel
// until shutdown. An unavailable page or declared backend does not prevent
// startup; unhealthy backends are retried. Invalid configuration remains fatal.
// declaredRuntimes merges YAML declarations with -ollama-url/-ollama-id;
// model pulls use only ollamaURL, matching their local flag contract.
//
// run 同时运行本地设置页面、运行时管理器和隧道，直到关闭。
// 页面或已声明的后端暂时不可用不阻止启动；未就绪的后端会定期重试。
// 无效配置仍使启动失败。declaredRuntimes 合并 YAML 与 -ollama-url/-ollama-id
// 的声明；模型拉取仅使用 ollamaURL，保持其纯本地 flag 契约。
//
// SIGHUP, or a save from the setup page, re-reads reload's file and applies
// its runtimes: list in place (see runtimeReloader).
// SIGHUP 或设置页面保存会重新读取 reload 指向的文件，并就地应用其 runtimes: 列表
// （见 runtimeReloader）。
func run(logger *slog.Logger, opts *tunnelOptions, mpOpts *modelPullOptions, cmOpts *comfyuiManagedOptions, auOpts *agentUpgradeOptions, admOpts *admissionOptions, declaredRuntimes []runtime.Config, reload reloadSource, ollamaURL string, autoDiscover bool, autoDiscoverInterval time.Duration, metricsAddr, configUIAddr, configPath string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	finished := make(chan struct{})
	defer close(finished)

	local := newLocalDeclarations(declaredRuntimes)
	processor, err := attachments.New(reload.attachments)
	if err != nil {
		return fmt.Errorf("invalid local attachments configuration")
	}
	local.attachments = processor
	registry, err := newReloadableRegistry(local)
	if err != nil {
		return err
	}

	// One metrics registry for the node: the runtime layer and the tunnel
	// record into the same sink, which is what makes "the backend is slow"
	// and "the tunnel is slow" comparable numbers rather than two stories.
	//
	// 整个节点共用一个指标注册表：运行时层与隧道记录进同一个下沉端，这才让「后端慢」
	// 与「隧道慢」成为两个可以互相对照的数字，而不是两套说辞。
	metricsRegistry := metrics.New(tunnel.Descriptions(), comfyui.Descriptions(), admission.Descriptions(), cliphase.Descriptions())
	metricsServer := startMetricsEndpoint(logger, metricsRegistry, metricsAddr)

	deps := newDependencies(logger, metricsRegistry)
	// The quota monitor exists before any runtime and is every CLI
	// runtime's quota guard: a runtime asks it before each turn whether the
	// account is already known to refuse, answering locally instead of
	// sending the upstream a request it can only refuse, and tells it about
	// the CLI's warnings and refusals (cliusage/guard.go).
	//
	// 额度监视器先于任何运行时存在，并作为每个 CLI 运行时的额度守卫：运行时在每个回合之前
	// 询问它账户是否已知会拒绝，若是则在本地作答，而不是把只会被拒绝的请求发给上游；并把
	// CLI 的警告与拒绝告诉它（cliusage/guard.go）。
	cliUsage := newCLIUsageMonitor(declaredRuntimes, deps.Clock)
	deps.Quota = cliUsage
	// Node-wide admission samples the host from startup, so the first
	// heartbeat already carries a load figure and the gate is armed before
	// any request can arrive.
	//
	// 整机准入从启动起就采样主机，使第一次心跳就带有负载数值，且闸门在任何请求到来之前
	// 已经就位。
	admissionController := admOpts.controller(deps.Clock, metricsRegistry, logger)
	go admissionController.Run(ctx)
	manager := runtime.NewManager(registry, deps)
	defer func() {
		stop()
		cleanupCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		_ = manager.Close(cleanupCtx)
		if metricsServer != nil {
			_ = metricsServer.Close()
		}
	}()
	var activeTunnels atomic.Pointer[tunnel.Manager]
	var agentReady atomic.Bool
	var reloader atomic.Pointer[runtimeReloader]
	closeControl, err := localcontrol.Serve(ctx, configPath, localcontrol.Handlers{
		Status: func() any {
			type health struct {
				ID     string `json:"id"`
				Kind   string `json:"kind"`
				State  string `json:"state"`
				Models int    `json:"model_count"`
			}
			runtimes := make([]health, 0)
			snapshots := manager.Snapshot()
			for _, snapshot := range snapshots {
				if len(runtimes) >= 128 {
					break
				}
				runtimes = append(runtimes, health{snapshot.Descriptor.ID, string(snapshot.Descriptor.Kind), string(snapshot.State), len(snapshot.Discovery.Models)})
			}
			states := map[string]int{}
			if current := activeTunnels.Load(); current != nil {
				for _, state := range current.TunnelStates() {
					states[state.String()]++
				}
			}
			phase := "starting"
			if agentReady.Load() {
				phase = "running"
			}
			return map[string]any{"phase": phase, "pid": os.Getpid(), "version": version, "gateway_states": states, "runtimes": runtimes, "runtime_count": len(snapshots)}
		},
		Reload: func(ctx context.Context) error {
			current := reloader.Load()
			if current == nil {
				return errors.New("Agent is starting")
			}
			_, err := current.Reload(ctx)
			return err
		},
		Stop: stop,
	})
	if err != nil {
		return err
	}
	defer closeControl()
	// A stuck backend must not outlive the service stop budget.
	// 卡住的后端不得让进程超过服务停止期限。
	context.AfterFunc(ctx, func() {
		timer := time.NewTimer(hardExitTimeout)
		defer timer.Stop()
		select {
		case <-timer.C:
			os.Exit(1)
		case <-finished:
		}
	})
	usage := &usageRefresher{monitor: cliUsage, local: local, start: func() {
		if opts.enabled() {
			go cliUsage.Run(ctx, cliUsageRefreshInterval)
		}
	}}
	uiSources := configui.Sources{
		Runtimes: manager.Snapshot,
		CLIUsage: cliUsage,
		Gateway: func() configui.GatewaySnapshot {
			current := activeTunnels.Load()
			snapshot := configui.GatewaySnapshot{Enabled: opts.enabled(), Started: current != nil}
			if current != nil {
				snapshot.States = make(map[string]string)
				for endpoint, state := range current.TunnelStates() {
					snapshot.States[endpoint] = state.String()
				}
			}
			return snapshot
		},
		Reload: func(ctx context.Context) error {
			_, err := reloader.Load().Reload(ctx)
			return err
		},
	}
	uiDone := make(chan struct{})
	go func() {
		defer close(uiDone)
		if err := configui.Serve(ctx, logger, configUIAddr, configPath, uiSources); err != nil {
			logger.Error("config setup page unavailable; Agent will keep running / 配置页面不可用，Agent 继续运行", slog.Any("error", err))
		}
	}()
	defer func() {
		stop()
		<-uiDone
	}()

	configuredRuntimes := 0
	for _, rc := range declaredRuntimes {
		rc.AllowUnavailable = true
		if err := manager.Add(ctx, rc); err != nil {
			return fmt.Errorf("declared runtime %q (%s): %w", rc.ID, rc.Kind, err)
		}
		configuredRuntimes++
	}
	// Initial discovery gets the login before the first background quota query.
	// 首次启动时先让运行时探测使用登录，再开始后台额度查询。
	usage.start()
	// A runtime that is not ready yet has been logged by the Manager with its
	// reason; the Agent keeps running and retries it.
	// 尚未就绪的运行时已由 Manager 连同原因记入日志；Agent 继续运行并重试。

	// Managed ComfyUI (STATUS.md's P2 ComfyUI Managed Docker deployment,
	// subtask one boot path + subtask two's remote lifecycle actions): bring
	// the container up first, wait for its port to accept connections, then
	// register it exactly like an External instance so comfyui.Runtime's
	// existing Probe/Discover — not this block — perform the
	// ComfyUI-specific identity check. A configured Managed instance that
	// fails to start or never becomes reachable fails agent startup: the operator
	// explicitly opted into Managed mode, so a fast, visible failure beats silently
	// running a node that never serves requests. The Supervisor built here
	// is reused after boot to react to a Gateway-triggered
	// start/stop/restart (subtask two) — see startTunnel's ComfyUIManaged
	// wiring — so this sequence exists exactly once instead of once for
	// boot and once inside Supervisor.Start.
	//
	// Managed ComfyUI（STATUS.md 的 P2 ComfyUI Managed Docker 部署子任务一的启动
	// 路径 + 子任务二的远程生命周期动作）：先把容器带起来，等它的端口能接受连接，
	// 再按 External 实例同样的方式注册——真正的 ComfyUI 身份校验交给既有的
	// comfyui.Runtime 的 Probe/Discover，不是这段代码。配置了 Managed 但启动失败或
	// 从未可达时让 Agent 启动失败：运维显式选择了
	// Managed 模式，快速可见的失败好过悄悄跑一个从不服务请求的节点。这里构造的
	// Supervisor 在启动之后会被复用来响应 Gateway 触发的 start/stop/restart（子任务
	// 二，见 startTunnel 的 ComfyUIManaged 接线），因此这段顺序只存在一份，而不是启动
	// 时一份、Supervisor.Start 内部再一份。
	var comfyUIManagedSupervisor *comfyuimanaged.Supervisor
	if cmOpts.enabled() {
		spec := cmOpts.spec()
		launcher := comfyuimanaged.NewLauncher(deps.Clock, logger)
		comfyUIManagedSupervisor = comfyuimanaged.NewSupervisorWithCustomNodes(ctx, launcher, manager, spec, cmOpts.startTimeout, deps.Clock, logger,
			cmOpts.customNodesDir, cmOpts.customNodeAllowlist())
		if err := comfyUIManagedSupervisor.Start(ctx); err != nil {
			return fmt.Errorf("comfyui managed: %w", err)
		}
		configuredRuntimes++
		logger.Info("comfyui managed instance registered", slog.String("container", spec.ContainerName),
			slog.String("base_url", fmt.Sprintf("http://127.0.0.1:%d", spec.Port)))
	}

	remote := &remoteProviderSource{reload: func(ctx context.Context) error {
		_, err := reloader.Load().ReloadRemote(ctx)
		if errors.Is(err, errNoReloadSource) {
			return err
		}
		if err != nil {
			logger.Warn("some remote providers were not applied / 部分远程供应商未应用", slog.Any("error", err))
		}
		return nil
	}}
	reloader.Store(&runtimeReloader{
		path: reload.path, extra: reload.extra, local: local, manager: manager, refreshUsage: usage.refresh,
		allowed: opts.runtimeIDs(), logger: logger, current: slices.Clone(declaredRuntimes),
		remote: remote, localDeclared: slices.Clone(declaredRuntimes),
	})
	hangup := make(chan os.Signal, 1)
	signal.Notify(hangup, syscall.SIGHUP)
	defer signal.Stop(hangup)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-hangup:
				if _, err := reloader.Load().Reload(ctx); err != nil {
					logger.Error("runtime reload failed / 运行时重新加载失败", slog.Any("error", err))
				}
			}
		}
	}()

	// Beyond declaredRuntimes above, the manager starts with no instances
	// until auto-discovery (below) or the tunnel's config delivery adds
	// one.
	// 除已声明的运行时外，其他实例由后续本地发现或隧道配置添加。
	logger.Info("agent started",
		slog.Any("supported_kinds", registry.Kinds()),
		slog.Int("configured_runtimes", configuredRuntimes),
		slog.Bool("tunnel_enabled", opts.enabled()),
		slog.Bool("auto_discover", autoDiscover),
	)

	discoveryDone := startLocalDiscovery(ctx, logger, manager, local, usage.refresh, opts.runtimeIDs(), autoDiscover, autoDiscoverInterval)
	puller := newModelPuller(ctx, logger, mpOpts, ollamaURL)
	upgradeChecker := newAgentUpgradeChecker(logger, auOpts)

	tunnelErr, tunnelManager, err := startTunnel(ctx, logger, manager, deps.Metrics, opts, puller, comfyUIManagedSupervisor, upgradeChecker, cliUsage, remote, admissionController)
	if err != nil {
		return err
	}

	activeTunnels.Store(tunnelManager)
	agentReady.Store(true)

	// Whichever comes first: the operator stopping the agent, or the tunnel
	// giving up for a reason no reconnect can fix. Either way the runtimes are
	// drained the same way, so a fatal tunnel error is carried past the
	// shutdown rather than short-circuiting it.
	// 操作者停止或隧道遇到不可恢复错误时都先排空运行时，再返回可能的致命错误。
	var fatal error
	stopping := false
	select {
	case <-ctx.Done():
		stopping = true
	case err := <-tunnelErr:
		stop()
		if err != nil && !errors.Is(err, tunnel.ErrShutdownRequested) {
			logger.Error("tunnel failed permanently", slog.Any("error", err))
			fatal = err
		} else {
			logger.Info("tunnel closed; shutting down")
		}
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if stopping {
		logger.Info("shutdown signal received, draining")
		// Requests still running need the runtimes, so the tunnels go first.
		// 仍在执行的请求需要运行时，所以先排空隧道。
		waitTunnelDrain(logger, tunnelErr, tunnelStopTimeout)
	}

	select {
	case <-discoveryDone:
	case <-shutdownCtx.Done():
		return errors.New("local discovery stop deadline exceeded")
	}

	if err := manager.Close(shutdownCtx); err != nil {
		return err
	}
	// Closed after the runtimes, so a scrape landing during the drain still
	// sees the tunnel's connection state fall to zero.
	//
	// 在运行时之后关闭，这样落在排空期间的一次抓取仍能看到隧道连接状态归零。
	if metricsServer != nil {
		_ = metricsServer.Close()
	}
	if fatal != nil {
		return fatal
	}

	logger.Info("agent stopped")
	return nil
}

// waitTunnelDrain waits until the tunnels have drained and closed, or timeout.
// done is nil when no gateway is configured. Its outcome no longer matters:
// the agent is stopping either way.
//
// waitTunnelDrain 等待隧道排空并关闭，或到 timeout 为止。未配置 Gateway 时 done 为 nil。
// 结果已不重要：Agent 无论如何都在停止。
func waitTunnelDrain(logger *slog.Logger, done <-chan error, timeout time.Duration) {
	if done == nil {
		return
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		logger.Warn("tunnels did not finish draining in time; closing the runtimes anyway")
	}
}

// reloadSource is where a runtime reload reads declarations from: the config
// file, plus the -ollama-url declaration the file cannot change.
//
// reloadSource 是运行时重新加载读取声明的来源：配置文件，外加文件改变不了的
// -ollama-url 声明。
type reloadSource struct {
	attachments attachments.Config
	path        string
	extra       []runtime.Config
}

var logOutput io.Writer = os.Stdout

// newLogger returns a JSON logger at the requested level.
// newLogger 返回指定等级的 JSON 日志记录器。
func newLogger(level string) (*slog.Logger, error) {
	var lvl slog.Level
	if err := lvl.UnmarshalText([]byte(level)); err != nil {
		return nil, err
	}
	handler := slog.NewJSONHandler(logOutput, &slog.HandlerOptions{Level: lvl})
	return slog.New(handler), nil
}
