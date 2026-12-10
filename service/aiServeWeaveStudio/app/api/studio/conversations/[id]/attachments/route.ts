import { isTrustedWrite } from "@/lib/studio/request-origin";
import { serverConfig } from "@/lib/server/config";
import { gatewayAnswer } from "@/lib/server/gateway-answer";
import { errorResponse } from "@/lib/server/responses";
import { readSession } from "@/lib/server/session";

/**
 * Uploading one attachment to a conversation: authenticates the member and
 * streams the multipart body to the Gateway's
 * POST /studio/v1/conversations/{id}/attachments without buffering it, as
 * starting a generation does. This route sets no size bound of its own; the
 * Gateway checks the file's type and size and answers 413 when it is too
 * large.
 *
 * 向对话上传一个附件：鉴权成员，并把 multipart 请求体不经缓冲地流式转发给 Gateway 的
 * POST /studio/v1/conversations/{id}/attachments，与启动生成相同。本路由不设自己的大小上限；
 * 由 Gateway 检查文件的类型与大小，过大时回答 413。
 */

const CONVERSATION_ID = /^cnv_[A-Za-z0-9_-]{1,36}$/;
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
  if (!CONVERSATION_ID.test(id)) return errorResponse(404, "not_found");
  const session = await readSession();
  if (!session) return errorResponse(401, "unauthorized");

  const contentType = request.headers.get("content-type") ?? "";
  if (contentType.split(";")[0].trim().toLowerCase() !== "multipart/form-data" || !request.body) return errorResponse(400, "invalid_request");

  const headers: Record<string, string> = { Authorization: `Bearer ${session.token}`, "Content-Type": contentType, Accept: "application/json" };
  const length = request.headers.get("content-length");
  if (length !== null && /^\d{1,15}$/.test(length)) headers["Content-Length"] = length;

  let upstream: Response;
  try {
    upstream = await fetch(`${serverConfig().gatewayUrl}/studio/v1/conversations/${id}/attachments`, {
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
  // The answer is a small JSON document (the attachment, or the refusal).
  // 应答是一个很小的 JSON 文档（附件描述或拒绝）。
  return gatewayAnswer(upstream.status, await upstream.text().catch(() => ""));
}
