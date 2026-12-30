package tunnel

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/status"

	tunnelv1 "AIServeWeave/api/proto/tunnel/v1"
	"AIServeWeave/common/agentupgradestatus"
	"AIServeWeave/common/cliusagestatus"
	"AIServeWeave/common/comfyuimanagedstatus"
	"AIServeWeave/common/idgen"
	"AIServeWeave/common/modelpullstatus"
	"AIServeWeave/common/nodeload"
	"AIServeWeave/common/remoteprovider"
	"AIServeWeave/common/runtime"
	"AIServeWeave/common/tunnelwire"
)

// ModelPuller is implemented by *modelpull.Puller (STATUS.md's P2 model
// distribution subtask 2). It is declared here as an interface, not a
// concrete dependency on the modelpull package, so control_test.go can fake
// it without touching real HTTP downloads.
//
// ModelPuller 由 *modelpull.Puller 实现（STATUS.md P2 模型分发子任务二）。
// 这里声明成接口而不是直接依赖 modelpull 包的具体类型，好让 control_test.go
// 能用假实现替换，不必触碰真实 HTTP 下载。
type ModelPuller interface {
	// Trigger asks the puller to start pulling names; it never blocks.
	//
	// Trigger 请求 puller 开始拉取 names；它从不阻塞。
	Trigger(names []string)
	// Snapshot returns the current status of every name the puller knows
	// about, sorted by name.
	//
	// Snapshot 返回 puller 已知的每一个名字的当前状态，按名字排序。
	Snapshot() []modelpullstatus.Status
}

// ComfyUIManager is implemented by *comfyuimanaged.Supervisor (STATUS.md's
// P2 ComfyUI Managed Docker deployment, subtask 2). It is declared here as
// an interface, not a concrete dependency on the comfyuimanaged package, the
// same reason ModelPuller is: control_test.go can fake it without shelling
// out to a real docker CLI.
//
// ComfyUIManager 由 *comfyuimanaged.Supervisor 实现（STATUS.md 的 P2 ComfyUI
// Managed Docker 部署子任务二）。这里声明成接口而不是直接依赖 comfyuimanaged
// 包的具体类型，与 ModelPuller 同一个理由：control_test.go 能用假实现替换，不
// 必真的 shell out 到 docker CLI。
type ComfyUIManager interface {
	// Trigger asks the Supervisor to apply action to its one
	// locally-declared Managed instance; it never blocks.
	//
	// Trigger 请求 Supervisor 对它本地已声明的那一个 Managed 实例施加
	// action；它从不阻塞。
	Trigger(action comfyuimanagedstatus.Action)
	// TriggerCustomNodeInstall asks the Supervisor to install name — looked
	// up in its own local allowlist, never accepted as a literal URL — into
	// its one Managed instance (STATUS.md's P2 ComfyUI Managed Docker
	// deployment, subtask 4); it never blocks.
	//
	// TriggerCustomNodeInstall 请求 Supervisor 把 name（在它自己本地的允许
	// 列表里查找，从不接受字面 URL）安装进它的那一个 Managed 实例
	// （STATUS.md 的 P2 ComfyUI Managed Docker 部署子任务四）；它从不阻塞。
	TriggerCustomNodeInstall(name string)
	// Snapshot returns the current status of the one Managed instance this
	// Agent declared locally.
	//
	// Snapshot 返回本 Agent 本地声明的那一个 Managed 实例的当前状态。
	Snapshot() []comfyuimanagedstatus.Status
}

// CLIUsageSource is implemented by *cliusage.Monitor. It is declared here as
// an interface, not a dependency on the cliusage package, the same reason
// ModelPuller is: tests can fake it without running a CLI. Snapshot must
// return cached data without starting a process.
//
// CLIUsageSource 由 *cliusage.Monitor 实现。这里声明成接口而不是依赖 cliusage 包，
// 与 ModelPuller 同一个理由：测试可以用假实现替换，不必运行 CLI。Snapshot 必须只
// 返回缓存数据，不启动任何进程。
type CLIUsageSource interface {
	// Snapshot returns the cached, credential-free quota of every declared CLI.
	//
	// Snapshot 返回每个已声明 CLI 的缓存、不含凭据的额度。
	Snapshot() []cliusagestatus.Account
}

// LoadSource is implemented by *admission.Controller. It is declared here as
// an interface for the reason CLIUsageSource is: tests can fake it without
// sampling the host. Report must return cached data without blocking; false
// means no sample exists yet.
//
// LoadSource 由 *admission.Controller 实现。与 CLIUsageSource 同一个理由声明成接口：
// 测试可以替换它，不必采样主机。Report 必须返回缓存数据、不得阻塞；false 表示尚无样本。
type LoadSource interface {
	Report() (nodeload.Report, bool)
}

// RemoteProvidersStore is implemented by *remoteproviders.Store. It is
// declared here as an interface for the reason ModelPuller is: tests can fake
// it without a node key or a file on disk.
//
// RemoteProvidersStore 由 *remoteproviders.Store 实现。这里声明成接口，理由与
// ModelPuller 相同：测试可以用假实现替换，不需要节点密钥或磁盘文件。
type RemoteProvidersStore interface {
	// Apply queues a sealed bundle for decryption; it never blocks.
	//
	// Apply 把一份已封装的打包排入解密队列；它从不阻塞。
	Apply(version uint64, sealed []byte)
	// Snapshot returns the store's current report.
	//
	// Snapshot 返回存储当前的回报。
	Snapshot() remoteprovider.Report
}

// AgentUpgrader is implemented by *agentupgrade.Checker (STATUS.md's P2
// Agent auto-upgrade subtask 1). It is declared here as an interface, not a
// concrete dependency on the agentupgrade package, the same reason
// ModelPuller is: control_test.go can fake it without a real manifest file.
//
// AgentUpgrader 由 *agentupgrade.Checker 实现（STATUS.md 的 P2 Agent 自动
// 升级子任务一）。这里声明成接口而不是直接依赖 agentupgrade 包的具体类型，
// 与 ModelPuller 同一个理由：control_test.go 能用假实现替换，不需要真实的
// 清单文件。
type AgentUpgrader interface {
	// Trigger asks the Checker to apply action against targetVersion; it
	// never blocks.
	//
	// Trigger 请求 Checker 对 targetVersion 施加 action；它从不阻塞。
	Trigger(action agentupgradestatus.Action, targetVersion string)
	// Status returns the Checker's current status.
	//
	// Status 返回 Checker 当前的状态。
	Status() agentupgradestatus.Status
}

// This file assembles one tunnel — one Agent to one Gateway replica — as a
// state machine over a single Control stream, plus the exponential-backoff
// reconnect loop around it. Everything here is deliberately per-replica: the
// connection state, the backoff attempt counter and the heartbeat accounting
// are private to this Client, so a replica that dies or restarts cannot
// perturb the tunnels to its siblings. The connection table that owns several
// Clients arrives in manager.go (阶段 6).

// clientOperation is the Operation recorded on errors raised by the tunnel's
// connection machinery, so a failure is attributable without a request.
const clientOperation = "tunnel_client"

// Default timings, all from README.md. Each can be overridden in ClientConfig.
const (
	defaultHeartbeatInterval  = 15 * time.Second
	defaultHeartbeatThreshold = 3
	defaultStatusFullInterval = 60 * time.Second
	defaultStatusPollInterval = 2 * time.Second
	defaultHelloTimeout       = 10 * time.Second
	defaultDrainTimeout       = 30 * time.Second
	defaultKeepaliveInterval  = tunnelwire.KeepaliveInterval
	defaultKeepaliveTimeout   = tunnelwire.KeepaliveTimeout
)

// HTTP/2 flow-control windows the Agent advertises for what the Gateway sends
// it. Request payloads flow Gateway → Agent, and a Claude Code turn resends its
// whole context: 0.1–4 MB is routine. With gRPC's 64 KiB starting window the
// Gateway stops after the first 64 KiB of each payload and waits a round trip
// for WINDOW_UPDATE; on a ~350 ms cross-region link that measured about
// +0.45 s for every request above 64 KiB. A stream window as large as the
// biggest tunnel frame never makes a payload wait on its own stream.
//
// They are credit, not buffers: memory is only used by bytes the Gateway
// actually sends, and gRPC already holds a whole message (up to
// MaxTunnelMessageBytes) before delivering it, so the per-message peak is
// unchanged. Fixing them disables gRPC's BDP estimator.
//
// The connection window is small on purpose: it is what keeps a slow transfer
// alive. The Gateway's keepalive counts only bytes it reads, and its ping
// queues behind the payload already handed to the kernel, so on a link of tens
// of KB/s a payload of a few MB outlasts the ping timeout. gRPC returns a
// connection-level WINDOW_UPDATE every quarter of this window, whether or not
// the message is complete, so 2 MiB makes the Gateway hear from the Agent every
// 512 KiB. It limits bytes in flight, not payload size. The price is about one
// extra round trip per further 2 MiB on a link fast enough to fill the window.
//
// Agent 为 Gateway 发来的数据通告的 HTTP/2 流控窗口。请求 payload 从 Gateway 流向
// Agent，Claude Code 每一轮都重发完整上下文，0.1–4 MB 很常见。gRPC 默认起始窗口 64 KiB
// 时，Gateway 每个 payload 发完前 64 KiB 就要停下，等一个往返的 WINDOW_UPDATE；在约
// 350 ms 的跨地域链路上，实测每个超过 64 KiB 的请求多出约 0.45 s。流窗口与最大隧道帧
// 一样大，payload 就不会卡在自己的流上。
//
// 窗口是额度而不是缓冲：只有 Gateway 实际发来的字节才占内存，而 gRPC 本就要攒齐整条
// 消息（最大 MaxTunnelMessageBytes）才交付，单条消息的内存峰值不变。固定窗口会关闭
// gRPC 的 BDP 估算。
//
// 连接窗口有意取小，慢速传输靠它保活。Gateway 的 keepalive 只认自己读到的字节，它的 ping
// 又排在已交给内核的 payload 之后，因此在每秒几十 KB 的链路上，几 MB 的 payload 会拖过 ping
// 超时。无论消息是否收齐，gRPC 每收满该窗口的四分之一就回一个连接级 WINDOW_UPDATE，2 MiB
// 使 Gateway 每 512 KiB 就能读到一次 Agent 的数据。它限制的是在途字节，不是 payload 大小。
// 代价是在足以填满窗口的快链路上，每多 2 MiB 约多一个往返。
const (
	tunnelStreamWindow = int32(tunnelwire.MaxTunnelMessageBytes)
	tunnelConnWindow   = int32(2 << 20)
)

// State is one tunnel's connection state. Each replica has its own; the
// aggregate view of a node lives in manager.go, and metrics.go (阶段 7) maps
// these to the numeric `tunnel_connection_state` series.
type State int

const (
	// StateDisconnected means no Control stream exists and none is being
	// established.
	StateDisconnected State = iota
	// StateConnecting means a Control stream is being opened and Hello sent.
	StateConnecting
	// StateConnected means HelloAck arrived: this replica may dispatch.
	StateConnected
	// StateServing means the slot pool is warmed and standing by. The pool
	// sets it in 阶段 4; until then a tunnel stays in StateConnected.
	StateServing
	// StateReconnecting means the stream broke and a backoff delay is being
	// waited out.
	StateReconnecting
	// StateDraining means in-flight requests are being allowed to finish and
	// no new ones are accepted.
	StateDraining
	// StateFailed is the terminal error state: an identity or authentication
	// problem that reconnecting cannot fix. It requires operator action.
	StateFailed
	// StateRetired is the terminal normal state: the roster says this replica
	// is gone. It produces no alert.
	StateRetired
)

// String renders the state for logs and test failures.
func (s State) String() string {
	switch s {
	case StateDisconnected:
		return "disconnected"
	case StateConnecting:
		return "connecting"
	case StateConnected:
		return "connected"
	case StateServing:
		return "serving"
	case StateReconnecting:
		return "reconnecting"
	case StateDraining:
		return "draining"
	case StateFailed:
		return "failed"
	case StateRetired:
		return "retired"
	default:
		return "state(" + fmt.Sprint(int(s)) + ")"
	}
}

// ErrFatal marks a tunnel failure that reconnecting cannot fix: a rejected or
// expired certificate, a node_id the replica refuses, a malformed handshake.
// The run loop stops and the tunnel enters StateFailed instead of backing off
// forever. Transient failures — an unreachable replica, a dropped stream —
// carry no such marker and are retried.
var ErrFatal = errors.New("tunnel: fatal failure, operator intervention required")

// IsFatal reports whether err is a failure that requires operator
// intervention rather than a reconnect.
func IsFatal(err error) bool { return errors.Is(err, ErrFatal) }

// ErrShutdownRequested is returned by Run when the replica asked the Agent to
// drain and disconnect. Draining has already completed by then. It is a
// normal outcome, not a failure: whether to reconnect is the roster's call
// (阶段 6), never this Client's.
var ErrShutdownRequested = errors.New("tunnel: gateway requested shutdown")

// ControlStream is the Control bidirectional stream, narrowed to what the
// Agent uses. tunnelv1.Tunnel_ControlClient satisfies it, and so does the
// in-memory fake in internal/tunneltest.
type ControlStream interface {
	Send(*tunnelv1.AgentControl) error
	Recv() (*tunnelv1.GatewayControl, error)
	CloseSend() error
}

// ServeStream is one data-plane slot's bidirectional stream, narrowed to what
// the Agent uses. tunnelv1.Tunnel_ServeClient satisfies it, and so does the
// in-memory fake in internal/tunneltest.
type ServeStream interface {
	Send(*tunnelv1.AgentFrame) error
	Recv() (*tunnelv1.GatewayFrame, error)
	CloseSend() error
}

// Transport opens streams to one Gateway replica: one Control stream for the
// connection state machine, and one Serve stream per data-plane slot.
type Transport interface {
	Control(ctx context.Context) (ControlStream, error)
	Serve(ctx context.Context) (ServeStream, error)
	Close() error
}

// BulkTransport is an optional Transport extension that opens bulk-class
// Serve streams on a TCP connection of their own. HTTP/2 keeps a large
// artifact transfer from starving token streams at the flow-control level,
// but not at the TCP level: on a lossy cross-region link, one retransmission
// on a shared connection stalls every stream on it. A Transport without it
// carries bulk slots on the same connection as everything else.
//
// BulkTransport 是可选的 Transport 扩展，在独立的 TCP 连接上打开 bulk 类 Serve 流。
// HTTP/2 在流控层面让大产物传输不至于饿死 token 流，但在 TCP 层面做不到：在有丢包的
// 跨地域链路上，共享连接上的一次重传会卡住其上的所有流。未实现它的 Transport 让 bulk
// 槽与其他流共用同一条连接。
type BulkTransport interface {
	ServeBulk(ctx context.Context) (ServeStream, error)
}

// SecretResolver turns an api_key_ref delivered by the control plane into the
// credential itself. The control plane only ever names a secret, so a
// compromised Gateway learns no credentials; how a name is resolved (file,
// environment, external manager) is 待决问题 4 and is entirely this
// interface's implementation's business.
type SecretResolver interface {
	Resolve(ctx context.Context, ref string) (string, error)
}

// ClientConfig configures one tunnel. Only Endpoint, NodeID, Transport and
// Manager are required; every timing defaults to the README's values.
type ClientConfig struct {
	// NodeID is the node identity, which must match the certificate SAN. The
	// replica drops the stream if Hello disagrees with the certificate.
	NodeID string
	// Endpoint is the replica's host:port, used for logging and as the
	// replica's identity until HelloAck supplies its replica_id.
	Endpoint string
	// AgentVersion is reported in Hello.
	AgentVersion string
	// Labels are operator-assigned facts about this node — region=local,
	// gpu=4090 — that the Gateway's routing rules select on. They describe the
	// machine rather than its load, so they travel with Hello and a reconnect
	// is what re-reads them.
	//
	// Labels 是运维赋予本节点的事实——region=local、gpu=4090——Gateway 的路由规则据此
	// 选择节点。它们描述的是机器而不是它的负载，因此随 Hello 一同传送，重连即重新读取。
	Labels map[string]string
	// Resources describes the node's hardware for the scheduler. It may be
	// nil on a node that does not report hardware.
	Resources *tunnelv1.NodeResources
	// Manager is the local runtime set: its Snapshot feeds status reports and
	// its Add/Replace/Remove apply control-plane configuration.
	Manager runtime.Manager
	// LocalRuntime looks up the current declaration for control-plane Add/Replace.
	// Without a lookup, these updates are refused.
	LocalRuntime func(string) (runtime.Config, bool)
	// Secrets resolves api_key_ref values. A nil resolver refuses any
	// configuration that names one, rather than silently installing a runtime
	// with no credential.
	Secrets SecretResolver
	// ModelPuller drives STATUS.md's P2 model distribution subtask 2: a
	// Gateway-triggered, by-name-only pull of a local manifest entry. Nil is
	// a legitimate value — the same "optional hook" shape as OnRoster and
	// OnSlotHint — and means a GatewayControl_ModelPullTrigger frame is
	// silently ignored and no ModelPullReport is ever sent, matching a node
	// with no manifest configured.
	//
	// ModelPuller 驱动 STATUS.md P2 模型分发子任务二：一次 Gateway 触发的、
	// 只按名字进行的本地清单条目拉取。nil 是一个合法取值——与 OnRoster、
	// OnSlotHint 同一种"可选钩子"形状——意味着 GatewayControl_ModelPullTrigger
	// 帧被静默忽略、也从不发送 ModelPullReport，与一个没有配置清单的节点
	// 表现一致。
	ModelPuller ModelPuller
	// ComfyUIManaged drives STATUS.md's P2 ComfyUI Managed Docker deployment
	// subtask 2: a Gateway-triggered start/stop/restart of this node's one
	// locally-declared Managed ComfyUI instance. Nil is a legitimate value —
	// the same "optional hook" shape as ModelPuller — and means a
	// GatewayControl_ComfyuiManagedAction frame is silently ignored and no
	// ComfyUIManagedReport is ever sent, matching a node with Managed mode
	// disabled.
	//
	// ComfyUIManaged 驱动 STATUS.md P2 ComfyUI Managed Docker 部署子任务二：一
	// 次 Gateway 触发的、对本节点本地已声明的那一个 Managed ComfyUI 实例的
	// start/stop/restart。nil 是一个合法取值——与 ModelPuller 同一种"可选钩子"
	// 形状——意味着 GatewayControl_ComfyuiManagedAction 帧被静默忽略、也从不
	// 发送 ComfyUIManagedReport，与一个未启用 Managed 模式的节点表现一致。
	ComfyUIManaged ComfyUIManager
	// AgentUpgrader drives STATUS.md's P2 Agent auto-upgrade subtask 1: a
	// Gateway-triggered CHECK of this Agent's own local manifest against its
	// running version (UPGRADE and ROLLBACK are accepted but always answered
	// with FAILED/NOT_IMPLEMENTED, see agentupgrade's package doc). Nil is a
	// legitimate value — the same "optional hook" shape as ModelPuller — and
	// means a GatewayControl_AgentUpgradeAction frame is silently ignored and
	// no AgentUpgradeReport is ever sent, matching a node with no upgrade
	// manifest configured.
	//
	// AgentUpgrader 驱动 STATUS.md P2 Agent 自动升级子任务一：一次 Gateway
	// 触发的、对本 Agent 自己本地清单与运行版本的 CHECK（UPGRADE 与
	// ROLLBACK 被接受，但一律回答 FAILED/NOT_IMPLEMENTED，见 agentupgrade 包
	// 文档）。nil 是一个合法取值——与 ModelPuller 同一种"可选钩子"形
	// 状——意味着 GatewayControl_AgentUpgradeAction 帧被静默忽略、也从不发送
	// AgentUpgradeReport，与一个未配置升级清单的节点表现一致。
	AgentUpgrader AgentUpgrader
	// CLIUsage supplies the credential-free subscription quota of the locally
	// declared Codex / Claude Code CLIs, which the tunnel reports to each
	// replica so the console can show it next to the service. Nil is a
	// legitimate value — the same "optional hook" shape as ModelPuller — and
	// means no CLIUsageReport is ever sent.
	//
	// CLIUsage 提供本地已声明的 Codex / Claude Code CLI 不含凭据的订阅额度，隧道把它
	// 上报给每个副本，好让控制台把它显示在对应服务旁。nil 是一个合法取值——与
	// ModelPuller 同一种"可选钩子"形状——意味着从不发送 CLIUsageReport。
	CLIUsage CLIUsageSource
	// Load supplies the live host load and admission verdict carried on every
	// heartbeat. Nil means heartbeats carry no load, which a Gateway reads as
	// "not reported".
	//
	// Load 提供每次心跳携带的实时主机负载与准入判断。nil 表示心跳不带负载，Gateway
	// 会将其读为「未上报」。
	Load LoadSource
	// RemoteProviders receives the sealed hosted provider bundles the control
	// plane provisions and supplies the report sent back. Nil means a
	// RemoteProviders frame is ignored and no report is ever sent.
	//
	// RemoteProviders 接收控制面下发的已封装托管供应商打包，并提供回传的回报。nil 表示
	// 忽略 RemoteProviders 帧、从不发送回报。
	RemoteProviders RemoteProvidersStore

	// HeartbeatInterval is the application-level heartbeat period (15s) and
	// HeartbeatFailureThreshold the number of unanswered heartbeats that
	// declares the replica dead (3).
	HeartbeatInterval         time.Duration
	HeartbeatFailureThreshold int
	// StatusFullInterval is the periodic full reconciliation period (60s);
	// StatusPollInterval is how often Manager.Snapshot is polled for changes
	// worth reporting immediately (2s).
	StatusFullInterval time.Duration
	StatusPollInterval time.Duration
	// HelloTimeout bounds the wait for HelloAck; DrainTimeout bounds how long
	// draining waits for in-flight requests.
	HelloTimeout time.Duration
	DrainTimeout time.Duration
	// StopDrainTimeout bounds the drain when this Agent itself is stopping,
	// where the service manager allows less time than a replica asking the
	// Agent to leave does. Default DrainTimeout.
	//
	// StopDrainTimeout 限定本 Agent 自身停止时的排空时长：此时服务管理器给的时间，比副本
	// 请 Agent 离开时更短。默认等于 DrainTimeout。
	StopDrainTimeout time.Duration
	// BackoffInitial and BackoffMax bound the full-jitter reconnect delay.
	BackoffInitial time.Duration
	BackoffMax     time.Duration
	// Jitter supplies backoff jitter in [0, 1); nil uses a seeded source.
	Jitter func() float64

	// Handler executes the requests the replica dispatches into this
	// tunnel's slots. A nil Handler opens no slot pool at all, which is how a
	// tunnel that only carries control traffic is expressed.
	Handler Handler
	// Slots configures this replica's slot pool. The zero value takes every
	// default from the README.
	Slots SlotConfig

	// InFlight reports how many requests are still running, so draining can
	// wait for them. It defaults to the slot pool's own count; an explicit
	// function overrides it.
	InFlight func() int

	// OnState, OnRoster and OnSlotHint are notification hooks. They are
	// called from the tunnel's own goroutine and must not block: OnRoster
	// hands the roster to the connection table (阶段 6) and OnSlotHint hands
	// watermark advice to the slot pool (阶段 4).
	OnState    func(State)
	OnRoster   func(*tunnelv1.GatewayRoster)
	OnSlotHint func(*tunnelv1.SlotHint)

	// Metrics receives this tunnel's instruments. Nil discards them, which
	// is what an agent with no metrics backend configured gets.
	Metrics runtime.Metrics

	// Clock defaults to runtime.NewSystemClock; every timer in the tunnel
	// runs on it so tests drive an hour of behaviour without sleeping.
	Clock runtime.Clock
	// Logger defaults to slog.Default.
	Logger *slog.Logger
}

func (c *ClientConfig) validate() error {
	var problems []string
	if c.NodeID == "" {
		problems = append(problems, "node_id is required")
	}
	if err := validateEndpoint("endpoint", c.Endpoint); err != nil {
		problems = append(problems, err.Error())
	}
	if c.Manager == nil {
		problems = append(problems, "manager is required")
	}

	setDefaultDuration(&c.HeartbeatInterval, defaultHeartbeatInterval)
	setDefaultDuration(&c.StatusFullInterval, defaultStatusFullInterval)
	setDefaultDuration(&c.StatusPollInterval, defaultStatusPollInterval)
	setDefaultDuration(&c.HelloTimeout, defaultHelloTimeout)
	setDefaultDuration(&c.DrainTimeout, defaultDrainTimeout)
	setDefaultDuration(&c.StopDrainTimeout, c.DrainTimeout)
	if c.HeartbeatFailureThreshold <= 0 {
		c.HeartbeatFailureThreshold = defaultHeartbeatThreshold
	}
	if c.Clock == nil {
		c.Clock = runtime.NewSystemClock()
	}
	if c.Logger == nil {
		c.Logger = slog.Default()
	}

	if len(problems) > 0 {
		return &runtime.RuntimeError{
			Code:      runtime.ErrorInvalidConfig,
			Operation: clientOperation,
			Message:   "invalid tunnel client configuration: " + strings.Join(problems, "; "),
			Cause:     ErrFatal,
		}
	}
	return nil
}

// Client is one tunnel: the Control stream to a single Gateway replica, its
// connection state machine and its reconnect loop.
type Client struct {
	cfg       ClientConfig
	transport Transport
	clock     runtime.Clock
	logger    *slog.Logger
	backoff   *Backoff

	mu    sync.Mutex
	state State
	// metrics is rebound to the replica named by HelloAck, so every sample
	// after the handshake carries the link it describes.
	metrics        *recorder
	replicaID      string
	rtt            time.Duration
	pool           *Pool
	activeReplicas int
	draining       bool
	// retiring holds the pools of links the tunnel has left, until their last
	// request has finished; retireWG tracks the goroutines closing them.
	// retiring 保存隧道已离开的链路的槽池，直到其最后一个请求完成；retireWG 跟踪关闭它们
	// 的协程。
	retiring []*Pool
	retireWG sync.WaitGroup
	// left holds what the replica is told about those links, and leftChanged
	// carries one token when the current Control stream has something to send.
	// left 保存要告知副本的关于这些链路的内容；当前 Control 流有内容要发时 leftChanged
	// 持有一个令牌。
	left        []leftLink
	leftChanged chan struct{}

	// cliUsageReported records that this tunnel has told its replica about a
	// non-empty CLI quota. The replica keeps the last report across
	// reconnects, so from then on an empty quota is sent too, to clear
	// accounts a runtime reload removed.
	// cliUsageReported 记录本隧道曾向其副本报告过非空的 CLI 额度。副本会跨重连保留最后
	// 一份报告，因此此后空额度也照常发送，以清除被运行时重新加载移除的账户。
	cliUsageReported atomic.Bool
}

// NewClient validates cfg and returns a tunnel that is not yet connected.
// Run drives it.
func NewClient(cfg ClientConfig, transport Transport) (*Client, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	if transport == nil {
		return nil, &runtime.RuntimeError{
			Code:      runtime.ErrorInvalidConfig,
			Operation: clientOperation,
			Message:   "transport is required",
			Cause:     ErrFatal,
		}
	}
	return &Client{
		cfg:       cfg,
		transport: transport,
		clock:     cfg.Clock,
		logger: cfg.Logger.With(
			slog.String("node_id", cfg.NodeID),
			slog.String("endpoint", cfg.Endpoint)),
		backoff:        NewBackoff(cfg.BackoffInitial, cfg.BackoffMax, cfg.Jitter),
		metrics:        newRecorder(cfg.Metrics, cfg.NodeID, ""),
		state:          StateDisconnected,
		activeReplicas: 1,
		leftChanged:    make(chan struct{}, 1),
	}, nil
}

// State reports the tunnel's current connection state.
func (c *Client) State() State {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}

// ReplicaID reports the replica identity from HelloAck, empty until the
// handshake has completed once.
func (c *Client) ReplicaID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.replicaID
}

// HeartbeatRTT reports the round trip of the most recent acknowledged
// heartbeat, zero before the first one.
func (c *Client) HeartbeatRTT() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rtt
}

// Run connects to the replica and keeps the tunnel up until ctx is cancelled,
// the replica asks for shutdown, or a fatal failure occurs. Cancelling ctx
// starts a graceful drain rather than cutting the stream, so in-flight
// requests end with a real answer instead of a broken connection.
//
// It returns nil after a clean drain, ErrShutdownRequested when the replica
// asked to be left, and a fatal error (IsFatal) when the tunnel gave up.
// Every other failure is retried with full-jitter backoff and never surfaces.
func (c *Client) Run(ctx context.Context) error {
	// The stream must outlive ctx by the length of the drain, so it hangs off
	// a context this Client cancels itself once draining is done.
	base, stop := context.WithCancel(context.WithoutCancel(ctx))
	// Runs last: any drain is over, so a link still retiring has no more time.
	// 最后执行：此时排空已结束，仍在退役的链路不再有时间。
	defer c.retireWG.Wait()
	defer stop()
	var outageStart time.Time
	var backoffElapsed time.Duration

	for {
		if ctx.Err() != nil {
			return c.stopped()
		}

		c.setState(StateConnecting)
		timing := connectTiming{
			started:        c.clock.Now(),
			outageStart:    outageStart,
			backoffElapsed: backoffElapsed,
			retry:          c.backoff.Attempt(),
		}
		err := c.connectAndServe(ctx, base, &timing)
		ended := c.clock.Now()
		switch {
		case !timing.disconnectedAt.IsZero():
			outageStart = timing.disconnectedAt
		case timing.connected:
			outageStart = ended
		case outageStart.IsZero():
			outageStart = timing.phaseEnd
		}

		switch {
		case err == nil:
			c.setState(StateDisconnected)
			return nil
		case errors.Is(err, ErrShutdownRequested):
			c.setState(StateDisconnected)
			return ErrShutdownRequested
		case IsFatal(err):
			// Counted even though no reconnect follows: a certificate the
			// replica refuses is the single most important reason a tunnel
			// ever ends, and a metric that only counted the retryable half
			// would go quiet exactly when the node goes dark.
			c.recorder().Reconnect(reconnectReasonFor(err))
			c.logger.Error("tunnel failed permanently; operator action required",
				slog.String("error", err.Error()), timing.failure(ended))
			c.setState(StateFailed)
			return err
		case ctx.Err() != nil:
			return c.stopped()
		}

		c.recorder().Reconnect(reconnectReasonFor(err))
		c.setState(StateReconnecting)
		delay := c.backoff.Next()
		c.logger.Warn("tunnel disconnected; reconnecting after backoff",
			append([]any{
				slog.String("error", err.Error()),
				slog.Duration("delay", delay),
				slog.Duration("window", c.backoff.Window()),
				slog.Int("attempt", c.backoff.Attempt()),
				slog.Int("inflight", c.inFlight()),
				timing.failure(ended),
			}, disconnectAttrs(err)...)...)
		backoffStart := c.clock.Now()
		if !c.sleep(ctx, delay) {
			return c.stopped()
		}
		backoffElapsed = c.clock.Now().Sub(backoffStart)
	}
}

// stopped ends a run that the Agent cancelled while no link was up. Requests
// still running on links the tunnel lost get the time a drain would give them.
//
// stopped 结束一次在没有链路时被 Agent 取消的运行。仍在丢失的链路上运行的请求，得到与排空
// 相同的时间。
func (c *Client) stopped() error {
	if len(c.retiringPools()) > 0 {
		c.waitInFlight(c.clock.Now().Add(c.cfg.StopDrainTimeout))
	}
	c.setState(StateDisconnected)
	return nil
}

// link is one Control stream and the slot pool opened beside it. Everything on
// it hangs off ctx.
//
// link 是一条 Control 流及随它打开的槽池，其上的一切都挂在 ctx 上。
type link struct {
	// id names the link to the replica, which cannot tell slots of different
	// links apart otherwise.
	// id 向副本标明这条链路，否则副本无法区分不同链路的槽。
	id     string
	ctx    context.Context
	cancel context.CancelFunc
	stream ControlStream
	reader *controlReader
	// ack is nil when the Agent began stopping before it arrived.
	// ack 为 nil 表示它到达之前 Agent 已开始停止。
	ack *tunnelv1.HelloAck
	// pool is nil when the tunnel carries no data plane. ready is closed once
	// the pool has its minimum slots parked, or at once without a pool.
	// 隧道没有数据面时 pool 为 nil。ready 在槽池停放满最低数量的槽后关闭；没有槽池时立即
	// 关闭。
	pool  *Pool
	ready chan struct{}
	// gone is closed once the tunnel has stopped using the link.
	// gone 在隧道不再使用该链路后关闭。
	gone     chan struct{}
	goneOnce sync.Once
}

func (l *link) leave() { l.goneOnce.Do(func() { close(l.gone) }) }

// close ends every stream of the link. Ordered so cancel unblocks the reader
// before wait collects it: no goroutine outlives a link.
//
// close 结束链路上的所有流。先 cancel 解除 reader 的阻塞，再由 wait 回收它：没有协程比
// 链路活得更久。
func (l *link) close() {
	l.leave()
	if l.pool != nil {
		l.pool.Stop()
	}
	l.cancel()
	l.reader.wait()
	releasePath(l.stream)
}

// connectAndServe runs one connection attempt end to end: dial, handshake,
// then the control loop until something ends it. The loop may hand over to
// another link on the way, when the default network path has recovered.
func (c *Client) connectAndServe(ctx, base context.Context, timing *connectTiming) error {
	l, err := c.openLink(ctx, base, c.transport.Control, timing)
	if err != nil {
		return err
	}
	c.linked(l, timing)
	c.backoff.Reset()
	c.setState(StateConnected)

	// The pool hangs off the link's context, not off ctx: a slot never moves to
	// another link, so a request either finishes where it started or ends with
	// a definite error, as the README requires. Cancelling ctx instead starts a
	// drain, and the slots stay up for it.
	err = c.startPool(l)
	for err == nil {
		var next *defaultLink
		if next, err = c.runControl(ctx, base, l); next == nil {
			break
		}
		if err = c.moveTo(next, l); err != nil {
			break
		}
		l = next.link
		err = c.startPool(l)
	}
	timing.disconnectedAt = c.clock.Now()
	if err != nil && !IsFatal(err) && !errors.Is(err, ErrShutdownRequested) && l.pool != nil {
		c.lose(l)
		return err
	}
	c.mu.Lock()
	c.pool = nil
	c.mu.Unlock()
	l.close()
	return err
}

// openLink opens a Control stream with open and completes the handshake on it.
//
// openLink 用 open 打开一条 Control 流并在其上完成握手。
func (c *Client) openLink(ctx, base context.Context, open func(context.Context) (ControlStream, error), timing *connectTiming) (*link, error) {
	streamCtx, cancel := context.WithCancel(base)

	// There is nothing to drain before the stream is up, so a stopping Agent
	// does not wait for a replica it cannot reach.
	//
	// 流建立之前没有可排空的内容，因此正在停止的 Agent 不等一个连不上的副本。
	stopDial := context.AfterFunc(ctx, cancel)
	controlStart := timing.startPhase(c.clock, "control_open")
	stream, err := open(context.WithValue(streamCtx, connectTimingKey{}, timing))
	timing.endPhase(c.clock, controlStart)
	if !stopDial() && err == nil {
		err = ctx.Err()
		releasePath(stream)
	}
	if err != nil {
		cancel()
		return nil, c.streamError("dial", err)
	}

	l := &link{
		id: idgen.New(), ctx: streamCtx, cancel: cancel,
		stream: stream, reader: startControlReader(streamCtx, stream),
		ready: make(chan struct{}), gone: make(chan struct{}),
	}
	if l.ack, err = c.handshake(ctx, l, timing); err != nil {
		l.close()
		return nil, err
	}
	return l, nil
}

// linked records that the tunnel now runs on l.
//
// linked 记录隧道现在运行在 l 上。
func (c *Client) linked(l *link, timing *connectTiming) {
	if l.ack == nil {
		return
	}
	c.mu.Lock()
	c.replicaID = l.ack.GetReplicaId()
	c.metrics = c.metrics.forReplica(l.ack.GetReplicaId())
	c.mu.Unlock()
	timing.connected = true
	c.logger.Info("tunnel connected", slog.String("replica_id", l.ack.GetReplicaId()), timing.logValue())
}

// handshake sends Hello and requires HelloAck as the very first frame.
// A wrong frame or a rejected certificate is fatal: dialling again cannot fix
// either. A replica that stays silent past HelloTimeout is not: TCP and TLS
// already succeeded, so it is most likely starting up, overloaded or paused,
// and a later attempt under the usual backoff can succeed. Treating that as
// fatal would leave this replica's tunnel down until the roster changed, and
// stop the whole Agent when it is the only replica. It returns neither an ack
// nor an error when ctx ended first.
func (c *Client) handshake(ctx context.Context, l *link, timing *connectTiming) (*tunnelv1.HelloAck, error) {
	stream, reader := l.stream, l.reader
	hello := &tunnelv1.AgentControl{Body: &tunnelv1.AgentControl_Hello{Hello: &tunnelv1.Hello{
		NodeId:       c.cfg.NodeID,
		AgentVersion: c.cfg.AgentVersion,
		Resources:    c.cfg.Resources,
		RuntimeIds:   c.helloRuntimeIDs(),
		Labels:       c.cfg.Labels,
		LinkId:       l.id,
	}}}
	sendStart := timing.startPhase(c.clock, "hello_send")
	err := stream.Send(hello)
	if err == nil {
		// Without waiting for the ack: until the replica knows which links are
		// gone, it keeps writing requests to slots nobody reads.
		// 不等应答：副本得知哪些链路已离开之前，会一直把请求写到无人读取的槽上。
		err = c.sendLeftLinks(stream)
	}
	timing.endPhase(c.clock, sendStart)
	if err != nil {
		return nil, c.streamError("send hello", err)
	}

	ackStart := timing.startPhase(c.clock, "hello_ack")
	timer, stop := c.clock.NewTimer(c.cfg.HelloTimeout)
	defer stop()

	select {
	case frame := <-reader.frames:
		timing.endPhase(c.clock, ackStart)
		ack := frame.GetAck()
		if ack == nil {
			return nil, fatalClientError(runtime.ErrorProtocol,
				"gateway answered Hello with "+controlFrameName(frame)+", want HelloAck", nil)
		}
		return ack, nil
	case err := <-reader.errs:
		timing.endPhase(c.clock, ackStart)
		return nil, c.streamError("await hello ack", err)
	case <-timer:
		timing.endPhase(c.clock, ackStart)
		markControlTimeout(stream)
		return nil, &runtime.RuntimeError{
			Code:      runtime.ErrorTimeout,
			Operation: clientOperation,
			Message:   "gateway did not answer Hello within " + c.cfg.HelloTimeout.String(),
			Retryable: true,
		}
	case <-ctx.Done():
		return nil, nil
	}
}

func (c *Client) helloRuntimeIDs() []string {
	snaps := c.cfg.Manager.Snapshot()
	ids := make([]string, 0, len(snaps))
	for _, s := range snaps {
		ids = append(ids, s.Descriptor.ID)
	}
	return ids
}

// startPool opens l's slot pool. A tunnel with no Handler has no data plane and
// stays in StateConnected.
func (c *Client) startPool(l *link) error {
	if c.cfg.Handler == nil {
		close(l.ready)
		return nil
	}

	c.mu.Lock()
	replicaID, active, draining := c.replicaID, c.activeReplicas, c.draining
	c.mu.Unlock()

	pool, err := NewPool(PoolConfig{
		NodeID:         c.cfg.NodeID,
		ReplicaID:      replicaID,
		LinkID:         l.id,
		Slots:          c.cfg.Slots,
		Handler:        c.cfg.Handler,
		ActiveReplicas: active,
		OnServing:      c.onServing,
		Metrics:        c.cfg.Metrics,
		Clock:          c.clock,
		Logger:         c.cfg.Logger,
	}, c.transport)
	if err != nil {
		return err
	}
	// Set before Start so a tunnel that reconnects while its replica is
	// draining never warms a slot the replica will not use.
	pool.SetDraining(draining)
	pool.warm = l.ready
	for _, p := range c.retiringPools() {
		p.silence()
	}
	if err := pool.Start(l.ctx); err != nil {
		return err
	}
	l.pool = pool

	c.mu.Lock()
	c.pool = pool
	c.mu.Unlock()
	return nil
}

// currentPool returns the live slot pool, nil when the tunnel is between
// connections or carries no data plane.
func (c *Client) currentPool() *Pool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pool
}

// onServing moves the tunnel between connected and serving as the pool gains
// and loses its slots. It never overrides a terminal or transitional state:
// a pool shutting down during a drain must not report the tunnel back as
// connected. A pool being replaced loses its slots while the current one
// serves, which changes nothing either.
func (c *Client) onServing(serving bool) {
	c.mu.Lock()
	state, pool := c.state, c.pool
	c.mu.Unlock()
	if !serving && pool != nil && pool.isServing() {
		return
	}
	switch {
	case serving && state == StateConnected:
		c.setState(StateServing)
	case !serving && state == StateServing:
		c.setState(StateConnected)
	}
}

// SetActiveReplicas records how many replicas the roster marks active, so
// this tunnel takes its share of the node's slot budget. 阶段 6 calls it on
// every roster change; until then a single tunnel owns the whole budget.
func (c *Client) SetActiveReplicas(n int) {
	if n < 1 {
		n = 1
	}
	c.mu.Lock()
	c.activeReplicas = n
	pool := c.pool
	c.mu.Unlock()
	if pool != nil {
		pool.SetActiveReplicas(n)
	}
}

// SetDraining stops or resumes refilling this tunnel's slot pool. The roster
// handling (manager.go) calls it when a replica is marked draining: the
// replica stops dispatching, so the parked slots go back and none replace
// them, while the requests already running finish normally.
func (c *Client) SetDraining(draining bool) {
	c.mu.Lock()
	c.draining = draining
	pool := c.pool
	c.mu.Unlock()
	if pool != nil {
		pool.SetDraining(draining)
	}
	// A retiring pool never resumes.
	// 退役中的槽池不会恢复。
	if draining {
		for _, p := range c.retiringPools() {
			p.SetDraining(true)
		}
	}
}

// DrainLocal stops this tunnel from accepting newly dispatched work and
// blocks until its in-flight requests reach zero or timeout passes,
// whichever comes first. Unlike drain (control.go), it is triggered by this
// Agent's own code (STATUS.md's P2 Agent auto-upgrade subtask 2) rather than
// a Gateway-sent Shutdown frame, so it neither announces Draining over the
// stream nor half-closes it — the tunnel keeps running, just with dispatch
// paused, so the Agent can decide afterward whether to actually replace
// itself or resume normally.
//
// DrainLocal 让这条隧道停止接受新派发的工作，并阻塞直到在途请求归零或
// timeout 用尽，以先到者为准。与 drain（control.go）不同，它是由本 Agent
// 自己的代码触发的（STATUS.md P2 Agent 自动升级子任务二），而不是 Gateway
// 下发的 Shutdown 帧，因此既不通过流公告 Draining，也不半关闭它——隧道本身
// 继续运行，只是暂停派发，让 Agent 之后再决定是真的替换自己还是恢复正常。
func (c *Client) DrainLocal(timeout time.Duration) {
	c.SetDraining(true)
	c.waitInFlight(c.clock.Now().Add(timeout))
}

// SlotStats reports this tunnel's slot occupancy, zero when no pool is up.
func (c *Client) SlotStats() PoolStats {
	if pool := c.currentPool(); pool != nil {
		return pool.Stats()
	}
	return PoolStats{}
}

// sleep waits out d, returning false when ctx ended first.
func (c *Client) sleep(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer, stop := c.clock.NewTimer(d)
	defer stop()
	select {
	case <-timer:
		return true
	case <-ctx.Done():
		return false
	}
}

func (c *Client) setState(s State) {
	c.mu.Lock()
	changed := c.state != s
	c.state = s
	rec := c.metrics
	c.mu.Unlock()
	if !changed {
		return
	}
	rec.ConnectionState(s)
	if c.cfg.OnState != nil {
		c.cfg.OnState(s)
	}
}

// recorder returns the metrics recorder bound to whatever replica this
// tunnel currently knows it reached.
func (c *Client) recorder() *recorder {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.metrics
}

// streamError classifies a Control stream failure. Authentication failures
// mean this node's identity is not accepted and are fatal; everything else is
// a transport problem worth another attempt.
func (c *Client) streamError(what string, err error) error {
	if IsFatal(err) {
		return err
	}
	if st, ok := status.FromError(err); ok {
		switch st.Code() {
		case codes.Unauthenticated, codes.PermissionDenied:
			return fatalClientError(runtime.ErrorUnauthorized,
				"gateway rejected this node's identity on "+what+": "+st.Code().String(), err)
		case codes.Unimplemented:
			return fatalClientError(runtime.ErrorProtocol,
				"gateway does not implement the tunnel service", err)
		}
	}
	return &runtime.RuntimeError{
		Code:      runtime.ErrorConnection,
		Operation: clientOperation,
		Message:   "control stream failed on " + what,
		Retryable: true,
		Cause:     err,
	}
}

// fatalClientError builds an error that stops the run loop.
func fatalClientError(code runtime.ErrorCode, msg string, cause error) *runtime.RuntimeError {
	return &runtime.RuntimeError{
		Code:      code,
		Operation: clientOperation,
		Message:   msg,
		Retryable: false,
		Cause:     errors.Join(ErrFatal, cause),
	}
}

func setDefaultDuration(d *time.Duration, def time.Duration) {
	if *d <= 0 {
		*d = def
	}
}

// -----------------------------------------------------------------------
// gRPC transport
// -----------------------------------------------------------------------

// Each replica uses independent mTLS connections for control, inference and
// bulk. TCP retransmissions on a data connection cannot block heartbeat ACKs.
// 每个副本的控制、推理和大文件传输独立建连，数据连接的 TCP 重传不会挡住心跳应答。
type grpcTransport struct {
	controlConn     *grpc.ClientConn
	controlClient   tunnelv1.TunnelClient
	inferenceConn   *grpc.ClientConn
	inferenceClient tunnelv1.TunnelClient
	bulkConn        *grpc.ClientConn
	bulkClient      tunnelv1.TunnelClient
	timing          *grpcConnectTiming
	path            string
}

// NewGRPCTransport dials one Gateway replica with the node identity. The
// keepalive parameters default to tunnelwire's KeepaliveInterval and
// KeepaliveTimeout; the interval is short enough to keep a home NAT's session
// table from dropping an idle tunnel. The connection is lazy: failures surface
// on the first stream. When the Control stream goes silent, the next one is
// opened over new connections.
//
// NewGRPCTransport 用节点身份连接一个 Gateway 副本。keepalive 参数默认取 tunnelwire 的
// KeepaliveInterval 与 KeepaliveTimeout；间隔足够短，家用 NAT 的会话表不会丢弃空闲隧道。连接
// 是惰性的：失败在第一条流上暴露。Control 流无响应后，下一条流经新连接打开。
func NewGRPCTransport(endpoint string, id *Identity, keepaliveInterval, keepaliveTimeout time.Duration) (Transport, error) {
	return NewFallbackGRPCTransport(endpoint, id, keepaliveInterval, keepaliveTimeout, nil, slog.Default())
}

func newGRPCTransport(endpoint string, id *Identity, keepaliveInterval, keepaliveTimeout time.Duration, dial DirectDial) (Transport, error) {
	if err := validateEndpoint("endpoint", endpoint); err != nil {
		return nil, fatalClientError(runtime.ErrorInvalidConfig, err.Error(), nil)
	}
	if id == nil {
		return nil, fatalClientError(runtime.ErrorInvalidConfig,
			"a node identity is required: the tunnel is always mutually authenticated", nil)
	}
	setDefaultDuration(&keepaliveInterval, defaultKeepaliveInterval)
	setDefaultDuration(&keepaliveTimeout, defaultKeepaliveTimeout)

	creds := credentials.NewTLS(id.TLSConfig())
	timing := &grpcConnectTiming{}
	path := "default"
	controlDial := dial
	if dial != nil {
		path = "direct"
		controlDial = timing.observeDirectDial(dial)
	}
	connError := func(err error) error {
		return &runtime.RuntimeError{
			Code:      runtime.ErrorConnection,
			Operation: clientOperation,
			Message:   "cannot create a tunnel client for " + endpoint,
			Retryable: true,
			Cause:     err,
		}
	}
	controlCreds := &timedTunnelCredentials{TransportCredentials: creds, timing: timing}
	controlConn, err := newClientConn(endpoint, controlDial, tunnelDialOptions(controlCreds, keepaliveInterval, keepaliveTimeout)...)
	if err != nil {
		return nil, connError(err)
	}
	// Data connections dial lazily when their first slot opens. Only control
	// records connect timings, including when using the direct network path.
	// 数据连接在各自首个槽打开时拨号。默认和直连路径都只对控制连接计时。
	openData := func() (*grpc.ClientConn, error) {
		return newClientConn(endpoint, dial, tunnelDialOptions(creds, keepaliveInterval, keepaliveTimeout)...)
	}
	inferenceConn, err := openData()
	if err != nil {
		_ = controlConn.Close()
		return nil, connError(err)
	}
	bulkConn, err := openData()
	if err != nil {
		_ = inferenceConn.Close()
		_ = controlConn.Close()
		return nil, connError(err)
	}
	return &grpcTransport{
		controlConn:     controlConn,
		controlClient:   tunnelv1.NewTunnelClient(controlConn),
		inferenceConn:   inferenceConn,
		inferenceClient: tunnelv1.NewTunnelClient(inferenceConn),
		bulkConn:        bulkConn,
		bulkClient:      tunnelv1.NewTunnelClient(bulkConn),
		timing:          timing,
		path:            path,
	}, nil
}

// tunnelDialOptions applies the same transport settings to all three connections.
// tunnelDialOptions 为三条连接应用相同的传输设置。
func tunnelDialOptions(creds credentials.TransportCredentials, keepaliveInterval, keepaliveTimeout time.Duration) []grpc.DialOption {
	return []grpc.DialOption{
		grpc.WithTransportCredentials(creds),
		grpc.WithKeepaliveParams(keepalive.ClientParameters{
			Time:                keepaliveInterval,
			Timeout:             keepaliveTimeout,
			PermitWithoutStream: true,
		}),
		// A native Messages request arrives inline in one frame and may be
		// as large as the Messages API allows; gRPC's 4 MiB default would
		// refuse it before any code here runs.
		// 原生 Messages 请求内联在一个帧里，可以达到 Messages API 允许的大小；gRPC 默认的
		// 4 MiB 会在这里的代码运行之前就拒绝它。
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(tunnelwire.MaxTunnelMessageBytes)),
		// See tunnelStreamWindow: large enough not to stall on WINDOW_UPDATE
		// round trips, small enough per connection to keep updates coming.
		// 见 tunnelStreamWindow：大到不必卡在等 WINDOW_UPDATE 的往返上，连接级又小到能持续
		// 回传更新。
		grpc.WithStaticStreamWindowSize(tunnelStreamWindow),
		grpc.WithStaticConnWindowSize(tunnelConnWindow),
	}
}

func (t *grpcTransport) Control(ctx context.Context) (ControlStream, error) {
	timing, ok := ctx.Value(connectTimingKey{}).(*connectTiming)
	if !ok {
		return t.controlClient.Control(ctx)
	}
	state := t.controlConn.GetState()
	start := time.Now()
	stream, err := t.controlClient.Control(ctx)
	end := time.Now()
	timing.attrs = append(timing.attrs, slog.String("path", t.path), slog.String("grpc_state_at_start", state.String()))
	timing.attrs = append(timing.attrs, t.timing.attrs(start, end, err == nil)...)
	return stream, err
}

func (t *grpcTransport) Serve(ctx context.Context) (ServeStream, error) {
	return t.inferenceClient.Serve(ctx)
}

// ServeBulk implements BulkTransport.
func (t *grpcTransport) ServeBulk(ctx context.Context) (ServeStream, error) {
	return t.bulkClient.Serve(ctx)
}

func (t *grpcTransport) Close() error {
	return errors.Join(t.controlConn.Close(), t.inferenceConn.Close(), t.bulkConn.Close())
}
