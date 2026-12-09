package handler

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/zeromicro/go-zero/rest/pathvar"

	"AIServeWeave/service/aiServeWeaveControlPlane/internal/logic"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/model"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/store"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/svc"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/types"
)

// MaxBillingWebhookBytes bounds a provider webhook body. Payment events are a
// few kilobytes; the bound is generous so a large product cart never fails
// verification for being cut short.
//
// MaxBillingWebhookBytes 限制服务商 webhook 的请求体大小。付款事件只有几 KB；这个
// 上限留得宽裕，让一个很大的购物车也不会因被截断而校验失败。
const MaxBillingWebhookBytes = 1 << 20

// BillingCallTimeout bounds the routes that call the payment provider
// (checkout, portal, refund approval and direct refunds), which may make two
// provider calls in a row and so need more than the server's default timeout. It stays below the Console's
// default upstream timeout of 10 seconds, so a slow provider surfaces as this
// service's 503 rather than the Console's own timeout.
//
// BillingCallTimeout 限制调用支付服务商的路由（结账、门户、退款批准与直接退款）。它们可能连续发起两次服务商
// 调用，因此需要比服务器默认超时更长的时间。它低于 Console 默认 10 秒的上游超时，使缓慢
// 的服务商表现为本服务的 503，而不是 Console 自己的超时。
const BillingCallTimeout = 9 * time.Second

// AlipayCallTimeout bounds the Alipay routes. Their 一人付 calls share one
// shorter deadline in the logic layer, so the answer arrives within it.
//
// AlipayCallTimeout 限制支付宝路由。它们的一人付调用在 logic 层共享一个更短的期限，
// 因此答复会在此之内到达。
const AlipayCallTimeout = BillingCallTimeout

// billingWebhook handles POST /billing/v1/dodo/webhook. It reads the raw body
// itself rather than through decode: the signature covers the exact bytes,
// and the event carries fields this service does not model. A verified event
// is acknowledged with 200 whatever its outcome; only a bad signature (401),
// an event that arrived ahead of the one it follows (503) or a failure to
// apply it (500) is not, and the provider redelivers the last two.
//
// billingWebhook 处理 POST /billing/v1/dodo/webhook。它自己读取原始请求体，而不经过
// decode：签名覆盖的是精确的字节，且事件携带本服务不建模的字段。已验签的事件无论结果
// 如何都以 200 确认；只有签名错误（401）、早于其前置事件到达（503）或应用失败（500）
// 例外，服务商会重新投递后两者。
func billingWebhook(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBillingWebhookBytes))
		if err != nil {
			writeError(w, http.StatusRequestEntityTooLarge, "the webhook body is too large")
			return
		}
		result, err := ctx.Logic.HandleBillingWebhook(r.Context(), body, r.Header)
		switch {
		case errors.Is(err, logic.ErrInvalidSignature):
			writeError(w, http.StatusUnauthorized, "the webhook signature does not verify")
		case errors.Is(err, store.ErrBillingEventEarly):
			writeError(w, http.StatusServiceUnavailable, "the event arrived before the one it follows; retry later")
		case err != nil:
			respondErr(w, err)
		default:
			writeJSON(w, http.StatusOK, map[string]string{"outcome": result.Outcome})
		}
	}
}

// billingOverview handles GET /admin/v1/billing.
//
// billingOverview 处理 GET /admin/v1/billing。
func billingOverview(ctx *svc.ServiceContext) http.HandlerFunc {
	return withActorHandler(func(w http.ResponseWriter, r *http.Request, actor logic.Actor) {
		overview, err := ctx.Logic.BillingOverview(r.Context(), actor)
		if err != nil {
			respondErr(w, err)
			return
		}
		packages := make([]types.CreditPackage, len(overview.Packages))
		for i, pkg := range overview.Packages {
			packages[i] = renderCreditPackage(pkg, false)
			dodo, ezfp := ctx.Logic.FiatOffers(pkg.Currency, pkg.DodoProductID)
			packages[i].DodoAvailable, packages[i].EzfpAvailable = &dodo, &ezfp
		}
		ezfpTypes := overview.EzfpTypes
		if ezfpTypes == nil {
			ezfpTypes = []string{}
		}
		writeJSON(w, http.StatusOK, types.BillingOverviewResponse{
			Mode: overview.Mode, BalanceMicro: overview.BalanceMicro, Blocked: overview.Blocked,
			PurchasedBalanceMicro: overview.BalanceMicro - overview.GiftBalanceMicro, GiftBalanceMicro: overview.GiftBalanceMicro,
			HasCustomer: overview.HasCustomer, Packages: packages, RefundWindowDays: overview.RefundWindowDays,
			PaymentMethods: types.PaymentMethods{Dodo: overview.Dodo, Alipay: overview.Alipay, Ezfp: overview.Ezfp, EzfpTypes: ezfpTypes},
		})
	})
}

// createCheckout handles POST /admin/v1/billing/checkout.
//
// createCheckout 处理 POST /admin/v1/billing/checkout。
func createCheckout(ctx *svc.ServiceContext) http.HandlerFunc {
	return withActorHandler(func(w http.ResponseWriter, r *http.Request, actor logic.Actor) {
		var req types.CheckoutRequest
		if !decode(w, r, &req) {
			return
		}
		result, err := ctx.Logic.CreateCheckout(r.Context(), actor, req.PackageID, req.AmountMinor,
			logic.Payment{Provider: req.Provider, PayType: req.PayType})
		if err != nil {
			respondErr(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, types.CheckoutResponse{OrderID: result.OrderID, CheckoutURL: result.CheckoutURL})
	})
}

// billingPortal handles POST /admin/v1/billing/portal.
//
// billingPortal 处理 POST /admin/v1/billing/portal。
func billingPortal(ctx *svc.ServiceContext) http.HandlerFunc {
	return withActorHandler(func(w http.ResponseWriter, r *http.Request, actor logic.Actor) {
		link, err := ctx.Logic.BillingPortalLink(r.Context(), actor)
		if err != nil {
			respondErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, types.PortalResponse{URL: link})
	})
}

// listBillingLedger handles GET /admin/v1/billing/ledger and, with
// cross-tenant filters, GET /operator/v1/billing/ledger.
//
// listBillingLedger 处理 GET /admin/v1/billing/ledger，并以跨租户筛选处理
// GET /operator/v1/billing/ledger。
func listBillingLedger(ctx *svc.ServiceContext, operator bool) http.HandlerFunc {
	return withActorHandler(func(w http.ResponseWriter, r *http.Request, actor logic.Actor) {
		query := r.URL.Query()
		filter := store.CreditLedgerFilter{Kind: query.Get("kind")}
		if operator {
			filter.TenantID = query.Get("tenant_id")
		}
		page, err := ctx.Logic.ListBillingLedger(r.Context(), actor, listQuery(query), filter)
		if err != nil {
			respondErr(w, err)
			return
		}
		items := make([]types.LedgerEntry, len(page.Items))
		for i, e := range page.Items {
			items[i] = renderLedgerEntry(e, operator)
		}
		resp := types.LedgerListResponse{Items: items, NextCursor: page.NextCursor}
		row, pending, err := ctx.Logic.PendingUsage(r.Context(), actor, filter.TenantID)
		if err != nil {
			respondErr(w, err)
			return
		}
		if pending {
			resp.PendingUsage = renderPendingUsage(row)
		}
		writeJSON(w, http.StatusOK, resp)
	})
}

// listBillingOrders handles GET /admin/v1/billing/orders and, with
// cross-tenant filters, GET /operator/v1/billing/orders.
//
// listBillingOrders 处理 GET /admin/v1/billing/orders，并以跨租户筛选处理
// GET /operator/v1/billing/orders。
func listBillingOrders(ctx *svc.ServiceContext, operator bool) http.HandlerFunc {
	return withActorHandler(func(w http.ResponseWriter, r *http.Request, actor logic.Actor) {
		query := r.URL.Query()
		filter := store.CheckoutOrderFilter{Status: query.Get("status")}
		if operator {
			filter.TenantID = query.Get("tenant_id")
			switch query.Get("fulfillment") {
			case "":
			case "awaiting":
				filter.Awaiting = true
			default:
				respondErr(w, logic.ErrInvalidInput)
				return
			}
		}
		page, err := ctx.Logic.ListBillingOrders(r.Context(), actor, listQuery(query), filter)
		if err != nil {
			respondErr(w, err)
			return
		}
		refundable, err := ctx.Logic.RefundableOrders(r.Context(), actor, page.Items)
		if err != nil {
			respondErr(w, err)
			return
		}
		items := make([]types.CheckoutOrder, len(page.Items))
		for i, o := range page.Items {
			items[i] = renderOrder(o, refundable[o.ID], operator)
		}
		writeJSON(w, http.StatusOK, types.OrderListResponse{Items: items, NextCursor: page.NextCursor})
	})
}

// deleteBillingOrder handles DELETE /admin/v1/billing/orders/:id.
//
// deleteBillingOrder 处理 DELETE /admin/v1/billing/orders/:id。
func deleteBillingOrder(ctx *svc.ServiceContext) http.HandlerFunc {
	return withActorHandler(func(w http.ResponseWriter, r *http.Request, actor logic.Actor) {
		if err := ctx.Logic.DeleteBillingOrder(r.Context(), actor, pathvar.Vars(r)["id"]); err != nil {
			respondErr(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

// renderOrder renders one order. refundable is the tenant's view of what it
// may ask to refund; the operator's view replaces it with what of the
// payment is not refunded yet, and adds the tenant.
//
// renderOrder 呈现一个订单。refundable 是租户视图中可申请退款的金额；运维视图改为付款中
// 尚未退款的金额，并附上租户。
func renderOrder(o model.CheckoutOrder, refundable int64, operator bool) types.CheckoutOrder {
	out := types.CheckoutOrder{
		ID: o.ID, PackageID: o.PackageID, AmountMinor: o.AmountMinor, Currency: o.Currency,
		CreditsMicro: o.CreditsMicro, RefundedMinor: o.RefundedMinor, PaidAmountMinor: o.PaidAmountMinor,
		PaidCurrency: o.PaidCurrency, RefundableMinor: refundable, Status: o.Status,
		AccountID: o.AccountID, AccountExpiresAt: o.AccountExpiresAt, PresaleID: o.PresaleID, AlipayAmount: o.AlipayAmount,
		Provider: o.PaymentProvider(), PayType: o.PayType, CreatedAt: o.CreatedAt, UpdatedAt: o.UpdatedAt,
	}
	if o.DodoPaymentID != nil {
		// 易支付's trade shares the column under a prefix; show the trade.
		// 易支付的交易号以前缀与 Dodo 共用该列；这里呈现交易号本身。
		out.PaymentID = strings.TrimPrefix(*o.DodoPaymentID, model.EzfpIDPrefix)
	}
	if operator {
		out.TenantID = o.TenantID
		if o.Status == model.OrderStatusPaid {
			out.RefundableMinor = o.RemainingRefundMinor()
		}
	}
	return out
}

// listCreditPackages handles GET /operator/v1/billing/packages.
//
// listCreditPackages 处理 GET /operator/v1/billing/packages。
func listCreditPackages(ctx *svc.ServiceContext) http.HandlerFunc {
	return withActorHandler(func(w http.ResponseWriter, r *http.Request, actor logic.Actor) {
		packages, err := ctx.Logic.ListCreditPackagesAll(r.Context(), actor)
		if err != nil {
			respondErr(w, err)
			return
		}
		items := make([]types.CreditPackage, len(packages))
		for i, pkg := range packages {
			items[i] = renderCreditPackage(pkg, true)
		}
		writeJSON(w, http.StatusOK, types.CreditPackageListResponse{Items: items})
	})
}

// saveCreditPackage handles POST /operator/v1/billing/packages (create) and
// PUT /operator/v1/billing/packages/:id (replace).
//
// saveCreditPackage 处理 POST /operator/v1/billing/packages（创建）与
// PUT /operator/v1/billing/packages/:id（替换）。
func saveCreditPackage(ctx *svc.ServiceContext, create bool) http.HandlerFunc {
	return withActorHandler(func(w http.ResponseWriter, r *http.Request, actor logic.Actor) {
		var req types.CreditPackageRequest
		if !decode(w, r, &req) {
			return
		}
		in := logic.CreditPackageInput{
			Name: req.Name, Kind: req.Kind, DodoProductID: req.DodoProductID, CreditsMicro: req.CreditsMicro,
			PriceMinor: req.PriceMinor, Currency: req.Currency, CreditsPerMinorUnitMicro: req.CreditsPerMinorUnitMicro,
			MinAmountMinor: req.MinAmountMinor, MaxAmountMinor: req.MaxAmountMinor, Active: req.Active, SortOrder: req.SortOrder,
		}
		var (
			pkg    model.CreditPackage
			err    error
			status = http.StatusOK
		)
		if create {
			pkg, err = ctx.Logic.CreateCreditPackage(r.Context(), actor, in)
			status = http.StatusCreated
		} else {
			pkg, err = ctx.Logic.UpdateCreditPackage(r.Context(), actor, pathvar.Vars(r)["id"], in)
		}
		if err != nil {
			respondErr(w, err)
			return
		}
		writeJSON(w, status, renderCreditPackage(pkg, true))
	})
}

// listBillingTenants handles GET /operator/v1/billing/tenants, accepting the
// same status and q filters as GET /operator/v1/tenants (q also matches the
// tenant's users by email or name), and showing each tenant's owner email.
//
// listBillingTenants 处理 GET /operator/v1/billing/tenants，接受与
// GET /operator/v1/tenants 相同的 status 与 q 筛选（q 也按邮箱或用户名匹配该租户
// 的用户），并给出每个租户的 owner 邮箱。
func listBillingTenants(ctx *svc.ServiceContext) http.HandlerFunc {
	return withActorHandler(func(w http.ResponseWriter, r *http.Request, actor logic.Actor) {
		query := r.URL.Query()
		page, err := ctx.Logic.ListBillingTenants(r.Context(), actor, listQuery(query), store.TenantFilter{
			Status: query.Get("status"), Query: query.Get("q"),
		})
		if err != nil {
			respondErr(w, err)
			return
		}
		items := make([]types.BillingTenant, len(page.Items))
		for i, v := range page.Items {
			items[i] = types.BillingTenant{
				ID: v.Tenant.ID, Name: v.Tenant.Name, Status: v.Tenant.Status, OwnerEmail: v.OwnerEmail, Mode: v.Billing.Mode,
				BalanceMicro: v.Billing.BalanceMicro, Blocked: v.Billing.Blocked(), CreatedAt: v.Tenant.CreatedAt,
				PurchasedBalanceMicro: v.Billing.PurchasedBalanceMicro(), GiftBalanceMicro: v.Billing.GiftBalanceMicro,
				PricePlanID: v.PricePlanID,
			}
			if v.Billing.UsageAccCount > 0 {
				items[i].PendingUsage = renderPendingUsage(v.Billing)
			}
		}
		writeJSON(w, http.StatusOK, types.BillingTenantListResponse{Items: items, NextCursor: page.NextCursor})
	})
}

// setBillingMode handles PUT /operator/v1/billing/tenants/:id/mode.
//
// setBillingMode 处理 PUT /operator/v1/billing/tenants/:id/mode。
func setBillingMode(ctx *svc.ServiceContext) http.HandlerFunc {
	return withActorHandler(func(w http.ResponseWriter, r *http.Request, actor logic.Actor) {
		var req types.BillingModeRequest
		if !decode(w, r, &req) {
			return
		}
		if err := ctx.Logic.SetTenantBillingMode(r.Context(), actor, pathvar.Vars(r)["id"], req.Mode); err != nil {
			respondErr(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

// adjustCredit handles POST /operator/v1/billing/tenants/:id/adjust.
//
// adjustCredit 处理 POST /operator/v1/billing/tenants/:id/adjust。
func adjustCredit(ctx *svc.ServiceContext) http.HandlerFunc {
	return withActorHandler(func(w http.ResponseWriter, r *http.Request, actor logic.Actor) {
		var req types.CreditAdjustRequest
		if !decode(w, r, &req) {
			return
		}
		entry, err := ctx.Logic.AdjustTenantCredit(r.Context(), actor, pathvar.Vars(r)["id"], req.AmountMicro, req.CreditType, req.Reason)
		if err != nil {
			respondErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, renderLedgerEntry(entry, true))
	})
}

// renderLedgerEntry renders one ledger entry; the tenant id only for an
// operator.
//
// renderLedgerEntry 渲染一条账目；只对运维给出租户 id。
func renderLedgerEntry(e model.CreditLedgerEntry, operator bool) types.LedgerEntry {
	out := types.LedgerEntry{
		ID: e.ID, Kind: e.Kind, AmountMicro: e.AmountMicro, BalanceAfterMicro: e.BalanceAfterMicro,
		GiftAmountMicro: e.GiftAmountMicro, GiftBalanceAfterMicro: e.GiftBalanceAfterMicro,
		Ref: e.Ref, CreatedAt: e.CreatedAt,
		PeriodStart: e.PeriodStart, PeriodEnd: e.PeriodEnd, RequestCount: e.RequestCount,
	}
	if operator {
		out.TenantID = e.TenantID
	}
	return out
}

// getBillingSettings handles GET /operator/v1/billing/settings.
//
// getBillingSettings 处理 GET /operator/v1/billing/settings。
func getBillingSettings(ctx *svc.ServiceContext) http.HandlerFunc {
	return withActorHandler(func(w http.ResponseWriter, r *http.Request, actor logic.Actor) {
		view, err := ctx.Logic.GetBillingSettings(r.Context(), actor)
		if err != nil {
			respondErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, renderBillingSettings(view))
	})
}

// putBillingSettings handles PUT /operator/v1/billing/settings.
//
// putBillingSettings 处理 PUT /operator/v1/billing/settings。
func putBillingSettings(ctx *svc.ServiceContext) http.HandlerFunc {
	return withActorHandler(func(w http.ResponseWriter, r *http.Request, actor logic.Actor) {
		var req types.BillingSettingsRequest
		if !decode(w, r, &req) {
			return
		}
		if req.SignupGrantMicro == nil {
			respondErr(w, logic.ErrInvalidInput)
			return
		}
		view, err := ctx.Logic.PutBillingSettings(r.Context(), actor, *req.SignupGrantMicro)
		if err != nil {
			respondErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, renderBillingSettings(view))
	})
}

func renderBillingSettings(view logic.BillingSettingsView) types.BillingSettingsResponse {
	out := types.BillingSettingsResponse{SignupGrantMicro: view.SignupGrantMicro}
	if view.Saved != nil {
		at := view.Saved.UpdatedAt
		out.Saved, out.UpdatedBy, out.UpdatedAt = true, view.Saved.UpdatedBy, &at
	}
	return out
}

// requestRefund handles POST /admin/v1/billing/orders/:id/refund-requests.
//
// requestRefund 处理 POST /admin/v1/billing/orders/:id/refund-requests。
func requestRefund(ctx *svc.ServiceContext) http.HandlerFunc {
	return withActorHandler(func(w http.ResponseWriter, r *http.Request, actor logic.Actor) {
		var req types.RefundCreateRequest
		if !decode(w, r, &req) {
			return
		}
		out, err := ctx.Logic.RequestRefund(r.Context(), actor, pathvar.Vars(r)["id"], req.AmountMinor, req.Reason)
		if err != nil {
			respondRefundErr(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, renderRefundRequest(out, false))
	})
}

// cancelRefundRequest handles POST /admin/v1/billing/refund-requests/:id/cancel.
//
// cancelRefundRequest 处理 POST /admin/v1/billing/refund-requests/:id/cancel。
func cancelRefundRequest(ctx *svc.ServiceContext) http.HandlerFunc {
	return withActorHandler(func(w http.ResponseWriter, r *http.Request, actor logic.Actor) {
		out, err := ctx.Logic.CancelRefundRequest(r.Context(), actor, pathvar.Vars(r)["id"])
		if err != nil {
			respondRefundErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, renderRefundRequest(out, false))
	})
}

// listRefundRequests handles GET /admin/v1/billing/refund-requests and, with
// cross-tenant filters, GET /operator/v1/billing/refund-requests.
//
// listRefundRequests 处理 GET /admin/v1/billing/refund-requests，并以跨租户筛选
// 处理 GET /operator/v1/billing/refund-requests。
func listRefundRequests(ctx *svc.ServiceContext, operator bool) http.HandlerFunc {
	return withActorHandler(func(w http.ResponseWriter, r *http.Request, actor logic.Actor) {
		query := r.URL.Query()
		filter := store.RefundRequestFilter{Status: query.Get("status"), OrderID: query.Get("order_id")}
		if operator {
			filter.TenantID = query.Get("tenant_id")
		}
		page, err := ctx.Logic.ListRefundRequests(r.Context(), actor, listQuery(query), filter)
		if err != nil {
			respondErr(w, err)
			return
		}
		items := make([]types.RefundRequest, len(page.Items))
		for i, req := range page.Items {
			items[i] = renderRefundRequest(req, operator)
		}
		writeJSON(w, http.StatusOK, types.RefundRequestListResponse{Items: items, NextCursor: page.NextCursor})
	})
}

// Operator refund actions served by reviewRefundRequest.
//
// 由 reviewRefundRequest 处理的运维退款操作。
const (
	refundActionApprove = "approve"
	refundActionReject  = "reject"
	refundActionFail    = "fail"
)

// reviewRefundRequest handles POST /operator/v1/billing/refund-requests/:id/
// approve, /reject and /fail.
//
// reviewRefundRequest 处理 POST /operator/v1/billing/refund-requests/:id/ 下的
// approve、reject 与 fail。
func reviewRefundRequest(ctx *svc.ServiceContext, action string) http.HandlerFunc {
	return withActorHandler(func(w http.ResponseWriter, r *http.Request, actor logic.Actor) {
		var req types.RefundReviewRequest
		if !decode(w, r, &req) {
			return
		}
		id := pathvar.Vars(r)["id"]
		var (
			out model.RefundRequest
			err error
		)
		switch action {
		case refundActionApprove:
			out, err = ctx.Logic.ApproveRefundRequest(r.Context(), actor, id, req.AmountMinor, req.Note)
		case refundActionReject:
			if req.AmountMinor != 0 {
				err = logic.ErrInvalidInput
				break
			}
			out, err = ctx.Logic.RejectRefundRequest(r.Context(), actor, id, req.Note)
		default:
			if req.AmountMinor != 0 {
				err = logic.ErrInvalidInput
				break
			}
			out, err = ctx.Logic.MarkRefundFailed(r.Context(), actor, id, req.Note)
		}
		if err != nil {
			respondRefundErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, renderRefundRequest(out, true))
	})
}

// createOperatorRefund handles POST /operator/v1/billing/orders/:id/refund.
//
// createOperatorRefund 处理 POST /operator/v1/billing/orders/:id/refund。
func createOperatorRefund(ctx *svc.ServiceContext) http.HandlerFunc {
	return withActorHandler(func(w http.ResponseWriter, r *http.Request, actor logic.Actor) {
		var req types.RefundCreateRequest
		if !decode(w, r, &req) {
			return
		}
		out, err := ctx.Logic.CreateOperatorRefund(r.Context(), actor, pathvar.Vars(r)["id"], req.AmountMinor, req.Reason)
		if err != nil {
			respondRefundErr(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, renderRefundRequest(out, true))
	})
}

// respondRefundErr answers a refund refusal with 409 and its reason as the
// code, and anything else as respondErr does.
//
// respondRefundErr 以 409 答复退款拒绝，并把原因作为 code；其他错误按 respondErr 处理。
func respondRefundErr(w http.ResponseWriter, err error) {
	var refused *store.RefundRefusedError
	if errors.As(err, &refused) {
		writeJSON(w, http.StatusConflict, types.ErrorResponse{Error: "the refund is not allowed", Code: refused.Reason})
		return
	}
	respondErr(w, err)
}

func renderRefundRequest(req model.RefundRequest, operator bool) types.RefundRequest {
	out := types.RefundRequest{
		ID: req.ID, OrderID: req.OrderID, Source: req.Source, Status: req.Status, AmountMinor: req.AmountMinor,
		Currency: req.Currency, CreditsMicro: req.CreditsMicro, Reason: req.Reason, ReviewNote: req.ReviewNote,
		Failure: req.Failure, RequestedBy: req.RequestedBy, CreatedAt: req.CreatedAt, UpdatedAt: req.UpdatedAt,
	}
	if req.DodoRefundID != nil {
		out.RefundID = *req.DodoRefundID
	}
	if operator {
		out.TenantID, out.ReviewedBy = req.TenantID, req.ReviewedBy
	}
	return out
}

// withActorHandler resolves the authenticated actor once for a handler that
// always needs one.
//
// withActorHandler 为总是需要 actor 的 handler 统一解析已认证的调用方。
func withActorHandler(next func(http.ResponseWriter, *http.Request, logic.Actor)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		next(w, r, actor)
	}
}

// renderCreditPackage writes a package. The provider product id is an
// operator detail and is shown to operators only.
//
// renderCreditPackage 写出一个充值包。服务商产品 id 属于运维细节，只展示给运维。
func renderCreditPackage(pkg model.CreditPackage, operator bool) types.CreditPackage {
	out := types.CreditPackage{
		ID: pkg.ID, Name: pkg.Name, Kind: pkg.Kind, CreditsMicro: pkg.CreditsMicro, PriceMinor: pkg.PriceMinor,
		Currency: strings.ToUpper(pkg.Currency), CreditsPerMinorUnitMicro: pkg.CreditsPerMinorUnitMicro,
		MinAmountMinor: pkg.MinAmountMinor, MaxAmountMinor: pkg.MaxAmountMinor, Active: pkg.Active,
		SortOrder: pkg.SortOrder, CreatedAt: pkg.CreatedAt, UpdatedAt: pkg.UpdatedAt,
	}
	if operator {
		out.DodoProductID = pkg.DodoProductID
	}
	return out
}

// renderPendingUsage converts a billing row's accumulation to its wire form.
//
// renderPendingUsage 把计费行上的累计转换为线上形式。
func renderPendingUsage(row model.TenantBilling) *types.PendingUsage {
	return &types.PendingUsage{
		AmountMicro: -row.UsageAccMicro, GiftAmountMicro: -row.UsageAccGiftMicro, RequestCount: row.UsageAccCount,
		Since: row.UsageAccSince, Last: row.UsageAccLast, SealAt: row.UsageAccUntil,
	}
}
