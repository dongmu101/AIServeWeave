// Package types is the Admin API's wire format: the request and response
// shapes the Console and the Gateway exchange with this service.
//
// They are declared by hand rather than generated from a goctl .api file. The
// repository's rule that a contract has exactly one source applies: the .api
// DSL would be a second description of these same structs, kept in sync by
// habit, and goctl's regeneration would overwrite the doc comments this
// repository requires. What goctl buys — the routing boilerplate — is a page
// of code in routes.go.
//
// types 包是 Admin API 的线上格式：Console 与 Gateway 同本服务交换的请求与响应形状。
//
// 它们是手写的，而不是由 goctl 的 .api 文件生成。仓库那条「一份契约只有一个来源」的
// 规则在这里适用：.api DSL 会成为对同一批结构体的第二份描述，靠习惯来保持同步，而
// goctl 的重新生成会覆盖掉本仓库要求的 doc comment。goctl 换来的那部分——路由样板
// ——在 routes.go 里不过一页代码。
package types

import (
	"encoding/json"
	"time"

	"AIServeWeave/common/accountaccess"
	"AIServeWeave/common/modelaccess"
	"AIServeWeave/common/nodeaccess"
	"AIServeWeave/common/nodeview"
	"AIServeWeave/common/quota"
)

// AgentEnrollmentRequest chooses externally reachable endpoints and token lifetime.
//
// AgentEnrollmentRequest 指定外部可达的端点和令牌有效期。
type AgentEnrollmentRequest struct {
	Shared       bool   `json:"shared,optional"`
	RegistryAddr string `json:"registry_addr"`
	GatewayAddr  string `json:"gateway_addr"`
	TTLMinutes   int    `json:"ttl_minutes"`
}

// AgentEnrollmentCAResponse contains only public certificates and their file hash.
//
// AgentEnrollmentCAResponse 仅包含公开证书和文件摘要。
type AgentEnrollmentCAResponse struct {
	CAPEM    string `json:"ca_pem"`
	CASHA256 string `json:"ca_sha256"`
	// RegistryAddr and GatewayAddr are TenantNodes' configured external
	// addresses, absent when not configured; the page uses them as defaults.
	//
	// RegistryAddr 与 GatewayAddr 是 TenantNodes 配置的对外地址，未配置时不出现；页面以它们
	// 作为默认值。
	RegistryAddr string `json:"registry_addr,omitempty"`
	GatewayAddr  string `json:"gateway_addr,omitempty"`
}

// AgentEnrollmentResponse carries a one-time credential archive as bounded base64.
//
// AgentEnrollmentResponse 通过大小有界的 base64 传输含一次性凭据的压缩包。
type AgentEnrollmentResponse struct {
	NodeID    string    `json:"node_id"`
	ExpiresAt time.Time `json:"expires_at"`
	Filename  string    `json:"filename"`
	Archive   []byte    `json:"archive_base64"`
}

// TenantNode is one of a tenant's own nodes. Status is "revoked" for a
// deleted node, otherwise what the fleet reports: "online", "offline" (no
// replica holds its connection), or "unknown" when the fleet could not be
// read in full. AgentVersion and LastHeartbeat are the node's own reports.
//
// TenantNode 是商户的一台自有节点。已删除的节点 Status 为 "revoked"，否则取机群的报告：
// "online"、"offline"（没有副本持有它的连接），或机群未能完整读取时的 "unknown"。
// AgentVersion 与 LastHeartbeat 是节点自己的上报。
type TenantNode struct {
	NodeID        string     `json:"node_id"`
	CreatedBy     string     `json:"created_by"`
	CreatedAt     time.Time  `json:"created_at"`
	EnrollBy      time.Time  `json:"enroll_by"`
	RevokedAt     *time.Time `json:"revoked_at,omitempty"`
	Status        string     `json:"status"`
	AgentVersion  string     `json:"agent_version,omitempty"`
	LastHeartbeat *time.Time `json:"last_heartbeat,omitempty"`
	// The fields below are present only while some replica reports the node.
	// They describe the tenant's own machine; labels, replica ids and runtime
	// addresses stay with the operator view.
	//
	// 以下字段仅在有副本报告该节点时出现。它们描述商户自己的机器；标签、副本 id 与
	// 运行时地址仍只留在运维视图。
	Draining         bool                `json:"draining,omitempty"`
	Maintenance      bool                `json:"maintenance,omitempty"`
	InflightRequests int                 `json:"inflight_requests,omitempty"`
	Resources        *nodeview.Resources `json:"resources,omitempty"`
	Load             *nodeview.Load      `json:"load,omitempty"`
	Runtimes         []TenantNodeRuntime `json:"runtimes,omitempty"`
	CLIUsage         []nodeview.CLIUsage `json:"cli_usage,omitempty"`
}

// TenantNodeRuntime is the part of an Agent-reported runtime a tenant sees of
// its own node: no base URL, capabilities or warnings.
//
// TenantNodeRuntime 是商户可以看到的、自有节点上 Agent 所报告运行时的那部分：不含
// base URL、能力与警告。
type TenantNodeRuntime struct {
	ID            string     `json:"id"`
	Kind          string     `json:"kind,omitempty"`
	State         string     `json:"state"`
	Version       string     `json:"version,omitempty"`
	LatencyMillis *int64     `json:"latency_millis,omitempty"`
	CheckedAt     *time.Time `json:"checked_at,omitempty"`
	ErrorSummary  string     `json:"error_summary,omitempty"`
	Models        []string   `json:"models,omitempty"`
}

// TenantNodeListResponse is GET /admin/v1/nodes: the nodes, newest first, and
// the two per-tenant bounds a new bundle is checked against.
//
// TenantNodeListResponse 是 GET /admin/v1/nodes 的响应：节点（最新的在前），以及生成
// 新接入包时校验的两项按商户上限。
type TenantNodeListResponse struct {
	Items            []TenantNode `json:"items"`
	MaxPerTenant     int          `json:"max_per_tenant"`
	MaxCreatesPerDay int          `json:"max_creates_per_day"`
}

// CreateOperatorInstallRequest is POST /operator/v1/agent-install-codes.
// Credential is "code" (the default) or "token".
//
// CreateOperatorInstallRequest 是 POST /operator/v1/agent-install-codes 的请求体。
// Credential 为 "code"（默认）或 "token"。
type CreateOperatorInstallRequest struct {
	Shared       bool   `json:"shared,optional"`
	RegistryAddr string `json:"registry_addr"`
	GatewayAddr  string `json:"gateway_addr"`
	TTLMinutes   int    `json:"ttl_minutes"`
	Credential   string `json:"credential"`
}

// CreateTenantInstallRequest is POST /admin/v1/nodes/install-codes. The
// addresses come from configuration, not from the tenant.
//
// CreateTenantInstallRequest 是 POST /admin/v1/nodes/install-codes 的请求体。地址来自
// 配置，而不是商户。
type CreateTenantInstallRequest struct {
	TTLMinutes int    `json:"ttl_minutes"`
	Credential string `json:"credential"`
}

// InstallIssueResponse is returned once when an install credential is issued.
// Code is set for credential "code"; the token fields for credential "token".
//
// InstallIssueResponse 在签发安装凭据时仅返回一次。credential 为 "code" 时设置 Code，
// 为 "token" 时设置令牌字段。
type InstallIssueResponse struct {
	Credential     string    `json:"credential"`
	Code           string    `json:"code,omitempty"`
	NodeID         string    `json:"node_id"`
	ExpiresAt      time.Time `json:"expires_at"`
	InstallBaseURL string    `json:"install_base_url"`
	BootstrapToken string    `json:"bootstrap_token,omitempty"`
	CASHA256       string    `json:"ca_sha256,omitempty"`
	RegistryAddr   string    `json:"registry_addr,omitempty"`
	GatewayAddr    string    `json:"gateway_addr,omitempty"`
}

// InstallRedeemRequest is POST /internal/v1/agent-install/redeem.
//
// InstallRedeemRequest 是 POST /internal/v1/agent-install/redeem 的请求体。
type InstallRedeemRequest struct {
	Code string `json:"code"`
}

// InstallRedeemResponse is what redeeming a code returns once.
//
// InstallRedeemResponse 是兑换一个码时仅返回一次的内容。
type InstallRedeemResponse struct {
	NodeID         string    `json:"node_id"`
	RegistryAddr   string    `json:"registry_addr"`
	GatewayAddr    string    `json:"gateway_addr"`
	CAPEM          string    `json:"ca_pem"`
	CASHA256       string    `json:"ca_sha256"`
	BootstrapToken string    `json:"bootstrap_token"`
	TokenExpiresAt time.Time `json:"token_expires_at"`
}

// CreateTenantNodeRequest is POST /admin/v1/nodes. The addresses come from
// configuration, not from the tenant.
//
// CreateTenantNodeRequest 是 POST /admin/v1/nodes 的请求体。地址来自配置，而不是商户。
type CreateTenantNodeRequest struct {
	TTLMinutes int `json:"ttl_minutes"`
}

// LoginRequest is a Console sign-in.
//
// LoginRequest 是一次 Console 登录。
type LoginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

// ChangePasswordRequest changes the caller's password after verifying the
// current one.
//
// ChangePasswordRequest 在校验当前密码后修改调用方密码。
type ChangePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

// ResetPasswordRequest replaces another account's password.
//
// ResetPasswordRequest 替换另一个账户的密码。
type ResetPasswordRequest struct {
	NewPassword string `json:"new_password"`
}

// ChangeRoleRequest replaces one tenant user's role.
//
// ChangeRoleRequest 替换一个租户用户的角色。
type ChangeRoleRequest struct {
	Role string `json:"role"`
}

// LoginResponse carries the session token and who it belongs to. It never
// carries the password digest.
//
// LoginResponse 携带会话令牌及其归属。它绝不携带密码摘要。
type LoginResponse struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
	User      User      `json:"user"`
}

// User is a person, as rendered to the Console. PasswordHash has no field
// here, and that absence is the point: a response struct that cannot express
// the digest cannot leak it, however the handler is later edited.
//
// User 是渲染给 Console 的一个人。这里没有 PasswordHash 字段，而这个缺席正是要点：
// 一个无法表达该摘要的响应结构体，无论 handler 之后被怎么改动，都泄漏不了它。
type User struct {
	ID          string     `json:"id"`
	TenantID    string     `json:"tenant_id"`
	Email       string     `json:"email"`
	Name        string     `json:"name"`
	Role        string     `json:"role"`
	Status      string     `json:"status"`
	LastLoginAt *time.Time `json:"last_login_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

// CreateTenantRequest bootstraps a tenant and its first owner.
//
// CreateTenantRequest 引导创建一个租户及其第一个 owner。
type CreateTenantRequest struct {
	Name          string `json:"name"`
	OwnerEmail    string `json:"owner_email"`
	OwnerPassword string `json:"owner_password"`
}

// SignupRequest is a self-service sign-up: a new tenant and the person who
// will own it. The response is a CreateTenantResponse; it carries no session,
// so the caller signs in afterwards with the same credentials.
//
// SignupRequest 是一次自助注册：一个新租户，以及将拥有它的那个人。响应是
// CreateTenantResponse；它不携带会话，调用方随后用同一组凭据登录。
type SignupRequest struct {
	TenantName string `json:"tenant_name"`
	Email      string `json:"email"`
	Password   string `json:"password"`
	// VerificationCode is the code mailed by POST /admin/v1/auth/signup/code.
	// It is required while the operator's email settings are saved and
	// enabled (GET /admin/v1/auth/signup/options says so) and ignored
	// otherwise.
	//
	// VerificationCode 是 POST /admin/v1/auth/signup/code 发出的验证码。运维的邮件设置
	// 已保存且已启用时必填（GET /admin/v1/auth/signup/options 会说明），否则忽略。
	VerificationCode string `json:"verification_code,omitempty"`
}

// SignupCodeRequest asks for a sign-up code to be mailed to Email. Success is
// 204 with no body.
//
// SignupCodeRequest 请求向 Email 发送注册验证码。成功时返回 204，无响应体。
type SignupCodeRequest struct {
	Email string `json:"email"`
}

// CreateTenantResponse is the created tenant and owner.
//
// CreateTenantResponse 是已创建的租户与 owner。
type CreateTenantResponse struct {
	Tenant Tenant `json:"tenant"`
	Owner  User   `json:"owner"`
}

// Tenant is an isolation boundary, as rendered to the Console.
//
// Tenant 是渲染给 Console 的一个隔离边界。
type Tenant struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

// TenantProfileResponse is the caller's own tenant together with the quota
// that applies to it.
//
// The two are returned by one call because they are read together every time:
// a Console that showed the tenant without its limits, or the limits without
// knowing whose they are, would immediately ask for the other. There is no
// tenant id in the request — the tenant comes from the session, the same rule
// SetLimitsRequest follows, so nobody can aim this at another tenant.
//
// Limits is quota.Limits rather than a shape of this package's own: the
// meaning of these three numbers is a contract shared with the Gateway, and a
// second declaration of them here would be a second place to keep in sync.
// It carries omitempty on every field, so an unconfigured tenant's limits
// encode as `{}` — absent means zero, and zero means unlimited.
//
// TenantProfileResponse 是调用方自己所属的租户，连同适用于它的配额。
//
// 两者由一次调用返回，因为它们每次都是一起读的：一个只显示租户而不显示其限制、或者
// 只显示限制却不知道那是谁的限制的 Console，紧接着就会去要另一半。请求里没有租户 id
// ——租户来自会话，与 SetLimitsRequest 遵循同一条规则，因此没人能把它指向别的租户。
//
// Limits 用的是 quota.Limits 而不是本包自己的形状：这三个数字的含义是与 Gateway 共享的
// 契约，在这里再声明一遍，就是多了一处需要保持同步的地方。它每个字段都带 omitempty，
// 因此一个未配置的租户其 limits 编码为 `{}`——缺席即为零，而零表示不限制。
type TenantProfileResponse struct {
	Tenant               Tenant       `json:"tenant"`
	Limits               quota.Limits `json:"limits"`
	ClaudePromptCacheTTL string       `json:"claude_prompt_cache_ttl"`
}

// ClaudePromptCacheSetting is the cache preference independently saved from quota limits.
// ClaudePromptCacheSetting 是与配额限制分开保存的缓存设置。
type ClaudePromptCacheSetting struct {
	TTL string `json:"ttl"`
}

// CreateUserRequest adds a user to the caller's tenant.
//
// CreateUserRequest 向调用方所属租户添加一个用户。
type CreateUserRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	Name     string `json:"name"`
	Role     string `json:"role"`
}

// CreateAPIKeyRequest mints a key.
//
// CreateAPIKeyRequest 铸造一个 key。
type CreateAPIKeyRequest struct {
	Name string `json:"name"`
	// TTLSeconds is the key's lifetime. Zero uses the service default; a
	// negative value means no expiry, which the API keeps expressible so an
	// operator does not resort to passing a hundred years.
	//
	// TTLSeconds 是该 key 的生命期。为零使用服务默认值；负值表示不过期——API 保留
	// 这种表达方式，好让运维不必退而求其次去传一百年。
	TTLSeconds int64 `json:"ttl_seconds"`
}

// CreateAPIKeyResponse is the only response in this API that carries a
// plaintext key. It is returned once, to the call that created it, and no
// read path can produce it again.
//
// CreateAPIKeyResponse 是本 API 中唯一携带明文 key 的响应。它只向创建它的那次调用
// 返回一次，之后没有任何读取路径能再次产生它。
type CreateAPIKeyResponse struct {
	// Key is the plaintext. Show it to the person once and do not store it.
	//
	// Key 是明文。向本人展示一次，不要存储。
	Key    string `json:"key"`
	APIKey APIKey `json:"api_key"`
}

// APIKey is a credential, as rendered to the Console. It carries the display
// form and never the hash: the hash is what a verification looks up by, and
// the Console has no use for it.
//
// APIKey 是渲染给 Console 的一个凭据。它携带 display 形式，绝不携带哈希：哈希是校验
// 时据以查询的值，而 Console 用不着它。
type APIKey struct {
	ID         string     `json:"id"`
	TenantID   string     `json:"tenant_id"`
	Name       string     `json:"name"`
	Display    string     `json:"display"`
	Status     string     `json:"status"`
	CreatedBy  string     `json:"created_by"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
}

// UserListResponse, APIKeyListResponse and AuditListResponse are the three
// list shapes. They are envelopes rather than bare arrays, and that is a
// deliberate break with the shape these endpoints used to return.
//
// A bare array has nowhere to put a cursor, and these lists need one: they
// grow without bound, and a response that returned all of them would be a
// request any caller could use to pull an unbounded result set through this
// process. Adding parallel paginated endpoints instead would leave two ways to
// read one list, which is the kind of duplication this repository treats as a
// contract defect. The Console is the only consumer, and it is updated with
// this change.
//
// NextCursor carries omitempty: its absence is how a response says this is the
// last page. There is no total — see store.Page for why.
//
// UserListResponse、APIKeyListResponse 与 AuditListResponse 是三种列表形状。它们是信封
// 而不是裸数组，这是对这些端点原有形状的一次刻意破坏性变更。
//
// 裸数组没有地方放游标，而这些列表需要游标：它们会无限增长，一个把它们全部返回的响应，
// 会成为任何调用方都能用来经由本进程拉取无界结果集的请求。改为并列增设分页端点，则会
// 留下两种读取同一份列表的方式，而那正是本仓库视为契约缺陷的那类重复。Console 是唯一
// 的消费方，它随本次改动一并更新。
//
// NextCursor 带 omitempty：它的缺席就是响应在说这是最后一页。这里没有总数——原因见
// store.Page。
type UserListResponse struct {
	Items      []User `json:"items"`
	NextCursor string `json:"next_cursor,omitempty"`
}

// APIKeyListResponse is one page of a tenant's keys.
//
// APIKeyListResponse 是一个租户 key 列表中的一页。
type APIKeyListResponse struct {
	Items      []APIKey `json:"items"`
	NextCursor string   `json:"next_cursor,omitempty"`
}

// AuditListResponse is one page of a tenant or platform audit trail.
//
// AuditListResponse 是租户或平台审计线索中的一页。
type AuditListResponse struct {
	Items      []AuditEntry `json:"items"`
	NextCursor string       `json:"next_cursor,omitempty"`
}

// AuditEntry is one administrative action, as rendered to the Console.
//
// AuditEntry 是渲染给 Console 的一次管理操作。
type AuditEntry struct {
	ID        string    `json:"id"`
	ActorID   string    `json:"actor_id"`
	Action    string    `json:"action"`
	Target    string    `json:"target"`
	Detail    string    `json:"detail"`
	IP        string    `json:"ip"`
	CreatedAt time.Time `json:"created_at"`
}

// VerifyRequest is the Gateway's key verification. It carries the hash, never
// the key: the Gateway hashes the caller's key itself, so a user's credential
// never travels to the control plane and never appears in its request logs.
//
// VerifyRequest 是 Gateway 的 key 校验请求。它携带哈希，绝不携带 key：Gateway 自己
// 对调用方的 key 做哈希，因此用户的凭据从不传到控制面，也从不出现在它的请求日志里。
type VerifyRequest struct {
	Hash string `json:"hash"`
}

// VerifyResponse tells the Gateway which tenant to attribute a request to, and
// what that tenant may consume. It carries nothing else — not the key's name,
// not its creator, not its expiry — because the data plane has no use for any
// of it and every extra field is one more thing to invalidate when it changes.
//
// Limits is the one addition that earns its place: the Gateway enforces the
// quota, and sending it here means enforcement costs no round trip of its own.
// It shares the identity's cache lifetime, so a limit change lands in the same
// window a revocation does.
//
// VerifyResponse 告诉 Gateway 该把一次请求归给哪个租户，以及该租户可以消耗多少。它
// 别无其他内容——不含 key 的名称、创建者或过期时间——因为数据面用不着它们，而每多一个
// 字段，就多一样在它变化时需要失效的东西。
//
// Limits 是唯一配得上位置的新增项：配额由 Gateway 执行，把它放在这里，意味着执行不必
// 自己付出一次往返。它与身份共用缓存生命期，因此一次限制变更的落地窗口与一次吊销相同。
//
// Models follows the same reasoning: the Gateway decides per request whether
// a model may be listed or called, so the lists it decides by travel here.
//
// Models 出于同样的理由：Gateway 逐个请求判断一个模型能否被列出或调用，因此它据以
// 判断的列表也随这里下发。
type VerifyResponse struct {
	ClaudePromptCacheTTL string               `json:"claude_prompt_cache_ttl,omitempty"`
	Accounts             accountaccess.Policy `json:"accounts"`
	TenantID             string               `json:"tenant_id"`
	KeyID                string               `json:"key_id"`
	Limits               quota.Limits         `json:"limits"`
	Models               modelaccess.Policy   `json:"models"`
	// Nodes lists the dedicated nodes closed to the tenant; an empty object
	// means none is. A Gateway that predates it ignores the field, which is
	// why Gateways are upgraded before any node is dedicated.
	//
	// Nodes 列出对该租户关闭的专属节点；空对象表示没有。早于该字段的 Gateway 会忽略
	// 它，这正是要先升级 Gateway、再专属任何节点的原因。
	Nodes nodeaccess.Policy `json:"nodes"`
	// BillingBlocked is present and true only for a prepaid tenant whose
	// balance is exhausted; the Gateway answers its requests with 402.
	//
	// BillingBlocked 仅在 prepaid 租户余额耗尽时出现且为 true；Gateway 对其请求回答
	// 402。
	BillingBlocked bool `json:"billing_blocked,omitempty"`
}

// SessionVerifyRequest is a Gateway's Studio session check. It carries the
// Console session token itself: unlike an API key, a session token is
// already a signed, short-lived credential that this service issued, and only
// this service holds the secret that verifies it.
//
// SessionVerifyRequest 是 Gateway 对 Studio 会话的校验请求。它携带控制面会话令牌
// 本身：与 API Key 不同，会话令牌是本服务签发的、已签名且短期有效的凭据，只有本服务
// 持有校验它的密钥。
type SessionVerifyRequest struct {
	Token string `json:"token"`
}

// SessionVerifyResponse is VerifyResponse plus the signed-in user. KeyID is
// always empty: the request is attributed to the user, not to a key.
//
// SessionVerifyResponse 是 VerifyResponse 加上已登录用户。KeyID 恒为空：请求归属到
// 用户而不是某把 key。
type SessionVerifyResponse struct {
	VerifyResponse
	UserID string `json:"user_id"`
	Role   string `json:"role"`
}

// OperatorTenant keeps contact details off tenant-facing responses.
type OperatorTenant struct {
	Tenant
	UserName string `json:"user_name,omitempty"`
	Email    string `json:"email,omitempty"`
}

// TenantListResponse is one page of tenants for a platform operator.
//
// TenantListResponse 是给平台运维的一页租户。
type TenantListResponse struct {
	Items      []OperatorTenant `json:"items"`
	NextCursor string           `json:"next_cursor,omitempty"`
}

// ModelAccessResponse is one common/modelaccess list. Scope is "platform" or
// a tenant id; an empty Models means that level is unrestricted, and the
// updated_* fields are absent for a list nobody has set.
//
// ModelAccessResponse 是一份 common/modelaccess 列表。Scope 为 "platform" 或某个
// 租户 id；Models 为空表示这一级不受限制；从未被设置过的列表不带 updated_* 字段。
type ModelAccessResponse struct {
	Scope     string     `json:"scope"`
	Models    []string   `json:"models"`
	UpdatedBy string     `json:"updated_by,omitempty"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

// SetModelAccessRequest replaces one list wholesale. An empty array removes
// the restriction at that level; there is no partial update, for the reason
// SetLimitsRequest gives.
//
// SetModelAccessRequest 整体替换一份列表。空数组表示解除这一级的限制；不支持部分
// 更新，理由与 SetLimitsRequest 相同。
type SetModelAccessRequest struct {
	Models []string `json:"models"`
}

// NodeAccess is one node's explicit access mode. Tenants lists the allowed
// tenants for "dedicated" and the excluded tenants for "shared_except".
//
// NodeAccess 是一台节点显式配置的访问方式。Tenants 在 dedicated 下是允许的租户，
// 在 shared_except 下是被排除的租户。
type NodeAccess struct {
	Mode      string     `json:"mode"`
	NodeID    string     `json:"node_id"`
	Tenants   []string   `json:"tenants"`
	UpdatedBy string     `json:"updated_by,omitempty"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

// NodeAccessListResponse is every dedicated node. It is not paginated: the
// list is capped at nodeaccess.MaxDedicatedNodes. A node absent from it is
// private.
//
// NodeAccessListResponse 是全部专属节点。它不分页：列表上限为
// nodeaccess.MaxDedicatedNodes。不在其中的节点默认不共享。
type NodeAccessListResponse struct {
	Items []NodeAccess `json:"items"`
}

// SetNodeAccessRequest replaces one node's tenants wholesale. An empty array
// makes the node shared again; there is no partial update, for the reason
// SetLimitsRequest gives.
//
// SetNodeAccessRequest 整体替换一台节点的租户。空数组让节点恢复共享；不支持部分
// 更新，理由与 SetLimitsRequest 相同。
type SetNodeAccessRequest struct {
	Mode    string   `json:"mode,optional"`
	Tenants []string `json:"tenants"`
}

// NodeBilling is one platform node marked free.
//
// NodeBilling 是一台被标记为免费的平台节点。
type NodeBilling struct {
	NodeID    string     `json:"node_id"`
	Free      bool       `json:"free"`
	UpdatedBy string     `json:"updated_by,omitempty"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

// NodeBillingListResponse is every free platform node; a node absent from
// it is charged. It is capped at nodeaccess.MaxDedicatedNodes.
//
// NodeBillingListResponse 是全部免费平台节点；不在其中的节点收费。上限为
// nodeaccess.MaxDedicatedNodes。
type NodeBillingListResponse struct {
	Items []NodeBilling `json:"items"`
}

// SetNodeBillingRequest makes a platform node free or charged.
//
// SetNodeBillingRequest 把一台平台节点设为免费或收费。
type SetNodeBillingRequest struct {
	Free *bool `json:"free"`
}

// RevocationGenerationResponse is one notification cursor or heartbeat.
//
// RevocationGenerationResponse 是一次失效通知游标或心跳。
type RevocationGenerationResponse struct {
	Generation int64 `json:"generation"`
}

// SetLimitsRequest sets the caller's own tenant's quota. There is no tenant id
// in it: the tenant comes from the session, so an admin cannot aim this at
// somebody else's tenant by editing a request body.
//
// SetLimitsRequest 设置调用方自己所属租户的配额。它里面没有租户 id：租户来自会话，
// 因此管理员无法通过改请求体把它指向别人的租户。
type SetLimitsRequest struct {
	RequestsPerMinute int `json:"requests_per_minute"`
	TokensPerMinute   int `json:"tokens_per_minute"`
	MaxConcurrent     int `json:"max_concurrent"`
}

// Limits returns the request in the shared contract's form.
//
// Limits 以共享契约的形式返回该请求。
func (r SetLimitsRequest) Limits() quota.Limits {
	return quota.Limits{
		RequestsPerMinute: r.RequestsPerMinute,
		TokensPerMinute:   r.TokensPerMinute,
		MaxConcurrent:     r.MaxConcurrent,
	}
}

// JobHistoryResponse is one persisted job as the tenant-facing Admin API
// shows it (STATUS.md's J07) — the persisted counterpart to the live
// workflowview.Job the fleet-backed /admin/v1/jobs already renders. Unlike
// JobResponse (the internal API's full record, meant only for a Gateway
// replica reconstructing its own routing), this omits NodeID, RuntimeID and
// BackendRunID: a tenant has no business knowing which node or backend run
// id served their request, the same omission the live view already makes
// for replica identity.
//
// UpdatedAt is when this record was last actually observed to change, not a
// live value — a run may have progressed further on the node without this
// row having caught up yet. See the ControlPlane README's 「Job 持久化契约」
// for why persisted state is a last-observed snapshot, and TerminalAt for
// the one timestamp that, once set, is guaranteed not to move again.
//
// JobHistoryResponse 是租户侧 Admin API 展示的一条持久化 job 记录（STATUS.md
// 的 J07）——是由 fleet 支撑的 `/admin/v1/jobs` 已经渲染的那个实时
// workflowview.Job 的持久化对应物。与 JobResponse（内部 API 的完整记录，
// 只为 Gateway 副本重建自己的路由而存在）不同，这里省去了 NodeID、RuntimeID
// 与 BackendRunID：租户没有理由知道是哪个节点或后端运行 id 服务了自己的请求，
// 这与实时视图已经对副本身份做的省略相同。
//
// UpdatedAt 是这条记录最后一次被真正观测到发生变化的时刻，不是一个实时值——
// 这次运行可能已经在节点上继续推进，只是这一行还没跟上。持久化状态为什么是
// 一份最后观测的快照，见 ControlPlane README「Job 持久化契约」；TerminalAt
// 则是唯一一个一旦被设置就保证不会再移动的时间戳。
// Artifacts is only populated by getJobHistory (one job, one extra query is
// cheap); listJobHistory leaves it nil rather than issuing a
// ListJobArtifacts per row for a page of jobs most callers never expand.
//
// Artifacts 只由 getJobHistory 填充（单个 job，多一次查询代价很低）；
// listJobHistory 让它保持 nil，而不是为一页里大多数调用方根本不会展开的每一行
// 都发起一次 ListJobArtifacts。
type JobHistoryResponse struct {
	JobID           string                `json:"job_id"`
	WorkflowID      string                `json:"workflow_id"`
	WorkflowVersion string                `json:"workflow_version,omitempty"`
	State           string                `json:"state"`
	ErrorSummary    string                `json:"error_summary,omitempty"`
	CreatedAt       time.Time             `json:"created_at"`
	UpdatedAt       time.Time             `json:"updated_at"`
	TerminalAt      *time.Time            `json:"terminal_at,omitempty"`
	Artifacts       []JobArtifactResponse `json:"artifacts,omitempty"`
}

// JobHistoryListResponse is one page of a tenant's persisted job history.
//
// JobHistoryListResponse 是一个租户持久化 job 历史中的一页。
type JobHistoryListResponse struct {
	Items      []JobHistoryResponse `json:"items"`
	NextCursor string               `json:"next_cursor,omitempty"`
}

// RequestLogRecordRequest is one record inside a POST /internal/v1/requestlogs
// batch.
//
// RequestLogRecordRequest 是一次 POST /internal/v1/requestlogs 批量推送里的
// 一条记录。
type RequestLogRecordRequest struct {
	RequestID   string    `json:"request_id"`
	TenantID    string    `json:"tenant_id"`
	KeyDisplay  string    `json:"key_display,omitempty"`
	Endpoint    string    `json:"endpoint"`
	StatusCode  int       `json:"status_code"`
	Outcome     string    `json:"outcome"`
	DurationMS  int64     `json:"duration_ms"`
	QueueWaitMS *int64    `json:"queue_wait_ms,omitempty"`
	ClaudeCLIMS *int64    `json:"claude_cli_ms,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	// Model is sent when the requested model is known. Error fields are sent for failed requests.
	// 已知请求模型时发送 Model。错误字段随失败请求发送。
	Model        string `json:"model,omitempty"`
	ErrorCode    string `json:"error_code,omitempty"`
	ErrorMessage string `json:"error_message,omitempty"`
	ErrorDetail  string `json:"error_detail,omitempty"`
}

// CreateRequestLogsRequest is the body of POST /internal/v1/requestlogs.
//
// CreateRequestLogsRequest 是 POST /internal/v1/requestlogs 的请求体。
type CreateRequestLogsRequest struct {
	Records []RequestLogRecordRequest `json:"records"`
}

// CreateRequestLogsResponse reports how many of the submitted records were
// accepted, so a Gateway replica's own observability can tell a malformed
// payload from a healthy one without the internal API ever needing to fail
// the whole batch over one bad entry.
//
// CreateRequestLogsResponse 报告提交的记录中有多少条被接受，使 Gateway 副本
// 自己的可观测性能够区分畸形负载与健康负载，而无需内部 API 因一条坏记录就
// 让整个批次失败。
type CreateRequestLogsResponse struct {
	Accepted int `json:"accepted"`
}

// RequestLogResponse is one persisted request record, as both the tenant and
// the operator search endpoints render it. Model is present when known. The error fields are present only
// for a failed request; ErrorDetail, the server-side cause, is rendered on the
// operator endpoint only, since it can name platform nodes and runtimes.
//
// RequestLogResponse 是一条已持久化的请求记录，租户与运维两个检索端点都用
// 这个形状渲染它。已知请求模型时返回 Model。错误字段只在失败请求上出现；服务端原因 ErrorDetail 只在运维
// 端点渲染，因为它可能指名平台的节点与运行时。
type RequestLogResponse struct {
	RequestID   string    `json:"request_id"`
	TenantID    string    `json:"tenant_id,omitempty"`
	KeyDisplay  string    `json:"key_display"`
	Endpoint    string    `json:"endpoint"`
	StatusCode  int       `json:"status_code"`
	Outcome     string    `json:"outcome"`
	DurationMS  int64     `json:"duration_ms"`
	QueueWaitMS *int64    `json:"queue_wait_ms,omitempty"`
	ClaudeCLIMS *int64    `json:"claude_cli_ms,omitempty"`
	CreatedAt   time.Time `json:"created_at"`

	Model        string `json:"model,omitempty"`
	ErrorCode    string `json:"error_code,omitempty"`
	ErrorMessage string `json:"error_message,omitempty"`
	ErrorDetail  string `json:"error_detail,omitempty"`
}

// RequestLogListResponse is one page of request records.
//
// RequestLogListResponse 是请求记录的一页结果。
type RequestLogListResponse struct {
	Items      []RequestLogResponse `json:"items"`
	NextCursor string               `json:"next_cursor,omitempty"`
}

// UsageRecordRequest is one record inside a POST /internal/v1/usagerecords
// batch.
//
// UsageRecordRequest 是一次 POST /internal/v1/usagerecords 批量推送里的
// 一条记录。
type UsageRecordRequest struct {
	RequestID        string    `json:"request_id"`
	TenantID         string    `json:"tenant_id"`
	Model            string    `json:"model"`
	Endpoint         string    `json:"endpoint"`
	PromptTokens     int64     `json:"prompt_tokens"`
	CompletionTokens int64     `json:"completion_tokens"`
	TotalTokens      int64     `json:"total_tokens"`
	CreatedAt        time.Time `json:"created_at"`
	// NodeID is sent only for a tenant-owned node, which leaves the request
	// unbilled when the record's tenant owns it.
	//
	// NodeID 只对商户自有节点发送；记录所属租户拥有该节点时，这次请求不计费。
	NodeID        string `json:"node_id,omitempty"`
	CachePrefix   int32  `json:"cache_prefix,omitempty"`
	ClaudeAgentID string `json:"claude_agent_id,omitempty"`
	// KeyID is the API key that made the request; the control plane resolves
	// the key's creator from it.
	//
	// KeyID 是发起请求的 API key；控制面据此解析出 key 的创建者。
	KeyID string `json:"key_id,omitempty"`
	// UserID is the signed-in user of a Studio request, which has no key.
	// It is ignored when KeyID is set: the key's creator wins.
	//
	// UserID 是 Studio 请求的登录用户，这类请求没有 key。KeyID 非空时忽略它，以 key 的
	// 创建者为准。
	UserID string `json:"user_id,omitempty"`
	// Details breaks the totals down by meter and Attributes carries the
	// request facts pricing may key on (common/pricing). A record whose
	// details or attributes break the limits keeps its totals and loses
	// only those, so its tokens are billed at the base price.
	//
	// Details 按计量项细分总数，Attributes 携带计价可能依据的请求属性
	// （common/pricing）。明细或属性违反上限的记录保留其总数，只丢掉明细与属性，使其
	// token 按基础价计费。
	Details    map[string]int64  `json:"details,omitempty"`
	Attributes map[string]string `json:"attributes,omitempty"`
}

// CreateUsageRecordsRequest is the body of POST /internal/v1/usagerecords.
//
// CreateUsageRecordsRequest 是 POST /internal/v1/usagerecords 的请求体。
type CreateUsageRecordsRequest struct {
	Records []UsageRecordRequest `json:"records"`
}

// CreateUsageRecordsResponse reports how many of the submitted records were
// accepted, mirroring CreateRequestLogsResponse exactly.
//
// CreateUsageRecordsResponse 报告提交的记录中有多少条被接受，与
// CreateRequestLogsResponse 完全对应。
type CreateUsageRecordsResponse struct {
	Accepted int `json:"accepted"`
}

// UsageSummaryEntryResponse is one (tenant, model) group's totals — the
// settlement query's unit of output. TenantID is empty on the tenant
// self-service endpoint, the same includeTenant convention
// renderRequestLog already follows: the tenant is already implied by the
// caller's own session there.
//
// UsageSummaryEntryResponse 是一个 (tenant, model) 分组的汇总——结算查询的
// 输出单元。TenantID 在租户自助端点上为空，与 renderRequestLog 已经遵循的
// 同一种 includeTenant 约定相同：那里租户已经由调用方自己的会话隐含。
type UsageSummaryEntryResponse struct {
	TenantID string `json:"tenant_id,omitempty"`
	// UserID and KeyID are present only for group_by=key. Either is empty
	// for usage recorded before attribution existed.
	//
	// UserID 与 KeyID 只在 group_by=key 时出现。归属功能上线前记录的用量两者为空。
	UserID           string     `json:"user_id,omitempty"`
	KeyID            string     `json:"key_id,omitempty"`
	Model            string     `json:"model"`
	PromptTokens     int64      `json:"prompt_tokens"`
	CompletionTokens int64      `json:"completion_tokens"`
	TotalTokens      int64      `json:"total_tokens"`
	RequestCount     int64      `json:"request_count"`
	LastUsedAt       *time.Time `json:"last_used_at,omitempty"`
	// CacheReadTokens and CacheWriteTokens are the prompt-cache parts of
	// PromptTokens. CostMicro appears only with billing on.
	//
	// CacheReadTokens 与 CacheWriteTokens 是 PromptTokens 中提示缓存的部分。CostMicro
	// 只在开启计费时出现。
	CacheSamples       int64  `json:"cache_samples,omitempty"`
	SystemChanges      int64  `json:"system_changes,omitempty"`
	ToolChanges        int64  `json:"tool_changes,omitempty"`
	HistoryChanges     int64  `json:"history_changes,omitempty"`
	ColdPrefixes       int64  `json:"cold_prefixes,omitempty"`
	SavingsRequests    int64  `json:"savings_requests,omitempty"`
	CacheSavingsMicro  *int64 `json:"cache_savings_micro,omitempty"`
	CacheMissCostMicro *int64 `json:"cache_miss_cost_micro,omitempty"`
	UpstreamCostMicro  *int64 `json:"upstream_cost_micro,omitempty"`
	GrossProfitMicro   *int64 `json:"gross_profit_micro,omitempty"`
	CostedRequests     int64  `json:"costed_requests,omitempty"`
	CacheReadTokens    int64  `json:"cache_read_tokens"`
	CacheWriteTokens   int64  `json:"cache_write_tokens"`
	CostMicro          *int64 `json:"cost_micro,omitempty"`
}

// UsageSummaryResponse is the settlement query's full result: one entry per
// (tenant, model) group within the queried window.
//
// UsageSummaryResponse 是结算查询的完整结果：查询窗口内每个 (tenant,
// model) 分组一条。
type UsageSummaryResponse struct {
	Items []UsageSummaryEntryResponse `json:"items"`
}

// CreateJobRequest is what a Gateway replica reports about a run it just
// submitted, per STATUS.md's J01/J04 persistence contract. TenantID is what
// the Gateway asserts about its own caller — this endpoint is guarded by the
// internal shared secret, not a tenant session, so there is no session to
// derive it from the way the Admin API's other writes do.
//
// NodeID, RuntimeID and BackendRunID travel over this internal channel even
// though no tenant-facing response ever carries them: a restarted Gateway
// replica recovering a job's route binding (STATUS.md's J06) has nowhere
// else to read them back from.
//
// CreateJobRequest 是一个 Gateway 副本就它刚提交的一次运行所报告的内容，对应
// STATUS.md 的 J01/J04 持久化契约。TenantID 是 Gateway 对自己调用方所做的
// 断言——本端点由内部共享密钥守卫，而不是租户会话，因此没有会话可供像 Admin API
// 其余写操作那样据以推导它。
//
// NodeID、RuntimeID 与 BackendRunID 会经由这条内部通道传输，即便没有任何面向
// 租户的响应会携带它们：一个正在恢复某个 job 路由绑定的重启后 Gateway 副本
// （STATUS.md 的 J06），没有别的地方能把它们读回来。
type CreateJobRequest struct {
	JobID           string `json:"job_id"`
	TenantID        string `json:"tenant_id"`
	WorkflowID      string `json:"workflow_id"`
	WorkflowVersion string `json:"workflow_version,omitempty"`
	NodeID          string `json:"node_id"`
	RuntimeID       string `json:"runtime_id"`
	BackendRunID    string `json:"backend_run_id"`
	State           string `json:"state"`
	ObservedSeq     int64  `json:"observed_seq"`
}

// JobResponse is the internal API's full record of one job — the storage
// layer's view, not the Admin API's. It is never served to a tenant session:
// listJobs (the Admin API's own handler) renders workflowview.Job instead,
// which is where the route binding this struct carries gets stripped.
//
// JobResponse 是内部 API 对一个 job 的完整记录——存储层的视角，不是 Admin API
// 的视角。它绝不提供给租户会话：listJobs（Admin API 自己的 handler）渲染的是
// workflowview.Job，这个结构体携带的路由绑定信息正是在那里被剥离的。
type JobResponse struct {
	JobID           string     `json:"job_id"`
	TenantID        string     `json:"tenant_id"`
	WorkflowID      string     `json:"workflow_id"`
	WorkflowVersion string     `json:"workflow_version,omitempty"`
	NodeID          string     `json:"node_id"`
	RuntimeID       string     `json:"runtime_id"`
	BackendRunID    string     `json:"backend_run_id"`
	State           string     `json:"state"`
	ErrorSummary    string     `json:"error_summary,omitempty"`
	ObservedSeq     int64      `json:"observed_seq"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
	TerminalAt      *time.Time `json:"terminal_at,omitempty"`
}

// ListActiveJobsResponse is every non-terminal job a Gateway replica
// recovering after a restart (STATUS.md's J06) owes a route binding —
// across every tenant, since a replica knows which nodes are connected to
// it, not which tenants submitted work to them.
//
// ListActiveJobsResponse 是一个重启后正在恢复的 Gateway 副本（STATUS.md 的
// J06）对某个路由绑定所欠的每一个非终态 job——跨越所有租户，因为一个副本
// 知道的是哪些节点连接到自己，而不是哪些租户把工作提交到了它们身上。
type ListActiveJobsResponse struct {
	Items []JobResponse `json:"items"`
}

// UpdateJobStateRequest is one status observation a Gateway replica reports
// — from a foreground poll, an SSE event, or its background syncer. See
// store.JobStateUpdate for the ObservedSeq gate this is applied under.
//
// UpdateJobStateRequest 是一个 Gateway 副本报告的一次状态观测——来自一次前台
// 轮询、一次 SSE 事件，或它的后台同步器。这次更新据以放行的 ObservedSeq 门槛，
// 见 store.JobStateUpdate。
type UpdateJobStateRequest struct {
	TenantID     string `json:"tenant_id"`
	State        string `json:"state"`
	ErrorSummary string `json:"error_summary,omitempty"`
	ObservedSeq  int64  `json:"observed_seq"`
}

// UpdateJobStateResponse reports whether this call's update was the one
// that applied, alongside the job's current row — which the caller needs to
// read regardless of Applied, since a lost race still leaves something on
// record worth knowing about.
//
// UpdateJobStateResponse 报告这次调用的更新是否是真正生效的那一个，并附上该
// job 当前的行——无论 Applied 为何，调用方都需要读取它，因为一次落败的竞争
// 依然会留下一条值得了解的记录。
type UpdateJobStateResponse struct {
	Applied bool        `json:"applied"`
	Job     JobResponse `json:"job"`
}

// CreateJobArtifactRequest is one artifact a run produced, with the public
// id the Gateway's own artifact listing already minted for it.
//
// CreateJobArtifactRequest 是一次运行产出的一个产物，携带 Gateway 自己的产物
// 列举已经为它铸造的公开 id。
type CreateJobArtifactRequest struct {
	ArtifactID string `json:"artifact_id"`
	TenantID   string `json:"tenant_id"`
	Filename   string `json:"filename"`
	Subfolder  string `json:"subfolder,omitempty"`
	Type       string `json:"type,omitempty"`
	// SHA256, SizeBytes, ContentType and StorageKey are omitted when the
	// reporting Gateway replica has not copied this artifact's bytes into
	// object storage. See model.JobArtifact's doc comment.
	//
	// 上报的 Gateway 副本尚未把这个产物的字节复制进对象存储时，SHA256、
	// SizeBytes、ContentType 与 StorageKey 均被省略。见 model.JobArtifact
	// 的文档注释。
	SHA256      string `json:"sha256,omitempty"`
	SizeBytes   int64  `json:"size_bytes,omitempty"`
	ContentType string `json:"content_type,omitempty"`
	StorageKey  string `json:"storage_key,omitempty"`
	// FileID names the files row of the stored bytes, omitted when there
	// are none. / FileID 指向所存字节的 files 行；没有字节时省略。
	FileID string `json:"file_id,omitempty"`
}

// RegisterFileRequest is the body of PUT /internal/v1/files/:id.
// RegisterFileRequest 是 PUT /internal/v1/files/:id 的请求体。
type RegisterFileRequest struct {
	TenantID    string `json:"tenant_id"`
	Storage     string `json:"storage"`
	ObjectKey   string `json:"object_key"`
	BizType     string `json:"biz_type"`
	BizID       string `json:"biz_id"`
	Kind        string `json:"kind"`
	Filename    string `json:"filename,omitempty"`
	ContentType string `json:"content_type,omitempty"`
}

// CompleteFileRequest is the body of POST /internal/v1/files/:id/complete.
// CompleteFileRequest 是 POST /internal/v1/files/:id/complete 的请求体。
type CompleteFileRequest struct {
	SizeBytes   int64  `json:"size_bytes"`
	SHA256      string `json:"sha256,omitempty"`
	ContentType string `json:"content_type,omitempty"`
}

// InternalFile is one files row, for the Gateway only: it carries the object
// key. / InternalFile 是一行 files，只供 Gateway 使用：其中带有对象 key。
type InternalFile struct {
	ID          string    `json:"id"`
	TenantID    string    `json:"tenant_id"`
	Storage     string    `json:"storage"`
	ObjectKey   string    `json:"object_key"`
	BizType     string    `json:"biz_type"`
	BizID       string    `json:"biz_id"`
	Kind        string    `json:"kind"`
	Filename    string    `json:"filename"`
	ContentType string    `json:"content_type"`
	SizeBytes   int64     `json:"size_bytes"`
	SHA256      string    `json:"sha256"`
	Status      string    `json:"status"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// ListFilesResponse is one page of GET /internal/v1/files.
// ListFilesResponse 是 GET /internal/v1/files 的一页。
type ListFilesResponse struct {
	Items []InternalFile `json:"items"`
}

// JobArtifactResponse is one recorded artifact. It is shared by the
// internal API's own listing and by the tenant-facing job history view
// (JobHistoryResponse.Artifacts), so — like JobHistoryResponse's own doc
// comment already draws for NodeID/RuntimeID/BackendRunID — it carries only
// what is safe either way: SHA256, SizeBytes and ContentType describe the
// tenant's own file and are no more revealing than the Content-Disposition
// a download already sends, but model.JobArtifact's StorageKey never
// appears here. StorageKey is meaningless without knowing which object
// storage backend a Gateway replica is configured to read it from, and a
// tenant has no business learning that backend's internal addressing any
// more than they do a node id.
//
// JobArtifactResponse 是一条已记录的产物。它被内部 API 自己的列举与面向
// 租户的 job 历史视图（JobHistoryResponse.Artifacts）共用，因此——如同
// JobHistoryResponse 自己的文档注释已经为 NodeID/RuntimeID/BackendRunID
// 划出的界线——它只携带无论哪种场景都安全的内容：SHA256、SizeBytes 与
// ContentType 描述的是租户自己的文件，其暴露程度不超过下载本就会发出的
// Content-Disposition，但 model.JobArtifact 的 StorageKey 从不出现在这里。
// 不知道 Gateway 副本配置读取它所用的是哪个对象存储后端，StorageKey 就毫无
// 意义，而租户没有理由了解该后端的内部寻址，正如他们没有理由了解节点 id。
type JobArtifactResponse struct {
	ArtifactID  string    `json:"artifact_id"`
	JobID       string    `json:"job_id"`
	TenantID    string    `json:"tenant_id"`
	Filename    string    `json:"filename"`
	Subfolder   string    `json:"subfolder,omitempty"`
	Type        string    `json:"type,omitempty"`
	SHA256      string    `json:"sha256,omitempty"`
	SizeBytes   int64     `json:"size_bytes,omitempty"`
	ContentType string    `json:"content_type,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

// ListJobArtifactsResponse is one job's recorded artifacts.
//
// ListJobArtifactsResponse 是一个 job 已记录的产物。
type ListJobArtifactsResponse struct {
	Items []JobArtifactResponse `json:"items"`
}

// ExpiredJobArtifact is one artifact record a cleanup sweep (STATUS.md's
// P04) may reap, returned only from the internal (Gateway-only) API — it is
// not JobArtifactResponse and never will be, because unlike that type it
// carries StorageKey: the caller here is exactly the one party that needs
// it, to delete the object storage bytes before the row itself is deleted.
//
// ExpiredJobArtifact 是一次清理扫描（STATUS.md 的 P04）可能回收的一条产物
// 记录，只从内部（仅 Gateway 可用）API 返回——它不是、也永远不会是
// JobArtifactResponse，因为与那个类型不同，它携带 StorageKey：这里的调用方
// 正是唯一需要它的那一方，用来在这一行本身被删除之前，先删掉对象存储里的
// 字节。
type ExpiredJobArtifact struct {
	ArtifactID string    `json:"artifact_id"`
	JobID      string    `json:"job_id"`
	TenantID   string    `json:"tenant_id"`
	Type       string    `json:"type"`
	StorageKey string    `json:"storage_key,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}

// ArtifactRouteResponse is one artifact's full internal record, returned
// only from the internal (Gateway-only) API — like ExpiredJobArtifact it
// carries StorageKey and is never JobArtifactResponse, plus the owning job's
// NodeID/RuntimeID, so a Gateway replica that has never seen this artifact
// before (STATUS.md's Gateway 故障切换收尾: a terminal job's artifact
// downloaded from a replica other than the one that ran it, or the same
// replica after a restart) can reconstruct enough to serve it — from object
// storage if StorageKey is set, or by pulling live from the node otherwise.
//
// ArtifactRouteResponse 是一条产物的完整内部记录，只从内部（仅 Gateway 可用）
// API 返回——与 ExpiredJobArtifact 一样携带 StorageKey，绝不是
// JobArtifactResponse，并额外带上所属 job 的 NodeID/RuntimeID，好让一个此前
// 从未见过这个产物的 Gateway 副本（STATUS.md 的「Gateway 故障切换收尾」：
// 一个终态 job 的产物从跑它之外的副本下载，或同一副本重启之后）能重建出
// 足够的信息来提供它——StorageKey 非空时读对象存储，否则回退到从节点实时
// 拉取。
type ArtifactRouteResponse struct {
	ArtifactID  string `json:"artifact_id"`
	JobID       string `json:"job_id"`
	TenantID    string `json:"tenant_id"`
	Filename    string `json:"filename"`
	Subfolder   string `json:"subfolder,omitempty"`
	Type        string `json:"type,omitempty"`
	ContentType string `json:"content_type,omitempty"`
	SizeBytes   int64  `json:"size_bytes,omitempty"`
	StorageKey  string `json:"storage_key,omitempty"`
	NodeID      string `json:"node_id"`
	RuntimeID   string `json:"runtime_id"`
}

// ListExpiredJobArtifactsResponse is one page of artifacts eligible for
// cleanup.
//
// ListExpiredJobArtifactsResponse 是一页可供清理的产物。
type ListExpiredJobArtifactsResponse struct {
	Items []ExpiredJobArtifact `json:"items"`
}

// ErrorResponse is the failure shape every endpoint returns.
//
// ErrorResponse 是每个端点返回失败时的形状。
type ErrorResponse struct {
	Error string `json:"error"`
	// Code, when present, is a stable machine-readable reason for the
	// error, for a client to show its own text; so far only refund
	// refusals set it.
	//
	// Code 出现时是该错误稳定的机器可读原因，供客户端展示自己的文案；目前只有退款
	// 拒绝会设置它。
	Code string `json:"code,omitempty"`
}

// -----------------------------------------------------------------------
// Platform operators and node ops (STATUS.md's P01)
// -----------------------------------------------------------------------

// CreatePlatformOperatorRequest bootstraps a platform operator account. It
// is guarded by the bootstrap token, not a session — see
// createPlatformOperator's doc comment.
//
// CreatePlatformOperatorRequest 引导创建一个平台运维账户。它由 bootstrap
// token 而不是会话守卫——见 createPlatformOperator 的文档注释。
type CreatePlatformOperatorRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	Name     string `json:"name,omitempty"`
}

// PlatformOperator is a platform operator, as rendered to the Console.
// PasswordHash has no field here for the same reason User's does not.
//
// PlatformOperator 是一个平台运维账户，以呈现给 Console 的形式表达。这里没有
// PasswordHash 字段，理由与 User 相同。
type PlatformOperator struct {
	ID          string     `json:"id"`
	Email       string     `json:"email"`
	Name        string     `json:"name"`
	Status      string     `json:"status"`
	LastLoginAt *time.Time `json:"last_login_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

// PlatformOperatorListResponse is one page of platform operators.
//
// PlatformOperatorListResponse 是一页平台运维账户。
type PlatformOperatorListResponse struct {
	Items      []PlatformOperator `json:"items"`
	NextCursor string             `json:"next_cursor,omitempty"`
}

// PlatformLoginResponse carries the session token and who it belongs to,
// mirroring LoginResponse for a platform operator instead of a tenant user.
//
// PlatformLoginResponse 携带会话令牌及其归属，与 LoginResponse 对应，只是
// 面向平台运维而不是租户用户。
type PlatformLoginResponse struct {
	Token     string           `json:"token"`
	ExpiresAt time.Time        `json:"expires_at"`
	Operator  PlatformOperator `json:"operator"`
}

// -----------------------------------------------------------------------
// Alert rules (STATUS.md's P09/C29)
// -----------------------------------------------------------------------

// AlertRuleRequest is the body of both POST /operator/v1/alert-rules and
// PATCH /operator/v1/alert-rules/:id — the latter is a full-replace update,
// see store.AlertRuleUpdate's doc comment.
//
// AlertRuleRequest 是 POST /operator/v1/alert-rules 与
// PATCH /operator/v1/alert-rules/:id 共用的请求体——后者是整体替换式更新，
// 见 store.AlertRuleUpdate 的文档注释。
type AlertRuleRequest struct {
	Name               string  `json:"name"`
	Metric             string  `json:"metric"`
	Operator           string  `json:"operator"`
	Threshold          float64 `json:"threshold"`
	ConsecutiveBuckets int     `json:"consecutive_buckets"`
	WebhookURL         string  `json:"webhook_url,omitempty"`
	Enabled            bool    `json:"enabled"`
}

// AlertRuleResponse is one alert rule.
//
// AlertRuleResponse 是一条告警规则。
type AlertRuleResponse struct {
	ID                 string    `json:"id"`
	Name               string    `json:"name"`
	Metric             string    `json:"metric"`
	Operator           string    `json:"operator"`
	Threshold          float64   `json:"threshold"`
	ConsecutiveBuckets int       `json:"consecutive_buckets"`
	WebhookURL         string    `json:"webhook_url,omitempty"`
	Enabled            bool      `json:"enabled"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
}

// AlertRuleListResponse is one page of alert rules.
//
// AlertRuleListResponse 是一页告警规则。
type AlertRuleListResponse struct {
	Items      []AlertRuleResponse `json:"items"`
	NextCursor string              `json:"next_cursor,omitempty"`
}

// AlertInstanceResponse is one fired alert instance. RuleName is
// denormalized in by the handler (a lookup against the small alert_rules
// table, not stored redundantly) so the Console list doesn't need a
// second round trip per row.
//
// AlertInstanceResponse 是一条已触发的告警实例。RuleName 由 handler 反查
// 填入（查询的是很小的 alert_rules 表，而非冗余存储），这样 Console 的
// 列表页每一行都不需要再多发一次请求。
type AlertInstanceResponse struct {
	ID              string     `json:"id"`
	RuleID          string     `json:"rule_id"`
	RuleName        string     `json:"rule_name"`
	Status          string     `json:"status"`
	ValueAtFire     float64    `json:"value_at_fire"`
	CreatedAt       time.Time  `json:"created_at"`
	LastEvaluatedAt time.Time  `json:"last_evaluated_at"`
	ResolvedAt      *time.Time `json:"resolved_at,omitempty"`
	AcknowledgedBy  string     `json:"acknowledged_by,omitempty"`
	AcknowledgedAt  *time.Time `json:"acknowledged_at,omitempty"`
	NotifyStatus    string     `json:"notify_status"`
	NotifyAttempts  int        `json:"notify_attempts"`
}

// AlertInstanceListResponse is one page of alert instances.
//
// AlertInstanceListResponse 是一页告警实例。
type AlertInstanceListResponse struct {
	Items      []AlertInstanceResponse `json:"items"`
	NextCursor string                  `json:"next_cursor,omitempty"`
}

// NodeOpsRequest is the body non-approval node-ops write endpoints accept: none of
// them take any field beyond the node_id already in the path, so this is an
// intentionally empty struct rather than an absent one — decode's
// DisallowUnknownFields still refuses a caller that sent something, which is
// worth catching (an accidental "reason" field, say) rather than silently
// ignoring.
//
// NodeOpsRequest 是审批以外的节点操作写端点接受的请求体：它们都不接受除路径里的
// node_id 之外的任何字段，因此这里是一个刻意留空的结构体，而不是干脆没有
// ——decode 的 DisallowUnknownFields 依然会拒绝发来了内容的调用方，这样的
// 内容（比如不小心传了个 "reason" 字段）值得被发现，而不是被悄悄忽略。
type NodeOpsRequest struct{}

type ApproveNodeRequest struct {
	Shared bool `json:"shared,optional"`
}

// NodeState is one node_id's entry in the Registry's identity ledger, as
// ListNodeStates reports it.
//
// NodeState 是一个 node_id 在 Registry 身份账本里的条目，即 ListNodeStates
// 所报告的内容。
type NodeState struct {
	NodeID          string    `json:"node_id"`
	PendingApproval bool      `json:"pending_approval"`
	Disabled        bool      `json:"disabled"`
	Maintenance     bool      `json:"maintenance"`
	FirstSeenAt     time.Time `json:"first_seen_at"`
	LastSeenAt      time.Time `json:"last_seen_at"`
}

// ListNodeStatesResponse is every node_id the identity ledger has an
// opinion about.
//
// ListNodeStatesResponse 是身份账本里有记录的每一个 node_id。
type ListNodeStatesResponse struct {
	Items []NodeState `json:"items"`
}

// ModelPullTriggerRequest is POST /operator/v1/nodes/:id/model-pulls's body
// (STATUS.md's P2 model distribution subtask two).
//
// ModelPullTriggerRequest 是 POST /operator/v1/nodes/:id/model-pulls 的请求体
// （STATUS.md 的 P2 模型分发子任务二）。
type ModelPullTriggerRequest struct {
	Names []string `json:"names"`
}

// ModelPullReplicaStatus is one configured Gateway replica's answer to a
// model-pull trigger or status call, as modelpullrouter.ReplicaStatus
// reports it.
//
// ModelPullReplicaStatus 是某个已配置 Gateway 副本对模型拉取触发或状态查询
// 的作答，即 modelpullrouter.ReplicaStatus 所报告的内容。
type ModelPullReplicaStatus struct {
	Endpoint  string `json:"endpoint"`
	Connected bool   `json:"connected"`
	Error     string `json:"error,omitempty"`
}

// ModelPullTriggerResponse confirms a trigger reached at least one
// connected replica; it never confirms a name was accepted by the Agent's
// manifest — see modelpullapi's own triggerResponse for why.
//
// ModelPullTriggerResponse 确认触发已经到达至少一个已连接副本；它从不确认
// 某个名字被 Agent 的清单接受——原因见 modelpullapi 自己的 triggerResponse。
type ModelPullTriggerResponse struct {
	Replicas []ModelPullReplicaStatus `json:"replicas"`
}

// ModelPullStatus is one named pull's status, as GET
// /operator/v1/nodes/:id/model-pulls reports it.
//
// ModelPullStatus 是某一个命名拉取的状态，即 GET
// /operator/v1/nodes/:id/model-pulls 所报告的内容。
type ModelPullStatus struct {
	Name            string    `json:"name"`
	State           string    `json:"state"`
	BytesDownloaded int64     `json:"bytes_downloaded"`
	BytesTotal      int64     `json:"bytes_total"`
	Reason          string    `json:"reason,omitempty"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// ModelPullStatusResponse is GET /operator/v1/nodes/:id/model-pulls's body.
//
// ModelPullStatusResponse 是 GET /operator/v1/nodes/:id/model-pulls 的响应体。
type ModelPullStatusResponse struct {
	Pulls    []ModelPullStatus        `json:"pulls"`
	Replicas []ModelPullReplicaStatus `json:"replicas"`
}

// ComfyUIManagedTriggerRequest is POST
// /operator/v1/nodes/:id/comfyui-managed's body (STATUS.md's P2 ComfyUI
// Managed Docker deployment subtask two). Action must be one of "start",
// "stop", "restart".
//
// ComfyUIManagedTriggerRequest 是 POST
// /operator/v1/nodes/:id/comfyui-managed 的请求体（STATUS.md 的 P2 ComfyUI
// Managed Docker 部署子任务二）。Action 必须是 "start"、"stop"、"restart"
// 之一。
type ComfyUIManagedTriggerRequest struct {
	Action string `json:"action"`
}

// ComfyUIManagedReplicaStatus is one configured Gateway replica's answer to
// a ComfyUI Managed trigger or status call, as
// comfyuimanagedrouter.ReplicaStatus reports it.
//
// ComfyUIManagedReplicaStatus 是某个已配置 Gateway 副本对 ComfyUI Managed
// 触发或状态查询的作答，即 comfyuimanagedrouter.ReplicaStatus 所报告的内容。
type ComfyUIManagedReplicaStatus struct {
	Endpoint  string `json:"endpoint"`
	Connected bool   `json:"connected"`
	Error     string `json:"error,omitempty"`
}

// ComfyUIManagedTriggerResponse confirms a trigger reached at least one
// connected replica; it never confirms the Agent actually applied the
// action — see comfyuimanagedapi's own triggerResponse for why.
//
// ComfyUIManagedTriggerResponse 确认触发已经到达至少一个已连接副本；它从不
// 确认 Agent 真的执行了这个动作——原因见 comfyuimanagedapi 自己的
// triggerResponse。
type ComfyUIManagedTriggerResponse struct {
	Replicas []ComfyUIManagedReplicaStatus `json:"replicas"`
}

// ComfyUIManagedInstanceStatus is the one Managed instance's status, as GET
// /operator/v1/nodes/:id/comfyui-managed reports it.
//
// ComfyUIManagedInstanceStatus 是那一个 Managed 实例的状态，即 GET
// /operator/v1/nodes/:id/comfyui-managed 所报告的内容。
type ComfyUIManagedInstanceStatus struct {
	ContainerName string                     `json:"container_name"`
	State         string                     `json:"state"`
	UpdatedAt     time.Time                  `json:"updated_at"`
	CustomNodes   []ComfyUIManagedCustomNode `json:"custom_nodes,omitempty"`
}

// ComfyUIManagedCustomNode is one custom node a Managed instance reports
// installed (STATUS.md's P2 ComfyUI Managed Docker deployment, subtask 4).
//
// ComfyUIManagedCustomNode 是一个 Managed 实例上报已安装的自定义节点
// （STATUS.md 的 P2 ComfyUI Managed Docker 部署子任务四）。
type ComfyUIManagedCustomNode struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// ComfyUIManagedCustomNodeInstallRequest is POST
// /operator/v1/nodes/:id/comfyui-managed/custom-nodes's body (STATUS.md's
// P2 ComfyUI Managed Docker deployment, subtask 4).
//
// ComfyUIManagedCustomNodeInstallRequest 是 POST
// /operator/v1/nodes/:id/comfyui-managed/custom-nodes 的请求体（STATUS.md
// 的 P2 ComfyUI Managed Docker 部署子任务四）。
type ComfyUIManagedCustomNodeInstallRequest struct {
	Name string `json:"name"`
}

// ComfyUIManagedStatusResponse is GET
// /operator/v1/nodes/:id/comfyui-managed's body.
//
// ComfyUIManagedStatusResponse 是 GET /operator/v1/nodes/:id/comfyui-managed
// 的响应体。
type ComfyUIManagedStatusResponse struct {
	Instances []ComfyUIManagedInstanceStatus `json:"instances"`
	Replicas  []ComfyUIManagedReplicaStatus  `json:"replicas"`
}

// MetricsHistoryPoint is one bucket of a MetricsHistorySeries (P08, Console C27).
//
// MetricsHistoryPoint 是 MetricsHistorySeries 的一个 bucket(P08，Console C27)。
type MetricsHistoryPoint struct {
	BucketAt time.Time `json:"bucket_at"`
	Value    float64   `json:"value"`
}

// MetricsHistorySeries is one (metric, labels) time series over the queried
// window.
//
// MetricsHistorySeries 是查询窗口内一条 (metric, labels) 时间序列。
type MetricsHistorySeries struct {
	Metric string                `json:"metric"`
	Labels map[string]string     `json:"labels"`
	Points []MetricsHistoryPoint `json:"points"`
}

// MetricsHistoryResponse answers GET /operator/v1/metrics/history.
//
// MetricsHistoryResponse 回答 GET /operator/v1/metrics/history。
type MetricsHistoryResponse struct {
	Since  time.Time              `json:"since"`
	Until  time.Time              `json:"until"`
	Series []MetricsHistorySeries `json:"series"`
}

// CreateResponseTurnRequest is what a Gateway replica reports after
// finishing one Responses API turn the caller asked to persist, per
// STATUS.md's P2 "Responses 持久会话". TenantID is the Gateway's own
// assertion about its caller, the same reason it is a body field on
// CreateJobRequest rather than something read from a session.
//
// Messages is opaque JSON this service never parses — see
// model.ResponseTurn's doc comment for why. It is what the Gateway must
// send back unchanged when a later turn's previous_response_id points here.
//
// CreateResponseTurnRequest 是一个 Gateway 副本在完成调用方要求持久化的
// 一轮 Responses API 之后所报告的内容，对应 STATUS.md 的 P2「Responses 持久
// 会话」。TenantID 是 Gateway 对自己调用方所做的断言，理由与它是
// CreateJobRequest 的请求体字段而非从会话读取相同。
//
// Messages 是本服务从不解析的不透明 JSON——为什么，见 model.ResponseTurn 的
// 文档注释。它是当此后某一轮的 previous_response_id 指向这里时，Gateway
// 必须原样取回的内容。
type CreateResponseTurnRequest struct {
	ResponseID         string          `json:"response_id"`
	TenantID           string          `json:"tenant_id"`
	PreviousResponseID string          `json:"previous_response_id,omitempty"`
	Model              string          `json:"model,omitempty"`
	Messages           json.RawMessage `json:"messages"`
}

// ResponseTurnResponse is the internal API's record of one persisted turn.
//
// ResponseTurnResponse 是内部 API 对一轮已持久化记录的呈现。
type ResponseTurnResponse struct {
	ResponseID         string          `json:"response_id"`
	TenantID           string          `json:"tenant_id"`
	PreviousResponseID string          `json:"previous_response_id,omitempty"`
	Model              string          `json:"model,omitempty"`
	Messages           json.RawMessage `json:"messages"`
	CreatedAt          time.Time       `json:"created_at"`
}

// NodeProviderRequest is the body of PUT .../nodes/:node_id/providers/:runtime_id.
// APIKey is write-only: omit it to keep the saved key, which is allowed only
// while kind and base_url are unchanged; a local CLI or local inference
// server may otherwise omit it to have no key. AccountDir applies to codex
// and claude only.
//
// NodeProviderRequest 是 PUT .../nodes/:node_id/providers/:runtime_id 的请求体。APIKey
// 只写不读：省略表示保留已保存的 Key，仅在 kind 与 base_url 都不变时允许；除此之外，本机
// CLI 或本地推理服务可以省略它，表示没有 Key。AccountDir 只适用于 codex 与 claude。
type NodeProviderRequest struct {
	Kind       string   `json:"kind"`
	BaseURL    string   `json:"base_url"`
	APIKey     *string  `json:"api_key,omitempty"`
	Models     []string `json:"models"`
	AccountDir string   `json:"account_dir,omitempty"`
}

// NodeProvider is one provisioned runtime without its key. State is the
// Agent's last report for it ("active", "conflict", "failed"), empty until the node has applied a version that includes
// it. HasKey is false for a runtime saved without a key.
//
// NodeProvider 是一个不含 Key 的下发运行时。State 是 Agent 对它的最后回报
// （"active"、"conflict"、"failed"），节点应用包含它的版本之前为空。
// HasKey 对保存时没有 Key 的运行时为 false。
type NodeProvider struct {
	ID         string    `json:"id"`
	Kind       string    `json:"kind"`
	BaseURL    string    `json:"base_url"`
	Models     []string  `json:"models"`
	AccountDir string    `json:"account_dir"`
	HasKey     bool      `json:"has_key"`
	KeyLast4   string    `json:"key_last4"`
	UpdatedBy  string    `json:"updated_by"`
	UpdatedAt  time.Time `json:"updated_at"`
	State      string    `json:"state"`
}

// NodeProviderReport is the Agent's last remote provider report. Outcome is
// "none", "applied", "disabled", "open_failed", "invalid", "stale" or
// "store_failed".
//
// NodeProviderReport 是 Agent 最后一次远程供应商回报。Outcome 为 "none"、"applied"、
// "disabled"、"open_failed"、"invalid"、"stale" 或 "store_failed"。
type NodeProviderReport struct {
	AppliedVersion   uint64     `json:"applied_version"`
	AttemptedVersion uint64     `json:"attempted_version"`
	Outcome          string     `json:"outcome"`
	UpdatedAt        *time.Time `json:"updated_at,omitempty"`
}

// NodeProvidersResponse is GET .../nodes/:node_id/providers's body.
//
// NodeProvidersResponse 是 GET .../nodes/:node_id/providers 的响应体。
type NodeProvidersResponse struct {
	Version   uint64              `json:"version"`
	Connected bool                `json:"connected"`
	Report    *NodeProviderReport `json:"report,omitempty"`
	Items     []NodeProvider      `json:"items"`
}

// NodeProviderWriteResponse answers a PUT or DELETE. Delivered false means
// the node was not reachable now; the control plane resends it later.
//
// NodeProviderWriteResponse 是 PUT 或 DELETE 的响应。Delivered 为 false 表示节点此刻不可达；
// 控制面稍后重发。
type NodeProviderWriteResponse struct {
	Item      *NodeProvider `json:"item,omitempty"`
	Version   uint64        `json:"version"`
	Delivered bool          `json:"delivered"`
}

// -----------------------------------------------------------------------
// Tenant object storage (/admin/v1/storage, /internal/v1/tenants/:id/storage)
// 租户自有对象存储
// -----------------------------------------------------------------------

// TenantStorageS3 is the S3 part of a tenant's storage, without its secret.
// TenantStorageS3 是租户存储的 S3 部分，不含密钥。
type TenantStorageS3 struct {
	Endpoint         string `json:"endpoint"`
	Region           string `json:"region"`
	Bucket           string `json:"bucket"`
	Prefix           string `json:"prefix"`
	PathStyle        bool   `json:"path_style"`
	AccessKeyIDLast4 string `json:"access_key_id_last4"`
}

// TenantStorageWebDAV is the WebDAV part of a tenant's storage, without its
// password.
// TenantStorageWebDAV 是租户存储的 WebDAV 部分，不含密码。
type TenantStorageWebDAV struct {
	URL      string `json:"url"`
	Dir      string `json:"dir"`
	Username string `json:"username"`
}

// TenantStorage is a tenant's storage as its admins see it.
// TenantStorage 是租户管理员看到的存储。
type TenantStorage struct {
	Kind          string               `json:"kind"`
	S3            *TenantStorageS3     `json:"s3"`
	WebDAV        *TenantStorageWebDAV `json:"webdav"`
	RetentionDays int                  `json:"retention_days"`
	UpdatedBy     string               `json:"updated_by"`
	UpdatedAt     time.Time            `json:"updated_at"`
}

// TenantStorageResponse answers GET /admin/v1/storage.
// TenantStorageResponse 是 GET /admin/v1/storage 的答复。
type TenantStorageResponse struct {
	Enabled               bool           `json:"enabled"`
	AllowPrivateEndpoints bool           `json:"allow_private_endpoints"`
	Storage               *TenantStorage `json:"storage"`
}

// TenantStorageS3Request is the S3 part of PUT /admin/v1/storage. Absent or
// null keys keep the saved ones.
// TenantStorageS3Request 是 PUT /admin/v1/storage 的 S3 部分。Key 缺省或为 null 表示保留。
type TenantStorageS3Request struct {
	Endpoint        string  `json:"endpoint"`
	Region          string  `json:"region"`
	Bucket          string  `json:"bucket"`
	Prefix          string  `json:"prefix"`
	PathStyle       bool    `json:"path_style"`
	AccessKeyID     *string `json:"access_key_id"`
	SecretAccessKey *string `json:"secret_access_key"`
}

// TenantStorageWebDAVRequest is the WebDAV part of PUT /admin/v1/storage. An
// absent or null password keeps the saved one.
// TenantStorageWebDAVRequest 是 PUT /admin/v1/storage 的 WebDAV 部分。密码缺省或为 null
// 表示保留。
type TenantStorageWebDAVRequest struct {
	URL      string  `json:"url"`
	Dir      string  `json:"dir"`
	Username string  `json:"username"`
	Password *string `json:"password"`
}

// TenantStorageRequest is the body of PUT /admin/v1/storage.
// TenantStorageRequest 是 PUT /admin/v1/storage 的请求体。
type TenantStorageRequest struct {
	Kind          string                      `json:"kind"`
	S3            *TenantStorageS3Request     `json:"s3"`
	WebDAV        *TenantStorageWebDAVRequest `json:"webdav"`
	RetentionDays int                         `json:"retention_days"`
}

// TenantStorageErrorResponse is a refused save: Code is stable, Reason
// further classifies storage_unreachable.
// TenantStorageErrorResponse 是被拒的保存：Code 稳定不变，Reason 进一步说明
// storage_unreachable。
type TenantStorageErrorResponse struct {
	Error  string `json:"error"`
	Code   string `json:"code"`
	Reason string `json:"reason,omitempty"`
}

// InternalTenantStorageS3 is the S3 part of a tenant's storage with its keys.
// InternalTenantStorageS3 是带 Key 的租户存储 S3 部分。
type InternalTenantStorageS3 struct {
	Endpoint        string `json:"endpoint"`
	Region          string `json:"region"`
	Bucket          string `json:"bucket"`
	Prefix          string `json:"prefix"`
	PathStyle       bool   `json:"path_style"`
	AccessKeyID     string `json:"access_key_id"`
	SecretAccessKey string `json:"secret_access_key"`
}

// InternalTenantStorageWebDAV is the WebDAV part of a tenant's storage with
// its password.
// InternalTenantStorageWebDAV 是带密码的租户存储 WebDAV 部分。
type InternalTenantStorageWebDAV struct {
	URL      string `json:"url"`
	Dir      string `json:"dir"`
	Username string `json:"username"`
	Password string `json:"password"`
}

// InternalTenantStorage answers the Gateway's read of a tenant's storage.
// InternalTenantStorage 是 Gateway 读取租户存储的答复。
type InternalTenantStorage struct {
	TenantID              string                       `json:"tenant_id,omitempty"`
	Configured            bool                         `json:"configured"`
	AllowPrivateEndpoints bool                         `json:"allow_private_endpoints"`
	Version               uint64                       `json:"version,omitempty"`
	Kind                  string                       `json:"kind,omitempty"`
	S3                    *InternalTenantStorageS3     `json:"s3,omitempty"`
	WebDAV                *InternalTenantStorageWebDAV `json:"webdav,omitempty"`
	RetentionDays         int                          `json:"retention_days"`
}

// InternalRetainedTenantStorageResponse is one page of storages with a
// positive retention.
// InternalRetainedTenantStorageResponse 是一页保留天数为正的存储。
type InternalRetainedTenantStorageResponse struct {
	Items []InternalTenantStorage `json:"items"`
	Next  string                  `json:"next"`
}
