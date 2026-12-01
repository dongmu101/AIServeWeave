import { isTrustedWrite } from "@/lib/studio/request-origin";
import { serverConfig } from "@/lib/server/config";
import { gatewayAnswer } from "@/lib/server/gateway-answer";
import { errorResponse } from "@/lib/server/responses";
import { readSession } from "@/lib/server/session";

/**
 * Starting a generation (an image or a video from the media pages):
 * authenticates the member and streams the request body to the Gateway's
 * POST /studio/v1/generations without buffering it, exactly as starting a
 * flow run does (app/api/studio/flows/[id]/runs/start). A video may come with
 * uploaded frames and reference images as multipart/form-data, which must
 * not sit in this process's memory; this route sets no size bound of its
 * own, and the Gateway answers 413 when the upload is too large.
 *
 * 启动一次生成（媒体页上的图片或视频）：鉴权成员，并把请求体不经缓冲地流式转发给 Gateway 的
 * POST /studio/v1/generations，与启动编排运行（app/api/studio/flows/[id]/runs/start）完全
 * 相同。视频可能以 multipart/form-data 带上上传的首尾帧与参考图，不能放在本进程内存里；本路由
 * 不设自己的大小上限，上传过大时由 Gateway 回答 413。
 */

// An upload may be slow on a poor link, but not endless.
// 弱网下上传可能很慢，但不能没有尽头。
const MAX_UPLOAD_MS = 15 * 60_000;

export async function POST(request: Request): Promise<Response> {
  if (!isTrustedWrite({
    method: request.method,
    origin: request.headers.get("origin"),
    host: request.headers.get("host"),
    secFetchSite: request.headers.get("sec-fetch-site"),
  })) {
    return errorResponse(403, "forbidden_origin");
  }
  const session = await readSession();
  if (!session) return errorResponse(401, "unauthorized");

  const contentType = request.headers.get("content-type") ?? "";
  const media = contentType.split(";")[0].trim().toLowerCase();
  if ((media !== "application/json" && media !== "multipart/form-data") || !request.body) return errorResponse(400, "invalid_request");

  const headers: Record<string, string> = { Authorization: `Bearer ${session.token}`, "Content-Type": contentType, Accept: "application/json" };
  const length = request.headers.get("content-length");
  if (length !== null && /^\d{1,15}$/.test(length)) headers["Content-Length"] = length;

  let upstream: Response;
  try {
    upstream = await fetch(`${serverConfig().gatewayUrl}/studio/v1/generations`, {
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
  // The answer is a small JSON document (the run, or the refusal).
  // 应答是一个很小的 JSON 文档（运行本身或拒绝）。
  return gatewayAnswer(upstream.status, await upstream.text().catch(() => ""));
}
