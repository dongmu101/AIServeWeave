package handler

import (
	"net/http"
	"time"

	"github.com/zeromicro/go-zero/rest"

	"AIServeWeave/common/modelaccess"
	"AIServeWeave/common/modelroute"
	"AIServeWeave/common/nodeaccess"
	"AIServeWeave/common/workflowtemplate"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/apidocs"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/svc"
)

// RegisterHandlers mounts every route this service serves.
//
// The guard groups are the service's whole authorization surface, and they
// are visible in one screen on purpose: an endpoint's protection should be
// readable without following it into its handler.
//
//   - Public: sign-in, tenant and platform operator alike, plus tenant
//     self-service sign-up.
//   - Tenant session: everything the Console does on behalf of a signed-in
//     tenant user.
//   - Platform session (STATUS.md's P01): the fleet inventory and node-ops
//     writes, on behalf of a signed-in platform operator — a separate
//     identity from any tenant, guarded by requirePlatformSession, which
//     requireSession itself refuses and vice versa (see model.PlatformScope).
//   - Shared secret: tenant bootstrap, platform operator bootstrap (the same
//     BootstrapToken — see logic.CreatePlatformOperator's doc comment), and
//     the Gateway's verification call.
//
// RegisterHandlers 挂载本服务提供的每一条路由。
//
// 这些守卫组就是本服务全部的授权面，而且它们被刻意放在一屏之内：一个端点受什么保护，
// 应当无需追进它的 handler 就能读出来。
//
//   - 公开：登录，租户与平台运维皆然；另有租户自助注册。
//   - 租户会话：Console 代表已登录租户用户所做的一切。
//   - 平台会话（STATUS.md 的 P01）：机群清单与节点操作写入，代表一名已登录的平台
//     运维——与任何租户都不同的一种身份，由 requirePlatformSession 守卫，
//     requireSession 本身会拒绝它，反之亦然（见 model.PlatformScope）。
//   - 共享密钥：租户引导、平台运维账户引导（复用同一个 BootstrapToken——见
//     logic.CreatePlatformOperator 的文档注释），以及 Gateway 的校验调用。
func RegisterHandlers(server *rest.Server, ctx *svc.ServiceContext) {

	server.AddRoutes([]rest.Route{
		{Method: http.MethodGet, Path: "/operator/v1/routes", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/routes", requirePlatformSession(ctx, currentRoutes(ctx, false)))},
		{Method: http.MethodGet, Path: "/operator/v1/routes/history", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/routes/history", requirePlatformSession(ctx, routeHistory(ctx)))},
		{Method: http.MethodGet, Path: "/operator/v1/routes/revisions/:revision", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/routes/revisions/:revision", requirePlatformSession(ctx, routeRevision(ctx)))},
		{Method: http.MethodGet, Path: "/operator/v1/routes/status", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/routes/status", requirePlatformSession(ctx, routingStatus(ctx)))},
		{Method: http.MethodPost, Path: "/operator/v1/routes/rollback", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/routes/rollback", requirePlatformSession(ctx, rollbackRoutes(ctx)))},
		{Method: http.MethodGet, Path: "/internal/v1/routes/current", Handler: instrumented(ctx.MetricsRegistry, "/internal/v1/routes/current", requireSharedSecret(ctx.Config.InternalToken, currentRoutes(ctx, true)))},
	})
	server.AddRoutes([]rest.Route{
		{Method: http.MethodPost, Path: "/operator/v1/routes/validate", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/routes/validate", requirePlatformSession(ctx, validateRoutes(ctx)))},
		{Method: http.MethodPost, Path: "/operator/v1/routes/publish", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/routes/publish", requirePlatformSession(ctx, publishRoutes(ctx)))},
	}, rest.WithMaxBytes(modelroute.MaxDocumentBytes))
	// Model access (which aliases tenants may see and call) is platform-only:
	// a tenant able to edit its own list could grant itself any model. The
	// write sits in its own group for the bigger body, like route publishing.
	//
	// 模型授权（租户可以看到并调用哪些别名）只对平台开放：能编辑自己列表的租户，可以
	// 给自己开放任何模型。写入与路由发布一样，为更大的请求体单独成组。
	server.AddRoutes([]rest.Route{
		{Method: http.MethodGet, Path: "/operator/v1/tenants", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/tenants", requirePlatformSession(ctx, listTenants(ctx)))},
		{Method: http.MethodGet, Path: "/operator/v1/model-access/:scope", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/model-access/:scope", requirePlatformSession(ctx, getModelAccess(ctx)))},
	})
	server.AddRoutes([]rest.Route{
		{Method: http.MethodPut, Path: "/operator/v1/model-access/:scope", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/model-access/:scope", requirePlatformSession(ctx, setModelAccess(ctx)))},
	}, rest.WithMaxBytes(modelaccess.MaxDocumentBytes))
	// Node access (which tenants a dedicated node belongs to) is platform-only
	// for the same reason: a tenant able to bind nodes could take any node
	// away from every other tenant.
	//
	// 节点授权（专属节点属于哪些租户）出于同样理由只对平台开放：能绑定节点的租户，
	// 可以把任何节点从其他所有租户手里拿走。
	server.AddRoutes([]rest.Route{
		{Method: http.MethodGet, Path: "/operator/v1/node-access", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/node-access", requirePlatformSession(ctx, listNodeAccess(ctx)))},
		{Method: http.MethodPut, Path: "/operator/v1/node-access/:node_id", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/node-access/:node_id", requirePlatformSession(ctx, setNodeAccess(ctx)))},
		{Method: http.MethodGet, Path: "/operator/v1/node-billing", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/node-billing", requirePlatformSession(ctx, listNodeBilling(ctx)))},
		{Method: http.MethodPut, Path: "/operator/v1/node-billing/:node_id", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/node-billing/:node_id", requirePlatformSession(ctx, setNodeBilling(ctx)))},
	}, rest.WithMaxBytes(nodeaccess.MaxDocumentBytes))

	server.AddRoutes([]rest.Route{
		{Method: http.MethodGet, Path: "/operator/v1/workflow-templates", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/workflow-templates", requirePlatformSession(ctx, listWorkflowTemplates(ctx)))},
		{Method: http.MethodGet, Path: "/operator/v1/workflow-templates/:id", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/workflow-templates/:id", requirePlatformSession(ctx, getWorkflowTemplate(ctx)))},
		{Method: http.MethodGet, Path: "/operator/v1/workflow-templates/:id/history", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/workflow-templates/:id/history", requirePlatformSession(ctx, workflowTemplateHistory(ctx)))},
		{Method: http.MethodGet, Path: "/operator/v1/workflow-templates/:id/revisions/:revision", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/workflow-templates/:id/revisions/:revision", requirePlatformSession(ctx, workflowTemplateRevisionAt(ctx)))},
		{Method: http.MethodGet, Path: "/operator/v1/workflow-templates/status", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/workflow-templates/status", requirePlatformSession(ctx, workflowTemplateStatus(ctx)))},
		{Method: http.MethodPost, Path: "/operator/v1/workflow-templates/:id/rollback", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/workflow-templates/:id/rollback", requirePlatformSession(ctx, rollbackWorkflowTemplate(ctx)))},
		{Method: http.MethodGet, Path: "/internal/v1/workflow-templates/current", Handler: instrumented(ctx.MetricsRegistry, "/internal/v1/workflow-templates/current", requireSharedSecret(ctx.Config.InternalToken, currentWorkflowTemplatesBundle(ctx)))},
	})
	server.AddRoutes([]rest.Route{
		{Method: http.MethodPost, Path: "/operator/v1/workflow-templates/:id/validate", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/workflow-templates/:id/validate", requirePlatformSession(ctx, validateWorkflowTemplate(ctx)))},
		{Method: http.MethodPost, Path: "/operator/v1/workflow-templates/:id/publish", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/workflow-templates/:id/publish", requirePlatformSession(ctx, publishWorkflowTemplate(ctx)))},
	}, rest.WithMaxBytes(workflowtemplate.MaxContentBytes))

	// The tenant-facing API reference: published pages are public, so a
	// visitor can read them before signing in (drafts stay invisible, and no
	// page carries tenant data); platform operators manage them. Writes take
	// whole pages, hence their own body bound.
	//
	// 面向租户的 API 参考文档：已发布页面公开，访客登录前即可阅读（草稿仍不可见，页面不含
	// 任何租户数据）；平台运维负责管理。写入接收的是整页内容，因此单独设置请求体上限。
	server.AddRoutes([]rest.Route{
		{Method: http.MethodGet, Path: "/admin/v1/api-docs", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/api-docs", listAPIDocs(ctx))},
		{Method: http.MethodGet, Path: "/admin/v1/api-docs/:slug", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/api-docs/:slug", getAPIDoc(ctx))},
		{Method: http.MethodGet, Path: "/operator/v1/api-docs", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/api-docs", requirePlatformSession(ctx, operatorListAPIDocs(ctx)))},
		{Method: http.MethodGet, Path: "/operator/v1/api-docs/:slug", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/api-docs/:slug", requirePlatformSession(ctx, operatorGetAPIDoc(ctx)))},
		{Method: http.MethodPost, Path: "/operator/v1/api-docs/:slug/reset", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/api-docs/:slug/reset", requirePlatformSession(ctx, resetAPIDoc(ctx)))},
		{Method: http.MethodDelete, Path: "/operator/v1/api-docs/:slug", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/api-docs/:slug", requirePlatformSession(ctx, deleteAPIDoc(ctx)))},
	})
	server.AddRoutes([]rest.Route{
		{Method: http.MethodPost, Path: "/operator/v1/api-docs", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/api-docs", requirePlatformSession(ctx, createAPIDoc(ctx)))},
		{Method: http.MethodPut, Path: "/operator/v1/api-docs/:slug", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/api-docs/:slug", requirePlatformSession(ctx, updateAPIDoc(ctx)))},
	}, rest.WithMaxBytes(apidocs.MaxRequestBytes))
	server.AddRoutes([]rest.Route{
		{Method: http.MethodPost, Path: "/admin/v1/auth/login", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/auth/login", login(ctx))},
		// The platform operator login (STATUS.md's P01) is public the same
		// way the tenant login above is: there is no session yet to guard
		// with. It is a distinct endpoint, not an email-based dispatch on
		// the one above, because the two check against different tables and
		// must never be confused with each other by a client bug.
		//
		// 平台运维登录（STATUS.md 的 P01）与上面的租户登录一样公开：此刻还
		// 没有会话可供守卫。它是一个独立的端点，而不是在上面那一个基础上
		// 按 email 分流，因为两者校验的是不同的表，绝不能因为客户端的一个
		// bug 而被彼此混淆。
		{Method: http.MethodPost, Path: "/admin/v1/platform/auth/login", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/platform/auth/login", platformLogin(ctx))},
	})
	// Self-service sign-up is public too and always mounted; what bounds it
	// is signupgate.MaxPerHour and logic.DefaultTenantLimits. The code route
	// answers 404 unless an operator saved and enabled email settings, and is
	// bounded by signupcode's per-address cooldown and deployment-wide hourly
	// cap. The options route tells the form whether to ask for a code.
	//
	// 自助注册同样公开且始终挂载；约束它的是 signupgate.MaxPerHour 与
	// logic.DefaultTenantLimits。运维未保存并启用邮件设置时发码路由回答 404，受 signupcode
	// 的单邮箱冷却与全部署每小时上限约束。options 路由告诉表单是否需要验证码。
	server.AddRoutes([]rest.Route{
		{Method: http.MethodPost, Path: "/admin/v1/auth/signup", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/auth/signup", signup(ctx))},
		{Method: http.MethodPost, Path: "/admin/v1/auth/signup/code", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/auth/signup/code", signupCode(ctx))},
		{Method: http.MethodGet, Path: "/admin/v1/auth/signup/options", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/auth/signup/options", signupOptions(ctx))},
	})

	// Account sales and credit management may run without payment billing.
	billingRoute := func(method, path string, guard func(*svc.ServiceContext, http.HandlerFunc) http.HandlerFunc, h http.HandlerFunc) rest.Route {
		return rest.Route{Method: method, Path: path, Handler: instrumented(ctx.MetricsRegistry, path, guard(ctx, h))}
	}
	if ctx.Config.Billing.Enabled || ctx.Config.AccountSales.Enabled {
		// The catalog is public so a visitor can see what is for sale before
		// signing in; it exposes no provider ids or node targets.
		//
		// 目录是公开的，访客登录前即可看到在售内容；它不暴露服务商 id 或节点目标。
		server.AddRoutes([]rest.Route{
			{Method: http.MethodGet, Path: "/billing/v1/catalog", Handler: instrumented(ctx.MetricsRegistry, "/billing/v1/catalog", getCatalog(ctx))},
			// Every plan's sale prices, public for price-comparison feeds;
			// 404 without payment billing.
			// 全部方案的售价，公开供比价数据源读取；未开启支付计费时 404。
			{Method: http.MethodGet, Path: "/billing/v1/plan-prices", Handler: instrumented(ctx.MetricsRegistry, "/billing/v1/plan-prices", getPlanPrices(ctx))},
		})
		server.AddRoutes([]rest.Route{
			billingRoute(http.MethodGet, "/admin/v1/billing", requireSession, billingOverview(ctx)),
			billingRoute(http.MethodGet, "/admin/v1/billing/accounts", requireSession, listAccountSales(ctx)),
			billingRoute(http.MethodGet, "/operator/v1/billing/accounts", requirePlatformSession, listAccountSales(ctx)),
			billingRoute(http.MethodPost, "/operator/v1/billing/accounts", requirePlatformSession, saveAccountSale(ctx, true)),
			billingRoute(http.MethodPut, "/operator/v1/billing/accounts/:id", requirePlatformSession, saveAccountSale(ctx, false)),
			billingRoute(http.MethodGet, "/admin/v1/billing/presales", requireSession, listAccountPresales(ctx)),
			billingRoute(http.MethodGet, "/operator/v1/billing/presales", requirePlatformSession, listAccountPresales(ctx)),
			billingRoute(http.MethodPost, "/operator/v1/billing/presales", requirePlatformSession, saveAccountPresale(ctx, true)),
			billingRoute(http.MethodPut, "/operator/v1/billing/presales/:id", requirePlatformSession, saveAccountPresale(ctx, false)),
			billingRoute(http.MethodPost, "/operator/v1/billing/orders/:id/assign", requirePlatformSession, assignPresaleOrder(ctx)),
			billingRoute(http.MethodGet, "/admin/v1/billing/ledger", requireSession, listBillingLedger(ctx, false)),
			billingRoute(http.MethodGet, "/admin/v1/billing/orders", requireSession, listBillingOrders(ctx, false)),
			billingRoute(http.MethodDelete, "/admin/v1/billing/orders/:id", requireSession, deleteBillingOrder(ctx)),
			billingRoute(http.MethodGet, "/operator/v1/billing/tenants", requirePlatformSession, listBillingTenants(ctx)),
			billingRoute(http.MethodPut, "/operator/v1/billing/tenants/:id/mode", requirePlatformSession, setBillingMode(ctx)),
			billingRoute(http.MethodPost, "/operator/v1/billing/tenants/:id/adjust", requirePlatformSession, adjustCredit(ctx)),
			billingRoute(http.MethodGet, "/operator/v1/billing/orders", requirePlatformSession, listBillingOrders(ctx, true)),
			billingRoute(http.MethodGet, "/operator/v1/billing/ledger", requirePlatformSession, listBillingLedger(ctx, true)),
		})
	}

	// Billing is mounted only when the deployment enables it, like sign-up.
	// The webhook is public: the provider cannot hold a session, and its
	// Standard Webhooks signature is what authenticates it.
	//
	// 计费与自助注册一样，只在部署开启时挂载。webhook 是公开的：服务商无法持有会话，
	// 认证它的是 Standard Webhooks 签名。
	if ctx.Config.Billing.Enabled {
		// The versioned pricing configuration (.scratch/token-pricing):
		// default price, per-alias settings, price plans and tenants' plans.
		//
		// 带版本的定价配置（.scratch/token-pricing）：默认价、按别名的设置、价格方案与
		// 租户所属方案。
		server.AddRoutes([]rest.Route{
			billingRoute(http.MethodGet, "/operator/v1/billing/pricing", requirePlatformSession, getPricingConfig(ctx)),
			billingRoute(http.MethodPut, "/operator/v1/billing/pricing/models", requirePlatformSession, putPricingModel(ctx)),
			billingRoute(http.MethodDelete, "/operator/v1/billing/pricing/models", requirePlatformSession, deletePricingModel(ctx)),
			billingRoute(http.MethodPut, "/operator/v1/billing/pricing/default-prices", requirePlatformSession, putDefaultPrices(ctx)),
			billingRoute(http.MethodGet, "/operator/v1/billing/pricing/revisions", requirePlatformSession, listPricingRevisions(ctx)),
			billingRoute(http.MethodGet, "/operator/v1/billing/plans", requirePlatformSession, listPricePlans(ctx)),
			billingRoute(http.MethodPost, "/operator/v1/billing/plans", requirePlatformSession, savePricePlan(ctx, true)),
			billingRoute(http.MethodPut, "/operator/v1/billing/plans/:id", requirePlatformSession, savePricePlan(ctx, false)),
			billingRoute(http.MethodDelete, "/operator/v1/billing/plans/:id", requirePlatformSession, deletePricePlan(ctx)),
			billingRoute(http.MethodPut, "/operator/v1/billing/tenants/:id/plan", requirePlatformSession, setTenantPricePlan(ctx)),
		})
		// Billing settings an operator saves: the signup grant.
		//
		// 运维保存的计费设置：注册赠送美元。
		server.AddRoutes([]rest.Route{
			billingRoute(http.MethodGet, "/operator/v1/billing/settings", requirePlatformSession, getBillingSettings(ctx)),
			billingRoute(http.MethodPut, "/operator/v1/billing/settings", requirePlatformSession, putBillingSettings(ctx)),
		})
		// Prices as charging resolves them now: every alias under one plan
		// for the operator, the caller's own under its plan for a tenant.
		//
		// 按扣费当前的解析方式得出的价格：运维看所有别名在某个方案下的价格，租户看自己方案
		// 下的价格。
		server.AddRoutes([]rest.Route{
			billingRoute(http.MethodGet, "/operator/v1/billing/effective-prices", requirePlatformSession, getEffectivePrices(ctx)),
			billingRoute(http.MethodGet, "/admin/v1/billing/prices", requireSession, getTenantPrices(ctx)),
		})
		// The price catalog: the official price list, and the review of the
		// upstream changes that do not take effect on their own. A manual
		// sync fetches the upstream list, so it gets the fetch's bound.
		//
		// 价目表：官方单价，以及对不能自动生效的上游变动的审核。手动同步要拉取上游价目表，
		// 因此使用拉取的时限。
		server.AddRoutes([]rest.Route{
			billingRoute(http.MethodGet, "/operator/v1/billing/catalog", requirePlatformSession, listPriceCatalog(ctx)),
			billingRoute(http.MethodGet, "/operator/v1/billing/catalog/pending", requirePlatformSession, listCatalogPending(ctx)),
			billingRoute(http.MethodGet, "/operator/v1/billing/catalog/pending/approve-all", requirePlatformSession, previewCatalogBatch(ctx)),
			billingRoute(http.MethodPost, "/operator/v1/billing/catalog/pending/approve", requirePlatformSession, decideCatalogPending(ctx, true)),
			billingRoute(http.MethodPost, "/operator/v1/billing/catalog/pending/reject", requirePlatformSession, decideCatalogPending(ctx, false)),
		})
		server.AddRoutes([]rest.Route{
			billingRoute(http.MethodPost, "/operator/v1/billing/catalog/pending/approve-all", requirePlatformSession, approveCatalogBatch(ctx)),
		}, rest.WithTimeout(CatalogBatchTimeout))
		server.AddRoutes([]rest.Route{
			billingRoute(http.MethodPost, "/operator/v1/billing/catalog/sync", requirePlatformSession, syncPriceCatalog(ctx)),
		}, rest.WithTimeout(CatalogSyncTimeout))
	}
	// Alipay (一人付) redeems quota bought in Alipay into credits. Its routes
	// call 一人付, so they get the provider-call bound.
	//
	// 支付宝（一人付）把在支付宝购买的额度兑换为美元。这些路由会调用一人付，因此使用
	// 服务商调用的时限。
	if ctx.Config.Billing.Enabled && ctx.Config.Billing.Alipay.Enabled {
		server.AddRoutes([]rest.Route{
			billingRoute(http.MethodGet, "/admin/v1/billing/alipay", requireSession, alipayOverview(ctx)),
			billingRoute(http.MethodPost, "/admin/v1/billing/alipay/purchases", requireSession, alipayPurchase(ctx)),
			billingRoute(http.MethodPost, "/admin/v1/billing/alipay/redemptions", requireSession, alipayRedeem(ctx)),
			billingRoute(http.MethodGet, "/admin/v1/billing/alipay/redemptions", requireSession, listAlipayRedemptions(ctx)),
			billingRoute(http.MethodPost, "/admin/v1/billing/alipay/redemptions/:id/refresh", requireSession, alipayRefresh(ctx)),
			billingRoute(http.MethodPost, "/admin/v1/billing/presales/:id/alipay", requireSession, presaleAlipayCheckout(ctx)),
		}, rest.WithTimeout(AlipayCallTimeout))
	}
	// The Dodo webhook and the customer portal are Dodo's alone.
	//
	// Dodo webhook 与客户门户只属于 Dodo。
	dodo := ctx.Config.Billing.Enabled && ctx.Config.Billing.DodoConfigured()
	ezfp := ctx.Config.Billing.Enabled && ctx.Config.Billing.Ezfp.Enabled
	if dodo {
		server.AddRoutes([]rest.Route{
			{Method: http.MethodPost, Path: "/billing/v1/dodo/webhook", Handler: instrumented(ctx.MetricsRegistry, "/billing/v1/dodo/webhook", billingWebhook(ctx))},
		}, rest.WithMaxBytes(MaxBillingWebhookBytes))
		server.AddRoutes([]rest.Route{
			billingRoute(http.MethodPost, "/admin/v1/billing/portal", requireSession, billingPortal(ctx)),
		}, rest.WithTimeout(BillingCallTimeout))
	}
	// Credit packages, the three fiat checkouts and refunds go through a fiat
	// provider, Dodo or 易支付, and exist when either is configured.
	//
	// 充值包、三种法币结账与退款都经法币服务商（Dodo 或易支付），配置了其一时存在。
	if dodo || ezfp {
		server.AddRoutes([]rest.Route{
			billingRoute(http.MethodGet, "/operator/v1/billing/packages", requirePlatformSession, listCreditPackages(ctx)),
			billingRoute(http.MethodPost, "/operator/v1/billing/packages", requirePlatformSession, saveCreditPackage(ctx, true)),
			billingRoute(http.MethodPut, "/operator/v1/billing/packages/:id", requirePlatformSession, saveCreditPackage(ctx, false)),
			billingRoute(http.MethodPost, "/admin/v1/billing/orders/:id/refund-requests", requireSession, requestRefund(ctx)),
			billingRoute(http.MethodGet, "/admin/v1/billing/refund-requests", requireSession, listRefundRequests(ctx, false)),
			billingRoute(http.MethodPost, "/admin/v1/billing/refund-requests/:id/cancel", requireSession, cancelRefundRequest(ctx)),
			billingRoute(http.MethodGet, "/operator/v1/billing/refund-requests", requirePlatformSession, listRefundRequests(ctx, true)),
			billingRoute(http.MethodPost, "/operator/v1/billing/refund-requests/:id/reject", requirePlatformSession, reviewRefundRequest(ctx, refundActionReject)),
			billingRoute(http.MethodPost, "/operator/v1/billing/refund-requests/:id/fail", requirePlatformSession, reviewRefundRequest(ctx, refundActionFail)),
		})
		server.AddRoutes([]rest.Route{
			billingRoute(http.MethodPost, "/admin/v1/billing/checkout", requireSession, createCheckout(ctx)),
			billingRoute(http.MethodPost, "/admin/v1/billing/accounts/:id/checkout", requireSession, accountCheckout(ctx)),
			billingRoute(http.MethodPost, "/admin/v1/billing/presales/:id/checkout", requireSession, presaleCheckout(ctx)),
			billingRoute(http.MethodPost, "/operator/v1/billing/refund-requests/:id/approve", requirePlatformSession, reviewRefundRequest(ctx, refundActionApprove)),
			billingRoute(http.MethodPost, "/operator/v1/billing/orders/:id/refund", requirePlatformSession, createOperatorRefund(ctx)),
		}, rest.WithTimeout(BillingCallTimeout))
	}
	// 易支付 notifies by GET (and some deployments by POST) to a public route:
	// it cannot hold a session, and its RSA signature authenticates it. The
	// refresh route asks 易支付 about one order, so it gets the provider-call
	// bound.
	//
	// 易支付以 GET（部分部署以 POST）向公开路由投递通知：它无法持有会话，认证它的是 RSA
	// 签名。refresh 路由就一个订单询问易支付，因此使用服务商调用的时限。
	if ezfp {
		server.AddRoutes([]rest.Route{
			{Method: http.MethodGet, Path: "/billing/v1/ezfp/notify", Handler: instrumented(ctx.MetricsRegistry, "/billing/v1/ezfp/notify", ezfpNotify(ctx))},
			{Method: http.MethodPost, Path: "/billing/v1/ezfp/notify", Handler: instrumented(ctx.MetricsRegistry, "/billing/v1/ezfp/notify", ezfpNotify(ctx))},
		}, rest.WithMaxBytes(MaxEzfpNotifyBytes))
		server.AddRoutes([]rest.Route{
			billingRoute(http.MethodPost, "/admin/v1/billing/orders/:id/refresh", requireSession, refreshEzfpOrder(ctx)),
		}, rest.WithTimeout(BillingCallTimeout))
	}

	// Tenant-owned nodes are mounted only while they are in effect, like
	// billing only when enabled.
	//
	// 商户自有节点只在生效时挂载，与计费只在开启时挂载相同。
	if ctx.Config.TenantNodes.Active(ctx.Config.Registry) {
		server.AddRoutes([]rest.Route{
			{Method: http.MethodGet, Path: "/admin/v1/nodes", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/nodes", requireSession(ctx, listTenantNodes(ctx)))},
			{Method: http.MethodPost, Path: "/admin/v1/nodes", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/nodes", requireSession(ctx, createTenantNode(ctx)))},
			{Method: http.MethodDelete, Path: "/admin/v1/nodes/:node_id", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/nodes/:node_id", requireSession(ctx, revokeTenantNode(ctx)))},
		})
		if ctx.RemoteProviderRouter != nil {
			const path = "/admin/v1/nodes/:node_id/providers"
			server.AddRoutes([]rest.Route{
				{Method: http.MethodGet, Path: path, Handler: instrumented(ctx.MetricsRegistry, path, requireSession(ctx, listNodeProviders(ctx, "node_id")))},
				{Method: http.MethodPut, Path: path + "/:runtime_id", Handler: instrumented(ctx.MetricsRegistry, path+"/:runtime_id", requireSession(ctx, putNodeProvider(ctx, "node_id")))},
				{Method: http.MethodDelete, Path: path + "/:runtime_id", Handler: instrumented(ctx.MetricsRegistry, path+"/:runtime_id", requireSession(ctx, deleteNodeProvider(ctx, "node_id")))},
			})
		}
		if ctx.Config.AgentInstall.Issuing(ctx.Config.Registry) {
			server.AddRoutes([]rest.Route{
				{Method: http.MethodPost, Path: "/admin/v1/nodes/install-codes", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/nodes/install-codes", requireSession(ctx, createTenantInstall(ctx)))},
			})
		}
	}

	// Agent install codes: the operator issuing route needs
	// AgentInstall.PublicURL; the redeem and CA routes the Gateway calls need
	// only a complete Registry block and are guarded by the shared
	// InternalToken like the other Gateway-facing endpoints.
	//
	// Agent 安装兑换码：运维签发路由需要 AgentInstall.PublicURL；Gateway 调用的兑换与 CA
	// 路由只需要 Registry 配置齐全，并与其他面向 Gateway 的端点一样由共享的 InternalToken
	// 守卫。
	if ctx.Config.AgentInstall.Issuing(ctx.Config.Registry) {
		server.AddRoutes([]rest.Route{
			{Method: http.MethodPost, Path: "/operator/v1/agent-install-codes", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/agent-install-codes", requirePlatformSession(ctx, createOperatorInstall(ctx)))},
		})
	}
	if ctx.Config.AgentInstall.Serving(ctx.Config.Registry) {
		server.AddRoutes([]rest.Route{
			{Method: http.MethodPost, Path: "/internal/v1/agent-install/redeem", Handler: instrumented(ctx.MetricsRegistry, "/internal/v1/agent-install/redeem", requireSharedSecret(ctx.Config.InternalToken, redeemInstallCode(ctx)))},
			{Method: http.MethodGet, Path: "/internal/v1/agent-install/ca", Handler: instrumented(ctx.MetricsRegistry, "/internal/v1/agent-install/ca", requireSharedSecret(ctx.Config.InternalToken, installCA(ctx)))},
		})
	}

	server.AddRoutes([]rest.Route{
		{Method: http.MethodDelete, Path: "/admin/v1/auth/session", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/auth/session", requireSession(ctx, sessionAction(ctx.Logic.Logout)))},
		{Method: http.MethodPost, Path: "/admin/v1/auth/session/handoff", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/auth/session/handoff", requireSession(ctx, handoffSession(ctx)))},
		{Method: http.MethodPost, Path: "/admin/v1/auth/password", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/auth/password", requireSession(ctx, changeOwnPassword(ctx)))},
		{Method: http.MethodPost, Path: "/admin/v1/auth/sessions/revoke", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/auth/sessions/revoke", requireSession(ctx, sessionAction(ctx.Logic.RevokeOwnSessions)))},
		{Method: http.MethodDelete, Path: "/operator/v1/auth/session", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/auth/session", requirePlatformSession(ctx, sessionAction(ctx.Logic.Logout)))},
		{Method: http.MethodPost, Path: "/operator/v1/auth/password", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/auth/password", requirePlatformSession(ctx, changeOwnPlatformPassword(ctx)))},
		{Method: http.MethodPost, Path: "/operator/v1/auth/sessions/revoke", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/auth/sessions/revoke", requirePlatformSession(ctx, sessionAction(ctx.Logic.RevokeOwnSessions)))},
		{Method: http.MethodGet, Path: "/operator/v1/operators", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/operators", requirePlatformSession(ctx, listPlatformOperators(ctx)))},
		{Method: http.MethodPost, Path: "/operator/v1/operators", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/operators", requirePlatformSession(ctx, createPlatformOperatorAs(ctx)))},
		{Method: http.MethodPut, Path: "/operator/v1/operators/:id/password", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/operators/:id/password", requirePlatformSession(ctx, resetPlatformOperatorPassword(ctx)))},
		{Method: http.MethodPost, Path: "/operator/v1/operators/:id/disable", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/operators/:id/disable", requirePlatformSession(ctx, platformOperatorLifecycleAction(ctx.Logic.DisablePlatformOperator)))},
		{Method: http.MethodPost, Path: "/operator/v1/operators/:id/enable", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/operators/:id/enable", requirePlatformSession(ctx, platformOperatorLifecycleAction(ctx.Logic.EnablePlatformOperator)))},
		{Method: http.MethodPost, Path: "/operator/v1/operators/:id/sessions/revoke", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/operators/:id/sessions/revoke", requirePlatformSession(ctx, platformOperatorLifecycleAction(ctx.Logic.RevokePlatformOperatorSessions)))},
		{Method: http.MethodGet, Path: "/admin/v1/users", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/users", requireSession(ctx, listUsers(ctx)))},
		{Method: http.MethodPost, Path: "/admin/v1/users", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/users", requireSession(ctx, createUser(ctx)))},
		{Method: http.MethodPut, Path: "/admin/v1/users/:id/password", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/users/:id/password", requireSession(ctx, resetUserPassword(ctx)))},
		{Method: http.MethodPut, Path: "/admin/v1/users/:id/role", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/users/:id/role", requireSession(ctx, changeUserRole(ctx)))},
		{Method: http.MethodPost, Path: "/admin/v1/users/:id/disable", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/users/:id/disable", requireSession(ctx, userLifecycleAction(ctx.Logic.DisableUser)))},
		{Method: http.MethodPost, Path: "/admin/v1/users/:id/enable", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/users/:id/enable", requireSession(ctx, userLifecycleAction(ctx.Logic.EnableUser)))},
		{Method: http.MethodDelete, Path: "/admin/v1/users/:id", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/users/:id", requireSession(ctx, userLifecycleAction(ctx.Logic.DeleteUser)))},
		{Method: http.MethodPost, Path: "/admin/v1/users/:id/sessions/revoke", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/users/:id/sessions/revoke", requireSession(ctx, userLifecycleAction(ctx.Logic.RevokeUserSessions)))},
		{Method: http.MethodGet, Path: "/admin/v1/apikeys", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/apikeys", requireSession(ctx, listAPIKeys(ctx)))},
		{Method: http.MethodPost, Path: "/admin/v1/apikeys", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/apikeys", requireSession(ctx, createAPIKey(ctx)))},
		{Method: http.MethodDelete, Path: "/admin/v1/apikeys/:id", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/apikeys/:id", requireSession(ctx, revokeAPIKey(ctx)))},
		{Method: http.MethodDelete, Path: "/admin/v1/apikeys/:id/permanent", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/apikeys/:id/permanent", requireSession(ctx, deleteAPIKey(ctx)))},
		{Method: http.MethodGet, Path: "/admin/v1/tenants/current", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/tenants/current", requireSession(ctx, currentTenant(ctx)))},
		{Method: http.MethodPut, Path: "/admin/v1/tenants/limits", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/tenants/limits", requireSession(ctx, setTenantLimits(ctx)))},
		{Method: http.MethodPut, Path: "/admin/v1/tenants/claude-prompt-cache", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/tenants/claude-prompt-cache", requireSession(ctx, setClaudePromptCache(ctx)))},
		{Method: http.MethodGet, Path: "/admin/v1/storage", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/storage", requireSession(ctx, getTenantStorage(ctx)))},
		{Method: http.MethodPut, Path: "/admin/v1/storage", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/storage", requireSession(ctx, putTenantStorage(ctx)))},
		{Method: http.MethodDelete, Path: "/admin/v1/storage", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/storage", requireSession(ctx, deleteTenantStorage(ctx)))},
		{Method: http.MethodGet, Path: "/admin/v1/ark", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/ark", requireSession(ctx, getArk(ctx)))},
		{Method: http.MethodPut, Path: "/admin/v1/ark", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/ark", requireSession(ctx, putArk(ctx)))},
		{Method: http.MethodDelete, Path: "/admin/v1/ark", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/ark", requireSession(ctx, deleteArk(ctx)))},
		{Method: http.MethodGet, Path: "/admin/v1/ark/tasks", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/ark/tasks", requireSession(ctx, listArkTasks(ctx)))},
		{Method: http.MethodDelete, Path: "/admin/v1/ark/tasks/:task_id", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/ark/tasks/:task_id", requireSession(ctx, deleteArkTask(ctx)))},
		{Method: http.MethodGet, Path: "/operator/v1/email", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/email", requirePlatformSession(ctx, getEmailSettings(ctx)))},
		{Method: http.MethodPut, Path: "/operator/v1/email", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/email", requirePlatformSession(ctx, putEmailSettings(ctx)))},
		{Method: http.MethodDelete, Path: "/operator/v1/email", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/email", requirePlatformSession(ctx, deleteEmailSettings(ctx)))},
		{Method: http.MethodPost, Path: "/operator/v1/email/test", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/email/test", requirePlatformSession(ctx, sendTestEmail(ctx)))},
		{Method: http.MethodGet, Path: "/operator/v1/ark", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/ark", requirePlatformSession(ctx, getArk(ctx)))},
		{Method: http.MethodPut, Path: "/operator/v1/ark", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/ark", requirePlatformSession(ctx, putArk(ctx)))},
		{Method: http.MethodDelete, Path: "/operator/v1/ark", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/ark", requirePlatformSession(ctx, deleteArk(ctx)))},
		{Method: http.MethodGet, Path: "/operator/v1/ark/tasks", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/ark/tasks", requirePlatformSession(ctx, listArkTasks(ctx)))},
		{Method: http.MethodDelete, Path: "/operator/v1/ark/tasks/:task_id", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/ark/tasks/:task_id", requirePlatformSession(ctx, deleteArkTask(ctx)))},
		{Method: http.MethodGet, Path: "/admin/v1/audit", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/audit", requireSession(ctx, listAudit(ctx)))},
		{Method: http.MethodGet, Path: "/operator/v1/audit", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/audit", requirePlatformSession(ctx, listAudit(ctx)))},
		{Method: http.MethodGet, Path: "/operator/v1/metrics/history", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/metrics/history", requirePlatformSession(ctx, metricsHistory(ctx)))},
		// Job history (STATUS.md's J07) reads the jobs table directly and is
		// mounted here, unconditionally, unlike the Fleet-backed live view
		// further down: it has no dependency on a configured Gateway read
		// path, so a deployment without one still gets to see what it ran.
		//
		// Job 历史（STATUS.md 的 J07）直接读 jobs 表，无条件挂载在这里，
		// 与下面由 Fleet 支撑的实时视图不同：它不依赖任何已配置的 Gateway
		// 读取路径，因此没有配置那条路径的部署，依然能看到自己跑过什么。
		{Method: http.MethodGet, Path: "/admin/v1/jobs/history", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/jobs/history", requireSession(ctx, listJobHistory(ctx)))},
		{Method: http.MethodGet, Path: "/admin/v1/jobs/history/:id", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/jobs/history/:id", requireSession(ctx, getJobHistory(ctx)))},
		// Request search (STATUS.md's P09/C28): the tenant self-service view
		// and the platform cross-tenant view, mirroring how job history sits
		// next to /operator/v1/audit above — read-only, session-scoped
		// searches over an append-only table.
		//
		// 请求检索（STATUS.md 的 P09/C28）：租户自助视角与平台跨租户视角，
		// 与上面 job 历史紧挨着 /operator/v1/audit 的安排一致——都是针对一张
		// 只追加表的、由会话限定范围的只读检索。
		{Method: http.MethodGet, Path: "/admin/v1/requests", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/requests", requireSession(ctx, listRequestLogsTenant(ctx)))},
		{Method: http.MethodGet, Path: "/operator/v1/requests", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/requests", requirePlatformSession(ctx, listRequestLogsOperator(ctx)))},
		// Usage-ledger settlement queries (STATUS.md's P2 usage ledger): the
		// tenant self-service view and the platform cross-tenant view, sitting
		// next to request search above for the same reason — read-only,
		// session-scoped aggregation over an append-only table.
		//
		// 用量账本结算查询（STATUS.md 的 P2 用量账本）：租户自助视角与平台
		// 跨租户视角，紧挨着上面的请求检索，理由相同——都是针对一张只追加表
		// 的、由会话限定范围的只读聚合。
		{Method: http.MethodGet, Path: "/admin/v1/usage/summary", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/usage/summary", requireSession(ctx, summarizeUsageTenant(ctx)))},
		{Method: http.MethodGet, Path: "/operator/v1/usage/summary", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/usage/summary", requirePlatformSession(ctx, summarizeUsageOperator(ctx)))},
		// Per-request usage, with costs when billing is on
		// (.scratch/token-pricing). / 逐笔用量，开启计费时带费用（.scratch/token-pricing）。
		{Method: http.MethodGet, Path: "/admin/v1/usage/records", Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/usage/records", requireSession(ctx, listUsageRecordsTenant(ctx)))},
		{Method: http.MethodGet, Path: "/operator/v1/usage/records", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/usage/records", requirePlatformSession(ctx, listUsageRecordsOperator(ctx)))},
		// Alert rule CRUD (STATUS.md's P09/C29), platform-wide like fleet
		// metrics themselves.
		//
		// 告警规则 CRUD（STATUS.md 的 P09/C29），与它评估的机群指标一样是
		// 平台级的。
		{Method: http.MethodPost, Path: "/operator/v1/alert-rules", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/alert-rules", requirePlatformSession(ctx, createAlertRule(ctx)))},
		{Method: http.MethodGet, Path: "/operator/v1/alert-rules", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/alert-rules", requirePlatformSession(ctx, listAlertRules(ctx)))},
		{Method: http.MethodGet, Path: "/operator/v1/alert-rules/:id", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/alert-rules/:id", requirePlatformSession(ctx, getAlertRule(ctx)))},
		{Method: http.MethodPatch, Path: "/operator/v1/alert-rules/:id", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/alert-rules/:id", requirePlatformSession(ctx, updateAlertRule(ctx)))},
		{Method: http.MethodDelete, Path: "/operator/v1/alert-rules/:id", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/alert-rules/:id", requirePlatformSession(ctx, deleteAlertRule(ctx)))},
		{Method: http.MethodGet, Path: "/operator/v1/alerts", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/alerts", requirePlatformSession(ctx, listAlerts(ctx)))},
		{Method: http.MethodPost, Path: "/operator/v1/alerts/:id/acknowledge", Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/alerts/:id/acknowledge", requirePlatformSession(ctx, acknowledgeAlert(ctx)))},
	})

	server.AddRoutes([]rest.Route{
		{
			Method:  http.MethodPost,
			Path:    "/admin/v1/tenants",
			Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/tenants", requireSharedSecret(ctx.Config.BootstrapToken, createTenant(ctx))),
		},
		// Platform operator bootstrap (STATUS.md's P01) reuses the same
		// BootstrapToken as tenant creation — see createPlatformOperator's
		// doc comment for why a second secret meaning the same thing would
		// not add anything.
		//
		// 平台运维账户的引导（STATUS.md 的 P01）复用与租户创建相同的
		// BootstrapToken——为什么再引入一个含义相同的密钥不会带来任何好处，
		// 见 createPlatformOperator 的文档注释。
		{
			Method:  http.MethodPost,
			Path:    "/admin/v1/platform/operators",
			Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/platform/operators", requireSharedSecret(ctx.Config.BootstrapToken, createPlatformOperator(ctx))),
		},
	})

	server.AddRoutes([]rest.Route{
		{
			Method:  http.MethodPost,
			Path:    "/internal/v1/apikeys/verify",
			Handler: instrumented(ctx.MetricsRegistry, "/internal/v1/apikeys/verify", requireSharedSecret(ctx.Config.InternalToken, verifyKey(ctx))),
		},
	})
	server.AddRoutes([]rest.Route{
		{
			Method:  http.MethodPost,
			Path:    "/internal/v1/sessions/verify",
			Handler: instrumented(ctx.MetricsRegistry, "/internal/v1/sessions/verify", requireSharedSecret(ctx.Config.InternalToken, verifySession(ctx))),
		},
	})
	server.AddRoutes([]rest.Route{
		{
			Method:  http.MethodGet,
			Path:    "/internal/v1/apikeys/revocations/watch",
			Handler: instrumented(ctx.MetricsRegistry, "/internal/v1/apikeys/revocations/watch", requireSharedSecret(ctx.Config.InternalToken, watchAPIKeyRevocations(ctx))),
		},
	}, rest.WithTimeout(revocationWatchWait+time.Second))
	// The Job persistence endpoints (STATUS.md's J04) share the same
	// InternalToken as key verification above: both are the Gateway talking
	// to this service about its own callers' business, not a person acting
	// in a tenant's session, and both already accept the same known cost of
	// a shared secret over mTLS — see the service README's 已知缺口.
	//
	// Job 持久化端点（STATUS.md 的 J04）与上面的 key 校验共用同一个
	// InternalToken：两者都是 Gateway 就自己调用方的业务在与本服务对话，而不是
	// 某个人在租户会话里的操作，且两者已经接受了共享密钥而非 mTLS 这个同样已知
	// 的代价——见服务 README 的「已知缺口」。
	server.AddRoutes([]rest.Route{
		{
			Method:  http.MethodPost,
			Path:    "/internal/v1/jobs",
			Handler: instrumented(ctx.MetricsRegistry, "/internal/v1/jobs", requireSharedSecret(ctx.Config.InternalToken, createJob(ctx))),
		},
		// /jobs/active is registered ahead of /jobs/:id and relies on
		// go-zero's router preferring a literal path segment over a param
		// one at the same depth — e2e/jobs_e2e_test.go's
		// TestListActiveJobsForRouteRoutesAheadOfTheParameterizedGetJobRoute
		// pins that behavior so a router upgrade that changed it would be
		// caught here rather than by a Gateway recovery sweep silently
		// hitting the wrong handler.
		//
		// /jobs/active 排在 /jobs/:id 之前，依赖 go-zero 的路由器在同一深度上
		// 优先选择字面路径段而不是参数段这条行为。e2e/jobs_e2e_test.go 的
		// TestListActiveJobsForRouteRoutesAheadOfTheParameterizedGetJobRoute
		// 把这个行为钉住，好让路由器升级一旦改变了它，能在这里被发现，而不是
		// 让 Gateway 的恢复扫描默默命中错误的 handler。
		{
			Method:  http.MethodGet,
			Path:    "/internal/v1/jobs/active",
			Handler: instrumented(ctx.MetricsRegistry, "/internal/v1/jobs/active", requireSharedSecret(ctx.Config.InternalToken, listActiveJobsForRoute(ctx))),
		},
		{
			Method:  http.MethodGet,
			Path:    "/internal/v1/jobs/:id",
			Handler: instrumented(ctx.MetricsRegistry, "/internal/v1/jobs/:id", requireSharedSecret(ctx.Config.InternalToken, getJob(ctx))),
		},
		{
			Method:  http.MethodPatch,
			Path:    "/internal/v1/jobs/:id/state",
			Handler: instrumented(ctx.MetricsRegistry, "/internal/v1/jobs/:id/state", requireSharedSecret(ctx.Config.InternalToken, updateJobState(ctx))),
		},
		{
			Method:  http.MethodPost,
			Path:    "/internal/v1/jobs/:id/artifacts",
			Handler: instrumented(ctx.MetricsRegistry, "/internal/v1/jobs/:id/artifacts", requireSharedSecret(ctx.Config.InternalToken, createJobArtifact(ctx))),
		},
		{
			Method:  http.MethodGet,
			Path:    "/internal/v1/jobs/:id/artifacts",
			Handler: instrumented(ctx.MetricsRegistry, "/internal/v1/jobs/:id/artifacts", requireSharedSecret(ctx.Config.InternalToken, listJobArtifacts(ctx))),
		},
		{
			Method:  http.MethodDelete,
			Path:    "/internal/v1/jobs/:id/artifacts/:artifact_id",
			Handler: instrumented(ctx.MetricsRegistry, "/internal/v1/jobs/:id/artifacts/:artifact_id", requireSharedSecret(ctx.Config.InternalToken, deleteJobArtifact(ctx))),
		},
		{
			Method:  http.MethodGet,
			Path:    "/internal/v1/job-artifacts/expired",
			Handler: instrumented(ctx.MetricsRegistry, "/internal/v1/job-artifacts/expired", requireSharedSecret(ctx.Config.InternalToken, listExpiredJobArtifacts(ctx))),
		},
		{
			Method:  http.MethodGet,
			Path:    "/internal/v1/artifacts/:artifact_id",
			Handler: instrumented(ctx.MetricsRegistry, "/internal/v1/artifacts/:artifact_id", requireSharedSecret(ctx.Config.InternalToken, getArtifactRoute(ctx))),
		},
		// Response-turn persistence (STATUS.md's P2 "Responses 持久会话") shares
		// the same InternalToken as the Job endpoints above, for the same
		// reason: a Gateway replica reporting its own callers' business, not a
		// person in a tenant session.
		//
		// Response-turn 持久化（STATUS.md 的 P2「Responses 持久会话」）与上面的
		// Job 端点共用同一个 InternalToken，理由相同：这是 Gateway 副本在报告
		// 自己调用方的业务，而不是某个人在租户会话里的操作。
		{
			Method:  http.MethodPost,
			Path:    "/internal/v1/responses",
			Handler: instrumented(ctx.MetricsRegistry, "/internal/v1/responses", requireSharedSecret(ctx.Config.InternalToken, createResponseTurn(ctx))),
		},
		{
			Method:  http.MethodGet,
			Path:    "/internal/v1/responses/:id",
			Handler: instrumented(ctx.MetricsRegistry, "/internal/v1/responses/:id", requireSharedSecret(ctx.Config.InternalToken, getResponseTurn(ctx))),
		},
		// Studio conversations are written by the Gateway on behalf of a
		// member whose session it verified, so they share the InternalToken.
		//
		// Studio 对话由 Gateway 代表已校验会话的成员写入，因此同样使用 InternalToken。
		{
			Method:  http.MethodPost,
			Path:    "/internal/v1/studio/conversations",
			Handler: instrumented(ctx.MetricsRegistry, "/internal/v1/studio/conversations", requireSharedSecret(ctx.Config.InternalToken, createStudioConversation(ctx))),
		},
		{
			Method:  http.MethodGet,
			Path:    "/internal/v1/studio/conversations",
			Handler: instrumented(ctx.MetricsRegistry, "/internal/v1/studio/conversations", requireSharedSecret(ctx.Config.InternalToken, listStudioConversations(ctx))),
		},
		{
			Method:  http.MethodGet,
			Path:    "/internal/v1/studio/conversations/:id",
			Handler: instrumented(ctx.MetricsRegistry, "/internal/v1/studio/conversations/:id", requireSharedSecret(ctx.Config.InternalToken, getStudioConversation(ctx))),
		},
		{
			Method:  http.MethodPatch,
			Path:    "/internal/v1/studio/conversations/:id",
			Handler: instrumented(ctx.MetricsRegistry, "/internal/v1/studio/conversations/:id", requireSharedSecret(ctx.Config.InternalToken, updateStudioConversation(ctx))),
		},
		{
			Method:  http.MethodDelete,
			Path:    "/internal/v1/studio/conversations/:id",
			Handler: instrumented(ctx.MetricsRegistry, "/internal/v1/studio/conversations/:id", requireSharedSecret(ctx.Config.InternalToken, deleteStudioConversation(ctx))),
		},
		{
			Method:  http.MethodGet,
			Path:    "/internal/v1/studio/conversations/:id/messages",
			Handler: instrumented(ctx.MetricsRegistry, "/internal/v1/studio/conversations/:id/messages", requireSharedSecret(ctx.Config.InternalToken, listStudioMessages(ctx))),
		},
		{
			Method:  http.MethodPost,
			Path:    "/internal/v1/studio/conversations/:id/turns",
			Handler: instrumented(ctx.MetricsRegistry, "/internal/v1/studio/conversations/:id/turns", requireSharedSecret(ctx.Config.InternalToken, beginStudioTurn(ctx))),
		},
		{
			Method:  http.MethodPost,
			Path:    "/internal/v1/studio/conversations/:id/replies",
			Handler: instrumented(ctx.MetricsRegistry, "/internal/v1/studio/conversations/:id/replies", requireSharedSecret(ctx.Config.InternalToken, appendStudioReply(ctx))),
		},
		// Tenants' own object storage, read by the Gateway with credentials.
		// 租户自有对象存储，由 Gateway 连同凭据读取。
		{
			Method:  http.MethodGet,
			Path:    "/internal/v1/tenants/:tenant_id/storage",
			Handler: instrumented(ctx.MetricsRegistry, "/internal/v1/tenants/:tenant_id/storage", requireSharedSecret(ctx.Config.InternalToken, internalTenantStorage(ctx))),
		},
		// The Volcengine Ark key a tenant's Studio video node uses, read by
		// the Gateway with the key.
		// 租户 Studio 视频节点使用的火山方舟 Key，由 Gateway 连同 Key 读取。
		{
			Method:  http.MethodGet,
			Path:    "/internal/v1/tenants/:tenant_id/ark",
			Handler: instrumented(ctx.MetricsRegistry, "/internal/v1/tenants/:tenant_id/ark", requireSharedSecret(ctx.Config.InternalToken, internalArk(ctx))),
		},
		{
			Method:  http.MethodGet,
			Path:    "/internal/v1/tenant-storage/retained",
			Handler: instrumented(ctx.MetricsRegistry, "/internal/v1/tenant-storage/retained", requireSharedSecret(ctx.Config.InternalToken, listRetainedTenantStorage(ctx))),
		},
		// Every object the platform writes to object storage, registered by
		// the Gateway before and after the write and listed by its cleanup.
		// 平台写进对象存储的每个对象：Gateway 在写入前后登记，清理时列举。
		{Method: http.MethodPut, Path: "/internal/v1/files/:id", Handler: instrumented(ctx.MetricsRegistry, "/internal/v1/files/:id", requireSharedSecret(ctx.Config.InternalToken, registerFile(ctx)))},
		{Method: http.MethodPost, Path: "/internal/v1/files/:id/complete", Handler: instrumented(ctx.MetricsRegistry, "/internal/v1/files/:id/complete", requireSharedSecret(ctx.Config.InternalToken, completeFile(ctx)))},
		{Method: http.MethodDelete, Path: "/internal/v1/files/:id", Handler: instrumented(ctx.MetricsRegistry, "/internal/v1/files/:id", requireSharedSecret(ctx.Config.InternalToken, deleteFile(ctx)))},
		{Method: http.MethodGet, Path: "/internal/v1/files", Handler: instrumented(ctx.MetricsRegistry, "/internal/v1/files", requireSharedSecret(ctx.Config.InternalToken, listFiles(ctx)))},
		// Studio flows and their runs, written by the Gateway the same way.
		// Studio 编排及其运行，同样由 Gateway 写入。
		studioRoute(ctx, http.MethodPost, "/internal/v1/studio/image-projects", imageProject),
		studioRoute(ctx, http.MethodPost, "/internal/v1/studio/collab/rooms", createCollabRoom),
		studioRoute(ctx, http.MethodGet, "/internal/v1/studio/collab/rooms", listCollabRooms),
		studioRoute(ctx, http.MethodGet, "/internal/v1/studio/collab/rooms/:id", getCollabRoom),
		studioRoute(ctx, http.MethodDelete, "/internal/v1/studio/collab/rooms/:id", deleteCollabRoom),
		studioRoute(ctx, http.MethodGet, "/internal/v1/studio/collab/rooms/:id/events", listCollabEvents),
		studioRoute(ctx, http.MethodPost, "/internal/v1/studio/collab/rooms/:id/commands", commandCollabRoom),
		studioRoute(ctx, http.MethodPost, "/internal/v1/studio/collab/rooms/:id/turns/:turn/:action", updateCollabTurn),
		studioRoute(ctx, http.MethodPost, "/internal/v1/studio/collab/claim", claimCollabTurn),
		studioRoute(ctx, http.MethodGet, "/internal/v1/studio/collab/deleted", listDeletedCollabRooms),
		studioRoute(ctx, http.MethodPost, "/internal/v1/studio/collab/deleted/:id", purgeCollabRoom),
		studioRoute(ctx, http.MethodPost, "/internal/v1/studio/flows", createStudioFlow),
		studioRoute(ctx, http.MethodGet, "/internal/v1/studio/flows", listStudioFlows),
		studioRoute(ctx, http.MethodGet, "/internal/v1/studio/flows/:id", getStudioFlow),
		studioRoute(ctx, http.MethodPatch, "/internal/v1/studio/flows/:id", updateStudioFlow),
		studioRoute(ctx, http.MethodDelete, "/internal/v1/studio/flows/:id", deleteStudioFlow),
		studioRoute(ctx, http.MethodGet, "/internal/v1/studio/flows/:id/versions/:version", getStudioFlowVersion),
		studioRoute(ctx, http.MethodGet, "/internal/v1/studio/flows/:id/runs", listStudioRuns),
		studioRoute(ctx, http.MethodGet, "/internal/v1/studio/generations", listStudioGenerations),
		studioRoute(ctx, http.MethodGet, "/internal/v1/studio/prices", getStudioPrices),
		studioRoute(ctx, http.MethodPost, "/internal/v1/studio/runs", startStudioRun),
		studioRoute(ctx, http.MethodGet, "/internal/v1/studio/runs/:id", getStudioRun),
		studioRoute(ctx, http.MethodPost, "/internal/v1/studio/runs/:id/lease", renewStudioRun),
		studioRoute(ctx, http.MethodPost, "/internal/v1/studio/runs/:id/steps", recordStudioRunStep),
		studioRoute(ctx, http.MethodPost, "/internal/v1/studio/runs/:id/finish", finishStudioRun),
	})
	// Request-log push (STATUS.md's P09/C28) shares the same InternalToken as
	// the Job endpoints above, for the same reason: a Gateway replica
	// reporting its own callers' business, not a person in a tenant session.
	// It is registered in its own group, mirroring the routes/workflow-templates
	// publish endpoints above, because a batch of up to
	// httpapi.DefaultRequestLogBatchSize records does not fit the package's
	// shared 64 KiB decode limit — see MaxRequestLogsBodyBytes.
	//
	// 请求日志推送（STATUS.md 的 P09/C28）与上面的 Job 端点共用同一个
	// InternalToken，理由相同：这是 Gateway 副本在报告自己调用方的业务，而不是
	// 某个人在租户会话里的操作。它被单独注册成一组，与上面 routes/
	// workflow-templates 的发布端点做法一致，因为多达
	// httpapi.DefaultRequestLogBatchSize 条记录的一个批次，装不进本包共用的
	// 64 KiB decode 上限——见 MaxRequestLogsBodyBytes。
	server.AddRoutes([]rest.Route{
		{
			Method:  http.MethodPost,
			Path:    "/internal/v1/requestlogs",
			Handler: instrumented(ctx.MetricsRegistry, "/internal/v1/requestlogs", requireSharedSecret(ctx.Config.InternalToken, createRequestLogs(ctx))),
		},
	}, rest.WithMaxBytes(MaxRequestLogsBodyBytes))

	// Usage-ledger push (STATUS.md's P2 usage ledger) shares the same
	// InternalToken and the same "its own route group for a bigger body
	// limit" reasoning as request-log push directly above.
	//
	// 用量账本推送（STATUS.md 的 P2 用量账本）与紧邻上方的请求日志推送共用
	// 同一个 InternalToken，以及同一种"为更大的体积上限单独成组"的理由。
	server.AddRoutes([]rest.Route{
		{
			Method:  http.MethodPost,
			Path:    "/internal/v1/usagerecords",
			Handler: instrumented(ctx.MetricsRegistry, "/internal/v1/usagerecords", requireSharedSecret(ctx.Config.InternalToken, createUsageRecords(ctx))),
		},
	}, rest.WithMaxBytes(MaxUsageRecordsBodyBytes))

	// The fleet inventory is mounted only when it is configured, so a
	// deployment without an operations console has no such route rather than
	// a route that answers "not configured". It is under its own prefix
	// because a node has no tenant: there is nothing on it for a session to
	// be scoped by, and putting it in the tenant session group would mean
	// every tenant's admin could read the whole fleet.
	//
	// Its guard is requirePlatformSession, not a shared secret: STATUS.md's
	// P01 introduces the platform-operator identity this endpoint always
	// needed, so "who may read the fleet" is now a question this service can
	// answer and record an actor for, the same way any other session-guarded
	// endpoint can — see the Registry README and Console STATUS's own notes
	// on why the shared-secret version was a known, named gap.
	//
	// 机群清单只在被配置时才挂载，因此没有运维控制台的部署是根本没有这条路由，而不是
	// 有一条回答「未配置」的路由。它使用自己的路径前缀，因为节点没有租户：它身上没有
	// 任何东西可供会话限定范围，而把它放进租户会话组，就意味着每个租户的管理员都能
	// 读到整个机群。
	//
	// 它的守卫是 requirePlatformSession，不再是共享密钥：STATUS.md 的 P01 引入了
	// 本端点一直需要的平台运维身份，因此「谁可以读取机群」现在是本服务能够回答、
	// 也能记下行为人的问题，与其他任何由会话守卫的端点一样——为什么共享密钥版本是
	// 一处已知且已点名的缺口，见 Registry README 与 Console STATUS 自己的说明。
	if ctx.Fleet != nil {
		server.AddRoutes([]rest.Route{
			{
				Method:  http.MethodGet,
				Path:    "/operator/v1/nodes",
				Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/nodes", requirePlatformSession(ctx, listFleetNodes(ctx))),
			},
			{
				Method:  http.MethodGet,
				Path:    "/operator/v1/models",
				Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/models", requirePlatformSession(ctx, listFleetModels(ctx))),
			},
			{
				Method:  http.MethodGet,
				Path:    "/operator/v1/workflows",
				Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/workflows", requirePlatformSession(ctx, listOperatorWorkflows(ctx))),
			},
		})

		// The workflow menu and a tenant's own runs are tenant questions, so
		// they are session-guarded like the rest of the Admin API. They are
		// mounted here rather than in the session group above only because
		// they need a configured Gateway read path — without one this service
		// cannot see a template or a job at all, and a route that answered
		// "not configured" would be worse than no route.
		//
		// 工作流菜单与租户自己的运行是租户的问题，因此与 Admin API 的其余部分一样由
		// 会话守卫。它们挂在这里而不是上面的会话组，只是因为它们需要一条已配置的
		// Gateway 读取路径——没有它，本服务根本看不到任何模板或 job，而一条回答
		// 「未配置」的路由比没有路由更糟。
		server.AddRoutes([]rest.Route{
			{
				Method:  http.MethodGet,
				Path:    "/admin/v1/workflows",
				Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/workflows", requireSession(ctx, listWorkflows(ctx))),
			},
			{
				Method:  http.MethodGet,
				Path:    "/admin/v1/models",
				Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/models", requireSession(ctx, listTenantModels(ctx))),
			},
			{
				Method:  http.MethodGet,
				Path:    "/admin/v1/jobs",
				Handler: instrumented(ctx.MetricsRegistry, "/admin/v1/jobs", requireSession(ctx, listJobs(ctx))),
			},
		})
	}

	// Node-ops writes (STATUS.md's P01) are mounted independently of Fleet:
	// approving, disabling, enabling or maintaining a node_id is a Registry
	// operation and needs no Gateway read path at all. A deployment can run
	// these without ever configuring the fleet inventory, and does run them
	// alongside it in the ordinary case.
	//
	// 节点操作写入（STATUS.md 的 P01）与 Fleet 分开挂载：批准、禁用、启用或
	// 维护一个 node_id 是对 Registry 的操作，完全不需要任何 Gateway 读取
	// 路径。一个部署可以在从未配置机群清单的情况下运行这些端点，常规情形下
	// 也会与机群清单一同运行。
	if ctx.RegistryClient != nil {
		server.AddRoutes([]rest.Route{
			{
				Method:  http.MethodGet,
				Path:    "/operator/v1/agent-enrollment",
				Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/agent-enrollment", requirePlatformSession(ctx, agentEnrollmentCA(ctx))),
			},
			{
				Method:  http.MethodPost,
				Path:    "/operator/v1/agent-enrollment",
				Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/agent-enrollment", requirePlatformSession(ctx, createAgentEnrollment(ctx))),
			},
			{
				Method:  http.MethodGet,
				Path:    "/operator/v1/nodes/states",
				Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/nodes/states", requirePlatformSession(ctx, listNodeStates(ctx))),
			},
			{
				Method:  http.MethodPost,
				Path:    "/operator/v1/nodes/:id/approve",
				Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/nodes/:id/approve", requirePlatformSession(ctx, approveNode(ctx))),
			},
			{
				Method:  http.MethodPost,
				Path:    "/operator/v1/nodes/:id/disable",
				Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/nodes/:id/disable", requirePlatformSession(ctx, nodeOpsHandler(ctx, ctx.Logic.DisableNode))),
			},
			{
				Method:  http.MethodPost,
				Path:    "/operator/v1/nodes/:id/enable",
				Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/nodes/:id/enable", requirePlatformSession(ctx, nodeOpsHandler(ctx, ctx.Logic.EnableNode))),
			},
			{
				Method:  http.MethodDelete,
				Path:    "/operator/v1/nodes/:id",
				Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/nodes/:id", requirePlatformSession(ctx, nodeOpsHandler(ctx, ctx.Logic.DeleteNode))),
			},
			{
				Method:  http.MethodPost,
				Path:    "/operator/v1/nodes/:id/maintenance",
				Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/nodes/:id/maintenance", requirePlatformSession(ctx, nodeOpsHandler(ctx, ctx.Logic.EnterMaintenance))),
			},
			{
				Method:  http.MethodDelete,
				Path:    "/operator/v1/nodes/:id/maintenance",
				Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/nodes/:id/maintenance", requirePlatformSession(ctx, nodeOpsHandler(ctx, ctx.Logic.ExitMaintenance))),
			},
		})
	}

	// Model-pull forwarding (STATUS.md's P2 model distribution subtask two,
	// the control plane forwarding layer) is mounted independently of both
	// Fleet and RegistryClient: it reaches a third Gateway listener
	// (-model-pull-addr) with its own token, and needs neither the
	// read-only inventory nor the Registry's identity ledger to work.
	//
	// 模型拉取转发（STATUS.md 的 P2 模型分发子任务二，控制面转发层）与
	// Fleet、RegistryClient 都分开挂载：它够到的是第三个、带着自己 token 的
	// Gateway 监听器（-model-pull-addr），既不需要只读清单，也不需要
	// Registry 的身份账本。
	// Remote provider provisioning reaches its own Gateway listener
	// (-remote-providers-addr); operators manage platform nodes only.
	//
	// 远程供应商下发够到它自己的 Gateway 监听器（-remote-providers-addr）；运维只管理平台节点。
	if ctx.RemoteProviderRouter != nil {
		const path = "/operator/v1/nodes/:id/providers"
		server.AddRoutes([]rest.Route{
			{Method: http.MethodGet, Path: path, Handler: instrumented(ctx.MetricsRegistry, path, requirePlatformSession(ctx, listNodeProviders(ctx, "id")))},
			{Method: http.MethodPut, Path: path + "/:runtime_id", Handler: instrumented(ctx.MetricsRegistry, path+"/:runtime_id", requirePlatformSession(ctx, putNodeProvider(ctx, "id")))},
			{Method: http.MethodDelete, Path: path + "/:runtime_id", Handler: instrumented(ctx.MetricsRegistry, path+"/:runtime_id", requirePlatformSession(ctx, deleteNodeProvider(ctx, "id")))},
		})
	}

	if ctx.ModelPullRouter != nil {
		server.AddRoutes([]rest.Route{
			{
				Method:  http.MethodPost,
				Path:    "/operator/v1/nodes/:id/model-pulls",
				Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/nodes/:id/model-pulls", requirePlatformSession(ctx, triggerModelPull(ctx))),
			},
			{
				Method:  http.MethodGet,
				Path:    "/operator/v1/nodes/:id/model-pulls",
				Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/nodes/:id/model-pulls", requirePlatformSession(ctx, modelPullStatus(ctx))),
			},
		})
	}

	// ComfyUI Managed forwarding (STATUS.md's P2 ComfyUI Managed Docker
	// deployment subtask two, the control plane forwarding layer) is
	// mounted independently of Fleet, RegistryClient and ModelPullRouter:
	// it reaches a fourth Gateway listener (-comfyui-managed-addr) with its
	// own token.
	//
	// ComfyUI Managed 转发（STATUS.md 的 P2 ComfyUI Managed Docker 部署
	// 子任务二，控制面转发层）与 Fleet、RegistryClient、ModelPullRouter 都
	// 分开挂载：它够到的是第四个、带着自己 token 的 Gateway 监听器
	// （-comfyui-managed-addr）。
	if ctx.ComfyUIManagedRouter != nil {
		server.AddRoutes([]rest.Route{
			{
				Method:  http.MethodPost,
				Path:    "/operator/v1/nodes/:id/comfyui-managed",
				Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/nodes/:id/comfyui-managed", requirePlatformSession(ctx, triggerComfyUIManagedAction(ctx))),
			},
			{
				Method:  http.MethodGet,
				Path:    "/operator/v1/nodes/:id/comfyui-managed",
				Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/nodes/:id/comfyui-managed", requirePlatformSession(ctx, comfyUIManagedStatus(ctx))),
			},
			{
				Method:  http.MethodPost,
				Path:    "/operator/v1/nodes/:id/comfyui-managed/custom-nodes",
				Handler: instrumented(ctx.MetricsRegistry, "/operator/v1/nodes/:id/comfyui-managed/custom-nodes", requirePlatformSession(ctx, installComfyUICustomNode(ctx))),
			},
		})
	}
}
