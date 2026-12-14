package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"slices"
	"sync/atomic"
	"syscall"
	"time"

	"AIServeWeave/common/metrics"
	"AIServeWeave/common/runtime"
	"AIServeWeave/common/runtime/workflow/comfyui"
	"AIServeWeave/service/aiServeWeaveAgent/admission"
	"AIServeWeave/service/aiServeWeaveAgent/attachments"
	"AIServeWeave/service/aiServeWeaveAgent/comfyuimanaged"
	"AIServeWeave/service/aiServeWeaveAgent/configui"
	"AIServeWeave/service/aiServeWeaveAgent/internal/cliphase"
	"AIServeWeave/service/aiServeWeaveAgent/internal/localcontrol"
	"AIServeWeave/service/aiServeWeaveAgent/tunnel"
)

const (
	// 各停机时限从收到停止信号起算，须在服务管理器 25 秒的强制退出期限内完成。
	tunnelDrainTimeout = 18 * time.Second
	tunnelStopTimeout  = 20 * time.Second
	shutdownTimeout    = 23 * time.Second
	hardExitTimeout    = 24 * time.Second
)

// run 允许设置页面或声明的后端暂时不可用，未就绪的后端会定期重试。配置错误会中止启动。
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

	metricsRegistry := metrics.New(tunnel.Descriptions(), comfyui.Descriptions(), admission.Descriptions(), cliphase.Descriptions())
	metricsServer := startMetricsEndpoint(logger, metricsRegistry, metricsAddr)

	deps := newDependencies(logger, metricsRegistry)
	// 所有 CLI 运行时共享额度状态，已知额度耗尽时可在本地拒绝请求。
	cliUsage := newCLIUsageMonitor(declaredRuntimes, deps.Clock, logger)
	deps.Quota = cliUsage
	// 在首次心跳和请求到达前完成主机负载采样。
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
	// 先让运行时探测使用 CLI 登录凭据，再启动后台额度查询。
	usage.start()

	// 托管 ComfyUI 启动失败时，Agent 也必须退出。后续网关启停操作复用同一个 Supervisor。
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
	// 最后关闭指标服务，让排空期间的抓取仍能看到隧道连接数归零。
	if metricsServer != nil {
		_ = metricsServer.Close()
	}
	if fatal != nil {
		return fatal
	}

	logger.Info("agent stopped")
	return nil
}

// 未配置 Gateway 时 done 为 nil。停机时只需等待隧道关闭，忽略退出结果。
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
