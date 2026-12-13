// Package logic is the control plane's business layer: the rules about who
// may do what, what gets audited, and what a caller is allowed to learn from a
// failure.
//
// It depends on the narrow interfaces in store and on an injected clock, and
// on nothing from the HTTP layer. A handler translates JSON to a call here and
// a result back; every decision worth testing is made in this package, which
// is why its tests need neither a database nor a listening port.
//
// logic 包是控制面的业务层：谁可以做什么、什么要写审计、以及调用方能从一次失败中
// 得知多少，这些规则都在这里。
//
// 它依赖 store 中的窄接口与一个注入的时钟，不依赖 HTTP 层的任何东西。handler 只负责
// 把 JSON 翻译成对这里的一次调用、再把结果翻译回去；每一个值得测试的决定都在本包做出，
// 这也是它的测试既不需要数据库、也不需要监听端口的原因。
package logic

import (
	"context"
	"errors"
	"net/mail"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"

	"AIServeWeave/common/comfyuimanagedstatus"
	"AIServeWeave/common/quota"
	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/agentenrollment"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/comfyuimanagedrouter"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/mailer"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/model"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/modelpullrouter"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/registryclient"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/session"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/signupcode"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/store"
)

// Errors this layer returns. They are deliberately coarse: a caller learns
// that a request was refused, not which of several checks refused it.
//
// 本层返回的错误。它们刻意是粗粒度的：调用方得知请求被拒绝，但不会得知是若干检查中的
// 哪一个拒绝了它。
var (
	// ErrInvalidCredentials covers an unknown email, a wrong password and a
	// suspended account alike. Distinguishing them turns the sign-in form
	// into an account enumeration oracle.
	//
	// ErrInvalidCredentials 同时覆盖「email 不存在」「密码错误」与「账户已停用」。
	// 区分它们会把登录表单变成一个账户枚举的探询接口。
	ErrInvalidCredentials = errors.New("logic: invalid credentials")
	// ErrNotFound is a row the caller may not have, whether because it does
	// not exist or because it belongs to someone else.
	//
	// ErrNotFound 表示调用方不能拥有的一行，无论是因为它不存在，还是因为它属于别人。
	ErrNotFound = errors.New("logic: not found")
	// ErrConflict is a uniqueness violation the caller could have avoided,
	// such as reusing an email.
	//
	// ErrConflict 是调用方本可以避免的唯一性冲突，例如重复使用一个 email。
	ErrConflict = errors.New("logic: conflict")
	// ErrInvalidInput is a request this layer will not act on.
	//
	// ErrInvalidInput 表示本层不会执行的请求。
	ErrInvalidInput = errors.New("logic: invalid input")
	// ErrForbidden is a request the caller's role does not permit.
	//
	// ErrForbidden 表示调用方的角色不允许的请求。
	ErrForbidden = errors.New("logic: forbidden")
	// ErrUnavailable means a required security dependency could not answer.
	// Callers must not turn it into an accepted request or an invalid-credential
	// response.
	//
	// ErrUnavailable 表示必需的安全依赖无法作答。调用方既不能因此放行请求，也不能
	// 把它伪装成凭据无效。
	ErrUnavailable = errors.New("logic: unavailable")
	// ErrRegistryUnconfigured is returned by every platform node-ops method
	// when no RegistryClient was given to New — see WithRegistryClient.
	//
	// ErrRegistryUnconfigured 在没有通过 WithRegistryClient 向 New 提供
	// RegistryClient 时，由每一个平台节点操作方法返回。
	ErrRegistryUnconfigured = errors.New("logic: the Registry client is not configured")
	// ErrModelPullRouterUnconfigured is returned by TriggerModelPull when no
	// ModelPullRouter was given to New — see WithModelPullRouter.
	//
	// ErrModelPullRouterUnconfigured 在没有通过 WithModelPullRouter 向 New
	// 提供 ModelPullRouter 时，由 TriggerModelPull 返回。
	ErrModelPullRouterUnconfigured = errors.New("logic: the model-pull router is not configured")
	// ErrComfyUIManagedRouterUnconfigured is returned by
	// TriggerComfyUIManagedAction when no ComfyUIManagedRouter was given to
	// New — see WithComfyUIManagedRouter.
	//
	// ErrComfyUIManagedRouterUnconfigured 在没有通过
	// WithComfyUIManagedRouter 向 New 提供 ComfyUIManagedRouter 时，由
	// TriggerComfyUIManagedAction 返回。
	ErrComfyUIManagedRouterUnconfigured = errors.New("logic: the comfyui-managed router is not configured")
)

// bcryptCost is the work factor for user passwords. It applies to passwords
// only — see apikey.Hash for why API keys use a fast hash instead, and why
// that is not an inconsistency.
//
// bcryptCost 是用户密码的工作因子。它只适用于密码——API Key 为何改用快速哈希、以及
// 那为什么不算前后矛盾，见 apikey.Hash。
const bcryptCost = bcrypt.DefaultCost

// Invalidator drops a cached verification. Revocation calls it so a revoked
// key stops working immediately rather than when a cache entry expires.
//
// It is an interface here, and implemented in the cache package, so this layer
// stays free of Redis: the rule is "revocation takes effect now", not "Redis
// is involved".
//
// Invalidator 丢弃一条已缓存的校验结果。吊销流程会调用它，好让被吊销的 key 立刻停止
// 工作，而不是等某个缓存条目过期。
//
// 它在这里是一个接口、由 cache 包实现，从而让本层与 Redis 无关：规则是「吊销立即
// 生效」，而不是「必须有 Redis 参与」。
type Invalidator interface {
	Invalidate(ctx context.Context, keyHash string)
	InvalidateAll(ctx context.Context)
}

// RegistryClient forwards node-identity operations to the Registry
// (STATUS.md's P01): the identity ledger (approval, disable, maintenance)
// lives there, not in this service's database, so this layer's platform
// node-ops methods are thin translations onto this interface plus an audit
// write, never a second copy of the ledger's state. It is an interface here,
// implemented by registryclient.Client, for the same reason Invalidator is:
// this layer's tests substitute a fake and stay free of gRPC and a real
// Registry process.
//
// RegistryClient 把节点身份操作转发给 Registry（STATUS.md 的 P01）：身份账本
// （审批、禁用、维护）活在那里，不在本服务的数据库里，因此本层的平台节点
// 操作方法只是对这个接口的一层薄翻译外加一条审计记录，绝不是账本状态的
// 第二份拷贝。它在这里是一个接口、由 registryclient.Client 实现，理由与
// Invalidator 相同：本层的测试可以替换一个假件，从而无需 gRPC 与一个真实的
// Registry 进程。
type RegistryClient interface {
	ApproveNode(ctx context.Context, nodeID string) error
	DisableNode(ctx context.Context, nodeID string) error
	EnableNode(ctx context.Context, nodeID string) error
	SetMaintenance(ctx context.Context, nodeID string) error
	ClearMaintenance(ctx context.Context, nodeID string) error
	ListNodeStates(ctx context.Context) ([]registryclient.NodeState, error)
}

// AgentEnrollment prepares public certificates and new-node credential archives.
//
// AgentEnrollment 准备公开证书和新节点凭据压缩包。
type AgentEnrollment interface {
	CA() (agentenrollment.Certificate, error)
	Create(context.Context, string, string, time.Duration) (agentenrollment.Bundle, error)
}

// NodeEnrollment issues an enrollment bundle for a node ID the caller chose,
// as agentenrollment.Service.CreateNode does.
//
// NodeEnrollment 为调用方选定的节点 ID 签发接入包，即 agentenrollment.Service.CreateNode。
type NodeEnrollment interface {
	CreateNode(ctx context.Context, nodeID, registry, gateway string, ttl time.Duration) (agentenrollment.Bundle, error)
}

// ModelPullRouter forwards STATUS.md's P2 model distribution subtask two's
// per-node pull trigger to whichever Gateway replica currently holds
// node_id's connection. It is an interface, implemented by
// modelpullrouter.Router, for the same reason RegistryClient is: this
// layer's tests substitute a fake and stay free of a real Gateway replica.
//
// Unlike RegistryClient this layer only forwards the write (Trigger); the
// read (Status) is served straight from ctx.ModelPullRouter in the handler
// package, the same split Fleet's own Nodes/Models reads already use —
// there is no audit entry or actor-scoped rule for reading back a status
// that a write's own audit trail does not already need.
//
// ModelPullRouter 把 STATUS.md P2 模型分发子任务二里针对单个节点的拉取触发，
// 转发给当前持有 node_id 连接的那个 Gateway 副本。它在这里是一个接口、由
// modelpullrouter.Router 实现，理由与 RegistryClient 相同：本层的测试可以
// 替换一个假件，从而无需一个真实的 Gateway 副本。
//
// 与 RegistryClient 不同，本层只转发写操作（Trigger）；读操作（Status）直接
// 由 handler 包从 ctx.ModelPullRouter 提供服务，与 Fleet 自己的 Nodes/Models
// 读取采用的是同一种切分——回读一个状态不需要审计记录，也没有比写操作自己
// 的审计线索更多的、按行为人限定范围的规则。
type ModelPullRouter interface {
	Trigger(ctx context.Context, nodeID string, names []string) (modelpullrouter.Result, error)
}

// ComfyUIManagedRouter forwards STATUS.md's P2 ComfyUI Managed Docker
// deployment subtask two's per-node lifecycle action trigger to whichever
// Gateway replica currently holds node_id's connection. It is an interface,
// implemented by comfyuimanagedrouter.Router, for the same reason
// ModelPullRouter is: this layer's tests substitute a fake and stay free of
// a real Gateway replica.
//
// Like ModelPullRouter this layer only forwards the write (Trigger); the
// read (Status) is served straight from ctx.ComfyUIManagedRouter in the
// handler package — the same split.
//
// ComfyUIManagedRouter 把 STATUS.md P2 ComfyUI Managed Docker 部署子任务二
// 里针对单个节点的生命周期动作触发，转发给当前持有 node_id 连接的那个
// Gateway 副本。它在这里是一个接口、由 comfyuimanagedrouter.Router 实现，
// 理由与 ModelPullRouter 相同：本层的测试可以替换一个假件，从而无需一个
// 真实的 Gateway 副本。
//
// 与 ModelPullRouter 相同，本层只转发写操作（Trigger）；读操作（Status）
// 直接由 handler 包从 ctx.ComfyUIManagedRouter 提供服务——同一种切分。
type ComfyUIManagedRouter interface {
	Trigger(ctx context.Context, nodeID string, action comfyuimanagedstatus.Action) (comfyuimanagedrouter.Result, error)
	// InstallCustomNode forwards a by-name custom node install trigger
	// (STATUS.md's P2 ComfyUI Managed Docker deployment, subtask 4), the
	// same forward-only split Trigger documents.
	//
	// InstallCustomNode 转发一次按名字触发的自定义节点安装（STATUS.md 的
	// P2 ComfyUI Managed Docker 部署子任务四），与 Trigger 文档所述同一种
	// 只转发的切分。
	InstallCustomNode(ctx context.Context, nodeID, name string) (comfyuimanagedrouter.Result, error)
}

// Service is the business layer. Construct one with New.
//
// Service 是业务层。用 New 构造。
type Service struct {
	store                store.Store
	clock                runtime.Clock
	invalidator          Invalidator
	sessions             session.Store
	registryClient       RegistryClient
	agentEnrollment      AgentEnrollment
	enrollmentAddrs      [2]string
	modelPullRouter      ModelPullRouter
	comfyUIManagedRouter ComfyUIManagedRouter
	billing              *BillingConfig
	alipayCache          *alipayCache
	ezfpAttempts         *attemptGate
	accountSales         bool
	tenantNodes          *TenantNodeConfig
	nodeProviders        *NodeProviderConfig
	tenantStorage        *TenantStorageConfig
	ark                  *ArkConfig
	agentInstall         *AgentInstallConfig
	priceCatalog         *PriceCatalogConfig
	pricingCache         *usagePricingCache
	signupMailer         mailer.Sender
	signupCodes          signupcode.Store
}

// Option configures a Service.
//
// Option 用于配置 Service。
type Option func(*Service)

// WithInvalidator gives the Service a cache to invalidate on revocation.
// Without one, revocation is still correct — the database is the source of
// truth — but a cached verification lives until its TTL.
//
// WithInvalidator 为 Service 提供一个在吊销时需要失效的缓存。没有它时吊销依然正确
// ——数据库才是事实来源——但一条已缓存的校验结果会一直存活到它的 TTL 结束。
func WithInvalidator(invalidator Invalidator) Option {
	return func(s *Service) { s.invalidator = invalidator }
}

// WithSessions gives the Service its authoritative session store.
//
// WithSessions 为 Service 提供权威会话存储。
func WithSessions(sessions session.Store) Option {
	return func(s *Service) { s.sessions = sessions }
}

// WithRegistryClient gives the Service a way to reach the Registry's
// TokenAdmin service. Without one, every platform node-ops method
// (ApproveNode, DisableNode, ...) returns ErrRegistryUnconfigured — a
// deployment with no platform-operator console configured has no reason to
// let this service reach the Registry at all, and the methods must say so
// rather than nil-panic.
//
// WithRegistryClient 为 Service 提供一条通往 Registry TokenAdmin 服务的路径。
// 没有它，每一个平台节点操作方法（ApproveNode、DisableNode……）都会返回
// ErrRegistryUnconfigured——一个没有配置平台运维控制台的部署，没有理由让本
// 服务够到 Registry，而这些方法必须说明这一点，而不是空指针 panic。
func WithRegistryClient(client RegistryClient) Option {
	return func(s *Service) { s.registryClient = client }
}

// WithAgentEnrollment enables platform-only public CA and enrollment downloads.
//
// WithAgentEnrollment 启用仅供平台运维使用的公开 CA 和接入包下载。
func WithAgentEnrollment(enrollment AgentEnrollment) Option {
	return func(s *Service) { s.agentEnrollment = enrollment }
}

// WithEnrollmentAddresses sets the configured external Registry and Gateway
// addresses the operator enrollment page offers as its defaults.
//
// WithEnrollmentAddresses 设置运维接入页默认填入的、已配置的对外 Registry 与 Gateway 地址。
func WithEnrollmentAddresses(registry, gateway string) Option {
	return func(s *Service) { s.enrollmentAddrs = [2]string{registry, gateway} }
}

// WithModelPullRouter gives the Service a way to forward model-pull
// triggers to the Gateway replicas. Without one, TriggerModelPull returns
// ErrModelPullRouterUnconfigured, the same "say so, don't nil-panic" rule
// WithRegistryClient documents.
//
// WithModelPullRouter 为 Service 提供一条向 Gateway 副本转发模型拉取触发的
// 路径。没有它，TriggerModelPull 会返回 ErrModelPullRouterUnconfigured——与
// WithRegistryClient 文档所述"必须说明，而不是空指针 panic"同一条规则。
func WithModelPullRouter(router ModelPullRouter) Option {
	return func(s *Service) { s.modelPullRouter = router }
}

// WithComfyUIManagedRouter gives the Service a way to forward ComfyUI
// Managed lifecycle action triggers to the Gateway replicas. Without one,
// TriggerComfyUIManagedAction returns ErrComfyUIManagedRouterUnconfigured,
// the same "say so, don't nil-panic" rule WithModelPullRouter documents.
//
// WithComfyUIManagedRouter 为 Service 提供一条向 Gateway 副本转发 ComfyUI
// Managed 生命周期动作触发的路径。没有它，TriggerComfyUIManagedAction 会
// 返回 ErrComfyUIManagedRouterUnconfigured——与 WithModelPullRouter 文档
// 所述"必须说明，而不是空指针 panic"同一条规则。
func WithComfyUIManagedRouter(router ComfyUIManagedRouter) Option {
	return func(s *Service) { s.comfyUIManagedRouter = router }
}

// New returns a Service over st. A nil clock uses the system clock; tests
// inject a fake so expiry is exercised without sleeping, per the repository's
// testing convention.
//
// New 基于 st 返回一个 Service。clock 为 nil 时使用系统时钟；按仓库的测试约定，测试
// 注入假时钟，从而无需真实等待即可覆盖过期逻辑。
func New(st store.Store, clock runtime.Clock, opts ...Option) *Service {
	if clock == nil {
		clock = runtime.NewSystemClock()
	}
	s := &Service{store: st, clock: clock, pricingCache: &usagePricingCache{}}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Actor is the authenticated caller of an administrative operation. Handlers
// build it from the request's verified token; this layer never derives it from
// anything in a request body.
//
// Actor 是一次管理操作的已认证调用方。handler 从请求中已验证的 token 构造它；本层
// 绝不从请求体中的任何内容推导出它。
type Actor struct {
	SessionID string
	UserID    string
	TenantID  string
	Role      string
	// IP is recorded in the audit trail. It is the only Actor field that
	// comes from the network rather than from a verified token, so it is
	// treated as evidence, never as an authorization input.
	//
	// IP 会被记入审计线索。它是 Actor 中唯一来自网络而非已验证 token 的字段，因此
	// 它只被当作证据，绝不作为授权依据。
	IP string
}

// canManageKeys reports whether this actor may mint and revoke keys for its
// tenant. A member may only manage keys it created, which the caller checks
// against the key's CreatedBy; this covers the tenant-wide permission.
//
// canManageKeys 报告该 actor 是否可以为其租户铸造与吊销 key。member 只能管理自己创建
// 的 key，这一点由调用方对照 key 的 CreatedBy 检查；此处覆盖的是租户级的权限。
func (a Actor) canManageKeys() bool {
	return a.Role == model.RoleOwner || a.Role == model.RoleAdmin
}

// DefaultTenantLimits is the quota every new tenant starts with, whether
// created through CreateTenant or SignUpTenant. It is not configurable; change
// it here. An owner or admin can change a tenant's quota afterwards.
//
// DefaultTenantLimits 是每个新租户的起步配额，无论经 CreateTenant 还是 SignUpTenant
// 创建。它不可配置，要调整就改这里。之后 owner 或 admin 可以修改租户自己的配额。
var DefaultTenantLimits = quota.Limits{
	RequestsPerMinute: 1200,
	TokensPerMinute:   100000000,
	MaxConcurrent:     16,
}

// CreateTenant creates a tenant together with its first owner, in that order,
// because a tenant with no owner is a row nobody can ever sign in to
// administer.
//
// This is the bootstrap path: it is the one operation with no Actor, and the
// service exposes it only to an operator holding the bootstrap token — see the
// handler layer. Its audit record names the system as the actor. The tenant
// starts with DefaultTenantLimits; an owner or admin can change them
// afterwards.
//
// CreateTenant 创建一个租户及其第一个 owner，且顺序如此，因为一个没有 owner 的租户
// 是一行永远没人能登录进去管理的记录。
//
// 这是引导路径：它是唯一没有 Actor 的操作，服务只对持有 bootstrap token 的运维开放
// 它——见 handler 层。它的审计记录以系统作为行为人。租户以 DefaultTenantLimits 起步，
// 之后 owner 或 admin 可以修改。
func (s *Service) CreateTenant(ctx context.Context, name, ownerEmail, ownerPassword, ip string) (model.Tenant, model.User, error) {
	name = strings.TrimSpace(name)
	ownerEmail = normalizeEmail(ownerEmail)
	if name == "" || ownerEmail == "" {
		return model.Tenant{}, model.User{}, ErrInvalidInput
	}
	// An email already in use is refused before the tenant row is written.
	// Deploy's bootstrap container repeats this call on every `docker compose
	// up`; without the check each repeat left another ownerless tenant behind.
	//
	// 已被占用的邮箱在写租户行之前就被拒绝。部署里的 bootstrap 容器每次 `docker
	// compose up` 都会重复这次调用；没有这个检查时，每重复一次就留下一个没有 owner 的租户。
	if err := s.ownerEmailFree(ctx, ownerEmail); err != nil {
		return model.Tenant{}, model.User{}, err
	}

	tenant, owner, err := s.createTenantWithOwner(ctx, name, ownerEmail, ownerPassword, "", DefaultTenantLimits, false)
	if err != nil {
		return model.Tenant{}, model.User{}, err
	}
	s.audit(ctx, tenant.ID, "", model.ActionTenantCreate, tenant.ID, "tenant created with owner "+owner.ID, ip)
	return tenant, owner, nil
}

// SignUpTenant is the self-service counterpart of CreateTenant: anyone may
// call it, so it checks what the bootstrap path leaves to a trusted operator.
// The tenant name must fit its column, the email must be a bare address, and
// the password must be at least MinSignupPasswordLength characters. The new
// tenant starts with DefaultTenantLimits rather than unlimited, because nobody
// has looked at it yet.
//
// An email already in use is refused before the tenant row is written, so a
// stranger cannot fill the table with ownerless tenants by replaying someone
// else's address. The check and the insert are not atomic; two concurrent
// sign-ups with one address can still leave an orphan, which is inert for the
// reason CreateTenant gives.
//
// The conflict answer does tell the caller the address is registered. That
// is the price of a sign-up form telling a person why it failed, and the
// handler's rate limit is what bounds using it as an enumeration oracle.
//
// SignUpTenant 是 CreateTenant 的自助版：任何人都能调用，因此它要检查引导路径交给
// 可信运维把关的东西。租户名必须放得进它的列，邮箱必须是不带显示名的纯地址，密码至少
// MinSignupPasswordLength 个字符。新租户带着 DefaultTenantLimits 起步而不是不限制，
// 因为还没有人看过它。
//
// 已被占用的邮箱在写租户行之前就被拒绝，这样陌生人无法靠重放别人的地址把表塞满没有
// owner 的租户。检查与插入不是原子的：同一地址的两次并发注册仍可能留下一个孤立租户，
// 它是惰性的，理由同 CreateTenant。
//
// 冲突的回答确实会告诉调用方这个地址已注册。这是注册表单向人说明失败原因的代价，而
// 把它当作枚举工具使用的上限，由 handler 层的限流来约束。
//
// With WithSignupVerification, verificationCode must be the live code
// SendSignupCode mailed to ownerEmail, or the call returns
// ErrVerificationCode; without it, verificationCode is ignored.
//
// 配置了 WithSignupVerification 时，verificationCode 必须是 SendSignupCode 发到 ownerEmail
// 的有效验证码，否则返回 ErrVerificationCode；未配置时忽略 verificationCode。
func (s *Service) SignUpTenant(ctx context.Context, name, ownerEmail, ownerPassword, verificationCode, ip string) (model.Tenant, model.User, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > maxTenantNameLength {
		return model.Tenant{}, model.User{}, ErrInvalidInput
	}
	ownerEmail, ok := bareEmail(ownerEmail)
	if !ok {
		return model.Tenant{}, model.User{}, ErrInvalidInput
	}
	if utf8.RuneCountInString(ownerPassword) < MinSignupPasswordLength {
		return model.Tenant{}, model.User{}, ErrInvalidInput
	}

	if err := s.ownerEmailFree(ctx, ownerEmail); err != nil {
		return model.Tenant{}, model.User{}, err
	}
	// The code is spent only once every other check passed, so a taken
	// address or a short password does not cost the person their code. A
	// failure while creating the tenant below still spends it.
	// 只有其他检查都通过后才消耗验证码，邮箱已占用或密码过短不会让人白白失去验证码。下面创建
	// 租户时失败，验证码仍已被消耗。
	if err := s.checkSignupCode(ctx, ownerEmail, verificationCode); err != nil {
		return model.Tenant{}, model.User{}, err
	}

	tenant, owner, err := s.createTenantWithOwner(ctx, name, ownerEmail, ownerPassword, ip, DefaultTenantLimits, true)
	if err != nil {
		return model.Tenant{}, model.User{}, err
	}
	s.audit(ctx, tenant.ID, owner.ID, model.ActionTenantSignup, tenant.ID, "tenant self-registered with owner "+owner.ID, ip)
	return tenant, owner, nil
}

// MinSignupPasswordLength is the shortest password SignUpTenant accepts,
// counted in characters. It applies to self-service sign-up only: the other
// paths are driven by an operator or a signed-in owner, and tightening them
// is a separate decision.
//
// MinSignupPasswordLength 是 SignUpTenant 接受的最短密码长度，按字符计。它只约束
// 自助注册：其他路径由运维或已登录的 owner 发起，收紧它们是另一项决定。
const MinSignupPasswordLength = 8

// maxTenantNameLength matches model.Tenant.Name's column size, so an
// over-long name is refused here as invalid input rather than failing in
// the database as an internal error.
//
// maxTenantNameLength 与 model.Tenant.Name 的列宽一致，这样过长的名字在这里就作为
// 非法输入被拒绝，而不是在数据库里以内部错误的形式失败。
const maxTenantNameLength = 128

// maxEmailLength matches model.User.Email's column size.
//
// maxEmailLength 与 model.User.Email 的列宽一致。
const maxEmailLength = 255

// bareEmail normalizes email and reports whether it is a single bare address.
// A display name ("Ann <ann@example.com>") is refused rather than stripped:
// the stored value is what the person will type into the sign-in form.
//
// bareEmail 规范化 email，并报告它是否是一个单独的纯地址。带显示名的写法
// （"Ann <ann@example.com>"）被拒绝而不是被剥掉：存下来的值就是这个人以后要在登录
// 表单里输入的东西。
func bareEmail(email string) (string, bool) {
	email = normalizeEmail(email)
	if email == "" || len(email) > maxEmailLength {
		return "", false
	}
	parsed, err := mail.ParseAddress(email)
	if err != nil || parsed.Name != "" || parsed.Address != email {
		return "", false
	}
	return email, true
}

// ownerEmailFree returns ErrConflict when a user already holds email. The
// check and the later insert are not atomic; see SignUpTenant.
//
// ownerEmailFree 在邮箱已被某个用户占用时返回 ErrConflict。检查与之后的插入不是原子的，
// 见 SignUpTenant。
func (s *Service) ownerEmailFree(ctx context.Context, email string) error {
	switch _, err := s.store.GetUserByEmail(ctx, email); {
	case err == nil:
		return ErrConflict
	case !errors.Is(err, store.ErrNotFound):
		return err
	}
	return nil
}

// createTenantWithOwner is the insert path CreateTenant and SignUpTenant
// share. It writes no audit record: the two callers record different actions.
// signupIP is empty unless the owner registered themselves.
//
// createTenantWithOwner 是 CreateTenant 与 SignUpTenant 共用的插入路径。它不写审计：
// 两个调用方记录的动作不同。只有 owner 是自己注册的时候 signupIP 才非空。
func (s *Service) createTenantWithOwner(ctx context.Context, name, ownerEmail, ownerPassword, signupIP string, limits quota.Limits, prepaid bool) (model.Tenant, model.User, error) {
	now := s.clock.Now()
	tenant := model.Tenant{
		ID:                model.NewID(model.PrefixTenant),
		Name:              name,
		Status:            model.StatusActive,
		RequestsPerMinute: limits.RequestsPerMinute,
		TokensPerMinute:   limits.TokensPerMinute,
		MaxConcurrent:     limits.MaxConcurrent,
		CreatedAt:         now,
	}
	if err := s.store.CreateTenant(ctx, &tenant); err != nil {
		return model.Tenant{}, model.User{}, translate(err)
	}
	// A prepaid tenant's billing row is written before its owner, so a
	// failure leaves an ownerless, inert tenant rather than one somebody can
	// sign in to and use without a balance: a tenant with no billing row is
	// exempt.
	//
	// prepaid 租户的计费行在其 owner 之前写入，因此一次失败留下的是一个没有 owner 的
	// 惰性租户，而不是一个有人能登录、无需余额就能使用的租户：没有计费行的租户是 exempt。
	if prepaid {
		row, grant, err := s.initialBilling(ctx, tenant.ID)
		if err != nil {
			return model.Tenant{}, model.User{}, translate(err)
		}
		if row != nil {
			if err := s.store.InitTenantBilling(ctx, *row, grant); err != nil {
				return model.Tenant{}, model.User{}, translate(err)
			}
		}
	}

	owner, err := s.createUser(ctx, tenant.ID, ownerEmail, ownerPassword, name+" owner", model.RoleOwner, signupIP, now)
	if err != nil {
		// The tenant row is left behind rather than rolled back: this layer
		// has no transaction, and an orphaned tenant is inert — nothing can
		// authenticate into it — whereas a delete here would be a second
		// write that can fail just as easily as the first.
		//
		// 租户行会被留下而不是回滚：本层没有事务，而一个孤立的租户是惰性的——没有
		// 任何东西能认证进去——反之在这里再做一次删除，只是又一次同样可能失败的写入。
		return model.Tenant{}, model.User{}, err
	}
	return tenant, owner, nil
}

// CurrentTenant returns the actor's own tenant, quota included.
//
// Every signed-in role may read it, unlike SetTenantLimits, which is owner and
// admin only. The asymmetry is deliberate: a member cannot raise a limit, but
// a member whose requests are being throttled needs to be able to see which
// limit is doing it. Hiding the number would not protect anything — the
// Gateway already tells a caller it was rate limited — it would only make the
// Console a worse place to find out why.
//
// There is no audit record: this is a read of the caller's own tenant, and an
// audit trail that logged every page view would bury the writes it exists to
// preserve.
//
// CurrentTenant 返回 actor 自己所属的租户，包含配额。
//
// 任何已登录的角色都可以读取它，这与仅限 owner 和 admin 的 SetTenantLimits 不同。这种
// 不对称是刻意的：member 无法调高限制，但一个请求正在被限流的 member，需要看得到是哪
// 条限制在起作用。隐藏这个数字保护不了任何东西——Gateway 早就告诉调用方它被限流了
// ——只会让 Console 成为一个更难查明原因的地方。
//
// 这里没有审计记录：这是对调用方自己租户的一次读取，而一份把每次翻页都记下来的审计
// 线索，会把它本该保全的那些写操作淹没掉。
func (s *Service) CurrentTenant(ctx context.Context, actor Actor) (model.Tenant, error) {
	tenant, err := s.store.GetTenant(ctx, actor.TenantID)
	if err != nil {
		return model.Tenant{}, translate(err)
	}
	return tenant, nil
}

// CreateUser adds a user to the actor's tenant. Only an owner may do this:
// adding a user is granting access, and delegating that to every admin makes
// the owner's own account no longer the boundary it looks like.
//
// CreateUser 向 actor 所属租户添加一个用户。只有 owner 可以这么做：添加用户就是授予
// 访问权限，把它下放给每个 admin，会让 owner 自己的账户不再是它看起来的那道边界。
func (s *Service) CreateUser(ctx context.Context, actor Actor, email, password, name, role string) (model.User, error) {
	if actor.Role != model.RoleOwner {
		return model.User{}, ErrForbidden
	}
	if !validRole(role) {
		return model.User{}, ErrInvalidInput
	}
	email = normalizeEmail(email)
	if email == "" {
		return model.User{}, ErrInvalidInput
	}

	user, err := s.createUser(ctx, actor.TenantID, email, password, name, role, "", s.clock.Now())
	if err != nil {
		return model.User{}, err
	}
	s.audit(ctx, actor.TenantID, actor.UserID, model.ActionUserCreate, user.ID, "role "+role, actor.IP)
	return user, nil
}

// createUser is the shared insert path. It never logs or returns the password.
//
// createUser 是共用的插入路径。它绝不记录或返回密码。
func (s *Service) createUser(ctx context.Context, tenantID, email, password, name, role, signupIP string, now time.Time) (model.User, error) {
	digest, err := hashPassword(password)
	if err != nil {
		return model.User{}, err
	}
	user := model.User{
		ID:           model.NewID(model.PrefixUser),
		TenantID:     tenantID,
		Email:        email,
		PasswordHash: digest,
		Name:         name,
		Role:         role,
		Status:       model.StatusActive,
		SignupIP:     signupIP,
		CreatedAt:    now,
	}
	if err := s.store.CreateUser(ctx, &user); err != nil {
		return model.User{}, translate(err)
	}
	return user, nil
}

// ListUsers returns one page of the actor's tenant's users.
//
// ListUsers 返回 actor 所属租户用户列表中的一页。
func (s *Service) ListUsers(ctx context.Context, actor Actor, query store.ListQuery, filter store.UserFilter) (store.Page[model.User], error) {
	if filter.Role != "" && !validRole(filter.Role) {
		// An unknown role filters to nothing, which reads as "this tenant has
		// no such users" — a wrong answer to a malformed question. Refusing
		// says which of the two it was.
		//
		// 未知角色会筛出空集，读起来像「这个租户没有这类用户」——对一个畸形问题给出的
		// 错误答案。拒绝它则说清了到底是哪一种情况。
		return store.Page[model.User]{}, ErrInvalidInput
	}
	page, err := s.store.ListUsers(ctx, actor.TenantID, query, filter)
	return page, translate(err)
}

// Authenticate verifies a sign-in and returns the user it belongs to.
//
// Every failure returns ErrInvalidCredentials, and the password comparison
// runs even for an unknown email — against a fixed dummy digest — so the
// response time does not separate "no such account" from "wrong password".
// Without that, the sign-in form answers the question "does this person have
// an account here", which is not a question it should answer.
//
// Authenticate 校验一次登录并返回对应的用户。
//
// 所有失败都返回 ErrInvalidCredentials，且即使 email 不存在也照样执行密码比较——对着
// 一个固定的假摘要——这样响应时间就不会区分「没有这个账户」与「密码错误」。否则，
// 登录表单就在回答「这个人在这里有没有账户」，而那不是它该回答的问题。
func (s *Service) Authenticate(ctx context.Context, email, password, ip string) (model.User, error) {
	user, err := s.AuthenticateCredentials(ctx, email, password)
	if err != nil {
		return model.User{}, err
	}
	if err := s.RecordUserLogin(ctx, &user, ip); err != nil {
		return model.User{}, err
	}
	return user, nil
}

// AuthenticateCredentials verifies credentials without recording a login.
// The HTTP layer calls RecordUserLogin only after Redis session creation.
//
// AuthenticateCredentials 校验凭据但不记录登录。HTTP 层只在 Redis 会话创建后调用
// RecordUserLogin。
func (s *Service) AuthenticateCredentials(ctx context.Context, email, password string) (model.User, error) {
	user, err := s.store.GetUserByEmail(ctx, normalizeEmail(email))
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return model.User{}, err
	}

	digest := user.PasswordHash
	if digest == "" {
		digest = dummyDigest
	}
	compareErr := comparePassword(digest, password)
	if err != nil || compareErr != nil || user.Status != model.StatusActive {
		return model.User{}, ErrInvalidCredentials
	}
	return user, nil
}

// RecordUserLogin records a login only after its server-side session exists.
//
// RecordUserLogin 只在服务端会话存在后记录一次登录。
func (s *Service) RecordUserLogin(ctx context.Context, user *model.User, ip string) error {
	now := s.clock.Now()
	if err := s.store.MarkUserLogin(ctx, user.ID, now); err != nil {
		return err
	}
	user.LastLoginAt = &now
	s.audit(ctx, user.TenantID, user.ID, model.ActionUserLogin, user.ID, "", ip)
	return nil
}

// dummyDigest is a valid bcrypt digest of a value nothing will ever match. It
// exists so Authenticate can spend the same work on an unknown email as on a
// known one.
//
// dummyDigest 是一个合法的 bcrypt 摘要，其原文永远不会被匹配到。它的存在是为了让
// Authenticate 在 email 不存在时也花掉与存在时相同的计算。
const dummyDigest = "$2a$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy"

// ListAudit returns one page of the actor's tenant or platform audit trail.
//
// An inverted or empty time window is refused rather than answered with an
// empty page: no rows is a fact about the scope, and a caller who mixed up
// their two timestamps should learn that instead of concluding nothing
// happened.
//
// ListAudit 返回 actor 所属租户或平台审计线索中的一页。
//
// 一个颠倒或为空的时间窗会被拒绝，而不是以空页作答：没有记录是关于该范围的一个事实，
// 而一个把两个时间戳搞反了的调用方，应当得知这一点，而不是据此断定什么都没发生过。
func (s *Service) ListAudit(ctx context.Context, actor Actor, query store.ListQuery, filter store.AuditFilter) (store.Page[model.AuditLog], error) {
	if !filter.Since.IsZero() && !filter.Until.IsZero() && !filter.Until.After(filter.Since) {
		return store.Page[model.AuditLog]{}, ErrInvalidInput
	}
	page, err := s.store.ListAudit(ctx, actor.TenantID, query, filter)
	return page, translate(err)
}

// audit appends one record, best effort. A failed audit write must not fail
// the operation that was already performed: the action happened, and losing
// the record of it is bad, but reporting failure for work that succeeded would
// make a caller retry and do it twice.
//
// The failure is not silent — it is returned to the caller of nothing, so the
// only place it can surface is a log. That is a known gap, recorded in the
// service README: making the audit write part of the same transaction as the
// action is the fix, and it waits on this layer having transactions at all.
//
// audit 尽力而为地追加一条记录。审计写入失败不得让一个已经完成的操作失败：动作已经
// 发生，丢失它的记录固然糟糕，但为一件已成功的工作报告失败，会让调用方重试并做两遍。
//
// 这个失败并非无声无息——但它没有可返回的调用方，因此唯一能浮现的地方是日志。这是一处
// 已知缺口，记在服务 README 里：修法是把审计写入与该动作放进同一个事务，而它要等本层
// 先拥有事务。
func (s *Service) audit(ctx context.Context, tenantID, actorID, action, target, detail, ip string) {
	entry := s.auditEntry(tenantID, actorID, action, target, detail, ip)
	_ = s.store.AppendAudit(ctx, &entry)
}

func (s *Service) auditEntry(tenantID, actorID, action, target, detail, ip string) model.AuditLog {
	return model.AuditLog{
		ID:        model.NewID(model.PrefixAuditLog),
		TenantID:  tenantID,
		ActorID:   actorID,
		Action:    action,
		Target:    target,
		Detail:    detail,
		IP:        ip,
		CreatedAt: s.clock.Now(),
	}
}

// translate maps store errors onto this layer's vocabulary.
//
// translate 把 store 的错误映射到本层的词汇上。
func translate(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, store.ErrNotFound):
		return ErrNotFound
	case errors.Is(err, store.ErrConflict):
		return ErrConflict
	case errors.Is(err, store.ErrInvalidCursor):
		// A cursor this service did not produce is a malformed request, not a
		// missing row: the caller sent something, and what they sent is wrong.
		//
		// 一个并非本服务产生的游标属于畸形请求，而不是某一行的缺失：调用方确实发来了
		// 东西，只是发来的东西不对。
		return ErrInvalidInput
	default:
		return err
	}
}

// normalizeEmail lowercases and trims, so one person cannot hold two accounts
// that differ only in case.
//
// normalizeEmail 转小写并去除空白，这样一个人就不能持有两个仅大小写不同的账户。
func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func validRole(role string) bool {
	switch role {
	case model.RoleOwner, model.RoleAdmin, model.RoleMember:
		return true
	default:
		return false
	}
}
