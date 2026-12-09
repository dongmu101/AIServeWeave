import "server-only";

import { parseCatalog, type Catalog } from "@/lib/console/billing";
import { createTtlCache } from "@/lib/console/ttl-cache";
import { callControlPlane } from "@/lib/server/control-plane";

/**
 * The control plane uses 404 for billing disabled. A transient failure must
 * not look like an empty catalog. This request needs no session.
 *
 * 控制面以 404 表示计费未开启。临时失败不能看起来像空目录。此请求不需要会话。
 */
async function fetchCatalog(): Promise<Catalog | "disabled" | "failed"> {
  const result = await callControlPlane({ method: "GET", path: "/billing/v1/catalog" });
  if (result.kind !== "response") return "failed";
  if (result.status === 404) return "disabled";
  if (result.status !== 200) return "failed";
  try {
    return parseCatalog(JSON.parse(result.text));
  } catch {
    return "failed";
  }
}

/**
 * The catalog is the same for every visitor and the public pages anonymous
 * traffic lands on (`/` and `/pricing`) both read it, so each Console process
 * reuses it for CATALOG_TTL_MS instead of calling the control plane per visit.
 * A price change shows up within that window. A failure is not kept: the next
 * visit asks again.
 *
 * 目录对每个访客都一样，匿名流量落地的公开页（`/` 与 `/pricing`）都读取它，因此每个
 * Console 进程在 CATALOG_TTL_MS 内复用它，而不是每次访问都调用控制面。价格变更在这段时间
 * 内生效。失败不缓存：下一次访问会重新请求。
 */
const CATALOG_TTL_MS = 30_000;
export const loadCatalog = createTtlCache(fetchCatalog, { ttlMs: CATALOG_TTL_MS, keep: catalog => catalog !== "failed" });
