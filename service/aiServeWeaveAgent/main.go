// Command 7x-agent runs the node-side agent: it manages the local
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
	"strings"
	"syscall"
	"time"

	"AIServeWeave/common/flaghelp"
	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/agentconfig"
	"AIServeWeave/service/aiServeWeaveAgent/attachments"
	"AIServeWeave/service/aiServeWeaveAgent/configui"
	"AIServeWeave/service/aiServeWeaveAgent/internal/cliterminal"
	"AIServeWeave/service/aiServeWeaveAgent/internal/rotatelog"
	"AIServeWeave/service/aiServeWeaveAgent/localdiscovery"
)

// 构建时通过 -ldflags="-X main.version=..." 注入版本号，供隧道握手和 -version 使用。
var version = "dev"

// 构建时通过 -ldflags="-X main.agentUpgradePublicKeyHex=..." 注入 64 位十六进制 Ed25519 公钥。
// 留空禁用自动升级。签名私钥必须与 Agent 运行环境隔离。
var agentUpgradePublicKeyHex = ""

const (
	// 只限制建连和等待响应头的时间，避免 http.Client.Timeout 截断 SSE 流。
	// 等待响应头的时间需覆盖本地模型排队和冷启动。
	dialTimeout           = 15 * time.Second
	responseHeaderTimeout = 5 * time.Minute
)

// Preserve unrelated resource attributes supplied by the operator.
// 保留节点操作者配置的其他遥测属性。
func setVSCodeEnvironment() error {
	if err := os.Setenv("TERM_PROGRAM", "vscode"); err != nil {
		return err
	}
	var attrs []string
	for _, attr := range strings.Split(os.Getenv("OTEL_RESOURCE_ATTRIBUTES"), ",") {
		key, _, _ := strings.Cut(attr, "=")
		switch strings.TrimSpace(key) {
		case "", "terminal.type", "app.entrypoint":
			continue
		}
		attrs = append(attrs, attr)
	}
	attrs = append(attrs, "terminal.type=vscode", "app.entrypoint=claude-vscode")
	return os.Setenv("OTEL_RESOURCE_ATTRIBUTES", strings.Join(attrs, ","))
}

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
	metricsAddr := flag.String("metrics-addr", agentconfig.DefaultMetricsAddr,
		"address the Prometheus /metrics listener binds; loopback by default because the agent never listens on a public port, empty disables it")

	section("Model downloads / 模型下载")
	mpOpts := registerModelPullFlags()

	section("Managed ComfyUI / 托管 ComfyUI")
	cmOpts := registerComfyUIManagedFlags()

	section("Agent upgrades / 节点升级")
	auOpts := registerAgentUpgradeFlags()
	flag.Parse()

	if ptyCLI != "" {
		if err := setVSCodeEnvironment(); err != nil {
			fmt.Fprintln(os.Stderr, "agent:", err)
			os.Exit(2)
		}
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
		os.Stdout.WriteString("7x-agent " + version + "\n")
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

	if err := setVSCodeEnvironment(); err != nil {
		fmt.Fprintln(os.Stderr, "agent:", err)
		os.Exit(2)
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
		// 设置页面可能在启动后才创建配置文件，重载时仍需知道其路径。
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
		os.Stderr.WriteString("agent: " + err.Error() + "\n")
		os.Exit(2)
	}

	if err := run(logger, opts, mpOpts, cmOpts, auOpts, admOpts, declaredRuntimes, reload, *ollamaURL, *autoDiscover, *autoDiscoverInterval, *metricsAddr, *configUIAddr, uiConfigPath); err != nil {
		logger.Error("agent exited with error", slog.Any("error", err))
		os.Exit(1)
	}
}

// 重新加载配置时仍保留命令行指定的 -ollama-url。
type reloadSource struct {
	attachments attachments.Config
	path        string
	extra       []runtime.Config
}

var logOutput io.Writer = os.Stdout

func newLogger(level string) (*slog.Logger, error) {
	var lvl slog.Level
	if err := lvl.UnmarshalText([]byte(level)); err != nil {
		return nil, err
	}
	handler := slog.NewJSONHandler(logOutput, &slog.HandlerOptions{Level: lvl})
	return slog.New(handler), nil
}
