import { isTrustedWrite } from "@/lib/studio/request-origin";
import { serverConfig } from "@/lib/server/config";
import { gatewayAnswer } from "@/lib/server/gateway-answer";
import { errorResponse } from "@/lib/server/responses";
import { readSession } from "@/lib/server/session";

/**
 * Giving a room one file: authenticates the member and streams the multipart
 * body to the Gateway's POST /studio/v1/collab/rooms/{id}/files without
 * buffering it. Who it is for travels in the query. The Gateway
 * checks the size and answers 413 when it is too large.
 *
 * 交给房间一个文件：鉴权成员，并把 multipart 请求体不经缓冲地流式转发给 Gateway 的
 * POST /studio/v1/collab/rooms/{id}/files。接收者放在查询参数中。由 Gateway 检查大小，
 * 过大时回答 413。
 */

const ROOM_ID = /^crm_[A-Za-z0-9_-]{1,36}$/;
// An upload may be slow on a poor link, but not endless.
// 弱网下上传可能很慢，但不能没有尽头。
const MAX_UPLOAD_MS = 15 * 60_000;

type Context = { params: Promise<{ id: string }> };

export async function POST(request: Request, context: Context): Promise<Response> {
  if (!isTrustedWrite({
    method: request.method,
    origin: request.headers.get("origin"),
    host: request.headers.get("host"),
    secFetchSite: request.headers.get("sec-fetch-site"),
  })) {
    return errorResponse(403, "forbidden_origin");
  }
  const { id } = await context.params;
  if (!ROOM_ID.test(id)) return errorResponse(404, "not_found");
  const session = await readSession();
  if (!session) return errorResponse(401, "unauthorized");

  const contentType = request.headers.get("content-type") ?? "";
  if (contentType.split(";")[0].trim().toLowerCase() !== "multipart/form-data" || !request.body) return errorResponse(400, "invalid_request");

  const headers: Record<string, string> = { Authorization: `Bearer ${session.token}`, "Content-Type": contentType, Accept: "application/json" };
  const length = request.headers.get("content-length");
  if (length !== null && /^\d{1,15}$/.test(length)) headers["Content-Length"] = length;

  const query = new URLSearchParams({ to: new URL(request.url).searchParams.get("to") ?? "" });
  let upstream: Response;
  try {
    upstream = await fetch(`${serverConfig().gatewayUrl}/studio/v1/collab/rooms/${id}/files?${query}`, {
      method: "POST",
      headers,
      body: request.body,
      // Streaming a request body needs half duplex.
      // 流式发送请求体需要半双工。
      duplex: "half",
      cache: "no-store",
      redirect: "manual",
      signal: AbortSignal.any([request.signal, AbortSignal.timeout(MAX_UPLOAD_MS)]),
    } as RequestInit & { duplex: "half" });
  } catch {
    return errorResponse(502, "upstream");
  }
  // The answer is a small JSON document (the room, or the refusal).
  // 应答是一个很小的 JSON 文档（房间或拒绝）。
  return gatewayAnswer(upstream.status, await upstream.text().catch(() => ""));
}
