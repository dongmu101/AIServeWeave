// Package store is the control plane's persistence boundary: four narrow
// interfaces the logic layer depends on, and the errors they agree to speak.
//
// The interfaces exist so the logic layer can be tested without a database.
// They are split by entity rather than gathered into one wide Store, because a
// handler that only revokes keys should not be handed something that can also
// delete tenants.
//
// Every method that reads or writes a tenant-owned row takes tenantID as its
// first argument, and every implementation applies it as a filter rather than
// as a check after the fact. That is what tenant isolation is here: not a
// rule handlers must remember, but a parameter they cannot omit.
//
// store 包是控制面的持久化边界：logic 层所依赖的四个窄接口，以及它们约定使用的错误。
//
// 这些接口的存在是为了让 logic 层无需数据库即可测试。它们按实体拆分而不是合并成一个
// 宽大的 Store，因为一个只负责吊销 key 的 handler，不应该拿到一个还能删除租户的东西。
//
// 每个读写租户所属行的方法都以 tenantID 作为第一个参数，且每个实现都把它作为过滤条件
// 使用，而不是事后再做一次检查。这就是这里的租户隔离：它不是 handler 必须记住的规则，
// 而是它们无法省略的参数。
package store

import (
	ip "AIServeWeave/common/imageproject"
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"time"

	"AIServeWeave/common/quota"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/model"
)

// ErrNotFound is returned for a row that does not exist, or that exists but
// belongs to another tenant. The two are deliberately indistinguishable: a
// caller who can tell "no such key" from "not your key" can enumerate the ids
// of every other tenant.
//
// ErrNotFound 用于不存在的行，也用于存在但属于其他租户的行。两者刻意无法区分：能够
// 分辨「没有这个 key」与「这不是你的 key」的调用方，可以据此枚举出其他每个租户的 id。
var ErrNotFound = errors.New("store: not found")

// ErrConflict is returned when a write would violate a uniqueness constraint —
// a duplicate email, or the astronomically unlikely duplicate key hash.
//
// ErrConflict 用于会违反唯一性约束的写入——重复的 email，或者概率低到近乎不可能的
// 重复 key 哈希。
var ErrConflict = errors.New("store: conflict")

// ErrInvalidCursor is returned for a cursor this package did not produce, or
// one that has been edited. It is separate from ErrNotFound because a caller
// can act on it — start over from the first page — whereas a missing row means
// something else entirely.
//
// ErrInvalidCursor 用于本包并未产生、或者被改动过的游标。它与 ErrNotFound 分开，因为
// 调用方可以据此行动——从第一页重新开始——而一行记录的缺失完全是另一回事。
var ErrInvalidCursor = errors.New("store: invalid cursor")

// ErrInsufficientGift is returned for a ledger entry that would take more gift
// credits than the tenant holds.
//
// ErrInsufficientGift 用于要扣除的赠送美元多于租户现有赠送美元的账目。
var ErrInsufficientGift = errors.New("store: insufficient gift credits")

// DefaultPageSize and MaxPageSize bound one list read.
//
// The cap is not a suggestion: these lists grow without limit — an audit trail
// most of all — and a request that could ask for all of it would let one
// caller pull an unbounded result set into this process's memory, and from
// there into the Console's. A caller that wants more pages for more.
//
// DefaultPageSize 与 MaxPageSize 限制单次列表读取。
//
// 这个上限不是建议：这些列表会无限增长——审计线索尤甚——而一个能索取全部的请求，会让
// 单个调用方把一个无界的结果集拉进本进程的内存，再从那里拉进 Console 的内存。想要更多
// 的调用方去翻页。
const (
	DefaultPageSize = 50
	MaxPageSize     = 200
)

// Page is one slice of a list, together with the cursor that continues it.
//
// NextCursor is empty when this page is the last one. It is deliberately not a
// total count: counting the whole table on every page is the query that gets
// slow first, and a total is stale by the time it is rendered anyway.
//
// Page 是一份列表中的一段，连同能够接着往下取的游标。
//
// 这一页是最后一页时 NextCursor 为空。它刻意不是总数：在每一页都统计整张表，是最先变慢
// 的那种查询，而且总数在渲染出来的时候本来就已经过期了。
type Page[T any] struct {
	Items      []T
	NextCursor string
}

// ListQuery bounds one list read and says where to continue from.
//
// ListQuery 限制一次列表读取的规模，并说明从哪里接着读。
type ListQuery struct {
	// Limit is how many rows the caller wants. Zero means DefaultPageSize,
	// and anything above MaxPageSize is clamped rather than refused: a
	// caller asking for too much gets a smaller page, not an error page.
	//
	// Limit 是调用方想要的行数。零表示 DefaultPageSize，超过 MaxPageSize 会被截断
	// 而不是被拒绝：索取过多的调用方得到的是一页更少的数据，而不是一页错误。
	Limit int
	// Cursor continues a previous page. Empty starts at the newest row.
	//
	// Cursor 从上一页继续。为空则从最新的一行开始。
	Cursor string
}

// Size returns the effective page size, clamped.
//
// Size 返回生效的分页大小，已做截断。
func (q ListQuery) Size() int {
	switch {
	case q.Limit <= 0:
		return DefaultPageSize
	case q.Limit > MaxPageSize:
		return MaxPageSize
	default:
		return q.Limit
	}
}

// UserFilter narrows a user list. An empty field does not filter.
//
// UserFilter 收窄用户列表。字段为空表示不筛选。
type UserFilter struct {
	Role string
	// Query matches an email or a name, case-insensitively, as a substring.
	//
	// Query 以不区分大小写的子串匹配 email 或姓名。
	Query string
}

// PlatformOperatorFilter narrows a platform-operator list.
//
// PlatformOperatorFilter 收窄平台运维账户列表。
type PlatformOperatorFilter struct {
	Status string
	Query  string
}

// APIKeyFilter narrows a key list. An empty field does not filter.
//
// APIKeyFilter 收窄 key 列表。字段为空表示不筛选。
type APIKeyFilter struct {
	Status string
	// Query matches a key's name or its display form. It never matches the
	// hash: a filter that did would be an oracle for confirming a guessed
	// credential.
	//
	// Query 匹配 key 的名称或其 display 形式。它绝不匹配哈希：会匹配哈希的筛选，
	// 等于给「猜一个凭据并求证」提供了一个预言机。
	Query string
}

// JobFilter narrows a job list. An empty field does not filter.
//
// JobFilter 收窄 job 列表。字段为空表示不筛选。
type JobFilter struct {
	State      string
	WorkflowID string
	// Since is inclusive and Until is exclusive, matching AuditFilter's
	// convention so consecutive windows tile without gaps or overlap.
	//
	// Since 含端点、Until 不含，与 AuditFilter 的约定一致，好让相邻的时间窗
	// 无缝拼接，既不重叠也不留空隙。
	Since time.Time
	Until time.Time
}

// JobStateUpdate is what UpdateJobState applies to one job, gated by
// ObservedSeq. See model.Job's doc comment for why the gate exists.
//
// JobStateUpdate 是 UpdateJobState 施加于一个 job 的内容，以 ObservedSeq 为放行
// 条件。这道条件为什么存在，见 model.Job 的文档注释。
type JobStateUpdate struct {
	State        string
	ErrorSummary string
	ObservedSeq  int64
	At           time.Time
}

// AuditFilter narrows an audit list. A zero time does not bound that end.
//
// AuditFilter 收窄审计列表。时间为零值表示该端不设边界。
type AuditFilter struct {
	Action  string
	ActorID string
	// Since is inclusive and Until is exclusive, so consecutive windows
	// tile without overlapping and without dropping a row between them.
	//
	// Since 含端点、Until 不含，因此相邻的时间窗可以无缝拼接：既不重叠，也不会在
	// 两者之间漏掉某一行。
	Since time.Time
	Until time.Time
}

// EncodeCursor builds the cursor for the row a page ended on.
//
// It is keyset rather than an offset: an offset shifts every time a row is
// inserted ahead of it, and these lists are written to while they are being
// read — an audit trail continuously. With an offset, paging through an audit
// list during activity skips rows and repeats others, silently.
//
// The value is not signed. It is not a capability: it names a position in a
// list the caller is already authorized to read, and every query it feeds is
// still scoped by tenant. Editing it can only move the reader within their own
// tenant's rows, which they could reach by paging anyway.
//
// EncodeCursor 为某一页结束处的那一行构造游标。
//
// 它是 keyset 而不是 offset：只要有新行插到前面，offset 就会整体错位，而这些列表正是
// 在被读取的同时被写入——审计线索更是持续不断。用 offset，在有活动的情况下翻阅审计列表
// 会跳过一些行、重复另一些行，而且悄无声息。
//
// 这个值没有签名。它不是一份凭能：它指出的是一个调用方本来就有权读取的列表中的位置，
// 而以它为输入的每个查询依然按租户限定范围。改动它，至多只能把读取者移到自己租户的
// 另一些行上，而那些行他本来翻页也能到达。
func EncodeCursor(at time.Time, id string) string {
	return base64.RawURLEncoding.EncodeToString(
		[]byte(at.UTC().Format(time.RFC3339Nano) + "|" + id),
	)
}

// DecodeCursor reads a cursor back. An empty cursor decodes to the zero
// position, which every implementation reads as "start at the newest row".
//
// DecodeCursor 读回一个游标。空游标解码为零位置，每个实现都把它读作「从最新的一行
// 开始」。
func DecodeCursor(cursor string) (time.Time, string, error) {
	if cursor == "" {
		return time.Time{}, "", nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return time.Time{}, "", ErrInvalidCursor
	}
	at, id, ok := strings.Cut(string(raw), "|")
	if !ok || id == "" {
		return time.Time{}, "", ErrInvalidCursor
	}
	parsed, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return time.Time{}, "", ErrInvalidCursor
	}
	return parsed, id, nil
}

// Tenants persists isolation boundaries.
//
// Tenants 持久化隔离边界。
type Tenants interface {
	CreateTenant(ctx context.Context, tenant *model.Tenant) error
	GetTenant(ctx context.Context, id string) (model.Tenant, error)
	// UpdateTenantLimits writes the tenant's quota. It takes the whole set
	// rather than one dimension: a partial update would need a way to say
	// "leave this one alone" that is distinct from "set it to unlimited",
	// and zero already means unlimited.
	//
	// UpdateTenantLimits 写入租户的配额。它接受整组而不是单个维度：部分更新需要一种
	// 区别于「设为不限制」的方式来表达「这个不动」，而零已经表示不限制了。
	UpdateTenantLimits(ctx context.Context, id string, limits quota.Limits) error
	// UpdateClaudePromptCacheTTL persists the tenant's cache setting.
	// UpdateClaudePromptCacheTTL 持久化租户的缓存设置。
	UpdateClaudePromptCacheTTL(ctx context.Context, tenantID, ttl string) error
	// ListTenants reads every tenant, newest first. It is the one list in this
	// package that is not scoped by tenant, because its only caller is a
	// platform operator choosing which tenant to act on.
	//
	// ListTenants 读取全部租户，最新的在前。它是本包中唯一不按租户限定范围的列表，
	// 因为它唯一的调用方是正在挑选要操作哪个租户的平台运维。
	ListTenants(ctx context.Context, query ListQuery, filter TenantFilter) (Page[model.Tenant], error)
}

// TenantFilter narrows a tenant list.
//
// TenantFilter 收窄租户列表。
type TenantFilter struct {
	IDs    []string // Optional exact selection for the operator picker.
	Status string
	// Query matches, case-insensitively, as a substring, a tenant id or name,
	// or the email or name of any user in the tenant, so an operator can find
	// a tenant from a person's sign-in email.
	//
	// Query 以不区分大小写的子串匹配租户 id、租户名称，或该租户下任一用户的邮箱或
	// 用户名，好让运维能从一个人的登录邮箱找到其租户。
	Query string
}

// ModelAccess persists common/modelaccess lists, one row per scope. It speaks
// rows rather than decoded lists so the encoding stays in one place — the
// logic layer — for both implementations.
//
// ModelAccess 持久化 common/modelaccess 列表，每个 scope 一行。它以行而不是解码后
// 的列表交换数据，使编码只在一处——logic 层——完成，两个实现都不必各写一遍。
type ModelAccess interface {
	// GetModelAccess reads the rows stored under scopes. A scope with no row
	// is simply absent from the result, which is how "unrestricted" reads.
	//
	// GetModelAccess 读取 scopes 下存储的行。没有行的 scope 在结果里直接缺席，
	// 「不限制」读出来就是这个样子。
	GetModelAccess(ctx context.Context, scopes ...string) ([]model.ModelAccess, error)
	// PutModelAccess inserts or replaces the row for row.Scope.
	//
	// PutModelAccess 插入或替换 row.Scope 对应的行。
	PutModelAccess(ctx context.Context, row *model.ModelAccess) error
	// DeleteModelAccess removes the row for scope. Deleting a scope with no
	// row is not an error: the result, "unrestricted", is what was asked for.
	//
	// DeleteModelAccess 删除 scope 对应的行。删除一个本来就没有行的 scope 不算错误：
	// 结果「不限制」正是调用方想要的。
	DeleteModelAccess(ctx context.Context, scope string) error
}

// NodeAccess persists common/nodeaccess bindings, one row per dedicated node.
// Like ModelAccess it speaks rows so the encoding stays in the logic layer.
//
// NodeAccess 持久化 common/nodeaccess 绑定，每台专属节点一行。与 ModelAccess 一样
// 以行交换数据，使编码留在 logic 层。
type NodeAccess interface {
	// ListNodeAccess reads every row, ordered by node id. The logic layer caps
	// the rows at nodeaccess.MaxDedicatedNodes, so the read is bounded.
	//
	// ListNodeAccess 按节点 id 顺序读取全部行。logic 层把行数限制在
	// nodeaccess.MaxDedicatedNodes 以内，因此这次读取是有界的。
	ListNodeAccess(ctx context.Context) ([]model.NodeAccess, error)
	// PutNodeAccess inserts a missing row. A non-nil replaceModes restricts
	// updates to the listed current modes. A protected row returns false, nil.
	PutNodeAccess(ctx context.Context, row *model.NodeAccess, replaceModes []string) (bool, error)
	// Deleting the explicit policy restores the default private mode.
	DeleteNodeAccess(ctx context.Context, nodeID string) error
}

// NodeBilling persists the platform nodes marked free, one row each.
//
// NodeBilling 持久化被标记为免费的平台节点，每台一行。
type NodeBilling interface {
	// ListNodeBilling reads every row, ordered by node id. The logic layer
	// caps the rows at nodeaccess.MaxDedicatedNodes.
	//
	// ListNodeBilling 按节点 id 顺序读取全部行。logic 层把行数限制在
	// nodeaccess.MaxDedicatedNodes 以内。
	ListNodeBilling(ctx context.Context) ([]model.NodeBilling, error)
	// PutNodeBilling inserts or replaces the row for row.NodeID.
	//
	// PutNodeBilling 插入或替换 row.NodeID 对应的行。
	PutNodeBilling(ctx context.Context, row *model.NodeBilling) error
	// DeleteNodeBilling removes the row for nodeID; no row is not an error.
	//
	// DeleteNodeBilling 删除 nodeID 对应的行；本来没有行不算错误。
	DeleteNodeBilling(ctx context.Context, nodeID string) error
}

// TenantNodes persists the nodes tenants enrolled themselves. Ownership is in
// each node_id; these rows list, count and audit them.
//
// TenantNodes 持久化商户自己接入的节点。归属在每个 node_id 里；这些行用于列出、计数与审计。
type TenantNodes interface {
	// CreateTenantNode inserts row. ErrConflict if its node id exists.
	//
	// CreateTenantNode 插入 row；其节点 id 已存在时返回 ErrConflict。
	CreateTenantNode(ctx context.Context, row *model.TenantNode) error
	// GetTenantNode reads the row for nodeID. ErrNotFound if there is none.
	//
	// GetTenantNode 读取 nodeID 对应的行；不存在时返回 ErrNotFound。
	GetTenantNode(ctx context.Context, nodeID string) (model.TenantNode, error)
	// ListTenantNodes reads at most limit of tenantID's rows not deleted,
	// newest first. Deleted rows are kept (CountTenantNodes needs them for
	// the daily cap) but never listed.
	//
	// ListTenantNodes 读取 tenantID 至多 limit 行未删除的行，最新的在前。已删除的行仍保留
	// （CountTenantNodes 需要它们计算每日上限），但不会被列出。
	ListTenantNodes(ctx context.Context, tenantID string, limit int) ([]model.TenantNode, error)
	// CountTenantNodes counts tenantID's rows not deleted, and its rows
	// created at or after since, deleted or not.
	//
	// CountTenantNodes 统计 tenantID 未删除的行数，以及在 since 及之后创建的行数（无论
	// 是否已删除）。
	CountTenantNodes(ctx context.Context, tenantID string, since time.Time) (active, created int64, err error)
	// RevokeTenantNode marks tenantID's undeleted row for nodeID deleted.
	// ErrNotFound when there is no such row, so one tenant cannot learn
	// whether another's node exists.
	//
	// RevokeTenantNode 把 tenantID 名下 nodeID 对应的未删除行标记为已删除。没有这样的
	// 行时返回 ErrNotFound，使一个商户无法得知另一商户的节点是否存在。
	RevokeTenantNode(ctx context.Context, tenantID, nodeID, by string, at time.Time) error
	// DeleteTenantNode removes the row for nodeID, undoing a creation whose
	// bundle could not be issued.
	//
	// DeleteTenantNode 删除 nodeID 对应的行，用于撤销一次未能签发接入包的生成。
	DeleteTenantNode(ctx context.Context, nodeID string) error
}

// NodeProviders persists the hosted providers provisioned on nodes and each
// node's list version.
//
// NodeProviders 持久化下发到各节点的托管供应商，以及每个节点的列表版本。
type NodeProviders interface {
	// ListNodeProviders reads nodeID's providers ordered by runtime id.
	//
	// ListNodeProviders 读取 nodeID 的供应商，按运行时 id 排序。
	ListNodeProviders(ctx context.Context, nodeID string) ([]model.NodeProvider, error)
	// PutNodeProvider inserts or replaces row and increments its node's
	// version in one transaction, returning the new version. CreatedAt is
	// kept from an existing row.
	//
	// PutNodeProvider 在一个事务中插入或替换 row 并把其节点版本加一，返回新版本。已有行的
	// CreatedAt 保持不变。
	PutNodeProvider(ctx context.Context, row *model.NodeProvider) (uint64, error)
	// DeleteNodeProvider removes one provider and increments the node's
	// version in one transaction. ErrNotFound when there is no such row.
	//
	// DeleteNodeProvider 在一个事务中删除一个供应商并把节点版本加一。没有这样的行时返回
	// ErrNotFound。
	DeleteNodeProvider(ctx context.Context, nodeID, runtimeID string, at time.Time) (uint64, error)
	// NodeProviderVersion reads nodeID's version, zero when it has none.
	//
	// NodeProviderVersion 读取 nodeID 的版本，没有时为零。
	NodeProviderVersion(ctx context.Context, nodeID string) (uint64, error)
	// ListNodeProviderVersions reads every node's version, for
	// reconciliation.
	//
	// ListNodeProviderVersions 读取所有节点的版本，用于对账。
	ListNodeProviderVersions(ctx context.Context) ([]model.NodeProviderVersion, error)
}

// ArkCredentials persists Volcengine Ark keys, at most one row per scope (a
// tenant id, or model.PlatformScope).
//
// ArkCredentials 持久化火山方舟 Key，每个 scope（租户 id 或 model.PlatformScope）至多一行。
type ArkCredentials interface {
	// GetArkCredential reads scope's row; ErrNotFound when it has none.
	//
	// GetArkCredential 读取 scope 的行；没有时返回 ErrNotFound。
	GetArkCredential(ctx context.Context, scope string) (model.ArkCredential, error)
	// PutArkCredential inserts or replaces row, keeping an existing row's
	// CreatedAt and setting row.Version to one more than the previous
	// version (1 for a new row).
	//
	// PutArkCredential 插入或替换 row：已有行的 CreatedAt 保持不变，row.Version 设为旧版本
	// 加一（新行为 1）。
	PutArkCredential(ctx context.Context, row *model.ArkCredential) error
	// DeleteArkCredential removes scope's row; ErrNotFound when it has none.
	//
	// DeleteArkCredential 删除 scope 的行；没有时返回 ErrNotFound。
	DeleteArkCredential(ctx context.Context, scope string) error
}

// EmailSettings persists the platform's single email settings row.
//
// EmailSettings 持久化平台唯一的一行邮件设置。
type EmailSettings interface {
	// GetEmailSettings reads the row; ErrNotFound when none was saved.
	//
	// GetEmailSettings 读取该行；从未保存过时返回 ErrNotFound。
	GetEmailSettings(ctx context.Context) (model.EmailSettings, error)
	// PutEmailSettings inserts or replaces the row, keeping an existing
	// row's CreatedAt.
	//
	// PutEmailSettings 插入或替换该行，已有行的 CreatedAt 保持不变。
	PutEmailSettings(ctx context.Context, row *model.EmailSettings) error
	// DeleteEmailSettings removes the row; ErrNotFound when there is none.
	//
	// DeleteEmailSettings 删除该行；没有时返回 ErrNotFound。
	DeleteEmailSettings(ctx context.Context) error
}

// MaxRetainedTenantStorage bounds one page of ListRetainedTenantStorage.
// MaxRetainedTenantStorage 限定 ListRetainedTenantStorage 的单页大小。
const MaxRetainedTenantStorage = 500

// TenantStorages persists each tenant's own object storage, at most one row
// per tenant.
//
// TenantStorages 持久化每个租户自己的对象存储，每个租户至多一行。
type TenantStorages interface {
	// GetTenantStorage reads tenantID's row; ErrNotFound when it has none.
	//
	// GetTenantStorage 读取 tenantID 的行；没有时返回 ErrNotFound。
	GetTenantStorage(ctx context.Context, tenantID string) (model.TenantStorage, error)
	// PutTenantStorage inserts or replaces row, keeping an existing row's
	// CreatedAt and setting row.Version to one more than the previous
	// version (1 for a new row).
	//
	// PutTenantStorage 插入或替换 row：已有行的 CreatedAt 保持不变，row.Version 设为旧版本
	// 加一（新行为 1）。
	PutTenantStorage(ctx context.Context, row *model.TenantStorage) error
	// DeleteTenantStorage removes tenantID's row; ErrNotFound when it has
	// none.
	//
	// DeleteTenantStorage 删除 tenantID 的行；没有时返回 ErrNotFound。
	DeleteTenantStorage(ctx context.Context, tenantID string) error
	// ListRetainedTenantStorage reads up to limit rows (capped at
	// MaxRetainedTenantStorage) whose RetentionDays is positive and whose
	// tenant id sorts after after, in tenant id order.
	//
	// ListRetainedTenantStorage 读取至多 limit 行（上限 MaxRetainedTenantStorage）：
	// RetentionDays 为正、租户 id 排在 after 之后，按租户 id 排序。
	ListRetainedTenantStorage(ctx context.Context, after string, limit int) ([]model.TenantStorage, error)
}

// MaxFilePage bounds one page of ListFiles.
// MaxFilePage 限定 ListFiles 的单页大小。
const MaxFilePage = 500

// FileFilter selects files for ListFiles. Before is required; an empty
// string field does not filter.
//
// FileFilter 为 ListFiles 选择文件。Before 必填；字符串字段为空表示不筛选。
type FileFilter struct {
	// Before keeps files registered strictly before it.
	// Before 只保留登记时间严格早于它的文件。
	Before   time.Time
	Storage  string
	TenantID string
	BizType  string
	Kind     string
	Status   string
	// Limit is clamped to (0, MaxFilePage]; zero means MaxFilePage.
	// Limit 被限制在 (0, MaxFilePage]；零表示 MaxFilePage。
	Limit int
}

// FileCompletion is what is known of a file once its bytes are written.
// FileCompletion 是文件字节写完后得知的信息。
type FileCompletion struct {
	SizeBytes   int64
	SHA256      string
	ContentType string
	UpdatedAt   time.Time
}

// Files persists the objects the platform wrote to object storage. The table
// is partitioned by CreatedAt, so an id is not unique on its own in the
// database: every method addresses all rows with the id.
//
// Files 持久化平台写进对象存储的对象。表按 CreatedAt 分区，id 在数据库中本身并不唯一：
// 每个方法都作用于该 id 的所有行。
type Files interface {
	// RegisterFile inserts f, or, when rows with f.ID exist, replaces their
	// fields except CreatedAt and sets f.CreatedAt to the one kept.
	//
	// RegisterFile 插入 f；该 id 已有行时替换除 CreatedAt 外的字段，并把 f.CreatedAt 设为
	// 保留下来的值。
	RegisterFile(ctx context.Context, f *model.File) error
	// CompleteFile records done on the rows with id and marks them ready;
	// ErrNotFound when there are none.
	//
	// CompleteFile 把 done 写进该 id 的行并标记为 ready；没有这样的行时返回 ErrNotFound。
	CompleteFile(ctx context.Context, id string, done FileCompletion) error
	// DeleteFile removes the rows with id. None is not an error.
	//
	// DeleteFile 删除该 id 的行。没有这样的行不算错误。
	DeleteFile(ctx context.Context, id string) error
	// ListFiles reads up to filter.Limit files matching filter, oldest first
	// (by CreatedAt, then id).
	//
	// ListFiles 读取至多 filter.Limit 个符合 filter 的文件，最旧的在前（按 CreatedAt、再按 id）。
	ListFiles(ctx context.Context, filter FileFilter) ([]model.File, error)
}

// AgentInstallCodes persists one-time Agent install codes by the hash of the
// code. The code itself is never stored.
//
// AgentInstallCodes 按兑换码的哈希持久化一次性 Agent 安装兑换码。兑换码本身从不保存。
type AgentInstallCodes interface {
	// CreateAgentInstallCode inserts row. ErrConflict if its hash exists.
	//
	// CreateAgentInstallCode 插入 row；其哈希已存在时返回 ErrConflict。
	CreateAgentInstallCode(ctx context.Context, row *model.AgentInstallCode) error
	// RedeemAgentInstallCode marks the code unredeemed and unexpired at now
	// as redeemed with one conditional update, so concurrent redemptions
	// succeed once. ErrNotFound when the hash is unknown, already redeemed or
	// expired, without telling which.
	//
	// RedeemAgentInstallCode 以一次条件更新，把 now 时刻未兑换且未过期的码标记为已兑换，
	// 使并发兑换只成功一次。哈希未知、已兑换或已过期时返回 ErrNotFound，且不区分原因。
	RedeemAgentInstallCode(ctx context.Context, codeHash string, now time.Time) (model.AgentInstallCode, error)
	// UnredeemAgentInstallCode clears the redemption of a code whose token
	// could not be minted, so the holder can retry until it expires.
	//
	// UnredeemAgentInstallCode 撤销一个未能签出令牌的码的兑换，使持有者可以在过期前重试。
	UnredeemAgentInstallCode(ctx context.Context, codeHash string) error
}

// Users persists the people who sign in to the Console.
//
// Users 持久化登录 Console 的人。
type Users interface {
	CreateUser(ctx context.Context, user *model.User) error
	// GetUser reads one user by id, scoped to its tenant.
	//
	// GetUser 按 id 读取一个用户，并限定在其租户范围内。
	GetUser(ctx context.Context, tenantID, id string) (model.User, error)
	// GetUserByEmail is the sign-in lookup, and the one read in this package
	// that is not scoped by tenant: at sign-in time nobody has said which
	// tenant they belong to yet, which is exactly what this call determines.
	//
	// GetUserByEmail 是登录时的查询，也是本包中唯一不按租户限定范围的读取：登录时
	// 还没有人说明自己属于哪个租户，而这正是这次调用要确定的事。
	GetUserByEmail(ctx context.Context, email string) (model.User, error)
	ListUsers(ctx context.Context, tenantID string, query ListQuery, filter UserFilter) (Page[model.User], error)
	// TenantContacts batches operator-only lookups. An empty query picks owners only.
	TenantContacts(ctx context.Context, tenantIDs []string, query string) (map[string]TenantContact, error)
	MarkUserLogin(ctx context.Context, id string, at time.Time) error
	UpdateUserPassword(ctx context.Context, tenantID, id, passwordHash string, audit model.AuditLog) (model.User, error)
	UpdateUserRole(ctx context.Context, tenantID, id, role string, at time.Time, audit model.AuditLog) (UserLifecycleResult, error)
	SetUserStatus(ctx context.Context, tenantID, id, status string, at time.Time, audit model.AuditLog) (UserLifecycleResult, error)
	// DeleteUser removes a scoped user and revokes their active API Keys in
	// one transaction. ErrConflict if it would leave no active owner.
	//
	// DeleteUser 在一个事务中删除限定范围的用户并吊销其有效 API Key；会导致没有
	// 有效 owner 时返回 ErrConflict。
	DeleteUser(ctx context.Context, tenantID, id string, at time.Time, audit model.AuditLog) error
}

// TenantContact exposes only the two user fields needed by the operator.
type TenantContact struct {
	Name, Email string
}

// PickTenantContacts takes owners and matching members ordered oldest first.
// Prefer a user matching the search, then an active user. With no search this
// preserves billing's oldest active owner (oldest owner if none is active).
func PickTenantContacts(users []model.User, query string) map[string]TenantContact {
	out := make(map[string]TenantContact)
	ranks := make(map[string]int)
	query = strings.ToLower(query)
	for _, user := range users {
		rank := 1
		if query != "" && (strings.Contains(strings.ToLower(user.Email), query) || strings.Contains(strings.ToLower(user.Name), query)) {
			rank += 2
		} else if user.Role != model.RoleOwner {
			continue
		}
		if user.Status == model.StatusActive {
			rank++
		}
		if rank > ranks[user.TenantID] {
			out[user.TenantID] = TenantContact{Name: user.Name, Email: user.Email}
			ranks[user.TenantID] = rank
		}
	}
	return out
}

// UserLifecycleResult reports the stored user and whether a state mutation
// actually changed it.
//
// UserLifecycleResult 报告已存储用户，以及状态变更是否确实改变了它。
type UserLifecycleResult struct {
	User    model.User
	Changed bool
}

// APIKeyUseInterval is the minimum interval between persisted use samples for a key.
const APIKeyUseInterval = time.Minute

// APIKeys persists the credentials callers present to the Gateway.
//
// APIKeys 持久化调用方向 Gateway 出示的凭据。
type APIKeys interface {
	CreateAPIKey(ctx context.Context, key *model.APIKey) error
	// GetAPIKeyByHash is the Gateway's verification lookup. It is not scoped
	// by tenant because the hash is what determines the tenant — that is the
	// whole point of the call.
	//
	// GetAPIKeyByHash 是 Gateway 的校验查询。它不按租户限定范围，因为哈希本身就是
	// 用来确定租户的——这正是这次调用的全部意义。
	GetAPIKeyByHash(ctx context.Context, hash string) (model.APIKey, error)
	// GetAPIKey reads one key by id, scoped to its tenant. It exists so a
	// revocation can find its target with a lookup rather than by walking
	// the tenant's list — which stopped being possible the moment that list
	// became a page.
	//
	// GetAPIKey 按 id 读取一个 key，并限定在其租户范围内。它的存在是为了让一次吊销
	// 能通过查询找到目标，而不是遍历该租户的列表——自从那个列表变成一页之后，遍历
	// 就已经不可行了。
	GetAPIKey(ctx context.Context, tenantID, id string) (model.APIKey, error)
	ListAPIKeys(ctx context.Context, tenantID string, query ListQuery, filter APIKeyFilter) (Page[model.APIKey], error)
	RevokeAPIKey(ctx context.Context, tenantID, id string, at time.Time) error
	// DeleteAPIKey removes one key row of any status, scoped to its tenant, and
	// reports ErrNotFound when no such row exists. Removing a still-active key
	// is also a revocation as far as the Gateway is concerned, so the
	// implementation must enqueue the same revocation generation RevokeAPIKey
	// does, in the same transaction.
	//
	// DeleteAPIKey 删除一个任意状态的 key 行，并限定在其租户范围内；不存在这样的行时
	// 报 ErrNotFound。对 Gateway 而言，删除一个仍处于 active 的 key 同样等于吊销，因此
	// 实现必须在同一事务里递增 RevokeAPIKey 所递增的那个吊销 generation。
	DeleteAPIKey(ctx context.Context, tenantID, id string) error
	// MarkAPIKeyUsed records a use if the key exists and the timestamp is at
	// least APIKeyUseInterval newer than the previous sample, if any.
	//
	// MarkAPIKeyUsed 在 key 存在且距上次记录至少 APIKeyUseInterval 时记录使用时间。
	MarkAPIKeyUsed(ctx context.Context, id string, at time.Time) error
}

// PlatformOperators persists the people who sign in to manage the fleet
// (STATUS.md's P01), separately from Users: see model.PlatformOperator's
// doc comment for why the two are not one table.
//
// PlatformOperators 持久化登录以管理机群的人（STATUS.md 的 P01），与 Users
// 分开：为什么两者不是一张表，见 model.PlatformOperator 的文档注释。
type PlatformOperators interface {
	CreatePlatformOperator(ctx context.Context, operator *model.PlatformOperator) error
	CreatePlatformOperatorWithAudit(ctx context.Context, operator *model.PlatformOperator, audit model.AuditLog) error
	// GetPlatformOperatorByEmail is the platform sign-in lookup, mirroring
	// Users.GetUserByEmail.
	//
	// GetPlatformOperatorByEmail 是平台运维的登录查询，与 Users.GetUserByEmail 对应。
	GetPlatformOperatorByEmail(ctx context.Context, email string) (model.PlatformOperator, error)
	GetPlatformOperator(ctx context.Context, id string) (model.PlatformOperator, error)
	ListPlatformOperators(ctx context.Context, query ListQuery, filter PlatformOperatorFilter) (Page[model.PlatformOperator], error)
	MarkPlatformOperatorLogin(ctx context.Context, id string, at time.Time) error
	UpdatePlatformOperatorPassword(ctx context.Context, id, passwordHash string, audit model.AuditLog) (model.PlatformOperator, error)
	SetPlatformOperatorStatus(ctx context.Context, id, status string, at time.Time, audit model.AuditLog) (PlatformOperatorLifecycleResult, error)
}

// PlatformOperatorLifecycleResult reports whether a stored status changed.
//
// PlatformOperatorLifecycleResult 报告已存储状态是否发生变化。
type PlatformOperatorLifecycleResult struct {
	Operator model.PlatformOperator
	Changed  bool
}

// Audit appends administrative actions. It has no update and no delete, which
// is the interface stating the table's append-only rule in a form no
// implementation can quietly break.
//
// Audit 追加管理操作记录。它没有更新也没有删除，这是接口以一种任何实现都无法悄悄
// 违反的形式，陈述了该表只追加的规则。
type Audit interface {
	AppendAudit(ctx context.Context, entry *model.AuditLog) error
	ListAudit(ctx context.Context, tenantID string, query ListQuery, filter AuditFilter) (Page[model.AuditLog], error)
}

// AuditRetention ages out audit records past their retention window. It is
// kept apart from Audit so the interface logic and handlers take still has no
// delete: only the retention sweeper is wired to this one.
//
// AuditRetention 清理超出保留期的审计记录。它与 Audit 分开，使 logic 与 handler 取用
// 的接口依然没有删除方法：只有保留期清理协程装配这一个接口。
type AuditRetention interface {
	// DeleteAuditLogsBefore ages out records older than before, with
	// DeleteRequestLogsBefore's "kept at least until before" contract.
	//
	// DeleteAuditLogsBefore 清理早于 before 的记录，契约与 DeleteRequestLogsBefore
	// 相同：「至少保留到 before」。
	DeleteAuditLogsBefore(ctx context.Context, before time.Time) (RetentionResult, error)
}

// RetentionResult reports one retention pass over a time-partitioned table:
// whole partitions dropped (their rows are not counted, since counting would
// scan them) and rows deleted one by one (stray rows outside the dropped
// partitions, or every expired row when partition DDL is not possible).
//
// RetentionResult 报告对一张按时间分区的表执行的一次保留期清理：整段删除的分区数（不
// 统计其中的行数，计数本身就要扫描），以及逐行删除的行数（不在被删分区里的零散行，或在
// 无法执行分区 DDL 时的全部过期行）。
type RetentionResult struct {
	PartitionsDropped int64
	RowsDeleted       int64
}

// PartitionMaintenanceResult reports one partition maintenance pass. Skipped
// means another session held the lock and this pass did nothing.
//
// PartitionMaintenanceResult 报告一次分区维护。Skipped 表示锁被另一个会话持有，本轮
// 什么也没做。
type PartitionMaintenanceResult struct {
	Skipped bool
	Created int
}

// PartitionMaintenance keeps the time-partitioned tables' future partitions
// created ahead of the clock.
//
// PartitionMaintenance 让按时间分区的表始终预先建好未来的分区。
type PartitionMaintenance interface {
	MaintainPartitions(ctx context.Context, now time.Time) (PartitionMaintenanceResult, error)
}

// Jobs persists the control plane's record of a workflow run, per the
// ControlPlane README's 「Job 持久化契约」 and STATUS.md's J01/J03. It is a
// side channel to a Gateway's own in-memory job table, not a replacement for
// it: CreateJob and UpdateJobState must never become something the inference
// request path waits on, which is why neither takes a context deadline this
// package chooses — that discipline belongs to whatever calls this interface
// over the network (STATUS.md's J04), not to the interface itself.
//
// Jobs 持久化控制面对一次工作流运行的记录，对应 ControlPlane README「Job 持久化
// 契约」与 STATUS.md 的 J01/J03。它是 Gateway 自己内存 job 表的一条旁路，不是
// 替代：CreateJob 与 UpdateJobState 绝不能变成推理请求路径要等待的东西，这正是
// 本接口不由自己选择 context 截止时间的原因——那份纪律属于经由网络调用这个接口的
// 那一方（STATUS.md 的 J04），不属于接口本身。
type Jobs interface {
	// CreateJob inserts one job. A duplicate ID — the same run reported
	// twice, which the persistence contract's "提交结果未知" window makes
	// possible — returns ErrConflict rather than overwriting the existing
	// row; the caller treats that as the idempotent success it is, not as a
	// failure.
	//
	// CreateJob 插入一个 job。重复的 ID——同一次运行被报告了两次，持久化契约的
	// 「提交结果未知」窗口正会造成这种情况——返回 ErrConflict 而不是覆盖已有的
	// 行；调用方将其当作它本来就是的那种幂等成功处理，而不是失败。
	CreateJob(ctx context.Context, job *model.Job) error
	// GetJob reads one job by id, scoped to its tenant.
	//
	// GetJob 按 id 读取一个 job，并限定在其租户范围内。
	GetJob(ctx context.Context, tenantID, id string) (model.Job, error)
	// ListJobs reads one tenant's jobs, newest first.
	//
	// ListJobs 读取某个租户的 job，最新的在前。
	ListJobs(ctx context.Context, tenantID string, query ListQuery, filter JobFilter) (Page[model.Job], error)
	// UpdateJobState applies update to one job if update.ObservedSeq is
	// strictly greater than the job's stored value and the job is not
	// already terminal, and reports whether it did. Neither condition
	// failing is an error: a stale or duplicate update, or one that arrives
	// after the run has already reached a terminal state, is expected
	// traffic from a background syncer or a replayed event, and applied=false
	// is how the caller learns nothing needed to change. ErrNotFound is
	// reserved for a job that genuinely does not exist, or does not belong
	// to tenantID — the two cases store.ErrNotFound already keeps
	// indistinguishable elsewhere in this package.
	//
	// UpdateJobState 在 update.ObservedSeq 严格大于该 job 已存储的值、且该 job
	// 尚未处于终态时，将 update 应用于它，并报告是否确实应用了。两个条件中任一
	// 不成立都不是错误：一次陈旧或重复的更新，或者一次运行早已到达终态之后才
	// 抵达的更新，是来自后台同步器或一次被重放事件的预期流量，applied=false
	// 就是调用方据以得知「无需改变任何东西」的方式。ErrNotFound 保留给一个确实
	// 不存在、或不属于 tenantID 的 job——这两种情形本包别处的 store.ErrNotFound
	// 本就刻意保持不可区分。
	UpdateJobState(ctx context.Context, tenantID, id string, update JobStateUpdate) (applied bool, err error)
	// ListActiveJobsForRoute returns up to MaxActiveJobsForRoute non-terminal
	// jobs bound to (nodeID, runtimeID), across every tenant — the one read
	// in this package that is not scoped by tenant, for the same reason
	// GetAPIKeyByHash is not: a Gateway replica recovering after a restart
	// (STATUS.md's J06) knows which nodes and runtimes are connected to it
	// right now, not which tenants submitted the work running on them, so
	// recovery must be able to ask "what do I owe this route binding"
	// without a tenant to scope by.
	//
	// ListActiveJobsForRoute 返回最多 MaxActiveJobsForRoute 个绑定到
	// (nodeID, runtimeID) 的非终态 job，跨越所有租户——本包中唯一一次不按租户
	// 限定范围的读取，理由与 GetAPIKeyByHash 相同：一个重启后正在恢复的
	// Gateway 副本（STATUS.md 的 J06）知道此刻连接到自己的是哪些节点与
	// runtime，却不知道是哪些租户把工作提交到了它们身上，因此恢复必须能够
	// 在没有租户可供限定范围的情况下，发问「我欠这个路由绑定什么」。
	ListActiveJobsForRoute(ctx context.Context, nodeID, runtimeID string) ([]model.Job, error)
}

// MaxActiveJobsForRoute bounds ListActiveJobsForRoute. It is not a page —
// there is no cursor, and a route with more truly-concurrent non-terminal
// runs than this needs a capacity conversation, not a bigger constant here.
// Recovery for whatever does not fit is not lost forever: the same
// (nodeID, runtimeID) is asked about again on the recovering replica's next
// sweep, and a run past the cap simply waits a bit longer to be noticed.
//
// MaxActiveJobsForRoute 限制 ListActiveJobsForRoute。它不是一页——没有游标，
// 一个非终态并发运行数真的超过这个数字的路由，需要的是一次容量方面的讨论，
// 而不是把这里的常量调大。装不下的那部分恢复并非永久丢失：同一个
// (nodeID, runtimeID) 会在正在恢复的副本下一轮扫描时被再次问起，只是超出
// 上限的那次运行会晚一点才被注意到。
const MaxActiveJobsForRoute = 500

// JobArtifacts persists what a run produced, keyed by the public artifact id
// a Gateway replica minted. See model.JobArtifact's doc comment for why the
// backend's own locator is stored here but never the identifier a caller
// sees.
//
// JobArtifacts 持久化一次运行产出的内容，以 Gateway 副本铸造的公开产物 id 为键。
// 后端自己的定位信息为何存在这里、却从不是调用方看到的标识符，见 model.JobArtifact
// 的文档注释。
type JobArtifacts interface {
	// CreateJobArtifact inserts one artifact record. Like CreateJob, a
	// duplicate ID is ErrConflict, treated by the caller as an idempotent
	// success — re-listing a job's artifacts after a retry must not create
	// a second row for the same output.
	//
	// CreateJobArtifact 插入一个产物记录。与 CreateJob 一样，重复的 ID 是
	// ErrConflict，调用方将其当作幂等成功处理——重试后重新列举一个 job 的产物，
	// 不得为同一份输出创建第二行。
	CreateJobArtifact(ctx context.Context, artifact *model.JobArtifact) error
	// ListJobArtifacts reads one job's artifacts, scoped to its tenant.
	//
	// ListJobArtifacts 读取一个 job 的产物，并限定在其租户范围内。
	ListJobArtifacts(ctx context.Context, tenantID, jobID string) ([]model.JobArtifact, error)
	// GetJobArtifact reads one artifact by its bare public id, with no tenant
	// scope — like DeleteJobArtifact, but for a read. It exists for a Gateway
	// replica recovering a download it has no local record of (STATUS.md's
	// Gateway 故障切换收尾): the request carries only the artifact id, with
	// no job id to scope ListJobArtifacts by, so the caller must fetch the
	// row first and compare its own TenantID against what it asserted.
	//
	// GetJobArtifact 按裸 id 读取一个产物，不限定租户——像 DeleteJobArtifact，
	// 但用于读取。它为一个正在恢复一次本地毫无记录的下载的 Gateway 副本而存在
	// （STATUS.md 的「Gateway 故障切换收尾」）：请求只携带产物 id，没有 job id
	// 可供 ListJobArtifacts 限定范围，因此调用方必须先取回这一行，再自行比对
	// 它的 TenantID 与自己断言的是否一致。
	GetJobArtifact(ctx context.Context, id string) (model.JobArtifact, error)
	// ListJobArtifactsBefore returns up to MaxExpiredJobArtifacts artifacts
	// of artifactType created before cutoff, across every tenant — the
	// second read in this package with no tenant to scope by, for the same
	// reason ListActiveJobsForRoute has none: a cleanup sweep (STATUS.md's
	// P04) reaps artifacts by age and type, a retention policy Gateway
	// decides, not something scoped by who produced them. Only rows without
	// a FileID are returned: the others are deleted along with their file.
	//
	// ListJobArtifactsBefore 返回最多 MaxExpiredJobArtifacts 个、类型为
	// artifactType 且创建于 cutoff 之前的产物，跨越所有租户——本包中第二次
	// 不按租户限定范围的读取，理由与 ListActiveJobsForRoute 相同：一次清理
	// 扫描（STATUS.md 的 P04）按年龄与类型回收产物，那是 Gateway 决定的保留
	// 策略，不是按谁产出了它来限定范围的东西。只返回 FileID 为空的行：其余的行随文件
	// 一起删除。
	ListJobArtifactsBefore(ctx context.Context, artifactType string, cutoff time.Time) ([]model.JobArtifact, error)
	// DeleteJobArtifact removes one artifact record. Deleting an id that
	// does not exist is not an error: the cleanup sweep that calls this only
	// ever wants "this row is gone", and a row an earlier, interrupted sweep
	// already deleted already guarantees that.
	//
	// DeleteJobArtifact 移除一个产物记录。删除一个不存在的 id 不算错误：
	// 调用它的清理扫描想要的始终只是「这一行不在了」，而一次更早、被中断的
	// 扫描如果已经删过它，这件事本就已经成立。
	DeleteJobArtifact(ctx context.Context, id string) error
	// SumArtifactStorageBytes totals size_bytes across every artifact whose
	// bytes actually reached object storage (storage_key non-empty),
	// regardless of tenant or type — the read behind MetricArtifactStorageBytes
	// (STATUS.md's A06). An artifact never copied to storage (no
	// -artifact-storage configured, or copy skipped for another reason)
	// contributes nothing, matching what an operator watching the gauge
	// actually wants to know: how many bytes this deployment's object
	// storage is holding, not how many bytes every produced image happened
	// to be.
	//
	// SumArtifactStorageBytes 对每个字节确已抵达对象存储（storage_key 非空）
	// 的产物累加 size_bytes，不分租户或类型——这是 MetricArtifactStorageBytes
	// 背后的读取（STATUS.md 的 A06）。一个从未被复制进存储的产物（未配置
	// -artifact-storage，或因其他原因跳过复制）不计入其中，这与一个盯着这个
	// 量表的运维真正想知道的事情一致：这个部署的对象存储里躺着多少字节，
	// 而不是每一张产出的图本身有多大。
	SumArtifactStorageBytes(ctx context.Context) (int64, error)
}

// MaxExpiredJobArtifacts bounds ListJobArtifactsBefore, the same way
// MaxActiveJobsForRoute bounds ListActiveJobsForRoute: it is not a page —
// there is no cursor — and it exists so one cleanup sweep tick does bounded
// work. Artifacts past the cap are not lost: the next tick reaps them, aged
// further still.
//
// MaxExpiredJobArtifacts 限制 ListJobArtifactsBefore，与 MaxActiveJobsForRoute
// 限制 ListActiveJobsForRoute 的方式相同：它不是一页——没有游标——存在的意义
// 是让一次清理扫描的一轮做有界的工作。超出上限的产物并未丢失：下一轮扫描会
// 回收它们，届时它们只是又老了一些。
const MaxExpiredJobArtifacts = 200

// ResponseTurns persists one turn of a Responses API conversation a Gateway
// replica asked this service to remember, per STATUS.md's P2 "Responses
// 持久会话". See model.ResponseTurn's doc comment for why Messages is opaque
// JSON this package never inspects, and why PreviousResponseID is a plain
// column rather than a foreign key.
//
// ResponseTurns 持久化一个 Gateway 副本请求本服务代为记住的 Responses API
// 会话中的一轮，对应 STATUS.md 的 P2「Responses 持久会话」。为什么 Messages
// 是本包从不检视的不透明 JSON、为什么 PreviousResponseID 是普通列而非外键，
// 见 model.ResponseTurn 的文档注释。
type ResponseTurns interface {
	// CreateResponseTurn inserts one turn. A duplicate ID returns
	// ErrConflict rather than overwriting the existing row — the same
	// idempotent-retry shape CreateJob already gives a Gateway replica
	// unsure whether an earlier call landed.
	//
	// CreateResponseTurn 插入一轮。重复的 ID 返回 ErrConflict 而不是覆盖已有
	// 的行——与 CreateJob 已经给出的形状相同，供一个不确定此前调用是否成功
	// 的 Gateway 副本幂等重试。
	CreateResponseTurn(ctx context.Context, turn *model.ResponseTurn) error
	// GetResponseTurn reads one turn by id, scoped to its tenant.
	//
	// GetResponseTurn 按 id 读取一轮，并限定在其租户范围内。
	GetResponseTurn(ctx context.Context, tenantID, id string) (model.ResponseTurn, error)
	// DeleteResponseTurnsBefore ages out turns older than before, for the
	// retention sweeper, with DeleteRequestLogsBefore's "kept at least until
	// before" contract. A reaped turn reads back as unknown.
	//
	// DeleteResponseTurnsBefore 清理早于 before 的轮次，供保留期清理协程使用，契约与
	// DeleteRequestLogsBefore 相同：「至少保留到 before」。被回收的轮次读取时等同未知。
	DeleteResponseTurnsBefore(ctx context.Context, before time.Time) (RetentionResult, error)
}

// RequestLogFilter narrows a RequestLogs listing. An empty TenantID means
// every tenant — the operator cross-tenant search path (STATUS.md's P09/C28)
// — while every tenant-scoped caller sets it to the caller's own tenant.
//
// RequestLogFilter 收窄一次 RequestLogs 列举。TenantID 为空表示不限租户——对应
// STATUS.md P09/C28 的运维跨租户检索路径——而每个按租户限定的调用方都会把它
// 设为调用方自己的租户。
type RequestLogFilter struct {
	TenantID  string
	RequestID string
	Model     string
	Outcome   string
	Since     time.Time
	Until     time.Time
}

// RequestLogs persists the control plane's record of one authenticated
// OpenAI front-door request, per STATUS.md's P09/C28 and the design doc's
// request-search contract. Unlike Jobs, a row here is a one-shot append: no
// update method exists because a request's outcome is already final by the
// time the Gateway reports it.
//
// RequestLogs 持久化控制面对一次已通过鉴权的 OpenAI 前门请求的记录，对应
// STATUS.md 的 P09/C28 与设计文档的请求检索契约。与 Jobs 不同，这里的一行是
// 一次性追加：不存在更新方法，因为 Gateway 上报时这次请求的结果已经是终态。
type RequestLogs interface {
	// CreateRequestLogs inserts a batch of records, silently skipping any
	// whose id already exists — the batch push's own idempotency, since the
	// Gateway may report the same record more than once across retries of
	// an ambiguous earlier push.
	//
	// CreateRequestLogs 插入一批记录，静默跳过任何 id 已存在的记录——这就是
	// 批量推送自身的幂等性，因为 Gateway 可能会在一次结果不明的早先推送之后
	// 重复上报同一条记录。
	CreateRequestLogs(ctx context.Context, records []model.RequestLog) error
	// ListRequestLogs reads one page, newest first.
	//
	// ListRequestLogs 读取一页，最新的在前。
	ListRequestLogs(ctx context.Context, query ListQuery, filter RequestLogFilter) (Page[model.RequestLog], error)
	// DeleteRequestLogsBefore ages out rows older than before, for the
	// retention sweeper. Rows at or after before are always kept; a
	// partitioned implementation may also keep the older rows that share a
	// partition with before, dropping only whole partitions ("kept at least
	// until before").
	//
	// DeleteRequestLogsBefore 清理早于 before 的记录，供保留期清理协程使用。不早于
	// before 的行一定保留；分区实现还可能保留与 before 同处一个分区的较早行，只整段
	// 删除分区（「至少保留到 before」）。
	DeleteRequestLogsBefore(ctx context.Context, before time.Time) (RetentionResult, error)
}

// UsageRecordFilter narrows a SummarizeUsage call. An empty TenantID means
// every tenant — the operator cross-tenant view (STATUS.md's P2 usage
// ledger) — while the tenant self-service view always sets it to the
// caller's own tenant, the same shape RequestLogFilter already has.
//
// UsageRecordFilter 收窄一次 SummarizeUsage 调用。TenantID 为空表示不限
// 租户——对应 STATUS.md P2 用量账本的运维跨租户视角——而租户自助视角总是
// 把它设为调用方自己的租户，与 RequestLogFilter 相同的形状。
type UsageRecordFilter struct {
	TenantID string
	Since    time.Time
	Until    time.Time
	// ByKey adds user_id and key_id to the grouping, giving one row per
	// (tenant, user, key, model).
	//
	// ByKey 把 user_id 与 key_id 加入分组，得到每个 (tenant, user, key, model) 一行。
	ByKey bool
}

// UsageSummary is one (tenant, model) group's totals over the queried
// window — the settlement query's own unit of output (STATUS.md's P2 "结算
// 规则"): usage_records rows are immutable, one-shot ledger entries, and
// settlement is this aggregation read over them, not a separately stored
// derived table. RequestCount is included because a settlement process
// reconciling against an external invoice needs the request count as often
// as it needs the token sums.
//
// UsageSummary 是查询窗口内一个 (tenant, model) 分组的汇总——结算查询自身
// 的输出单元（STATUS.md 的 P2「结算规则」）：usage_records 的行是不可变的、
// 一次性追加的账本条目，结算就是对它们的这次聚合读取，而不是另外存储的一张
// 派生表。包含 RequestCount，是因为一个对着外部账单核对的结算流程，对请求
// 计数的需要不亚于对 token 汇总的需要。
type UsageSummary struct {
	TenantID string
	// UserID and KeyID are set only when the filter groups ByKey.
	//
	// UserID 与 KeyID 只在 filter 按 ByKey 分组时填写。
	UserID           string
	KeyID            string
	Model            string
	PromptTokens     int64
	CompletionTokens int64
	TotalTokens      int64
	RequestCount     int64
	LastUsedAt       time.Time // Latest ledger entry when grouped by key.
	// CacheReadTokens and CacheWriteTokens are the prompt-cache parts of
	// PromptTokens; CostMicro is the cost charging decided for the group's
	// records (zero for records written with billing off or before pricing).
	//
	// CacheReadTokens 与 CacheWriteTokens 是 PromptTokens 中提示缓存的部分；CostMicro
	// 是扣费为该分组记录算出的费用（计费关闭时或计价出现之前写入的记录为零）。
	CacheSamples        int64
	SystemChanges       int64
	ToolChanges         int64
	HistoryChanges      int64
	ColdPrefixes        int64
	SavingsRequests     int64
	CacheSavingsMicro   int64
	CacheMissCostMicro  int64
	UpstreamCostMicro   int64
	MatchedRevenueMicro int64
	CostedRequests      int64
	CacheReadTokens     int64
	CacheWriteTokens    int64
	CostMicro           int64
}

// UsageRecordListFilter narrows a ListUsageRecords call. TenantID is
// required on the tenant endpoint and optional for the operator; an empty
// field does not filter. Since is inclusive and Until exclusive.
//
// UsageRecordListFilter 收窄一次 ListUsageRecords 调用。TenantID 在租户端点上必填，
// 对运维可选；字段为空表示不筛选。Since 含、Until 不含。
type UsageRecordListFilter struct {
	TenantID string
	Model    string
	KeyID    string
	Since    time.Time
	Until    time.Time
}

// UsageRecords persists the control plane's durable per-tenant/model token
// usage ledger, per STATUS.md's P2 usage ledger. Like RequestLogs, a row
// here is a one-shot append: no update method exists because a request's
// usage is already final by the time the Gateway reports it.
//
// UsageRecords 持久化控制面按租户/模型的持久化 token 用量账本，对应
// STATUS.md 的 P2 用量账本。与 RequestLogs 相同，这里的一行是一次性追加：
// 不存在更新方法，因为 Gateway 上报时这次请求的用量已经是终态。
type UsageRecords interface {
	// CreateUsageRecords inserts a batch of records, silently skipping any
	// whose id already exists — the batch push's own idempotency and this
	// table's stated dedup rule, mirroring CreateRequestLogs.
	//
	// CreateUsageRecords 插入一批记录，静默跳过任何 id 已存在的记录——这就是
	// 批量推送自身的幂等性，也是这张表所声明的去重规则，与 CreateRequestLogs
	// 相同。
	CreateUsageRecords(ctx context.Context, records []model.UsageRecord) error
	// SummarizeUsage aggregates usage_records into one row per (tenant,
	// model) group within filter's window — the settlement query.
	//
	// SummarizeUsage 把 usage_records 聚合成 filter 窗口内每个 (tenant,
	// model) 分组一行——即结算查询。
	SummarizeUsage(ctx context.Context, filter UsageRecordFilter) ([]UsageSummary, error)
	// ListUsageRecords lists records newest first, (created_at, id)
	// descending, one page at a time.
	//
	// ListUsageRecords 按最新优先（(created_at, id) 降序）逐页列出记录。
	ListUsageRecords(ctx context.Context, query ListQuery, filter UsageRecordListFilter) (Page[model.UsageRecord], error)
	// CountUsageRecordsBySource counts the records created at or after since
	// whose price source is source, across tenants.
	//
	// CountUsageRecordsBySource 跨租户统计 since 及之后创建、价格来源为 source 的记录数。
	CountUsageRecordsBySource(ctx context.Context, source string, since time.Time) (int64, error)
	// DeleteUsageRecordsBefore ages out rows older than before, for the
	// retention sweeper, with DeleteRequestLogsBefore's "kept at least until
	// before" contract.
	//
	// DeleteUsageRecordsBefore 清理早于 before 的记录，供保留期清理协程使用，契约与
	// DeleteRequestLogsBefore 相同：「至少保留到 before」。
	DeleteUsageRecordsBefore(ctx context.Context, before time.Time) (RetentionResult, error)
}

// AlertRuleFilter narrows a ListAlertRules call. An empty Enabled means no
// filter on that field.
//
// AlertRuleFilter 收窄一次 ListAlertRules 调用。Enabled 为 nil 表示不按该
// 字段过滤。
type AlertRuleFilter struct {
	Enabled *bool
}

// AlertInstanceFilter narrows a ListAlertInstances call.
//
// AlertInstanceFilter 收窄一次 ListAlertInstances 调用。
type AlertInstanceFilter struct {
	Status string
	RuleID string
	Since  time.Time
	Until  time.Time
}

// Alerting persists alert rules and their fired instances (STATUS.md's
// P09/C29). Platform-wide, not tenant-scoped, matching the metrics it
// evaluates.
//
// Alerting 持久化告警规则及其触发实例（STATUS.md 的 P09/C29）。平台级，不
// 分租户，与它所评估的指标一致。
type Alerting interface {
	CreateAlertRule(ctx context.Context, rule *model.AlertRule) error
	GetAlertRule(ctx context.Context, id string) (model.AlertRule, error)
	ListAlertRules(ctx context.Context, query ListQuery, filter AlertRuleFilter) (Page[model.AlertRule], error)
	// ListEnabledAlertRules returns every enabled rule, unpaginated — this
	// table is operator-authored configuration, not request volume, and
	// the evaluation loop needs the whole set on every tick.
	//
	// ListEnabledAlertRules 返回全部已启用的规则，不分页——这张表是运维
	// 编写的配置，不是请求量级的数据，评估循环每一轮都需要完整集合。
	ListEnabledAlertRules(ctx context.Context) ([]model.AlertRule, error)
	// UpdateAlertRule replaces the named mutable fields of one rule.
	// ErrNotFound if no such rule exists.
	//
	// UpdateAlertRule 替换一条规则指定的可变字段。规则不存在时返回
	// ErrNotFound。
	UpdateAlertRule(ctx context.Context, id string, update AlertRuleUpdate) (model.AlertRule, error)
	DeleteAlertRule(ctx context.Context, id string) error

	CreateAlertInstance(ctx context.Context, instance *model.AlertInstance) error
	// GetOpenAlertInstance returns the most recent alert_instances row for
	// ruleID whose Status is firing or acknowledged, and whether one
	// exists. At most one such row can exist per rule at a time — the
	// evaluation loop enforces that invariant, this method just reads it.
	//
	// GetOpenAlertInstance 返回 ruleID 下最近一条状态为 firing 或
	// acknowledged 的实例行，以及它是否存在。同一时刻每条规则至多存在一行
	// 这样的记录——这个不变式由评估循环维护，本方法只负责读取。
	GetOpenAlertInstance(ctx context.Context, ruleID string) (model.AlertInstance, bool, error)
	TouchAlertInstance(ctx context.Context, id string, lastEvaluatedAt time.Time) error
	ResolveAlertInstance(ctx context.Context, id string, resolvedAt time.Time) error
	// AcknowledgeAlertInstance transitions a firing instance to
	// acknowledged. ErrConflict if the instance is already resolved — an
	// operator cannot acknowledge a closed alert.
	//
	// AcknowledgeAlertInstance 把一个 firing 的实例转为 acknowledged。实例
	// 已经是 resolved 时返回 ErrConflict——运维不能确认一个已经关闭的告警。
	AcknowledgeAlertInstance(ctx context.Context, id, actorID string, at time.Time) (model.AlertInstance, error)
	SetAlertInstanceNotifyResult(ctx context.Context, id, status string, attempts int) error
	ListAlertInstances(ctx context.Context, query ListQuery, filter AlertInstanceFilter) (Page[model.AlertInstance], error)
}

// AlertRuleUpdate is the set of AlertRule fields UpdateAlertRule may
// change — every mutable field, since this resource is small operator
// configuration where a full-replace PATCH is simpler than partial-field
// semantics.
//
// AlertRuleUpdate 是 UpdateAlertRule 可以修改的 AlertRule 字段集合——覆盖
// 每一个可变字段，因为这是一份小体量的运维配置，整体替换式的 PATCH 比
// 局部字段语义更简单。
type AlertRuleUpdate struct {
	Name               string
	Metric             string
	Operator           string
	Threshold          float64
	ConsecutiveBuckets int
	WebhookURL         string
	Enabled            bool
}

// APIDocs persists the tenant-facing API reference. Every operator write is a
// compare-and-set on Version committed in one transaction with its audit
// row; seed refreshes are idempotent single statements, safe for several
// replicas starting at once.
//
// APIDocs 持久化面向租户的 API 参考文档。每次运维写入都是对 Version 的 CAS，与其
// 审计行在同一事务内提交；种子刷新是幂等的单条语句，多个副本同时启动也安全。
type APIDocs interface {
	// ListAPIDocs reads every document without its ContentJSON, optionally
	// only published ones. The table is a small catalogue, not request
	// volume, so it is not paginated.
	//
	// ListAPIDocs 读取全部文档（不含 ContentJSON），可选只读已发布的。这张表是
	// 一份小型目录而非请求量级的数据，因此不分页。
	ListAPIDocs(ctx context.Context, publishedOnly bool) ([]model.APIDoc, error)
	// GetAPIDoc reads one document whole. / GetAPIDoc 完整读取一份文档。
	GetAPIDoc(ctx context.Context, slug string) (model.APIDoc, error)
	// CreateAPIDoc inserts doc; ErrConflict if the slug exists.
	// / CreateAPIDoc 插入 doc；slug 已存在时返回 ErrConflict。
	CreateAPIDoc(ctx context.Context, doc *model.APIDoc, audit *model.AuditLog) error
	// UpdateAPIDoc replaces every mutable column of doc.Slug if its Version
	// is still expected, setting Version to expected+1. ErrNotFound if the
	// slug is gone, ErrConflict if the version moved.
	//
	// UpdateAPIDoc 在 doc.Slug 的 Version 仍为 expected 时替换其全部可变列，并把
	// Version 置为 expected+1。slug 不存在返回 ErrNotFound，版本已变返回 ErrConflict。
	UpdateAPIDoc(ctx context.Context, doc *model.APIDoc, expected int64, audit *model.AuditLog) error
	// DeleteAPIDoc removes slug if its Version is still expected, with the
	// same error vocabulary as UpdateAPIDoc.
	//
	// DeleteAPIDoc 在 slug 的 Version 仍为 expected 时删除它，错误语义与
	// UpdateAPIDoc 相同。
	DeleteAPIDoc(ctx context.Context, slug string, expected int64, audit *model.AuditLog) error
	// SeedAPIDoc inserts doc if the slug is absent, or refreshes it if the
	// stored row is still seed-sourced with an older SeedRevision. It
	// reports whether a row changed. A refresh never touches status.
	//
	// SeedAPIDoc 在 slug 不存在时插入 doc；若已存储行仍来源于种子且 SeedRevision
	// 更旧，则刷新它。返回是否有行发生变化。它从不改动 status。
	SeedAPIDoc(ctx context.Context, doc *model.APIDoc) (bool, error)
}

// Store is every persistence capability the service has, for wiring at
// startup. Handlers and logic take the narrow interfaces above, never this.
//
// Store 是本服务全部的持久化能力，供启动时装配使用。handler 与 logic 取用上面那些
// 窄接口，绝不取用它。
type Store interface {
	AccountSales
	AccountPresales
	AlipayBilling
	Routes
	WorkflowTemplates
	Tenants
	ModelAccess
	NodeAccess
	NodeBilling
	TenantNodes
	NodeProviders
	TenantStorages
	ArkCredentials
	EmailSettings
	Files
	AgentInstallCodes
	Users
	PlatformOperators
	APIKeys
	Audit
	AuditRetention
	PartitionMaintenance
	Jobs
	JobArtifacts
	ResponseTurns
	StudioConversations
	StudioFlows
	ImageProject(context.Context, StudioOwner, ip.Command, time.Time) (ip.Result, error)
	StudioRetention
	CollabRooms
	MetricsHistory
	RequestLogs
	UsageRecords
	Alerting
	APIDocs
	Billing
	PricingConfig
	PriceCatalog
	UsageLedger
}

// CheckoutOrderFilter narrows a checkout-order list. An empty field does not
// filter.
//
// CheckoutOrderFilter 收窄结账订单列表。字段为空表示不筛选。
type CheckoutOrderFilter struct {
	TenantID string
	Status   string
	// ExcludeTenantDeleted hides orders removed from the tenant's history.
	// Internal recovery and operator reads leave this false.
	//
	// ExcludeTenantDeleted 隐藏已从租户历史删除的订单。内部恢复与运维读取保持 false。
	ExcludeTenantDeleted bool
	// Awaiting keeps only paid presale orders still waiting for an account,
	// as PresaleAwaiting decides.
	//
	// Awaiting 只保留按 PresaleAwaiting 判断仍在等待分配账号的已付款预售订单。
	Awaiting bool
	// Provider keeps only orders whose recorded provider column equals it;
	// it matches the stored value, so it finds the orders that record one.
	//
	// Provider 只保留记录的服务商列等于它的订单；它匹配存储的值，因此只找到记录了服务商的
	// 订单。
	Provider string
	// CreatedAfter and CreatedBefore, when set, keep orders created strictly
	// inside the window.
	//
	// CreatedAfter 与 CreatedBefore 设置时，只保留创建时间严格落在窗口内的订单。
	CreatedAfter  time.Time
	CreatedBefore time.Time
}

// CreditLedgerFilter narrows a ledger list. An empty field does not filter.
//
// CreditLedgerFilter 收窄账目列表。字段为空表示不筛选。
type CreditLedgerFilter struct {
	TenantID string
	Kind     string
}

// Billing event kinds ApplyBillingEvent understands. Any other provider event
// is acknowledged and ignored before it reaches the store.
// BillingEventDisputeWon covers every dispute that ends with the merchant
// keeping the money — won or cancelled — and returns what the opening took.
//
// ApplyBillingEvent 理解的计费事件类型。服务商的其他事件在到达 store 之前就已被确认
// 并忽略。BillingEventDisputeWon 涵盖所有以商户保住款项告终的争议（胜诉或撤销），
// 退回争议开启时扣回的美元。
const (
	BillingEventPaymentSucceeded = "payment_succeeded"
	BillingEventPaymentFailed    = "payment_failed"
	BillingEventRefundSucceeded  = "refund_succeeded"
	BillingEventRefundFailed     = "refund_failed"
	BillingEventDisputeOpened    = "dispute_opened"
	BillingEventDisputeWon       = "dispute_won"
)

// Outcomes ApplyBillingEvent reports. Every one of them is a final answer for
// the event: none is worth the provider redelivering it, so the webhook is
// acknowledged whichever one comes back. Only an error asks for a retry,
// ErrBillingEventEarly among them.
//
// ApplyBillingEvent 报告的处理结果。每一个都是该事件的最终答复：没有哪一个值得服务商
// 重新投递，因此无论返回哪个，webhook 都会被确认。只有错误才要求重试，
// ErrBillingEventEarly 也在其中。
const (
	BillingOutcomeApplied   = "applied"
	BillingOutcomeDuplicate = "duplicate"
	BillingOutcomeNoOrder   = "no_order"
	BillingOutcomeMismatch  = "mismatch"
	BillingOutcomeIgnored   = "ignored"
)

// ErrBillingEventEarly is returned by ApplyBillingEvent for a refund or
// dispute event that arrived before the event it follows — a refund or a
// dispute for a payment whose success is not recorded yet, or a won dispute
// whose opening is not. Nothing is written, the webhook id included, so the
// provider's redelivery applies it once its predecessor has landed.
//
// ErrBillingEventEarly 由 ApplyBillingEvent 在退款或争议事件早于其前置事件到达时返回：
// 付款成功尚未记录时到达的退款或争议，或争议开启尚未记录时到达的争议胜诉。什么都不会
// 写入（包括 webhook id），因此服务商重新投递时，只要前置事件已经落地，它就会被应用。
var ErrBillingEventEarly = errors.New("store: billing event arrived before the event it follows")

// BillingEvent is a verified provider event, already reduced to the fields
// the ledger acts on. OrderID and TenantID come from the metadata this
// service attached when it created the checkout; PaymentID binds refunds and
// disputes back to the order. AmountMinor and Currency are what the payment
// charged or the refund returned, tax included; IsPartial marks a partial
// refund.
//
// BillingEvent 是一个已验签的服务商事件，已被归约为账目要处理的字段。OrderID 与
// TenantID 来自本服务创建结账时附加的 metadata；PaymentID 把退款与争议关联回订单。
// AmountMinor 与 Currency 是付款实际收取或退款实际退回的金额（含税）；IsPartial 标记
// 部分退款。
type BillingEvent struct {
	WebhookID         string
	Type              string
	Kind              string
	OrderID           string
	TenantID          string
	PaymentID         string
	CheckoutSessionID string
	RefundID          string
	// RefundRequestID is the refund request a refund this service asked
	// for carries in its metadata; empty for a refund made elsewhere.
	//
	// RefundRequestID 是本服务发起的退款在 metadata 中携带的退款申请 id；在别处
	// 发起的退款为空。
	RefundRequestID string
	DisputeID       string
	AmountMinor     int64
	Currency        string
	IsPartial       bool
	// Provider is the payment provider the event came from; empty is Dodo.
	// A payment from one provider never settles another provider's order.
	//
	// Provider 是事件来自的支付服务商；为空即 Dodo。一个服务商的付款永远不会结算另一个
	// 服务商的订单。
	Provider string
}

// BillingEventResult is what applying one event did.
//
// BillingEventResult 是应用一个事件所产生的结果。
type BillingEventResult struct {
	Outcome  string
	TenantID string
	OrderID  string
	// BlockedChanged reports that the tenant's balance crossed between
	// usable and exhausted, so cached key verifications are now stale.
	//
	// BlockedChanged 报告租户余额在可用与耗尽之间发生了翻转，已缓存的 key 校验结果
	// 因此过期。
	BlockedChanged bool
	// AccessChanged reports that a paid order granted a monthly account, so
	// cached key verifications are now stale.
	//
	// AccessChanged 报告已付款订单开通了包月账号，已缓存的 key 校验结果因此过期。
	AccessChanged bool
}

// RefundRequestFilter narrows a refund-request list. An empty field does not
// filter.
//
// RefundRequestFilter 收窄退款申请列表。字段为空表示不筛选。
type RefundRequestFilter struct {
	TenantID string
	OrderID  string
	Status   string
}

// RefundPolicy is how much of an order a new or approved refund may return.
// NotBefore, when set, refuses orders created before it: the tenant's
// refund window. UnusedOnly caps the refund at the order's credits the
// tenant has not spent, judged against the current balance.
//
// RefundPolicy 规定一次新建或批准的退款最多能退回订单的多少。NotBefore 设置时，拒绝
// 在它之前创建的订单：即租户的退款期限。UnusedOnly 把退款限制在租户尚未花掉的订单美元
// 之内，依据当前余额判断。
type RefundPolicy struct {
	NotBefore  time.Time
	UnusedOnly bool
}

// Reasons a refund is refused, carried by RefundRefusedError.
//
// 退款被拒绝的原因，由 RefundRefusedError 携带。
const (
	// RefundRefusedOrderState: the order is not a paid order (pending,
	// failed, fully refunded or disputed).
	//
	// RefundRefusedOrderState：订单不是已付款状态（待付款、失败、已全额退款或争议中）。
	RefundRefusedOrderState = "order_not_refundable"
	// RefundRefusedWindow: the order is older than the refund window.
	//
	// RefundRefusedWindow：订单早于退款期限。
	RefundRefusedWindow = "refund_window_closed"
	// RefundRefusedInProgress: the order already has a pending or processing
	// refund.
	//
	// RefundRefusedInProgress：订单已有待审核或处理中的退款。
	RefundRefusedInProgress = "refund_in_progress"
	// RefundRefusedNothing: the policy leaves nothing to refund, e.g. every
	// credit of the order is spent.
	//
	// RefundRefusedNothing：按规则已无可退金额，例如订单美元已全部用完。
	RefundRefusedNothing = "nothing_refundable"
	// RefundRefusedAmount: the amount asked for exceeds what may be refunded.
	//
	// RefundRefusedAmount：所请求的金额超过可退金额。
	RefundRefusedAmount = "amount_exceeds_refundable"
	// RefundRefusedStatus: the request is not in a status the action
	// applies to.
	//
	// RefundRefusedStatus：申请所处的状态不适用该操作。
	RefundRefusedStatus = "refund_status_conflict"
)

// RefundRefusedError refuses a refund action for Reason, one of the
// RefundRefused constants. It matches ErrConflict under errors.Is.
//
// RefundRefusedError 以 Reason（RefundRefused 系列常量之一）拒绝一个退款操作。在
// errors.Is 下它与 ErrConflict 匹配。
type RefundRefusedError struct {
	Reason string
}

// Error implements error.
//
// Error 实现 error。
func (e *RefundRefusedError) Error() string { return "store: refund refused: " + e.Reason }

// Unwrap makes the refusal an ErrConflict.
//
// Unwrap 使该拒绝成为一个 ErrConflict。
func (e *RefundRefusedError) Unwrap() error { return ErrConflict }

// RefundTransition closes a refund request without a provider event: a
// tenant cancelling or an operator rejecting a pending one, or an operator
// marking a processing one failed, which returns its held credits. TenantID,
// when set, must own the request.
//
// RefundTransition 在没有服务商事件的情况下关闭一个退款申请：租户撤回或运维驳回一个
// 待审核的申请，或运维把一个处理中的申请标记为失败（退回其冻结的美元）。TenantID 设置
// 时必须是该申请的所属租户。
type RefundTransition struct {
	ID       string
	TenantID string
	To       string
	Actor    string
	Note     string
}

// Billing persists prepaid-credit billing. Every method that moves a balance
// does so in one transaction with the ledger entry recording it, and, when the
// balance crosses between usable and exhausted, with the durable cache
// invalidation that tells the Gateway — the reason these writes live here
// rather than being composed from smaller calls in the logic layer.
//
// Billing 持久化预充值美元计费。每个变动余额的方法，都在同一事务中写入记录该变动的
// 账目；余额在可用与耗尽之间翻转时，还在同一事务中写入通知 Gateway 的持久化缓存失效
// ——这正是这些写入放在这里、而不是由 logic 层用更小的调用拼出来的原因。
type Billing interface {
	// GetTenantBilling reads one tenant's billing row, or ErrNotFound when
	// the tenant has none (and is therefore exempt).
	//
	// GetTenantBilling 读取一个租户的计费行；该租户没有计费行（因而是 exempt）时返回
	// ErrNotFound。
	GetTenantBilling(ctx context.Context, tenantID string) (model.TenantBilling, error)
	// GetTenantBillings reads the billing rows of the given tenants, keyed by
	// tenant id; a tenant without a row is absent from the map.
	//
	// GetTenantBillings 读取给定租户的计费行，以租户 id 为键；没有计费行的租户不出现在
	// 映射中。
	GetTenantBillings(ctx context.Context, tenantIDs []string) (map[string]model.TenantBilling, error)
	// InitTenantBilling inserts a tenant's first billing row, and grant as its
	// opening ledger entry when grant is not nil. ErrConflict if the row exists.
	//
	// InitTenantBilling 插入租户的第一行计费记录；grant 不为 nil 时一并写入作为期初
	// 账目。该行已存在时返回 ErrConflict。
	InitTenantBilling(ctx context.Context, billing model.TenantBilling, grant *model.CreditLedgerEntry) error
	// SetTenantBillingMode sets a tenant's mode, creating its row with a zero
	// balance if it has none.
	//
	// SetTenantBillingMode 设置租户的计费模式；没有计费行时以零余额创建。
	SetTenantBillingMode(ctx context.Context, tenantID, mode string, now time.Time) (blockedChanged bool, err error)
	// SetDodoCustomerID records the provider customer a tenant's checkouts
	// attach to, creating the tenant's row as exempt if it has none. The
	// first customer recorded wins: when the tenant already has one, it is
	// kept and returned, so two concurrent first purchases settle on the
	// same customer.
	//
	// SetDodoCustomerID 记录租户结账所关联的服务商客户；没有计费行时以 exempt 创建。
	// 先记录的客户生效：租户已有客户时保留并返回它，因此两次并发的首次购买会落到同一个
	// 客户上。
	SetDodoCustomerID(ctx context.Context, tenantID, customerID string, now time.Time) (string, error)
	// AdjustCredit applies entry.AmountMicro to entry.TenantID's balance,
	// entry.GiftAmountMicro of it to the gift part (store.CreditGift), and
	// appends entry with its resulting balances filled in.
	// ErrInsufficientGift when it takes more gift credits than the tenant
	// holds.
	//
	// AdjustCredit 把 entry.AmountMicro 记入 entry.TenantID 的余额，其中
	// entry.GiftAmountMicro 记入赠送部分（store.CreditGift），并追加填好结果余额的 entry。
	// 扣除的赠送美元多于租户现有时返回 ErrInsufficientGift。
	AdjustCredit(ctx context.Context, entry model.CreditLedgerEntry) (model.CreditLedgerEntry, bool, error)
	// GetBillingSettings reads the saved billing settings, or ErrNotFound when
	// none were ever saved.
	//
	// GetBillingSettings 读取已保存的计费设置；从未保存过时返回 ErrNotFound。
	GetBillingSettings(ctx context.Context) (model.BillingSettings, error)
	// PutBillingSettings saves the billing settings, replacing what was saved.
	//
	// PutBillingSettings 保存计费设置，替换已保存的内容。
	PutBillingSettings(ctx context.Context, settings model.BillingSettings) error
	// ChargeUsage inserts the records whose id is not yet in usage_records
	// and charges each of them its CostMicro when its tenant is prepaid, in
	// one transaction; the store sets each inserted record's Charged. The
	// ids are looked up across every partition, without created_at, under
	// the tenants' billing-row locks, so a re-pushed record is neither
	// inserted nor charged twice even when its created_at differs. now dates
	// any usage ledger entry an expired accumulation is sealed into, and a
	// new accumulation is due at sealAt (store.AccrueUsage). usage_charges is
	// no longer written; see .scratch/token-pricing/spec.md「扣费防重并入
	// usage_records」「余额账目」.
	//
	// ChargeUsage 在一个事务中插入 id 尚不在 usage_records 中的记录，并在其租户为
	// prepaid 时按 CostMicro 扣费；每条插入记录的 Charged 由 store 设置。id 在租户计费
	// 行的锁下、不带 created_at 地跨所有分区查找，因此重推的记录即使 created_at 不同，
	// 也既不会重复插入，也不会重复扣费。扣费金额累计在计费行上而不是逐批写账目：now 是
	// 已到期累计封账成账目的时间，新开的累计在 sealAt 到期（store.AccrueUsage）。
	// usage_charges 不再写入；见 .scratch/token-pricing/spec.md「扣费防重并入
	// usage_records」「余额账目」。
	ChargeUsage(ctx context.Context, records []model.UsageRecord, now, sealAt time.Time) (blockedChanged bool, err error)
	// ApplyBillingEvent applies one verified provider event exactly once.
	//
	// ApplyBillingEvent 对一个已验签的服务商事件恰好应用一次。
	ApplyBillingEvent(ctx context.Context, event BillingEvent, now time.Time) (BillingEventResult, error)

	// OpenRefundRequest records a new refund of req.OrderID within policy.
	// req.AmountMinor zero asks for everything the policy allows. A pending
	// request (a tenant's) holds nothing yet; a processing one (an
	// operator's) holds its credits off the balance at once. A refusal is a
	// *RefundRefusedError.
	//
	// OpenRefundRequest 在 policy 范围内记录一个新的 req.OrderID 退款。req.AmountMinor
	// 为零表示申请规则允许的全部金额。待审核的申请（租户发起）此时不冻结任何美元；处理中
	// 的申请（运维发起）立即从余额中冻结其美元。拒绝时返回 *RefundRefusedError。
	OpenRefundRequest(ctx context.Context, req model.RefundRequest, policy RefundPolicy, now time.Time) (model.RefundRequest, model.CheckoutOrder, bool, error)
	// ApproveRefundRequest moves a pending request to processing, re-judging
	// its amount within policy at today's balance (amountMinor, when not
	// zero, lowers it further) and holding its credits. It returns the
	// request, its order, and whether the hold flipped the tenant blocked.
	//
	// ApproveRefundRequest 把一个待审核的申请推进到处理中：按当前余额在 policy 范围内
	// 重新核定其金额（amountMinor 不为零时可进一步调低），并冻结其美元。返回申请、其订单，
	// 以及冻结是否让租户翻转为被拦截。
	ApproveRefundRequest(ctx context.Context, id, reviewer, note string, amountMinor int64, policy RefundPolicy, now time.Time) (model.RefundRequest, model.CheckoutOrder, bool, error)
	// TransitionRefundRequest applies t. See RefundTransition.
	//
	// TransitionRefundRequest 应用 t，见 RefundTransition。
	TransitionRefundRequest(ctx context.Context, t RefundTransition, now time.Time) (model.RefundRequest, bool, error)
	// RecordRefundSubmitted records the provider refund id of a request the
	// provider accepted, unless a refund event already did.
	//
	// RecordRefundSubmitted 记录服务商已受理的申请所对应的服务商退款 id；退款事件已
	// 记录过时不覆盖。
	RecordRefundSubmitted(ctx context.Context, id, refundID string, now time.Time) error
	GetRefundRequest(ctx context.Context, id string) (model.RefundRequest, error)
	ListRefundRequests(ctx context.Context, query ListQuery, filter RefundRequestFilter) (Page[model.RefundRequest], error)
	// ActiveRefundOrders returns the ids of a tenant's orders with a pending
	// or processing refund.
	//
	// ActiveRefundOrders 返回租户名下有待审核或处理中退款的订单 id。
	ActiveRefundOrders(ctx context.Context, tenantID string) (map[string]bool, error)

	CreateCreditPackage(ctx context.Context, pkg *model.CreditPackage) error
	UpdateCreditPackage(ctx context.Context, pkg model.CreditPackage) error
	GetCreditPackage(ctx context.Context, id string) (model.CreditPackage, error)
	// ListCreditPackages returns packages in display order; activeOnly hides
	// archived ones.
	//
	// ListCreditPackages 按展示顺序返回充值包；activeOnly 时隐藏已下架的。
	ListCreditPackages(ctx context.Context, activeOnly bool) ([]model.CreditPackage, error)

	ListModelPrices(ctx context.Context) ([]model.ModelPrice, error)
	PutModelPrice(ctx context.Context, price model.ModelPrice) error
	DeleteModelPrice(ctx context.Context, modelAlias string) error

	CreateCheckoutOrder(ctx context.Context, order *model.CheckoutOrder) error
	// DeleteCheckoutOrder marks a tenant's visible order deleted, retaining its
	// financial record. Unknown, foreign and already deleted orders return ErrNotFound.
	//
	// DeleteCheckoutOrder 标记租户可见订单为已删除，保留财务记录。未知、其他租户或已删除
	// 的订单均返回 ErrNotFound。
	DeleteCheckoutOrder(ctx context.Context, tenantID, orderID string, now time.Time) error
	SetCheckoutOrderSession(ctx context.Context, orderID, sessionID string, now time.Time) error
	ListCheckoutOrders(ctx context.Context, query ListQuery, filter CheckoutOrderFilter) (Page[model.CheckoutOrder], error)
	ListCreditLedger(ctx context.Context, query ListQuery, filter CreditLedgerFilter) (Page[model.CreditLedgerEntry], error)
}
