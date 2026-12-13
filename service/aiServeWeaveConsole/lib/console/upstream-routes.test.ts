import assert from "node:assert/strict";
import test from "node:test";

import { nodeActionRequest } from "./node-ops.ts";
import { resolveOperatorUpstream, resolveUpstream } from "./upstream-routes.ts";

/** resolve is the call under test, with the query string spelled inline.
 *
 * resolve 是被测调用，查询串就地写出。 */
function resolve(method: string, path: string, query = "") {
  return resolveUpstream(
    method,
    path.split("/").filter((segment) => segment !== ""),
    new URLSearchParams(query)
  );
}

test("Gateway selection is forwarded only by the platform node read", () => {
  const query = new URLSearchParams("gateway=default&url=http%3A%2F%2Fother.invalid");
  const route = resolveOperatorUpstream("GET", ["operator", "v1", "nodes"], query);
  assert.equal(route?.search, "?gateway=default");
  assert.equal(resolveUpstream("GET", ["operator", "v1", "nodes"], query), null);
  assert.equal(resolveOperatorUpstream("POST", ["operator", "v1", "nodes"], query), null);
});

test("tenant model reads use only the tenant allowlist and drop selectors", () => {
  assert.deepEqual(resolve("GET", "/admin/v1/models", "gateway=default&tenant_id=other"), { path: "/admin/v1/models", search: "" });
  assert.equal(resolve("POST", "/admin/v1/models"), null);
  assert.equal(resolveOperatorUpstream("GET", ["admin", "v1", "models"], new URLSearchParams()), null);
});

test("the allowlist admits exactly the calls the Console makes", () => {
  const cases: {
    name: string;
    method: string;
    path: string;
    want: string | null;
  }[] = [
    { name: "list users", method: "GET", path: "/admin/v1/users", want: "/admin/v1/users" },
    { name: "create user", method: "POST", path: "/admin/v1/users", want: "/admin/v1/users" },
    { name: "change own password", method: "POST", path: "/admin/v1/auth/password", want: "/admin/v1/auth/password" },
    { name: "revoke own sessions", method: "POST", path: "/admin/v1/auth/sessions/revoke", want: "/admin/v1/auth/sessions/revoke" },
    { name: "reset user password", method: "PUT", path: "/admin/v1/users/usr_1/password", want: "/admin/v1/users/usr_1/password" },
    { name: "change user role", method: "PUT", path: "/admin/v1/users/usr_1/role", want: "/admin/v1/users/usr_1/role" },
    { name: "disable user", method: "POST", path: "/admin/v1/users/usr_1/disable", want: "/admin/v1/users/usr_1/disable" },
    { name: "enable user", method: "POST", path: "/admin/v1/users/usr_1/enable", want: "/admin/v1/users/usr_1/enable" },
    { name: "revoke user sessions", method: "POST", path: "/admin/v1/users/usr_1/sessions/revoke", want: "/admin/v1/users/usr_1/sessions/revoke" },
    { name: "list keys", method: "GET", path: "/admin/v1/apikeys", want: "/admin/v1/apikeys" },
    { name: "create key", method: "POST", path: "/admin/v1/apikeys", want: "/admin/v1/apikeys" },
    {
      name: "revoke key",
      method: "DELETE",
      path: "/admin/v1/apikeys/key-123",
      want: "/admin/v1/apikeys/key-123",
    },
    {
      name: "delete key",
      method: "DELETE",
      path: "/admin/v1/apikeys/key-123/permanent",
      want: "/admin/v1/apikeys/key-123/permanent",
    },
    {
      name: "set limits",
      method: "PUT",
      path: "/admin/v1/tenants/limits",
      want: "/admin/v1/tenants/limits",
    },
    { name: "set Claude cache", method: "PUT", path: "/admin/v1/tenants/claude-prompt-cache", want: "/admin/v1/tenants/claude-prompt-cache" },
    { name: "wrong method on Claude cache", method: "POST", path: "/admin/v1/tenants/claude-prompt-cache", want: null },
    { name: "read audit", method: "GET", path: "/admin/v1/audit", want: "/admin/v1/audit" },
    {
      name: "read the current tenant and its quota",
      method: "GET",
      path: "/admin/v1/tenants/current",
      want: "/admin/v1/tenants/current",
    },
    { name: "wrong method on the tenant read", method: "POST", path: "/admin/v1/tenants/current", want: null },
    { name: "lowercase method", method: "get", path: "/admin/v1/users", want: "/admin/v1/users" },

    { name: "sign-in is not forwardable", method: "POST", path: "/admin/v1/auth/login", want: null },
    { name: "tenant bootstrap", method: "POST", path: "/admin/v1/tenants", want: null },
    { name: "gateway verification", method: "POST", path: "/internal/v1/apikeys/verify", want: null },
    { name: "wrong method on users", method: "DELETE", path: "/admin/v1/users", want: null },
    { name: "wrong method on audit", method: "POST", path: "/admin/v1/audit", want: null },
    { name: "unknown resource", method: "GET", path: "/admin/v1/fleet", want: null },
    { name: "extra segment", method: "GET", path: "/admin/v1/users/u-1", want: null },
    { name: "empty key id", method: "DELETE", path: "/admin/v1/apikeys/", want: null },
    { name: "delete key with POST", method: "POST", path: "/admin/v1/apikeys/key-123/permanent", want: null },
    { name: "traversal as deleted key id", method: "DELETE", path: "/admin/v1/apikeys/../permanent", want: null },
    { name: "traversal as key id", method: "DELETE", path: "/admin/v1/apikeys/..", want: null },
    {
      name: "encoded traversal as key id",
      method: "DELETE",
      path: "/admin/v1/apikeys/a%2F..%2Fusers",
      want: null,
    },
    { name: "root", method: "GET", path: "/", want: null },
  ];

  for (const item of cases) {
    const resolved = resolve(item.method, item.path);
    assert.equal(
      resolved?.path ?? null,
      item.want,
      `${item.name}: ${item.method} ${item.path}`
    );
  }
});

test("only the query parameters a route names are forwarded", () => {
  const cases: {
    name: string;
    method: string;
    path: string;
    query: string;
    want: string;
  }[] = [
    {
      name: "audit paging and filters pass",
      method: "GET",
      path: "/admin/v1/audit",
      query: "limit=50&cursor=abc&action=apikey.revoke&actor_id=usr_1&since=2026-09-01T00%3A00%3A00Z&until=2026-09-07T00%3A00%3A00Z",
      want: "?limit=50&cursor=abc&action=apikey.revoke&actor_id=usr_1&since=2026-09-01T00%3A00%3A00Z&until=2026-09-07T00%3A00%3A00Z",
    },
    {
      name: "audit drops unlisted parameters",
      method: "GET",
      path: "/admin/v1/audit",
      query: "limit=50&tenant_id=other&debug=1",
      want: "?limit=50",
    },
    {
      name: "users take paging, role and q",
      method: "GET",
      path: "/admin/v1/users",
      query: "limit=50&cursor=abc&role=admin&q=ada",
      want: "?limit=50&cursor=abc&role=admin&q=ada",
    },
    {
      name: "users drop an audit filter",
      method: "GET",
      path: "/admin/v1/users",
      query: "action=user.create&actor_id=usr_1",
      want: "",
    },
    {
      name: "keys take paging, status and q",
      method: "GET",
      path: "/admin/v1/apikeys",
      query: "limit=50&status=revoked&q=prod",
      want: "?limit=50&status=revoked&q=prod",
    },
    {
      name: "the tenant read takes no parameters at all",
      method: "GET",
      path: "/admin/v1/tenants/current",
      query: "tenant_id=other",
      want: "",
    },
    {
      name: "no parameters",
      method: "GET",
      path: "/admin/v1/audit",
      query: "",
      want: "",
    },
  ];

  for (const item of cases) {
    const resolved = resolve(item.method, item.path, item.query);
    assert.equal(resolved?.search, item.want, `${item.name}: ?${item.query}`);
  }
});

test("the operator surface is separate from the tenant one", () => {
  const operatorResolve = (method: string, path: string) =>
    resolveOperatorUpstream(
      method,
      path.split("/").filter((segment) => segment !== ""),
      new URLSearchParams()
    );

  const cases: {
    name: string;
    method: string;
    path: string;
    operator: string | null;
    tenant: string | null;
  }[] = [
    {
      name: "the fleet inventory",
      method: "GET",
      path: "/operator/v1/nodes",
      operator: "/operator/v1/nodes",
      tenant: null,
    },
    {
      name: "the model catalog",
      method: "GET",
      path: "/operator/v1/models",
      operator: "/operator/v1/models",
      tenant: null,
    },
    // The two tables must not overlap in either direction. A tenant session
    // reaching a fleet path, or the operator token paying for an Admin API
    // call, would each be one table entry away from being wrong.
    //
    // 两张表在任何方向上都不得重叠。租户会话够到机群路径，或者运维 token 为一次
    // Admin API 调用买单，两者都只差一个表项就会出错。
    {
      name: "the tenant user list is not on the operator surface",
      method: "GET",
      path: "/admin/v1/users",
      operator: null,
      tenant: "/admin/v1/users",
    },
    {
      name: "the tenant quota write is not on the operator surface",
      method: "PUT",
      path: "/admin/v1/tenants/limits",
      operator: null,
      tenant: "/admin/v1/tenants/limits",
    },
    {
      name: "writing to the fleet is not forwardable at all",
      method: "POST",
      path: "/operator/v1/nodes",
      operator: null,
      tenant: null,
    },
    {
      name: "the workflow rollout is an operator question",
      method: "GET",
      path: "/operator/v1/workflows",
      operator: "/operator/v1/workflows",
      tenant: null,
    },
    // The menu and a tenant's own runs are tenant questions and stay on the
    // tenant surface: sending them through the operator entry point would
    // spend a deployment secret on a question the session already answers.
    //
    // 菜单与租户自己的运行是租户的问题，留在租户面上：把它们经由运维入口发送，等于
    // 为一个会话本来就能回答的问题花掉一个部署密钥。
    {
      name: "the workflow menu is a tenant question",
      method: "GET",
      path: "/admin/v1/workflows",
      operator: null,
      tenant: "/admin/v1/workflows",
    },
    {
      name: "a tenant's runs stay on the tenant surface",
      method: "GET",
      path: "/admin/v1/jobs",
      operator: null,
      tenant: "/admin/v1/jobs",
    },
    {
      name: "an unknown operator path",
      method: "GET",
      path: "/operator/v1/unknown",
      operator: null,
      tenant: null,
    },
    {
      name: "a tenant's persisted job history stays on the tenant surface",
      method: "GET",
      path: "/admin/v1/jobs/history",
      operator: null,
      tenant: "/admin/v1/jobs/history",
    },
    {
      name: "a persisted job's detail stays on the tenant surface",
      method: "GET",
      path: "/admin/v1/jobs/history/job_1",
      operator: null,
      tenant: "/admin/v1/jobs/history/job_1",
    },
  ];

  for (const item of cases) {
    assert.equal(
      operatorResolve(item.method, item.path)?.path ?? null,
      item.operator,
      `${item.name}: operator table`
    );
    assert.equal(
      resolve(item.method, item.path)?.path ?? null,
      item.tenant,
      `${item.name}: tenant table`
    );
  }
});

test("platform operations and audit are allowlisted only on their own surface", () => {
  const operatorResolve = (method: string, path: string) => resolveOperatorUpstream(method, path.split("/").filter(Boolean), new URLSearchParams());
  for (const [method, path] of [
    ["GET", "/operator/v1/nodes/states"],
    ["POST", "/operator/v1/nodes/node-1/approve"],
    ["POST", "/operator/v1/nodes/node-1/disable"],
    ["POST", "/operator/v1/nodes/node-1/enable"],
    ["POST", "/operator/v1/nodes/node-1/maintenance"],
    ["DELETE", "/operator/v1/nodes/node-1/maintenance"],
    ["DELETE", "/operator/v1/nodes/node-1"],
    ["GET", "/operator/v1/nodes/node-1/comfyui-managed"],
    ["POST", "/operator/v1/nodes/node-1/comfyui-managed"],
    ["POST", "/operator/v1/nodes/node-1/comfyui-managed/custom-nodes"],
    ["GET", "/operator/v1/nodes/node-1/model-pulls"],
    ["POST", "/operator/v1/nodes/node-1/model-pulls"],
    ["GET", "/operator/v1/nodes/node-1/providers"],
    ["PUT", "/operator/v1/nodes/node-1/providers/remote-openai"],
    ["DELETE", "/operator/v1/nodes/node-1/providers/remote-openai"],
    ["GET", "/operator/v1/audit"],
    ["POST", "/operator/v1/auth/password"],
    ["POST", "/operator/v1/auth/sessions/revoke"],
    ["GET", "/operator/v1/operators"],
    ["POST", "/operator/v1/operators"],
    ["PUT", "/operator/v1/operators/plt_1/password"],
    ["POST", "/operator/v1/operators/plt_1/disable"],
    ["POST", "/operator/v1/operators/plt_1/enable"],
    ["POST", "/operator/v1/operators/plt_1/sessions/revoke"],
  ]) {
    assert.equal(operatorResolve(method, path)?.path, path);
    assert.equal(resolve(method, path), null);
  }
  assert.equal(operatorResolve("PUT", "/operator/v1/nodes/node-1"), null);
  assert.equal(operatorResolve("POST", "/operator/v1/nodes/node-1"), null);
  assert.equal(operatorResolve("POST", "/admin/v1/platform/operators"), null);
});

test("platform operator list forwards only its filters", () => {
  const result = resolveOperatorUpstream("GET", ["operator", "v1", "operators"], new URLSearchParams("limit=10&cursor=c&status=active&q=ops&tenant_id=tnt_1"));
  assert.equal(result?.search, "?limit=10&cursor=c&status=active&q=ops");
});

test("the request model filter is forwarded only for platform request search", () => {
  const query = "model=vendor%2Fmodel&status=ok";
  const operator = resolveOperatorUpstream("GET", ["operator", "v1", "requests"], new URLSearchParams(query));
  assert.equal(new URLSearchParams(operator?.search).get("model"), "vendor/model");
  assert.equal(resolve("GET", "/admin/v1/requests", query)?.search, "?status=ok");
});

test("node routes accept operator labels, preserving one safe path segment", () => {
  for (const id of ["gpu:0", "台北节点", "n".repeat(180), "node%2Fone"]) {
    const request = nodeActionRequest(id, "disable");
    const result = resolveOperatorUpstream(request.method, request.path.split("/").slice(1).map(decodeURIComponent), new URLSearchParams());
    assert.equal(result?.path, `/operator/v1/nodes/${encodeURIComponent(id)}/disable`);
  }
  for (const id of ["..", ".", "node/one", "node\\one", "node\n"]) {
    assert.equal(resolveOperatorUpstream("POST", ["operator", "v1", "nodes", id, "disable"], new URLSearchParams()), null);
  }
});


test("platform audit forwards only its pagination and filter parameters", () => {
  const result = resolveOperatorUpstream("GET", ["operator", "v1", "audit"], new URLSearchParams("limit=10&cursor=c&action=node.disable&actor_id=pop_1&since=start&until=end&tenant_id=tnt_1&token=untrusted"));
  assert.equal(result?.search, "?limit=10&cursor=c&action=node.disable&actor_id=pop_1&since=start&until=end");
});

test("operator metrics history route forwards since/until only", () => {
  const result = resolveOperatorUpstream(
    "GET",
    ["operator", "v1", "metrics", "history"],
    new URLSearchParams("since=2026-09-11T00:00:00Z&until=2026-09-12T00:00:00Z&bogus=1")
  );
  assert.equal(result?.path, "/operator/v1/metrics/history");
  assert.equal(result?.search, "?since=2026-09-11T00%3A00%3A00Z&until=2026-09-12T00%3A00%3A00Z");
});

test("tenant request log route forwards its filters and drops tenant_id", () => {
  const result = resolve(
    "GET",
    "/admin/v1/requests",
    "limit=50&cursor=x&since=2026-09-11T00:00:00Z&until=2026-09-12T00:00:00Z&status=ok&request_id=req_1&tenant_id=tnt_1"
  );
  assert.equal(result?.path, "/admin/v1/requests");
  assert.equal(
    result?.search,
    "?limit=50&cursor=x&since=2026-09-11T00%3A00%3A00Z&until=2026-09-12T00%3A00%3A00Z&status=ok&request_id=req_1"
  );
});

test("operator request log route resolves and forwards tenant_id", () => {
  const result = resolveOperatorUpstream(
    "GET",
    ["operator", "v1", "requests"],
    new URLSearchParams("tenant_id=tnt_1")
  );
  assert.equal(result?.path, "/operator/v1/requests");
  assert.equal(result?.search, "?tenant_id=tnt_1");
});

test("tenant usage summary route forwards since/until/group_by only", () => {
  const result = resolve(
    "GET",
    "/admin/v1/usage/summary",
    "since=2026-09-11T00:00:00Z&until=2026-09-12T00:00:00Z&tenant_id=tnt_1&group_by=key"
  );
  assert.equal(result?.path, "/admin/v1/usage/summary");
  assert.equal(result?.search, "?since=2026-09-11T00%3A00%3A00Z&until=2026-09-12T00%3A00%3A00Z&group_by=key");
});

test("operator usage summary route forwards since/until/tenant_id", () => {
  const result = resolveOperatorUpstream(
    "GET",
    ["operator", "v1", "usage", "summary"],
    new URLSearchParams("since=2026-09-11T00:00:00Z&until=2026-09-12T00:00:00Z&tenant_id=tnt_1&group_by=key&bogus=1")
  );
  assert.equal(result?.path, "/operator/v1/usage/summary");
  assert.equal(
    result?.search,
    "?since=2026-09-11T00%3A00%3A00Z&until=2026-09-12T00%3A00%3A00Z&tenant_id=tnt_1&group_by=key"
  );
});

test("all seven alerting routes resolve", () => {
  const operatorResolve = (method: string, path: string) =>
    resolveOperatorUpstream(method, path.split("/").filter(Boolean), new URLSearchParams());

  const cases: { name: string; method: string; path: string }[] = [
    { name: "create rule", method: "POST", path: "/operator/v1/alert-rules" },
    { name: "list rules", method: "GET", path: "/operator/v1/alert-rules" },
    { name: "read one rule", method: "GET", path: "/operator/v1/alert-rules/rule_1" },
    { name: "update rule", method: "PATCH", path: "/operator/v1/alert-rules/rule_1" },
    { name: "delete rule", method: "DELETE", path: "/operator/v1/alert-rules/rule_1" },
    { name: "list instances", method: "GET", path: "/operator/v1/alerts" },
    { name: "acknowledge instance", method: "POST", path: "/operator/v1/alerts/alert_1/acknowledge" },
  ];

  for (const item of cases) {
    assert.equal(operatorResolve(item.method, item.path)?.path, item.path, item.name);
  }
});

test("the alert-rules routes reject a method they do not list", () => {
  const operatorResolve = (method: string, path: string) =>
    resolveOperatorUpstream(method, path.split("/").filter(Boolean), new URLSearchParams());

  // PUT is not one of POST/GET/PATCH/DELETE for these paths, so it must not
  // resolve — a closed method allowlist bug here would let an unintended verb
  // reach the control plane.
  //
  // PUT 不在这几条路径的 POST/GET/PATCH/DELETE 之列，因此不应被解析——这里若存在
  // 方法白名单的疏漏，会放一个本不该到达控制面的动词过去。
  assert.equal(operatorResolve("PUT", "/operator/v1/alert-rules"), null, "list");
  assert.equal(operatorResolve("PUT", "/operator/v1/alert-rules/rule_1"), null, "get/patch/delete by id");
  assert.equal(operatorResolve("PATCH", "/operator/v1/alert-rules"), null, "patch requires an id");
  assert.equal(operatorResolve("DELETE", "/operator/v1/alert-rules"), null, "delete requires an id");
  assert.equal(operatorResolve("PUT", "/operator/v1/alerts"), null, "list instances");
  assert.equal(operatorResolve("PUT", "/operator/v1/alerts/alert_1/acknowledge"), null, "acknowledge");
});

test("the alert-rules list forwards exactly limit, cursor and enabled", () => {
  const result = resolveOperatorUpstream(
    "GET",
    ["operator", "v1", "alert-rules"],
    new URLSearchParams("limit=20&cursor=c1&enabled=true&metric=error_rate")
  );
  assert.equal(result?.path, "/operator/v1/alert-rules");
  assert.equal(result?.search, "?limit=20&cursor=c1&enabled=true");
});

test("the alert instances list forwards exactly its named filters", () => {
  const result = resolveOperatorUpstream(
    "GET",
    ["operator", "v1", "alerts"],
    new URLSearchParams(
      "limit=20&cursor=c1&status=firing&rule_id=rule_1&since=2026-09-11T00:00:00Z&until=2026-09-12T00:00:00Z&bogus=1"
    )
  );
  assert.equal(result?.path, "/operator/v1/alerts");
  assert.equal(
    result?.search,
    "?limit=20&cursor=c1&status=firing&rule_id=rule_1&since=2026-09-11T00%3A00%3A00Z&until=2026-09-12T00%3A00%3A00Z"
  );
});

test("tenant billing routes resolve only on the tenant surface and never forward a tenant selector", () => {
  const cases: { name: string; method: string; path: string; query: string; search: string | null }[] = [
    { name: "overview", method: "GET", path: "/admin/v1/billing", query: "tenant_id=other", search: "" },
    { name: "checkout", method: "POST", path: "/admin/v1/billing/checkout", query: "", search: "" },
    { name: "portal", method: "POST", path: "/admin/v1/billing/portal", query: "return_url=https%3A%2F%2Fevil.invalid", search: "" },
    { name: "ledger filters", method: "GET", path: "/admin/v1/billing/ledger", query: "limit=50&cursor=c&kind=usage&tenant_id=other", search: "?limit=50&cursor=c&kind=usage" },
    { name: "order filters", method: "GET", path: "/admin/v1/billing/orders", query: "limit=50&cursor=c&status=paid&tenant_id=other", search: "?limit=50&cursor=c&status=paid" },
    { name: "overview is read-only", method: "POST", path: "/admin/v1/billing", query: "", search: null },
    { name: "checkout is not readable", method: "GET", path: "/admin/v1/billing/checkout", query: "", search: null },
    { name: "portal is not readable", method: "GET", path: "/admin/v1/billing/portal", query: "", search: null },
    { name: "the provider webhook is never forwarded", method: "POST", path: "/billing/v1/dodo/webhook", query: "", search: null },
    { name: "the EZFP notify is never forwarded", method: "POST", path: "/billing/v1/ezfp/notify", query: "", search: null },
    { name: "the EZFP notify is never forwarded as GET", method: "GET", path: "/billing/v1/ezfp/notify", query: "out_trade_no=ord_1&trade_status=TRADE_SUCCESS", search: null },
    { name: "EZFP order re-check", method: "POST", path: "/admin/v1/billing/orders/ord_1/refresh", query: "tenant_id=other&out_trade_no=ord_2", search: "" },
    { name: "EZFP re-check is not readable", method: "GET", path: "/admin/v1/billing/orders/ord_1/refresh", query: "", search: null },
    { name: "EZFP re-check is not a PUT", method: "PUT", path: "/admin/v1/billing/orders/ord_1/refresh", query: "", search: null },
    { name: "traversal as order id on re-check", method: "POST", path: "/admin/v1/billing/orders/../refresh", query: "", search: null },
    { name: "no order read by id", method: "GET", path: "/admin/v1/billing/orders/ord_1", query: "", search: null },
    { name: "delete own order drops tenant and body-like query", method: "DELETE", path: "/admin/v1/billing/orders/ord_1", query: "tenant_id=other&status=paid", search: "" },
    { name: "no collection order delete", method: "DELETE", path: "/admin/v1/billing/orders", query: "", search: null },
    { name: "traversal as deleted order id", method: "DELETE", path: "/admin/v1/billing/orders/..", query: "", search: null },
    { name: "request a refund", method: "POST", path: "/admin/v1/billing/orders/ord_1/refund-requests", query: "tenant_id=other", search: "" },
    { name: "refund request is not a PUT", method: "PUT", path: "/admin/v1/billing/orders/ord_1/refund-requests", query: "", search: null },
    { name: "traversal as order id", method: "POST", path: "/admin/v1/billing/orders/../refund-requests", query: "", search: null },
    { name: "no tenant direct refund", method: "POST", path: "/admin/v1/billing/orders/ord_1/refund", query: "", search: null },
    { name: "refund request filters", method: "GET", path: "/admin/v1/billing/refund-requests", query: "limit=20&cursor=c&status=pending&order_id=ord_1&tenant_id=other", search: "?limit=20&cursor=c&status=pending&order_id=ord_1" },
    { name: "refund requests are not created by collection POST", method: "POST", path: "/admin/v1/billing/refund-requests", query: "", search: null },
    { name: "withdraw a refund request", method: "POST", path: "/admin/v1/billing/refund-requests/rr_1/cancel", query: "", search: "" },
    { name: "withdraw is not readable", method: "GET", path: "/admin/v1/billing/refund-requests/rr_1/cancel", query: "", search: null },
    { name: "a tenant cannot approve", method: "POST", path: "/admin/v1/billing/refund-requests/rr_1/approve", query: "", search: null },
    { name: "a tenant cannot reject", method: "POST", path: "/admin/v1/billing/refund-requests/rr_1/reject", query: "", search: null },
    { name: "a tenant cannot mark failed", method: "POST", path: "/admin/v1/billing/refund-requests/rr_1/fail", query: "", search: null },
    { name: "no single refund request read", method: "GET", path: "/admin/v1/billing/refund-requests/rr_1", query: "", search: null },
    { name: "alipay overview", method: "GET", path: "/admin/v1/billing/alipay", query: "user_id=other&tenant_id=other", search: "" },
    { name: "alipay overview is read-only", method: "POST", path: "/admin/v1/billing/alipay", query: "", search: null },
    { name: "alipay purchase", method: "POST", path: "/admin/v1/billing/alipay/purchases", query: "user_id=other", search: "" },
    { name: "alipay purchases are not listed", method: "GET", path: "/admin/v1/billing/alipay/purchases", query: "", search: null },
    { name: "alipay redeem", method: "POST", path: "/admin/v1/billing/alipay/redemptions", query: "amount=9", search: "" },
    { name: "alipay redemptions", method: "GET", path: "/admin/v1/billing/alipay/redemptions", query: "limit=20&cursor=c&tenant_id=other&status=pending", search: "?limit=20&cursor=c" },
    { name: "alipay refresh", method: "POST", path: "/admin/v1/billing/alipay/redemptions/apr_1/refresh", query: "", search: "" },
    { name: "alipay refresh is not readable", method: "GET", path: "/admin/v1/billing/alipay/redemptions/apr_1/refresh", query: "", search: null },
    { name: "traversal as redemption id", method: "POST", path: "/admin/v1/billing/alipay/redemptions/../refresh", query: "", search: null },
    { name: "no direct consume", method: "POST", path: "/admin/v1/billing/alipay/consume", query: "", search: null },
  ];
  for (const item of cases) {
    assert.equal(resolve(item.method, item.path, item.query)?.search ?? null, item.search, item.name);
    assert.equal(resolveOperatorUpstream(item.method, item.path.split("/").filter(Boolean), new URLSearchParams(item.query)), null, `${item.name}: not on the operator surface`);
  }
});

test("operator billing routes resolve only on the operator surface with their own filters", () => {
  const operatorResolve = (method: string, path: string, query = "") =>
    resolveOperatorUpstream(method, path.split("/").filter(Boolean), new URLSearchParams(query));
  const cases: { name: string; method: string; path: string; query?: string; search: string | null }[] = [
    { name: "list packages", method: "GET", path: "/operator/v1/billing/packages", search: "" },
    { name: "create package", method: "POST", path: "/operator/v1/billing/packages", search: "" },
    { name: "replace package", method: "PUT", path: "/operator/v1/billing/packages/pkg_1", search: "" },
    { name: "no package delete", method: "DELETE", path: "/operator/v1/billing/packages/pkg_1", search: null },
    { name: "traversal as package id", method: "PUT", path: "/operator/v1/billing/packages/..", search: null },
    { name: "the removed per-model prices are gone", method: "GET", path: "/operator/v1/billing/model-prices", search: null },
    { name: "pricing configuration", method: "GET", path: "/operator/v1/billing/pricing", query: "debug=1", search: "" },
    { name: "set an alias's pricing", method: "PUT", path: "/operator/v1/billing/pricing/models", query: "model=x", search: "" },
    { name: "delete an alias's pricing takes the alias and base", method: "DELETE", path: "/operator/v1/billing/pricing/models", query: "model=org%2Fm&base_revision=3&tenant_id=t", search: "?model=org%2Fm&base_revision=3" },
    { name: "an alias is never a path segment", method: "PUT", path: "/operator/v1/billing/pricing/models/m", search: null },
    { name: "default prices", method: "PUT", path: "/operator/v1/billing/pricing/default-prices", search: "" },
    { name: "revisions", method: "GET", path: "/operator/v1/billing/pricing/revisions", query: "limit=20&cursor=c&x=1", search: "?limit=20&cursor=c" },
    { name: "list plans", method: "GET", path: "/operator/v1/billing/plans", search: "" },
    { name: "create plan", method: "POST", path: "/operator/v1/billing/plans", search: "" },
    { name: "replace plan", method: "PUT", path: "/operator/v1/billing/plans/plan_1", search: "" },
    { name: "delete plan takes its base", method: "DELETE", path: "/operator/v1/billing/plans/plan_1", query: "base_revision=4&x=1", search: "?base_revision=4" },
    { name: "assign a tenant's plan", method: "PUT", path: "/operator/v1/billing/tenants/tnt_1/plan", search: "" },
    { name: "effective prices by plan", method: "GET", path: "/operator/v1/billing/effective-prices", query: "plan_id=plan_1&tenant_id=t", search: "?plan_id=plan_1" },
    { name: "price catalog", method: "GET", path: "/operator/v1/billing/catalog", query: "q=claude&status=active&limit=5&x=1", search: "?limit=5&q=claude&status=active" },
    { name: "catalog sync", method: "POST", path: "/operator/v1/billing/catalog/sync", search: "" },
    { name: "catalog sync is not readable", method: "GET", path: "/operator/v1/billing/catalog/sync", search: null },
    { name: "catalog reviews", method: "GET", path: "/operator/v1/billing/catalog/pending", search: "" },
    { name: "approve a review", method: "POST", path: "/operator/v1/billing/catalog/pending/approve", search: "" },
    { name: "preview all waiting reviews", method: "GET", path: "/operator/v1/billing/catalog/pending/approve-all", search: "" },
    { name: "approve all waiting reviews", method: "POST", path: "/operator/v1/billing/catalog/pending/approve-all", search: "" },
    { name: "reject a review", method: "POST", path: "/operator/v1/billing/catalog/pending/reject", search: "" },
    { name: "per-request usage", method: "GET", path: "/operator/v1/usage/records", query: "tenant_id=t&model=m&key_id=k&since=a&until=b&limit=5&cursor=c&x=1", search: "?since=a&until=b&tenant_id=t&model=m&key_id=k&limit=5&cursor=c" },
    { name: "list tenants", method: "GET", path: "/operator/v1/billing/tenants", query: "limit=25&cursor=c&status=active&q=acme&debug=1", search: "?limit=25&cursor=c&status=active&q=acme" },
    { name: "set mode", method: "PUT", path: "/operator/v1/billing/tenants/tnt_1/mode", search: "" },
    { name: "mode is not readable", method: "GET", path: "/operator/v1/billing/tenants/tnt_1/mode", search: null },
    { name: "adjust balance", method: "POST", path: "/operator/v1/billing/tenants/tnt_1/adjust", search: "" },
    { name: "adjust is not a PUT", method: "PUT", path: "/operator/v1/billing/tenants/tnt_1/adjust", search: null },
    { name: "orders by tenant", method: "GET", path: "/operator/v1/billing/orders", query: "limit=50&status=paid&tenant_id=tnt_1&kind=x", search: "?limit=50&status=paid&tenant_id=tnt_1" },
    { name: "ledger by tenant", method: "GET", path: "/operator/v1/billing/ledger", query: "cursor=c&kind=adjust&tenant_id=tnt_1&status=x", search: "?cursor=c&kind=adjust&tenant_id=tnt_1" },
    { name: "refund requests by status and tenant", method: "GET", path: "/operator/v1/billing/refund-requests", query: "limit=20&cursor=c&status=pending&tenant_id=tnt_1&order_id=ord_1&kind=x", search: "?limit=20&cursor=c&status=pending&tenant_id=tnt_1&order_id=ord_1" },
    { name: "approve", method: "POST", path: "/operator/v1/billing/refund-requests/rr_1/approve", search: "" },
    { name: "approve is not a PUT", method: "PUT", path: "/operator/v1/billing/refund-requests/rr_1/approve", search: null },
    { name: "reject", method: "POST", path: "/operator/v1/billing/refund-requests/rr_1/reject", search: "" },
    { name: "mark failed", method: "POST", path: "/operator/v1/billing/refund-requests/rr_1/fail", search: "" },
    { name: "mark failed is not a DELETE", method: "DELETE", path: "/operator/v1/billing/refund-requests/rr_1/fail", search: null },
    { name: "an operator never withdraws a tenant's request", method: "POST", path: "/operator/v1/billing/refund-requests/rr_1/cancel", search: null },
    { name: "unknown review action", method: "POST", path: "/operator/v1/billing/refund-requests/rr_1/succeed", search: null },
    { name: "traversal as refund id", method: "POST", path: "/operator/v1/billing/refund-requests/../approve", search: null },
    { name: "direct refund", method: "POST", path: "/operator/v1/billing/orders/ord_1/refund", query: "amount_minor=1", search: "" },
    { name: "direct refund is not readable", method: "GET", path: "/operator/v1/billing/orders/ord_1/refund", search: null },
    { name: "an operator does not file tenant requests", method: "POST", path: "/operator/v1/billing/orders/ord_1/refund-requests", search: null },
  ];
  for (const item of cases) {
    assert.equal(operatorResolve(item.method, item.path, item.query)?.search ?? null, item.search, item.name);
    assert.equal(resolve(item.method, item.path, item.query ?? ""), null, `${item.name}: not on the tenant surface`);
  }
});

test("tenant node providers are allowlisted on the admin surface only", () => {
  const operatorResolve = (method: string, path: string) => resolveOperatorUpstream(method, path.split("/").filter(Boolean), new URLSearchParams());
  const node = "/admin/v1/nodes/tnode.tnt_1.0123456789abcdef0123456789abcdef/providers";
  for (const [method, path] of [["GET", node], ["PUT", `${node}/remote-openai`], ["DELETE", `${node}/remote-openai`]]) {
    assert.equal(resolve(method, path)?.path, path);
    assert.equal(operatorResolve(method, path), null);
  }
  assert.equal(resolve("POST", node), null);
  assert.equal(resolve("PUT", node), null);
  assert.equal(resolve("GET", `${node}/remote-openai/extra`), null);
});

test("tenant usage records and prices are allowlisted on the admin surface only", () => {
  const operatorResolve = (method: string, path: string) => resolveOperatorUpstream(method, path.split("/").filter(Boolean), new URLSearchParams());
  const records = resolve("GET", "/admin/v1/usage/records", "model=m&key_id=k&since=a&until=b&limit=5&cursor=c&tenant_id=other");
  assert.equal(records?.search, "?since=a&until=b&model=m&key_id=k&limit=5&cursor=c", "a tenant never names another tenant");
  assert.equal(resolve("GET", "/admin/v1/billing/prices", "plan_id=p")?.search, "");
  assert.equal(resolve("GET", "/admin/v1/billing/effective-prices", ""), null);
  assert.equal(operatorResolve("GET", "/admin/v1/usage/records"), null);
  assert.equal(operatorResolve("GET", "/admin/v1/billing/prices"), null);
});

test("Ark keys and video tasks are allowlisted per surface", () => {
  const operatorResolve = (method: string, path: string, query = "") => resolveOperatorUpstream(method, path.split("/").filter(Boolean), new URLSearchParams(query));
  for (const surface of ["admin", "operator"] as const) {
    const at = surface === "admin" ? resolve : operatorResolve;
    const other = surface === "admin" ? operatorResolve : resolve;
    const base = `/${surface}/v1/ark`;
    for (const method of ["GET", "PUT", "DELETE"]) {
      assert.deepEqual(at(method, base), { path: base, search: "" });
      assert.equal(other(method, base), null, `${surface} ${method}: not on the other surface`);
    }
    assert.equal(at("POST", base), null);
    const tasks = at("GET", `${base}/tasks`, "page_num=2&page_size=20&status=queued&model=m&tenant_id=other");
    assert.equal(tasks?.search, "?page_num=2&page_size=20&status=queued&model=m", "no other selector is forwarded");
    assert.equal(at("DELETE", `${base}/tasks/cgt-2025_abc.1`)?.path, `${base}/tasks/cgt-2025_abc.1`);
    assert.equal(at("GET", `${base}/tasks/cgt-1`), null, "a single task is not readable");
    assert.equal(at("DELETE", `${base}/tasks`), null, "tasks are not deleted in bulk");
    assert.equal(at("DELETE", `${base}/tasks/..`), null);
    assert.equal(at("DELETE", `${base}/tasks/a%2Fb`), null);
  }
});

test("platform email settings are operator-only", () => {
  const operatorResolve = (method: string, path: string, query = "") => resolveOperatorUpstream(method, path.split("/").filter(Boolean), new URLSearchParams(query));
  for (const method of ["GET", "PUT", "DELETE"]) {
    assert.deepEqual(operatorResolve(method, "/operator/v1/email", "to=x"), { path: "/operator/v1/email", search: "" });
    assert.equal(resolve(method, "/operator/v1/email"), null, `${method}: not on the tenant surface`);
    assert.equal(resolve(method, "/admin/v1/email"), null);
  }
  assert.equal(operatorResolve("POST", "/operator/v1/email"), null);
  assert.deepEqual(operatorResolve("POST", "/operator/v1/email/test"), { path: "/operator/v1/email/test", search: "" });
  assert.equal(operatorResolve("GET", "/operator/v1/email/test"), null);
  assert.equal(resolve("POST", "/operator/v1/email/test"), null);
  assert.equal(operatorResolve("POST", "/operator/v1/email/test/x"), null);
});

test("tenant picker contacts and exact IDs are operator-only", () => {
  const path = ["operator", "v1", "tenants"];
  const query = new URLSearchParams("contact=1&ids=tnt_a,tnt_b&unrelated=1");
  assert.equal(resolveOperatorUpstream("GET", path, query)?.search, "?contact=1&ids=tnt_a%2Ctnt_b");
  assert.equal(resolveUpstream("GET", path, query), null);
});
