import { studioErrorCode } from "@/lib/studio/contract";
import { artifactResponseHeaders } from "@/lib/studio/artifacts";
import { serverConfig } from "@/lib/server/config";
import { errorResponse } from "@/lib/server/responses";
import { readSession } from "@/lib/server/session";

/**
 * One file of a room: authenticates the reader and streams the Gateway's
 * bytes through without buffering them. The Gateway always declares it a
 * download, whatever it is.
 *
 * 房间的一个文件：鉴权读取者，并把 Gateway 的字节不经缓冲地流式转发。无论文件是什么，
 * Gateway 都把它声明为下载。
 */

const ROOM_ID = /^crm_[A-Za-z0-9_-]{1,36}$/;
const FILE_ID = /^cfl_[A-Za-z0-9_-]{1,36}$/;
// A download may be slow on a poor link, but not endless.
// 弱网下载可能很慢，但不能没有尽头。
const MAX_DOWNLOAD_MS = 15 * 60_000;

type Context = { params: Promise<{ id: string; fileId: string }> };

export async function GET(request: Request, context: Context): Promise<Response> {
  const { id, fileId } = await context.params;
  if (!ROOM_ID.test(id) || !FILE_ID.test(fileId)) return errorResponse(404, "not_found");
  const session = await readSession();
  if (!session) return errorResponse(401, "unauthorized");

  // Only the download name travels on, cut to what a header can carry.
  // 只转发下载文件名，并截到响应头能容纳的长度。
  const name = (new URL(request.url).searchParams.get("name") ?? "").slice(0, 255);
  const query = name ? `?name=${encodeURIComponent(name)}` : "";

  let upstream: Response;
  try {
    upstream = await fetch(`${serverConfig().gatewayUrl}/studio/v1/collab/rooms/${id}/files/${fileId}${query}`, {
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
  return new Response(upstream.body, { headers: artifactResponseHeaders(upstream.headers) });
}
