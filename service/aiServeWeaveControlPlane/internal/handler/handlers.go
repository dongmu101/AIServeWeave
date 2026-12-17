package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"AIServeWeave/common/comfyuimanagedstatus"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/comfyuimanagedrouter"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/fleet"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/logic"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/model"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/modelpullrouter"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/session"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/signupgate"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/store"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/svc"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/token"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/types"

	"github.com/zeromicro/go-zero/rest/pathvar"
)

// maxBodyBytes bounds a request body. These are small JSON documents; anything
// larger is a mistake or an attempt to make this service allocate.
//
// maxBodyBytes 限制请求体大小。这些都是很小的 JSON 文档；更大的要么是失误，要么是想
// 让本服务大量分配内存的尝试。
const maxBodyBytes = 64 << 10

// -----------------------------------------------------------------------
// Sessions
// -----------------------------------------------------------------------

// login authenticates a Console user and issues a session token.
//
// login 认证一个 Console 用户并签发会话令牌。
func login(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.LoginRequest
		if !decode(w, r, &req) {
			return
		}

		user, err := ctx.Logic.AuthenticateCredentials(r.Context(), req.Email, req.Password)
		if err != nil {
			respondErr(w, err)
			return
		}
		sessionID, signed, expiry, ok := issueTenantSession(w, r, ctx, user)
		if !ok {
			return
		}
		if err := ctx.Logic.RecordUserLogin(r.Context(), &user, clientIP(ctx, r)); err != nil {
			_, _ = ctx.Sessions.Revoke(r.Context(), session.Subject{Kind: session.SubjectTenantUser, ID: user.ID}, sessionID)
			respondErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, types.LoginResponse{
			Token:     signed,
			ExpiresAt: expiry,
			User:      renderUser(user),
		})
	}
}

// handoffSession issues the caller's account a second, independent session,
// answered in login's shape. Console uses it to sign the same person into
// Studio; logging out of either leaves the other alone.
//
// handoffSession 为调用方的账户另签一个独立会话，以登录的响应形状回答。Console 用它让
// 同一个人登录 Studio；退出其中一个不影响另一个。
func handoffSession(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		user, err := ctx.Logic.SessionHandoffUser(r.Context(), actor)
		if err != nil {
			respondErr(w, err)
			return
		}
		_, signed, expiry, ok := issueTenantSession(w, r, ctx, user)
		if !ok {
			return
		}
		writeJSON(w, http.StatusOK, types.LoginResponse{
			Token:     signed,
			ExpiresAt: expiry,
			User:      renderUser(user),
		})
	}
}

// issueTenantSession signs a session token for user and records the
// server-side session behind it. On failure it has written the response.
//
// issueTenantSession 为 user 签发会话令牌并记录其背后的服务端会话。失败时已写出响应。
func issueTenantSession(w http.ResponseWriter, r *http.Request, ctx *svc.ServiceContext, user model.User) (string, string, time.Time, bool) {
	sessionID := session.NewID()
	signed, expiry, err := ctx.Issuer.Issue(sessionClaims(sessionID, user))
	if err != nil {
		respondErr(w, err)
		return "", "", time.Time{}, false
	}
	if err := ctx.Sessions.Create(r.Context(), session.Record{
		ID:        sessionID,
		Subject:   session.Subject{Kind: session.SubjectTenantUser, ID: user.ID},
		TenantID:  user.TenantID,
		Role:      user.Role,
		ExpiresAt: expiry,
	}); err != nil {
		respondSessionCreateErr(w, err)
		return "", "", time.Time{}, false
	}
	return sessionID, signed, expiry, true
}

// sessionAction adapts a no-body session mutation to an HTTP handler.
//
// sessionAction 把一个无请求体的会话变更适配成 HTTP handler。
func sessionAction(action func(context.Context, logic.Actor) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		if err := action(r.Context(), actor); err != nil {
			respondErr(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// changeOwnPassword changes the current tenant user's password.
//
// changeOwnPassword 修改当前租户用户的密码。
func changeOwnPassword(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var req types.ChangePasswordRequest
		if !decode(w, r, &req) {
			return
		}
		if err := ctx.Logic.ChangeOwnPassword(r.Context(), actor, req.CurrentPassword, req.NewPassword); err != nil {
			respondErr(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// -----------------------------------------------------------------------
// Tenants
// -----------------------------------------------------------------------

// createTenant bootstraps a tenant and its owner. It is guarded by the
// bootstrap token, not a session: there is no user to sign in as yet.
//
// createTenant 引导创建一个租户及其 owner。它由 bootstrap token 守卫而不是会话：
// 此时还没有可供登录的用户。
func createTenant(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.CreateTenantRequest
		if !decode(w, r, &req) {
			return
		}

		tenant, owner, err := ctx.Logic.CreateTenant(r.Context(), req.Name, req.OwnerEmail, req.OwnerPassword, clientIP(ctx, r))
		if err != nil {
			respondErr(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, types.CreateTenantResponse{
			Tenant: types.Tenant{
				ID:        tenant.ID,
				Name:      tenant.Name,
				Status:    tenant.Status,
				CreatedAt: tenant.CreatedAt,
			},
			Owner: renderUser(owner),
		})
	}
}

// signup creates a tenant and its owner for whoever asks, within the
// deployment's hourly bound. It is mounted only when Signup is enabled. The
// bound is checked right after the body decodes, before anything else, and a
// failure to reach Redis refuses the attempt: an unbounded open write
// endpoint is the outcome this gate exists to prevent.
//
// signup 为任何发起请求的人创建租户及其 owner，受部署的每小时上限约束。它只在开启
// Signup 时挂载。上限在解码请求体之后、做任何其他事之前检查；连不上 Redis 时拒绝本次
// 尝试：一个没有上限的开放写端点，正是这道闸门要防止的结果。
func signup(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.SignupRequest
		if !decode(w, r, &req) {
			return
		}
		if ctx.SignupGate != nil {
			admitted, err := ctx.SignupGate.Admit(r.Context())
			if err != nil {
				writeError(w, http.StatusServiceUnavailable, "service unavailable")
				return
			}
			if !admitted {
				w.Header().Set("Retry-After", strconv.Itoa(int(signupgate.Window/time.Second)))
				writeError(w, http.StatusTooManyRequests, "too many sign-ups; try again later")
				return
			}
		}

		tenant, owner, err := ctx.Logic.SignUpTenant(r.Context(), req.TenantName, req.Email, req.Password, req.VerificationCode, clientIP(ctx, r))
		if err != nil {
			respondErr(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, types.CreateTenantResponse{
			Tenant: types.Tenant{
				ID:        tenant.ID,
				Name:      tenant.Name,
				Status:    tenant.Status,
				CreatedAt: tenant.CreatedAt,
			},
			Owner: renderUser(owner),
		})
	}
}

// signupCode mails a sign-up code. It answers 204 when the code was handed
// to the mail provider, 404 when the deployment does not verify sign-up
// email, 409 when the address is registered and 429 with Retry-After while
// the address cools down or the hourly cap is spent.
//
// signupCode 发送注册验证码。验证码交给邮件服务商后回答 204；部署不验证注册邮箱时回答 404；
// 邮箱已注册时回答 409；邮箱冷却中或每小时上限已用完时回答 429 并带 Retry-After。
func signupCode(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.SignupCodeRequest
		if !decode(w, r, &req) {
			return
		}
		if err := ctx.Logic.SendSignupCode(r.Context(), req.Email); err != nil {
			respondErr(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// currentTenant returns the caller's own tenant and its quota. The tenant
// comes from the session, so there is nothing in the request to point
// elsewhere.
//
// currentTenant 返回调用方自己所属的租户及其配额。租户来自会话，因此请求里没有任何
// 可以指向别处的东西。
func currentTenant(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		tenant, err := ctx.Logic.CurrentTenant(r.Context(), actor)
		if err != nil {
			respondErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, types.TenantProfileResponse{
			Tenant: types.Tenant{
				ID:        tenant.ID,
				Name:      tenant.Name,
				Status:    tenant.Status,
				CreatedAt: tenant.CreatedAt,
			},
			Limits:               tenant.Limits(),
			ClaudePromptCacheTTL: tenant.PromptCacheTTL(),
		})
	}
}

// -----------------------------------------------------------------------
// Users
// -----------------------------------------------------------------------

// listUsers returns the caller's tenant's users.
//
// listUsers 返回调用方所属租户的用户。
func listUsers(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		query := r.URL.Query()
		page, err := ctx.Logic.ListUsers(r.Context(), actor, listQuery(query), store.UserFilter{
			Role:  query.Get("role"),
			Query: query.Get("q"),
		})
		if err != nil {
			respondErr(w, err)
			return
		}
		out := make([]types.User, len(page.Items))
		for i, user := range page.Items {
			out[i] = renderUser(user)
		}
		writeJSON(w, http.StatusOK, types.UserListResponse{Items: out, NextCursor: page.NextCursor})
	}
}

// createUser adds a user to the caller's tenant.
//
// createUser 向调用方所属租户添加一个用户。
func createUser(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var req types.CreateUserRequest
		if !decode(w, r, &req) {
			return
		}

		user, err := ctx.Logic.CreateUser(r.Context(), actor, req.Email, req.Password, req.Name, req.Role)
		if err != nil {
			respondErr(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, renderUser(user))
	}
}

// resetUserPassword replaces another tenant user's password.
//
// resetUserPassword 替换同租户另一名用户的密码。
func resetUserPassword(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var req types.ResetPasswordRequest
		if !decode(w, r, &req) {
			return
		}
		if err := ctx.Logic.ResetUserPassword(r.Context(), actor, pathvar.Vars(r)["id"], req.NewPassword); err != nil {
			respondErr(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// changeUserRole replaces another tenant user's role.
//
// changeUserRole 替换同租户另一名用户的角色。
func changeUserRole(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var req types.ChangeRoleRequest
		if !decode(w, r, &req) {
			return
		}
		if err := ctx.Logic.ChangeUserRole(r.Context(), actor, pathvar.Vars(r)["id"], req.Role); err != nil {
			respondErr(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// userLifecycleAction adapts a no-body target-user mutation.
//
// userLifecycleAction 适配一个无请求体的目标用户变更。
func userLifecycleAction(action func(context.Context, logic.Actor, string) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		if err := action(r.Context(), actor, pathvar.Vars(r)["id"]); err != nil {
			respondErr(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// -----------------------------------------------------------------------
// API keys
// -----------------------------------------------------------------------

// listAPIKeys returns the caller's tenant's keys.
//
// listAPIKeys 返回调用方所属租户的 key。
func listAPIKeys(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		query := r.URL.Query()
		page, err := ctx.Logic.ListAPIKeys(r.Context(), actor, listQuery(query), store.APIKeyFilter{
			Status: query.Get("status"),
			Query:  query.Get("q"),
		})
		if err != nil {
			respondErr(w, err)
			return
		}
		out := make([]types.APIKey, len(page.Items))
		for i, key := range page.Items {
			out[i] = renderAPIKey(key)
		}
		writeJSON(w, http.StatusOK, types.APIKeyListResponse{Items: out, NextCursor: page.NextCursor})
	}
}

// createAPIKey mints a key and returns its plaintext, once.
//
// createAPIKey 铸造一个 key，并返回它的明文，仅此一次。
func createAPIKey(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var req types.CreateAPIKeyRequest
		if !decode(w, r, &req) {
			return
		}

		created, err := ctx.Logic.CreateAPIKey(r.Context(), actor, req.Name, time.Duration(req.TTLSeconds)*time.Second)
		if err != nil {
			respondErr(w, err)
			return
		}
		// The plaintext leaves the process here and nowhere else. It is not
		// logged on the way out: this response is the one copy the requester
		// will ever see.
		//
		// 明文只在此处离开本进程，别无他处。它在离开时不会被记录日志：这个响应就是
		// 索取者能看到的唯一一份副本。
		writeJSON(w, http.StatusCreated, types.CreateAPIKeyResponse{
			Key:    created.Plaintext,
			APIKey: renderAPIKey(created.Key),
		})
	}
}

// revokeAPIKey revokes one of the caller's tenant's keys.
//
// revokeAPIKey 吊销调用方所属租户的一个 key。
func revokeAPIKey(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		keyID := pathvar.Vars(r)["id"]
		if keyID == "" {
			writeError(w, http.StatusBadRequest, "a key id is required")
			return
		}

		if err := ctx.Logic.RevokeAPIKey(r.Context(), actor, keyID); err != nil {
			respondErr(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// deleteAPIKey permanently removes one of the caller's tenant's keys.
//
// deleteAPIKey 永久删除调用方所属租户的一个 key。
func deleteAPIKey(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		keyID := pathvar.Vars(r)["id"]
		if keyID == "" {
			writeError(w, http.StatusBadRequest, "a key id is required")
			return
		}

		if err := ctx.Logic.DeleteAPIKey(r.Context(), actor, keyID); err != nil {
			respondErr(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// -----------------------------------------------------------------------
// Audit
// -----------------------------------------------------------------------

// listAudit returns the audit trail scoped by the authenticated tenant or
// platform session. Request parameters cannot select another scope.
//
// listAudit 返回由已认证的租户或平台会话限定范围的审计线索。
// 请求参数不能选择其他范围。
func listAudit(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		query := r.URL.Query()
		since, sinceOK := timeParam(query.Get("since"))
		until, untilOK := timeParam(query.Get("until"))
		if !sinceOK || !untilOK {
			writeError(w, http.StatusBadRequest, "since and until must be RFC 3339 timestamps")
			return
		}

		page, err := ctx.Logic.ListAudit(r.Context(), actor, listQuery(query), store.AuditFilter{
			Action:  query.Get("action"),
			ActorID: query.Get("actor_id"),
			Since:   since,
			Until:   until,
		})
		if err != nil {
			respondErr(w, err)
			return
		}
		out := make([]types.AuditEntry, len(page.Items))
		for i, entry := range page.Items {
			out[i] = types.AuditEntry{
				ID:        entry.ID,
				ActorID:   entry.ActorID,
				Action:    entry.Action,
				Target:    entry.Target,
				Detail:    entry.Detail,
				IP:        entry.IP,
				CreatedAt: entry.CreatedAt,
			}
		}
		writeJSON(w, http.StatusOK, types.AuditListResponse{Items: out, NextCursor: page.NextCursor})
	}
}

// -----------------------------------------------------------------------
// Job history (STATUS.md's J07)
// -----------------------------------------------------------------------

// listJobHistory returns one page of the caller's tenant's persisted job
// history. Unlike listJobs (the Fleet-backed live view further down, mounted
// only when a Gateway read path is configured), this reads the jobs table
// directly and therefore works regardless of Fleet configuration — a
// deployment with no operations console still gets to see what it ran.
//
// listJobHistory 返回调用方所属租户持久化 job 历史中的一页。与下面由 Fleet
// 支撑的实时视图 listJobs（只在配置了 Gateway 读取路径时才挂载）不同，这里
// 直接读 jobs 表，因此与 Fleet 是否配置无关——一个没有运维控制台的部署，依然
// 能看到自己跑过什么。
func listJobHistory(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		query := r.URL.Query()
		since, sinceOK := timeParam(query.Get("since"))
		until, untilOK := timeParam(query.Get("until"))
		if !sinceOK || !untilOK {
			writeError(w, http.StatusBadRequest, "since and until must be RFC 3339 timestamps")
			return
		}
		page, err := ctx.Logic.ListJobs(r.Context(), actor.TenantID, listQuery(query), store.JobFilter{
			State:      query.Get("state"),
			WorkflowID: query.Get("workflow_id"),
			Since:      since,
			Until:      until,
		})
		if err != nil {
			respondErr(w, err)
			return
		}
		out := make([]types.JobHistoryResponse, len(page.Items))
		for i, job := range page.Items {
			out[i] = renderJobHistory(job)
		}
		writeJSON(w, http.StatusOK, types.JobHistoryListResponse{Items: out, NextCursor: page.NextCursor})
	}
}

// getJobHistory returns one persisted job, scoped to the caller's tenant.
//
// getJobHistory 返回一个持久化 job，限定在调用方所属租户范围内。
func getJobHistory(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		jobID := pathvar.Vars(r)["id"]
		if jobID == "" {
			writeError(w, http.StatusBadRequest, "a job id is required")
			return
		}
		job, err := ctx.Logic.GetJob(r.Context(), actor.TenantID, jobID)
		if err != nil {
			respondErr(w, err)
			return
		}
		artifacts, err := ctx.Logic.ListJobArtifacts(r.Context(), actor.TenantID, jobID)
		if err != nil {
			respondErr(w, err)
			return
		}
		out := renderJobHistory(job)
		out.Artifacts = make([]types.JobArtifactResponse, len(artifacts))
		for i, a := range artifacts {
			out.Artifacts[i] = renderJobArtifact(a)
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// renderJobHistory converts a persisted job to the tenant-facing wire form,
// stripping the route binding JobResponse (the internal API's own
// rendering) carries. See types.JobHistoryResponse for why.
//
// renderJobHistory 把一个持久化 job 转换成面向租户的线上形式，剥离
// JobResponse（内部 API 自己的渲染）携带的路由绑定。为什么这样做，见
// types.JobHistoryResponse。
func renderJobHistory(j model.Job) types.JobHistoryResponse {
	return types.JobHistoryResponse{
		JobID:           j.ID,
		WorkflowID:      j.WorkflowID,
		WorkflowVersion: j.WorkflowVersion,
		State:           j.State,
		ErrorSummary:    j.ErrorSummary,
		CreatedAt:       j.CreatedAt,
		UpdatedAt:       j.UpdatedAt,
		TerminalAt:      j.TerminalAt,
	}
}

// listQuery reads the two paging parameters every list endpoint accepts.
//
// A limit that is not a number becomes zero, which the store reads as its
// default. That is deliberate: `?limit=abc` is a caller's mistake in a
// parameter that only bounds a page, and answering it with a default page is
// more useful than refusing the read. A limit above the cap is clamped by the
// store, not here, so one rule governs it.
//
// listQuery 读取每个列表端点都接受的那两个分页参数。
//
// 一个不是数字的 limit 会变成零，而 store 把零读作它的默认值。这是刻意的：`?limit=abc`
// 是调用方在一个只用于限制单页大小的参数上犯的错，用一页默认大小的数据作答，比拒绝这次
// 读取更有用。超过上限的 limit 由 store 截断而不是在这里截断，好让这条规则只有一处。
func listQuery(query url.Values) store.ListQuery {
	limit, _ := strconv.Atoi(query.Get("limit"))
	return store.ListQuery{Limit: limit, Cursor: query.Get("cursor")}
}

// timeParam reads an optional RFC 3339 bound. An absent parameter is the zero
// time, which means that end is unbounded; a malformed one is reported, not
// ignored, because silently dropping a time filter answers a different
// question than the one that was asked.
//
// timeParam 读取一个可选的 RFC 3339 边界。参数缺席即零值时间，表示该端不设边界；格式
// 错误则会被报出而不是被忽略，因为悄悄丢掉一个时间筛选，等于回答了一个与提问不同的问题。
func timeParam(raw string) (time.Time, bool) {
	if raw == "" {
		return time.Time{}, true
	}
	parsed, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, false
	}
	return parsed, true
}

// -----------------------------------------------------------------------
// Platform operators and node ops (STATUS.md's P01)
// -----------------------------------------------------------------------

// createPlatformOperator bootstraps a platform operator account. It is
// guarded by the bootstrap token, the same one createTenant uses: both are
// operations with no signed-in user behind them yet, and reusing the one
// secret that already means "you may create a foundational identity in this
// system out of band" avoids introducing a second one that means the same
// thing.
//
// createPlatformOperator 引导创建一个平台运维账户。它由 bootstrap token
// 守卫，与 createTenant 用的是同一个：两者都是背后尚无已登录用户的操作，
// 复用这一个已经代表「你可以带外创建本系统中一个基础身份」的密钥，好过
// 再引入一个含义相同的第二个。
func createPlatformOperator(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.CreatePlatformOperatorRequest
		if !decode(w, r, &req) {
			return
		}
		operator, err := ctx.Logic.CreatePlatformOperator(r.Context(), req.Email, req.Password, req.Name, clientIP(ctx, r))
		if err != nil {
			respondErr(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, renderPlatformOperator(operator))
	}
}

// createPlatformOperatorAs creates an operator on behalf of an authenticated
// platform operator.
//
// createPlatformOperatorAs 代表一名已认证的平台运维创建另一名运维。
func createPlatformOperatorAs(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var req types.CreatePlatformOperatorRequest
		if !decode(w, r, &req) {
			return
		}
		operator, err := ctx.Logic.CreatePlatformOperatorAs(r.Context(), actor, req.Email, req.Password, req.Name)
		if err != nil {
			respondErr(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, renderPlatformOperator(operator))
	}
}

// listPlatformOperators returns one filtered page of platform operators.
//
// listPlatformOperators 返回一页经过筛选的平台运维账户。
func listPlatformOperators(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		query := r.URL.Query()
		page, err := ctx.Logic.ListPlatformOperators(r.Context(), actor, listQuery(query), store.PlatformOperatorFilter{
			Status: query.Get("status"), Query: query.Get("q"),
		})
		if err != nil {
			respondErr(w, err)
			return
		}
		items := make([]types.PlatformOperator, len(page.Items))
		for i, operator := range page.Items {
			items[i] = renderPlatformOperator(operator)
		}
		writeJSON(w, http.StatusOK, types.PlatformOperatorListResponse{Items: items, NextCursor: page.NextCursor})
	}
}

// changeOwnPlatformPassword changes the current platform operator password.
//
// changeOwnPlatformPassword 修改当前平台运维的密码。
func changeOwnPlatformPassword(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var req types.ChangePasswordRequest
		if !decode(w, r, &req) {
			return
		}
		if err := ctx.Logic.ChangeOwnPlatformPassword(r.Context(), actor, req.CurrentPassword, req.NewPassword); err != nil {
			respondErr(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// resetPlatformOperatorPassword replaces another operator's password.
//
// resetPlatformOperatorPassword 替换另一名运维的密码。
func resetPlatformOperatorPassword(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var req types.ResetPasswordRequest
		if !decode(w, r, &req) {
			return
		}
		if err := ctx.Logic.ResetPlatformOperatorPassword(r.Context(), actor, pathvar.Vars(r)["id"], req.NewPassword); err != nil {
			respondErr(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// platformOperatorLifecycleAction adapts a no-body target-operator mutation.
//
// platformOperatorLifecycleAction 适配一个无请求体的目标运维账户变更。
func platformOperatorLifecycleAction(action func(context.Context, logic.Actor, string) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		if err := action(r.Context(), actor, pathvar.Vars(r)["id"]); err != nil {
			respondErr(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// -----------------------------------------------------------------------
// Alert rules (STATUS.md's P09/C29)
// -----------------------------------------------------------------------

// renderAlertRule converts one model.AlertRule into its wire form.
//
// renderAlertRule 把一条 model.AlertRule 转换成它的线上表示形式。
func renderAlertRule(r model.AlertRule) types.AlertRuleResponse {
	return types.AlertRuleResponse{
		ID: r.ID, Name: r.Name, Metric: r.Metric, Operator: r.Operator, Threshold: r.Threshold,
		ConsecutiveBuckets: r.ConsecutiveBuckets, WebhookURL: r.WebhookURL, Enabled: r.Enabled,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

// alertRuleParamsFrom converts one AlertRuleRequest into logic.CreateAlertRuleParams,
// which logic.UpdateAlertRuleParams is a type alias of — the same params shape
// serves both create and full-replace update.
//
// alertRuleParamsFrom 把一个 AlertRuleRequest 转换成 logic.CreateAlertRuleParams
// ——logic.UpdateAlertRuleParams 是它的类型别名，同一套参数形状同时服务创建与
// 整体替换式更新。
func alertRuleParamsFrom(req types.AlertRuleRequest) logic.CreateAlertRuleParams {
	return logic.CreateAlertRuleParams{
		Name: req.Name, Metric: req.Metric, Operator: req.Operator, Threshold: req.Threshold,
		ConsecutiveBuckets: req.ConsecutiveBuckets, WebhookURL: req.WebhookURL, Enabled: req.Enabled,
	}
}

// createAlertRule handles POST /operator/v1/alert-rules.
//
// createAlertRule 处理 POST /operator/v1/alert-rules。
func createAlertRule(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var req types.AlertRuleRequest
		if !decode(w, r, &req) {
			return
		}
		rule, err := ctx.Logic.CreateAlertRule(r.Context(), actor, alertRuleParamsFrom(req))
		if err != nil {
			respondErr(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, renderAlertRule(rule))
	}
}

// listAlertRules handles GET /operator/v1/alert-rules, optionally filtered by
// the ?enabled= query parameter.
//
// listAlertRules 处理 GET /operator/v1/alert-rules，可选按 ?enabled= 查询参数过滤。
func listAlertRules(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var filter store.AlertRuleFilter
		if v := r.URL.Query().Get("enabled"); v != "" {
			enabled := v == "true"
			filter.Enabled = &enabled
		}
		page, err := ctx.Logic.ListAlertRules(r.Context(), actor, listQuery(r.URL.Query()), filter)
		if err != nil {
			respondErr(w, err)
			return
		}
		out := make([]types.AlertRuleResponse, len(page.Items))
		for i, rule := range page.Items {
			out[i] = renderAlertRule(rule)
		}
		writeJSON(w, http.StatusOK, types.AlertRuleListResponse{Items: out, NextCursor: page.NextCursor})
	}
}

// getAlertRule handles GET /operator/v1/alert-rules/:id.
//
// getAlertRule 处理 GET /operator/v1/alert-rules/:id。
func getAlertRule(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		rule, err := ctx.Logic.GetAlertRule(r.Context(), actor, pathvar.Vars(r)["id"])
		if err != nil {
			respondErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, renderAlertRule(rule))
	}
}

// updateAlertRule handles PATCH /operator/v1/alert-rules/:id, a full-replace
// update — see store.AlertRuleUpdate's doc comment for why.
//
// updateAlertRule 处理 PATCH /operator/v1/alert-rules/:id，是一次整体替换式
// 更新——原因见 store.AlertRuleUpdate 的文档注释。
func updateAlertRule(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var req types.AlertRuleRequest
		if !decode(w, r, &req) {
			return
		}
		rule, err := ctx.Logic.UpdateAlertRule(r.Context(), actor, pathvar.Vars(r)["id"], alertRuleParamsFrom(req))
		if err != nil {
			respondErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, renderAlertRule(rule))
	}
}

// deleteAlertRule handles DELETE /operator/v1/alert-rules/:id.
//
// deleteAlertRule 处理 DELETE /operator/v1/alert-rules/:id。
func deleteAlertRule(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		if err := ctx.Logic.DeleteAlertRule(r.Context(), actor, pathvar.Vars(r)["id"]); err != nil {
			respondErr(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// listAlerts handles GET /operator/v1/alerts.
//
// listAlerts 处理 GET /operator/v1/alerts。
func listAlerts(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		query := r.URL.Query()
		since, sinceOK := timeParam(query.Get("since"))
		until, untilOK := timeParam(query.Get("until"))
		if !sinceOK || !untilOK {
			writeError(w, http.StatusBadRequest, "since and until must be RFC 3339 timestamps")
			return
		}
		page, err := ctx.Logic.ListAlertInstances(r.Context(), actor, listQuery(query), store.AlertInstanceFilter{
			Status: query.Get("status"), RuleID: query.Get("rule_id"), Since: since, Until: until,
		})
		if err != nil {
			respondErr(w, err)
			return
		}
		// Enrich with rule names in one pass — this table is small
		// (operator-authored rules), so a full ListEnabledAlertRules-style
		// fetch per response is cheap; here we fetch each referenced rule
		// once via a small id->name cache built as we go, avoiding a
		// second round trip per row without needing a JOIN this store
		// layer doesn't expose.
		//
		// 在一次遍历里补上规则名——这张表很小（运维手写的规则），所以像
		// ListEnabledAlertRules 那样整表抓取的代价可以忽略；这里按 id 建一个
		// 小缓存，每条被引用的规则只查一次，不需要这层 store 没提供的 JOIN，
		// 就能避免每一行都多发一次请求。
		names := map[string]string{}
		out := make([]types.AlertInstanceResponse, len(page.Items))
		for i, inst := range page.Items {
			name, ok := names[inst.RuleID]
			if !ok {
				if rule, err := ctx.Logic.GetAlertRule(r.Context(), actor, inst.RuleID); err == nil {
					name = rule.Name
				}
				names[inst.RuleID] = name
			}
			out[i] = renderAlertInstance(inst, name)
		}
		writeJSON(w, http.StatusOK, types.AlertInstanceListResponse{Items: out, NextCursor: page.NextCursor})
	}
}

// renderAlertInstance converts one model.AlertInstance into its wire form,
// with ruleName filled in by the caller (see listAlerts and
// acknowledgeAlert for the two ways that name is obtained).
//
// renderAlertInstance 把一条 model.AlertInstance 转换成它的线上表示形式，
// ruleName 由调用方填入（获取方式见 listAlerts 与 acknowledgeAlert 两处）。
func renderAlertInstance(a model.AlertInstance, ruleName string) types.AlertInstanceResponse {
	return types.AlertInstanceResponse{
		ID: a.ID, RuleID: a.RuleID, RuleName: ruleName, Status: a.Status, ValueAtFire: a.ValueAtFire,
		CreatedAt: a.CreatedAt, LastEvaluatedAt: a.LastEvaluatedAt, ResolvedAt: a.ResolvedAt,
		AcknowledgedBy: a.AcknowledgedBy, AcknowledgedAt: a.AcknowledgedAt,
		NotifyStatus: a.NotifyStatus, NotifyAttempts: a.NotifyAttempts,
	}
}

// acknowledgeAlert handles POST /operator/v1/alerts/:id/acknowledge.
//
// acknowledgeAlert 处理 POST /operator/v1/alerts/:id/acknowledge。
func acknowledgeAlert(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		instance, err := ctx.Logic.AcknowledgeAlert(r.Context(), actor, pathvar.Vars(r)["id"])
		if err != nil {
			respondErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, renderAlertInstance(instance, ""))
	}
}

// platformLogin authenticates a platform operator and issues a session
// token scoped to model.PlatformScope (requirePlatformSession checks it).
//
// platformLogin 认证一名平台运维并签发一个限定在 model.PlatformScope 范围内
// 的会话令牌（由 requirePlatformSession 校验）。
func platformLogin(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.LoginRequest
		if !decode(w, r, &req) {
			return
		}
		operator, err := ctx.Logic.PlatformAuthenticateCredentials(r.Context(), req.Email, req.Password)
		if err != nil {
			respondErr(w, err)
			return
		}
		sessionID := session.NewID()
		signed, expiry, err := ctx.Issuer.Issue(token.Claims{
			SessionID: sessionID,
			UserID:    operator.ID,
			TenantID:  model.PlatformScope,
			Role:      model.RolePlatformOperator,
		})
		if err != nil {
			respondErr(w, err)
			return
		}
		if err := ctx.Sessions.Create(r.Context(), session.Record{
			ID:        sessionID,
			Subject:   session.Subject{Kind: session.SubjectPlatformOperator, ID: operator.ID},
			TenantID:  model.PlatformScope,
			Role:      model.RolePlatformOperator,
			ExpiresAt: expiry,
		}); err != nil {
			respondSessionCreateErr(w, err)
			return
		}
		if err := ctx.Logic.RecordPlatformOperatorLogin(r.Context(), &operator, clientIP(ctx, r)); err != nil {
			_, _ = ctx.Sessions.Revoke(r.Context(), session.Subject{Kind: session.SubjectPlatformOperator, ID: operator.ID}, sessionID)
			respondErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, types.PlatformLoginResponse{
			Token:     signed,
			ExpiresAt: expiry,
			Operator:  renderPlatformOperator(operator),
		})
	}
}

// nodeOpsHandler builds a handler for one of the five node-ops write
// endpoints, all of which share the same shape: read the actor and the
// node_id, decode an empty body, call one Service method, answer 204.
//
// nodeOpsHandler 为五个节点操作写端点中的一个构造 handler，它们共用同一种
// 形状：读出 actor 与 node_id，解码一个空请求体，调用 Service 的一个方法，
// 应答 204。
func nodeOpsHandler(ctx *svc.ServiceContext, action func(context.Context, logic.Actor, string) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		nodeID := pathvar.Vars(r)["id"]
		if nodeID == "" {
			writeError(w, http.StatusBadRequest, "a node id is required")
			return
		}
		var req types.NodeOpsRequest
		if !decode(w, r, &req) {
			return
		}
		err := action(r.Context(), actor, nodeID)
		recordRegistryClientCall(ctx, err)
		if err != nil {
			respondErr(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// listNodeStates returns every node_id the Registry's identity ledger has
// an opinion about.
//
// listNodeStates 返回 Registry 身份账本里有记录的每一个 node_id。
func listNodeStates(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		states, err := ctx.Logic.ListNodeStates(r.Context(), actor)
		recordRegistryClientCall(ctx, err)
		if err != nil {
			respondErr(w, err)
			return
		}
		out := make([]types.NodeState, len(states))
		for i, st := range states {
			out[i] = types.NodeState{
				NodeID:          st.NodeID,
				PendingApproval: st.PendingApproval,
				Disabled:        st.Disabled,
				Maintenance:     st.Maintenance,
				FirstSeenAt:     st.FirstSeenAt,
				LastSeenAt:      st.LastSeenAt,
			}
		}
		writeJSON(w, http.StatusOK, types.ListNodeStatesResponse{Items: out})
	}
}

// -----------------------------------------------------------------------
// Operator: model-pull forwarding (STATUS.md's P2 model distribution
// subtask two, the control plane forwarding layer)
// -----------------------------------------------------------------------

// triggerModelPull asks node_id, wherever it is connected among the
// configured Gateway replicas, to start pulling names — the write half of
// forwarding STATUS.md's P2 model distribution subtask two.
//
// triggerModelPull 要求 node_id（无论它连在哪个已配置 Gateway 副本上）开始
// 拉取 names——转发 STATUS.md P2 模型分发子任务二的写入那一半。
func triggerModelPull(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		nodeID := pathvar.Vars(r)["id"]
		if nodeID == "" {
			writeError(w, http.StatusBadRequest, "a node id is required")
			return
		}
		var req types.ModelPullTriggerRequest
		if !decode(w, r, &req) {
			return
		}
		if len(req.Names) == 0 {
			writeError(w, http.StatusBadRequest, "names must not be empty")
			return
		}
		result, err := ctx.Logic.TriggerModelPull(r.Context(), actor, nodeID, req.Names)
		recordModelPullRouterCall(ctx, err)
		if err != nil {
			respondErr(w, err)
			return
		}
		writeJSON(w, http.StatusAccepted, types.ModelPullTriggerResponse{Replicas: renderModelPullReplicas(result.Replicas)})
	}
}

// modelPullStatus returns node_id's last-reported pull status from
// whichever configured Gateway replica currently holds its connection — the
// read half of forwarding STATUS.md's P2 model distribution subtask two.
//
// It calls ctx.ModelPullRouter directly rather than going through
// ctx.Logic, the same split Fleet's own listFleetNodes uses: a read has no
// audit entry and no actor-scoped rule beyond the session guard the route
// already carries — see logic.ModelPullRouter's doc comment for why.
//
// modelPullStatus 返回 node_id 最后上报的拉取状态，来自当前持有其连接的
// 那个已配置 Gateway 副本——转发 STATUS.md P2 模型分发子任务二的读取那一半。
//
// 它直接调用 ctx.ModelPullRouter 而不经过 ctx.Logic，与 Fleet 自己的
// listFleetNodes 是同一种切分：一次读取除了路由本身已经带着的会话守卫之外，
// 没有审计记录，也没有按行为人限定范围的规则——原因见 logic.ModelPullRouter
// 的文档注释。
func modelPullStatus(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		nodeID := pathvar.Vars(r)["id"]
		if nodeID == "" {
			writeError(w, http.StatusBadRequest, "a node id is required")
			return
		}
		result, err := ctx.ModelPullRouter.Status(r.Context(), nodeID)
		recordModelPullRouterCall(ctx, err)
		if err != nil {
			respondModelPullRouterErr(w, err)
			return
		}
		if !result.Connected {
			writeError(w, http.StatusNotFound, "not found")
			return
		}
		writeJSON(w, http.StatusOK, types.ModelPullStatusResponse{
			Pulls:    renderModelPullStatuses(result.Pulls),
			Replicas: renderModelPullReplicas(result.Replicas),
		})
	}
}

func renderModelPullReplicas(replicas []modelpullrouter.ReplicaStatus) []types.ModelPullReplicaStatus {
	out := make([]types.ModelPullReplicaStatus, len(replicas))
	for i, r := range replicas {
		out[i] = types.ModelPullReplicaStatus{Endpoint: r.Endpoint, Connected: r.Connected, Error: r.Error}
	}
	return out
}

func renderModelPullStatuses(pulls []modelpullrouter.PullStatus) []types.ModelPullStatus {
	out := make([]types.ModelPullStatus, len(pulls))
	for i, p := range pulls {
		out[i] = types.ModelPullStatus{
			Name:            p.Name,
			State:           p.State,
			BytesDownloaded: p.BytesDownloaded,
			BytesTotal:      p.BytesTotal,
			Reason:          p.Reason,
			UpdatedAt:       p.UpdatedAt,
		}
	}
	return out
}

// respondModelPullRouterErr handles a direct ctx.ModelPullRouter call's
// error — in practice only modelpullrouter.ErrDisabled, since the route
// this serves is mounted only when ctx.ModelPullRouter is configured (the
// same "no config, no route" rule respondFleetErr documents).
//
// respondModelPullRouterErr 处理一次直接 ctx.ModelPullRouter 调用的错误——
// 实践中只会是 modelpullrouter.ErrDisabled，因为本函数所服务的路由只在
// ctx.ModelPullRouter 已配置时才会挂载（respondFleetErr 文档所述的"没配置就
// 没有路由"同一规则）。
func respondModelPullRouterErr(w http.ResponseWriter, err error) {
	if errors.Is(err, modelpullrouter.ErrDisabled) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	writeError(w, http.StatusInternalServerError, "internal error")
}

// -----------------------------------------------------------------------
// Operator: ComfyUI Managed forwarding (STATUS.md's P2 ComfyUI Managed
// Docker deployment subtask two, the control plane forwarding layer)
// -----------------------------------------------------------------------

// triggerComfyUIManagedAction asks node_id, wherever it is connected among
// the configured Gateway replicas, to apply action to its one
// locally-declared Managed instance — the write half of forwarding
// STATUS.md's P2 ComfyUI Managed Docker deployment subtask two.
//
// triggerComfyUIManagedAction 要求 node_id（无论它连在哪个已配置 Gateway
// 副本上）对它本地已声明的那一个 Managed 实例施加 action——转发 STATUS.md
// P2 ComfyUI Managed Docker 部署子任务二的写入那一半。
func triggerComfyUIManagedAction(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		nodeID := pathvar.Vars(r)["id"]
		if nodeID == "" {
			writeError(w, http.StatusBadRequest, "a node id is required")
			return
		}
		var req types.ComfyUIManagedTriggerRequest
		if !decode(w, r, &req) {
			return
		}
		action, ok := parseComfyUIManagedAction(req.Action)
		if !ok {
			writeError(w, http.StatusBadRequest, `action must be one of "start", "stop", "restart"`)
			return
		}
		result, err := ctx.Logic.TriggerComfyUIManagedAction(r.Context(), actor, nodeID, action)
		recordComfyUIManagedRouterCall(ctx, err)
		if err != nil {
			respondErr(w, err)
			return
		}
		writeJSON(w, http.StatusAccepted, types.ComfyUIManagedTriggerResponse{Replicas: renderComfyUIManagedReplicas(result.Replicas)})
	}
}

// parseComfyUIManagedAction renders comfyuimanagedstatus.Action's closed
// vocabulary as the lowercase strings this endpoint accepts on the wire,
// mirroring comfyuimanagedapi's own parseAction.
func parseComfyUIManagedAction(s string) (comfyuimanagedstatus.Action, bool) {
	switch s {
	case "start":
		return comfyuimanagedstatus.ActionStart, true
	case "stop":
		return comfyuimanagedstatus.ActionStop, true
	case "restart":
		return comfyuimanagedstatus.ActionRestart, true
	default:
		return comfyuimanagedstatus.ActionUnspecified, false
	}
}

// installComfyUICustomNode asks node_id, wherever it is connected among the
// configured Gateway replicas, to install name into its one
// locally-declared Managed instance's custom-nodes directory — the write
// half of forwarding STATUS.md's P2 ComfyUI Managed Docker deployment
// subtask four, the same split triggerComfyUIManagedAction uses.
//
// installComfyUICustomNode 要求 node_id（无论它连在哪个已配置 Gateway 副本
// 上）把 name 安装进它本地已声明的那一个 Managed 实例的自定义节点目
// 录——转发 STATUS.md P2 ComfyUI Managed Docker 部署子任务四的写入那一
// 半，与 triggerComfyUIManagedAction 同一种切分。
func installComfyUICustomNode(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		nodeID := pathvar.Vars(r)["id"]
		if nodeID == "" {
			writeError(w, http.StatusBadRequest, "a node id is required")
			return
		}
		var req types.ComfyUIManagedCustomNodeInstallRequest
		if !decode(w, r, &req) {
			return
		}
		if req.Name == "" {
			writeError(w, http.StatusBadRequest, "name is required")
			return
		}
		result, err := ctx.Logic.InstallComfyUICustomNode(r.Context(), actor, nodeID, req.Name)
		recordComfyUIManagedRouterCall(ctx, err)
		if err != nil {
			respondErr(w, err)
			return
		}
		writeJSON(w, http.StatusAccepted, types.ComfyUIManagedTriggerResponse{Replicas: renderComfyUIManagedReplicas(result.Replicas)})
	}
}

// comfyUIManagedStatus returns node_id's last-reported Managed instance
// status from whichever configured Gateway replica currently holds its
// connection — the read half of forwarding STATUS.md's P2 ComfyUI Managed
// Docker deployment subtask two.
//
// It calls ctx.ComfyUIManagedRouter directly rather than going through
// ctx.Logic, the same split modelPullStatus uses.
//
// comfyUIManagedStatus 返回 node_id 最后上报的 Managed 实例状态，来自当前
// 持有其连接的那个已配置 Gateway 副本——转发 STATUS.md P2 ComfyUI Managed
// Docker 部署子任务二的读取那一半。
//
// 它直接调用 ctx.ComfyUIManagedRouter 而不经过 ctx.Logic，与
// modelPullStatus 是同一种切分。
func comfyUIManagedStatus(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		nodeID := pathvar.Vars(r)["id"]
		if nodeID == "" {
			writeError(w, http.StatusBadRequest, "a node id is required")
			return
		}
		result, err := ctx.ComfyUIManagedRouter.Status(r.Context(), nodeID)
		recordComfyUIManagedRouterCall(ctx, err)
		if err != nil {
			respondComfyUIManagedRouterErr(w, err)
			return
		}
		if !result.Connected {
			writeError(w, http.StatusNotFound, "not found")
			return
		}
		writeJSON(w, http.StatusOK, types.ComfyUIManagedStatusResponse{
			Instances: renderComfyUIManagedInstances(result.Instances),
			Replicas:  renderComfyUIManagedReplicas(result.Replicas),
		})
	}
}

func renderComfyUIManagedReplicas(replicas []comfyuimanagedrouter.ReplicaStatus) []types.ComfyUIManagedReplicaStatus {
	out := make([]types.ComfyUIManagedReplicaStatus, len(replicas))
	for i, r := range replicas {
		out[i] = types.ComfyUIManagedReplicaStatus{Endpoint: r.Endpoint, Connected: r.Connected, Error: r.Error}
	}
	return out
}

func renderComfyUIManagedInstances(instances []comfyuimanagedrouter.InstanceStatus) []types.ComfyUIManagedInstanceStatus {
	out := make([]types.ComfyUIManagedInstanceStatus, len(instances))
	for i, inst := range instances {
		out[i] = types.ComfyUIManagedInstanceStatus{
			ContainerName: inst.ContainerName,
			State:         inst.State,
			UpdatedAt:     inst.UpdatedAt,
			CustomNodes:   renderComfyUIManagedCustomNodes(inst.CustomNodes),
		}
	}
	return out
}

func renderComfyUIManagedCustomNodes(nodes []comfyuimanagedrouter.CustomNodeStatus) []types.ComfyUIManagedCustomNode {
	if len(nodes) == 0 {
		return nil
	}
	out := make([]types.ComfyUIManagedCustomNode, len(nodes))
	for i, n := range nodes {
		out[i] = types.ComfyUIManagedCustomNode{Name: n.Name, Version: n.Version}
	}
	return out
}

// respondComfyUIManagedRouterErr handles a direct ctx.ComfyUIManagedRouter
// call's error, mirroring respondModelPullRouterErr.
//
// respondComfyUIManagedRouterErr 处理一次直接 ctx.ComfyUIManagedRouter
// 调用的错误，与 respondModelPullRouterErr 一致。
func respondComfyUIManagedRouterErr(w http.ResponseWriter, err error) {
	if errors.Is(err, comfyuimanagedrouter.ErrDisabled) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	writeError(w, http.StatusInternalServerError, "internal error")
}

// renderPlatformOperator converts a stored platform operator to its wire
// form. The digest has no field to land in, mirroring renderUser.
//
// renderPlatformOperator 把存储的平台运维账户转换成线上形式。摘要没有可以
// 落脚的字段，与 renderUser 一致。
func renderPlatformOperator(operator model.PlatformOperator) types.PlatformOperator {
	return types.PlatformOperator{
		ID:          operator.ID,
		Email:       operator.Email,
		Name:        operator.Name,
		Status:      operator.Status,
		LastLoginAt: operator.LastLoginAt,
		CreatedAt:   operator.CreatedAt,
	}
}

// -----------------------------------------------------------------------
// Operator: the fleet inventory
// -----------------------------------------------------------------------

// listFleetNodes returns every node the configured Gateway replicas report.
//
// It serves the fleet package's own types rather than a copy in this package.
// Those structs already carry the JSON tags that are the contract — they have
// to, because the aggregation reads the same shape from the Gateway — and a
// second declaration here would be a second thing to keep in step with it.
//
// The optional gateway selector reads one configured replica's own observations.
// There is no tenant dimension on a node; this endpoint requires a platform session.
//
// listFleetNodes 返回已配置的各 Gateway 副本所报告的全部节点。
//
// 它直接提供 fleet 包自己的类型，而不是本包里的一份副本。那些结构体本来就带着构成契约
// 的 JSON 标签——它们必须带，因为聚合正是从 Gateway 读取同一种形状——在这里再声明一遍，
// 只会多出一样需要与之保持同步的东西。
//
// 可选的 gateway 选择值仅读取一个已配置副本自己的观测。
// 节点没有租户维度，因此本端点要求平台会话。
func listFleetNodes(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var snapshot fleet.Snapshot
		var err error
		if gateway := r.URL.Query().Get("gateway"); gateway != "" {
			snapshot, err = ctx.Fleet.GatewayNodes(r.Context(), gateway)
		} else {
			snapshot, err = ctx.Fleet.Nodes(r.Context())
		}
		recordFleetCall(ctx, err)
		if err != nil {
			respondFleetErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, snapshot)
	}
}

// listFleetModels returns the same read, seen as a model catalog.
//
// listFleetModels 返回同一次读取，以模型目录的视角呈现。
func listFleetModels(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		catalog, err := ctx.Fleet.Models(r.Context())
		recordFleetCall(ctx, err)
		if err != nil {
			respondFleetErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, catalog)
	}
}

// listWorkflows returns the workflow menu to a signed-in tenant user.
//
// The catalogue is not the same for every tenant since P03: a template
// published with a tenant allow list (workflowview.Template.VisibleTenantIDs)
// is filtered out here for every tenant not on it, before this response ever
// leaves the control plane. This is on the session-guarded API because it is
// what a caller needs in order to submit a run at all. What it does not carry
// is the graph, which never leaves the Gateway; see common/workflowview.
//
// Filtering here is a convenience for the menu, not the security boundary:
// the Gateway itself refuses a run against a template invisible to the
// submitting tenant (see httpapi.submitRun), independent of whether this
// listing agrees.
//
// listWorkflows 把工作流菜单返回给已登录的租户用户。
//
// 自 P03 起，这份目录对每个租户不再相同：一个带租户允许列表发布的模板
// （workflowview.Template.VisibleTenantIDs），会在这个响应离开控制面之前，为不在
// 列表上的每个租户过滤掉。它放在由会话守卫的 API 上，因为那是调用方提交一次运行所
// 必需的东西。它不携带的是图，图从不离开 Gateway；见 common/workflowview。
//
// 这里的过滤只是菜单的便利，不是安全边界：Gateway 自己会拒绝对提交租户不可见的
// 模板发起运行（见 httpapi.submitRun），与这份列表是否一致无关。
func listWorkflows(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		catalogue, err := ctx.Fleet.Workflows(r.Context())
		recordFleetCall(ctx, err)
		if err != nil {
			respondFleetErr(w, err)
			return
		}
		visible := make([]fleet.Workflow, 0, len(catalogue.Templates))
		for _, template := range catalogue.Templates {
			if len(template.VisibleTenantIDs) == 0 || slices.Contains(template.VisibleTenantIDs, actor.TenantID) {
				visible = append(visible, template)
			}
		}
		catalogue.Templates = visible
		// A tenant is shown the menu, not the fleet. Both the per-template
		// replica list and the per-replica status carry replica ids and the
		// configured endpoints — internal hostnames and ports — and this
		// response is on its way to a tenant's browser. What survives is
		// Partial, which is the part a tenant can act on: the list may be
		// incomplete.
		//
		// 租户看到的是菜单，不是机群。逐模板的副本列表与逐副本的状态都携带副本 id 与
		// 配置的 endpoint——内部主机名与端口——而这个响应正在前往租户的浏览器。留下来的
		// 是 Partial，那是租户能据以行动的部分：这份列表可能不完整。
		catalogue.Replicas = nil
		for i := range catalogue.Templates {
			catalogue.Templates[i].Replicas = nil
		}
		writeJSON(w, http.StatusOK, catalogue)
	}
}

// listOperatorWorkflows returns the same catalogue with the rollout visible.
//
// listOperatorWorkflows 返回同一份目录，但发布状态可见。
func listOperatorWorkflows(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		catalogue, err := ctx.Fleet.Workflows(r.Context())
		recordFleetCall(ctx, err)
		if err != nil {
			respondFleetErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, catalogue)
	}
}

// listJobs returns the caller's own tenant's current runs.
//
// The tenant comes from the session and is passed down to each replica, so
// the filtering happens in the job table rather than here. This is a live
// view: the Gateway's job table is in memory, bounded and per replica, and the
// response says so through Truncated and Partial rather than leaving a short
// list to be read as a quiet week.
//
// listJobs 返回调用方自己所属租户当前的运行。
//
// 租户来自会话，并被向下传给每个副本，因此过滤发生在 job 表里而不是这里。这是一个实时
// 视图：Gateway 的 job 表位于内存、有上限、且每副本各自持有，响应通过 Truncated 与
// Partial 说明这一点，而不是任由一份短列表被读成「这一周很清闲」。
func listJobs(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		view, err := ctx.Fleet.Jobs(r.Context(), actor.TenantID)
		if err != nil {
			respondFleetErr(w, err)
			return
		}
		// Where a run is held is not a tenant's answer, by the same reasoning
		// that keeps the node inventory off this API: a replica id and a
		// configured endpoint are infrastructure identity. Partial and
		// Truncated survive because they are what stop the list from being
		// read as complete.
		//
		// 一次运行被谁持有不是租户的答案，理由与把节点清单挡在本 API 之外的相同：副本
		// id 与配置的 endpoint 都属于基础设施身份。Partial 与 Truncated 保留下来，
		// 因为它们正是阻止这份列表被读成「完整」的东西。
		view.Replicas = nil
		for i := range view.Jobs {
			view.Jobs[i].Replica = ""
		}
		writeJSON(w, http.StatusOK, view)
	}
}

// respondFleetErr maps an aggregation failure. A replica that did not answer
// is not one of these — that is a partial success, and it is reported inside
// the document rather than as a status code, because the nodes that did answer
// are still worth showing.
//
// respondFleetErr 映射一次聚合失败。某个副本没有作答不属于这里的情形——那是部分成功，
// 它在文档内部报告而不是用状态码报告，因为已经作答的那些节点依然值得展示。
func respondFleetErr(w http.ResponseWriter, err error) {
	if errors.Is(err, fleet.ErrDisabled) || errors.Is(err, fleet.ErrUnknownGateway) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	writeError(w, http.StatusInternalServerError, "internal error")
}

// -----------------------------------------------------------------------
// Internal: the Gateway's verification
// -----------------------------------------------------------------------

// verifyKey resolves a key hash to a tenant, for the Gateway.
//
// It reads the cache first and writes it on a miss, so the inference request
// path costs a Redis round trip rather than a PostgreSQL one. A verification
// failure returns 404 rather than 401: the Gateway is authenticated here — the
// key it is asking about is not, and conflating the two would make an
// unauthorized Gateway look like an unknown key.
//
// verifyKey 为 Gateway 把一个 key 哈希解析成一个租户。
//
// 它先读缓存、未命中时回写，这样推理请求路径付出的是一次 Redis 往返而不是一次
// PostgreSQL 往返。校验失败返回 404 而不是 401：Gateway 在这里是已认证的——未通过认证
// 的是它所询问的那个 key，把两者混为一谈会让「未授权的 Gateway」看起来像「未知的 key」。
func verifyKey(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.VerifyRequest
		if !decode(w, r, &req) {
			return
		}

		cached, ok, generation := ctx.Cache.Get(r.Context(), req.Hash)
		if ok && cached.Nodes != nil && cached.Nodes.DefaultDeny {
			writeJSON(w, http.StatusOK, renderVerification(cached))
			return
		}

		verification, err := ctx.Logic.VerifyKeyHash(r.Context(), req.Hash)
		if err != nil {
			respondErr(w, err)
			return
		}
		ctx.Cache.Put(r.Context(), req.Hash, verification, generation)
		writeJSON(w, http.StatusOK, renderVerification(verification))
	}
}

// verifySession handles POST /internal/v1/sessions/verify: a Gateway asking
// whether a Studio caller's Console session is live, and what its tenant may
// consume. It applies requireSession's checks — signature, tenant scope and
// the live Redis session — then the same tenant verification an API key gets.
// Every rejection is the same 404, as with verifyKey; a session store outage
// is 503 so the Gateway answers 503 rather than signing the user out.
//
// verifySession 处理 POST /internal/v1/sessions/verify：Gateway 询问一个 Studio
// 调用方的 Console 会话是否有效，以及它的租户能消费什么。它执行与 requireSession
// 相同的检查——签名、租户范围与 Redis 中的有效会话——再做与 API Key 相同的租户校验。
// 与 verifyKey 一样，所有拒绝都是同一个 404；会话存储故障返回 503，使 Gateway 回答
// 503 而不是把用户登出。
func verifySession(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.SessionVerifyRequest
		if !decode(w, r, &req) {
			return
		}
		claims, err := ctx.Issuer.Parse(req.Token)
		if err != nil || claims.TenantID == model.PlatformScope {
			respondErr(w, logic.ErrNotFound)
			return
		}
		if ctx.Sessions == nil {
			respondErr(w, logic.ErrUnavailable)
			return
		}
		err = ctx.Sessions.Validate(r.Context(), claims.SessionID, session.Subject{Kind: session.SubjectTenantUser, ID: claims.UserID}, claims.TenantID, claims.Role)
		switch {
		case errors.Is(err, session.ErrUnavailable):
			respondErr(w, logic.ErrUnavailable)
			return
		case err != nil:
			respondErr(w, logic.ErrNotFound)
			return
		}
		verification, err := ctx.Logic.VerifyTenant(r.Context(), claims.TenantID)
		if err != nil {
			respondErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, types.SessionVerifyResponse{
			VerifyResponse: renderVerification(verification),
			UserID:         claims.UserID,
			Role:           claims.Role,
		})
	}
}

// renderVerification writes a verification in the Gateway's wire form, where
// an unrestricted model policy is two absent lists rather than a null.
//
// renderVerification 把一次校验结果写成 Gateway 的线上形式：不受限制的模型授权表现
// 为两份缺席的列表，而不是 null。
func renderVerification(verification logic.Verification) types.VerifyResponse {
	out := types.VerifyResponse{TenantID: verification.TenantID, KeyID: verification.KeyID, Limits: verification.Limits, BillingBlocked: verification.BillingBlocked, ClaudePromptCacheTTL: verification.ClaudePromptCacheTTL}
	if verification.Models != nil {
		out.Models = *verification.Models
	}
	if verification.Nodes != nil {
		out.Nodes = *verification.Nodes
	}
	if verification.Accounts != nil {
		out.Accounts = *verification.Accounts
	}
	return out
}

// -----------------------------------------------------------------------
// Internal: Job persistence (STATUS.md's J04)
// -----------------------------------------------------------------------

// createJob handles POST /internal/v1/jobs: a Gateway replica reporting a
// run it just submitted. See the ControlPlane README's 「Job 持久化契约」 for
// why this call must never be on the inference request's own critical path
// — that discipline belongs to the Gateway-side client (STATUS.md's J04)
// and the caller of it (J05), not to this handler, which only does the
// write it is asked to do.
//
// createJob 处理 POST /internal/v1/jobs：一个 Gateway 副本报告它刚提交的一次
// 运行。为什么这次调用绝不能出现在推理请求自己的关键路径上，见 ControlPlane
// README「Job 持久化契约」——那份纪律属于 Gateway 侧的客户端（STATUS.md 的
// J04）与调用它的那一方（J05），不属于这个只负责完成被要求的写入的 handler。
func createJob(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.CreateJobRequest
		if !decode(w, r, &req) {
			return
		}
		job, err := ctx.Logic.CreateJob(r.Context(), logic.CreateJobParams{
			JobID:           req.JobID,
			TenantID:        req.TenantID,
			WorkflowID:      req.WorkflowID,
			WorkflowVersion: req.WorkflowVersion,
			NodeID:          req.NodeID,
			RuntimeID:       req.RuntimeID,
			BackendRunID:    req.BackendRunID,
			State:           req.State,
			ObservedSeq:     req.ObservedSeq,
		})
		if err != nil {
			respondErr(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, renderJob(job))
	}
}

// MaxRequestLogsBodyBytes bounds the body of POST /internal/v1/requestlogs.
// A regular Gateway batch of 500 records fits under this limit. The Gateway
// request log client splits batches when their encoded size exceeds it.
//
// MaxRequestLogsBodyBytes 限定 POST /internal/v1/requestlogs 请求体的大小。
// Gateway 的常规 500 条记录批次在此上限内。编码后超出上限的批次由 Gateway 请求日志客户端拆分。
const MaxRequestLogsBodyBytes = 256 << 10

// decodeRequestLogs allows a bounded batch of request-log records — see
// MaxRequestLogsBodyBytes for why this endpoint needs a larger limit than
// the package's shared decode.
//
// decodeRequestLogs 接受一批有界的请求日志记录——为什么本端点需要一个比本包
// 共用 decode 更大的上限，见 MaxRequestLogsBodyBytes。
func decodeRequestLogs(w http.ResponseWriter, r *http.Request, out any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, MaxRequestLogsBodyBytes)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "request log batch exceeds limit")
		} else {
			writeError(w, http.StatusBadRequest, "the request body is not valid JSON for this endpoint")
		}
		return false
	}
	return true
}

// createRequestLogs handles POST /internal/v1/requestlogs: a Gateway
// replica reports a batch of authenticated front-door requests it just
// finished serving. Like createJob, this call must never sit on an
// inference request's own critical path — that discipline belongs to the
// Gateway's own bounded background pusher, not to this handler, which only
// does the write it is asked to do.
//
// createRequestLogs 处理 POST /internal/v1/requestlogs：一个 Gateway 副本
// 报告一批它刚服务完的、已通过鉴权的前门请求。与 createJob 一样，这次调用
// 绝不能出现在推理请求自己的关键路径上——那份纪律属于 Gateway 自己的有界
// 后台推送器，不属于这个只负责完成被要求的写入的 handler。
func createRequestLogs(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.CreateRequestLogsRequest
		if !decodeRequestLogs(w, r, &req) {
			return
		}
		batch := make([]logic.CreateRequestLogParams, len(req.Records))
		for i, rec := range req.Records {
			batch[i] = logic.CreateRequestLogParams{
				RequestID: rec.RequestID, TenantID: rec.TenantID, KeyDisplay: rec.KeyDisplay,
				Endpoint: rec.Endpoint, StatusCode: rec.StatusCode, Outcome: rec.Outcome,
				DurationMS: rec.DurationMS, QueueWaitMS: rec.QueueWaitMS, ClaudeCLIMS: rec.ClaudeCLIMS, CreatedAt: rec.CreatedAt,
				Model: rec.Model, ErrorCode: rec.ErrorCode, ErrorMessage: rec.ErrorMessage, ErrorDetail: rec.ErrorDetail,
			}
		}
		accepted, err := ctx.Logic.CreateRequestLogs(r.Context(), batch)
		if err != nil {
			respondErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, types.CreateRequestLogsResponse{Accepted: accepted})
	}
}

// renderRequestLog converts a persisted request record to its wire form.
// includeTenant is false on the tenant-scoped endpoint, where the tenant is
// already implied by the caller's own session and repeating it on every row
// would be noise, not information. It is true only on the operator endpoint,
// which is also the only one shown ErrorDetail.
//
// renderRequestLog 把一条持久化的请求记录转换成线上形式。includeTenant 在
// 按租户限定的端点上为 false——那里租户已经由调用方自己的会话隐含，在每一行
// 上重复它是噪音，不是信息。它只在运维端点上为 true，ErrorDetail 也只在那里显示。
func renderRequestLog(r model.RequestLog, includeTenant bool) types.RequestLogResponse {
	out := types.RequestLogResponse{
		RequestID: r.ID, KeyDisplay: r.KeyDisplay, Endpoint: r.Endpoint,
		StatusCode: r.StatusCode, Outcome: r.Outcome, DurationMS: r.DurationMS, CreatedAt: r.CreatedAt,
		Model: r.Model, ErrorCode: r.ErrorCode, ErrorMessage: r.ErrorMessage,
	}
	if includeTenant {
		out.TenantID = r.TenantID
		out.QueueWaitMS = r.QueueWaitMS
		out.ClaudeCLIMS = r.ClaudeCLIMS
		out.ErrorDetail = r.ErrorDetail
	}
	return out
}

// requestLogFilterFrom reads the query parameters both search endpoints
// share.
//
// requestLogFilterFrom 读取两个检索端点共用的查询参数。
func requestLogFilterFrom(query url.Values) (store.RequestLogFilter, bool) {
	since, sinceOK := timeParam(query.Get("since"))
	until, untilOK := timeParam(query.Get("until"))
	if !sinceOK || !untilOK {
		return store.RequestLogFilter{}, false
	}
	return store.RequestLogFilter{
		RequestID: query.Get("request_id"),
		Outcome:   query.Get("status"),
		Since:     since,
		Until:     until,
	}, true
}

// listRequestLogsTenant handles GET /admin/v1/requests, scoped to the
// caller's own tenant — STATUS.md's P09/C28 tenant self-service view.
//
// listRequestLogsTenant 处理 GET /admin/v1/requests，限定在调用方自己的
// 租户范围内——STATUS.md P09/C28 的租户自助视角。
func listRequestLogsTenant(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		filter, ok := requestLogFilterFrom(r.URL.Query())
		if !ok {
			writeError(w, http.StatusBadRequest, "since and until must be RFC 3339 timestamps")
			return
		}
		filter.TenantID = actor.TenantID
		page, err := ctx.Logic.ListRequestLogs(r.Context(), listQuery(r.URL.Query()), filter)
		if err != nil {
			respondErr(w, err)
			return
		}
		out := make([]types.RequestLogResponse, len(page.Items))
		for i, rec := range page.Items {
			out[i] = renderRequestLog(rec, false)
		}
		writeJSON(w, http.StatusOK, types.RequestLogListResponse{Items: out, NextCursor: page.NextCursor})
	}
}

// listRequestLogsOperator handles GET /operator/v1/requests — STATUS.md's
// P09/C28 platform cross-tenant view. An absent tenant_id searches every
// tenant; a present one narrows to it, the same optional-scope shape
// listActiveJobsForRoute already has no equivalent of on the tenant side,
// because only the platform surface is trusted to ask for everything at
// once.
//
// listRequestLogsOperator 处理 GET /operator/v1/requests——STATUS.md
// P09/C28 的平台跨租户视角。缺席的 tenant_id 会检索每一个租户；给出时则
// 收窄到该租户。这种可选范围的形状，租户一侧没有对应物，因为只有平台入口
// 才被信任可以一次性检索全部租户。
func listRequestLogsOperator(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		filter, ok := requestLogFilterFrom(query)
		if !ok {
			writeError(w, http.StatusBadRequest, "since and until must be RFC 3339 timestamps")
			return
		}
		filter.TenantID = query.Get("tenant_id")
		filter.Model = query.Get("model")
		page, err := ctx.Logic.ListRequestLogs(r.Context(), listQuery(query), filter)
		if err != nil {
			respondErr(w, err)
			return
		}
		out := make([]types.RequestLogResponse, len(page.Items))
		for i, rec := range page.Items {
			out[i] = renderRequestLog(rec, true)
		}
		writeJSON(w, http.StatusOK, types.RequestLogListResponse{Items: out, NextCursor: page.NextCursor})
	}
}

// MaxUsageRecordsBodyBytes bounds the body of POST /internal/v1/usagerecords.
// It is sized for a full Gateway batch (500 records) at the worst case
// common/pricing allows per record — 32 details with 64-byte meter names and
// 8 attributes, about 4 KB — which comes to about 2 MB; a typical batch is
// well under 300 KB. A batch over the limit is refused and the Gateway drops
// it, so the limit must cover the worst case rather than the usual one. It
// keeps its own value rather than aliasing MaxRequestLogsBodyBytes so the
// two batches' sizes can be tuned independently.
//
// MaxUsageRecordsBodyBytes 限定 POST /internal/v1/usagerecords 请求体的大小。它按
// 一整批 Gateway 记录（500 条）在 common/pricing 允许的单条最坏情况下定量——32 个明细、
// 计量项名称 64 字节、外加 8 个属性，每条约 4 KB——合计约 2 MB；一般的批次远低于
// 300 KB。超过上限的批次会被拒绝并被 Gateway 丢弃，因此上限必须覆盖最坏情况而不是
// 一般情况。这里保留自己的取值而不是别名 MaxRequestLogsBodyBytes，好让两个批次的大小
// 能够独立调整。
const MaxUsageRecordsBodyBytes = 4 << 20

// decodeUsageRecords allows a bounded batch of usage records — mirroring
// decodeRequestLogs exactly, for the same reason (see
// MaxUsageRecordsBodyBytes).
//
// decodeUsageRecords 接受一批有界的用量记录——与 decodeRequestLogs 完全
// 对应，理由相同（见 MaxUsageRecordsBodyBytes）。
func decodeUsageRecords(w http.ResponseWriter, r *http.Request, out any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, MaxUsageRecordsBodyBytes)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "usage record batch exceeds limit")
		} else {
			writeError(w, http.StatusBadRequest, "the request body is not valid JSON for this endpoint")
		}
		return false
	}
	return true
}

// createUsageRecords handles POST /internal/v1/usagerecords: a Gateway
// replica reports a batch of billable requests' token usage it just
// finished serving, per STATUS.md's P2 usage ledger. Like createRequestLogs,
// this call must never sit on an inference request's own critical path —
// that discipline belongs to the Gateway's own bounded background pusher,
// not to this handler, which only does the write it is asked to do.
//
// createUsageRecords 处理 POST /internal/v1/usagerecords：一个 Gateway 副本
// 报告一批它刚服务完的、可计费请求的 token 用量，对应 STATUS.md 的 P2 用量
// 账本。与 createRequestLogs 一样，这次调用绝不能出现在推理请求自己的关键
// 路径上——那份纪律属于 Gateway 自己的有界后台推送器，不属于这个只负责完成
// 被要求的写入的 handler。
func createUsageRecords(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.CreateUsageRecordsRequest
		if !decodeUsageRecords(w, r, &req) {
			return
		}
		batch := make([]logic.CreateUsageRecordParams, len(req.Records))
		for i, rec := range req.Records {
			batch[i] = logic.CreateUsageRecordParams{
				RequestID: rec.RequestID, TenantID: rec.TenantID, Model: rec.Model, Endpoint: rec.Endpoint,
				PromptTokens: rec.PromptTokens, CompletionTokens: rec.CompletionTokens, TotalTokens: rec.TotalTokens,
				CreatedAt: rec.CreatedAt, NodeID: rec.NodeID,
				ClaudeAgentID: rec.ClaudeAgentID, CachePrefix: rec.CachePrefix, KeyID: rec.KeyID, UserID: rec.UserID,
				Details: rec.Details, Attributes: rec.Attributes,
			}
		}
		accepted, err := ctx.Logic.CreateUsageRecords(r.Context(), batch)
		if err != nil {
			respondErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, types.CreateUsageRecordsResponse{Accepted: accepted})
	}
}

// usageSummaryFilterFrom reads the query parameters both settlement
// endpoints share.
//
// usageSummaryFilterFrom 读取两个结算端点共用的查询参数。
func usageSummaryFilterFrom(query url.Values) (store.UsageRecordFilter, bool) {
	since, sinceOK := timeParam(query.Get("since"))
	until, untilOK := timeParam(query.Get("until"))
	groupBy := query.Get("group_by")
	if !sinceOK || !untilOK || (groupBy != "" && groupBy != "model" && groupBy != "key") {
		return store.UsageRecordFilter{}, false
	}
	return store.UsageRecordFilter{Since: since, Until: until, ByKey: groupBy == "key"}, true
}

// renderUsageSummary converts one aggregated group to its wire form.
// includeTenant is false on the tenant-scoped endpoint, the same convention
// renderRequestLog already follows.
//
// renderUsageSummary 把一个聚合分组转换成线上形式。includeTenant 在按租户
// 限定的端点上为 false，与 renderRequestLog 已经遵循的同一种约定。
func renderUsageSummary(u store.UsageSummary, includeTenant, costs bool) types.UsageSummaryEntryResponse {
	out := types.UsageSummaryEntryResponse{
		UserID: u.UserID, KeyID: u.KeyID,
		Model: u.Model, PromptTokens: u.PromptTokens, CompletionTokens: u.CompletionTokens,
		TotalTokens: u.TotalTokens, RequestCount: u.RequestCount,
		CacheReadTokens: u.CacheReadTokens, CacheWriteTokens: u.CacheWriteTokens,
	}
	if includeTenant {
		out.TenantID = u.TenantID
		out.CacheSamples = u.CacheSamples
		out.SystemChanges = u.SystemChanges
		out.ToolChanges = u.ToolChanges
		out.HistoryChanges = u.HistoryChanges
		out.ColdPrefixes = u.ColdPrefixes
		if costs && u.SavingsRequests > 0 {
			out.SavingsRequests = u.SavingsRequests
			out.CacheSavingsMicro = int64Ptr(u.CacheSavingsMicro)
			out.CacheMissCostMicro = int64Ptr(u.CacheMissCostMicro)
		}
		if costs && u.CostedRequests > 0 {
			out.CostedRequests = u.CostedRequests
			out.UpstreamCostMicro = int64Ptr(u.UpstreamCostMicro)
			out.GrossProfitMicro = int64Ptr(u.MatchedRevenueMicro - u.UpstreamCostMicro)
		}
	}
	if u.KeyID != "" && !u.LastUsedAt.IsZero() {
		out.LastUsedAt = &u.LastUsedAt
	}
	if costs {
		out.CostMicro = int64Ptr(u.CostMicro)
	}
	return out
}

// summarizeUsageTenant handles GET /admin/v1/usage/summary, scoped to the
// caller's own tenant — STATUS.md's P2 usage ledger tenant self-service
// settlement view.
//
// summarizeUsageTenant 处理 GET /admin/v1/usage/summary，限定在调用方自己
// 的租户范围内——STATUS.md P2 用量账本的租户自助结算视角。
func summarizeUsageTenant(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		filter, ok := usageSummaryFilterFrom(r.URL.Query())
		if !ok {
			writeError(w, http.StatusBadRequest, "since and until must be RFC 3339 timestamps, and group_by must be model or key")
			return
		}
		filter.TenantID = actor.TenantID
		summary, err := ctx.Logic.SummarizeUsage(r.Context(), filter)
		if err != nil {
			respondErr(w, err)
			return
		}
		out := make([]types.UsageSummaryEntryResponse, len(summary))
		for i, u := range summary {
			out[i] = renderUsageSummary(u, false, ctx.Logic.UsageCostsVisible())
		}
		writeJSON(w, http.StatusOK, types.UsageSummaryResponse{Items: out})
	}
}

// summarizeUsageOperator handles GET /operator/v1/usage/summary —
// STATUS.md's P2 usage ledger platform cross-tenant settlement view. An
// absent tenant_id summarizes every tenant; a present one narrows to it —
// the same optional-scope shape listRequestLogsOperator already has.
//
// summarizeUsageOperator 处理 GET /operator/v1/usage/summary——STATUS.md
// P2 用量账本的平台跨租户结算视角。缺席的 tenant_id 会汇总每一个租户；
// 给出时则收窄到该租户——与 listRequestLogsOperator 已经采用的同一种可选
// 范围形状。
func summarizeUsageOperator(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		filter, ok := usageSummaryFilterFrom(r.URL.Query())
		if !ok {
			writeError(w, http.StatusBadRequest, "since and until must be RFC 3339 timestamps, and group_by must be model or key")
			return
		}
		filter.TenantID = r.URL.Query().Get("tenant_id")
		summary, err := ctx.Logic.SummarizeUsage(r.Context(), filter)
		if err != nil {
			respondErr(w, err)
			return
		}
		out := make([]types.UsageSummaryEntryResponse, len(summary))
		for i, u := range summary {
			out[i] = renderUsageSummary(u, true, ctx.Logic.UsageCostsVisible())
		}
		writeJSON(w, http.StatusOK, types.UsageSummaryResponse{Items: out})
	}
}

// listActiveJobsForRoute handles GET /internal/v1/jobs/active. It answers a
// recovering Gateway replica's question "what do I owe this route binding"
// (STATUS.md's J06): node_id and runtime_id are query parameters and there
// is no tenant_id — this is the one internal Job endpoint not scoped by
// tenant, for the same reason GetAPIKeyByHash is not (see store.Jobs'
// ListActiveJobsForRoute).
//
// listActiveJobsForRoute 处理 GET /internal/v1/jobs/active。它回答一个正在
// 恢复的 Gateway 副本的问题——「我欠这个路由绑定什么」（STATUS.md 的 J06）：
// node_id 与 runtime_id 是查询参数，且没有 tenant_id——这是唯一一个不按租户
// 限定范围的内部 Job 端点，理由与 GetAPIKeyByHash 相同（见 store.Jobs 的
// ListActiveJobsForRoute）。
func listActiveJobsForRoute(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		nodeID, runtimeID := query.Get("node_id"), query.Get("runtime_id")
		if nodeID == "" || runtimeID == "" {
			writeError(w, http.StatusBadRequest, "node_id and runtime_id are required")
			return
		}
		jobs, err := ctx.Logic.ListActiveJobsForRoute(r.Context(), nodeID, runtimeID)
		if err != nil {
			respondErr(w, err)
			return
		}
		out := make([]types.JobResponse, len(jobs))
		for i, j := range jobs {
			out[i] = renderJob(j)
		}
		writeJSON(w, http.StatusOK, types.ListActiveJobsResponse{Items: out})
	}
}

// getJob handles GET /internal/v1/jobs/:id. tenant_id is a query parameter
// rather than something this endpoint infers, for the same reason it is a
// body field on createJob: there is no session here to read it from, only
// the Gateway's own assertion.
//
// getJob 处理 GET /internal/v1/jobs/:id。tenant_id 是查询参数，而不是本端点自行
// 推断的东西，理由与它在 createJob 里是请求体字段相同：这里没有会话可供读取，
// 只有 Gateway 自己的断言。
func getJob(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		jobID := pathvar.Vars(r)["id"]
		tenantID := r.URL.Query().Get("tenant_id")
		if jobID == "" || tenantID == "" {
			writeError(w, http.StatusBadRequest, "a job id and tenant_id are required")
			return
		}
		job, err := ctx.Logic.GetJob(r.Context(), tenantID, jobID)
		if err != nil {
			respondErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, renderJob(job))
	}
}

// updateJobState handles PATCH /internal/v1/jobs/:id/state. It is PATCH
// rather than PUT because the request is one observation to be reconciled
// against what is already on record, per store.JobStateUpdate's
// ObservedSeq gate — not the whole row to overwrite.
//
// updateJobState 处理 PATCH /internal/v1/jobs/:id/state。用 PATCH 而不是 PUT，
// 是因为这次请求是一次要与已有记录相协调的观测——依据 store.JobStateUpdate 的
// ObservedSeq 门槛——而不是要整行覆盖。
func updateJobState(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		jobID := pathvar.Vars(r)["id"]
		if jobID == "" {
			writeError(w, http.StatusBadRequest, "a job id is required")
			return
		}
		var req types.UpdateJobStateRequest
		if !decode(w, r, &req) {
			return
		}
		applied, job, err := ctx.Logic.UpdateJobState(r.Context(), req.TenantID, jobID, logic.UpdateJobStateParams{
			State:        req.State,
			ErrorSummary: req.ErrorSummary,
			ObservedSeq:  req.ObservedSeq,
		})
		if err != nil {
			respondErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, types.UpdateJobStateResponse{Applied: applied, Job: renderJob(job)})
	}
}

// createJobArtifact handles POST /internal/v1/jobs/:id/artifacts.
//
// createJobArtifact 处理 POST /internal/v1/jobs/:id/artifacts。
func createJobArtifact(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		jobID := pathvar.Vars(r)["id"]
		if jobID == "" {
			writeError(w, http.StatusBadRequest, "a job id is required")
			return
		}
		var req types.CreateJobArtifactRequest
		if !decode(w, r, &req) {
			return
		}
		artifact, err := ctx.Logic.CreateJobArtifact(r.Context(), logic.CreateJobArtifactParams{
			ArtifactID:  req.ArtifactID,
			JobID:       jobID,
			TenantID:    req.TenantID,
			Filename:    req.Filename,
			Subfolder:   req.Subfolder,
			Type:        req.Type,
			SHA256:      req.SHA256,
			SizeBytes:   req.SizeBytes,
			ContentType: req.ContentType,
			StorageKey:  req.StorageKey,
			FileID:      req.FileID,
		})
		if err != nil {
			respondErr(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, renderJobArtifact(artifact))
	}
}

// listJobArtifacts handles GET /internal/v1/jobs/:id/artifacts.
//
// listJobArtifacts 处理 GET /internal/v1/jobs/:id/artifacts。
func listJobArtifacts(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		jobID := pathvar.Vars(r)["id"]
		tenantID := r.URL.Query().Get("tenant_id")
		if jobID == "" || tenantID == "" {
			writeError(w, http.StatusBadRequest, "a job id and tenant_id are required")
			return
		}
		artifacts, err := ctx.Logic.ListJobArtifacts(r.Context(), tenantID, jobID)
		if err != nil {
			respondErr(w, err)
			return
		}
		out := make([]types.JobArtifactResponse, len(artifacts))
		for i, a := range artifacts {
			out[i] = renderJobArtifact(a)
		}
		writeJSON(w, http.StatusOK, types.ListJobArtifactsResponse{Items: out})
	}
}

// getArtifactRoute handles GET /internal/v1/artifacts/:artifact_id. It
// exists for STATUS.md's Gateway 故障切换收尾: downloadArtifact addresses an
// artifact by its bare public id, with no job id in the URL, so a replica
// recovering one it has no local record of has nothing else to ask the
// control plane by. tenant_id is a query parameter for the same reason it is
// on getJob — there is no session here, only the Gateway's own assertion of
// which caller is downloading.
//
// getArtifactRoute 处理 GET /internal/v1/artifacts/:artifact_id。它为
// STATUS.md 的「Gateway 故障切换收尾」而存在：downloadArtifact 只用产物自己的
// 公开 id 寻址，URL 里没有 job id，因此一个正在恢复一份本地毫无记录的产物的
// 副本，没有别的东西可以拿去问控制面。tenant_id 是查询参数，理由与 getJob
// 相同——这里没有会话，只有 Gateway 自己对「是哪个调用方在下载」的断言。
func getArtifactRoute(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		artifactID := pathvar.Vars(r)["artifact_id"]
		tenantID := r.URL.Query().Get("tenant_id")
		if artifactID == "" || tenantID == "" {
			writeError(w, http.StatusBadRequest, "an artifact id and tenant_id are required")
			return
		}
		artifact, job, err := ctx.Logic.GetArtifactRoute(r.Context(), tenantID, artifactID)
		if err != nil {
			respondErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, types.ArtifactRouteResponse{
			ArtifactID:  artifact.ID,
			JobID:       artifact.JobID,
			TenantID:    artifact.TenantID,
			Filename:    artifact.Filename,
			Subfolder:   artifact.Subfolder,
			Type:        artifact.Type,
			ContentType: artifact.ContentType,
			SizeBytes:   artifact.SizeBytes,
			StorageKey:  artifact.StorageKey,
			NodeID:      job.NodeID,
			RuntimeID:   job.RuntimeID,
		})
	}
}

// listExpiredJobArtifacts handles GET /internal/v1/job-artifacts/expired. It
// answers a Gateway cleanup sweep's question "which artifacts of this type
// are older than this cutoff" (STATUS.md's P04): type and before are query
// parameters and there is no tenant_id — like listActiveJobsForRoute, this
// is an internal Job endpoint not scoped by tenant, because the sweep reaps
// by age and type across the whole fleet, not on behalf of any one tenant's
// session.
//
// listExpiredJobArtifacts 处理 GET /internal/v1/job-artifacts/expired。它
// 回答一次 Gateway 清理扫描的问题——「这个类型里哪些产物早于这个截止时刻」
// （STATUS.md 的 P04）：type 与 before 是查询参数，且没有 tenant_id——与
// listActiveJobsForRoute 一样，这是一个不按租户限定范围的内部 Job 端点，
// 因为这次扫描是按年龄与类型面向整个机群回收，不是代表某一个租户的会话。
func listExpiredJobArtifacts(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		artifactType, beforeParam := query.Get("type"), query.Get("before")
		if artifactType == "" || beforeParam == "" {
			writeError(w, http.StatusBadRequest, "type and before are required")
			return
		}
		before, err := time.Parse(time.RFC3339, beforeParam)
		if err != nil {
			writeError(w, http.StatusBadRequest, "before must be an RFC3339 timestamp")
			return
		}
		artifacts, err := ctx.Logic.ListExpiredJobArtifacts(r.Context(), artifactType, before)
		if err != nil {
			respondErr(w, err)
			return
		}
		out := make([]types.ExpiredJobArtifact, len(artifacts))
		for i, a := range artifacts {
			out[i] = types.ExpiredJobArtifact{
				ArtifactID: a.ID,
				JobID:      a.JobID,
				TenantID:   a.TenantID,
				Type:       a.Type,
				StorageKey: a.StorageKey,
				CreatedAt:  a.CreatedAt,
			}
		}
		writeJSON(w, http.StatusOK, types.ListExpiredJobArtifactsResponse{Items: out})
	}
}

// deleteJobArtifact handles DELETE /internal/v1/jobs/:id/artifacts/:artifact_id.
// The job id in the path is not used to scope the delete — an artifact id is
// already globally unique and is what the cleanup sweep that calls this
// holds, from listExpiredJobArtifacts — but the path mirrors
// createJobArtifact/listJobArtifacts' own shape for a consistent Job
// artifact URL family rather than introducing a bare /internal/v1/job-artifacts/:id.
//
// deleteJobArtifact 处理 DELETE /internal/v1/jobs/:id/artifacts/:artifact_id。
// 路径里的 job id 不用于限定删除范围——产物 id 本就全局唯一，也正是调用它的
// 清理扫描从 listExpiredJobArtifacts 拿到手上的东西——但这个路径沿用了
// createJobArtifact/listJobArtifacts 自己的形状，为的是保持一个一致的 Job
// 产物 URL 族，而不是另开一个裸的 /internal/v1/job-artifacts/:id。
func deleteJobArtifact(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		artifactID := pathvar.Vars(r)["artifact_id"]
		if artifactID == "" {
			writeError(w, http.StatusBadRequest, "an artifact id is required")
			return
		}
		if err := ctx.Logic.DeleteJobArtifact(r.Context(), artifactID); err != nil {
			respondErr(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// renderJob converts a stored job to its internal wire form — the storage
// layer's view, route binding included. See types.JobResponse for why this
// is safe only because nothing on the tenant-facing Admin API ever calls it.
//
// renderJob 把存储的 job 转换成内部线上形式——存储层的视角，包含路由绑定。这样
// 做为何安全，仅仅是因为面向租户的 Admin API 从不调用它，见 types.JobResponse。
func renderJob(job model.Job) types.JobResponse {
	return types.JobResponse{
		JobID:           job.ID,
		TenantID:        job.TenantID,
		WorkflowID:      job.WorkflowID,
		WorkflowVersion: job.WorkflowVersion,
		NodeID:          job.NodeID,
		RuntimeID:       job.RuntimeID,
		BackendRunID:    job.BackendRunID,
		State:           job.State,
		ErrorSummary:    job.ErrorSummary,
		ObservedSeq:     job.ObservedSeq,
		CreatedAt:       job.CreatedAt,
		UpdatedAt:       job.UpdatedAt,
		TerminalAt:      job.TerminalAt,
	}
}

// renderJobArtifact converts a stored artifact to its wire form.
//
// renderJobArtifact 把存储的产物转换成线上形式。
func renderJobArtifact(a model.JobArtifact) types.JobArtifactResponse {
	return types.JobArtifactResponse{
		ArtifactID:  a.ID,
		JobID:       a.JobID,
		TenantID:    a.TenantID,
		Filename:    a.Filename,
		Subfolder:   a.Subfolder,
		Type:        a.Type,
		SHA256:      a.SHA256,
		SizeBytes:   a.SizeBytes,
		ContentType: a.ContentType,
		CreatedAt:   a.CreatedAt,
	}
}

// -----------------------------------------------------------------------
// Response turns (STATUS.md's P2 "Responses 持久会话")
// -----------------------------------------------------------------------

// maxResponseTurnBodyBytes bounds POST /internal/v1/responses. It is larger
// than the package's shared maxBodyBytes for the same reason
// MaxRequestLogsBodyBytes is: a stored turn's Messages is a rendered
// conversation, not a small metadata record, and the 64 KiB shared limit
// that is generous for a Job row would be tight for a real multi-turn
// exchange. 1 MiB matches the size this repository already accepts for one
// route-publish body (STATUS.md's P02); a conversation this Gateway itself
// sends to a model already fits comfortably under that.
//
// maxResponseTurnBodyBytes 限定 POST /internal/v1/responses 的请求体大小。
// 它比本包共用的 maxBodyBytes 更大，理由与 MaxRequestLogsBodyBytes 相同：
// 一轮持久化的 Messages 是渲染出的对话内容，不是一条小的元数据记录，对
// Job 这样的一行而言宽裕的 64 KiB 上限，对一次真实的多轮对话而言会显得
// 局促。1 MiB 与本仓库已经为单次路由发布请求体接受的大小一致（STATUS.md 的
// P02）；一次本 Gateway 自己会发给模型的对话，早已舒适地落在这个上限之内。
const maxResponseTurnBodyBytes = 1 << 20

func decodeResponseTurn(w http.ResponseWriter, r *http.Request, out any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxResponseTurnBodyBytes)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "response turn exceeds size limit")
		} else {
			writeError(w, http.StatusBadRequest, "the request body is not valid JSON for this endpoint")
		}
		return false
	}
	return true
}

// createResponseTurn handles POST /internal/v1/responses: a Gateway replica
// reports one Responses API turn a caller asked to persist. Like createJob,
// this call must never sit on the Responses request's own critical path —
// see httpapi's async persister for the discipline that keeps it off it.
//
// createResponseTurn 处理 POST /internal/v1/responses：一个 Gateway 副本
// 报告调用方要求持久化的一轮 Responses API。与 createJob 一样，这次调用
// 绝不能出现在 Responses 请求自己的关键路径上——让它保持在路径之外的纪律，
// 见 httpapi 的异步持久化器。
func createResponseTurn(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.CreateResponseTurnRequest
		if !decodeResponseTurn(w, r, &req) {
			return
		}
		turn, err := ctx.Logic.CreateResponseTurn(r.Context(), logic.CreateResponseTurnParams{
			ResponseID:         req.ResponseID,
			TenantID:           req.TenantID,
			PreviousResponseID: req.PreviousResponseID,
			Model:              req.Model,
			Messages:           string(req.Messages),
		})
		if err != nil {
			respondErr(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, renderResponseTurn(turn))
	}
}

// getResponseTurn handles GET /internal/v1/responses/:id. tenant_id is a
// query parameter for the same reason it is on getJob: there is no session
// here to read it from, only the Gateway's own assertion.
//
// getResponseTurn 处理 GET /internal/v1/responses/:id。tenant_id 是查询
// 参数，理由与 getJob 相同：这里没有会话可供读取，只有 Gateway 自己的断言。
func getResponseTurn(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		responseID := pathvar.Vars(r)["id"]
		tenantID := r.URL.Query().Get("tenant_id")
		if responseID == "" || tenantID == "" {
			writeError(w, http.StatusBadRequest, "a response id and tenant_id are required")
			return
		}
		turn, err := ctx.Logic.GetResponseTurn(r.Context(), tenantID, responseID)
		if err != nil {
			respondErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, renderResponseTurn(turn))
	}
}

// renderResponseTurn converts a stored turn to its internal wire form.
//
// renderResponseTurn 把存储的一轮转换成内部线上形式。
func renderResponseTurn(turn model.ResponseTurn) types.ResponseTurnResponse {
	return types.ResponseTurnResponse{
		ResponseID:         turn.ID,
		TenantID:           turn.TenantID,
		PreviousResponseID: turn.PreviousResponseID,
		Model:              turn.Model,
		Messages:           json.RawMessage(turn.Messages),
		CreatedAt:          turn.CreatedAt,
	}
}

// setTenantLimits handles PUT /admin/v1/tenants/limits: the caller's own
// tenant's quota. It is PUT rather than PATCH because the body is the whole
// set — a partial update would need a way to say "leave this one alone" that
// is distinct from "set it to unlimited", and zero already means unlimited.
//
// setTenantLimits 处理 PUT /admin/v1/tenants/limits：调用方自己所属租户的配额。用 PUT
// 而不是 PATCH，因为请求体就是完整的一组——部分更新需要一种区别于「设为不限制」的方式
// 来表达「这个不动」，而零已经表示不限制了。
func setTenantLimits(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var req types.SetLimitsRequest
		if !decode(w, r, &req) {
			return
		}
		limits, err := ctx.Logic.SetTenantLimits(r.Context(), actor, req.Limits())
		if err != nil {
			respondErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, limits)
	}
}

func setClaudePromptCache(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var req types.ClaudePromptCacheSetting
		if !decode(w, r, &req) {
			return
		}
		if err := ctx.Logic.SetClaudePromptCacheTTL(r.Context(), actor, req.TTL); err != nil {
			respondErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, req)
	}
}

// -----------------------------------------------------------------------
// Rendering and error mapping
// -----------------------------------------------------------------------

// sessionClaims is what a session token asserts about a user.
//
// sessionClaims 是会话令牌就一个用户所主张的内容。
func sessionClaims(sessionID string, user model.User) token.Claims {
	return token.Claims{SessionID: sessionID, UserID: user.ID, TenantID: user.TenantID, Role: user.Role}
}

// renderUser converts a stored user to its wire form. The digest has no field
// to land in, which is the guarantee this function relies on.
//
// renderUser 把存储的用户转换成线上形式。摘要没有可以落脚的字段，这正是本函数所依赖
// 的那条保证。
func renderUser(user model.User) types.User {
	return types.User{
		ID:          user.ID,
		TenantID:    user.TenantID,
		Email:       user.Email,
		Name:        user.Name,
		Role:        user.Role,
		Status:      user.Status,
		LastLoginAt: user.LastLoginAt,
		CreatedAt:   user.CreatedAt,
	}
}

// renderAPIKey converts a stored key to its wire form, without the hash.
//
// renderAPIKey 把存储的 key 转换成线上形式，不含哈希。
func renderAPIKey(key model.APIKey) types.APIKey {
	return types.APIKey{
		ID:         key.ID,
		TenantID:   key.TenantID,
		Name:       key.Name,
		Display:    key.Display,
		Status:     key.Status,
		CreatedBy:  key.CreatedBy,
		ExpiresAt:  key.ExpiresAt,
		LastUsedAt: key.LastUsedAt,
		RevokedAt:  key.RevokedAt,
		CreatedAt:  key.CreatedAt,
	}
}

// decode reads a JSON body, bounded, and reports whether the handler may
// proceed. It writes the error response itself so every call site is one line.
//
// decode 读取一个有大小上限的 JSON 请求体，并报告 handler 是否可以继续。它自己写出
// 错误响应，因此每个调用点只需一行。
func decode(w http.ResponseWriter, r *http.Request, out any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	decoder := json.NewDecoder(r.Body)
	// An unknown field is refused rather than ignored: a Console sending
	// "expires_at" when the API takes "ttl_seconds" should be told, not
	// silently given a default.
	//
	// 未知字段会被拒绝而不是忽略：当 API 接受的是 "ttl_seconds" 而 Console 发来
	// "expires_at" 时，应当明确告知，而不是悄悄给它一个默认值。
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		writeError(w, http.StatusBadRequest, "the request body is not valid JSON for this endpoint")
		return false
	}
	return true
}

// respondErr maps a logic error onto a status code. An error this function
// does not recognize becomes a 500 with a fixed message: an unrecognized
// error's text may name a table, a DSN or a driver, and none of that belongs
// in a response.
//
// respondErr 把 logic 层的错误映射成状态码。本函数无法识别的错误会变成带固定文案的
// 500：一个无法识别的错误，其文本可能点出表名、DSN 或驱动，而这些都不该出现在响应里。
func respondErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, logic.ErrInvalidCredentials):
		writeError(w, http.StatusUnauthorized, "invalid email or password")
	case errors.Is(err, logic.ErrForbidden):
		writeError(w, http.StatusForbidden, "your role does not permit this")
	case errors.Is(err, logic.ErrNotFound):
		writeError(w, http.StatusNotFound, "not found")
	case errors.Is(err, logic.ErrConflict):
		writeError(w, http.StatusConflict, "conflict")
	case errors.Is(err, logic.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, "the request is not valid")
	case errors.Is(err, logic.ErrUnavailable):
		writeError(w, http.StatusServiceUnavailable, "service unavailable")
	case errors.Is(err, logic.ErrVerificationCode):
		writeError(w, http.StatusUnprocessableEntity, "invalid or expired verification code")
	case errors.Is(err, logic.ErrSignupVerificationOff):
		writeError(w, http.StatusNotFound, "not found")
	case errors.Is(err, logic.ErrRateLimited):
		var wait *logic.RetryAfterError
		if errors.As(err, &wait) && wait.Wait > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(int((wait.Wait+time.Second-1)/time.Second)))
		}
		writeError(w, http.StatusTooManyRequests, "too many requests; try again later")
	default:
		writeError(w, http.StatusInternalServerError, "internal error")
	}
}

func respondSessionCreateErr(w http.ResponseWriter, err error) {
	if errors.Is(err, session.ErrUnavailable) || errors.Is(err, session.ErrMutationActive) {
		respondErr(w, logic.ErrUnavailable)
		return
	}
	respondErr(w, err)
}

// writeJSON writes one JSON response.
//
// writeJSON 写出一个 JSON 响应。
func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// writeError writes one error response.
//
// writeError 写出一个错误响应。
func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, types.ErrorResponse{Error: message})
}
