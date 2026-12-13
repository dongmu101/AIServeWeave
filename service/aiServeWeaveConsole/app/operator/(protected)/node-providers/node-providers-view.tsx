"use client";

import * as React from "react";
import { usePathname, useRouter, useSearchParams } from "next/navigation";
import { RefreshCwIcon, SearchIcon, ServerIcon } from "lucide-react";
import { cn } from "cn";

import { Message } from "@/components/i18n/message";
import { useI18n } from "@/components/i18n/provider";
import { NodeProvidersPanel } from "@/components/console/node-providers-panel";
import { EmptyState, ErrorState, FormError, LoadingState } from "@/components/console/states";
import { useResource } from "@/components/console/use-resource";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { tenantNodeOwner } from "@/lib/console/node-access";
import { parseNodeStates, type NodeState } from "@/lib/console/node-ops";
import { nodePathSegment } from "@/lib/console/node-path";
import type { MessageKey } from "@/lib/i18n/messages";

/** NODE_QUERY_PARAM preselects a node, e.g. from the fleet page's per-node link.
 * NODE_QUERY_PARAM 用于预选节点，例如来自节点管理页每台节点上的链接。 */
export const NODE_QUERY_PARAM = "node";

/** checkNodeId trims raw and accepts only path-safe platform node ids.
 * checkNodeId 去除首尾空白，只接受可安全放进路径的平台节点 id。 */
function checkNodeId(raw: string): { nodeId: string; problem?: undefined } | { nodeId?: undefined; problem: MessageKey } {
  const id = raw.trim();
  if (!nodePathSegment(id)) return { problem: "operator.nodeIdIsRequiredAndCannotContainPath" };
  if (tenantNodeOwner(id) !== null) return { problem: "operator.nodeProvidersTenantNode" };
  return { nodeId: id };
}

/** NodeFlags shows the Registry flags that matter when provisioning a node. / NodeFlags 展示下发时需要留意的 Registry 标记。 */
function NodeFlags({ node }: { node: NodeState | undefined }) {
  if (!node || !(node.pendingApproval || node.disabled || node.maintenance)) return null;
  return <span className="flex flex-wrap gap-1">
    {node.pendingApproval ? <Badge variant="outline" className="border-amber-500/40 text-amber-700 dark:text-amber-400"><Message id="operator.pendingApproval" /></Badge> : null}
    {node.disabled ? <Badge variant="destructive"><Message id="operator.disabled" /></Badge> : null}
    {node.maintenance ? <Badge variant="secondary"><Message id="tenant.inMaintenance" /></Badge> : null}
  </span>;
}

/**
 * NodeProvidersView is a master-detail page: the platform nodes the Registry
 * knows on one side, with a filter and a field for an id it does not list,
 * and the chosen node's provider panel on the other. The choice is kept in
 * ?node= so a reload or a shared link opens the same node.
 *
 * NodeProvidersView 是主从布局：一侧是 Registry 已知的平台节点，带筛选框，并可输入列表中
 * 没有的 id；另一侧是所选节点的供应商面板。所选节点保存在 ?node= 中，刷新或分享链接时会
 * 打开同一台节点。
 */
export function NodeProvidersView() {
  const { t } = useI18n();
  const params = useSearchParams();
  const router = useRouter();
  const pathname = usePathname();
  const registry = useResource({ method: "GET", surface: "operator", path: "/operator/v1/nodes/states", parse: parseNodeStates });
  // Tenant nodes are managed by their tenant, so they are never offered here.
  // 商户节点由商户自己管理，这里不提供选择。
  const platformNodes = React.useMemo(
    () => (registry.data ?? []).filter((node) => tenantNodeOwner(node.nodeId) === null && nodePathSegment(node.nodeId)).sort((a, b) => (a.nodeId < b.nodeId ? -1 : a.nodeId > b.nodeId ? 1 : 0)),
    [registry.data],
  );
  // A ?node= preselection is checked like typed input, once, on first render.
  // ?node= 预选值与手动输入同样校验，仅在首次渲染时读取一次。
  const [initial] = React.useState(() => { const id = params.get(NODE_QUERY_PARAM); return id ? checkNodeId(id) : null; });
  const [filter, setFilter] = React.useState("");
  const [input, setInput] = React.useState("");
  const [nodeId, setNodeId] = React.useState<string | null>(initial?.nodeId ?? null);
  const [error, setError] = React.useState<MessageKey | null>(initial?.problem ?? null);
  const detail = React.useRef<HTMLDivElement>(null);

  const needle = filter.trim().toLowerCase();
  const shownNodes = needle ? platformNodes.filter((node) => node.nodeId.toLowerCase().includes(needle)) : platformNodes;
  const selected = platformNodes.find((node) => node.nodeId === nodeId);

  function choose(raw: string): boolean {
    const result = checkNodeId(raw);
    setError(result.problem ?? null);
    if (!result.nodeId) return false;
    setNodeId(result.nodeId);
    const next = new URLSearchParams(params.toString());
    next.set(NODE_QUERY_PARAM, result.nodeId);
    router.replace(`${pathname}?${next.toString()}`, { scroll: false });
    // On a narrow screen the panel sits below the list; bring it into view.
    // 窄屏上面板位于列表下方，选中后滚动到面板。
    if (window.matchMedia("(max-width: 1023px)").matches) requestAnimationFrame(() => detail.current?.scrollIntoView({ behavior: "smooth", block: "start" }));
    return true;
  }

  function lookup(event: React.FormEvent) {
    event.preventDefault();
    if (choose(input)) setInput("");
  }

  return <div className="grid min-w-0 grid-cols-1 gap-6">
    <div className="min-w-0">
      <h1 className="font-heading text-xl font-semibold tracking-tight"><Message id="operator.nodeProviders" /></h1>
      <p className="mt-2 max-w-3xl text-sm text-muted-foreground"><Message id="operator.nodeProvidersIntro" /></p>
    </div>

    <div className="grid min-w-0 grid-cols-1 items-start gap-6 lg:grid-cols-[18rem_minmax(0,1fr)] xl:grid-cols-[20rem_minmax(0,1fr)]">
      <aside className="grid min-w-0 gap-3 rounded-xl border bg-card p-3 lg:sticky lg:top-4" aria-label={t("operator.nodeProvidersNodes")}>
        <div className="flex items-center gap-2 px-1">
          <h2 className="text-sm font-semibold"><Message id="operator.nodeProvidersNodes" /></h2>
          {registry.data ? <Badge variant="secondary">{platformNodes.length}</Badge> : null}
          <Button type="button" variant="ghost" size="icon-sm" className="ml-auto" onClick={registry.reload} disabled={registry.loading} aria-label={t("common.refresh")} title={t("common.refresh")}>
            <RefreshCwIcon className={cn(registry.loading && "animate-spin")} />
          </Button>
        </div>

        {registry.error ? <ErrorState message={registry.error} onRetry={registry.reload} />
          : !registry.data ? <LoadingState rows={3} />
          : platformNodes.length === 0 ? <p className="rounded-lg border border-dashed px-3 py-4 text-center text-sm text-muted-foreground"><Message id="operator.nodeProvidersNoNodes" /></p>
          : <>
            {platformNodes.length > 5 ? <div className="relative">
              <SearchIcon aria-hidden className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
              <Input type="search" className="pl-8" value={filter} onChange={(e) => setFilter(e.target.value)} placeholder={t("operator.nodeProvidersFilter")} aria-label={t("operator.nodeProvidersFilter")} />
            </div> : null}
            {shownNodes.length === 0 ? <p className="px-1 py-2 text-sm text-muted-foreground"><Message id="operator.nodeProvidersNoMatch" /></p>
              : <ul className="-mx-1 grid max-h-72 gap-0.5 overflow-y-auto px-1 lg:max-h-[calc(100dvh-22rem)]">
                {shownNodes.map((node) => {
                  const active = node.nodeId === nodeId;
                  return <li key={node.nodeId}>
                    <button type="button" aria-current={active ? "true" : undefined} onClick={() => choose(node.nodeId)}
                      className={cn("grid w-full min-w-0 gap-1 rounded-lg px-2.5 py-2 text-left text-sm transition-colors outline-none focus-visible:ring-3 focus-visible:ring-ring/50",
                        active ? "bg-primary/10 text-foreground ring-1 ring-primary/30" : "hover:bg-muted")}>
                      <span className="flex min-w-0 items-center gap-2">
                        <ServerIcon aria-hidden className={cn("size-3.5 shrink-0", active ? "text-primary" : "text-muted-foreground")} />
                        <span className="min-w-0 truncate font-mono text-xs" title={node.nodeId}>{node.nodeId}</span>
                      </span>
                      <NodeFlags node={node} />
                    </button>
                  </li>;
                })}
              </ul>}
          </>}

        <form onSubmit={lookup} className="grid gap-2 border-t pt-3">
          <label className="px-1 text-xs text-muted-foreground" htmlFor="node-providers-id">
            <Message id={platformNodes.length > 0 ? "operator.nodeProvidersManual" : "operator.nodeProvidersNodeId"} />
          </label>
          <div className="flex min-w-0 gap-2">
            <Input id="node-providers-id" className="min-w-0 flex-1 font-mono" spellCheck={false} value={input} aria-invalid={error !== null || undefined}
              onChange={(e) => { setInput(e.target.value); if (error) setError(null); }} />
            <Button type="submit" variant="outline" disabled={input.trim() === ""}><Message id="operator.nodeProvidersLookup" /></Button>
          </div>
          <FormError message={error ? <Message id={error} /> : null} />
        </form>
      </aside>

      <div ref={detail} className="min-w-0 scroll-mt-4">
        {nodeId ? <section className="grid min-w-0 gap-4 rounded-xl border bg-card p-4" aria-labelledby="node-providers-selected">
          <header className="grid min-w-0 gap-2 border-b pb-3">
            <span className="text-xs text-muted-foreground"><Message id="operator.nodeProvidersManage" /></span>
            <div className="flex min-w-0 flex-wrap items-center gap-2">
              <h2 id="node-providers-selected" className="min-w-0 font-mono text-base font-semibold break-all">{nodeId}</h2>
              <NodeFlags node={selected} />
            </div>
          </header>
          <NodeProvidersPanel key={nodeId} surface="operator" nodeId={nodeId} canManage />
        </section> : <EmptyState title={t("operator.nodeProvidersPick")} description={<Message id="operator.nodeProvidersSelectHint" />} />}
      </div>
    </div>
  </div>;
}
