import { nodePathSegment } from "./node-path.ts";

/**
 * This module is the Console server's allowlist of control plane calls.
 *
 * The forwarding entry point exists so the browser never holds a control plane
 * token; that only helps if the browser also cannot choose what the token is
 * spent on. So the entry point is not a proxy: it resolves the incoming
 * method and path against the table below, and forwards nothing that does not
 * match. There is no upstream host in a request, no arbitrary path, and no
 * query parameter this file does not name.
 *
 * `POST /admin/v1/auth/login` is deliberately absent: sign-in is the one call
 * that produces a token, and it is handled by the session route so the token
 * has exactly one way into a cookie. `/internal/v1/apikeys/verify` is absent
 * because it belongs to the Gateway and needs a secret the Console does not
 * have; `POST /admin/v1/tenants` is absent because tenant bootstrap is an
 * operator task guarded by a bootstrap token.
 *
 * 本模块是 Console 服务端对控制面调用的白名单。
 *
 * 转发入口的存在，是为了让浏览器永远不持有控制面令牌；而这只有在浏览器同样无法决定
 * 这个令牌被花在什么地方时才有意义。所以这个入口不是代理：它把进来的方法与路径拿去
 * 与下面这张表求解，匹配不上的一律不转发。请求里没有上游主机，没有任意路径，也没有
 * 本文件未点名的查询参数。
 *
 * `POST /admin/v1/auth/login` 刻意不在其中：登录是唯一产出令牌的调用，它由 session 路由
 * 处理，好让令牌进入 cookie 的路径只有一条。`/internal/v1/apikeys/verify` 不在其中，
 * 因为它属于 Gateway，且需要 Console 并不持有的密钥；`POST /admin/v1/tenants` 不在其中，
 * 因为租户引导是由 bootstrap token 守卫的运维动作。
 */

/** Segment is one path segment: a literal, or a placeholder that accepts one
 * non-empty segment.
 *
 * Segment 是路径中的一节：字面量，或接受一节非空内容的占位符。 */
type Segment = { literal: string } | { param: true } | { node: true } | { revision: true };

/** UpstreamRoute is one allowed call.
 *
 * UpstreamRoute 是一条被允许的调用。 */
interface UpstreamRoute {
  method: string;
  segments: Segment[];
  /** query lists the query parameters that may be forwarded. Anything else is
   * dropped rather than passed on.
   *
   * query 列出可以被转发的查询参数。其余的会被丢弃而不是继续传递。 */
  query: readonly string[];
}

/** literal and param build the table below readably.
 *
 * literal 与 param 让下面这张表读起来清楚。 */
const literal = (value: string): Segment => ({ literal: value });
const param = (): Segment => ({ param: true });

/**
 * ROUTES is the whole forwarding surface, in one screen on purpose — which
 * calls the Console may make should be readable without following the code
 * into the route handler.
 *
 * ROUTES 是全部的转发面，刻意放在一屏之内 —— Console 可以发起哪些调用，应当无需追进
 * route handler 就能读出来。
 */
const ROUTES: readonly UpstreamRoute[] = [
  { method: "GET", segments: [literal("admin"), literal("v1"), literal("billing"), literal("accounts")], query: [] },
  { method: "POST", segments: [literal("admin"), literal("v1"), literal("billing"), literal("accounts"), param(), literal("checkout")], query: [] },
  { method: "GET", segments: [literal("admin"), literal("v1"), literal("billing"), literal("presales")], query: [] },
  { method: "POST", segments: [literal("admin"), literal("v1"), literal("billing"), literal("presales"), param(), literal("checkout")], query: [] },
  // Paying a presale month with Alipay quota; mounted only when Alipay is on.
  // 用支付宝额度支付预售的一个月；只在开启支付宝时挂载。
  { method: "POST", segments: [literal("admin"), literal("v1"), literal("billing"), literal("presales"), param(), literal("alipay")], query: [] },
  { method: "GET", segments: [literal("admin"), literal("v1"), literal("models")], query: [] },
  { method: "GET", segments: [literal("admin"), literal("v1"), literal("api-docs")], query: [] },
  { method: "GET", segments: [literal("admin"), literal("v1"), literal("api-docs"), param()], query: [] },
  {
    method: "GET",
    segments: [literal("admin"), literal("v1"), literal("users")],
    query: ["limit", "cursor", "role", "q"],
  },
  {
    method: "POST",
    segments: [literal("admin"), literal("v1"), literal("users")],
    query: [],
  },
  { method: "POST", segments: [literal("admin"), literal("v1"), literal("auth"), literal("password")], query: [] },
  { method: "POST", segments: [literal("admin"), literal("v1"), literal("auth"), literal("sessions"), literal("revoke")], query: [] },
  { method: "PUT", segments: [literal("admin"), literal("v1"), literal("users"), param(), literal("password")], query: [] },
  { method: "PUT", segments: [literal("admin"), literal("v1"), literal("users"), param(), literal("role")], query: [] },
  { method: "POST", segments: [literal("admin"), literal("v1"), literal("users"), param(), literal("disable")], query: [] },
  { method: "POST", segments: [literal("admin"), literal("v1"), literal("users"), param(), literal("enable")], query: [] },
  { method: "POST", segments: [literal("admin"), literal("v1"), literal("users"), param(), literal("sessions"), literal("revoke")], query: [] },
  {
    method: "GET",
    segments: [literal("admin"), literal("v1"), literal("apikeys")],
    query: ["limit", "cursor", "status", "q"],
  },
  {
    method: "POST",
    segments: [literal("admin"), literal("v1"), literal("apikeys")],
    query: [],
  },
  {
    method: "DELETE",
    segments: [literal("admin"), literal("v1"), literal("apikeys"), param()],
    query: [],
  },
  {
    method: "DELETE",
    segments: [literal("admin"), literal("v1"), literal("apikeys"), param(), literal("permanent")],
    query: [],
  },
  // The tenant's own nodes. The tenant comes from the session; the Registry
  // and Gateway addresses in a bundle come from control plane configuration.
  // 商户的自有节点。商户来自会话；接入包里的 Registry 与 Gateway 地址来自控制面配置。
  { method: "GET", segments: [literal("admin"), literal("v1"), literal("nodes")], query: [] },
  { method: "POST", segments: [literal("admin"), literal("v1"), literal("nodes")], query: [] },
  // One-line install codes; written once, never retried. / 一行命令安装码；只写一次，不重试。
  { method: "POST", segments: [literal("admin"), literal("v1"), literal("nodes"), literal("install-codes")], query: [] },
  { method: "DELETE", segments: [literal("admin"), literal("v1"), literal("nodes"), param()], query: [] },
  { method: "GET", segments: [literal("admin"), literal("v1"), literal("nodes"), param(), literal("providers")], query: [] },
  { method: "PUT", segments: [literal("admin"), literal("v1"), literal("nodes"), param(), literal("providers"), param()], query: [] },
  { method: "DELETE", segments: [literal("admin"), literal("v1"), literal("nodes"), param(), literal("providers"), param()], query: [] },
  // The tenant's own object storage (owner/admin; the control plane decides).
  // PUT probes the storage first and is never retried.
  // 租户自有对象存储（owner/admin，由控制面裁决）。PUT 会先探测存储，从不重试。
  { method: "GET", segments: [literal("admin"), literal("v1"), literal("storage")], query: [] },
  { method: "PUT", segments: [literal("admin"), literal("v1"), literal("storage")], query: [] },
  { method: "DELETE", segments: [literal("admin"), literal("v1"), literal("storage")], query: [] },
  // The tenant's own Volcengine Ark key for Studio video nodes, and the video
  // tasks under it (owner/admin; the control plane decides). PUT checks the
  // key with Ark first and is never retried.
  // 租户自有的火山方舟 Key（Studio 视频节点用）及其下的视频任务（owner/admin，由控制面裁决）。
  // PUT 会先向方舟检查 Key，从不重试。
  { method: "GET", segments: [literal("admin"), literal("v1"), literal("ark")], query: [] },
  { method: "PUT", segments: [literal("admin"), literal("v1"), literal("ark")], query: [] },
  { method: "DELETE", segments: [literal("admin"), literal("v1"), literal("ark")], query: [] },
  { method: "GET", segments: [literal("admin"), literal("v1"), literal("ark"), literal("tasks")], query: ["page_num", "page_size", "status", "model"] },
  { method: "DELETE", segments: [literal("admin"), literal("v1"), literal("ark"), literal("tasks"), param()], query: [] },
  {
    method: "GET",
    segments: [
      literal("admin"),
      literal("v1"),
      literal("tenants"),
      literal("current"),
    ],
    query: [],
  },
  {
    method: "PUT",
    segments: [
      literal("admin"),
      literal("v1"),
      literal("tenants"),
      literal("limits"),
    ],
    query: [],
  },
  { method: "PUT", segments: [literal("admin"), literal("v1"), literal("tenants"), literal("claude-prompt-cache")], query: [] },
  {
    method: "GET",
    segments: [literal("admin"), literal("v1"), literal("audit")],
    query: ["limit", "cursor", "action", "actor_id", "since", "until"],
  },
  {
    method: "GET",
    segments: [literal("admin"), literal("v1"), literal("workflows")],
    query: [],
  },
  {
    // The tenant is never a parameter here: it comes from the session, the
    // same rule the quota endpoints follow. A `tenant_id` in the query would
    // be dropped by this table, but it has no business being sent at all.
    //
    // 这里租户绝不是参数：它来自会话，与配额端点遵循同一条规则。查询串里的
    // `tenant_id` 会被本表丢弃，但它压根就不该被发送。
    method: "GET",
    segments: [literal("admin"), literal("v1"), literal("jobs")],
    query: [],
  },
  {
    method: "GET",
    segments: [
      literal("admin"),
      literal("v1"),
      literal("jobs"),
      literal("history"),
    ],
    query: ["limit", "cursor", "state", "workflow_id", "since", "until"],
  },
  {
    method: "GET",
    segments: [
      literal("admin"),
      literal("v1"),
      literal("jobs"),
      literal("history"),
      param(),
    ],
    query: [],
  },
  {
    method: "GET",
    segments: [literal("admin"), literal("v1"), literal("usage"), literal("summary")],
    query: ["since", "until", "group_by"],
  },
  {
    method: "GET",
    segments: [literal("admin"), literal("v1"), literal("usage"), literal("records")],
    query: ["since", "until", "model", "key_id", "limit", "cursor"],
  },
  {
    method: "GET",
    segments: [literal("admin"), literal("v1"), literal("requests")],
    query: ["limit", "cursor", "since", "until", "status", "request_id"],
  },
  // Prepaid billing. The tenant comes from the session, never from a query
  // parameter; checkout and the portal link are created by the control plane,
  // which alone holds the payment provider's credentials. These routes exist
  // only when the control plane enables billing — otherwise they answer 404.
  //
  // 预充值计费。租户来自会话，绝不来自查询参数；结账与客户门户链接由控制面创建，
  // 只有它持有支付服务商的凭据。这些路由仅在控制面开启计费时存在，否则回 404。
  { method: "GET", segments: [literal("admin"), literal("v1"), literal("billing")], query: [] },
  { method: "POST", segments: [literal("admin"), literal("v1"), literal("billing"), literal("checkout")], query: [] },
  { method: "POST", segments: [literal("admin"), literal("v1"), literal("billing"), literal("portal")], query: [] },
  { method: "GET", segments: [literal("admin"), literal("v1"), literal("billing"), literal("ledger")], query: ["limit", "cursor", "kind"] },
  { method: "GET", segments: [literal("admin"), literal("v1"), literal("billing"), literal("prices")], query: [] },
  { method: "GET", segments: [literal("admin"), literal("v1"), literal("billing"), literal("orders")], query: ["limit", "cursor", "status"] },
  { method: "DELETE", segments: [literal("admin"), literal("v1"), literal("billing"), literal("orders"), param()], query: [] },
  // EZFP (易支付) re-check: asks the control plane to query EZFP for the
  // tenant's own pending EZFP order and settle it if paid. No body; the
  // control plane rate-limits it per order. EZFP's own notify
  // (/billing/v1/ezfp/notify) goes to the control plane directly and is never
  // listed here, like the Dodo webhook.
  //
  // 易支付复核：请控制面向易支付查询租户自己的待支付易支付订单，已付款则入账。无请求体；
  // 控制面按订单限速。易支付自己的异步通知（/billing/v1/ezfp/notify）直接打到控制面，
  // 与 Dodo webhook 一样，绝不列在这里。
  { method: "POST", segments: [literal("admin"), literal("v1"), literal("billing"), literal("orders"), param(), literal("refresh")], query: [] },
  // Refunds after sale: a tenant asks, lists and withdraws its own requests;
  // the money moves only when an operator approves on the operator surface.
  //
  // 售后退款：租户申请、列出并撤回自己的申请；只有运维在运维面批准后才会发生资金流动。
  { method: "POST", segments: [literal("admin"), literal("v1"), literal("billing"), literal("orders"), param(), literal("refund-requests")], query: [] },
  { method: "GET", segments: [literal("admin"), literal("v1"), literal("billing"), literal("refund-requests")], query: ["limit", "cursor", "status", "order_id"] },
  { method: "POST", segments: [literal("admin"), literal("v1"), literal("billing"), literal("refund-requests"), param(), literal("cancel")], query: [] },
  // Alipay (一人付): the plans and quota, a purchase entry, and redeeming
  // quota into credits. The 一人付 user is the session's tenant; the body
  // names only an action id, a SKU or an amount. They exist only when the
  // control plane enables Alipay.
  //
  // 支付宝（一人付）：套餐与额度、购买入口，以及把额度兑换为美元。一人付用户是会话所属
  // 租户；请求体只包含 action id、SKU 或数量。仅在控制面开启支付宝时存在。
  { method: "GET", segments: [literal("admin"), literal("v1"), literal("billing"), literal("alipay")], query: [] },
  { method: "POST", segments: [literal("admin"), literal("v1"), literal("billing"), literal("alipay"), literal("purchases")], query: [] },
  { method: "GET", segments: [literal("admin"), literal("v1"), literal("billing"), literal("alipay"), literal("redemptions")], query: ["limit", "cursor"] },
  { method: "POST", segments: [literal("admin"), literal("v1"), literal("billing"), literal("alipay"), literal("redemptions")], query: [] },
  { method: "POST", segments: [literal("admin"), literal("v1"), literal("billing"), literal("alipay"), literal("redemptions"), param(), literal("refresh")], query: [] },
];

/**
 * OPERATOR_ROUTES is the second, separate surface: the fleet inventory.
 *
 * It is its own table, and it is resolved by its own function, because the two
 * surfaces are forwarded with different credentials and are open to different
 * people. One table with a flag on each row would put "which secret pays for
 * this call" one boolean away from being wrong.
 *
 * OPERATOR_ROUTES 是第二个、独立的面：机群清单。
 *
 * 它有自己的表，也由自己的函数求解，因为这两个面用不同的凭据转发，面向不同的人开放。
 * 用一张表加一个行标志，会让「这次调用由哪个密钥支付」距离出错只有一个布尔值之遥。
 */
const OPERATOR_ROUTES: readonly UpstreamRoute[] = [
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("billing"), literal("accounts")], query: [] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("billing"), literal("accounts")], query: [] },
  { method: "PUT", segments: [literal("operator"), literal("v1"), literal("billing"), literal("accounts"), param()], query: [] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("billing"), literal("presales")], query: [] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("billing"), literal("presales")], query: [] },
  { method: "PUT", segments: [literal("operator"), literal("v1"), literal("billing"), literal("presales"), param()], query: [] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("billing"), literal("orders"), param(), literal("assign")], query: [] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("auth"), literal("password")], query: [] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("auth"), literal("sessions"), literal("revoke")], query: [] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("operators")], query: ["limit", "cursor", "status", "q"] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("operators")], query: [] },
  { method: "PUT", segments: [literal("operator"), literal("v1"), literal("operators"), param(), literal("password")], query: [] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("operators"), param(), literal("disable")], query: [] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("operators"), param(), literal("enable")], query: [] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("operators"), param(), literal("sessions"), literal("revoke")], query: [] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("tenants")], query: ["limit", "cursor", "status", "q", "contact", "ids"] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("model-access"), param()], query: [] },
  { method: "PUT", segments: [literal("operator"), literal("v1"), literal("model-access"), param()], query: [] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("node-access")], query: [] },
  { method: "PUT", segments: [literal("operator"), literal("v1"), literal("node-access"), param()], query: [] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("node-billing")], query: [] },
  { method: "PUT", segments: [literal("operator"), literal("v1"), literal("node-billing"), param()], query: [] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("routes")], query: [] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("routes"), literal("validate")], query: [] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("routes"), literal("publish")], query: [] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("routes"), literal("rollback")], query: [] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("routes"), literal("status")], query: [] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("routes"), literal("history")], query: ["limit", "before"] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("routes"), literal("revisions"), { revision: true }], query: [] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("workflow-templates")], query: [] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("workflow-templates"), literal("status")], query: [] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("workflow-templates"), param()], query: [] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("workflow-templates"), param(), literal("history")], query: ["limit", "before"] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("workflow-templates"), param(), literal("revisions"), { revision: true }], query: [] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("workflow-templates"), param(), literal("validate")], query: [] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("workflow-templates"), param(), literal("publish")], query: [] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("workflow-templates"), param(), literal("rollback")], query: [] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("nodes"), literal("states")], query: [] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("agent-enrollment")], query: [] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("agent-enrollment")], query: [] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("agent-install-codes")], query: [] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("audit")], query: ["limit", "cursor", "action", "actor_id", "since", "until"] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("metrics"), literal("history")], query: ["since", "until"] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("api-docs")], query: [] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("api-docs")], query: [] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("api-docs"), param()], query: [] },
  { method: "PUT", segments: [literal("operator"), literal("v1"), literal("api-docs"), param()], query: [] },
  { method: "DELETE", segments: [literal("operator"), literal("v1"), literal("api-docs"), param()], query: ["expected_version"] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("api-docs"), param(), literal("reset")], query: [] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("alert-rules")], query: [] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("alert-rules")], query: ["limit", "cursor", "enabled"] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("alert-rules"), param()], query: [] },
  { method: "PATCH", segments: [literal("operator"), literal("v1"), literal("alert-rules"), param()], query: [] },
  { method: "DELETE", segments: [literal("operator"), literal("v1"), literal("alert-rules"), param()], query: [] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("alerts")], query: ["limit", "cursor", "status", "rule_id", "since", "until"] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("alerts"), param(), literal("acknowledge")], query: [] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("requests")], query: ["limit", "cursor", "since", "until", "status", "request_id", "tenant_id", "model"] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("usage"), literal("summary")], query: ["since", "until", "tenant_id", "group_by"] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("usage"), literal("records")], query: ["since", "until", "tenant_id", "model", "key_id", "limit", "cursor"] },
  // Prepaid billing administration; see the tenant table for why these may 404.
  // 预充值计费管理；为何可能回 404 见租户表的说明。
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("billing"), literal("packages")], query: [] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("billing"), literal("packages")], query: [] },
  { method: "PUT", segments: [literal("operator"), literal("v1"), literal("billing"), literal("packages"), param()], query: [] },
  // Token pricing (.scratch/token-pricing): the versioned configuration
  // and price plans, the official price catalog and its review, and prices
  // as charging resolves them. An alias may contain "/", so it travels in
  // the body or in ?model=, never as a path segment.
  // token 计价（.scratch/token-pricing）：带版本的定价配置与价格方案、官方价目表及其
  // 审核，以及按扣费解析方式得出的价格。别名可能含 "/"，因此放在请求体或 ?model= 中，
  // 从不作为路径段。
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("billing"), literal("pricing")], query: [] },
  { method: "PUT", segments: [literal("operator"), literal("v1"), literal("billing"), literal("pricing"), literal("models")], query: [] },
  { method: "DELETE", segments: [literal("operator"), literal("v1"), literal("billing"), literal("pricing"), literal("models")], query: ["model", "base_revision"] },
  { method: "PUT", segments: [literal("operator"), literal("v1"), literal("billing"), literal("pricing"), literal("default-prices")], query: [] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("billing"), literal("pricing"), literal("revisions")], query: ["limit", "cursor"] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("billing"), literal("plans")], query: [] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("billing"), literal("plans")], query: [] },
  { method: "PUT", segments: [literal("operator"), literal("v1"), literal("billing"), literal("plans"), param()], query: [] },
  { method: "DELETE", segments: [literal("operator"), literal("v1"), literal("billing"), literal("plans"), param()], query: ["base_revision"] },
  { method: "PUT", segments: [literal("operator"), literal("v1"), literal("billing"), literal("tenants"), param(), literal("plan")], query: [] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("billing"), literal("effective-prices")], query: ["plan_id"] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("billing"), literal("catalog")], query: ["limit", "cursor", "q", "status"] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("billing"), literal("catalog"), literal("sync")], query: [] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("billing"), literal("catalog"), literal("pending")], query: ["limit", "cursor"] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("billing"), literal("catalog"), literal("pending"), literal("approve")], query: [] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("billing"), literal("catalog"), literal("pending"), literal("approve-all")], query: [] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("billing"), literal("catalog"), literal("pending"), literal("approve-all")], query: [] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("billing"), literal("catalog"), literal("pending"), literal("reject")], query: [] },
  // Billing settings an operator saves: the signup grant.
  // 运维保存的计费设置：注册赠送美元。
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("billing"), literal("settings")], query: [] },
  { method: "PUT", segments: [literal("operator"), literal("v1"), literal("billing"), literal("settings")], query: [] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("billing"), literal("tenants")], query: ["limit", "cursor", "status", "q"] },
  { method: "PUT", segments: [literal("operator"), literal("v1"), literal("billing"), literal("tenants"), param(), literal("mode")], query: [] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("billing"), literal("tenants"), param(), literal("adjust")], query: [] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("billing"), literal("orders")], query: ["limit", "cursor", "status", "tenant_id", "fulfillment"] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("billing"), literal("ledger")], query: ["limit", "cursor", "kind", "tenant_id"] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("billing"), literal("refund-requests")], query: ["limit", "cursor", "status", "tenant_id", "order_id"] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("billing"), literal("refund-requests"), param(), literal("approve")], query: [] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("billing"), literal("refund-requests"), param(), literal("reject")], query: [] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("billing"), literal("refund-requests"), param(), literal("fail")], query: [] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("billing"), literal("orders"), param(), literal("refund")], query: [] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("nodes"), { node: true }, literal("approve")], query: [] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("nodes"), { node: true }, literal("disable")], query: [] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("nodes"), { node: true }, literal("enable")], query: [] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("nodes"), { node: true }, literal("maintenance")], query: [] },
  { method: "DELETE", segments: [literal("operator"), literal("v1"), literal("nodes"), { node: true }, literal("maintenance")], query: [] },
  { method: "DELETE", segments: [literal("operator"), literal("v1"), literal("nodes"), { node: true }], query: [] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("nodes"), { node: true }, literal("comfyui-managed")], query: [] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("nodes"), { node: true }, literal("comfyui-managed")], query: [] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("nodes"), { node: true }, literal("comfyui-managed"), literal("custom-nodes")], query: [] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("nodes"), { node: true }, literal("model-pulls")], query: [] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("nodes"), { node: true }, literal("model-pulls")], query: [] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("nodes"), { node: true }, literal("providers")], query: [] },
  { method: "PUT", segments: [literal("operator"), literal("v1"), literal("nodes"), { node: true }, literal("providers"), param()], query: [] },
  { method: "DELETE", segments: [literal("operator"), literal("v1"), literal("nodes"), { node: true }, literal("providers"), param()], query: [] },
  // The platform's Volcengine Ark key, offered to every tenant without its
  // own, and the video tasks under it. PUT checks the key first, never retried.
  // 平台的火山方舟 Key（给没有自己 Key 的租户使用）及其下的视频任务。PUT 先检查 Key，从不重试。
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("ark")], query: [] },
  { method: "PUT", segments: [literal("operator"), literal("v1"), literal("ark")], query: [] },
  { method: "DELETE", segments: [literal("operator"), literal("v1"), literal("ark")], query: [] },
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("ark"), literal("tasks")], query: ["page_num", "page_size", "status", "model"] },
  { method: "DELETE", segments: [literal("operator"), literal("v1"), literal("ark"), literal("tasks"), param()], query: [] },
  // Platform email delivery: Brevo or SMTP, used for sign-up verification codes.
  // 平台邮件发送：Brevo 或 SMTP，用于注册验证码。
  { method: "GET", segments: [literal("operator"), literal("v1"), literal("email")], query: [] },
  { method: "PUT", segments: [literal("operator"), literal("v1"), literal("email")], query: [] },
  { method: "DELETE", segments: [literal("operator"), literal("v1"), literal("email")], query: [] },
  { method: "POST", segments: [literal("operator"), literal("v1"), literal("email"), literal("test")], query: [] },

  {
    method: "GET",
    segments: [literal("operator"), literal("v1"), literal("nodes")],
    query: ["gateway"],
  },
  {
    method: "GET",
    segments: [literal("operator"), literal("v1"), literal("models")],
    query: [],
  },
  {
    method: "GET",
    segments: [literal("operator"), literal("v1"), literal("workflows")],
    query: [],
  },
];

/**
 * resolveUpstream returns the upstream path and query for a request, or null
 * when the request matches no allowed route.
 *
 * The returned path is rebuilt from the matched segments rather than taken
 * from the request, so a segment that decoded to something else — a slash, a
 * "..", a second query string — cannot survive into the upstream URL.
 *
 * resolveUpstream 返回一次请求对应的上游路径与查询串，请求匹配不上任何被允许的路由时
 * 返回 null。
 *
 * 返回的路径是由匹配到的各节重建的，而不是取自请求本身，因此某一节解码后变成别的东西
 * ——一个斜杠、一个 ".."、第二个查询串——都无法存活到上游 URL 里。
 */
export function resolveUpstream(
  method: string,
  segments: readonly string[],
  search: URLSearchParams
): { path: string; search: string } | null {
  return resolve(ROUTES, method, segments, search);
}

/**
 * resolveOperatorUpstream is the same resolution against the operator table.
 *
 * resolveOperatorUpstream 是针对运维表的同一套求解。
 */
export function resolveOperatorUpstream(
  method: string,
  segments: readonly string[],
  search: URLSearchParams
): { path: string; search: string } | null {
  return resolve(OPERATOR_ROUTES, method, segments, search);
}

/** resolve matches a request against one table.
 *
 * resolve 把一次请求与一张表做匹配。 */
function resolve(
  routes: readonly UpstreamRoute[],
  method: string,
  segments: readonly string[],
  search: URLSearchParams
): { path: string; search: string } | null {
  const route = routes.find(
    (candidate) =>
      candidate.method === method.toUpperCase() &&
      matches(candidate.segments, segments)
  );
  if (!route) {
    return null;
  }

  const forwarded = new URLSearchParams();
  for (const name of route.query) {
    const value = search.get(name);
    if (value !== null) {
      forwarded.set(name, value);
    }
  }
  const query = forwarded.toString();
  return {
    path: `/${segments.map(encodeURIComponent).join("/")}`,
    search: query === "" ? "" : `?${query}`,
  };
}

/** matches reports whether a request's segments fit a route's pattern.
 *
 * matches 报告一次请求的各节是否契合某条路由的模式。 */
function matches(pattern: readonly Segment[], segments: readonly string[]) {
  if (pattern.length !== segments.length) {
    return false;
  }
  return pattern.every((slot, index) => {
    const segment = segments[index];
    if (segment === undefined || segment === "") {
      return false;
    }
    return "revision" in slot ? /^[1-9][0-9]*$/.test(segment) && Number.isSafeInteger(Number(segment)) : "node" in slot ? nodePathSegment(segment) : "param" in slot ? isSafeParam(segment) : slot.literal === segment;
  });
}

/**
 * isSafeParam bounds what a placeholder accepts. A control plane id is an
 * opaque token of ordinary characters; refusing everything else here means a
 * traversal attempt is rejected as an unmatched route rather than relying on
 * the encoder further down to render it harmless.
 *
 * isSafeParam 限定占位符能接受什么。控制面的 id 是由普通字符构成的不透明串；在这里
 * 拒绝其余一切，意味着路径穿越的尝试会以「没有匹配的路由」被拒，而不是依赖下游的
 * 编码去把它变得无害。
 */
function isSafeParam(segment: string): boolean {
  if (segment === "." || segment === "..") {
    return false;
  }
  return segment.length <= 128 && /^[A-Za-z0-9._~-]+$/.test(segment);
}
