package logic

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"AIServeWeave/common/accountaccess"
	"AIServeWeave/common/apikey"
	"AIServeWeave/common/modelaccess"
	"AIServeWeave/common/nodeaccess"
	"AIServeWeave/common/pricing"
	"AIServeWeave/common/quota"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/model"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/store"
)

// DefaultKeyLifetime is the expiry given to a key whose creator did not ask
// for one. A key that never expires is a key that is still valid the day it
// surfaces in an old repository or a departed employee's laptop, so the
// default is a bounded lifetime and an unbounded one has to be asked for
// explicitly.
//
// DefaultKeyLifetime 是创建者未指定时给一个 key 的过期时间。永不过期的 key，在它某天
// 出现在旧仓库或离职员工的笔记本里时依然有效，因此默认值是一个有界的生命期，无界的
// 那种必须显式索取。
const DefaultKeyLifetime = 90 * 24 * time.Hour

// MaxKeyLifetime bounds what a caller may ask for. An explicit "no expiry" is
// still expressible — see CreateAPIKey — but it is a separate, visible choice
// rather than the effect of passing a very large number.
//
// MaxKeyLifetime 限制调用方可以索取的上限。显式的「不过期」仍然可以表达——见
// CreateAPIKey——但那是一个独立且可见的选择，而不是传入一个很大的数字所产生的副作用。
const MaxKeyLifetime = 365 * 24 * time.Hour

// CreatedKey is the result of minting a key. Plaintext is present here and
// nowhere else in this service: no read path ever reconstructs it.
//
// CreatedKey 是铸造一个 key 的结果。Plaintext 只在此处出现，本服务的其他任何地方都
// 没有它：没有任何读取路径能重建它。
type CreatedKey struct {
	Key model.APIKey
	// Plaintext must be shown to the requester and then discarded by every
	// layer above. It must not be logged, cached or written to a response
	// that is stored.
	//
	// Plaintext 必须展示给索取者，然后被上面每一层丢弃。它不得被记录日志、缓存，
	// 或写进一个会被存储的响应里。
	Plaintext string
}

// CreateAPIKey mints a key for the actor's tenant.
//
// lifetime of zero uses DefaultKeyLifetime; a negative lifetime means no
// expiry, which is the explicit, deliberate form of that choice.
//
// CreateAPIKey 为 actor 所属租户铸造一个 key。
//
// lifetime 为零时使用 DefaultKeyLifetime；为负数表示不过期，这是该选择显式而审慎的
// 表达形式。
func (s *Service) CreateAPIKey(ctx context.Context, actor Actor, name string, lifetime time.Duration) (CreatedKey, error) {
	if !actor.canManageKeys() {
		return CreatedKey{}, ErrForbidden
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return CreatedKey{}, ErrInvalidInput
	}
	if lifetime > MaxKeyLifetime {
		return CreatedKey{}, ErrInvalidInput
	}

	generated, err := apikey.Generate()
	if err != nil {
		return CreatedKey{}, err
	}

	now := s.clock.Now()
	key := model.APIKey{
		ID:        model.NewID(model.PrefixAPIKey),
		TenantID:  actor.TenantID,
		CreatedBy: actor.UserID,
		Name:      name,
		Hash:      generated.Hash,
		Display:   generated.Display,
		Status:    model.StatusActive,
		CreatedAt: now,
	}
	switch {
	case lifetime == 0:
		expiry := now.Add(DefaultKeyLifetime)
		key.ExpiresAt = &expiry
	case lifetime > 0:
		expiry := now.Add(lifetime)
		key.ExpiresAt = &expiry
	}

	if err := s.store.CreateAPIKey(ctx, &key); err != nil {
		return CreatedKey{}, translate(err)
	}
	// The audit detail names the key by its display form, never its
	// plaintext: this table is read by more people than any other.
	//
	// 审计详情用 display 形式指代该 key，绝不用明文：这张表比其他任何一张都有更多
	// 人在读。
	s.audit(ctx, actor.TenantID, actor.UserID, model.ActionAPIKeyCreate, key.ID, "created "+key.Display, actor.IP)

	return CreatedKey{Key: key, Plaintext: generated.Plaintext}, nil
}

// ListAPIKeys returns one page of the actor's tenant's keys. The stored hash
// is cleared before returning: it is not a secret in the sense the plaintext
// is, but it is the exact value a verification looks up by, and nothing above
// this layer has a use for it.
//
// ListAPIKeys 返回 actor 所属租户 key 列表中的一页。返回前会清空存储的哈希：它不像明文
// 那样是秘密，但它正是校验时据以查询的那个值，而本层之上没有任何地方用得着它。
func (s *Service) ListAPIKeys(ctx context.Context, actor Actor, query store.ListQuery, filter store.APIKeyFilter) (store.Page[model.APIKey], error) {
	page, err := s.store.ListAPIKeys(ctx, actor.TenantID, query, filter)
	if err != nil {
		return store.Page[model.APIKey]{}, translate(err)
	}
	for i := range page.Items {
		page.Items[i].Hash = ""
	}
	return page, nil
}

// RevokeAPIKey revokes one key belonging to the actor's tenant. A member may
// revoke only a key it created; an owner or admin may revoke any of the
// tenant's keys.
//
// RevokeAPIKey 吊销 actor 所属租户的一个 key。member 只能吊销自己创建的 key；owner
// 与 admin 可以吊销该租户的任何 key。
func (s *Service) RevokeAPIKey(ctx context.Context, actor Actor, keyID string) error {
	target, err := s.manageableKey(ctx, actor, keyID)
	if err != nil {
		return err
	}

	if err := s.store.RevokeAPIKey(ctx, actor.TenantID, keyID, s.clock.Now()); err != nil {
		return translate(err)
	}
	// The cache is dropped after the database write, not before: invalidating
	// first leaves a window in which a concurrent verification re-populates
	// the cache from a row that is still active, and the key would then stay
	// usable for a full TTL after a revocation that had already succeeded.
	//
	// 缓存在数据库写入之后才清除，而不是之前：先失效会留下一个窗口，期间一次并发校验
	// 会用一行仍然 active 的记录把缓存重新填上，于是在一次已经成功的吊销之后，该 key
	// 还会继续可用整整一个 TTL。
	if s.invalidator != nil {
		s.invalidator.Invalidate(ctx, target.Hash)
	}
	s.audit(ctx, actor.TenantID, actor.UserID, model.ActionAPIKeyRevoke, keyID, "revoked "+target.Display, actor.IP)
	return nil
}

// DeleteAPIKey permanently removes one key belonging to the actor's tenant,
// whatever its status. The same people may delete a key as may revoke it. The
// row is gone afterwards, so the audit record is the only place that still
// names it, by its display form.
//
// DeleteAPIKey 永久删除 actor 所属租户的一个 key，不论其状态。能删除的人与能吊销的
// 人相同。删除之后该行不复存在，因此审计记录是仅剩的、以展示形式指代它的地方。
func (s *Service) DeleteAPIKey(ctx context.Context, actor Actor, keyID string) error {
	target, err := s.manageableKey(ctx, actor, keyID)
	if err != nil {
		return err
	}

	if err := s.store.DeleteAPIKey(ctx, actor.TenantID, keyID); err != nil {
		return translate(err)
	}
	// Dropped after the write for the same reason as in RevokeAPIKey.
	//
	// 与 RevokeAPIKey 同样的理由，在写入之后才失效缓存。
	if s.invalidator != nil {
		s.invalidator.Invalidate(ctx, target.Hash)
	}
	s.audit(ctx, actor.TenantID, actor.UserID, model.ActionAPIKeyDelete, keyID, "deleted "+target.Display, actor.IP)
	return nil
}

// manageableKey loads a key of the actor's tenant that the actor may revoke or
// delete. A member may act only on a key it created; owner and admin on any.
//
// manageableKey 读取 actor 所属租户中、actor 可以吊销或删除的一个 key。member 只能
// 操作自己创建的 key；owner 与 admin 可以操作任何 key。
func (s *Service) manageableKey(ctx context.Context, actor Actor, keyID string) (model.APIKey, error) {
	target, err := s.store.GetAPIKey(ctx, actor.TenantID, keyID)
	if err != nil {
		return model.APIKey{}, translate(err)
	}
	if !actor.canManageKeys() && target.CreatedBy != actor.UserID {
		// Reported as not-found rather than forbidden: a member who can tell
		// "exists but not yours" from "does not exist" can enumerate the
		// tenant's keys.
		//
		// 报为 not-found 而不是 forbidden：能分辨「存在但不属于你」与「不存在」的
		// member，可以据此枚举出该租户的全部 key。
		return model.APIKey{}, ErrNotFound
	}
	return target, nil
}

// Verification is what the Gateway learns about a key it presented. It carries
// no name, no creator and no timestamps: the data plane needs to know which
// tenant to attribute the request to, and nothing more.
//
// Verification 是 Gateway 就它出示的 key 所能得知的内容。它不带名称、不带创建者、不带
// 时间戳：数据面只需要知道把这次请求归给哪个租户，别无其他。
type Verification struct {
	// ClaudePromptCacheTTL is the tenant's preference for native Claude requests.
	// ClaudePromptCacheTTL 是租户对 Claude 原生请求配置的缓存时长。
	ClaudePromptCacheTTL string
	Accounts             *accountaccess.Policy
	TenantID             string
	KeyID                string
	// Limits is the tenant's quota, handed to the Gateway alongside the
	// identity so enforcement costs no extra round trip. The Gateway caches
	// the whole verification, so a limit change takes effect within the same
	// window a revocation does — see the README's 吊销的生效路径.
	//
	// Limits 是租户的配额，与身份一并交给 Gateway，好让执行不必额外付出一次往返。
	// Gateway 缓存的是整个校验结果，因此一次限制变更的生效窗口，与一次吊销的相同
	// ——见 README「吊销的生效路径」。
	Limits quota.Limits
	// Models is the model access that applies to the tenant: the platform
	// list and the tenant's own. It rides the verification for the reason
	// Limits does, and SetModelAccess drops every cached verification so a
	// change does not wait for them to expire. It is nil when neither level
	// restricts anything, which keeps Verification comparable.
	//
	// Models 是作用于该租户的模型授权：平台列表与租户自己的列表。它随校验结果一起
	// 下发，理由与 Limits 相同；SetModelAccess 会丢弃全部已缓存的校验结果，使变更
	// 不必等它们过期。两级都不做限制时它为 nil，这让 Verification 保持可比较。
	Models *modelaccess.Policy
	// Nodes is the set of dedicated nodes closed to the tenant
	// (common/nodeaccess). It rides the verification for the reason Models
	// does, and SetNodeAccess drops every cached verification the same way. It
	// includes default-deny and the explicit shared/dedicated node grants.
	//
	// Nodes 是对该租户关闭的专属节点集合（common/nodeaccess）。它随校验结果下发的
	// 理由与 Models 相同，SetNodeAccess 也以同样方式丢弃全部已缓存的校验结果。没有
	// 下发默认不共享及显式授权节点。
	Nodes *nodeaccess.Policy
	// BillingBlocked reports a prepaid tenant whose balance is exhausted. The
	// key still authenticates — the Gateway answers 402 rather than 401, so
	// the caller learns to top up rather than to replace a working key.
	//
	// BillingBlocked 报告一个余额已耗尽的 prepaid 租户。key 仍然通过认证——Gateway
	// 回答 402 而不是 401，让调用方知道该充值，而不是去替换一把仍然有效的 key。
	BillingBlocked bool
}

// VerifyKeyHash resolves a key hash to the tenant it authenticates, or
// ErrNotFound when the key is unknown, revoked or expired.
//
// It takes the hash rather than the key, and that is a deliberate boundary:
// the Gateway hashes the plaintext itself, so a caller's key never travels to
// this service, never appears in its request logs, and is never held in its
// memory. Everything this method needs — a lookup and a validity check — works
// just as well on the hash.
//
// The three failure modes collapse into one error on purpose. A caller
// probing with a stolen, expired key learns only that it does not work.
//
// VerifyKeyHash 把一个 key 哈希解析为它所认证的租户；key 未知、已吊销或已过期时返回
// ErrNotFound。
//
// 它接收哈希而不是 key，这是一条刻意划下的边界：Gateway 自己对明文做哈希，因此调用方
// 的 key 从不传到本服务、从不出现在它的请求日志里、也从不驻留在它的内存中。本方法所需
// 的一切——一次查询与一次有效性检查——在哈希上同样成立。
//
// 三种失败模式被刻意收敛成同一个错误。拿着一个被盗且已过期的 key 试探的调用方，只能
// 得知它不管用。
func (s *Service) VerifyKeyHash(ctx context.Context, hash string) (Verification, error) {
	if len(hash) != 64 {
		return Verification{}, ErrNotFound
	}
	key, err := s.store.GetAPIKeyByHash(ctx, hash)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return Verification{}, ErrNotFound
		}
		return Verification{}, err
	}
	now := s.clock.Now()
	if !key.Usable(now) {
		return Verification{}, ErrNotFound
	}
	// The tenant is read for its limits, and checked while it is here. A
	// suspended tenant whose keys still authenticated would make suspension
	// mean nothing on the one path that matters — the inference request path
	// is the only place a tenant's keys are actually used.
	//
	// 这里读取租户是为了拿它的限制，顺便也检查它。一个被暂停的租户，其 key 若仍能
	// 通过认证，就会让「暂停」在唯一要紧的那条路径上失去意义——推理请求路径正是租户
	// 的 key 真正被使用的地方。
	verification, err := s.VerifyTenant(ctx, key.TenantID)
	if err != nil {
		return Verification{}, err
	}
	if key.LastUsedAt == nil || now.Sub(*key.LastUsedAt) >= store.APIKeyUseInterval {
		if err := s.store.MarkAPIKeyUsed(ctx, key.ID, now); err != nil {
			slog.WarnContext(ctx, "recording API key use", "key_id", key.ID, "error", err)
		}
	}
	verification.KeyID = key.ID
	return verification, nil
}

// VerifyTenant is the tenant half of a verification: the limits, policies and
// billing state a Gateway enforces for any credential of tenantID. A
// suspended or missing tenant reports ErrNotFound, so a credential of it is
// refused exactly as an unknown one is. Studio's session verification
// shares it with VerifyKeyHash, so the two credentials cannot drift apart in
// what they let a tenant consume.
//
// VerifyTenant 是校验结果中属于租户的那一半：Gateway 对 tenantID 的任何凭据所执行的
// 限额、授权与计费状态。租户已暂停或不存在时报 ErrNotFound，其凭据因而与未知凭据被
// 同样拒绝。Studio 的会话校验与 VerifyKeyHash 共用它，两种凭据在「租户能消费什么」
// 上因此不会分叉。
func (s *Service) VerifyTenant(ctx context.Context, tenantID string) (Verification, error) {
	tenant, err := s.store.GetTenant(ctx, tenantID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return Verification{}, ErrNotFound
		}
		return Verification{}, err
	}
	if tenant.Status != model.StatusActive {
		return Verification{}, ErrNotFound
	}
	policy, err := s.modelPolicy(ctx, tenant.ID)
	if err != nil {
		return Verification{}, err
	}
	nodes, err := s.nodePolicy(ctx, tenant.ID)
	if err != nil {
		return Verification{}, err
	}
	blocked, err := s.billingBlocked(ctx, tenant.ID)
	if err != nil {
		return Verification{}, err
	}
	accounts, err := s.AccountPolicy(ctx, tenant.ID)
	if err != nil {
		return Verification{}, err
	}
	verification := Verification{TenantID: tenant.ID, Limits: tenant.Limits(), BillingBlocked: blocked, ClaudePromptCacheTTL: tenant.PromptCacheTTL()}
	if !policy.Unrestricted() {
		verification.Models = &policy
	}
	if !nodes.Unrestricted() {
		verification.Nodes = &nodes
	}
	if !accounts.Unrestricted() {
		verification.Accounts = &accounts
	}
	return verification, nil
}

// SetTenantLimits writes a tenant's quota. Only an owner or admin may call it:
// raising one's own limit would otherwise be the cheapest way past it.
//
// SetTenantLimits 写入一个租户的配额。只有 owner 或 admin 可以调用：否则「调高自己的
// 限制」就会成为绕过它的最省事办法。
func (s *Service) SetTenantLimits(ctx context.Context, actor Actor, limits quota.Limits) (quota.Limits, error) {
	if actor.Role != model.RoleOwner && actor.Role != model.RoleAdmin {
		return quota.Limits{}, ErrForbidden
	}
	if err := limits.Validate(); err != nil {
		return quota.Limits{}, fmt.Errorf("%w: %s", ErrInvalidInput, err)
	}
	if err := s.store.UpdateTenantLimits(ctx, actor.TenantID, limits); err != nil {
		return quota.Limits{}, translate(err)
	}
	s.audit(ctx, actor.TenantID, actor.UserID, model.ActionTenantLimits, actor.TenantID,
		fmt.Sprintf("requests_per_minute=%d tokens_per_minute=%d max_concurrent=%d",
			limits.RequestsPerMinute, limits.TokensPerMinute, limits.MaxConcurrent), actor.IP)
	return limits, nil
}

// SetClaudePromptCacheTTL lets an owner or admin change their tenant's cache TTL.
// SetClaudePromptCacheTTL 允许所有者或管理员修改本租户的缓存时长。
func (s *Service) SetClaudePromptCacheTTL(ctx context.Context, actor Actor, ttl string) error {
	if actor.Role != model.RoleOwner && actor.Role != model.RoleAdmin {
		return ErrForbidden
	}
	if ttl != pricing.PromptCacheTTL5m && ttl != pricing.PromptCacheTTL1h {
		return fmt.Errorf("%w: Claude prompt cache TTL must be 5m or 1h", ErrInvalidInput)
	}
	if err := s.store.UpdateClaudePromptCacheTTL(ctx, actor.TenantID, ttl); err != nil {
		return translate(err)
	}
	if s.invalidator != nil {
		s.invalidator.InvalidateAll(ctx)
	}
	s.audit(ctx, actor.TenantID, actor.UserID, model.ActionClaudePromptCache, actor.TenantID, "ttl="+ttl, actor.IP)
	return nil
}
