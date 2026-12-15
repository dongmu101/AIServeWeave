package httpapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"AIServeWeave/common/accountaccess"
	"AIServeWeave/common/modelaccess"
	"AIServeWeave/common/nodeaccess"
	"AIServeWeave/common/quota"
)

// Identity is who a verified API key belongs to. It is attached to the request
// context so later work — usage records, per-tenant quotas, rate limits — has
// the attribution without re-verifying anything.
//
// Identity 是一个已校验 API Key 的归属。它会被附加到请求 context 上，好让后续工作
// ——用量记录、按租户配额、限流——无需重新校验即可拿到归属信息。
type Identity struct {
	Accounts *accountaccess.Policy
	TenantID string
	KeyID    string
	// Limits is the tenant's quota, learned from the same verification that
	// established the identity. It travels with the identity rather than being
	// fetched separately so enforcement adds no round trip to the request path.
	//
	// Limits 是租户的配额，与确立身份的那次校验一同得知。它随身份一起传递而不是单独
	// 拉取，好让执行不给请求路径增加任何往返。
	Limits quota.Limits
	// ClaudePromptCacheTTL is the tenant's setting from the control plane.
	// ClaudePromptCacheTTL 是控制面下发的租户缓存时长。
	ClaudePromptCacheTTL string
	// Models is the tenant's model access, learned from the same verification.
	// It is nil when nothing is restricted, which is also what the static-key
	// and unauthenticated modes leave it as. The middleware hands it to the
	// scheduler, which is where every model is resolved and so where it is
	// enforced.
	//
	// Models 是租户的模型授权，与同一次校验一同得知。没有任何限制时它为 nil，静态
	// key 与免认证两种模式下它也保持为 nil。中间件把它交给调度器——每个模型都在那里
	// 被解析，因此也在那里执行。
	Models *modelaccess.Policy
	// Nodes is the set of dedicated nodes closed to the tenant, learned from
	// the same verification. It is nil when none is, which is also what the
	// static-key and unauthenticated modes leave it as. The middleware hands
	// it to the scheduler, where every node is chosen.
	//
	// Nodes 是对该租户关闭的专属节点集合，与同一次校验一同得知。没有节点关闭时它为
	// nil，静态 key 与免认证两种模式下它也保持为 nil。中间件把它交给调度器——每个
	// 节点都在那里被选出。
	Nodes *nodeaccess.Policy
	// UserID and Role name the signed-in tenant user behind a Studio
	// session (studio.go). They are empty for an API key, whose requests are
	// attributed to the key instead.
	//
	// UserID 与 Role 指明 Studio 会话背后已登录的租户用户（studio.go）。API Key
	// 的请求归属到 key 本身，这两项为空。
	UserID string
	Role   string
	// BillingBlocked marks a prepaid tenant whose balance is exhausted. The
	// key authenticated; the request is refused with 402 so the caller tops
	// up rather than replacing a key that works.
	//
	// BillingBlocked 标记一个余额已耗尽的 prepaid 租户。key 已通过认证；请求以 402
	// 拒绝，让调用方去充值，而不是去替换一把仍然有效的 key。
	BillingBlocked bool
}

// startsBillableWork reports whether r can start new work, which an exhausted
// balance refuses. Reads, deletions and job cancellation cannot: a tenant
// whose balance ran out mid-job can still fetch what it already paid for,
// watch the job and stop it.
//
// startsBillableWork 报告 r 是否可能发起新的工作，余额耗尽时拒绝的正是这类请求。
// 读取、删除与取消 job 不会：在 job 执行中途耗尽余额的租户，仍能取回已经付费的结果、
// 查看 job 并停止它。
func startsBillableWork(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodDelete:
		return false
	case http.MethodPost:
		return !(strings.HasPrefix(r.URL.Path, "/v1/jobs/") && strings.HasSuffix(r.URL.Path, "/cancel"))
	default:
		return true
	}
}

// ErrKeyRejected is what a verifier returns for a key that does not
// authenticate, whatever the reason. A verifier must not distinguish unknown
// from revoked from expired: the caller cannot act differently on any of them,
// and the distinction is exactly what a probe is looking for.
//
// ErrKeyRejected 是校验器对一个无法通过认证的 key 所返回的错误，无论原因为何。校验器
// 不得区分「未知」「已吊销」与「已过期」：调用方对这三者做不出不同的应对，而这个区分
// 恰恰是试探者想要的东西。
var ErrKeyRejected = errors.New("httpapi: api key rejected")

// KeyVerifier resolves a presented API key to the identity it authenticates.
//
// The interface is declared here, where it is used, and implemented in
// controlplaneclient. That is what lets this package be tested without a
// control plane, and lets a deployment run with the static key list instead.
//
// KeyVerifier 把出示的 API Key 解析为它所认证的身份。
//
// 接口声明在使用它的这里，实现在 controlplaneclient。这既让本包无需控制面即可测试，
// 也让某个部署可以改用静态 key 列表运行。
type KeyVerifier interface {
	// Verify returns the identity behind key, or an error wrapping
	// ErrKeyRejected when the key does not authenticate. Any other error is
	// treated as the verifier being unavailable, which is a 503 rather than a
	// 401: refusing a valid key because a dependency is down would be a worse
	// answer than saying the service cannot answer right now.
	//
	// Verify 返回 key 背后的身份；key 无法通过认证时返回包装了 ErrKeyRejected 的
	// 错误。其他任何错误都被视为校验器不可用，对应 503 而不是 401：因为某个依赖挂了
	// 而拒绝一个有效的 key，是比「本服务此刻无法作答」更糟的答复。
	Verify(ctx context.Context, key string) (Identity, error)
}

// identityKey is the context key an authenticated identity is stored under.
// It is an unexported struct type so no other package can write one.
//
// identityKey 是已认证身份在 context 中存放所用的键。它是未导出的结构体类型，因此
// 其他包无法写入。
type identityKey struct{}

// IdentityFrom returns the identity behind the request's API key. The second
// result is false when the request was admitted without authentication, which
// is what an unconfigured local deployment does.
//
// IdentityFrom 返回该请求 API Key 背后的身份。第二个返回值为 false 表示该请求是在
// 未经认证的情况下被放行的，未配置的本地部署就是这种行为。
func IdentityFrom(ctx context.Context) (Identity, bool) {
	identity, ok := ctx.Value(identityKey{}).(Identity)
	return identity, ok
}

// authenticator checks the Authorization header. It has three modes, in
// descending order of what a real deployment should use:
//
//   - A verifier, which resolves keys against the control plane. Keys are
//     stored hashed, can be revoked, and carry a tenant.
//   - A static list from -api-keys. Keys are plaintext in a process listing
//     and are rotated by restarting. It exists for local development and for
//     running the data plane before a control plane is deployed.
//   - Neither, which admits everything. Only ever appropriate on a loopback
//     listener, and warned about at startup.
//
// authenticator 校验 Authorization 头。它有三种模式，按真实部署应当采用的优先级排列：
//
//   - 校验器，对着控制面解析 key。key 以哈希存储、可吊销、且携带租户信息。
//   - 来自 -api-keys 的静态列表。key 以明文出现在进程列表里，靠重启来轮换。它的存在
//     是为了本地开发，以及在控制面尚未部署时先把数据面跑起来。
//   - 两者皆无，放行一切。仅在监听回环地址时才谈得上合适，且启动时会有告警。
type authenticator struct {
	verifier KeyVerifier
	keys     map[string]struct{}
	logger   *slog.Logger
}

func newAuthenticator(verifier KeyVerifier, keys []string, logger *slog.Logger) *authenticator {
	set := make(map[string]struct{}, len(keys))
	for _, k := range keys {
		if k = strings.TrimSpace(k); k != "" {
			set[k] = struct{}{}
		}
	}
	switch {
	case verifier != nil && len(set) > 0:
		// Both configured is a misconfiguration worth naming rather than
		// silently resolving: an operator who set both believes something
		// about which one wins, and half of them believe wrong.
		//
		// 两者都配置属于配置错误，值得明确指出而不是悄悄消化：同时设置了两者的运维，
		// 心里对「哪个生效」有一个预期，而其中一半人的预期是错的。
		logger.Warn("both a control plane and -api-keys are configured; the control plane wins and -api-keys is ignored")
	case verifier == nil && len(set) == 0:
		logger.Warn("no API keys configured; every request is admitted without authentication")
	}
	return &authenticator{verifier: verifier, keys: set, logger: logger}
}

// middleware requires a valid Bearer key, or x-api-key for Messages and model listing,
// or x-goog-api-key / ?key= on the Gemini routes.
//
// middleware 要求有效的 Bearer key；Messages 和模型列表也支持 x-api-key，
// Gemini 路由支持 x-goog-api-key 头或 ?key= 参数。
func (a *authenticator) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a.verifier == nil && len(a.keys) == 0 {
			next.ServeHTTP(w, r)
			return
		}

		key, ok := requestKey(r)
		if !ok {
			writeOpenAIError(w, http.StatusUnauthorized, "invalid_request_error", "invalid_api_key", "missing or invalid API key")
			return
		}

		if a.verifier == nil {
			if !a.staticallyAuthorized(key) {
				writeOpenAIError(w, http.StatusUnauthorized, "invalid_request_error", "invalid_api_key", "missing or invalid API key")
				return
			}
			// Keep static-key attribution private to moderation. No tenant is implied.
			// 静态密钥摘要仅用于违规计数，不改变租户身份。
			digest := sha256.Sum256([]byte(key))
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), moderationKey{}, digest)))
			return
		}

		identity, err := a.verifier.Verify(r.Context(), key)
		switch {
		case errors.Is(err, ErrKeyRejected):
			writeOpenAIError(w, http.StatusUnauthorized, "invalid_request_error", "invalid_api_key", "missing or invalid API key")
			return
		case err != nil:
			// The control plane is unreachable. This is not the caller's
			// fault and their key may well be valid, so it is a 503: a 401
			// here would tell a legitimate caller to go regenerate a key that
			// was never the problem.
			//
			// 控制面不可达。这不是调用方的错，而且他们的 key 很可能是有效的，因此
			// 返回 503：此处返回 401 会让一个合法调用方跑去重新生成一个本来就没问题
			// 的 key。
			a.logger.Error("api key verification is unavailable", slog.Any("error", err))
			writeOpenAIError(w, http.StatusServiceUnavailable, "api_error", "verification_unavailable",
				"cannot verify the API key right now")
			return
		}
		if identity.BillingBlocked && startsBillableWork(r) {
			// Checked here rather than in rateLimit, which skips a tenant with
			// unlimited quota entirely; an exhausted balance must stop every
			// tenant whatever its limits.
			//
			// 在这里而不是在 rateLimit 中检查：rateLimit 会整个跳过配额不限的租户，而
			// 余额耗尽必须拦住每一个租户，无论其配额如何。
			writeOpenAIError(w, http.StatusPaymentRequired, "insufficient_quota", "insufficient_balance",
				"the account balance is exhausted; top up credits to continue")
			return
		}
		if identity.Accounts != nil && identity.Accounts.Only && !identity.Accounts.Active(time.Now()) && startsBillableWork(r) {
			writeOpenAIError(w, http.StatusPaymentRequired, "insufficient_quota", "account_subscription_expired", "renew an account subscription to continue")
			return
		}
		ctx := context.WithValue(r.Context(), identityKey{}, identity)
		ctx = withSchedulingAccess(ctx, identity.TenantID, identity.Accounts, identity.Models, identity.Nodes)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// staticallyAuthorized compares against the configured plaintext keys.
//
// staticallyAuthorized 对照已配置的明文 key 进行比较。
func (a *authenticator) staticallyAuthorized(key string) bool {
	// Every configured key is compared, rather than stopping at the first
	// match, so the response time does not leak how many keys exist or
	// where in the set a near-miss landed.
	//
	// 会比较每一个已配置的 key，而不是命中第一个就停下，这样响应时间就不会泄漏总共
	// 有多少个 key，也不会泄漏一次接近的匹配落在集合的什么位置。
	var ok bool
	for candidate := range a.keys {
		if subtle.ConstantTimeCompare([]byte(candidate), []byte(key)) == 1 {
			ok = true
		}
	}
	return ok
}

// requestKey returns the API key r presents: the Bearer token, or, on the
// routes Anthropic clients call without one, the x-api-key header, or, on
// the Gemini routes, the x-goog-api-key header or the key query parameter.
// Authentication and request logging share it so a logged key display always
// names the key that was actually verified.
//
// requestKey 返回 r 出示的 API Key：Bearer token；在 Anthropic 客户端不带
// Bearer 调用的两条路由上，则取 x-api-key 头；在 Gemini 路由上取 x-goog-api-key
// 头或 key 查询参数。鉴权与请求日志共用它，因此日志
// 里记录的 key 展示形式总是对应真正被校验的那把 key。
func requestKey(r *http.Request) (string, bool) {
	key, ok := bearerToken(r.Header.Get("Authorization"))
	// Anthropic clients also use x-api-key when fetching the model list.
	// Anthropic 客户端获取模型列表时也使用 x-api-key。
	if (r.URL.Path == "/v1/messages" || r.URL.Path == anthropicCountPath || (r.Method == http.MethodGet && r.URL.Path == "/v1/models")) && r.Header.Get("Authorization") == "" {
		key = strings.TrimSpace(r.Header.Get("X-Api-Key"))
		ok = key != ""
	}
	// Gemini clients send x-goog-api-key, or the key query parameter.
	// Gemini 客户端发送 x-goog-api-key 头，或 key 查询参数。
	if _, gemini := geminiPathAction(r.URL.Path); gemini && r.Header.Get("Authorization") == "" {
		key = strings.TrimSpace(r.Header.Get("X-Goog-Api-Key"))
		if key == "" {
			key = strings.TrimSpace(r.URL.Query().Get("key"))
		}
		ok = key != ""
	}
	return key, ok
}

func bearerToken(header string) (string, bool) {
	const prefix = "Bearer "
	if !strings.HasPrefix(header, prefix) {
		return "", false
	}
	token := strings.TrimSpace(strings.TrimPrefix(header, prefix))
	if token == "" {
		return "", false
	}
	return token, true
}
