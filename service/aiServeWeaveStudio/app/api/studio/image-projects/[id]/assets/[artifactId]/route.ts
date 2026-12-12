import { studioErrorCode } from "@/lib/studio/contract";
import { artifactResponseHeaders } from "@/lib/studio/artifacts";
import { isTrustedWrite } from "@/lib/studio/request-origin";
import { serverConfig } from "@/lib/server/config";
import { errorResponse } from "@/lib/server/responses";
import { readSession } from "@/lib/server/session";

const MAX_DOWNLOAD_MS = 15 * 60_000;

type Context = { params: Promise<{ id: string; artifactId: string }> };

export async function GET(
  request: Request,
  context: Context,
): Promise<Response> {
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
  const { id, artifactId } = await context.params;
  if (
    !/^ip_[A-Za-z0-9_-]+$/.test(id) ||
    !/^ipa_[A-Za-z0-9_-]+$/.test(artifactId)
  )
    return errorResponse(404, "not_found");
  const session = await readSession();
  if (!session) return errorResponse(401, "unauthorized");

  let upstream: Response;
  try {
    upstream = await fetch(
      `${serverConfig().gatewayUrl}/studio/v1/image-projects/${id}/assets/${artifactId}`,
      {
        // Identity: the length passed on must be the length of the bytes passed on.
        // 不压缩：传递的长度必须是所传字节的长度。
        headers: {
          Authorization: `Bearer ${session.token}`,
          "Accept-Encoding": "identity",
        },
        cache: "no-store",
        redirect: "manual",
        signal: AbortSignal.any([
          request.signal,
          AbortSignal.timeout(MAX_DOWNLOAD_MS),
        ]),
      },
    );
  } catch {
    return errorResponse(502, "upstream");
  }
  if (!upstream.ok || !upstream.body) {
    const code =
      studioErrorCode(await upstream.text().catch(() => "")) ||
      (upstream.status === 401 ? "unauthorized" : "upstream");
    return errorResponse(
      upstream.status >= 400 && upstream.status < 600 ? upstream.status : 502,
      code,
    );
  }
  return new Response(upstream.body, {
    headers: artifactResponseHeaders(upstream.headers),
  });
}
