// Package config is the control plane's configuration, loaded from a YAML
// file by go-zero's conf loader.
//
// This service is the first in the repository to take a configuration file
// rather than flags. That is deliberate and does not set a precedent for the
// data plane: the control plane carries a database DSN, a Redis address and
// two secrets, and flags for those mean credentials in a process listing.
// Agent and Gateway keep their flags — they have few knobs and no secrets
// beyond file paths.
//
// config 包是控制面的配置，由 go-zero 的 conf 加载器从 YAML 文件读入。
//
// 本服务是仓库中第一个使用配置文件而非 flag 的服务。这是有意为之，且不构成数据面的
// 先例：控制面要携带数据库 DSN、Redis 地址与两个密钥，把这些放进 flag 就意味着凭据
// 出现在进程列表里。Agent 与 Gateway 保持用 flag——它们旋钮很少，除文件路径外也没有
// 秘密。
package config

import (
	"errors"
	"fmt"
	"math"
	"net/netip"
	"net/url"
	"strings"
	"time"
	// Billing.LedgerTimezone must resolve on images without zoneinfo.
	// 镜像里没有 zoneinfo 时，Billing.LedgerTimezone 也必须能解析。
	_ "time/tzdata"

	"github.com/zeromicro/go-zero/rest"

	"AIServeWeave/common/quota"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/agentenrollment"
)

// Config is the whole of this service's configuration.
//
// Config 是本服务配置的全部。
type Config struct {
	rest.RestConf

	// Database is the control-plane database.
	//
	// Database 是控制面数据库。
	Database DatabaseConf

	// Redis stores revocable Console sessions and also caches key verifications
	// for the Gateway. It is required because accepting a JWT without checking
	// its server-side session would silently disable revocation.
	//
	// Redis 存储可吊销的 Console 会话，也为 Gateway 缓存 key 校验结果。它是必需的，
	// 因为只接受 JWT 而不检查服务端会话，会悄悄关闭吊销能力。
	Redis RedisConf `json:",optional"`

	// Auth configures the Console's session tokens.
	//
	// Auth 配置 Console 的会话令牌。
	Auth AuthConf

	// InternalToken authenticates the Gateway to this service's internal
	// verification endpoint. It is a shared secret rather than mTLS because
	// the Gateway already dials this service over the cluster's own network;
	// the service README records what would justify upgrading it.
	//
	// InternalToken 用于 Gateway 向本服务的内部校验端点表明身份。之所以用共享密钥
	// 而不是 mTLS，是因为 Gateway 本就在集群自有网络内访问本服务；服务 README 记录了
	// 什么情况下值得把它升级。
	InternalToken string

	// BootstrapToken authorizes operator-driven tenant creation, an operation
	// with no signed-in user behind it. It stays required even when Signup is
	// enabled: it is how an operator creates a tenant on a deployment that
	// keeps self-service sign-up off, and how one bypasses Signup's hourly
	// bound.
	//
	// BootstrapToken 授权由运维发起的租户创建，那是一个背后没有已登录用户的操作。即使
	// 开启了 Signup 它也仍然必填：在关闭自助注册的部署上，运维靠它创建租户；需要绕过
	// Signup 的每小时上限时，也靠它。
	BootstrapToken string

	// Fleet configures the operator inventory: which Gateway replicas to ask
	// about connected nodes, and the two secrets involved. It is optional,
	// and leaving it out is the ordinary case — a deployment that does not
	// run an operations console has no reason to let this service reach into
	// the data plane at all.
	//
	// Fleet 配置运维清单：向哪些 Gateway 副本询问已连接的节点，以及所涉及的两个密钥。
	// 它是可选的，且省略它才是常态——一个不运行运维控制台的部署，没有任何理由让本服务
	// 去够数据面。
	Fleet FleetConf `json:",optional"`

	// ModelPull configures forwarding STATUS.md's P2 model distribution
	// subtask two's per-node pull trigger and status calls to whichever
	// Gateway replica currently holds that node's connection. It is
	// optional and independent of Fleet — a deployment can trigger model
	// pulls without ever configuring the read-only fleet inventory, and the
	// two point at different Gateway listeners with different tokens.
	//
	// ModelPull 配置把 STATUS.md P2 模型分发子任务二里针对单个节点的拉取触发
	// 与状态查询，转发给当前持有该节点连接的那个 Gateway 副本。它是可选的，
	// 且与 Fleet 相互独立——一个部署可以在从未配置只读机群清单的情况下触发
	// 模型拉取，且两者指向不同的 Gateway 监听器、使用不同的 token。
	ModelPull ModelPullConf `json:",optional"`

	// ComfyUIManaged configures forwarding STATUS.md's P2 ComfyUI Managed
	// Docker deployment subtask two's per-node lifecycle action trigger and
	// status calls to whichever Gateway replica currently holds that
	// node's connection. It is optional and independent of ModelPull and
	// Fleet — it reaches a fourth, separately tokened Gateway listener.
	//
	// ComfyUIManaged 配置把 STATUS.md P2 ComfyUI Managed Docker 部署子任务二
	// 里针对单个节点的生命周期动作触发与状态查询，转发给当前持有该节点连接
	// 的那个 Gateway 副本。它是可选的，且与 ModelPull、Fleet 相互独立——它
	// 够到的是第四个、带着自己 token 的独立 Gateway 监听器。
	ComfyUIManaged ComfyUIManagedConf `json:",optional"`

	// RemoteProviders configures provisioning hosted provider runtimes, with
	// their keys, onto nodes: the Gateway listeners that relay sealed
	// bundles and the master key that encrypts keys at rest. It is optional
	// and independent of the other forwarding blocks.
	//
	// RemoteProviders 配置向节点下发托管供应商运行时及其 Key：转发已封装打包的 Gateway
	// 监听器，以及静态加密 Key 的主密钥。它是可选的，且与其他转发配置相互独立。
	RemoteProviders RemoteProvidersConf `json:",optional"`

	// TenantStorage lets tenants configure their own S3 or WebDAV storage
	// for their files. It is on once a master key is set.
	//
	// TenantStorage 允许租户为自己的文件配置自有的 S3 或 WebDAV 存储。设置主密钥后开启。
	TenantStorage TenantStorageConf `json:",optional"`

	// Ark lets the platform operator and tenants save Volcengine Ark API
	// keys for the Studio video node. It is on once a master key is set.
	//
	// Ark 允许平台运维与租户为 Studio 视频节点保存火山方舟 API Key。设置主密钥后开启。
	Ark ArkConf `json:",optional"`

	// Registry configures this service's client to the Registry's TokenAdmin
	// service (STATUS.md's P01): node approval, disable/enable and
	// maintenance. Like Fleet, it is optional — a deployment with no
	// platform-operator console has no reason to let this service reach the
	// Registry at all — and unlike Fleet it does not gate on Gateway
	// replicas: node identity operations do not need a configured read path
	// into the data plane.
	//
	// Registry 配置本服务对 Registry TokenAdmin 服务（STATUS.md 的 P01）的
	// 客户端：节点审批、禁用/启用与维护。与 Fleet 一样它是可选的——一个没有
	// 平台运维控制台的部署，没有理由让本服务够到 Registry——但与 Fleet 不同，
	// 它不依赖 Gateway 副本：节点身份操作不需要一条通往数据面的已配置读取
	// 路径。
	Registry RegistryConf `json:",optional"`

	// MetricsHistory configures periodic scraping of Gateway/Registry
	// Prometheus endpoints into rollup history for Console C27 (P08). Like
	// Fleet and Registry, it is optional and off by default.
	//
	// MetricsHistory 配置定时抓取 Gateway/Registry 的 Prometheus 端点、为
	// Console C27 落地汇总历史(P08)。与 Fleet、Registry 一样，它是可选的，
	// 默认关闭。
	MetricsHistory MetricsHistoryConf `json:",optional"`

	// RequestLogRetention is how long a persisted request_logs row (STATUS.md's
	// P09/C28) is kept before the retention sweeper reaps it. Zero uses
	// DefaultRequestLogRetention. Unlike MetricsHistory, this sweeper always
	// runs once the table is migrated — there is no separate "is it
	// configured" question, since the internal push API that populates the
	// table is mounted unconditionally whenever InternalToken is set.
	//
	// RequestLogRetention 是一条已持久化的 request_logs 行(STATUS.md 的
	// P09/C28)在被保留期清理协程回收之前保留多久。为零时采用
	// DefaultRequestLogRetention。与 MetricsHistory 不同，这个清理协程只要
	// 表已迁移就总会运行——不存在一个独立的"是否配置了"的问题，因为填充这张
	// 表的内部推送 API，只要设置了 InternalToken 就无条件挂载。
	RequestLogRetention time.Duration `json:",optional"`

	// AlertEvaluationInterval is how often the alert evaluation loop
	// (STATUS.md's P09/C29) runs. Zero uses DefaultAlertEvaluationInterval.
	// Like RequestLogRetention's sweeper, this loop always runs once the
	// alerting tables are migrated — it only reads metrics_history, already
	// present in the same database, so there is no "is it configured"
	// question the way MetricsHistory.Enabled() has for its external
	// Gateway/Registry addresses.
	//
	// AlertEvaluationInterval 是告警评估循环(STATUS.md 的 P09/C29)的运行
	// 频率。为零时采用 DefaultAlertEvaluationInterval。与 RequestLogRetention
	// 的清理协程一样，这个循环只要告警相关的表已迁移就总会运行——它只读取
	// 同一个数据库里已经存在的 metrics_history，不存在 MetricsHistory.
	// Enabled() 那种因为依赖外部 Gateway/Registry 地址而产生的"是否配置了"
	// 的问题。
	AlertEvaluationInterval time.Duration `json:",optional"`

	// UsageRecordRetention is how long a persisted usage_records row
	// (STATUS.md's P2 usage ledger) is kept before the retention sweeper
	// reaps it. Zero uses DefaultUsageRecordRetention. Like
	// RequestLogRetention's sweeper, this loop always runs once the table is
	// migrated — the internal push API that populates it is mounted
	// unconditionally whenever InternalToken is set. Its default exceeds
	// RequestLogRetention's 30 days because usage_records underpins
	// settlement, not diagnostics: a billing dispute months after the fact
	// still needs the ledger entry, not just this window's Prometheus
	// counters.
	//
	// UsageRecordRetention 是一条已持久化的 usage_records 行(STATUS.md 的
	// P2 用量账本)在被保留期清理协程回收之前保留多久。为零时采用
	// DefaultUsageRecordRetention。与 RequestLogRetention 的清理协程一样，
	// 这个循环只要表已迁移就总会运行——填充这张表的内部推送 API，只要设置了
	// InternalToken 就无条件挂载。它的默认值超过 RequestLogRetention 的
	// 30 天，因为 usage_records 支撑的是结算而非诊断：几个月后的一次账单
	// 争议仍然需要这条账本记录，而不只是那个时间窗口内的 Prometheus 计数器。
	UsageRecordRetention time.Duration `json:",optional"`

	// ResponseTurnRetention is how long a persisted response_turns row (a
	// Responses API turn the Gateway asked this service to remember) is kept
	// before the retention sweeper reaps it. Zero uses
	// DefaultResponseTurnRetention. Once reaped, a previous_response_id that
	// named the turn is answered exactly like an unknown id. Like
	// RequestLogRetention's sweeper, this loop always runs.
	//
	// ResponseTurnRetention 是一条已持久化的 response_turns 行（Gateway 请本服务
	// 代为记住的一轮 Responses API 对话）在被保留期清理协程回收前保留多久。为零时
	// 采用 DefaultResponseTurnRetention。被回收后，指向它的 previous_response_id
	// 与未知 id 的答复完全相同。与 RequestLogRetention 的清理协程一样，这个循环
	// 总会运行。
	ResponseTurnRetention time.Duration `json:",optional"`

	// AuditLogRetention is how long an audit_logs row is kept before the
	// retention sweeper reaps it. Zero uses DefaultAuditLogRetention. Like
	// RequestLogRetention's sweeper, this loop always runs; a deployment with
	// a longer compliance requirement raises it before upgrading.
	//
	// AuditLogRetention 是一条 audit_logs 行在被保留期清理协程回收前保留多久。
	// 为零时采用 DefaultAuditLogRetention。与 RequestLogRetention 的清理协程一样，
	// 这个循环总会运行；合规要求更长的部署应在升级前调大它。
	AuditLogRetention time.Duration `json:",optional"`

	// StudioRunRetention is how long a Studio flow run, with its steps, is
	// kept after it was created. Zero uses DefaultStudioRunRetention, which
	// matches the Gateway's -studio-artifact-retention: a run older than that
	// could no longer show its files anyway.
	//
	// StudioRunRetention 是 Studio 编排运行（连同步骤）自创建起保留多久。为零时采用
	// DefaultStudioRunRetention，与 Gateway 的 -studio-artifact-retention 相同：更早的
	// 运行反正也已无法展示它的文件。
	StudioRunRetention time.Duration `json:",optional"`

	// StudioConversationRetention is how long a Studio conversation, with its
	// messages, is kept after its last activity. Zero, the default, keeps
	// conversations until their owner deletes them.
	//
	// StudioConversationRetention 是 Studio 对话（连同消息）自最后一次活动起保留多久。
	// 为零（默认）时对话一直保留，直到所有者删除。
	StudioConversationRetention time.Duration `json:",optional"`

	// ComfyEditor configures the embedded ComfyUI workflow editor served under
	// /operator/v1/comfy-editor/ for the Console's template page. Optional:
	// left unset, the prefix answers 404 like any unknown path.
	//
	// ComfyEditor 配置挂在 /operator/v1/comfy-editor/ 之下、供 Console 模板页使用的
	// 嵌入式 ComfyUI 工作流编辑器。它是可选的：不设置时，该前缀与任何未知路径一样
	// 回答 404。
	ComfyEditor ComfyEditorConf `json:",optional"`

	// TrustedProxies lists the addresses or CIDRs whose X-Forwarded-For is
	// believed, in practice the Console's. Empty, the default, ignores the
	// header and records the TCP peer. A listed peer can claim any client
	// address, so list nothing a caller can connect from directly.
	//
	// TrustedProxies 列出其 X-Forwarded-For 可被采信的地址或 CIDR，实际上就是 Console。
	// 默认为空：忽略该头，记录 TCP 对端。列入的对端可以声称任意客户端地址，因此不要列入
	// 调用方能直接连入的网段。
	TrustedProxies []string `json:",optional"`

	// Signup configures self-service tenant sign-up at
	// POST /admin/v1/auth/signup. Optional and off by default: an
	// unauthenticated write endpoint is something a deployment opts into,
	// not something an upgrade switches on.
	//
	// Signup 配置 POST /admin/v1/auth/signup 上的租户自助注册。它是可选的，默认关闭：
	// 一个无需认证的写端点应当由部署主动开启，而不是被一次升级悄悄打开。
	Signup SignupConf `json:",optional"`

	// Billing configures prepaid-credit billing through Dodo Payments.
	// Optional and off by default: with it off there is no payment route, no
	// usage is charged and no key is ever refused for its balance.
	//
	// Billing 配置经 Dodo Payments 的预充值点数计费。它是可选的，默认关闭：关闭时
	// 没有支付路由，不对任何用量扣费，也不会因余额拒绝任何 key。
	Billing BillingConf `json:",optional"`

	// AccountSales enables the fiat-priced monthly account inventory, its
	// access policy and the credit ledger reads without a payment provider.
	// Buying a month is a Dodo checkout and needs Billing.Enabled, which also
	// enables everything here.
	// AccountSales 可独立开启法币标价的账号包月库存、授权与账目读取，无需支付服务商；
	// 购买一个月走 Dodo 结账，需要 Billing.Enabled（它也会开启这里的全部能力）。
	AccountSales AccountSalesConf `json:",optional"`

	// TenantNodes lets tenants enroll Agents of their own, usable only by
	// the enrolling tenant. On by default, it takes effect once the Registry
	// and both bundle addresses are configured; see TenantNodesConf.Active.
	// While it is not in effect the tenant node routes do not exist. The
	// field is not optional on purpose: go-zero fills an optional block's
	// defaults only when the block is present, which would turn the feature
	// off for every file that omits it.
	//
	// TenantNodes 允许商户接入自己的 Agent，仅供接入它的商户使用。它默认开启，在 Registry
	// 与两个接入包地址都已配置后生效，见 TenantNodesConf.Active。未生效时商户节点路由不存在。
	// 该字段刻意不标 optional：go-zero 只在配置块存在时才为 optional 块填充默认值，那样会让
	// 所有省略该块的配置文件都关闭本功能。
	TenantNodes TenantNodesConf

	// AgentInstall configures one-command Agent installation: the one-time
	// install codes the Console shows and the Gateway redeems. Not optional
	// for the same reason as TenantNodes: its defaults must apply when the
	// block is omitted.
	//
	// AgentInstall 配置 Agent 一行命令安装：Console 展示、由 Gateway 兑换的一次性安装
	// 兑换码。与 TenantNodes 同理不标 optional：省略该块时也必须应用其默认值。
	AgentInstall AgentInstallConf
}

// AgentInstallConf configures install codes. The redeem and CA endpoints the
// Gateway calls need only a complete Registry block; PublicURL gates the two
// endpoints that issue codes.
//
// AgentInstallConf 配置安装兑换码。Gateway 调用的兑换与 CA 端点只需要 Registry 配置齐全；
// PublicURL 控制两个签发兑换码的端点。
type AgentInstallConf struct {
	// PublicURL is the platform site's HTTPS root, such as
	// https://www.open7x.com. It is returned to the Console so it can print the
	// install command; empty leaves the two issuing routes unmounted.
	//
	// PublicURL 是平台站点的 HTTPS 根地址，如 https://www.open7x.com。它返回给 Console 以
	// 生成安装命令；为空时两条签发路由不挂载。
	PublicURL string `json:",optional"`
	// RedeemPerMinute bounds redemptions and CA reads per minute across the
	// deployment.
	//
	// RedeemPerMinute 限制整个部署每分钟的兑换与 CA 读取次数。
	RedeemPerMinute int `json:",default=60"`
}

// RedeemLimit returns RedeemPerMinute, or the documented default of 60 for a
// Config built in Go rather than loaded, where go-zero applied no default.
//
// RedeemLimit 返回 RedeemPerMinute；对于在 Go 中直接构造而非加载的 Config（go-zero 不会
// 应用默认值），返回文档所述的默认值 60。
func (a AgentInstallConf) RedeemLimit() int {
	if a.RedeemPerMinute == 0 {
		return 60
	}
	return a.RedeemPerMinute
}

// Serving reports whether the redeem and CA endpoints are mounted.
//
// Serving 报告兑换与 CA 端点是否挂载。
func (a AgentInstallConf) Serving(registry RegistryConf) bool { return registryComplete(registry) }

// Issuing reports whether the code-issuing endpoints are mounted.
//
// Issuing 报告签发兑换码的端点是否挂载。
func (a AgentInstallConf) Issuing(registry RegistryConf) bool {
	return a.PublicURL != "" && registryComplete(registry)
}

// validate checks the block. A named PublicURL is taken as intent to run the
// feature, so it must be a bare HTTPS origin and the Registry must be set.
//
// validate 校验配置块。填写了 PublicURL 即视为要运行本功能，因此它必须是纯 HTTPS 源，
// 且 Registry 必须已配置。
func (a AgentInstallConf) validate(registry RegistryConf) error {
	if a.RedeemPerMinute < 0 || a.RedeemPerMinute > 10000 {
		return errors.New("config: AgentInstall.RedeemPerMinute must be between 1 and 10000")
	}
	if a.PublicURL == "" {
		return nil
	}
	if !registryComplete(registry) {
		return errors.New("config: AgentInstall needs Registry.Addr, Registry.AdminToken and Registry.CACertFile")
	}
	u, err := url.Parse(a.PublicURL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("config: AgentInstall.PublicURL must be an https origin such as https://www.open7x.com")
	}
	return nil
}

// TenantNodesConf configures tenant-owned nodes. Once enabled every tenant,
// self-registered ones included, may enroll up to MaxPerTenant nodes.
//
// TenantNodesConf 配置商户自有节点。一经开启，每个商户（包括自助注册的商户）都可以接入
// 至多 MaxPerTenant 台节点。
type TenantNodesConf struct {
	// Enabled turns the feature on, which is the default. Set it to false to
	// keep tenants from enrolling nodes even where everything it needs is
	// configured.
	//
	// Enabled 开启本功能，默认即开启。设为 false 可在所需配置齐全时仍不让商户接入节点。
	Enabled bool `json:",default=true"`
	// RegistryAddr and GatewayAddr are the externally reachable host:port
	// pairs written into each bundle. They are download content only, never
	// addresses this service connects to. The operator enrollment page also
	// uses them as its defaults, even when Enabled is false.
	//
	// RegistryAddr 与 GatewayAddr 是写进每个接入包的对外可达 host:port。它们只是下载
	// 内容，从不是本服务要连接的地址。运维接入页也以它们作为默认值，即使 Enabled 为 false。
	RegistryAddr string `json:",optional"`
	GatewayAddr  string `json:",optional"`
	// MaxPerTenant bounds a tenant's nodes that are not deleted.
	//
	// MaxPerTenant 限制一个商户未删除的节点数。
	MaxPerTenant int `json:",default=10"`
	// MaxCreatesPerDay bounds the bundles one tenant may create in any 24
	// hours, deleted nodes included, so creating and deleting in a loop
	// cannot grow the Registry's revoked list without limit.
	//
	// MaxCreatesPerDay 限制一个商户在任意 24 小时内可生成的接入包数（包括已删除的节点），
	// 使反复生成再删除无法让 Registry 的停用名单无限增长。
	MaxCreatesPerDay int `json:",default=10"`
}

// Active reports whether tenant-owned nodes are in effect: enabled, with both
// bundle addresses set and the Registry fully configured. An enabled block
// with no addresses is simply not in effect, so a deployment without a
// Registry, or one that has not yet named its public addresses, starts as
// before; Config.Validate rejects the half-configured cases.
//
// Active 报告商户自有节点是否生效：已开启、两个接入包地址都已设置，且 Registry 配置齐全。
// 已开启但没有填地址的配置块只是不生效，因此没有 Registry、或尚未填写对外地址的部署照常
// 启动；只配了一半的情形由 Config.Validate 拒绝。
func (t TenantNodesConf) Active(registry RegistryConf) bool {
	return t.Enabled && t.RegistryAddr != "" && t.GatewayAddr != "" && registryComplete(registry)
}

// registryComplete reports whether every Registry field enrollment needs is set.
//
// registryComplete 报告接入所需的 Registry 字段是否都已设置。
func registryComplete(registry RegistryConf) bool {
	return registry.Addr != "" && registry.AdminToken != "" && registry.CACertFile != ""
}

// validate checks an enabled tenant node block. Naming either address is
// taken as intent to run the feature, so from then on both addresses and the
// Registry must be right rather than the feature quietly staying off.
//
// validate 校验一个已开启的商户节点配置块。填写了任一地址即视为要运行本功能，此后两个地址
// 与 Registry 都必须正确，而不是让本功能悄悄保持关闭。
func (t TenantNodesConf) validate(registry RegistryConf) error {
	if t.RegistryAddr != "" || t.GatewayAddr != "" {
		if !registryComplete(registry) {
			return errors.New("config: TenantNodes needs Registry.Addr, Registry.AdminToken and Registry.CACertFile")
		}
		if !agentenrollment.ValidAddress(t.RegistryAddr) || !agentenrollment.ValidAddress(t.GatewayAddr) {
			return errors.New("config: TenantNodes.RegistryAddr and TenantNodes.GatewayAddr must both be host:port")
		}
	}
	if t.MaxPerTenant < 1 || t.MaxPerTenant > 100 {
		return errors.New("config: TenantNodes.MaxPerTenant must be between 1 and 100")
	}
	if t.MaxCreatesPerDay < 1 || t.MaxCreatesPerDay > 1000 {
		return errors.New("config: TenantNodes.MaxCreatesPerDay must be between 1 and 1000")
	}
	return nil
}

// AccountSalesConf enables the exclusive monthly account inventory independently
// of payments; buying still needs Billing.
// AccountSalesConf 独立于支付开启账号包月库存；购买仍需要 Billing。
type AccountSalesConf struct {
	Enabled bool `json:",default=false"`
}

// BillingConf configures prepaid-credit billing.
//
// BillingConf 配置预充值点数计费。
type BillingConf struct {
	// Enabled mounts the billing routes and the webhook, charges usage
	// against prepaid balances, and lets key verification refuse an
	// exhausted prepaid tenant.
	//
	// Enabled 挂载计费路由与 webhook，从预付余额中扣除用量，并让 key 校验拒绝余额已
	// 耗尽的 prepaid 租户。
	Enabled bool `json:",default=false"`
	// Dodo is the Dodo Payments account. Its secrets come from the
	// environment like every other secret here.
	//
	// Dodo 是 Dodo Payments 账户。其密钥与这里其他所有密钥一样来自环境变量。
	Dodo DodoConf `json:",optional"`
	// ReturnURL is where the provider sends a tenant after checkout and back
	// from the customer portal: the Console's billing page.
	//
	// ReturnURL 是结账结束与离开客户门户后服务商把租户送回的地址：Console 的计费页面。
	ReturnURL string `json:",optional"`
	// SignupGrantCredits is the balance, in whole credits, a self-registered
	// tenant starts with. Self-registered tenants are prepaid; tenants made
	// with the bootstrap token are exempt.
	//
	// SignupGrantCredits 是自助注册的租户起步时的余额，以整点计。自助注册的租户是
	// prepaid；用 bootstrap token 创建的租户是 exempt。
	SignupGrantCredits int64 `json:",default=0"`
	// RefundWindowDays is how many days after a purchase its tenant may ask
	// for a refund of the credits it has not used. Zero turns tenant refund
	// requests off; operators can refund at any time either way.
	//
	// RefundWindowDays 是购买后租户可以就其未用点数申请退款的天数。为零时关闭租户退款
	// 申请；无论如何，运维都可以随时退款。
	RefundWindowDays int `json:",default=30"`
	// Alipay sells credits through 一人付 (opcpay): tenants buy count or
	// point packages in Alipay and redeem them into credits. It may run
	// with or without Dodo; billing needs at least one of the two.
	//
	// Alipay 经一人付（opcpay）出售点数：租户在支付宝购买次数或积分套餐，再兑换为点数。
	// 它可与 Dodo 并存，也可单独使用；计费至少需要两者之一。
	Alipay AlipayConf `json:",optional"`
	// Ezfp takes CNY payments through 易支付 (EZFP) for the same checkouts
	// Dodo serves — credit packages, monthly accounts and presales — on items
	// priced in CNY. It may run with or without Dodo.
	//
	// Ezfp 经易支付（EZFP）为 Dodo 所服务的同一批结账（充值包、包月账号与预售）收取人民币
	// 付款，只适用于以 CNY 标价的商品。它可与 Dodo 并存，也可单独使用。
	Ezfp EzfpConf `json:",optional"`
	// PriceCatalog keeps the official price list (LiteLLM) in sync. See
	// .scratch/token-pricing/spec.md「价目表」.
	//
	// PriceCatalog 让官方价目表（LiteLLM）保持同步。见
	// .scratch/token-pricing/spec.md「价目表」。
	PriceCatalog PriceCatalogConf `json:",optional"`
	// LedgerTimezone is the IANA time zone whose midnight ends a day of
	// usage on the balance ledger (.scratch/token-pricing/spec.md「余额
	// 账目」), such as Asia/Taipei. Time zone data is built into the binary.
	// A change applies to accumulations opened after it.
	//
	// LedgerTimezone 是余额账目以其午夜作为用量日界的 IANA 时区
	// （.scratch/token-pricing/spec.md「余额账目」），例如 Asia/Taipei。时区数据已
	// 内置于二进制中。修改只影响之后新开的累计。
	LedgerTimezone string `json:",default=UTC"`
}

// LedgerLocation returns the location LedgerTimezone names; validate has
// already rejected an unknown name, and an empty one is UTC.
//
// LedgerLocation 返回 LedgerTimezone 所指的时区；validate 已经拒绝了未知名称，空值
// 表示 UTC。
func (b BillingConf) LedgerLocation() (*time.Location, error) {
	if b.LedgerTimezone == "" {
		return time.UTC, nil
	}
	return time.LoadLocation(b.LedgerTimezone)
}

// PriceCatalogConf configures the official price list sync. The built-in
// snapshot is imported when the catalog is empty, whatever these say.
//
// PriceCatalogConf 配置官方价目表的同步。价目表为空时，无论这里怎么配置都会导入内置快照。
type PriceCatalogConf struct {
	// URL is the upstream price list; empty means the LiteLLM file on
	// GitHub raw. Where GitHub raw is unreachable, use a mirror or the
	// GitHub API contents address, which the sync's Accept header makes
	// return the file itself.
	//
	// URL 是上游价目表；为空表示 GitHub raw 上的 LiteLLM 文件。连不上 GitHub raw 的地方，
	// 改用镜像或 GitHub API 的 contents 地址——同步时带的 Accept 头会让它直接返回文件本身。
	URL string `json:",optional"`
	// RefreshInterval is how often each replica fetches URL; zero turns the
	// periodic fetch off, leaving the built-in snapshot and the operator's
	// manual sync. At least 10 minutes otherwise, so replicas stay within
	// the GitHub API's unauthenticated limit.
	//
	// RefreshInterval 是每个副本拉取 URL 的间隔；为零时关闭定时拉取，只用内置快照与运维的
	// 手动同步。否则至少 10 分钟，使各副本不超出 GitHub API 未认证的频率限制。
	RefreshInterval time.Duration `json:",default=24h"`
	// AutoApplyMaxChangePercent is the largest relative change of an
	// existing price that takes effect without an operator; zero sends
	// every price change to review. New entries always take effect; a price
	// removed, falling to zero or rising from zero always waits.
	//
	// AutoApplyMaxChangePercent 是已有单价无需运维即可生效的最大相对变动；为零时所有改价
	// 都要审核。新条目总是直接生效；单价被删除、降为 0 或从 0 上涨总是要等待审核。
	AutoApplyMaxChangePercent int `json:",default=30"`
}

// minPriceCatalogRefresh is the shortest periodic fetch interval accepted.
//
// minPriceCatalogRefresh 是可接受的最短定时拉取间隔。
const minPriceCatalogRefresh = 10 * time.Minute

// validate checks the price catalog settings.
//
// validate 校验价目表设置。
func (p PriceCatalogConf) validate() error {
	if p.URL != "" {
		parsed, err := url.Parse(p.URL)
		if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" || parsed.User != nil || len(p.URL) > 512 {
			return errors.New("config: Billing.PriceCatalog.URL must be an absolute http(s) URL of at most 512 bytes without credentials")
		}
	}
	if p.RefreshInterval < 0 || (p.RefreshInterval > 0 && p.RefreshInterval < minPriceCatalogRefresh) {
		return errors.New("config: Billing.PriceCatalog.RefreshInterval must be 0 (off) or at least 10m")
	}
	if p.AutoApplyMaxChangePercent < 0 || p.AutoApplyMaxChangePercent > 1000 {
		return errors.New("config: Billing.PriceCatalog.AutoApplyMaxChangePercent must be between 0 and 1000")
	}
	return nil
}

// EzfpConf configures 易支付. The keys come from the environment, as
// ${AISW_EZFP_PRIVATE_KEY} and ${AISW_EZFP_PUBLIC_KEY}, like every other
// secret here; they are parsed at start, so a bad key fails startup.
//
// EzfpConf 配置易支付。密钥与这里其他所有密钥一样来自环境变量
// （${AISW_EZFP_PRIVATE_KEY} 与 ${AISW_EZFP_PUBLIC_KEY}）；启动时解析，错误的密钥会让
// 启动失败。
type EzfpConf struct {
	Enabled bool `json:",default=false"`
	// PID is the merchant id.
	//
	// PID 是商户 ID。
	PID int64 `json:",optional"`
	// PrivateKey is the merchant RSA private key the dashboard generated;
	// PublicKey is the platform RSA public key it shows. Either may be the
	// bare base64 the dashboard shows or PEM.
	//
	// PrivateKey 是商户后台生成的商户 RSA 私钥；PublicKey 是后台所示的平台 RSA 公钥。
	// 两者都可以是后台所示的裸 base64 或 PEM。
	PrivateKey string `json:",optional"`
	PublicKey  string `json:",optional"`
	// Types are the payment types offered to tenants, of alipay, wxpay and
	// usdt; empty offers alipay and wxpay. usdt is never a default: the
	// merchant must have the channel enabled at 易支付 first.
	//
	// Types 是提供给租户的付款方式，取自 alipay、wxpay 与 usdt；为空时提供 alipay 与
	// wxpay。usdt 从不作为默认值：商户须先在易支付开通该通道。
	Types []string `json:",optional"`
	// NotifyURL is where EZFP posts payment notifications: this control
	// plane's public /billing/v1/ezfp/notify. ReturnURL is where it sends
	// the payer back: the Console billing page. Neither may carry a query,
	// since EZFP appends its own parameters.
	//
	// NotifyURL 是易支付投递付款通知的地址，即本控制面公开的 /billing/v1/ezfp/notify。
	// ReturnURL 是易支付把付款人送回的地址，即 Console 计费页。两者都不能带 query，因为
	// 易支付会追加自己的参数。
	NotifyURL string `json:",optional"`
	ReturnURL string `json:",optional"`
	// BaseURL overrides the API base (https://www.ezfp.cn/), for a test
	// double. It must be HTTPS.
	//
	// BaseURL 覆盖接口基址（https://www.ezfp.cn/），供测试替身使用，必须是 HTTPS。
	BaseURL string `json:",optional"`
}

// PayTypes returns the payment types to offer: Types, or alipay and wxpay
// when empty.
//
// PayTypes 返回要提供的付款方式：Types，为空时为 alipay 与 wxpay。
func (e EzfpConf) PayTypes() []string {
	if len(e.Types) == 0 {
		return []string{"alipay", "wxpay"}
	}
	return append([]string(nil), e.Types...)
}

// validate checks an enabled EZFP block. The keys are only checked present
// here; they are parsed where the client is built.
//
// validate 校验一个已开启的易支付配置块。这里只检查密钥存在；它们在构建客户端处解析。
func (e EzfpConf) validate() error {
	if e.PID <= 0 {
		return errors.New("config: Billing.Ezfp.PID must be the positive merchant id")
	}
	if strings.TrimSpace(e.PrivateKey) == "" || strings.TrimSpace(e.PublicKey) == "" {
		return errors.New("config: Billing.Ezfp.PrivateKey and Billing.Ezfp.PublicKey are both required")
	}
	seen := map[string]bool{}
	for _, t := range e.Types {
		if (t != "alipay" && t != "wxpay" && t != "usdt") || seen[t] {
			return errors.New("config: Billing.Ezfp.Types may only list alipay, wxpay and usdt, each once")
		}
		seen[t] = true
	}
	for name, raw := range map[string]string{"NotifyURL": e.NotifyURL, "ReturnURL": e.ReturnURL} {
		parsed, err := url.Parse(raw)
		if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil ||
			parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || len(raw) > 512 {
			return errors.New("config: Billing.Ezfp." + name + " must be an absolute https URL of at most 512 bytes, without credentials, query or fragment")
		}
	}
	if e.BaseURL != "" {
		parsed, err := url.Parse(e.BaseURL)
		if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" {
			return errors.New("config: Billing.Ezfp.BaseURL must be an absolute https URL")
		}
	}
	return nil
}

// DodoConfigured reports whether a Dodo account is configured. Without one,
// credit packages, checkouts, the customer portal and refunds are off.
//
// DodoConfigured 报告是否配置了 Dodo 账户。未配置时，充值包、结账、客户门户与退款都关闭。
func (b BillingConf) DodoConfigured() bool {
	return b.Dodo.APIKey != "" || b.Dodo.WebhookSecret != ""
}

// AlipayConf configures 一人付. The API key is never part of the config
// file: it is read from the opcpay_api_key environment variable at start.
//
// AlipayConf 配置一人付。API Key 永远不写进配置文件：启动时从环境变量 opcpay_api_key 读取。
type AlipayConf struct {
	Enabled bool `json:",default=false"`
	// CreditsPerUnitMicro is how many micro-credits one Alipay unit (one
	// count, or one point) redeems into; 1 credit = 1,000,000 micro.
	//
	// CreditsPerUnitMicro 是一个支付宝单位（一次或一积分）兑换的 micro 点数；1 点 =
	// 1,000,000 micro。
	CreditsPerUnitMicro int64 `json:",optional"`
	// ReturnURL is where Alipay sends the buyer back: the Console billing
	// page. It must be HTTPS on the host and port registered as the 一人付
	// project's website. Empty sends no callback. It is not a payment
	// notification.
	//
	// ReturnURL 是支付宝把购买者送回的地址，即 Console 计费页。必须是 HTTPS，且主机与端口
	// 与一人付项目登记的网址一致。为空时不传回跳地址。它不是付款通知。
	ReturnURL string `json:",optional"`
	// BaseURL overrides the API base, for a test double. It must be HTTPS.
	//
	// BaseURL 覆盖接口基址，供测试替身使用，必须是 HTTPS。
	BaseURL string `json:",optional"`
}

// MaxAlipayCreditsPerUnitMicro bounds the exchange rate: one million credits
// per unit, far above any sensible package.
//
// MaxAlipayCreditsPerUnitMicro 限制兑换比例：每单位一百万点，远高于任何合理的套餐。
const MaxAlipayCreditsPerUnitMicro = 1_000_000 * 1_000_000

// DodoConf is one Dodo Payments account.
//
// DodoConf 是一个 Dodo Payments 账户。
type DodoConf struct {
	APIKey        string `json:",optional"`
	WebhookSecret string `json:",optional"`
	// Environment is "test" or "live", and must match the API key's prefix.
	//
	// Environment 取 "test" 或 "live"，且必须与 API key 的前缀一致。
	Environment string `json:",default=test"`
}

// ParseTrustedProxies parses Config.TrustedProxies. A bare address is a
// single-host prefix.
//
// ParseTrustedProxies 解析 Config.TrustedProxies。单个地址视为只含该主机的网段。
func ParseTrustedProxies(entries []string) ([]netip.Prefix, error) {
	var prefixes []netip.Prefix
	for _, entry := range entries {
		entry = strings.TrimSpace(entry)
		prefix, err := netip.ParsePrefix(entry)
		if err != nil {
			addr, addrErr := netip.ParseAddr(entry)
			if addrErr != nil || addr.Zone() != "" {
				return nil, fmt.Errorf("config: TrustedProxies entry %q is not an IP address or CIDR", entry)
			}
			addr = addr.Unmap()
			prefix = netip.PrefixFrom(addr, addr.BitLen())
		}
		// Peers are compared unmapped, so a mapped CIDR would never match.
		// 对端以去映射的形式比较，因此映射写法的 CIDR 永远匹配不上。
		if prefix.Addr().Is4In6() {
			return nil, fmt.Errorf("config: TrustedProxies entry %q must use the plain IPv4 form", entry)
		}
		prefixes = append(prefixes, prefix)
	}
	return prefixes, nil
}

// SignupConf configures self-service tenant sign-up. Registration is open
// once enabled: a new tenant is active immediately, with no approval step and
// no invitation. What bounds abuse is MaxPerHour and the starting quota.
//
// SignupConf 配置租户自助注册。一经开启即完全开放：新租户立即生效，没有审批，也不需要
// 邀请码。约束滥用的是 MaxPerHour 与初始配额。
type SignupConf struct {
	// Enabled mounts the sign-up route. Left false, the route does not
	// exist and answers 404 like any unknown path.
	//
	// Enabled 挂载注册路由。为 false 时该路由不存在，与任何未知路径一样回答 404。
	Enabled bool `json:",default=false"`
	// MaxPerHour bounds sign-up attempts across the whole deployment in one
	// clock hour, counted in the shared Redis whether or not each attempt
	// succeeds. Zero removes the bound. It is deployment-wide rather than
	// per address for the reason the signupgate package gives.
	//
	// MaxPerHour 限定整个部署在一个整点小时内的注册尝试次数，在共享 Redis 中计数，
	// 无论每次尝试成功与否都计入。零表示不设上限。它是全部署范围而非按地址，理由见
	// signupgate 包。
	MaxPerHour int `json:",default=30"`
	// RequestsPerMinute, TokensPerMinute and MaxConcurrent are the quota a
	// self-registered tenant starts with, in common/quota's meaning (zero is
	// unlimited). An owner or admin can change them afterwards like any
	// other tenant's.
	//
	// RequestsPerMinute、TokensPerMinute 与 MaxConcurrent 是自助注册的租户起步时的
	// 配额，含义同 common/quota（零表示不限制）。之后 owner 或 admin 可以像其他任何
	// 租户一样修改它们。
	RequestsPerMinute int `json:",default=1200"`
	TokensPerMinute   int `json:",default=100000000"`
	MaxConcurrent     int `json:",default=50"`
}

// Limits returns the starting quota as common/quota's type.
//
// Limits 以 common/quota 的类型返回起步配额。
func (s SignupConf) Limits() quota.Limits {
	return quota.Limits{
		RequestsPerMinute: s.RequestsPerMinute,
		TokensPerMinute:   s.TokensPerMinute,
		MaxConcurrent:     s.MaxConcurrent,
	}
}

// ComfyEditorConf points at an unpacked ComfyUI_frontend release, fetched at
// deploy time by scripts/fetch-comfyui-frontend.sh rather than vendored: the
// frontend is GPL-3.0 and some 35 MB, and it is served unmodified.
//
// ComfyEditorConf 指向一份已解压的 ComfyUI_frontend 发布包，由
// scripts/fetch-comfyui-frontend.sh 在部署时获取而不是放进仓库：前端是 GPL-3.0 且约
// 35 MB，并且原样提供、不做修改。
type ComfyEditorConf struct {
	// DistDir is the release directory containing index.html. / DistDir 是包含 index.html 的发布目录。
	DistDir string `json:",optional"`
}

// DefaultRequestLogRetention is how long a request_logs row is kept when
// Config.RequestLogRetention is zero.
//
// DefaultRequestLogRetention 是 Config.RequestLogRetention 为零时，一条
// request_logs 行被保留的时长。
const DefaultRequestLogRetention = 30 * 24 * time.Hour

// DefaultAlertEvaluationInterval is how often the alert evaluation loop
// runs when Config.AlertEvaluationInterval is zero.
//
// DefaultAlertEvaluationInterval 是 Config.AlertEvaluationInterval 为零时，
// 告警评估循环的运行频率。
const DefaultAlertEvaluationInterval = 60 * time.Second

// DefaultUsageRecordRetention is how long a usage_records row is kept when
// Config.UsageRecordRetention is zero — 400 days, covering a full billing
// year plus buffer for late dispute resolution.
//
// DefaultUsageRecordRetention 是 Config.UsageRecordRetention 为零时，一条
// usage_records 行被保留的时长——400 天，覆盖完整的一个计费年度并留有
// 处理迟到账单争议的余量。
const DefaultUsageRecordRetention = 400 * 24 * time.Hour

// DefaultResponseTurnRetention is how long a response_turns row is kept when
// Config.ResponseTurnRetention is zero — 30 days, the same window the
// OpenAI Responses API stores a response for.
//
// DefaultResponseTurnRetention 是 Config.ResponseTurnRetention 为零时，一条
// response_turns 行被保留的时长——30 天，与 OpenAI Responses API 默认保存一次
// 响应的时长相同。
const DefaultResponseTurnRetention = 30 * 24 * time.Hour

// DefaultAuditLogRetention is how long an audit_logs row is kept when
// Config.AuditLogRetention is zero — 400 days, matching usage_records so a
// billing year's actions stay traceable.
//
// DefaultAuditLogRetention 是 Config.AuditLogRetention 为零时，一条 audit_logs
// 行被保留的时长——400 天，与 usage_records 一致，使一个计费年度内的操作都可追溯。
const DefaultAuditLogRetention = 400 * 24 * time.Hour

// DefaultStudioRunRetention is how long a Studio flow run is kept when
// Config.StudioRunRetention is zero — 30 days.
//
// DefaultStudioRunRetention 是 Config.StudioRunRetention 为零时 Studio 编排运行的保留
// 时长——30 天。
const DefaultStudioRunRetention = 30 * 24 * time.Hour

// MaxDailyPartitionedRetention caps the retention of a table partitioned by
// day (request_logs, metrics_history_points, response_turns), keeping its
// partition count well under MySQL's 8192-partitions-per-table limit.
//
// MaxDailyPartitionedRetention 是按天分区的表（request_logs、
// metrics_history_points、response_turns）保留期的上限，使分区数远低于 MySQL
// 每表 8192 个分区的限制。
const MaxDailyPartitionedRetention = 3650 * 24 * time.Hour

// FleetConf configures the fleet inventory.
//
// The node inventory is not tenant data: a node is shared infrastructure that
// any tenant's request may be routed to, and there is no tenant dimension on
// it to filter by. So it is not served on the session-guarded Admin API at
// all — it has its own guard and its own path prefix, and a tenant's session
// cannot reach it however the roles are later changed.
//
// FleetConf 配置机群清单。
//
// 节点清单不是租户数据：节点是共享的基础设施，任何租户的请求都可能被路由到它，而它
// 身上没有可供过滤的租户维度。因此它根本不放在由会话守卫的 Admin API 上——它有自己的
// 守卫与自己的路径前缀，无论将来角色如何调整，租户的会话都够不到它。
type FleetConf struct {
	// Gateways are the base URLs of each Gateway replica's operator
	// listener, e.g. http://gateway-1:8091. A replica that is not listed is
	// simply not asked, and the nodes connected only to it are missing from
	// the answer — which is why the response names the replicas it reached.
	//
	// Gateways 是各 Gateway 副本运维监听器的基础 URL，例如 http://gateway-1:8091。
	// 没有列出的副本不会被询问，只连到它上面的节点也就不会出现在答案里——这正是响应
	// 要点明它联系到了哪些副本的原因。
	Gateways []string `json:",optional"`
	// GatewayToken authenticates this service to those listeners. It must
	// match each Gateway's AISW_GATEWAY_ADMIN_TOKEN.
	//
	// GatewayToken 用于本服务向那些监听器表明身份。它必须与各 Gateway 的
	// AISW_GATEWAY_ADMIN_TOKEN 一致。
	GatewayToken string `json:",optional"`
	// Timeout bounds one call to one replica. A replica that is slow must
	// not hold the whole aggregation, which is why the answer can be partial.
	//
	// Timeout 限制对单个副本的单次调用。一个慢副本不能拖住整次聚合，这正是答案可以是
	// 局部的原因。
	Timeout time.Duration `json:",default=3s"`
}

// Enabled reports whether the fleet inventory is configured. Both parts are
// required together: replicas to ask, and a secret to ask them with. A
// partial configuration is a mistake, and Validate says so rather than
// starting a half-built feature. Reading the inventory back out is
// authorized separately, by a platform operator's session
// (requirePlatformSession) rather than a third secret here — see
// STATUS.md's P01.
//
// Enabled 报告机群清单是否已配置。两部分必须同时具备：可询问的副本，以及用来
// 询问它们的密钥。配置不全属于失误，Validate 会指出这一点，而不是启动一个只搭了
// 一半的功能。读取清单的授权分开处理，由平台运维的会话
// （requirePlatformSession）负责，而不是这里的第三个密钥——见 STATUS.md 的 P01。
func (f FleetConf) Enabled() bool {
	return len(f.Gateways) > 0 || f.GatewayToken != ""
}

// ModelPullConf configures forwarding STATUS.md's P2 model distribution
// subtask two's per-node pull trigger and status calls.
//
// It deliberately does not reuse FleetConf: FleetConf.Gateways points at
// each replica's -admin-addr, a read-only inventory listener, while this
// points at each replica's separate -model-pull-addr — a write listener
// with its own token (Gateway README's "两个不同的监听器、不同的 token").
// Folding the two into one list would mean one config value serving two
// listeners that must never share a token.
//
// ModelPullConf 配置转发 STATUS.md P2 模型分发子任务二里针对单个节点的拉取
// 触发与状态查询。
//
// 它刻意不复用 FleetConf：FleetConf.Gateways 指向各副本的 -admin-addr（一个
// 只读清单监听器），而这里指向各副本另一个独立的 -model-pull-addr——一个带
// 自己 token 的写监听器（Gateway README 的"两个不同的监听器、不同的
// token"）。把两者合并成一份清单，就意味着一个配置值要同时服务两个绝不能
// 共用 token 的监听器。
type ModelPullConf struct {
	// Gateways are the base URLs of each Gateway replica's -model-pull-addr
	// listener, e.g. http://gateway-1:8092. A replica not listed here is
	// simply never asked, and node_id connected only to it cannot be
	// triggered or queried through this service.
	//
	// Gateways 是各 Gateway 副本 -model-pull-addr 监听器的基础 URL，例如
	// http://gateway-1:8092。没有列在这里的副本不会被询问，只连到它上面的
	// node_id 也就无法经本服务被触发或查询。
	Gateways []string `json:",optional"`
	// GatewayToken authenticates this service to those listeners. It must
	// match each Gateway's AISW_GATEWAY_MODEL_PULL_TOKEN.
	//
	// GatewayToken 用于本服务向那些监听器表明身份。它必须与各 Gateway 的
	// AISW_GATEWAY_MODEL_PULL_TOKEN 一致。
	GatewayToken string `json:",optional"`
	// Timeout bounds one call to one replica. Every configured replica is
	// asked concurrently, so a slow one delays only itself.
	//
	// Timeout 限制对单个副本的单次调用。每个已配置副本都被并发询问，因此一
	// 个慢副本只会拖延它自己。
	Timeout time.Duration `json:",default=3s"`
}

// Enabled reports whether model-pull forwarding is configured. Both parts
// are required together, the same reasoning as FleetConf.Enabled.
//
// Enabled 报告模型拉取转发是否已配置。两部分必须同时具备，理由与
// FleetConf.Enabled 相同。
func (m ModelPullConf) Enabled() bool {
	return len(m.Gateways) > 0 || m.GatewayToken != ""
}

// RemoteProvidersConf configures provisioning hosted providers onto nodes.
// Provisioning also needs the Registry block, whose key fingerprints decide
// which certificate key a bundle is sealed to.
//
// RemoteProvidersConf 配置向节点下发托管供应商。下发还需要 Registry 配置：由它记录的密钥
// 指纹决定打包封装给哪个证书公钥。
type RemoteProvidersConf struct {
	// Gateways are the base URLs of each Gateway replica's
	// -remote-providers-addr listener, e.g. http://gateway-1:8094.
	//
	// Gateways 是各 Gateway 副本 -remote-providers-addr 监听器的基础 URL，例如
	// http://gateway-1:8094。
	Gateways []string `json:",optional"`
	// GatewayToken must match each Gateway's
	// AISW_GATEWAY_REMOTE_PROVIDERS_TOKEN.
	//
	// GatewayToken 必须与各 Gateway 的 AISW_GATEWAY_REMOTE_PROVIDERS_TOKEN 一致。
	GatewayToken string `json:",optional"`
	// MasterKeyFile holds the 32-byte key, as hex or base64, that encrypts
	// provider keys at rest. Losing it makes every saved key unreadable.
	//
	// MasterKeyFile 保存静态加密供应商 Key 的 32 字节密钥（十六进制或 base64）。丢失后所有
	// 已保存的 Key 都无法读取。
	MasterKeyFile string `json:",optional"`
	// MasterKey is the same 32-byte key given inline, usually as
	// "${AISW_PROVIDER_MASTER_KEY}" so it comes from the environment like
	// every other secret. Set exactly one of MasterKey and MasterKeyFile.
	//
	// MasterKey 是直接给出的同一把 32 字节密钥，通常写成 "${AISW_PROVIDER_MASTER_KEY}"，
	// 与其他密钥一样来自环境变量。MasterKey 与 MasterKeyFile 二选一。
	MasterKey string `json:",optional"`
	// Timeout bounds one call to one replica.
	// Timeout 限制对单个副本的单次调用。
	Timeout time.Duration `json:",default=3s"`
	// ReconcileInterval is how often nodes that have not applied their
	// current version are sent it again.
	//
	// ReconcileInterval 是向尚未应用当前版本的节点重发的间隔。
	ReconcileInterval time.Duration `json:",default=1m"`
}

// Enabled reports whether any part of provisioning is configured; Validate
// then requires all of it.
//
// Enabled 报告下发是否配置了任何部分；之后由 Validate 要求全部配齐。
func (r RemoteProvidersConf) Enabled() bool {
	return len(r.Gateways) > 0 || r.GatewayToken != "" || r.MasterKeyFile != "" || r.MasterKey != ""
}

// TenantStorageConf configures tenants' own object storage.
//
// TenantStorageConf 配置租户自有对象存储。
type TenantStorageConf struct {
	// MasterKeyFile holds the 32-byte key, as hex or base64, that encrypts
	// tenants' storage credentials at rest. Losing it makes every saved
	// credential unreadable; tenants then have to enter theirs again.
	//
	// MasterKeyFile 保存静态加密租户存储凭据的 32 字节密钥（十六进制或 base64）。丢失后
	// 所有已保存的凭据都无法读取，租户需要重新填写。
	MasterKeyFile string `json:",optional"`
	// MasterKey is the same key given inline, usually as
	// "${AISW_TENANT_STORAGE_MASTER_KEY}". Set at most one of the two.
	//
	// MasterKey 是直接给出的同一把密钥，通常写成 "${AISW_TENANT_STORAGE_MASTER_KEY}"。
	// 两者至多设置一个。
	MasterKey string `json:",optional"`
	// AllowPrivateEndpoints lets tenants use endpoints on this host, private
	// networks, link-local addresses (including cloud metadata) and plain
	// http. Leave it off unless every tenant is trusted with the network the
	// Gateway and control plane sit on, e.g. a single-tenant install whose NAS
	// is on the LAN. The Gateway follows the same setting.
	//
	// AllowPrivateEndpoints 允许租户使用本机、私网、链路本地地址（含云元数据）以及明文 http
	// 端点。除非每个租户都可以信任地访问 Gateway 与控制面所在的网络（例如 NAS 在局域网内的
	// 单租户部署），否则保持关闭。Gateway 采用同一设置。
	AllowPrivateEndpoints bool `json:",optional"`
}

// Enabled reports whether tenants may configure their own storage.
//
// Enabled 报告租户能否配置自有存储。
func (t TenantStorageConf) Enabled() bool { return t.MasterKey != "" || t.MasterKeyFile != "" }

// ArkConf configures saved Volcengine Ark API keys.
//
// ArkConf 配置已保存的火山方舟 API Key。
type ArkConf struct {
	// MasterKeyFile holds the 32-byte key, as hex or base64, that encrypts
	// the saved Ark keys at rest. Losing it makes every saved key
	// unreadable; they then have to be entered again.
	//
	// MasterKeyFile 保存静态加密已保存方舟 Key 的 32 字节密钥（十六进制或 base64）。丢失后
	// 所有已保存的 Key 都无法读取，需要重新填写。
	MasterKeyFile string `json:",optional"`
	// MasterKey is the same key given inline, usually as
	// "${AISW_ARK_MASTER_KEY}". Set at most one of the two.
	//
	// MasterKey 是直接给出的同一把密钥，通常写成 "${AISW_ARK_MASTER_KEY}"。两者至多设置一个。
	MasterKey string `json:",optional"`
}

// Enabled reports whether Ark keys may be saved.
//
// Enabled 报告能否保存方舟 Key。
func (a ArkConf) Enabled() bool { return a.MasterKey != "" || a.MasterKeyFile != "" }

// ComfyUIManagedConf configures forwarding STATUS.md's P2 ComfyUI Managed
// Docker deployment subtask two's per-node lifecycle action trigger and
// status calls.
//
// It deliberately does not reuse ModelPullConf, the same reasoning
// ModelPullConf's own doc comment gives for not reusing FleetConf: each
// points at a different Gateway listener (-comfyui-managed-addr here, not
// -model-pull-addr) with its own token.
//
// ComfyUIManagedConf 配置转发 STATUS.md P2 ComfyUI Managed Docker 部署子任务
// 二里针对单个节点的生命周期动作触发与状态查询。
//
// 它刻意不复用 ModelPullConf，理由与 ModelPullConf 自己文档注释里不复用
// FleetConf 的理由相同：两者指向不同的 Gateway 监听器（这里是
// -comfyui-managed-addr，不是 -model-pull-addr），各自带自己的 token。
type ComfyUIManagedConf struct {
	// Gateways are the base URLs of each Gateway replica's
	// -comfyui-managed-addr listener, e.g. http://gateway-1:8093. A
	// replica not listed here is simply never asked, and node_id
	// connected only to it cannot be triggered or queried through this
	// service.
	//
	// Gateways 是各 Gateway 副本 -comfyui-managed-addr 监听器的基础 URL，
	// 例如 http://gateway-1:8093。没有列在这里的副本不会被询问，只连到它
	// 上面的 node_id 也就无法经本服务被触发或查询。
	Gateways []string `json:",optional"`
	// GatewayToken authenticates this service to those listeners. It must
	// match each Gateway's AISW_GATEWAY_COMFYUI_MANAGED_TOKEN.
	//
	// GatewayToken 用于本服务向那些监听器表明身份。它必须与各 Gateway 的
	// AISW_GATEWAY_COMFYUI_MANAGED_TOKEN 一致。
	GatewayToken string `json:",optional"`
	// Timeout bounds one call to one replica. Every configured replica is
	// asked concurrently, so a slow one delays only itself.
	//
	// Timeout 限制对单个副本的单次调用。每个已配置副本都被并发询问，因此
	// 一个慢副本只会拖延它自己。
	Timeout time.Duration `json:",default=3s"`
}

// Enabled reports whether ComfyUI Managed forwarding is configured. Both
// parts are required together, the same reasoning as ModelPullConf.Enabled.
//
// Enabled 报告 ComfyUI Managed 转发是否已配置。两部分必须同时具备，理由与
// ModelPullConf.Enabled 相同。
func (c ComfyUIManagedConf) Enabled() bool {
	return len(c.Gateways) > 0 || c.GatewayToken != ""
}

// RegistryConf configures the Registry TokenAdmin client (STATUS.md's P01).
//
// RegistryConf 配置 Registry TokenAdmin 客户端（STATUS.md 的 P01）。
type RegistryConf struct {
	// Addr is the Registry's TokenAdmin endpoint, host:port.
	//
	// Addr 是 Registry 的 TokenAdmin 端点，形如 host:port。
	Addr string `json:",optional"`
	// CACertFile verifies the Registry's server certificate. Empty uses the
	// host's root store, which only works when the Registry's certificate
	// chains to a public CA; a self-issued Registry CA needs this set.
	//
	// CACertFile 用于校验 Registry 的服务端证书。留空则使用宿主机的根证书库，
	// 这只在 Registry 的证书链最终指向一个公共 CA 时才有效；自签的 Registry
	// CA 需要设置这一项。
	CACertFile string `json:",optional"`
	// AdminToken authenticates this service to TokenAdmin, matching the
	// Registry's -admin-token-file.
	//
	// AdminToken 用于向 TokenAdmin 表明身份，须与 Registry 的
	// -admin-token-file 一致。
	AdminToken string `json:",optional"`
	// Timeout bounds one call to the Registry.
	//
	// Timeout 限制对 Registry 的单次调用。
	Timeout time.Duration `json:",default=5s"`
}

// Enabled reports whether the Registry client is configured. Both Addr and
// AdminToken are required together, the same reasoning as FleetConf.Enabled.
//
// Enabled 报告 Registry 客户端是否已配置。Addr 与 AdminToken 必须同时具备，
// 理由与 FleetConf.Enabled 相同。
func (r RegistryConf) Enabled() bool {
	return r.Addr != "" || r.AdminToken != ""
}

// MetricsHistoryConf configures periodic scraping of Gateway/Registry
// Prometheus text endpoints into rollup history for Console C27.
// Unconfigured (the zero value), the background collector does not start and
// GET /operator/v1/metrics/history is not mounted — the same "no config, no
// route" convention Fleet and Registry already follow.
//
// MetricsHistoryConf 配置定时抓取 Gateway/Registry 的 Prometheus 文本端点、为
// Console C27 落地汇总历史。未配置时(零值)后台采集器不启动，
// GET /operator/v1/metrics/history 也不挂载——与 Fleet、Registry 现有的
// "没配置就没有这条路由"约定一致。
type MetricsHistoryConf struct {
	// GatewayAddrs are Gateway replicas' -metrics-addr endpoints, e.g.
	// "http://gateway-1:9090". Distinct from Fleet.Gateways, which points at
	// adminapi on a different port.
	//
	// GatewayAddrs 是各 Gateway 副本 -metrics-addr 的端点，例如
	// "http://gateway-1:9090"。与 Fleet.Gateways 不同——后者指向 adminapi，
	// 端口不同。
	GatewayAddrs []string `json:",optional"`
	// RegistryAddr is the Registry's -metrics-addr endpoint.
	//
	// RegistryAddr 是 Registry 的 -metrics-addr 端点。
	RegistryAddr string `json:",optional"`
	// Interval is both the scrape cadence and the rollup bucket width:
	// Gateway/Registry counters and gauges are already cumulative, so a
	// scrape at the end of each window is the natural representative value —
	// scraping more often would not improve accuracy, only cost more
	// requests.
	//
	// Interval 既是抓取周期，也是落库的汇总粒度：Gateway/Registry 的计数器与
	// 量表本就是累计值，每个窗口收尾时抓一次就是自然的代表值——抓得更频繁不会
	// 提高准确度，只会多花请求。
	Interval time.Duration `json:",default=5m"`
	// Retention bounds how long a rollup row is kept before cleanup deletes it.
	//
	// Retention 限制一行汇总数据在被清理任务删除前保留多久。
	Retention time.Duration `json:",default=2160h"`
}

// Enabled reports whether the metrics-history collector is configured.
//
// Enabled 报告指标历史采集器是否已配置。
func (m MetricsHistoryConf) Enabled() bool {
	return len(m.GatewayAddrs) > 0 || m.RegistryAddr != ""
}

// Supported database drivers.
//
// PostgreSQL is the primary target because future analytical tables will use
// JSON query and index features. MySQL is supported because
// deployments have it, and because the five base tables this service owns use
// only scalar columns, which both engines express identically. That equivalence
// is what makes dual support cheap right now — and it stops being true the day
// a JSON column lands, which is the point to re-evaluate rather than quietly
// paper over.
//
// 支持的数据库驱动。
//
// PostgreSQL 是首要目标，因为后续分析表会使用 JSON 查询与索引能力。之所以支持 MySQL，是因为
// 有些部署本来就有它，也因为本服务的五张基础表只使用标量列，而两种引擎对标量列的
// 表达完全一致。正是这种等价性让「同时支持两者」在当下代价很低——而它会在某个 JSON 列
// 落地的那天不再成立，那时应当重新评估，而不是悄悄糊过去。
const (
	DriverPostgres = "postgres"
	DriverMySQL    = "mysql"
)

// DatabaseConf is the database connection.
//
// DatabaseConf 是数据库连接配置。
type DatabaseConf struct {
	// Driver selects the engine: DriverPostgres or DriverMySQL.
	//
	// Driver 选择引擎：DriverPostgres 或 DriverMySQL。
	Driver string `json:",default=postgres,options=postgres|mysql"`
	// DSN is the full connection string. Its syntax is the driver's, not
	// ours:
	//
	//   postgres://user:pass@host:5432/aiserveweave?sslmode=require
	//   user:pass@tcp(host:3306)/aiserveweave?charset=utf8mb4&parseTime=True&loc=Local
	//
	// The MySQL form needs parseTime=True: without it the driver returns
	// timestamps as []byte and every time.Time column in this service fails
	// to scan.
	//
	// DSN 是完整连接串。它的语法属于驱动，不属于我们：
	//
	//   postgres://user:pass@host:5432/aiserveweave?sslmode=require
	//   user:pass@tcp(host:3306)/aiserveweave?charset=utf8mb4&parseTime=True&loc=Local
	//
	// MySQL 那种写法必须带 parseTime=True：否则驱动会把时间戳作为 []byte 返回，
	// 本服务中每一个 time.Time 列都会扫描失败。
	DSN string
	// MaxOpenConns bounds the pool. It is set explicitly because gorm's
	// default is unbounded, and an unbounded pool turns a slow query into a
	// connection exhaustion incident on the database rather than a queue here.
	//
	// MaxOpenConns 限制连接池大小。之所以显式设置，是因为 gorm 的默认值是无上限，
	// 而无上限的池会把一个慢查询变成数据库侧的连接耗尽事故，而不是这里的一个队列。
	MaxOpenConns int `json:",default=20"`
	MaxIdleConns int `json:",default=5"`
	// ConnMaxLifetime bounds how long one connection is reused, so a rolling
	// database failover is picked up without restarting this service.
	//
	// ConnMaxLifetime 限制单个连接被复用的时长，好让数据库滚动切换无需重启本服务
	// 即可被感知。
	ConnMaxLifetime time.Duration `json:",default=30m"`
	// AutoMigrate applies embedded versioned SQL at startup for compatibility
	// with local configurations. False only checks the schema; production runs
	// the database-only migration command before starting a service replica.
	//
	// AutoMigrate 在启动时执行内嵌版本 SQL，兼容既有本地配置。false 仅检查 schema；
	// 生产在启动服务副本前，先运行独立的数据库迁移命令。
	AutoMigrate bool `json:",default=false"`
	// MigrationTimeout bounds one migration run, including converting an
	// existing table to time partitions (a full table copy). Zero keeps the
	// 5-minute default; raise it after timing the upgrade on a restored copy.
	//
	// MigrationTimeout 限制一次迁移运行的时长，包括把已有的表转换为按时间分区
	// （一次整表复制）。为零时沿用 5 分钟的默认值；应先在恢复出的副本上计时升级，
	// 再据此调大。
	MigrationTimeout time.Duration `json:",optional"`
	// MaintenanceDSN, when set, is the connection partition DDL runs on —
	// creating future partitions and dropping expired ones — for a
	// deployment whose runtime account (DSN) has no DDL rights. It uses the
	// same Driver and connects as an account allowed to alter the
	// partitioned tables (on PostgreSQL, their owner, usually the migration
	// account). Unset, partition DDL runs on DSN; if that fails, retention
	// falls back to batched row deletes and logs the failure.
	//
	// MaintenanceDSN 非空时，分区 DDL（预建未来分区、删除过期分区）在这个连接上执行，
	// 用于运行账号（DSN）没有 DDL 权限的部署。它使用同一个 Driver，以有权修改这些分区表
	// 的账号连接（PostgreSQL 上须是表的所有者，通常就是迁移账号）。不设置时分区 DDL 在
	// DSN 上执行；若失败，保留期清理退回分批行删除并记录失败。
	MaintenanceDSN string `json:",optional"`
}

// RedisConf is the verification cache.
//
// RedisConf 是校验缓存的配置。
type RedisConf struct {
	Addr     string `json:",optional"`
	Password string `json:",optional"`
	DB       int    `json:",default=0"`
	// TTL bounds how long a verification result is trusted without asking the
	// database again. Generation notifications clear ordinary revocations;
	// this remains their defense-in-depth expiry while the transactional outbox
	// retries publication across crashes.
	//
	// TTL 限制一次校验结果在不再询问数据库的前提下被信任多久。普通吊销由 generation
	// 通知清除；这里保留纵深防御的过期边界，事务 outbox 负责跨崩溃重试发布。
	TTL time.Duration `json:",default=30s"`
}

// AuthConf configures the Console's session tokens.
//
// AuthConf 配置 Console 的会话令牌。
type AuthConf struct {
	// AccessSecret signs session tokens. go-zero's rest layer verifies them
	// with the same value, so the two must never diverge.
	//
	// AccessSecret 用于签发会话令牌。go-zero 的 rest 层用同一个值校验它们，因此两者
	// 绝不能出现分歧。
	AccessSecret string
	// AccessExpire is a session's lifetime.
	//
	// AccessExpire 是一个会话的生命期。
	AccessExpire time.Duration `json:",default=12h"`
}

// minSecretLen is the shortest secret this service will start with. A short
// shared secret in a config file is the kind of thing that survives from a
// local experiment into production, so it is refused at startup rather than
// warned about.
//
// minSecretLen 是本服务愿意启动所需的最短密钥长度。配置文件里一个过短的共享密钥，
// 正是那种会从本地试验一路活到生产的东西，因此这里是启动时拒绝，而不是发个告警。
const minSecretLen = 32

// Validate refuses a configuration that would start an insecure service. It
// checks what a YAML schema cannot: that the secrets are actually secrets.
//
// Validate 拒绝会启动出一个不安全服务的配置。它检查 YAML schema 无法检查的东西：
// 那些密钥是否真的算得上密钥。
func (c Config) Validate() error {
	if c.Database.DSN == "" {
		return errors.New("config: Database.DSN is required")
	}
	if c.Redis.Addr == "" {
		return errors.New("config: Redis.Addr is required for revocable sessions")
	}
	for name, secret := range map[string]string{
		"Auth.AccessSecret": c.Auth.AccessSecret,
		"InternalToken":     c.InternalToken,
		"BootstrapToken":    c.BootstrapToken,
	} {
		if len(secret) < minSecretLen {
			return errors.New("config: " + name + " must be at least 32 characters; generate one with `openssl rand -base64 32`")
		}
	}
	if c.Fleet.Enabled() {
		if len(c.Fleet.Gateways) == 0 {
			return errors.New("config: Fleet.Gateways is required once the fleet inventory is configured")
		}
		if len(c.Fleet.GatewayToken) < minSecretLen {
			return errors.New("config: Fleet.GatewayToken must be at least 32 characters; generate one with `openssl rand -base64 32`")
		}
	}
	if c.ModelPull.Enabled() {
		if len(c.ModelPull.Gateways) == 0 {
			return errors.New("config: ModelPull.Gateways is required once model-pull forwarding is configured")
		}
		if len(c.ModelPull.GatewayToken) < minSecretLen {
			return errors.New("config: ModelPull.GatewayToken must be at least 32 characters; generate one with `openssl rand -base64 32`")
		}
	}
	if c.ComfyUIManaged.Enabled() {
		if len(c.ComfyUIManaged.Gateways) == 0 {
			return errors.New("config: ComfyUIManaged.Gateways is required once comfyui-managed forwarding is configured")
		}
		if len(c.ComfyUIManaged.GatewayToken) < minSecretLen {
			return errors.New("config: ComfyUIManaged.GatewayToken must be at least 32 characters; generate one with `openssl rand -base64 32`")
		}
	}
	if c.TenantStorage.MasterKey != "" && c.TenantStorage.MasterKeyFile != "" {
		return errors.New("config: set at most one of TenantStorage.MasterKey and TenantStorage.MasterKeyFile; generate a key with `openssl rand -base64 32`")
	}
	if c.Ark.MasterKey != "" && c.Ark.MasterKeyFile != "" {
		return errors.New("config: set at most one of Ark.MasterKey and Ark.MasterKeyFile; generate a key with `openssl rand -base64 32`")
	}
	if c.TenantStorage.AllowPrivateEndpoints && !c.TenantStorage.Enabled() {
		return errors.New("config: TenantStorage.AllowPrivateEndpoints needs TenantStorage.MasterKey or TenantStorage.MasterKeyFile")
	}
	if c.RemoteProviders.Enabled() {
		if len(c.RemoteProviders.Gateways) == 0 {
			return errors.New("config: RemoteProviders.Gateways is required once remote providers are configured")
		}
		if (c.RemoteProviders.MasterKey == "") == (c.RemoteProviders.MasterKeyFile == "") {
			return errors.New("config: set exactly one of RemoteProviders.MasterKey and RemoteProviders.MasterKeyFile; generate a key with `openssl rand -base64 32`")
		}
		if len(c.RemoteProviders.GatewayToken) < minSecretLen {
			return errors.New("config: RemoteProviders.GatewayToken must be at least 32 characters; generate one with `openssl rand -base64 32`")
		}
		if !c.Registry.Enabled() {
			return errors.New("config: RemoteProviders needs the Registry block to verify node keys")
		}
	}
	if c.Registry.Enabled() {
		if c.Registry.Addr == "" {
			return errors.New("config: Registry.Addr is required once the Registry client is configured")
		}
		if len(c.Registry.AdminToken) < minSecretLen {
			return errors.New("config: Registry.AdminToken must be at least 32 characters; generate one with `openssl rand -base64 32`")
		}
	}
	if c.MetricsHistory.Enabled() {
		if c.MetricsHistory.Interval <= 0 {
			return errors.New("config: MetricsHistory.Interval must be positive once metrics history is configured")
		}
		if c.MetricsHistory.Retention <= 0 {
			return errors.New("config: MetricsHistory.Retention must be positive once metrics history is configured")
		}
	}
	if c.RequestLogRetention < 0 {
		return errors.New("config: RequestLogRetention must not be negative")
	}
	if c.AlertEvaluationInterval < 0 {
		return errors.New("config: AlertEvaluationInterval must not be negative")
	}
	if c.UsageRecordRetention < 0 {
		return errors.New("config: UsageRecordRetention must not be negative")
	}
	if c.ResponseTurnRetention < 0 {
		return errors.New("config: ResponseTurnRetention must not be negative")
	}
	if c.AuditLogRetention < 0 {
		return errors.New("config: AuditLogRetention must not be negative")
	}
	if c.StudioRunRetention < 0 {
		return errors.New("config: StudioRunRetention must not be negative")
	}
	if c.StudioConversationRetention < 0 {
		return errors.New("config: StudioConversationRetention must not be negative")
	}
	if c.Database.MigrationTimeout < 0 {
		return errors.New("config: Database.MigrationTimeout must not be negative")
	}
	for _, daily := range []struct {
		name  string
		value time.Duration
	}{
		{"RequestLogRetention", c.RequestLogRetention},
		{"ResponseTurnRetention", c.ResponseTurnRetention},
		{"MetricsHistory.Retention", c.MetricsHistory.Retention},
	} {
		if daily.value > MaxDailyPartitionedRetention {
			return fmt.Errorf("config: %s must not exceed 3650 days (87600h); the table is partitioned by day", daily.name)
		}
	}
	if c.Billing.Enabled {
		if err := c.Billing.validate(); err != nil {
			return err
		}
	}
	if c.TenantNodes.Enabled {
		if err := c.TenantNodes.validate(c.Registry); err != nil {
			return err
		}
	}
	if err := c.AgentInstall.validate(c.Registry); err != nil {
		return err
	}
	if _, err := ParseTrustedProxies(c.TrustedProxies); err != nil {
		return err
	}
	if c.Signup.Enabled {
		if c.Signup.MaxPerHour < 0 {
			return errors.New("config: Signup.MaxPerHour must not be negative")
		}
		if err := c.Signup.Limits().Validate(); err != nil {
			return errors.New("config: Signup starting quota is invalid: " + err.Error())
		}
	}
	return nil
}

// validate checks an enabled billing block. The key prefix check catches the
// one mistake that would otherwise surface only at the first checkout: a test
// key pointed at the live API, or the reverse.
//
// validate 校验一个已开启的计费配置块。key 前缀检查拦下一个否则要到第一次结账才会
// 暴露的错误：把 test key 指向 live API，或者反过来。
func (b BillingConf) validate() error {
	if !b.DodoConfigured() && !b.Alipay.Enabled && !b.Ezfp.Enabled {
		return errors.New("config: billing needs Billing.Dodo (APIKey and WebhookSecret), Billing.Alipay.Enabled or Billing.Ezfp.Enabled")
	}
	if b.Alipay.Enabled {
		if err := b.Alipay.validate(); err != nil {
			return err
		}
	}
	if b.Ezfp.Enabled {
		if err := b.Ezfp.validate(); err != nil {
			return err
		}
	}
	if err := b.PriceCatalog.validate(); err != nil {
		return err
	}
	if _, err := b.LedgerLocation(); err != nil {
		return fmt.Errorf("config: Billing.LedgerTimezone %q is not a known IANA time zone", b.LedgerTimezone)
	}
	if b.SignupGrantCredits < 0 || b.SignupGrantCredits > math.MaxInt64/1_000_000 {
		return errors.New("config: Billing.SignupGrantCredits is out of range")
	}
	if b.RefundWindowDays < 0 || b.RefundWindowDays > 3650 {
		return errors.New("config: Billing.RefundWindowDays must be between 0 and 3650")
	}
	if !b.DodoConfigured() {
		return nil
	}
	if b.Dodo.APIKey == "" || b.Dodo.WebhookSecret == "" {
		return errors.New("config: Billing.Dodo.APIKey and Billing.Dodo.WebhookSecret are both required once Dodo is configured")
	}
	switch b.Dodo.Environment {
	case "test", "live":
	default:
		return errors.New("config: Billing.Dodo.Environment must be test or live")
	}
	for _, prefix := range []string{"dodo_test_", "dodo_live_"} {
		if strings.HasPrefix(b.Dodo.APIKey, prefix) && prefix != "dodo_"+b.Dodo.Environment+"_" {
			return errors.New("config: Billing.Dodo.APIKey does not belong to the " + b.Dodo.Environment + " environment")
		}
	}
	parsed, err := url.Parse(b.ReturnURL)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
		return errors.New("config: Billing.ReturnURL must be an absolute http(s) URL once Dodo is configured")
	}
	return nil
}

// validate checks an enabled Alipay block. The API key is checked at start,
// where it is read from the environment.
//
// validate 校验一个已开启的 Alipay 配置块。API Key 在启动时从环境变量读取并检查。
func (a AlipayConf) validate() error {
	if a.CreditsPerUnitMicro <= 0 || a.CreditsPerUnitMicro > MaxAlipayCreditsPerUnitMicro {
		return errors.New("config: Billing.Alipay.CreditsPerUnitMicro must be between 1 and 10^12")
	}
	for name, raw := range map[string]string{"ReturnURL": a.ReturnURL, "BaseURL": a.BaseURL} {
		if raw == "" {
			continue
		}
		parsed, err := url.Parse(raw)
		if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || len(raw) > 512 {
			return errors.New("config: Billing.Alipay." + name + " must be an absolute https URL of at most 512 bytes without credentials")
		}
	}
	return nil
}
