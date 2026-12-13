"use client";

import * as React from "react";
import { ChevronDownIcon, PlusIcon } from "lucide-react";
import { toast } from "sonner";
import { cn } from "cn";

import { ErrorMessage } from "@/components/i18n/error-message";
import { Message } from "@/components/i18n/message";
import { useI18n } from "@/components/i18n/provider";
import { CliQuota } from "@/components/console/cli-quota";
import { EmptyState, ErrorState, FormError, LoadingState } from "@/components/console/states";
import { useConsoleRequest } from "@/components/console/use-console-request";
import { useResource } from "@/components/console/use-resource";
import { AgentMaintenanceDialog } from "@/components/console/agent-maintenance-dialog";
import { AgentInstallPanel } from "@/components/console/agent-install-panel";
import { Fact, LoadMeters, STATUS_TONES } from "@/components/console/node-load";
import { NodeProvidersPanel } from "@/components/console/node-providers-panel";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import type { EnrollmentBundle } from "@/lib/console/agent-enrollment";
import type { NodeCliUsage } from "@/lib/console/fleet";
import { parseTenantInstall } from "@/lib/console/agent-install";
import { parseNoContent } from "@/lib/console/contract";
import { ApiError } from "@/lib/console/errors";
import { formatDateTime } from "@/lib/console/format";
import { canPurchaseCredits } from "@/lib/console/permissions";
import {
  activeNodeCount,
  matchesNodeFilter,
  parseTenantNodeBundle,
  parseTenantNodeList,
  type TenantNode,
  type TenantNodeFilter,
  type TenantNodeRuntime,
  type TenantNodeStatus,
} from "@/lib/console/tenant-nodes";
import { formatBytes, formatNumber } from "@/lib/i18n/format";
import type { MessageKey } from "@/lib/i18n/messages";

const STATUS_LOOK: Record<TenantNodeStatus, { label: MessageKey; dot: string; badge: string }> = {
  online: { label: "tenant.nodeStatusOnline", dot: STATUS_TONES.online.dot, badge: STATUS_TONES.online.badge },
  offline: { label: "tenant.nodeStatusOffline", dot: STATUS_TONES.offline.dot, badge: STATUS_TONES.offline.badge },
  unknown: { label: "tenant.nodeStatusUnknown", dot: STATUS_TONES.attention.dot, badge: STATUS_TONES.attention.badge },
  revoked: { label: "tenant.nodeStatusRevoked", dot: STATUS_TONES.offline.dot, badge: STATUS_TONES.offline.badge },
};

const FILTERS: readonly { value: TenantNodeFilter; label: MessageKey }[] = [
  { value: "all", label: "tenant.nodeFilterAll" },
  { value: "online", label: "tenant.nodeFilterOnline" },
  { value: "offline", label: "tenant.nodeFilterOffline" },
];

/**
 * NodesView lists the tenant's own nodes and issues enrollment bundles. A
 * bundle holds a one-time credential, so it lives only in this component's
 * memory and is never retried: a second request would mint a second token.
 *
 * NodesView 列出商户的自有节点并签发接入包。接入包含一次性凭据，因此只保存在本组件的
 * 内存中，且从不重试：第二次请求会铸出第二枚令牌。
 */
export function NodesView({ role }: { role: string }) {
  const { t, locale } = useI18n();
  const run = useConsoleRequest();
  const nodes = useResource({ method: "GET", path: "/admin/v1/nodes", parse: parseTenantNodeList });
  const canManage = canPurchaseCredits(role);
  const [ttl, setTTL] = React.useState("60");
  const [pending, setPending] = React.useState(false);
  const inFlight = React.useRef(false);
  const [error, setError] = React.useState<unknown>(null);
  const [bundle, setBundle] = React.useState<EnrollmentBundle | null>(null);
  const [filter, setFilter] = React.useState<TenantNodeFilter>("all");
  // null until the first list arrives; then open only when there is no node yet.
  // 首次列表到达前为 null；之后仅在还没有节点时默认展开。
  const [addOpen, setAddOpen] = React.useState<boolean | null>(null);

  async function generate(event: React.FormEvent) {
    event.preventDefault();
    if (inFlight.current) return;
    inFlight.current = true;
    setPending(true); setError(null); setBundle(null);
    try {
      setBundle(await run({ method: "POST", path: "/admin/v1/nodes", body: { ttl_minutes: Number(ttl) }, parse: parseTenantNodeBundle }));
      nodes.reload();
    } catch (failure) { setError(failure); }
    finally { inFlight.current = false; setPending(false); }
  }

  // Keep the last loaded list while a reload is in flight or has failed. The install
  // panel and the ZIP section hold a one-time credential in their own memory; letting
  // a reload swap them for the loading state would unmount them and lose it.
  // 重载进行中或失败时保留上一次读到的列表。安装面板与 ZIP 区在自身内存里保存一次性凭据；
  // 让重载把它们换成加载态会卸载组件并丢掉凭据。
  const [lastData, setLastData] = React.useState(nodes.data);
  if (nodes.data !== null && nodes.data !== lastData) setLastData(nodes.data);

  const data = nodes.data ?? lastData;
  // Deleted (revoked) nodes are not shown. / 已删除（吊销）的节点不显示。
  const visibleNodes = data ? data.items.filter((node) => node.revokedAt === null && node.status !== "revoked") : [];
  if (data && addOpen === null) setAddOpen(visibleNodes.length === 0);

  if (nodes.errorKind === "not_found") {
    return <EmptyState title={t("tenant.nodesDisabled")} description={t("tenant.nodesDisabledDescription")} />;
  }
  const full = data !== null && data !== undefined && activeNodeCount(data) >= data.maxPerTenant;
  const counts: Record<TenantNodeFilter, number> = {
    all: visibleNodes.length,
    online: visibleNodes.filter((node) => matchesNodeFilter(node, "online")).length,
    offline: visibleNodes.filter((node) => matchesNodeFilter(node, "offline")).length,
  };

  return <div className="grid grid-cols-1 gap-6">
    <div>
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h1 className="font-heading text-xl font-semibold tracking-tight"><Message id="tenant.myNodes" /></h1>
        {canManage ? <AgentMaintenanceDialog /> : null}
      </div>
      <p className="mt-2 text-sm text-muted-foreground"><Message id="tenant.myNodesIntro" /></p>
    </div>
    {!data ? (nodes.error ? <ErrorState message={nodes.error} onRetry={nodes.reload} /> : <LoadingState rows={3} />) : <>
      {canManage ? (
        // <details> hides its body without unmounting it, so a collapsed panel keeps its one-time credential.
        // <details> 折叠时只隐藏不卸载，收起面板不会丢掉其中的一次性凭据。
        <details className="group/add rounded-xl border bg-card" open={addOpen === true} onToggle={(event) => setAddOpen(event.currentTarget.open)}>
          <summary className="flex cursor-pointer list-none flex-wrap items-center gap-x-3 gap-y-1 px-4 py-3 [&::-webkit-details-marker]:hidden">
            <PlusIcon aria-hidden className="size-4 text-muted-foreground" />
            <span className="font-semibold"><Message id="tenant.addNode" /></span>
            <span className="text-xs text-muted-foreground"><Message id="tenant.nodeLimits" values={{ active: activeNodeCount(data), max: data.maxPerTenant, daily: data.maxCreatesPerDay }} /></span>
            <ChevronDownIcon aria-hidden className="ml-auto size-4 text-muted-foreground transition-transform group-open/add:rotate-180" />
          </summary>
          <div className="grid gap-4 border-t p-4">
            <AgentInstallPanel path="/admin/v1/nodes/install-codes" parse={parseTenantInstall} extraBody={full ? null : {}} onIssued={nodes.reload} />
            {full ? <p className="text-sm text-muted-foreground"><Message id="tenant.nodeLimitReached" /></p> : null}
            <details className="rounded-lg border p-4">
              <summary className="cursor-pointer text-sm font-semibold"><Message id="install.advanced" /></summary>
              <form onSubmit={generate} className="mt-4 grid gap-4" aria-labelledby="node-bundle-title">
                <h2 id="node-bundle-title" className="font-semibold"><Message id="tenant.addNode" /></h2>
                <label className="grid gap-2 text-sm" htmlFor="node-ttl"><Message id="operator.enrollmentTTL" /><select id="node-ttl" className="h-9 w-fit rounded-md border bg-background px-3" value={ttl} onChange={(e) => setTTL(e.target.value)} disabled={pending}><option value="15">{t("operator.enrollment15Minutes")}</option><option value="60">{t("operator.enrollment1Hour")}</option><option value="1440">{t("operator.enrollment24Hours")}</option></select></label>
                <Button type="submit" disabled={pending || full} aria-busy={pending} className="w-fit"><Message id={pending ? "operator.enrollmentGenerating" : "operator.enrollmentGenerate"} /></Button>
                {error ? <><FormError message={error instanceof ApiError && error.kind === "conflict" ? <Message id="tenant.nodeLimitReached" /> : <ErrorMessage error={error} />} /><p className="text-sm text-muted-foreground"><Message id="operator.enrollmentUncertain" /></p></> : null}
              </form>
              {bundle ? <section className="mt-4 grid gap-3 rounded-xl border bg-card p-4" aria-live="polite">
                <p className="font-semibold"><Message id="operator.enrollmentReady" /></p>
                <code className="break-all text-sm">{bundle.nodeId}</code>
                <p className="text-sm"><Message id="operator.enrollmentExpires" values={{ value: formatDateTime(bundle.expiresAt, undefined, locale) }} /></p>
                <Button className="w-fit" onClick={() => downloadFile(new Blob([bundle.bytes], { type: "application/zip" }), bundle.filename)}><Message id="operator.enrollmentDownloadBundle" /></Button>
                <p className="text-sm text-muted-foreground"><Message id="operator.enrollmentPrivate" /></p>
                <p className="text-sm text-muted-foreground"><Message id="tenant.nodeInstallHint" /></p>
              </section> : null}
            </details>
          </div>
        </details>
      ) : <p className="text-sm text-muted-foreground"><Message id="tenant.nodesReadOnly" /></p>}
      {nodes.error ? <ErrorState message={nodes.error} onRetry={nodes.reload} /> : visibleNodes.length === 0 ? <EmptyState title={t("tenant.noNodes")} description={t("tenant.noNodesDescription")} /> : (
        <Tabs value={filter} onValueChange={(value) => setFilter(value as TenantNodeFilter)} className="gap-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <TabsList aria-label={t("tenant.nodeFilterLabel")}>
              {FILTERS.map((item) => (
                <TabsTrigger key={item.value} value={item.value} className="px-3">
                  <Message id={item.label} />
                  <span className="text-xs tabular-nums text-muted-foreground">{formatNumber(counts[item.value], locale)}</span>
                </TabsTrigger>
              ))}
            </TabsList>
            <span className="text-xs text-muted-foreground tabular-nums"><Message id="tenant.nodeQuota" values={{ active: activeNodeCount(data), max: data.maxPerTenant }} /></span>
          </div>
          {FILTERS.map((item) => {
            const shown = visibleNodes.filter((node) => matchesNodeFilter(node, item.value));
            return <TabsContent key={item.value} value={item.value}>
              {shown.length === 0 ? <EmptyState title={t("tenant.nodeFilterEmpty")} /> : <ul className="grid gap-3">
                {shown.map((node) => <li key={node.nodeId}><NodeCard node={node} canManage={canManage} onDeleted={nodes.reload} /></li>)}
              </ul>}
            </TabsContent>;
          })}
        </Tabs>
      )}
    </>}
  </div>;
}

/** hasObservation reports whether some replica described the node. / hasObservation 报告是否有副本描述过该节点。 */
function hasObservation(node: TenantNode): boolean {
  return node.status === "online" || node.resources !== null || node.load !== null || node.runtimes.length > 0 || node.cliUsage.length > 0;
}

/** NodeCard shows one node and, for owner and admin, its delete action. / NodeCard 展示一台节点，并为 owner 与 admin 提供删除操作。 */
function NodeCard({ node, canManage, onDeleted }: { node: TenantNode; canManage: boolean; onDeleted: () => void }) {
  const { t, locale } = useI18n();
  const run = useConsoleRequest();
  const [pending, setPending] = React.useState(false);
  const [error, setError] = React.useState<unknown>(null);

  async function remove() {
    if (!window.confirm(t("tenant.deleteNodeConfirm"))) return;
    setPending(true); setError(null);
    try {
      await run({ method: "DELETE", path: `/admin/v1/nodes/${encodeURIComponent(node.nodeId)}`, parse: parseNoContent });
      toast.success(<Message id="tenant.nodeDeleted" />);
    } catch (failure) {
      // 404 means it is already deleted or not this tenant's; re-read either way.
      // 404 表示它已被删除或不属于本商户；无论哪种都重新读取。
      if (!(failure instanceof ApiError && failure.kind === "not_found")) {
        setError(failure);
        setPending(false);
        return;
      }
    }
    setPending(false);
    onDeleted();
  }

  const look = STATUS_LOOK[node.status];
  const pressure = node.status === "online" && node.load?.pressure ? node.load : null;
  const meta = [
    node.agentVersion ? t("tenant.nodeAgentVersion", { version: node.agentVersion }) : null,
    node.lastHeartbeat ? t("tenant.nodeLastHeartbeat", { time: formatDateTime(node.lastHeartbeat, undefined, locale) }) : null,
    t("tenant.nodeCreatedAt", { time: formatDateTime(node.createdAt, undefined, locale) }),
  ].filter((part): part is string => part !== null);

  return <Card className="gap-0 py-0">
    <div className="flex flex-wrap items-start justify-between gap-x-6 gap-y-3 p-4">
      <div className="grid min-w-0 flex-1 basis-72 gap-1.5">
        <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1.5">
          <h2 className="mr-1 min-w-0 font-mono text-sm font-semibold break-all">{node.nodeId}</h2>
          <Badge variant="outline" className={look.badge}>
            <span aria-hidden className={cn("size-1.5 rounded-full", look.dot)} />
            <Message id={look.label} />
          </Badge>
          {node.maintenance ? <Badge variant="outline" className={STATUS_TONES.maintenance.badge}><Message id="tenant.inMaintenance" /></Badge> : null}
          {node.draining ? <Badge variant="secondary"><Message id="tenant.exiting" /></Badge> : null}
          {pressure ? (
            <Badge variant="destructive">
              {[t("tenant.underPressure"), ...pressure.pressureReasons.map((reason) => (reason === "cpu" ? t("tenant.pressureReasonCpu") : t("tenant.pressureReasonMemory")))].join(" · ")}
            </Badge>
          ) : null}
        </div>
        <p className="flex flex-wrap gap-x-3 gap-y-0.5 text-xs text-muted-foreground">
          {meta.map((part) => <span key={part} className="break-all">{part}</span>)}
        </p>
      </div>
      {canManage ? <Button variant="outline" size="sm" className="text-destructive hover:text-destructive" disabled={pending} onClick={remove}><Message id="tenant.deleteNode" /></Button> : null}
    </div>

    {hasObservation(node) ? <ObservedBody node={node} /> : (
      <div className="grid gap-1 border-t px-4 py-3 text-sm text-muted-foreground">
        <p><Message id={node.status === "unknown" ? "tenant.nodeUnknownHint" : "tenant.nodeOfflineHint"} /></p>
        {node.lastHeartbeat === null && node.status === "offline" ? <p><Message id="tenant.nodeEnrollBy" values={{ time: formatDateTime(node.enrollBy, undefined, locale) }} /></p> : null}
      </div>
    )}

    <details className="group/providers border-t">
      <summary className="flex cursor-pointer list-none items-center gap-2 px-4 py-2.5 text-sm font-medium [&::-webkit-details-marker]:hidden">
        <Message id="tenant.providers" />
        <ChevronDownIcon aria-hidden className="ml-auto size-4 text-muted-foreground transition-transform group-open/providers:rotate-180" />
      </summary>
      <div className="px-4 pb-4"><NodeProvidersPanel surface="admin" nodeId={node.nodeId} canManage={canManage} /></div>
    </details>
    {error ? <div className="border-t px-4 py-3"><FormError message={<ErrorMessage error={error} />} /></div> : null}
  </Card>;
}

/** ObservedBody lays the machine's hardware and load beside what runs on it.
 * ObservedBody 把机器的硬件与负载和其上运行的服务并排呈现。 */
function ObservedBody({ node }: { node: TenantNode }) {
  const { t, locale } = useI18n();
  const r = node.resources;
  const online = node.status === "online";
  return (
    <div className="grid gap-5 border-t p-4 lg:grid-cols-[minmax(0,5fr)_minmax(0,7fr)] lg:gap-8">
      <div className="grid content-start gap-4">
        <dl className="grid grid-cols-2 gap-x-4 gap-y-3">
          <Fact label={t("tenant.pressureReasonCpu")} value={r && r.cpuCores > 0 ? t("tenant.nodeCpuCores", { count: r.cpuCores }) : t("tenant.notReported")} />
          <Fact label={t("tenant.pressureReasonMemory")} value={r && r.memoryBytes > 0 ? formatBytes(r.memoryBytes, locale) : t("tenant.notReported")} />
          <Fact label="GPU" value={!r ? t("tenant.notReported") : r.gpuCount > 0 ? (r.gpuMemoryBytes > 0 ? t("tenant.nodeGpuValue", { count: r.gpuCount, memory: formatBytes(r.gpuMemoryBytes, locale) }) : String(r.gpuCount)) : t("tenant.none")} />
          <Fact label={t("tenant.nodeSystem")} value={r && (r.os || r.arch) ? [r.os, r.arch].filter(Boolean).join("/") : t("tenant.notReported")} />
          <Fact label={t("tenant.inFlightRequests")} value={formatNumber(node.inflightRequests, locale)} />
        </dl>
        {node.load !== null || online ? <LoadMeters load={node.load} live={online} /> : null}
      </div>
      <div className="grid content-start gap-4">
        <div className="grid gap-1.5">
          <p className="text-xs text-muted-foreground">
            <Message id="tenant.runtimes" />
            {node.runtimes.length > 0 ? <span className="tabular-nums"> · {node.runtimes.length}</span> : null}
          </p>
          {node.runtimes.length === 0 ? (
            <p className="text-sm text-muted-foreground"><Message id="tenant.thisNodeHasNotReportedAnyRuntimeInventory" /></p>
          ) : (
            <ul className="divide-y rounded-lg border">
              {node.runtimes.map((runtime) => <RuntimeRow key={runtime.id} runtime={runtime} />)}
            </ul>
          )}
        </div>
        {node.cliUsage.length > 0 ? (
          <div className="grid gap-1.5">
            <p className="text-xs text-muted-foreground" title={t("tenant.cliQuotaNote")}><Message id="tenant.cliQuota" /></p>
            <div className="grid gap-2 sm:grid-cols-2">
              {node.cliUsage.map((account) => (
                <div key={`${account.kind}/${account.runtimeId}`} className="grid gap-1.5 rounded-lg border px-3 py-2">
                  <code className="font-mono text-xs font-medium">{account.runtimeId || account.kind}</code>
                  <QuotaNow key={node.lastHeartbeat ?? ""} usage={account} />
                </div>
              ))}
            </div>
          </div>
        ) : null}
      </div>
    </div>
  );
}

/** QuotaNow pins "now" when mounted; the caller re-keys it on every new heartbeat.
 * QuotaNow 在挂载时固定「当前时刻」；调用方在每次新心跳时以新 key 重新挂载它。 */
function QuotaNow({ usage }: { usage: NodeCliUsage }) {
  const [now] = React.useState(() => Date.now());
  return <CliQuota usage={usage} now={now} />;
}

const MODELS_SHOWN = 12;

function RuntimeRow({ runtime }: { runtime: TenantNodeRuntime }) {
  const { t, locale } = useI18n();
  const tone = runtime.state === "healthy" ? "healthy" : runtime.state === "degraded" ? "degraded" : "failing";
  const hidden = runtime.models.length - MODELS_SHOWN;
  return (
    <li className="grid gap-1.5 px-3 py-2.5">
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
        <span aria-hidden className={cn("size-1.5 shrink-0 rounded-full", { healthy: STATUS_TONES.online.dot, degraded: STATUS_TONES.attention.dot, failing: STATUS_TONES.critical.dot }[tone])} />
        <code className="min-w-0 font-mono text-xs font-medium break-all">{runtime.id}</code>
        <Badge variant="outline" className="font-normal">{runtime.kind || t("tenant.unknownType")}</Badge>
        {runtime.version ? <span className="text-xs text-muted-foreground">{runtime.version}</span> : null}
        <span className={cn("text-xs", { healthy: "text-muted-foreground", degraded: "font-medium text-amber-700 dark:text-amber-400", failing: "font-medium text-destructive" }[tone])}>{runtime.state}</span>
        <span className="ml-auto text-xs text-muted-foreground tabular-nums">
          {runtime.latencyMillis === null ? t("tenant.noHealthCheckCompletedYet") : `${runtime.latencyMillis} ms · ${formatDateTime(runtime.checkedAt, undefined, locale)}`}
        </span>
      </div>
      {runtime.errorSummary ? <p className="text-xs break-all text-destructive">{runtime.errorSummary}</p> : null}
      {runtime.models.length === 0 ? (
        <p className="text-xs text-muted-foreground"><Message id="tenant.models_298940" values={{ value: t("tenant.notFound") }} /></p>
      ) : (
        <div className="flex flex-wrap gap-1">
          {runtime.models.slice(0, MODELS_SHOWN).map((model) => (
            <Badge key={model} variant="secondary" className="h-auto max-w-full font-mono font-normal break-all whitespace-normal">{model}</Badge>
          ))}
          {hidden > 0 ? <Badge variant="outline" className="font-normal text-muted-foreground" title={runtime.models.slice(MODELS_SHOWN).join("、")}>+{hidden}</Badge> : null}
        </div>
      )}
    </li>
  );
}

function downloadFile(blob: Blob, filename: string) {
  const url = URL.createObjectURL(blob);
  const anchor = document.createElement("a");
  anchor.href = url; anchor.download = filename;
  document.body.appendChild(anchor);
  anchor.click(); anchor.remove();
  // Release after the browser has begun consuming the download. / 浏览器开始读取下载后释放。
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}
