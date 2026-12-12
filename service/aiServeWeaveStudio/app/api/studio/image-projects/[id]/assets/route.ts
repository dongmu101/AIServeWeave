import { isTrustedWrite } from "@/lib/studio/request-origin";
import { serverConfig } from "@/lib/server/config";
import { gatewayAnswer } from "@/lib/server/gateway-answer";
import { errorResponse } from "@/lib/server/responses";
import { readSession } from "@/lib/server/session";

const MAX_UPLOAD_MS = 15 * 60_000;

export async function POST(
  request: Request,
  context: { params: Promise<{ id: string }> },
): Promise<Response> {
  const { id } = await context.params;
  if (!/^ip_[A-Za-z0-9_-]+$/.test(id)) return errorResponse(404, "not_found");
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
  const session = await readSession();
  if (!session) return errorResponse(401, "unauthorized");

  const contentType = request.headers.get("content-type") ?? "";
  const media = contentType.split(";")[0].trim().toLowerCase();
  if (
    (media !== "application/json" && media !== "multipart/form-data") ||
    !request.body
  )
    return errorResponse(400, "invalid_request");

  const headers: Record<string, string> = {
    Authorization: `Bearer ${session.token}`,
    "Content-Type": contentType,
    Accept: "application/json",
  };
  const length = request.headers.get("content-length");
  if (length !== null && /^\d{1,15}$/.test(length))
    headers["Content-Length"] = length;

  let upstream: Response;
  try {
    upstream = await fetch(
      `${serverConfig().gatewayUrl}/studio/v1/image-projects/${id}/assets`,
      {
        method: "POST",
        headers,
        body: request.body,
        // Streaming a request body needs half duplex.
        // 流式发送请求体需要半双工。
        duplex: "half",
        cache: "no-store",
        redirect: "manual",
        signal: AbortSignal.any([
          request.signal,
          AbortSignal.timeout(MAX_UPLOAD_MS),
        ]),
      } as RequestInit & { duplex: "half" },
    );
  } catch {
    return errorResponse(502, "upstream");
  }
  // The answer is a small JSON document (the run, or the refusal).
  // 应答是一个很小的 JSON 文档（运行本身或拒绝）。
  return gatewayAnswer(upstream.status, await upstream.text().catch(() => ""));
}
