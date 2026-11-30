// Package handler is the Admin API's HTTP layer: routing, authentication
// middleware, and the translation between JSON and the logic layer.
//
// It makes no business decisions. Every permission check lives in logic, so
// the same rule cannot be enforced one way by a handler and another way by a
// future caller that skips the handler.
//
// handler 包是 Admin API 的 HTTP 层：路由、认证中间件，以及 JSON 与 logic 层之间的
// 翻译。
//
// 它不做任何业务决定。所有权限检查都在 logic 中，这样同一条规则就不会被 handler 用
// 一种方式执行、而被将来某个绕过 handler 的调用方用另一种方式执行。
package handler

import (
	"context"
	"crypto/subtle"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"strings"

	"AIServeWeave/service/aiServeWeaveControlPlane/internal/logic"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/model"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/session"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/svc"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/token"
)

// actorKey is the context key the session middleware stores the caller under.
// It is an unexported struct type, not a string: a string key can be written
// by any package that guesses it, and the value under this one decides which
// tenant's data a request may touch.
//
// actorKey 是会话中间件用来存放调用方的 context 键。它是一个未导出的结构体类型，
// 而不是字符串：字符串键可以被任何猜到它的包写入，而这个键之下的值决定了一次请求
// 可以触及哪个租户的数据。
type actorKey struct{}

// withActor returns a context carrying the authenticated caller.
//
// withActor 返回携带已认证调用方的 context。
func withActor(ctx context.Context, actor logic.Actor) context.Context {
	return context.WithValue(ctx, actorKey{}, actor)
}

// actorFrom returns the authenticated caller. The second result is false when
// the request did not pass through the session middleware, which is a routing
// mistake rather than an authentication failure — a handler that needs an
// actor must never be reachable without one.
//
// actorFrom 返回已认证的调用方。第二个返回值为 false 表示该请求没有经过会话中间件，
// 那是一个路由错误而不是认证失败——需要 actor 的 handler 绝不应当在没有 actor 的情况下
// 可达。
func actorFrom(ctx context.Context) (logic.Actor, bool) {
	actor, ok := ctx.Value(actorKey{}).(logic.Actor)
	return actor, ok
}

// requireSession verifies the caller's session token and attaches the actor
// it asserts.
//
// It refuses a platform operator's session (STATUS.md's P01) rather than
// letting one through with TenantID set to model.PlatformScope: without this
// check, a tenant-facing handler would treat "platform" as an ordinary,
// if empty, tenant id instead of refusing the request — the wrong failure
// mode in the opposite direction from what requirePlatformSession guards
// against.
//
// requireSession 校验调用方的会话令牌，并附上它所主张的 actor。
//
// 它会拒绝一个平台运维的会话（STATUS.md 的 P01），而不是放行一个
// TenantID 为 model.PlatformScope 的会话：没有这项检查，面向租户的
// handler 会把 "platform" 当成一个普通的、只是恰好没有数据的租户 id 来处理，
// 而不是拒绝这次请求——这是与 requirePlatformSession 所防范的方向相反的
// 错误失效模式。
func requireSession(ctx *svc.ServiceContext, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		presented, ok := bearerToken(r.Header.Get("Authorization"))
		if !ok {
			writeError(w, http.StatusUnauthorized, "missing bearer token")
			return
		}
		claims, err := ctx.Issuer.Parse(presented)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "invalid or expired session")
			return
		}
		if claims.TenantID == model.PlatformScope {
			writeError(w, http.StatusUnauthorized, "invalid or expired session")
			return
		}
		if !validateLiveSession(w, r, ctx, claims, session.SubjectTenantUser) {
			return
		}
		actor := logic.Actor{
			SessionID: claims.SessionID,
			UserID:    claims.UserID,
			TenantID:  claims.TenantID,
			Role:      claims.Role,
			IP:        clientIP(ctx, r),
		}
		next(w, r.WithContext(withActor(r.Context(), actor)))
	}
}

// requirePlatformSession verifies the caller's session token the same way
// requireSession does, and additionally refuses one that does not assert a
// platform operator (STATUS.md's P01) — a tenant session must not reach a
// node-ops handler by finding the right path, and a platform session must
// not reach a tenant handler by the same mistake in the other direction.
//
// requirePlatformSession 与 requireSession 一样校验调用方的会话令牌，并额外
// 拒绝一个不主张平台运维身份的会话（STATUS.md 的 P01）——不能让租户会话
// 靠找到正确的路径就够到节点操作 handler，反过来，也不能让平台会话以同样
// 的失误够到租户 handler。
func requirePlatformSession(ctx *svc.ServiceContext, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		presented, ok := bearerToken(r.Header.Get("Authorization"))
		if !ok {
			writeError(w, http.StatusUnauthorized, "missing bearer token")
			return
		}
		claims, err := ctx.Issuer.Parse(presented)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "invalid or expired session")
			return
		}
		if claims.TenantID != model.PlatformScope || claims.Role != model.RolePlatformOperator {
			writeError(w, http.StatusForbidden, "your role does not permit this")
			return
		}
		if !validateLiveSession(w, r, ctx, claims, session.SubjectPlatformOperator) {
			return
		}
		actor := logic.Actor{
			SessionID: claims.SessionID,
			UserID:    claims.UserID,
			TenantID:  claims.TenantID,
			Role:      claims.Role,
			IP:        clientIP(ctx, r),
		}
		next(w, r.WithContext(withActor(r.Context(), actor)))
	}
}

func validateLiveSession(w http.ResponseWriter, r *http.Request, ctx *svc.ServiceContext, claims token.Claims, kind string) bool {
	if ctx.Sessions == nil {
		writeError(w, http.StatusServiceUnavailable, "session service unavailable")
		return false
	}
	err := ctx.Sessions.Validate(r.Context(), claims.SessionID, session.Subject{Kind: kind, ID: claims.UserID}, claims.TenantID, claims.Role)
	if err == nil {
		return true
	}
	if errors.Is(err, session.ErrUnavailable) {
		writeError(w, http.StatusServiceUnavailable, "session service unavailable")
		return false
	}
	writeError(w, http.StatusUnauthorized, "invalid or expired session")
	return false
}

// requireSharedSecret guards the two endpoints that have no signed-in user
// behind them: tenant creation and the Gateway's verification call.
//
// The comparison is constant time. These secrets are compared on every call
// from the Gateway, which is the one place in this service an attacker gets
// unlimited, low-noise attempts at a byte-by-byte timing measurement.
//
// requireSharedSecret 守卫那两个背后没有已登录用户的端点：创建租户，以及 Gateway 的
// 校验调用。
//
// 比较是常数时间的。这些密钥会在 Gateway 的每次调用中被比较，而那正是本服务中唯一
// 一个让攻击者获得无限次、低噪音、逐字节计时测量机会的地方。
func requireSharedSecret(secret string, next http.HandlerFunc) http.HandlerFunc {
	expected := []byte(secret)
	return func(w http.ResponseWriter, r *http.Request) {
		presented, ok := bearerToken(r.Header.Get("Authorization"))
		if !ok || subtle.ConstantTimeCompare([]byte(presented), expected) != 1 {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		next(w, r)
	}
}

// bearerToken extracts a Bearer credential from an Authorization header.
//
// bearerToken 从 Authorization 头中提取 Bearer 凭据。
func bearerToken(header string) (string, bool) {
	const prefix = "Bearer "
	if !strings.HasPrefix(header, prefix) {
		return "", false
	}
	token := strings.TrimSpace(strings.TrimPrefix(header, prefix))
	return token, token != ""
}

// clientIP returns the address to record as a request's origin.
//
// X-Forwarded-For is caller-supplied and forgeable, so it is read only when
// the TCP peer is one of Config.TrustedProxies. The chain is then walked from
// its right-hand end, the part trusted proxies appended, and the first address
// that is not itself a trusted proxy is the client. Anything further left was
// supplied by that client. A malformed entry ends the walk at the last
// address that could be vouched for.
//
// clientIP 返回作为请求来源记录的地址。
//
// X-Forwarded-For 由调用方提供、可以伪造，因此只有 TCP 对端属于
// Config.TrustedProxies 时才读取。随后从链的右端（由可信代理追加的部分）往左走，第一个
// 不属于可信代理的地址就是客户端，再往左的内容都由该客户端自己提供。遇到格式错误的
// 条目即停止，取最后一个有可信代理担保的地址。
func clientIP(ctx *svc.ServiceContext, r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if len(ctx.TrustedProxies) == 0 {
		return host
	}
	client, ok := parseHop(host)
	if !ok {
		return host
	}
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0 && trustedProxy(ctx.TrustedProxies, client); i-- {
		hop, ok := parseHop(strings.TrimSpace(hops[i]))
		if !ok {
			break
		}
		client = hop
	}
	return client.String()
}

// parseHop parses one address, with or without a port. The zone is dropped: it
// is local to the host that reported it, and unbounded in length.
//
// parseHop 解析一个地址，可带端口。zone 会被丢弃：它只在报告它的主机上有意义，而且长度
// 没有上限。
func parseHop(value string) (netip.Addr, bool) {
	addr, err := netip.ParseAddr(value)
	if err != nil {
		withPort, err := netip.ParseAddrPort(value)
		if err != nil {
			return netip.Addr{}, false
		}
		addr = withPort.Addr()
	}
	return addr.Unmap().WithZone(""), true
}

func trustedProxy(proxies []netip.Prefix, addr netip.Addr) bool {
	for _, proxy := range proxies {
		if proxy.Contains(addr) {
			return true
		}
	}
	return false
}
