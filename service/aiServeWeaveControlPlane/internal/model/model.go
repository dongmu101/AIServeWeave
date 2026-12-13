// Package model holds the control plane's persisted entities and the gorm
// mapping for them. Its five base tables are tenants, users,
// platform_operators, api_keys, and audit_logs; feature-specific models land
// only with the features that need them.
//
// One rule shapes every struct here: a field that holds a credential holds
// only its irreversible form. There is no column anywhere in this package that
// a leaked database dump could be replayed from.
//
// model 包保存控制面的持久化实体及其 gorm 映射。五张基础表是 tenants、users、
// platform_operators、api_keys 与 audit_logs；功能专用模型只随真正需要它们的功能落地。
//
// 有一条规则塑造了这里的每一个结构体：凡是保存凭据的字段，只保存其不可逆形式。本包
// 中不存在任何一列，能让泄漏的数据库转储被重放利用。
package model

import (
	"time"

	"AIServeWeave/common/pricing"
	"AIServeWeave/common/quota"
)

// Status values shared by tenants, users and API keys. They are strings
// rather than integers because these rows are read by people during an
// incident, and a status column that reads "revoked" needs no lookup table.
//
// tenants、users 与 API key 共用的状态取值。用字符串而不是整数，是因为这些行会在故障
// 处置时被人直接阅读，而一个写着 "revoked" 的状态列不需要再去查对照表。
const (
	// StatusActive is the only status that may serve traffic.
	//
	// StatusActive 是唯一可以承载流量的状态。
	StatusActive = "active"
	// StatusSuspended is an administrative hold: reversible, and applied to a
	// tenant or user rather than to one credential.
	//
	// StatusSuspended 是管理性的暂停：可逆，且作用于租户或用户，而不是某一个凭据。
	StatusSuspended = "suspended"
	// StatusRevoked is terminal. A revoked key is never reactivated — the
	// answer to needing it again is a new key, because the old one may be in
	// somebody else's hands and that is why it was revoked.
	//
	// StatusRevoked 是终态。被吊销的 key 永不重新启用——再次需要它的答案是签发一个
	// 新 key，因为旧的那个可能已在他人手中，而这正是它被吊销的原因。
	StatusRevoked = "revoked"
)

// Roles a user may hold within one tenant.
//
// 一个用户在某个租户内可以持有的角色。
const (
	// RoleOwner may do everything, including managing other users.
	//
	// RoleOwner 可以做任何事，包括管理其他用户。
	RoleOwner = "owner"
	// RoleAdmin may manage API keys and read everything.
	//
	// RoleAdmin 可以管理 API Key 并读取一切。
	RoleAdmin = "admin"
	// RoleMember may read, and may manage only the keys it created.
	//
	// RoleMember 可以读取，且只能管理自己创建的 key。
	RoleMember = "member"
)

// PlatformScope is the sentinel value logic.Actor.TenantID and AuditLog.TenantID
// carry for a platform operator (STATUS.md's P01), rather than a real tenant
// id. It is safe to use as a sentinel because every real tenant id comes from
// NewID(PrefixTenant) and therefore always starts with "tnt_" — "platform"
// can never collide with one, so this needs no reserved column, no nullable
// TenantID, and no schema change to either of the two dual-engine tables it
// appears in.
//
// PlatformScope 是平台运维身份（STATUS.md 的 P01）在 logic.Actor.TenantID 与
// AuditLog.TenantID 里携带的哨兵值，而不是一个真实租户 id。用它作哨兵是安全的：
// 每个真实租户 id 都来自 NewID(PrefixTenant)，因此必定以 "tnt_" 开头——"platform"
// 永远不会与之相撞，所以它出现的那两张双引擎表都不需要为此保留列、不需要把
// TenantID 改成可空，也不需要任何 schema 变更。
const PlatformScope = "platform"

// RolePlatformOperator is the logic.Actor.Role a platform operator's session
// carries. It is deliberately not one of the tenant Role* constants above:
// platform operators are authorized separately from tenant roles (STATUS.md's
// P01), and giving their session the same Role vocabulary as a tenant admin
// would make the two easy to confuse in a permission check.
//
// RolePlatformOperator 是平台运维会话所携带的 logic.Actor.Role。它刻意不是上面
// 租户 Role* 常量中的一个：平台运维身份与租户角色分开授权（STATUS.md 的 P01），
// 若让两者的会话共用同一套 Role 词汇，权限检查时就容易把二者混淆。
const RolePlatformOperator = "platform_operator"

// Tenant is one isolation boundary. Every other row in this package belongs to
// exactly one tenant, and every query the API layer issues is scoped by it —
// that scoping is what tenancy is, and it is enforced in the store layer
// rather than left to each handler to remember.
//
// Tenant 是一个隔离边界。本包中其他每一行都恰好属于一个租户，API 层发出的每一次查询
// 都以它限定范围——这个限定就是多租户本身，且它由 store 层强制执行，而不是留给每个
// handler 自己记得。
type Tenant struct {
	ID     string `gorm:"primaryKey;size:40"`
	Name   string `gorm:"size:128;not null"`
	Status string `gorm:"size:16;not null;index"`
	// The three limit columns are the tenant's quota, stored here rather than
	// in a table of their own: every tenant has exactly one set, and a
	// one-to-one table would add a join to the one query that sits on the
	// inference request path.
	//
	// Zero means unlimited, which is what every existing row gets when this
	// column is added. A deployment upgrading into this feature must not
	// suddenly start rejecting the traffic it accepted yesterday.
	//
	// 这三个限制列是租户的配额，存在这里而不是单独一张表：每个租户恰好有一组，而
	// 一对一的表会给那条位于推理请求路径上的查询平添一次 join。
	//
	// 零表示不限制，这也是本列加上时所有既有行得到的值。一个升级到本功能的部署，
	// 绝不能突然开始拒绝它昨天还接受的流量。
	RequestsPerMinute    int    `gorm:"not null;default:0"`
	TokensPerMinute      int    `gorm:"not null;default:0"`
	MaxConcurrent        int    `gorm:"not null;default:0"`
	ClaudePromptCacheTTL string `gorm:"size:2;not null;default:5m"`
	CreatedAt            time.Time
	UpdatedAt            time.Time
}

// PromptCacheTTL returns the persisted Claude setting, including the default
// for tenant values constructed without a storage default.
// PromptCacheTTL 返回已存储的 Claude 缓存时长，对缺少存储默认值的租户对象也提供默认值。
func (t Tenant) PromptCacheTTL() string {
	if t.ClaudePromptCacheTTL == pricing.PromptCacheTTL1h {
		return pricing.PromptCacheTTL1h
	}
	return pricing.PromptCacheTTL5m
}

// Limits renders the tenant's quota in the form the Gateway enforces. It is a
// method rather than an embedded struct so the columns stay flat: a schema is
// read by people writing SQL during an incident, and gorm's embedded prefixes
// are one more thing they would have to know.
//
// Limits 把租户的配额渲染成 Gateway 所执行的那个形式。它是一个方法而不是内嵌结构体，
// 好让这些列保持扁平：schema 会被故障处置中写 SQL 的人直接阅读，而 gorm 的内嵌前缀
// 是他们又要多知道的一件事。
func (t Tenant) Limits() quota.Limits {
	return quota.Limits{
		RequestsPerMinute: t.RequestsPerMinute,
		TokensPerMinute:   t.TokensPerMinute,
		MaxConcurrent:     t.MaxConcurrent,
	}
}

// TableName pins the table name to the README's 数据模型 listing, rather than
// letting gorm's pluralizer decide it. The schema is a documented contract;
// it must not change because a library changed its inflection rules.
//
// TableName 把表名钉死在 README「数据模型」所列的名字上，而不是交给 gorm 的复数化
// 规则去决定。schema 是有文档的契约；它不能因为某个库改了词形变化规则而改变。
func (Tenant) TableName() string { return "tenants" }

// User is a person who signs in to the Console. Its PasswordHash is the one
// place in this system where a slow hash is the right answer: unlike an API
// key, a password is chosen by a person and therefore lives in a dictionary
// somebody already has.
//
// User 是一个登录 Console 的人。它的 PasswordHash 是本系统中唯一适合使用慢哈希的
// 地方：与 API Key 不同，密码是人自己选的，因此它一定活在某人已经拥有的字典里。
type User struct {
	ID       string `gorm:"primaryKey;size:40"`
	TenantID string `gorm:"size:40;not null;index"`
	// Email is unique across the whole deployment, not per tenant: it is the
	// sign-in identifier, and an identifier that needs a tenant alongside it
	// to be unique is one a person cannot type into a login form.
	//
	// Email 在整个部署内唯一，而不是每租户内唯一：它是登录标识，而一个必须再带上
	// 租户才能唯一的标识，是人无法填进登录表单的。
	Email string `gorm:"size:255;not null;uniqueIndex"`
	// PasswordHash is a bcrypt digest. The plaintext never reaches this
	// struct: the logic layer hashes before constructing one.
	//
	// PasswordHash 是 bcrypt 摘要。明文从不进入这个结构体：logic 层在构造它之前就
	// 已完成哈希。
	PasswordHash string `gorm:"size:120;not null"`
	Name         string `gorm:"size:128"`
	Role         string `gorm:"size:16;not null"`
	Status       string `gorm:"size:16;not null;index"`
	// SignupIP is the address a self-service sign-up came from. It is empty
	// for a user created any other way, and for rows older than the column.
	//
	// SignupIP 是自助注册的来源地址。以其他方式创建的用户，以及早于该列的行，均为空。
	SignupIP    string `gorm:"size:64;not null"`
	LastLoginAt *time.Time
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// TableName pins the table name. See Tenant.TableName.
//
// TableName 钉死表名，理由见 Tenant.TableName。
func (User) TableName() string { return "users" }

// PlatformOperator is a person who signs in to manage the fleet — node
// approval, disable and maintenance (STATUS.md's P01) — rather than a
// tenant. It is a separate table from User, not a User with an empty
// TenantID: User.TenantID is `not null` precisely because every tenant user
// belongs to exactly one tenant, and a platform operator belongs to none.
// Sharing one table would mean weakening that constraint for every row to
// accommodate a kind of account that is a small minority of them.
//
// Its Email is unique across this table only, not against users.Email: a
// platform operator and a tenant user are different login surfaces
// (different endpoints, different session scope — see PlatformScope), so
// the same person holding both is not the identity collision an email
// uniqueness constraint exists to prevent.
//
// PlatformOperator 是登录以管理机群的人——节点审批、禁用与维护
// （STATUS.md 的 P01）——而不是某个租户的人。它是与 User 分开的一张表，而不是
// 一个 TenantID 留空的 User：User.TenantID 是 `not null`，正是因为每个租户用户
// 都恰好属于一个租户，而平台运维不属于任何租户。共用一张表，就意味着要为了
// 容纳这一小部分账户，削弱对每一行都成立的这条约束。
//
// 它的 Email 只在本表内唯一，不与 users.Email 比对：平台运维与租户用户是两个
// 不同的登录入口（不同端点、不同会话范围——见 PlatformScope），因此同一个人
// 同时持有两者，并不是 email 唯一性约束想要防止的那种身份冲突。
type PlatformOperator struct {
	ID           string `gorm:"primaryKey;size:40"`
	Email        string `gorm:"size:255;not null;uniqueIndex"`
	PasswordHash string `gorm:"size:120;not null"`
	Name         string `gorm:"size:128"`
	Status       string `gorm:"size:16;not null;index"`
	LastLoginAt  *time.Time
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// TableName pins the table name. See Tenant.TableName.
//
// TableName 钉死表名，理由见 Tenant.TableName。
func (PlatformOperator) TableName() string { return "platform_operators" }

// APIKey is one credential a caller presents to the Gateway. The plaintext
// exists only in the response to the call that created it; what lives here is
// the hash it is looked up by and the display form a listing may show.
//
// APIKey 是调用方向 Gateway 出示的一个凭据。明文只存在于创建它那次调用的响应里；
// 留在这里的是用于检索它的哈希，以及列表可以展示的那个显示形式。
type APIKey struct {
	ID       string `gorm:"primaryKey;size:40"`
	TenantID string `gorm:"size:40;not null;index"`
	// CreatedBy is the user who minted the key. It survives that user's
	// deletion, because an audit trail that loses its actor when the actor
	// leaves is not an audit trail.
	//
	// CreatedBy 是铸造该 key 的用户。它在该用户被删除后依然保留，因为一条会随行为人
	// 离开而丢失行为人的审计线索，不算审计线索。
	CreatedBy string `gorm:"size:40;not null"`
	Name      string `gorm:"size:128;not null"`
	// Hash is the SHA-256 of the plaintext, and the column every verification
	// looks up by. It is unique: two rows with one hash would mean one key
	// authenticating as two tenants.
	//
	// Hash 是明文的 SHA-256，也是每次校验据以检索的那一列。它是唯一的：两行共用一个
	// 哈希，意味着一个 key 能以两个租户的身份通过认证。
	Hash string `gorm:"size:64;not null;uniqueIndex"`
	// Display is the non-secret identifier, safe to show and to log.
	//
	// Display 是非机密标识，可安全展示与记录日志。
	Display string `gorm:"size:32;not null"`
	Status  string `gorm:"size:16;not null;index"`
	// ExpiresAt is optional. A key with no expiry is a key that will still be
	// valid the day it is finally found in an old repository, so the API
	// defaults to setting one.
	//
	// ExpiresAt 是可选的。没有过期时间的 key，在它最终被人从某个旧仓库里翻出来的
	// 那天依然有效，因此 API 默认会给它设置一个。
	ExpiresAt *time.Time `gorm:"index"`
	// LastUsedAt is sampled when the control plane verifies use of the key.
	//
	// LastUsedAt 是控制面校验密钥时采样记录的使用时间。
	LastUsedAt *time.Time
	RevokedAt  *time.Time
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// TableName pins the table name. See Tenant.TableName.
//
// TableName 钉死表名，理由见 Tenant.TableName。
func (APIKey) TableName() string { return "api_keys" }

// Usable reports whether this key may authenticate a request right now. It is
// the single definition of "valid", so the Gateway's cache, the admin listing
// and the verification path cannot drift into three different answers.
//
// Usable 报告该 key 此刻是否可以为一次请求提供认证。它是「有效」的唯一定义，因此
// Gateway 的缓存、管理端列表与校验路径不会漂移成三个不同的答案。
func (k APIKey) Usable(now time.Time) bool {
	if k.Status != StatusActive {
		return false
	}
	return k.ExpiresAt == nil || now.Before(*k.ExpiresAt)
}

// Audit action names. The set is closed and every write path uses one of
// these, so an audit query can be written against a known vocabulary instead
// of a guess at what past code happened to pass.
//
// 审计动作名。集合是封闭的，每条写路径都使用其中之一，这样审计查询就能针对一套已知
// 词汇来写，而不是去猜过去的代码碰巧传了什么。
const (
	ActionTenantCreate       = "tenant.create"
	ActionTenantSignup       = "tenant.signup"
	ActionUserCreate         = "user.create"
	ActionUserLogin          = "user.login"
	ActionUserUpdate         = "user.update"
	ActionUserPasswordChange = "user.password.change"
	ActionUserPasswordReset  = "user.password.reset"
	ActionUserRoleChange     = "user.role.change"
	ActionUserDisable        = "user.disable"
	ActionUserEnable         = "user.enable"
	ActionUserDelete         = "user.delete"
	ActionUserSessionsRevoke = "user.sessions.revoke"
	ActionSessionLogout      = "session.logout"
	ActionAPIKeyCreate       = "apikey.create"
	ActionAPIKeyRevoke       = "apikey.revoke"
	ActionAPIKeyDelete       = "apikey.delete"
	ActionTenantLimits       = "tenant.limits"
	ActionClaudePromptCache  = "tenant.claude_prompt_cache"

	// Platform actions (STATUS.md's P01) are recorded with TenantID set to
	// PlatformScope rather than a real tenant, since a node has no tenant.
	ActionPlatformOperatorCreate         = "platform_operator.create"
	ActionPlatformOperatorLogin          = "platform_operator.login"
	ActionPlatformOperatorPasswordChange = "platform_operator.password.change"
	ActionPlatformOperatorPasswordReset  = "platform_operator.password.reset"
	ActionPlatformOperatorDisable        = "platform_operator.disable"
	ActionPlatformOperatorEnable         = "platform_operator.enable"
	ActionPlatformOperatorSessionsRevoke = "platform_operator.sessions.revoke"
	ActionPlatformSessionLogout          = "platform_session.logout"
	ActionNodeApprove                    = "node.approve"
	ActionNodeDisable                    = "node.disable"
	ActionNodeEnable                     = "node.enable"
	ActionNodeMaintenanceEnter           = "node.maintenance.enter"
	ActionNodeMaintenanceExit            = "node.maintenance.exit"
	// ActionNodeDelete records an operator deleting a node from the fleet,
	// which revokes its identity at the Registry and hides it from the list.
	//
	// ActionNodeDelete 记录运维把节点从机群中删除，即在 Registry 吊销其身份并不再列出。
	ActionNodeDelete = "node.delete"
	// ActionNodeEnrollmentCreate records credential-free new-node bundle issuance.
	//
	// ActionNodeEnrollmentCreate 记录不含凭据的新节点接入包签发。
	ActionNodeEnrollmentCreate = "node.enrollment.create"
	// ActionModelPullTrigger records a forwarded model-pull trigger
	// (STATUS.md's P2 model distribution, the control plane forwarding
	// layer). Like the node-ops actions above it uses PlatformScope: a
	// node_id has no tenant.
	ActionModelPullTrigger = "node.model_pull.trigger"
	// ActionComfyUIManagedTrigger records a forwarded ComfyUI Managed
	// lifecycle action trigger (STATUS.md's P2 ComfyUI Managed Docker
	// deployment, the control plane forwarding layer). Like
	// ActionModelPullTrigger it uses PlatformScope.
	ActionComfyUIManagedTrigger = "node.comfyui_managed.trigger"
	// ActionComfyUIManagedCustomNodeInstall records a forwarded ComfyUI
	// Managed custom node install trigger (STATUS.md's P2 ComfyUI Managed
	// Docker deployment, subtask 4), the same shape and trust boundary as
	// ActionComfyUIManagedTrigger.
	//
	// ActionComfyUIManagedCustomNodeInstall 记录一次转发的 ComfyUI Managed
	// 自定义节点安装触发（STATUS.md 的 P2 ComfyUI Managed Docker 部署子任
	// 务四），与 ActionComfyUIManagedTrigger 同一形状与信任边界。
	ActionComfyUIManagedCustomNodeInstall = "node.comfyui_managed.custom_node_install"
	ActionAlertRuleCreate                 = "alert_rule.create"
	ActionAlertRuleUpdate                 = "alert_rule.update"
	ActionAlertRuleDelete                 = "alert_rule.delete"
	ActionAlertAcknowledge                = "alert.acknowledge"
	// ActionAPIDocCreate, ActionAPIDocUpdate, ActionAPIDocReset and
	// ActionAPIDocDelete record platform writes to the tenant-facing API
	// reference. Seed refreshes at startup have no actor and are not audited.
	//
	// ActionAPIDocCreate、ActionAPIDocUpdate、ActionAPIDocReset 与
	// ActionAPIDocDelete 记录平台对面向租户 API 参考文档的写入。启动时的种子刷新
	// 没有操作者，不记审计。
	ActionAPIDocCreate = "api_doc.create"
	ActionAPIDocUpdate = "api_doc.update"
	ActionAPIDocReset  = "api_doc.reset"
	ActionAPIDocDelete = "api_doc.delete"
	// ActionModelAccessUpdate records an operator replacing a
	// common/modelaccess list. Its TenantID is PlatformScope like the other
	// platform actions, and its target is the scope that changed: either
	// PlatformScope or the tenant id whose list was set.
	//
	// ActionModelAccessUpdate 记录一次运维替换 common/modelaccess 列表的操作。它的
	// TenantID 与其他平台动作一样是 PlatformScope，目标是发生变化的 scope：要么是
	// PlatformScope，要么是被设置列表的那个租户 id。
	ActionModelAccessUpdate = "model_access.update"
	// ActionNodeAccessUpdate records an operator replacing the tenants a node
	// is dedicated to (common/nodeaccess). Its TenantID is PlatformScope like
	// the other platform actions, and its target is the node id.
	//
	// ActionNodeAccessUpdate 记录一次运维替换某节点专属租户（common/nodeaccess）的
	// 操作。它的 TenantID 与其他平台动作一样是 PlatformScope，目标是节点 id。
	ActionNodeAccessUpdate = "node_access.update"
	// ActionNodeBillingUpdate records an operator making a platform node free
	// or charged again. Its target is the node id.
	//
	// ActionNodeBillingUpdate 记录运维把一台平台节点设为免费或恢复收费。目标是节点 id。
	ActionNodeBillingUpdate = "node_billing.update"
	// ActionTenantNodeCreate records a tenant creating an enrollment bundle
	// for a node of its own. The token is never recorded.
	//
	// ActionTenantNodeCreate 记录商户为自有节点生成接入包。令牌从不被记录。
	ActionTenantNodeCreate = "node.tenant.create"
	// ActionTenantNodeRevoke records a tenant deleting a node of its own,
	// which disables that identity at the Registry.
	//
	// ActionTenantNodeRevoke 记录商户删除一台自有节点，即在 Registry 停用该身份。
	ActionTenantNodeRevoke = "node.tenant.revoke"
	// ActionNodeProviderUpdate records creating or changing a provisioned
	// hosted provider on a node. The detail names the kind and endpoint
	// host only, never the key.
	//
	// ActionNodeProviderUpdate 记录在节点上新建或修改一个下发的托管供应商。详情只记种类与
	// 端点主机名，从不记 Key。
	ActionNodeProviderUpdate = "node.provider.update"
	// ActionNodeProviderDelete records removing a provisioned hosted
	// provider from a node.
	//
	// ActionNodeProviderDelete 记录从节点上移除一个下发的托管供应商。
	ActionNodeProviderDelete = "node.provider.delete"
	// ActionTenantStorageUpdate records a tenant saving its own object
	// storage. The detail names the kind, endpoint host, bucket and
	// retention only, never a credential.
	//
	// ActionTenantStorageUpdate 记录租户保存自己的对象存储。详情只记种类、端点主机名、
	// bucket 与保留天数，从不记凭据。
	ActionTenantStorageUpdate = "tenant.storage.update"
	// ActionTenantStorageDelete records a tenant removing its own object
	// storage.
	//
	// ActionTenantStorageDelete 记录租户移除自己的对象存储。
	ActionTenantStorageDelete = "tenant.storage.delete"
	// ActionArkCredentialUpdate records saving a Volcengine Ark key, a
	// tenant's own or the platform's. The detail names the host, the key's
	// last four characters and the number of models, never the key.
	//
	// ActionArkCredentialUpdate 记录保存火山方舟 Key（租户自己的或平台的）。详情只记主机名、
	// Key 末四位与模型数，从不记 Key。
	ActionArkCredentialUpdate = "ark.credential.update"
	// ActionArkCredentialDelete records removing a Volcengine Ark key.
	//
	// ActionArkCredentialDelete 记录删除火山方舟 Key。
	ActionArkCredentialDelete = "ark.credential.delete"
	// ActionEmailSettingsUpdate records saving the platform's email
	// settings. The detail names the provider, host and sender, never the
	// secret.
	//
	// ActionEmailSettingsUpdate 记录保存平台邮件设置。详情记录服务商、主机与发件人，从不记录密钥。
	ActionEmailSettingsUpdate = "email.settings.update"
	// ActionEmailSettingsDelete records removing the platform's email settings.
	//
	// ActionEmailSettingsDelete 记录删除平台邮件设置。
	ActionEmailSettingsDelete = "email.settings.delete"
	// ActionEmailTestSend records a test email; the detail names no recipient.
	//
	// ActionEmailTestSend 记录发送测试邮件；详情不记录收件人。
	ActionEmailTestSend = "email.test.send"
	// ActionArkTaskDelete records cancelling or deleting an Ark video task
	// from the task list. The target is the task id.
	//
	// ActionArkTaskDelete 记录在任务列表中取消或删除一个方舟视频任务。目标为任务 id。
	ActionArkTaskDelete = "ark.task.delete"
	// ActionInstallCodeCreate records issuing an Agent install credential
	// (a one-time code or a directly minted token) for a node. Neither the
	// code nor the token is ever recorded.
	//
	// ActionInstallCodeCreate 记录为节点签发 Agent 安装凭据（一次性兑换码或直接签出的
	// 令牌）。兑换码与令牌都从不被记录。
	ActionInstallCodeCreate = "node.install_code.create"
	// ActionInstallCodeRedeem records a one-time install code being redeemed,
	// which mints the node's Registry token.
	//
	// ActionInstallCodeRedeem 记录一次性安装兑换码被兑换，此时才为节点签出 Registry 令牌。
	ActionInstallCodeRedeem = "node.install_code.redeem"
	// Billing actions. Package and price writes are platform actions and use
	// PlatformScope; a tenant's mode change and balance adjustment are
	// recorded under PlatformScope too, with the tenant id as the target.
	// A checkout is the tenant's own action and is recorded under its tenant.
	//
	// 计费动作。充值包与单价的写入是平台动作，使用 PlatformScope；租户计费模式的切换
	// 与余额调整同样记在 PlatformScope 下，以租户 id 作为目标。结账是租户自己的动作，
	// 记在其租户之下。
	ActionBillingPackageCreate = "billing.package.create"
	ActionBillingPackageUpdate = "billing.package.update"
	ActionBillingPriceUpdate   = "billing.price.update"
	ActionBillingPriceDelete   = "billing.price.delete"
	ActionBillingTenantMode    = "billing.tenant.mode"
	ActionBillingTenantAdjust  = "billing.tenant.adjust"
	ActionBillingSettings      = "billing.settings.update"
	ActionBillingCheckout      = "billing.checkout.create"
	ActionBillingOrderDelete   = "billing.order.delete"
	ActionAccountSaleSave      = "billing.account.save"
	ActionAccountPurchase      = "billing.account.purchase"
	ActionAccountCheckout      = "billing.account.checkout"
	ActionPresaleSave          = "billing.presale.save"
	ActionPresaleCheckout      = "billing.presale.checkout"
	ActionPresaleAssign        = "billing.presale.assign"
	// Alipay (一人付) actions, recorded under the tenant: opening a purchase
	// entry, and a redemption whose credits were booked.
	//
	// 支付宝（一人付）动作，记在租户之下：创建购买入口，以及美元已入账的兑换。
	ActionAlipayPurchase = "billing.alipay.purchase"
	ActionAlipayRedeem   = "billing.alipay.redeem"
	// Refund actions. A tenant's request and cancellation are recorded under
	// its tenant; an operator's approval, rejection, direct refund and
	// marking a refund failed under PlatformScope. The target is the refund
	// request id.
	//
	// 退款动作。租户的申请与撤回记在其租户之下；运维的批准、驳回、直接退款与标记失败
	// 记在 PlatformScope 下。目标是退款申请 id。
	ActionBillingRefundRequest = "billing.refund.request"
	ActionBillingRefundCancel  = "billing.refund.cancel"
	ActionBillingRefundApprove = "billing.refund.approve"
	ActionBillingRefundReject  = "billing.refund.reject"
	ActionBillingRefundCreate  = "billing.refund.create"
	ActionBillingRefundFail    = "billing.refund.fail"
)

// AuditLog is one administrative action, recorded for the README's
// 所有管理操作写入审计日志. It is append-only: nothing in this service updates
// or deletes a row of this table, which is what makes it evidence rather than
// state.
//
// AuditLog 是一次管理操作的记录，对应 README 的「所有管理操作写入审计日志」。它是
// 只追加的：本服务不会更新或删除该表的任何一行，这正是它成为证据而非状态的原因。
type AuditLog struct {
	ID       string `gorm:"primaryKey;size:40"`
	TenantID string `gorm:"size:40;not null;index"`
	// ActorID is the user who performed the action, or empty for an action
	// performed by the system itself.
	//
	// ActorID 是执行该动作的用户；由系统自身执行的动作则为空。
	ActorID string `gorm:"size:40;index"`
	Action  string `gorm:"size:64;not null;index"`
	// Target names what was acted on — an id, never the object's contents.
	//
	// Target 指出被操作的对象——一个 id，绝不是该对象的内容。
	Target string `gorm:"size:64"`
	// Detail is a short human-readable summary. It must never carry a
	// credential, a prompt or a request body: this table is read by more
	// people than any other in the schema, and it is retained longer.
	//
	// Detail 是一段简短的、给人读的摘要。它绝不能携带凭据、prompt 或请求体：这张表
	// 比 schema 中任何一张都有更多人读，保留时间也更长。
	Detail string `gorm:"size:512"`
	// IP is the client address the action came from.
	//
	// IP 是该动作来源的客户端地址。
	IP        string    `gorm:"size:64"`
	CreatedAt time.Time `gorm:"primaryKey;not null;index"`
}

// TableName pins the table name. See Tenant.TableName.
//
// TableName 钉死表名，理由见 Tenant.TableName。
func (AuditLog) TableName() string { return "audit_logs" }

// ModelAccess is one stored common/modelaccess list. Scope is PlatformScope
// for the deployment-wide list, or a tenant id for that tenant's own list;
// the two never collide for the reason PlatformScope gives. A scope with no
// row is unrestricted at that level, so clearing a list deletes its row
// rather than storing an empty array — there is exactly one way to say "no
// restriction".
//
// ModelAccess 是一份已存储的 common/modelaccess 列表。Scope 为 PlatformScope 时是
// 全部署的列表，为租户 id 时是该租户自己的列表；两者不会相撞，理由见 PlatformScope。
// 没有行的 scope 在这一级不受限制，因此清空一份列表是删除它的行，而不是存一个空数组
// ——「不限制」只有一种写法。
type ModelAccess struct {
	Scope      string    `gorm:"primaryKey;size:64"`
	ModelsJSON string    `gorm:"column:models_json;not null"`
	UpdatedBy  string    `gorm:"size:40;not null"`
	UpdatedAt  time.Time `gorm:"not null"`
}

// TableName pins the table name, as Tenant.TableName does.
//
// TableName 钉死表名，与 Tenant.TableName 同理。
func (ModelAccess) TableName() string { return "model_access" }

// NodeAccess stores an explicit private/shared/dedicated/shared_except Agent policy.
// No row means private. Legacy dedicated rows retain their tenant assignments.
// NodeAccess 保存运维指定的 Agent 访问方式，没有行时默认不共享。
type NodeAccess struct {
	Mode        string    `gorm:"size:16;not null;default:dedicated"`
	NodeID      string    `gorm:"primaryKey;size:128"`
	TenantsJSON string    `gorm:"column:tenants_json;not null"`
	UpdatedBy   string    `gorm:"size:40;not null"`
	UpdatedAt   time.Time `gorm:"not null"`
}

// TableName pins the table name, as Tenant.TableName does.
//
// TableName 钉死表名，与 Tenant.TableName 同理。
func (NodeAccess) TableName() string { return "node_access" }

// NodeBilling marks a platform node free: usage it serves is priced as usual
// but not charged. No row means the node is charged.
//
// NodeBilling 把一台平台节点标记为免费：它服务的用量照常计价，但不扣费。没有行表示收费。
type NodeBilling struct {
	NodeID    string    `gorm:"primaryKey;size:128"`
	UpdatedBy string    `gorm:"size:40;not null"`
	UpdatedAt time.Time `gorm:"not null"`
}

// TableName pins the table name, as Tenant.TableName does.
//
// TableName 钉死表名，与 Tenant.TableName 同理。
func (NodeBilling) TableName() string { return "node_billing" }

// TenantNode is a node a tenant enrolled itself. Ownership is carried by the
// node_id (common/nodeaccess.OwnerOf), not by this row: the row exists to
// list, count and audit a tenant's nodes, so losing it can never open the
// node to anyone else. A deleted node keeps its row, with RevokedAt set, so
// creations stay countable against TenantNodesConf.MaxCreatesPerDay.
//
// TenantNode 是商户自己接入的节点。归属由 node_id 承载（common/nodeaccess.OwnerOf），
// 而不是这一行：这一行用于列出、计数与审计商户的节点，因此丢失它也绝不会把节点开放给
// 别人。已删除的节点保留其行并设置 RevokedAt，使生成次数仍能按
// TenantNodesConf.MaxCreatesPerDay 计数。
type TenantNode struct {
	NodeID    string    `gorm:"primaryKey;size:128"`
	TenantID  string    `gorm:"size:40;not null;index:idx_tenant_nodes_tenant_created,priority:1"`
	CreatedBy string    `gorm:"size:40;not null"`
	CreatedAt time.Time `gorm:"not null;index:idx_tenant_nodes_tenant_created,priority:2"`
	// EnrollBy is when the bundle's one-time token expires.
	//
	// EnrollBy 是接入包一次性令牌的过期时间。
	EnrollBy  time.Time `gorm:"not null"`
	RevokedAt *time.Time
	RevokedBy string `gorm:"size:40;not null"`
}

// TableName pins the table name, as Tenant.TableName does.
//
// TableName 钉死表名，与 Tenant.TableName 同理。
func (TenantNode) TableName() string { return "tenant_nodes" }

// AgentInstallCode is a one-time install code awaiting redemption. Only the
// SHA-256 of the normalized code is stored, never the code or any Registry
// token: the token is minted at redemption, so a database leak yields nothing
// that can enroll a node. TenantID is PlatformScope for operator codes.
//
// AgentInstallCode 是等待兑换的一次性安装兑换码。只保存规范化后兑换码的 SHA-256，不保存
// 兑换码本身，也不保存任何 Registry 令牌：令牌在兑换时才签出，因此数据库泄露得不到任何
// 可用于接入节点的东西。运维签发的码，TenantID 为 PlatformScope。
type AgentInstallCode struct {
	CodeHash     string    `gorm:"primaryKey;size:64"`
	NodeID       string    `gorm:"size:128;not null"`
	TenantID     string    `gorm:"size:40;not null"`
	RegistryAddr string    `gorm:"size:255;not null"`
	GatewayAddr  string    `gorm:"size:255;not null"`
	CreatedBy    string    `gorm:"size:40;not null"`
	CreatedAt    time.Time `gorm:"not null"`
	ExpiresAt    time.Time `gorm:"not null"`
	// RedeemedAt is set by the one conditional update that redeems the code.
	//
	// RedeemedAt 由兑换该码的那次条件更新写入。
	RedeemedAt *time.Time
}

// TableName pins the table name, as Tenant.TableName does.
//
// TableName 钉死表名，与 Tenant.TableName 同理。
func (AgentInstallCode) TableName() string { return "agent_install_codes" }

// NodeProvider is one hosted provider runtime provisioned on a node. Scope is
// the owning tenant for a tenant-owned node and PlatformScope otherwise. The
// key is stored only as KeyCiphertext, AES-256-GCM under the control plane's
// master key with the node and runtime ids as associated data; KeyLast4 is
// what listings show.
//
// NodeProvider 是下发到某个节点的一个托管供应商运行时。商户自有节点的 Scope 是所属商户，
// 其他节点为 PlatformScope。Key 只以 KeyCiphertext 保存：在控制面主密钥下做 AES-256-GCM
// 加密，节点与运行时 id 作为附加数据；列表显示的是 KeyLast4。
type NodeProvider struct {
	NodeID     string `gorm:"primaryKey;size:128"`
	RuntimeID  string `gorm:"primaryKey;size:64"`
	Scope      string `gorm:"size:32;not null"`
	Kind       string `gorm:"size:32;not null"`
	BaseURL    string `gorm:"size:2048;not null"`
	ModelsJSON string `gorm:"type:text;not null"`
	// KeyCiphertext is empty for a runtime without a key: a local CLI, or a
	// local inference server that needs none.
	// KeyCiphertext 对没有 Key 的运行时为空：本机 CLI，或不需要 Key 的本地推理服务。
	KeyCiphertext string `gorm:"type:text;not null"`
	KeyLast4      string `gorm:"size:8;not null"`
	// AccountDir is remoteprovider.Provider.AccountDir: a codex or claude
	// login directory on the node, empty for the Agent's own login.
	// AccountDir 即 remoteprovider.Provider.AccountDir：节点上 codex 或 claude 的登录
	// 目录，为空表示使用 Agent 自己的登录。
	AccountDir string    `gorm:"size:1024;not null;default:''"`
	UpdatedBy  string    `gorm:"size:40;not null"`
	CreatedAt  time.Time `gorm:"not null"`
	UpdatedAt  time.Time `gorm:"not null"`
}

// TableName pins the table name, as Tenant.TableName does.
//
// TableName 钉死表名，与 Tenant.TableName 同理。
func (NodeProvider) TableName() string { return "node_providers" }

// NodeProviderVersion is a node's provisioned list version. Every change to
// the node's providers increments it; it is never reset, so an Agent can
// refuse a replayed older bundle.
//
// NodeProviderVersion 是节点下发列表的版本。节点供应商的每次变化都使它加一；它从不重置，
// 因此 Agent 能拒绝重放的旧打包。
type NodeProviderVersion struct {
	NodeID    string    `gorm:"primaryKey;size:128"`
	Version   uint64    `gorm:"not null"`
	UpdatedAt time.Time `gorm:"not null"`
}

// TableName pins the table name, as Tenant.TableName does.
//
// TableName 钉死表名，与 Tenant.TableName 同理。
func (NodeProviderVersion) TableName() string { return "node_provider_versions" }

// TenantStorage is the object storage a tenant configured for its own files
// (job artifacts and Studio uploads and images). Endpoint is the S3 endpoint
// (empty for AWS) or the WebDAV URL; Prefix is the S3 key prefix or the WebDAV
// directory. The credentials are stored only as SecretCiphertext: a JSON
// object sealed with AES-256-GCM under the control plane's tenant storage
// master key, with the tenant id as associated data. SecretHint is the last
// four characters of an S3 access key id. Version increments on every save,
// so a Gateway can tell a cached copy is stale.
//
// TenantStorage 是租户为自己的文件（job 产物、Studio 上传与图片）配置的对象存储。Endpoint
// 是 S3 端点（AWS 时为空）或 WebDAV URL；Prefix 是 S3 key 前缀或 WebDAV 目录。凭据只以
// SecretCiphertext 保存：一个 JSON 对象，在控制面的租户存储主密钥下做 AES-256-GCM 加密，
// 租户 id 作为附加数据。SecretHint 是 S3 access key id 的末四位。Version 每次保存加一，
// Gateway 据此判断缓存是否过期。
//
// CreatedAt and UpdatedAt come from the service's clock, so GORM must not
// set them itself. / CreatedAt 与 UpdatedAt 取自服务的时钟，GORM 不得自行设置。
type TenantStorage struct {
	TenantID         string    `gorm:"primaryKey;size:40"`
	Kind             string    `gorm:"size:16;not null"`
	Endpoint         string    `gorm:"size:2048;not null"`
	Region           string    `gorm:"size:64;not null"`
	Bucket           string    `gorm:"size:255;not null"`
	Prefix           string    `gorm:"size:512;not null"`
	PathStyle        bool      `gorm:"not null"`
	Username         string    `gorm:"size:256;not null"`
	SecretCiphertext string    `gorm:"type:text;not null"`
	SecretHint       string    `gorm:"size:8;not null"`
	RetentionDays    int       `gorm:"not null"`
	Version          uint64    `gorm:"not null"`
	UpdatedBy        string    `gorm:"size:40;not null"`
	CreatedAt        time.Time `gorm:"not null;autoCreateTime:false"`
	UpdatedAt        time.Time `gorm:"not null;autoUpdateTime:false"`
}

// TableName pins the table name, as Tenant.TableName does.
//
// TableName 钉死表名，与 Tenant.TableName 同理。
func (TenantStorage) TableName() string { return "tenant_storage" }

// ArkCredential is a Volcengine Ark API key the Studio video node calls Ark
// with. Scope is a tenant id for the tenant's own key, or PlatformScope for
// the key the platform operator configured, which every tenant without its
// own uses. The key is stored only as KeyCiphertext, sealed with AES-256-GCM
// under the control plane's Ark master key with the scope as associated
// data; KeyLast4 is its last four characters. BaseURL is the API root, set
// only on the platform row (empty means Ark's Beijing endpoint). Models is a
// JSON array of model ids: on the platform row, the only models tenants may
// use with the platform key; on a tenant row, suggestions for its members.
// Version increments on every save.
//
// ArkCredential 是 Studio 视频节点调用火山方舟所用的 API Key。Scope 为租户 id 时是该租户
// 自己的 Key，为 PlatformScope 时是平台运维配置的 Key，没有自己 Key 的租户都用它。Key
// 只以 KeyCiphertext 保存：在控制面的方舟主密钥下做 AES-256-GCM 加密，scope 作为附加数据；
// KeyLast4 是它的末四位。BaseURL 是 API 根地址，只在平台那一行设置（为空表示方舟北京地址）。
// Models 是模型 id 的 JSON 数组：在平台那一行，是租户用平台 Key 时唯一可用的模型；在租户
// 那一行，是给成员的建议。Version 每次保存加一。
//
// CreatedAt and UpdatedAt come from the service's clock, so GORM must not
// set them itself. / CreatedAt 与 UpdatedAt 取自服务的时钟，GORM 不得自行设置。
type ArkCredential struct {
	Scope         string    `gorm:"primaryKey;size:40"`
	KeyCiphertext string    `gorm:"type:text;not null"`
	KeyLast4      string    `gorm:"size:8;not null"`
	BaseURL       string    `gorm:"size:2048;not null"`
	Models        string    `gorm:"type:text;not null"`
	Version       uint64    `gorm:"not null"`
	UpdatedBy     string    `gorm:"size:40;not null"`
	CreatedAt     time.Time `gorm:"not null;autoCreateTime:false"`
	UpdatedAt     time.Time `gorm:"not null;autoUpdateTime:false"`
}

// TableName pins the table name, as Tenant.TableName does.
//
// TableName 钉死表名，与 Tenant.TableName 同理。
func (ArkCredential) TableName() string { return "ark_credentials" }

// Tenant storage kinds. / 租户存储种类。
const (
	TenantStorageS3     = "s3"
	TenantStorageWebDAV = "webdav"
)
