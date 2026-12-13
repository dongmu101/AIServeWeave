import { apiDocBodyLimit } from "@/lib/console/api-docs";
import { isArkPath, sanitizeArkError } from "@/lib/console/ark";
import { EMAIL_PATH, EMAIL_TEST_PATH, TEST_SEND_TIMEOUT_MS, sanitizeEmailError } from "@/lib/console/email-settings";
import { MAX_ROUTE_DOCUMENT_BYTES, routeBodyLimit } from "@/lib/console/model-routes";
import { modelAccessBodyLimit } from "@/lib/console/model-access";
import { CATALOG_APPROVE_ALL_PATH } from "@/lib/console/pricing";
import { isTrustedWrite } from "@/lib/console/request-origin";
import { MAX_CONTENT_BYTES, templateBodyLimit } from "@/lib/console/workflow-templates";
import { resolveOperatorUpstream } from "@/lib/console/upstream-routes";
import { callControlPlane } from "@/lib/server/control-plane";
import {
  errorResponse,
  jsonResponse,
  rawJsonResponse,
  readBoundedText,
} from "@/lib/server/responses";
import { clearOperatorSession, readOperatorSession } from "@/lib/server/operator-session";

/** Platform requests use only the independently sealed platform session and allowlist.
 * 平台请求仅使用独立密封的平台会话与白名单。 */

/** RouteContext is the catch-all segment Next.js hands the handler.
 *
 * RouteContext 是 Next.js 交给 handler 的通配路径段。 */
interface RouteContext {
  params: Promise<{ path: string[] }>;
}

/** ARK_CALL_TIMEOUT_MS bounds an Ark call (key check, task list or cancel,
 * 20 seconds each upstream).
 *
 * ARK_CALL_TIMEOUT_MS 限定一次方舟调用（检查 Key、任务列表或取消，上游各 20 秒）。 */
const ARK_CALL_TIMEOUT_MS = 30_000;
const CATALOG_APPROVE_ALL_TIMEOUT_MS = 35_000;

/** GET forwards a read.
 *
 * GET 转发一次读取。 */
export async function GET(request: Request, context: RouteContext) {
  return forward(request, context);
}

/** POST forwards a creation.
 *
 * POST 转发一次创建。 */
export async function POST(request: Request, context: RouteContext) {
  return forward(request, context);
}

/** PUT forwards a replacement.
 *
 * PUT 转发一次整体替换。 */
export async function PUT(request: Request, context: RouteContext) {
  return forward(request, context);
}

/** PATCH forwards a full-replace update (e.g. an alert rule edit — the
 * control plane treats this PATCH as a full replacement, not a partial
 * merge, see types.AlertRuleRequest's doc comment).
 *
 * PATCH 转发一次整体替换式更新（例如告警规则编辑——控制面把这个 PATCH 当作整体
 * 替换而非局部合并，见 types.AlertRuleRequest 的文档注释）。 */
export async function PATCH(request: Request, context: RouteContext) {
  return forward(request, context);
}

/** DELETE forwards a removal.
 *
 * DELETE 转发一次删除。 */
export async function DELETE(request: Request, context: RouteContext) {
  return forward(request, context);
}

/**
 * forward runs the four checks every call passes: the caller has a session,
 * the call is one the allowlist names, a write came from this origin, and the
 * body is bounded. Only then does anything leave for the control plane.
 *
 * forward 执行每次调用都要通过的四项检查：调用方持有会话、该调用在白名单之列、写操作
 * 来自本源、请求体在上限之内。只有全部通过，才会有东西发往控制面。
 */
async function forward(
  request: Request,
  context: RouteContext
): Promise<Response> {
  const session = await readOperatorSession();
  if (!session) {
    return errorResponse(401, "unauthorized");
  }

  const url = new URL(request.url);
  const { path } = await context.params;
  const upstream = resolveOperatorUpstream(request.method, path, url.searchParams);
  if (!upstream) {
    // An unlisted call is answered as not found rather than forbidden: the
    // Console has no such endpoint, and saying "forbidden" would suggest the
    // right session could reach it.
    //
    // 未在白名单中的调用以「不存在」作答而不是「被禁止」：Console 根本没有这个端点，
    // 说「被禁止」会暗示换一个会话就能到达它。
    return errorResponse(404, "not_found");
  }

  if (
    !isTrustedWrite({
      method: request.method,
      origin: request.headers.get("origin"),
      host: request.headers.get("host"),
      secFetchSite: request.headers.get("sec-fetch-site"),
    })
  ) {
    return errorResponse(403, "forbidden_origin");
  }

  let body: string | undefined;
  if (request.method !== "GET") {
    const raw = await readBoundedText(request, routeBodyLimit(upstream.path) ?? modelAccessBodyLimit(upstream.path) ?? templateBodyLimit(upstream.path) ?? apiDocBodyLimit(upstream.path));
    if (raw === null) {
      return errorResponse(413, "body_too_large");
    }
    body = raw.trim() === "" ? "{}" : raw;
  }

  // The Ark endpoints go to Ark: a key save checks the key first, a task list
  // or cancel asks Ark. Their 400 and 503 carry a code the page needs.
  // 方舟端点要访问方舟：保存 Key 先检查，任务列表或取消要询问方舟。它们的 400 与 503 带有页面
  // 需要的 code。
  const isArk = isArkPath("operator", upstream.path);
  const isCatalogBatchWrite = request.method === "POST" && upstream.path === CATALOG_APPROVE_ALL_PATH;
  // A test email waits for the mail provider (20 seconds upstream); a refused
  // email settings save carries a code and the offending field.
  // 测试邮件要等待邮件服务商（上游 20 秒）；被拒的邮件设置保存带有 code 与出错字段。
  const isEmailTest = request.method === "POST" && upstream.path === EMAIL_TEST_PATH;
  const isEmailSave = request.method === "PUT" && upstream.path === EMAIL_PATH;
  const result = await callControlPlane({
    method: request.method,
    path: upstream.path,
    search: upstream.search,
    token: session.token,
    body,
    timeoutMs: isArk ? ARK_CALL_TIMEOUT_MS : isCatalogBatchWrite ? CATALOG_APPROVE_ALL_TIMEOUT_MS : isEmailTest ? TEST_SEND_TIMEOUT_MS : undefined,
    maxResponseBytes:
      upstream.path === "/operator/v1/agent-enrollment"
        ? 128 * 1024
        : upstream.path === "/operator/v1/routes" || upstream.path.startsWith("/operator/v1/routes/")
        ? MAX_ROUTE_DOCUMENT_BYTES
        : upstream.path.startsWith("/operator/v1/workflow-templates/")
          ? MAX_CONTENT_BYTES
          : undefined,
  });
  if (result.kind !== "response") {
    return errorResponse(result.kind === "timeout" ? 504 : 502, "upstream");
  }

  if (result.status === 401) {
    // The control plane rejected the token this session holds, so the session
    // is over: clearing it here means the next page load goes to sign-in
    // rather than rendering a shell whose every request will fail.
    //
    // 控制面拒绝了本会话持有的令牌，因此会话已经结束：在这里清掉它，意味着下一次页面
    // 加载会走向登录，而不是渲染一个每个请求都会失败的外壳。
    await clearOperatorSession();
    return errorResponse(401, "unauthorized");
  }
  if (result.status === 204) {
    return jsonResponse(204, null);
  }
  if ((result.status === 400 || result.status === 503) && isArk) {
    return jsonResponse(result.status, { error: "upstream_error", ...sanitizeArkError(result.text) });
  }
  if (result.status === 400 && isEmailSave) {
    return jsonResponse(400, { error: "upstream_error", ...sanitizeEmailError(result.text) });
  }
  if (result.status >= 400) {
    return errorResponse(result.status, "upstream_error");
  }
  return rawJsonResponse(result.status, result.text);
}
