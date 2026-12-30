// Package svc assembles the control plane's dependencies once, at startup, and
// hands the result to the handlers.
//
// It is the only place that knows how the pieces fit together: which store
// implementation is in use, whether a cache is configured, and what signs
// session tokens. A handler receives the assembled context and makes no
// construction decisions of its own.
//
// svc 包在启动时一次性装配控制面的依赖，并把结果交给各个 handler。
//
// 它是唯一知道这些部件如何拼在一起的地方：用的是哪个 store 实现、是否配置了缓存、
// 以及由什么来签发会话令牌。handler 拿到装配好的上下文，自己不做任何构造决定。
package svc

import (
	"context"
	"errors"
	"log"
	"log/slog"
	"net/netip"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	commonmetrics "AIServeWeave/common/metrics"
	"AIServeWeave/common/pricing"
	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/agentenrollment"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/alertengine"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/auditretention"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/billing/dodo"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/billing/ezfp"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/billing/opcpay"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/cache"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/comfyeditor"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/comfyuimanagedrouter"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/config"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/fleet"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/logic"
	cpmetrics "AIServeWeave/service/aiServeWeaveControlPlane/internal/metrics"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/metricshistory"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/modelpullrouter"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/partitionmaint"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/pricecatalog"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/redeemgate"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/registryclient"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/remoteproviderrouter"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/requestlogretention"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/responseturnretention"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/revocationoutbox"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/session"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/signupcode"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/signupgate"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/store/gormstore"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/studioretention"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/token"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/usageretention"
)

// RevocationSource exposes the durable generation behind API Key cache
// invalidation.
//
// RevocationSource 暴露 API Key 缓存失效背后的持久 generation。
type RevocationSource interface {
	WatchGeneration(ctx context.Context, after int64, wait time.Duration) (int64, error)
}

// ServiceContext is everything the handlers need.
//
// ServiceContext 是各个 handler 所需要的一切。
type ServiceContext struct {
	Config config.Config
	Logic  *logic.Service
	Issuer *token.Issuer
	Cache  *cache.Verifications
	// TrustedProxies is Config.TrustedProxies, parsed.
	//
	// TrustedProxies 是解析后的 Config.TrustedProxies。
	TrustedProxies []netip.Prefix
	// Revocations supplies the generation watched by Gateway replicas.
	//
	// Revocations 提供 Gateway 副本监听的失效 generation。
	Revocations RevocationSource
	// Sessions is the authoritative server-side half of every Console JWT.
	//
	// Sessions 是每个 Console JWT 在服务端的权威部分。
	Sessions session.Store
	// Fleet aggregates the node inventory across Gateway replicas. It is nil
	// when the deployment did not configure one, and every handler that uses
	// it is mounted only in that case — so a service without an operations
	// console has no fleet endpoint at all, not an endpoint that answers
	// "not configured".
	//
	// Fleet 跨 Gateway 副本聚合节点清单。部署未配置时它为 nil，而使用它的每个 handler
	// 也只在配置了的情况下才挂载——因此一个没有运维控制台的服务，是根本没有机群端点，
	// 而不是有一个回答「未配置」的端点。
	Fleet *fleet.Aggregator

	// ModelPullRouter forwards STATUS.md's P2 model distribution subtask
	// two's per-node pull trigger and status calls to whichever Gateway
	// replica currently holds that node's connection. It is nil when the
	// deployment did not configure one, mirroring Fleet's own rule and for
	// the same reason: a deployment without it has no model-pull endpoint
	// at all, not one that answers "not configured".
	//
	// ModelPullRouter 把 STATUS.md P2 模型分发子任务二里针对单个节点的拉取
	// 触发与状态查询，转发给当前持有该节点连接的那个 Gateway 副本。部署未
	// 配置时它为 nil，与 Fleet 自己的规则相同，理由也相同：一个没有配置它的
	// 部署，是根本没有模型拉取端点，而不是有一个回答「未配置」的端点。
	ModelPullRouter *modelpullrouter.Router

	// ComfyUIManagedRouter forwards STATUS.md's P2 ComfyUI Managed Docker
	// deployment subtask two's per-node lifecycle action trigger and status
	// calls to whichever Gateway replica currently holds that node's
	// connection. It is nil when the deployment did not configure one,
	// mirroring ModelPullRouter's own rule and for the same reason.
	//
	// ComfyUIManagedRouter 把 STATUS.md P2 ComfyUI Managed Docker 部署子任务
	// 二里针对单个节点的生命周期动作触发与状态查询，转发给当前持有该节点
	// 连接的那个 Gateway 副本。部署未配置时它为 nil，与 ModelPullRouter 自己
	// 的规则相同，理由也相同。
	ComfyUIManagedRouter *comfyuimanagedrouter.Router

	// RegistryClient calls the Registry's TokenAdmin service on behalf of a
	// platform operator (STATUS.md's P01). It is nil when the deployment did
	// not configure one, and every handler that uses it is mounted only in
	// that case — mirroring Fleet's own rule, for the same reason: a
	// deployment without a platform-operator console has no node write
	// endpoint at all, not one that answers "not configured".
	//
	// RegistryClient 代表一名平台运维调用 Registry 的 TokenAdmin 服务
	// （STATUS.md 的 P01）。部署未配置时它为 nil，使用它的每个 handler 也
	// 只在配置了的情况下才挂载——与 Fleet 自己的规则相同，理由也相同：一个
	// 没有平台运维控制台的部署，是根本没有节点写端点，而不是有一个回答
	// 「未配置」的端点。
	RegistryClient *registryclient.Client

	// MetricsRegistry is this replica's process-wide common/metrics sink.
	// Never nil: main.go always constructs one, whether or not -metrics-addr
	// is configured to export it.
	//
	// MetricsRegistry 是本副本进程级的 common/metrics 汇点。永不为 nil：无论
	// 是否配置 -metrics-addr 来导出它，main.go 都会构造一个。
	MetricsRegistry *commonmetrics.Registry

	// ComfyEditor serves the embedded workflow editor and its stub backend. It
	// is nil unless Config.ComfyEditor.DistDir is set, and the editor prefix
	// then answers 404.
	//
	// ComfyEditor 提供嵌入式工作流编辑器及其桩后端。除非设置了
	// Config.ComfyEditor.DistDir，否则它为 nil，编辑器前缀此时回答 404。
	ComfyEditor *comfyeditor.Server

	// SignupGate bounds self-service sign-ups to signupgate.MaxPerHour per
	// hour. NewServiceContext always sets it; a nil gate, as tests may leave
	// it, admits every attempt.
	//
	// SignupGate 把自助注册限定为每小时 signupgate.MaxPerHour 次。NewServiceContext
	// 总会设置它；为 nil 时（测试可能如此）放行每一次尝试。
	SignupGate signupgate.Gate

	// RedeemGate bounds install-code redemptions and CA reads per minute. It
	// is nil when the AgentInstall endpoints are not served.
	//
	// RedeemGate 限定每分钟的安装码兑换与 CA 读取次数。AgentInstall 端点未提供时为 nil。
	RedeemGate redeemgate.Gate

	db          *gorm.DB
	maintenance *gorm.DB
	redisClient *redis.Client
	relayCancel context.CancelFunc
	relayDone   chan struct{}
	lagCancel   context.CancelFunc
	lagDone     chan struct{}
	// artifactStorageCancel/artifactStorageDone tear down
	// runArtifactStorageGauge (STATUS.md's A06), started unconditionally the
	// same way lagCancel/lagDone are — it only reads job_artifacts, so it
	// needs no external address to be configured.
	//
	// artifactStorageCancel/artifactStorageDone 关停 runArtifactStorageGauge
	// （STATUS.md 的 A06），与 lagCancel/lagDone 同样无条件启动——它只读取
	// job_artifacts，不需要配置任何外部地址。
	artifactStorageCancel context.CancelFunc
	artifactStorageDone   chan struct{}

	// metricsHistoryCancel/metricsHistoryDone tear down the collector and
	// retention goroutines started below, only running at all when
	// cfg.MetricsHistory.Enabled() — the same "no config, no goroutine"
	// convention Fleet and Registry already follow for their own optional
	// pieces.
	//
	// metricsHistoryCancel/metricsHistoryDone 关停下面启动的采集器与保留期
	// 清理协程，只在 cfg.MetricsHistory.Enabled() 时才会真的启动——与 Fleet、
	// Registry 自己那些可选部件遵循的"没配置就没有协程"约定相同。
	metricsHistoryCancel context.CancelFunc
	metricsHistoryDone   chan struct{}

	// requestLogRetentionCancel/requestLogRetentionDone tear down the
	// request_logs retention sweeper started below. Unlike
	// metricsHistoryCancel/metricsHistoryDone, this goroutine always starts —
	// there is no "enabled" gate, since the request_logs table always exists
	// once migrated and the internal push API that populates it is mounted
	// unconditionally whenever InternalToken is configured.
	//
	// requestLogRetentionCancel/requestLogRetentionDone 关停下面启动的
	// request_logs 保留期清理协程。与 metricsHistoryCancel/metricsHistoryDone
	// 不同，这个协程总是会启动——不存在"是否启用"的开关，因为 request_logs
	// 表只要迁移过就总是存在，而填充它的内部推送 API 只要配置了 InternalToken
	// 就无条件挂载。
	requestLogRetentionCancel context.CancelFunc
	requestLogRetentionDone   chan struct{}

	// alertEvaluatorCancel/alertEvaluatorDone tear down the alert evaluation
	// loop (STATUS.md's P09/C29) started below. Like
	// requestLogRetentionCancel/requestLogRetentionDone, this goroutine
	// always starts — it only reads metrics_history, already present in the
	// same database once migrated, so there is no "enabled" gate.
	//
	// alertEvaluatorCancel/alertEvaluatorDone 关停下面启动的告警评估循环
	// (STATUS.md 的 P09/C29)。与 requestLogRetentionCancel/
	// requestLogRetentionDone 一样，这个协程总是会启动——它只读取同一个数据库
	// 里迁移后已经存在的 metrics_history，不存在"是否启用"的开关。
	alertEvaluatorCancel context.CancelFunc
	alertEvaluatorDone   chan struct{}

	// nodeProvidersCancel/nodeProvidersDone tear down the remote provider
	// reconciler, started only when RemoteProviders is configured.
	//
	// nodeProvidersCancel/nodeProvidersDone 关停远程供应商对账循环；只有配置了
	// RemoteProviders 时才启动。
	nodeProvidersCancel context.CancelFunc
	nodeProvidersDone   chan struct{}
	// alipayCancel/alipayDone tear down the Alipay redemption recovery and
	// automatic redemption; nil unless Alipay billing is enabled.
	//
	// alipayCancel/alipayDone 关停支付宝兑换恢复与自动兑换循环；未开启支付宝计费时为 nil。
	alipayCancel context.CancelFunc
	alipayDone   chan struct{}
	// ezfpCancel/ezfpDone tear down the 易支付 payment and refund recovery;
	// nil unless 易支付 billing is enabled.
	//
	// ezfpCancel/ezfpDone 关停易支付付款与退款恢复循环；未开启易支付计费时为 nil。
	ezfpCancel context.CancelFunc
	ezfpDone   chan struct{}
	// priceCatalogCancel/priceCatalogDone tear down the price list sync;
	// nil unless billing is enabled.
	//
	// priceCatalogCancel/priceCatalogDone 关停价目表同步循环；未开启计费时为 nil。
	priceCatalogCancel context.CancelFunc
	priceCatalogDone   chan struct{}
	// usageSealCancel/usageSealDone tear down the usage ledger seal; nil
	// when billing is off.
	//
	// usageSealCancel/usageSealDone 关停用量账目的定时封账；未开启计费时为 nil。
	usageSealCancel context.CancelFunc
	usageSealDone   chan struct{}

	// RemoteProviderRouter is non-nil when RemoteProviders is configured; the
	// node provider routes are mounted only then.
	//
	// RemoteProviderRouter 在配置了 RemoteProviders 时非 nil；只有此时才挂载节点供应商路由。
	RemoteProviderRouter *remoteproviderrouter.Router

	// usageRetentionCancel/usageRetentionDone tear down the usage_records
	// retention sweeper started below (STATUS.md's P2 usage ledger). Like
	// requestLogRetentionCancel/requestLogRetentionDone, this goroutine
	// always starts — there is no "enabled" gate, since the usage_records
	// table always exists once migrated and the internal push API that
	// populates it is mounted unconditionally whenever InternalToken is
	// configured.
	//
	// usageRetentionCancel/usageRetentionDone 关停下面启动的 usage_records
	// 保留期清理协程（STATUS.md 的 P2 用量账本）。与
	// requestLogRetentionCancel/requestLogRetentionDone 一样，这个协程总是
	// 会启动——不存在"是否启用"的开关，因为 usage_records 表只要迁移过就总是
	// 存在，而填充它的内部推送 API 只要配置了 InternalToken 就无条件挂载。
	usageRetentionCancel context.CancelFunc
	usageRetentionDone   chan struct{}

	// storageUpkeepCancel/storageUpkeepDone tear down the partition
	// maintenance loop and the response_turns and audit_logs retention
	// sweepers. Like usageRetentionCancel, they always start: the tables exist
	// once migrated, whatever else is configured.
	//
	// storageUpkeepCancel/storageUpkeepDone 关停分区维护循环，以及 response_turns
	// 与 audit_logs 的保留期清理协程。与 usageRetentionCancel 一样，它们总会启动：
	// 这些表只要迁移过就存在，与其它配置无关。
	storageUpkeepCancel context.CancelFunc
	storageUpkeepDone   chan struct{}
}

// NewServiceContext connects to the database and Redis, runs the migration when
// configured to, and assembles the service.
//
// It returns an error rather than calling log.Fatal, which go-zero's own
// examples do freely: a startup failure should unwind through main, where the
// already-opened connections can be closed.
//
// NewServiceContext 连接数据库与 Redis，在配置要求时执行迁移，并完成服务装配。
//
// 它返回错误而不是调用 log.Fatal——go-zero 自己的示例大量使用后者：启动失败应当沿着
// main 回溯，好让已经打开的连接被关闭。
func NewServiceContext(ctx context.Context, cfg config.Config) (*ServiceContext, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	trustedProxies, err := config.ParseTrustedProxies(cfg.TrustedProxies)
	if err != nil {
		return nil, err
	}

	db, err := openDatabase(cfg.Database)
	if err != nil {
		return nil, err
	}

	storeOptions := []gormstore.Option{gormstore.WithMigrationTimeout(cfg.Database.MigrationTimeout)}
	var maintenanceDB *gorm.DB
	if cfg.Database.MaintenanceDSN != "" {
		maintenanceDB, err = openMaintenanceDatabase(cfg.Database)
		if err != nil {
			if pool, poolErr := db.DB(); poolErr == nil {
				_ = pool.Close()
			}
			return nil, errors.Join(errors.New("opening the partition maintenance database"), err)
		}
		storeOptions = append(storeOptions, gormstore.WithMaintenanceDB(maintenanceDB))
	}
	st := gormstore.New(db, storeOptions...)
	ready := false
	defer func() {
		if !ready {
			for _, opened := range []*gorm.DB{db, maintenanceDB} {
				if opened == nil {
					continue
				}
				if pool, err := opened.DB(); err == nil {
					_ = pool.Close()
				}
			}
		}
	}()
	if cfg.Database.AutoMigrate {
		if err := st.MigrateAll(ctx, false); err != nil {
			return nil, errors.Join(errors.New("running versioned schema migrations"), err)
		}
	} else if err := st.CheckSchema(ctx); err != nil {
		return nil, err
	}

	// Pre-create the partitions before serving. A failure is logged, not
	// fatal: every partitioned table has a catch-all partition, so writes
	// still land, and the hourly loop below retries.
	//
	// 在对外服务前预建分区。失败只记日志、不终止启动：每张分区表都有兜底分区，写入
	// 照常落地，下面每小时一次的循环会重试。
	partitionMaintainer := partitionmaint.New(st, nil, slog.Default())
	pmStartCtx, pmStartCancel := context.WithTimeout(ctx, partitionmaint.StartupTimeout)
	if err := partitionMaintainer.RunOnce(pmStartCtx); err != nil {
		slog.Error("initial partition maintenance failed; writes fall into the catch-all partition until a later pass", slog.Any("error", err))
	}
	pmStartCancel()

	redisClient := redis.NewClient(&redis.Options{Addr: cfg.Redis.Addr, Password: cfg.Redis.Password, DB: cfg.Redis.DB, ContextTimeoutEnabled: true})
	defer func() {
		if !ready {
			_ = redisClient.Close()
		}
	}()
	verifications := cache.NewWithClient(redisClient, cfg.Redis.TTL)
	if err := verifications.Ping(ctx); err != nil {
		_ = redisClient.Close()
		return nil, errors.Join(errors.New("reaching the configured Redis"), err)
	}

	clock := runtime.NewSystemClock()
	issuer, err := token.NewIssuer(cfg.Auth.AccessSecret, cfg.Auth.AccessExpire, clock)
	if err != nil {
		return nil, err
	}

	sessions := session.NewRedis(redisClient, clock)
	relay := revocationoutbox.New(st, verifications, clock)
	logicOpts := []logic.Option{logic.WithInvalidator(relay), logic.WithSessions(sessions)}
	var registryClient *registryclient.Client
	var enrollment *agentenrollment.Service
	if cfg.Registry.Enabled() {
		registryClient, err = registryclient.New(registryclient.Config{
			Addr:       cfg.Registry.Addr,
			CAFile:     cfg.Registry.CACertFile,
			AdminToken: cfg.Registry.AdminToken,
			Timeout:    cfg.Registry.Timeout,
		})
		if err != nil {
			return nil, errors.Join(errors.New("connecting to the configured Registry"), err)
		}
		logicOpts = append(logicOpts, logic.WithRegistryClient(registryClient))
		if cfg.Registry.CACertFile != "" {
			enrollment = agentenrollment.New(registryClient, cfg.Registry.CACertFile, clock)
			logicOpts = append(logicOpts, logic.WithAgentEnrollment(enrollment))
			// The operator page defaults to the addresses tenant bundles carry,
			// even with tenant nodes turned off, instead of guessing from its own host.
			//
			// 运维页默认使用商户接入包所写的地址（即使商户节点已关闭），而不是按自身域名猜测。
			if agentenrollment.ValidAddress(cfg.TenantNodes.RegistryAddr) && agentenrollment.ValidAddress(cfg.TenantNodes.GatewayAddr) {
				logicOpts = append(logicOpts, logic.WithEnrollmentAddresses(cfg.TenantNodes.RegistryAddr, cfg.TenantNodes.GatewayAddr))
			}
		}
	}
	// Active requires the Registry and its CA file, so enrollment is set
	// whenever it holds.
	//
	// Active 要求已配置 Registry 及其 CA 文件，因此它成立时 enrollment 必已设置。
	if cfg.TenantNodes.Active(cfg.Registry) && enrollment != nil {
		logicOpts = append(logicOpts, logic.WithTenantNodes(logic.TenantNodeConfig{
			Enrollment:       enrollment,
			RegistryAddr:     cfg.TenantNodes.RegistryAddr,
			GatewayAddr:      cfg.TenantNodes.GatewayAddr,
			MaxPerTenant:     cfg.TenantNodes.MaxPerTenant,
			MaxCreatesPerDay: cfg.TenantNodes.MaxCreatesPerDay,
		}))
	}
	if enrollment != nil && cfg.AgentInstall.Serving(cfg.Registry) {
		logicOpts = append(logicOpts, logic.WithAgentInstall(logic.AgentInstallConfig{
			Issuer:    enrollment,
			PublicURL: cfg.AgentInstall.PublicURL,
		}))
	}
	modelPullRouter := modelpullrouter.New(modelpullrouter.Config{
		Gateways: cfg.ModelPull.Gateways,
		Token:    cfg.ModelPull.GatewayToken,
		Timeout:  cfg.ModelPull.Timeout,
	})
	if modelPullRouter != nil {
		logicOpts = append(logicOpts, logic.WithModelPullRouter(modelPullRouter))
	}
	comfyUIManagedRouter := comfyuimanagedrouter.New(comfyuimanagedrouter.Config{
		Gateways: cfg.ComfyUIManaged.Gateways,
		Token:    cfg.ComfyUIManaged.GatewayToken,
		Timeout:  cfg.ComfyUIManaged.Timeout,
	})
	if comfyUIManagedRouter != nil {
		logicOpts = append(logicOpts, logic.WithComfyUIManagedRouter(comfyUIManagedRouter))
	}

	if cfg.AccountSales.Enabled {
		logicOpts = append(logicOpts, logic.WithAccountSales())
	}
	if cfg.Billing.Enabled {
		ledgerLocation, err := cfg.Billing.LedgerLocation()
		if err != nil {
			return nil, err
		}
		costs := make(map[logic.ClaudeAgentRoute]pricing.PriceList)
		for _, item := range cfg.Billing.ClaudeAgentCosts {
			costs[logic.ClaudeAgentRoute{NodeID: item.NodeID, RuntimeID: item.RuntimeID, Model: item.Model}] = pricing.PriceList{
				{Meter: pricing.MeterInput, PriceMicroPerM: item.Input},
				{Meter: pricing.MeterOutput, PriceMicroPerM: item.Output},
				{Meter: pricing.MeterCacheRead, PriceMicroPerM: item.CacheRead},
				{Meter: pricing.MeterCacheWrite, PriceMicroPerM: item.CacheWrite},
			}
		}
		billingCfg := logic.BillingConfig{
			ClaudeAgentCosts:   costs,
			ReturnURL:          cfg.Billing.ReturnURL,
			SignupGrantCredits: cfg.Billing.SignupGrantCredits,
			RefundWindowDays:   cfg.Billing.RefundWindowDays,
			LedgerLocation:     ledgerLocation,
		}
		if cfg.Billing.DodoConfigured() {
			provider, err := dodo.New(dodo.Config{
				APIKey:        cfg.Billing.Dodo.APIKey,
				WebhookSecret: cfg.Billing.Dodo.WebhookSecret,
				Environment:   cfg.Billing.Dodo.Environment,
			})
			if err != nil {
				return nil, errors.Join(errors.New("configuring Dodo Payments billing"), err)
			}
			billingCfg.Provider = provider
		}
		if cfg.Billing.Alipay.Enabled {
			// The key lives only in the server environment, never in the
			// config file, a log line or an error.
			// Key 只存在于服务端环境变量，从不出现在配置文件、日志或错误中。
			client, err := opcpay.New(os.Getenv(opcpay.APIKeyEnv), cfg.Billing.Alipay.BaseURL, nil)
			if err != nil {
				return nil, errors.Join(errors.New("configuring Alipay (一人付) billing"), err)
			}
			billingCfg.Alipay = &logic.AlipayConfig{
				Client: client, CreditsPerUnitMicro: cfg.Billing.Alipay.CreditsPerUnitMicro, ReturnURL: cfg.Billing.Alipay.ReturnURL,
			}
		}
		if cfg.Billing.Ezfp.Enabled {
			// The keys come from the environment through the config file's
			// placeholders, and are parsed here so a bad key fails startup.
			// 密钥经配置文件占位符来自环境变量，并在此解析，使错误的密钥让启动失败。
			client, err := ezfp.New(ezfp.Config{
				PID:        strconv.FormatInt(cfg.Billing.Ezfp.PID, 10),
				PrivateKey: cfg.Billing.Ezfp.PrivateKey,
				PublicKey:  cfg.Billing.Ezfp.PublicKey,
				BaseURL:    cfg.Billing.Ezfp.BaseURL,
			})
			if err != nil {
				return nil, errors.Join(errors.New("configuring 易支付 (EZFP) billing"), err)
			}
			billingCfg.Ezfp = &logic.EzfpConfig{
				Client: client, Types: cfg.Billing.Ezfp.PayTypes(),
				NotifyURL: cfg.Billing.Ezfp.NotifyURL, ReturnURL: cfg.Billing.Ezfp.ReturnURL,
			}
		}
		logicOpts = append(logicOpts, logic.WithBilling(billingCfg))
		catalogURL := cfg.Billing.PriceCatalog.URL
		if catalogURL == "" {
			catalogURL = pricecatalog.DefaultURL
		}
		logicOpts = append(logicOpts, logic.WithPriceCatalog(logic.PriceCatalogConfig{
			Remote:           pricecatalog.HTTPSource{URL: catalogURL},
			Embedded:         pricecatalog.Embedded(),
			RefreshInterval:  cfg.Billing.PriceCatalog.RefreshInterval,
			MaxChangePercent: cfg.Billing.PriceCatalog.AutoApplyMaxChangePercent,
		}))
	}

	var remoteProviderRouter *remoteproviderrouter.Router
	if cfg.RemoteProviders.Enabled() {
		var secrets *logic.ProviderSecrets
		var err error
		if cfg.RemoteProviders.MasterKey != "" {
			secrets, err = logic.ParseProviderSecrets(cfg.RemoteProviders.MasterKey)
		} else {
			secrets, err = logic.LoadProviderSecrets(cfg.RemoteProviders.MasterKeyFile)
		}
		if err != nil {
			return nil, err
		}
		remoteProviderRouter = remoteproviderrouter.New(remoteproviderrouter.Config{
			Gateways: cfg.RemoteProviders.Gateways,
			Token:    cfg.RemoteProviders.GatewayToken,
			Timeout:  cfg.RemoteProviders.Timeout,
		})
		logicOpts = append(logicOpts, logic.WithNodeProviders(logic.NodeProviderConfig{
			Router: remoteProviderRouter, Secrets: secrets, Logger: slog.Default(),
		}))
	}

	// Tenant storage and Ark keys are always on. A deployment that sets no
	// master key gets one derived from Auth.AccessSecret.
	// 租户存储与方舟 Key 始终开启。未设置主密钥的部署使用从 Auth.AccessSecret 派生的密钥。
	tenantStorageSecrets, err := featureSecrets(cfg.TenantStorage.MasterKey, cfg.TenantStorage.MasterKeyFile,
		cfg.Auth.AccessSecret, tenantStorageKeyInfo)
	if err != nil {
		return nil, errors.Join(errors.New("TenantStorage master key"), err)
	}
	logicOpts = append(logicOpts, logic.WithTenantStorage(logic.TenantStorageConfig{
		Secrets: tenantStorageSecrets, AllowPrivateEndpoints: cfg.TenantStorage.AllowPrivateEndpoints, Logger: slog.Default(),
	}))

	arkSecrets, err := featureSecrets(cfg.Ark.MasterKey, cfg.Ark.MasterKeyFile, cfg.Auth.AccessSecret, arkKeyInfo)
	if err != nil {
		return nil, errors.Join(errors.New("Ark master key"), err)
	}
	logicOpts = append(logicOpts, logic.WithArk(logic.ArkConfig{Secrets: arkSecrets, Logger: slog.Default()}))

	// Platform email is always on: an operator saves how mail is sent, and
	// sign-up asks for a mailed code while those settings are enabled. The
	// secrets are sealed with a key derived from Auth.AccessSecret.
	// 平台邮件始终开启：运维保存发信方式，设置启用时注册要求邮件验证码。密钥以从
	// Auth.AccessSecret 派生的密钥加密。
	emailSecrets, err := featureSecrets("", "", cfg.Auth.AccessSecret, emailKeyInfo)
	if err != nil {
		return nil, errors.Join(errors.New("email master key"), err)
	}
	logicOpts = append(logicOpts, logic.WithEmail(logic.EmailConfig{Secrets: emailSecrets, Codes: signupcode.NewRedis(redisClient, clock)}))

	svcLogic := logic.New(st, clock, logicOpts...)
	// Compiled-in API reference pages are inserted or refreshed on every
	// start, never overwriting a page an operator has edited. A failure here
	// is a broken seed or an unreachable table, both of which a deployment
	// must see before it serves.
	//
	// 每次启动都会插入或刷新编译内置的 API 参考页面，从不覆盖运维编辑过的页面。这里
	// 失败意味着种子损坏或表不可用，两者都必须在部署开始提供服务之前被看见。
	if _, err := svcLogic.SyncAPIDocSeeds(ctx); err != nil {
		return nil, errors.Join(errors.New("syncing compiled-in API doc seeds"), err)
	}

	// The editor is checked before any background loop starts, so a bad
	// DistDir fails start-up without leaving goroutines behind.
	// 编辑器在任何后台循环启动之前检查，DistDir 有误时启动失败，不会留下协程。
	var editor *comfyeditor.Server
	if cfg.ComfyEditor.DistDir != "" {
		if editor, err = comfyeditor.New(cfg.ComfyEditor.DistDir); err != nil {
			return nil, err
		}
	}

	metricsRegistry := commonmetrics.New(cpmetrics.Descriptions())

	relayCtx, relayCancel := context.WithCancel(ctx)
	relayDone := make(chan struct{})
	go func() { defer close(relayDone); relay.Run(relayCtx) }()

	lagCtx, lagCancel := context.WithCancel(ctx)
	lagDone := make(chan struct{})
	go func() { defer close(lagDone); runOutboxLagGauge(lagCtx, st, metricsRegistry) }()

	artifactStorageCtx, artifactStorageCancel := context.WithCancel(ctx)
	artifactStorageDone := make(chan struct{})
	go func() {
		defer close(artifactStorageDone)
		runArtifactStorageGauge(artifactStorageCtx, st, metricsRegistry)
	}()

	var nodeProvidersCancel context.CancelFunc
	var nodeProvidersDone chan struct{}
	if remoteProviderRouter != nil {
		npCtx, npCancel := context.WithCancel(ctx)
		nodeProvidersCancel, nodeProvidersDone = npCancel, make(chan struct{})
		go func() {
			defer close(nodeProvidersDone)
			svcLogic.RunNodeProviderReconciler(npCtx, cfg.RemoteProviders.ReconcileInterval)
		}()
	}

	var alipayCancel context.CancelFunc
	var alipayDone chan struct{}
	if cfg.Billing.Enabled && cfg.Billing.Alipay.Enabled {
		apCtx, apCancel := context.WithCancel(ctx)
		alipayCancel, alipayDone = apCancel, make(chan struct{})
		go func() {
			defer close(alipayDone)
			var loops sync.WaitGroup
			loops.Go(func() { svcLogic.RunAlipayRecovery(apCtx, alipayRecoveryInterval) })
			loops.Go(func() { svcLogic.RunAlipayAutoRedeem(apCtx, alipayAutoRedeemInterval) })
			loops.Wait()
		}()
	}

	var ezfpCancel context.CancelFunc
	var ezfpDone chan struct{}
	if cfg.Billing.Enabled && cfg.Billing.Ezfp.Enabled {
		epCtx, epCancel := context.WithCancel(ctx)
		ezfpCancel, ezfpDone = epCancel, make(chan struct{})
		go func() {
			defer close(ezfpDone)
			svcLogic.RunEzfpRecovery(epCtx, ezfpRecoveryInterval)
		}()
	}

	var usageSealCancel context.CancelFunc
	var usageSealDone chan struct{}
	if cfg.Billing.Enabled {
		usCtx, usCancel := context.WithCancel(ctx)
		usageSealCancel, usageSealDone = usCancel, make(chan struct{})
		go func() {
			defer close(usageSealDone)
			svcLogic.RunUsageLedgerSeal(usCtx)
		}()
	}
	var priceCatalogCancel context.CancelFunc
	var priceCatalogDone chan struct{}
	if cfg.Billing.Enabled {
		pcCtx, pcCancel := context.WithCancel(ctx)
		priceCatalogCancel, priceCatalogDone = pcCancel, make(chan struct{})
		go func() {
			defer close(priceCatalogDone)
			svcLogic.RunPriceCatalogSync(pcCtx)
		}()
	}

	var metricsHistoryCancel context.CancelFunc
	var metricsHistoryDone chan struct{}
	if cfg.MetricsHistory.Enabled() {
		collector := metricshistory.New(metricshistory.Config{
			GatewayAddrs: cfg.MetricsHistory.GatewayAddrs,
			RegistryAddr: cfg.MetricsHistory.RegistryAddr,
			Interval:     cfg.MetricsHistory.Interval,
			Store:        st,
		})
		retention := metricshistory.NewRetention(st, cfg.MetricsHistory.Retention, nil, nil)

		mhCtx, mhCancel := context.WithCancel(ctx)
		mhDone := make(chan struct{})
		go func() {
			defer close(mhDone)
			var wg sync.WaitGroup
			wg.Add(2)
			go func() { defer wg.Done(); collector.Run(mhCtx) }()
			go func() { defer wg.Done(); retention.Run(mhCtx, metricsHistoryRetentionInterval) }()
			wg.Wait()
		}()
		metricsHistoryCancel = mhCancel
		metricsHistoryDone = mhDone
	}

	requestLogRetention := cfg.RequestLogRetention
	if requestLogRetention <= 0 {
		requestLogRetention = config.DefaultRequestLogRetention
	}
	rlCtx, rlCancel := context.WithCancel(ctx)
	rlDone := make(chan struct{})
	go func() {
		defer close(rlDone)
		requestlogretention.New(st, requestLogRetention, nil, nil).Run(rlCtx, requestLogRetentionInterval)
	}()

	alertInterval := cfg.AlertEvaluationInterval
	if alertInterval <= 0 {
		alertInterval = config.DefaultAlertEvaluationInterval
	}
	aeCtx, aeCancel := context.WithCancel(ctx)
	aeDone := make(chan struct{})
	go func() {
		defer close(aeDone)
		evaluator := alertengine.New(st, alertengine.NewSender(nil, nil), nil, nil)
		evaluator.Run(aeCtx, alertInterval)
	}()

	usageRecordRetention := cfg.UsageRecordRetention
	if usageRecordRetention <= 0 {
		usageRecordRetention = config.DefaultUsageRecordRetention
	}
	urCtx, urCancel := context.WithCancel(ctx)
	urDone := make(chan struct{})
	go func() {
		defer close(urDone)
		usageretention.New(st, usageRecordRetention, nil, nil).Run(urCtx, usageRecordRetentionInterval)
	}()

	responseTurnRetention := cfg.ResponseTurnRetention
	if responseTurnRetention <= 0 {
		responseTurnRetention = config.DefaultResponseTurnRetention
	}
	auditLogRetention := cfg.AuditLogRetention
	if auditLogRetention <= 0 {
		auditLogRetention = config.DefaultAuditLogRetention
	}
	studioRunRetention := cfg.StudioRunRetention
	if studioRunRetention <= 0 {
		studioRunRetention = config.DefaultStudioRunRetention
	}
	studioCollabRetention := cfg.StudioCollabRetention
	if studioCollabRetention <= 0 {
		studioCollabRetention = config.DefaultStudioCollabRetention
	}
	studioRetention := studioretention.New(st, studioretention.Config{
		Runs: studioRunRetention, Conversations: cfg.StudioConversationRetention, CollabRooms: studioCollabRetention,
	}, nil, slog.Default())
	suCtx, suCancel := context.WithCancel(ctx)
	suDone := make(chan struct{})
	go func() {
		defer close(suDone)
		var wg sync.WaitGroup
		wg.Add(4)
		go func() { defer wg.Done(); partitionMaintainer.Run(suCtx, partitionmaint.Interval) }()
		go func() { defer wg.Done(); studioRetention.Run(suCtx, requestLogRetentionInterval) }()
		go func() {
			defer wg.Done()
			responseturnretention.New(st, responseTurnRetention, nil, slog.Default()).Run(suCtx, requestLogRetentionInterval)
		}()
		go func() {
			defer wg.Done()
			auditretention.New(st, auditLogRetention, nil, slog.Default()).Run(suCtx, usageRecordRetentionInterval)
		}()
		wg.Wait()
	}()

	signupGate := signupgate.NewRedis(redisClient, clock, signupgate.MaxPerHour)

	var redeemGate redeemgate.Gate
	if enrollment != nil && cfg.AgentInstall.Serving(cfg.Registry) {
		redeemGate = redeemgate.NewRedis(redisClient, clock, cfg.AgentInstall.RedeemLimit())
	}

	ready = true
	return &ServiceContext{
		TrustedProxies: trustedProxies,
		SignupGate:     signupGate,
		RedeemGate:     redeemGate,
		ComfyEditor:    editor,
		Config:         cfg,
		Logic:          svcLogic,
		Issuer:         issuer,
		Cache:          verifications,
		Revocations:    verifications,
		Sessions:       sessions,
		Fleet: fleet.New(fleet.Config{
			Gateways: cfg.Fleet.Gateways,
			Token:    cfg.Fleet.GatewayToken,
			Timeout:  cfg.Fleet.Timeout,
			Clock:    clock,
		}),
		ModelPullRouter:           modelPullRouter,
		ComfyUIManagedRouter:      comfyUIManagedRouter,
		RegistryClient:            registryClient,
		MetricsRegistry:           metricsRegistry,
		db:                        db,
		maintenance:               maintenanceDB,
		redisClient:               redisClient,
		relayCancel:               relayCancel,
		relayDone:                 relayDone,
		lagCancel:                 lagCancel,
		lagDone:                   lagDone,
		artifactStorageCancel:     artifactStorageCancel,
		artifactStorageDone:       artifactStorageDone,
		metricsHistoryCancel:      metricsHistoryCancel,
		metricsHistoryDone:        metricsHistoryDone,
		requestLogRetentionCancel: rlCancel,
		requestLogRetentionDone:   rlDone,
		alertEvaluatorCancel:      aeCancel,
		alertEvaluatorDone:        aeDone,
		nodeProvidersCancel:       nodeProvidersCancel,
		nodeProvidersDone:         nodeProvidersDone,
		alipayCancel:              alipayCancel,
		alipayDone:                alipayDone,
		ezfpCancel:                ezfpCancel,
		ezfpDone:                  ezfpDone,
		priceCatalogCancel:        priceCatalogCancel,
		priceCatalogDone:          priceCatalogDone,
		usageSealCancel:           usageSealCancel,
		usageSealDone:             usageSealDone,
		RemoteProviderRouter:      remoteProviderRouter,
		usageRetentionCancel:      urCancel,
		usageRetentionDone:        urDone,
		storageUpkeepCancel:       suCancel,
		storageUpkeepDone:         suDone,
	}, nil
}

// metricsHistoryRetentionInterval is how often the metrics-history retention
// sweeper runs. Hourly, like every retention sweeper: a pass over a
// partitioned table is a catalog read and, about once a day, a partition
// drop, so it is cheap; and a 24-hour ticker restarted with every deploy
// could never fire on a service redeployed daily.
//
// metricsHistoryRetentionInterval 是指标历史保留期清理协程的运行频率。与所有保留期
// 清理协程一样每小时一次：对分区表的一轮清理只是一次目录读取，外加大约每天一次的删分区，
// 代价很低；而每次部署都会重置的 24 小时定时器，在每天重新部署的服务上永远不会触发。
const metricsHistoryRetentionInterval = time.Hour

// requestLogRetentionInterval is how often the request-log (and response-turn)
// retention sweepers run — hourly, for metricsHistoryRetentionInterval's
// reasons.
//
// requestLogRetentionInterval 是 request_logs（以及 response_turns）保留期清理协程的
// 运行频率——每小时一次，理由与 metricsHistoryRetentionInterval 相同。
const requestLogRetentionInterval = time.Hour

// alipayRecoveryInterval is how often pending Alipay redemptions are resumed.
// Each pass makes at most a few 一人付 calls, well under its rate limit.
//
// alipayRecoveryInterval 是恢复待确认支付宝兑换的间隔。每轮最多几次一人付调用，远低于其限流。
const alipayRecoveryInterval = time.Minute

// alipayAutoRedeemInterval is how often quota bought for credits is looked
// for and redeemed. A round reads at most a handful of tenants.
//
// alipayAutoRedeemInterval 是查找并自动兑换为美元购买的额度的间隔。每轮至多读取少数几个租户。
const alipayAutoRedeemInterval = 20 * time.Second

// ezfpRecoveryInterval is how often pending 易支付 orders and processing
// refunds are checked. Each pass makes at most a few dozen queries.
//
// ezfpRecoveryInterval 是检查待付款易支付订单与处理中退款的间隔。每轮至多几十次查询。
const ezfpRecoveryInterval = time.Minute

// usageRecordRetentionInterval is how often the usage-record (and audit-log)
// retention sweepers run — hourly, for metricsHistoryRetentionInterval's
// reasons.
//
// usageRecordRetentionInterval 是 usage_records（以及 audit_logs）保留期清理协程的
// 运行频率——每小时一次，理由与 metricsHistoryRetentionInterval 相同。
const usageRecordRetentionInterval = time.Hour

// outboxLagStore is the read the outbox-lag gauge needs — a subset of
// *gormstore.Store, named here so the poller does not depend on the whole
// concrete store type.
//
// outboxLagStore 是滞后量表所需要的那次读取——*gormstore.Store 的一个子集，在
// 此单独命名，好让这个轮询器不依赖整个具体的 store 类型。
type outboxLagStore interface {
	RevocationOutboxLag(ctx context.Context) (generation, delivered int64, err error)
}

// outboxLagPollInterval is how often runOutboxLagGauge refreshes the gauge. A
// point-in-time gauge does not need to track every single generation bump —
// it only has to be fresh enough that an operator staring at the C27 chart
// sees a stuck relay within a few intervals, not immediately.
//
// outboxLagPollInterval 是 runOutboxLagGauge 刷新量表的频率。一个瞬时量表不需要
// 追踪每一次 generation 的递增——只需要新鲜到让盯着 C27 图表的运维在几个周期内
// 发现一个卡住的中继，而不必立刻发现。
const outboxLagPollInterval = 5 * time.Second

// runOutboxLagGauge sets controlplane_revocation_outbox_lag to
// generation - delivered_generation once per outboxLagPollInterval, until ctx
// is done. A read failure is logged and skipped rather than treated as a
// zero lag — reporting "caught up" on a database error would hide the very
// condition an operator relies on this gauge to catch.
//
// runOutboxLagGauge 每隔一个 outboxLagPollInterval 把
// controlplane_revocation_outbox_lag 设为 generation - delivered_generation，
// 直到 ctx 结束。读取失败只记日志并跳过，而不是当作零滞后处理——把一次数据库
// 错误报告成"已追上"，恰好会掩盖运维依赖这个量表去发现的那种状况。
func runOutboxLagGauge(ctx context.Context, st outboxLagStore, registry *commonmetrics.Registry) {
	ticker := time.NewTicker(outboxLagPollInterval)
	defer ticker.Stop()
	for {
		generation, delivered, err := st.RevocationOutboxLag(ctx)
		if err != nil {
			slog.Warn("outbox lag gauge read failed", slog.Any("error", err))
		} else {
			registry.Gauge(cpmetrics.MetricOutboxLagGeneration, nil).Set(float64(generation - delivered))
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// artifactStorageStore is the read the artifact-storage gauge needs
// (STATUS.md's A06), named separately from outboxLagStore for the same
// reason that one is named separately from the whole store type: a poller
// should depend on exactly the one method it calls.
//
// artifactStorageStore 是产物存储量表所需要的那次读取（STATUS.md 的 A06），
// 与 outboxLagStore 分开命名的理由相同：一个轮询器应当只依赖它调用的那一个
// 方法。
type artifactStorageStore interface {
	SumArtifactStorageBytes(ctx context.Context) (int64, error)
}

// artifactStoragePollInterval is deliberately much slower than
// outboxLagPollInterval. The SUM scans job_artifacts (storage_key is
// VARCHAR(1024), too wide for a covering index) on every replica, and the
// gauge only describes slowly changing object-storage usage that nothing in
// the repository alerts or acts on, so minute-level freshness is enough.
//
// artifactStoragePollInterval 刻意比 outboxLagPollInterval 慢得多。这次 SUM 会在每个
// 副本上扫描 job_artifacts（storage_key 是 VARCHAR(1024)，对覆盖索引来说太宽），而
// 该量表只描述变化缓慢的对象存储用量，仓库内没有任何告警或逻辑依赖它，分钟级新鲜度
// 就够了。
const artifactStoragePollInterval = 60 * time.Second

// runArtifactStorageGauge sets controlplane_artifact_storage_bytes to the
// current SUM(size_bytes) over job_artifacts rows whose bytes actually
// reached object storage, once per artifactStoragePollInterval, until ctx is
// done. It runs unconditionally, the same as runOutboxLagGauge: it reads
// only job_artifacts, which already exists whether or not any deployment
// feature that touches it is configured (STATUS.md's A06).
//
// runArtifactStorageGauge 每隔一个 artifactStoragePollInterval，把
// controlplane_artifact_storage_bytes 设为 job_artifacts 中字节确已抵达对象
// 存储的行上 SUM(size_bytes) 的当前值，直到 ctx 结束。它与 runOutboxLagGauge
// 同样无条件运行：它只读取 job_artifacts，无论触及它的哪项部署功能是否配置，
// 这张表本就存在（STATUS.md 的 A06）。
func runArtifactStorageGauge(ctx context.Context, st artifactStorageStore, registry *commonmetrics.Registry) {
	ticker := time.NewTicker(artifactStoragePollInterval)
	defer ticker.Stop()
	for {
		total, err := st.SumArtifactStorageBytes(ctx)
		if err != nil {
			slog.Warn("artifact storage gauge read failed", slog.Any("error", err))
		} else {
			registry.Gauge(cpmetrics.MetricArtifactStorageBytes, nil).Set(float64(total))
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Close releases the database and cache connections.
//
// Close 释放数据库与缓存连接。
func (s *ServiceContext) Close() error {
	if s.relayCancel != nil {
		s.relayCancel()
		<-s.relayDone
	}
	if s.lagCancel != nil {
		s.lagCancel()
		<-s.lagDone
	}
	if s.artifactStorageCancel != nil {
		s.artifactStorageCancel()
		<-s.artifactStorageDone
	}
	if s.metricsHistoryCancel != nil {
		s.metricsHistoryCancel()
		<-s.metricsHistoryDone
	}
	if s.requestLogRetentionCancel != nil {
		s.requestLogRetentionCancel()
		<-s.requestLogRetentionDone
	}
	if s.alertEvaluatorCancel != nil {
		s.alertEvaluatorCancel()
		<-s.alertEvaluatorDone
	}
	if s.alipayCancel != nil {
		s.alipayCancel()
		<-s.alipayDone
	}
	if s.ezfpCancel != nil {
		s.ezfpCancel()
		<-s.ezfpDone
	}
	if s.usageSealCancel != nil {
		s.usageSealCancel()
		<-s.usageSealDone
	}
	if s.priceCatalogCancel != nil {
		s.priceCatalogCancel()
		<-s.priceCatalogDone
	}
	if s.nodeProvidersCancel != nil {
		s.nodeProvidersCancel()
		<-s.nodeProvidersDone
	}
	if s.usageRetentionCancel != nil {
		s.usageRetentionCancel()
		<-s.usageRetentionDone
	}
	if s.storageUpkeepCancel != nil {
		s.storageUpkeepCancel()
		<-s.storageUpkeepDone
	}
	var errs []error
	if err := s.Cache.Close(); err != nil {
		errs = append(errs, err)
	}
	if s.redisClient != nil {
		if err := s.redisClient.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if s.RegistryClient != nil {
		if err := s.RegistryClient.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	for _, opened := range []*gorm.DB{s.db, s.maintenance} {
		if opened == nil {
			continue
		}
		sqlDB, err := opened.DB()
		if err != nil {
			errs = append(errs, err)
		} else if err := sqlDB.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// CacheEnabled reports whether a verification cache is configured, so startup
// can say so in the log rather than leaving an operator to infer it from
// database load.
//
// CacheEnabled 报告是否配置了校验缓存，好让启动日志把它写出来，而不是留给运维从数据库
// 负载里去推断。
func (s *ServiceContext) CacheEnabled() bool { return s.Cache != nil }

// dialector returns the gorm driver for the configured engine.
//
// An unknown driver is an error rather than a silent fallback to PostgreSQL: a
// typo in this field would otherwise point the service at the wrong engine and
// fail later, with a DSN parse error that names neither the field nor the typo.
//
// dialector 返回所配置引擎对应的 gorm 驱动。
//
// 未知的驱动是错误，而不是悄悄回退到 PostgreSQL：否则这个字段里的一个笔误会让服务
// 指向错误的引擎，并在之后以一个既不提字段名、也不提笔误的 DSN 解析错误失败。
func dialector(cfg config.DatabaseConf) (gorm.Dialector, error) {
	switch cfg.Driver {
	case config.DriverPostgres, "":
		return postgres.Open(cfg.DSN), nil
	case config.DriverMySQL:
		return mysql.Open(cfg.DSN), nil
	default:
		return nil, errors.New("config: unknown Database.Driver " + cfg.Driver + "; want postgres or mysql")
	}
}

// openMaintenanceDatabase opens the small pool partition DDL runs on when the
// runtime account has no DDL rights. Maintenance and retention hold at most
// one connection at a time, so two is plenty.
//
// openMaintenanceDatabase 打开运行账号没有 DDL 权限时执行分区 DDL 的小连接池。维护与
// 保留期清理同一时刻最多占用一个连接，两个足够。
func openMaintenanceDatabase(cfg config.DatabaseConf) (*gorm.DB, error) {
	cfg.DSN = cfg.MaintenanceDSN
	cfg.MaxOpenConns, cfg.MaxIdleConns = 2, 1
	return openDatabase(cfg)
}

// openDatabase opens the connection pool with explicit bounds.
//
// openDatabase 打开连接池，并设置明确的上限。
func openDatabase(cfg config.DatabaseConf) (*gorm.DB, error) {
	driver, err := dialector(cfg)
	if err != nil {
		return nil, err
	}
	db, err := gorm.Open(driver, &gorm.Config{
		// gorm's default logger prints every statement to stdout at info
		// level. This service logs through go-zero, and a second logger
		// writing SQL — including the parameters of a key lookup — straight
		// to stdout is both noise and a disclosure.
		//
		// gorm 默认的 logger 会以 info 级别把每条语句打到 stdout。本服务通过 go-zero
		// 记日志，而第二个 logger 把 SQL——包括一次 key 查询的参数——直接写到 stdout，
		// 既是噪音也是泄漏。
		Logger: gormlogger.New(log.Default(), gormlogger.Config{
			SlowThreshold:             200 * time.Millisecond,
			LogLevel:                  gormlogger.Warn,
			IgnoreRecordNotFoundError: true,
			ParameterizedQueries:      true,
		}),
		// TranslateError is what turns a driver-specific unique-violation into
		// gorm.ErrDuplicatedKey. Without it, gormstore.translate cannot tell a
		// duplicate email from an unreachable database, and both would surface
		// to the caller as an internal error.
		//
		// TranslateError 负责把驱动特有的唯一约束冲突转换成 gorm.ErrDuplicatedKey。
		// 没有它，gormstore.translate 就分不清「email 重复」与「数据库不可达」，而
		// 两者都会以内部错误的形式呈现给调用方。
		TranslateError: true,
	})
	if err != nil {
		return nil, err
	}

	sqlDB, err := db.DB()
	if err != nil {
		return nil, err
	}
	sqlDB.SetMaxOpenConns(cfg.MaxOpenConns)
	sqlDB.SetMaxIdleConns(cfg.MaxIdleConns)
	sqlDB.SetConnMaxLifetime(cfg.ConnMaxLifetime)
	return db, nil
}
