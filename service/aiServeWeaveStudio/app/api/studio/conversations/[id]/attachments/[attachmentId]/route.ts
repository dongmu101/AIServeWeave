import { studioErrorCode } from "@/lib/studio/contract";
import { artifactResponseHeaders } from "@/lib/studio/artifacts";
import { serverConfig } from "@/lib/server/config";
import { errorResponse } from "@/lib/server/responses";
import { readSession } from "@/lib/server/session";

/**
 * One attachment of a conversation: authenticates the reader and streams the
 * Gateway's bytes through without buffering them, like a run's artifact. The
 * Gateway declares an image inline so it can be previewed and anything else
 * as a download; the headers that keep the bytes inert are added here.
 *
 * 对话中的一个附件：鉴权读取者，并把 Gateway 的字节不经缓冲地流式转发，与运行产物相同。
 * Gateway 把图片声明为内联以便预览，其他一律作为下载；让字节保持惰性的头在这里加上。
 */

const CONVERSATION_ID = /^cnv_[A-Za-z0-9_-]{1,36}$/;
const ATTACHMENT_ID = /^satt_[A-Za-z0-9_-]{1,35}$/;
// A download may be slow on a poor link, but not endless.
// 弱网下载可能很慢，但不能没有尽头。
const MAX_DOWNLOAD_MS = 15 * 60_000;

type Context = { params: Promise<{ id: string; attachmentId: string }> };

export async function GET(request: Request, context: Context): Promise<Response> {
  const { id, attachmentId } = await context.params;
  if (!CONVERSATION_ID.test(id) || !ATTACHMENT_ID.test(attachmentId)) return errorResponse(404, "not_found");
  const session = await readSession();
  if (!session) return errorResponse(401, "unauthorized");

  // Only the download name travels on, cut to what a header can carry.
  // 只转发下载文件名，并截到响应头能容纳的长度。
  const name = (new URL(request.url).searchParams.get("name") ?? "").slice(0, 255);
  const query = name ? `?name=${encodeURIComponent(name)}` : "";

  let upstream: Response;
  try {
    upstream = await fetch(`${serverConfig().gatewayUrl}/studio/v1/conversations/${id}/attachments/${attachmentId}${query}`, {
      // Identity: the length passed on must be the length of the bytes passed on.
      // 不压缩：传递的长度必须是所传字节的长度。
      headers: { Authorization: `Bearer ${session.token}`, "Accept-Encoding": "identity" },
      cache: "no-store",
      redirect: "manual",
      signal: AbortSignal.any([request.signal, AbortSignal.timeout(MAX_DOWNLOAD_MS)]),
    });
  } catch {
    return errorResponse(502, "upstream");
  }
  if (!upstream.ok || !upstream.body) {
    const code = studioErrorCode(await upstream.text().catch(() => "")) || (upstream.status === 401 ? "unauthorized" : "upstream");
    return errorResponse(upstream.status >= 400 && upstream.status < 600 ? upstream.status : 502, code);
  }
  const headers = artifactResponseHeaders(upstream.headers);
  // An attachment id is never reused, so the browser may keep its copy.
  // 附件 id 从不复用，浏览器可以保留副本。
  headers.set("Cache-Control", "private, max-age=86400, immutable");
  return new Response(upstream.body, { headers });
}
