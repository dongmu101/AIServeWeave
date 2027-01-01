"use client";

import * as React from "react";
import { PencilIcon, PlusIcon, RefreshCwIcon, Trash2Icon } from "lucide-react";
import { cn } from "cn";
import { toast } from "sonner";

import { ErrorMessage } from "@/components/i18n/error-message";
import { Message } from "@/components/i18n/message";
import { useI18n } from "@/components/i18n/provider";
import { ConfirmDialog } from "@/components/console/confirm-dialog";
import { EmptyState, ErrorState, FormError, LoadingState } from "@/components/console/states";
import { SubmitButton } from "@/components/console/submit-button";
import { useConsoleRequest } from "@/components/console/use-console-request";
import { useResource } from "@/components/console/use-resource";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { ApiError } from "@/lib/console/errors";
import { formatDateTime } from "@/lib/console/format";
import {
  HOSTED_KINDS,
  LOCAL_CLI_KINDS,
  LOCAL_SERVER_KINDS,
  MAX_NODE_PROVIDERS,
  QWEN_REGIONS,
  REMOTE_ID_PREFIX,
  checkProviderDraft,
  isRemoteId,
  kindClass,
  takesAccountDir,
  deleteNodeProviderRequest,
  nodeProvidersRequest,
  putNodeProviderRequest,
  qwenRegion,
  type KindClass,
  type NodeProvider,
  type NodeProviders,
  type NodeSurface,
  type ProviderDraft,
  type ProviderOutcome,
  type ProviderProblem,
  type ProviderState,
  type QwenRegion,
} from "@/lib/console/node-providers";
import type { Locale } from "@/lib/i18n/locale";
import type { MessageKey } from "@/lib/i18n/messages";

const STATE_LABEL: Record<ProviderState, MessageKey> = {
  "": "tenant.providerStatePending",
  active: "tenant.providerStateActive",
  conflict: "tenant.providerStateConflict",
  failed: "tenant.providerStateFailed",
  unknown: "tenant.providerStateUnknown",
};

/** STATE_DOT colours the dot in front of a runtime's state. / STATE_DOT 决定运行时状态前圆点的颜色。 */
const STATE_DOT: Record<ProviderState, string> = {
  "": "bg-amber-500",
  active: "bg-emerald-500",
  conflict: "bg-destructive",
  failed: "bg-destructive",
  unknown: "bg-muted-foreground",
};

const OUTCOME_LABEL: Record<ProviderOutcome, MessageKey> = {
  none: "tenant.providerOutcomeNone",
  applied: "tenant.providerOutcomeApplied",
  disabled: "tenant.providerOutcomeDisabled",
  open_failed: "tenant.providerOutcomeOpenFailed",
  invalid: "tenant.providerOutcomeInvalid",
  stale: "tenant.providerOutcomeStale",
  store_failed: "tenant.providerOutcomeStoreFailed",
};

/** OUTCOME_FAILED marks the reports that need someone to act. / OUTCOME_FAILED 标出需要人处理的回报。 */
const OUTCOME_FAILED: ReadonlySet<ProviderOutcome> = new Set(["disabled", "open_failed", "invalid", "store_failed"]);

const PROBLEM_LABEL: Record<ProviderProblem, MessageKey> = {
  id: "tenant.providerProblemId",
  kind: "tenant.providerProblemKind",
  base_url: "tenant.providerProblemBaseUrl",
  key: "tenant.providerProblemKey",
  key_required: "tenant.providerProblemKeyRequired",
  models: "tenant.providerProblemModels",
  account_dir: "tenant.providerProblemAccountDir",
};

/** ProblemField is the form field a problem belongs to. / ProblemField 是某个问题所属的表单字段。 */
type ProblemField = "id" | "kind" | "base" | "key" | "models" | "dir";
const PROBLEM_FIELD: Record<ProviderProblem, ProblemField> = {
  id: "id", kind: "kind", base_url: "base", key: "key", key_required: "key", models: "models", account_dir: "dir",
};

const CLASS_LABEL: Record<KindClass, MessageKey> = {
  cli: "tenant.providerKindGroupCli",
  server: "tenant.providerKindGroupServer",
  hosted: "tenant.providerKindGroupHosted",
};

/** KIND_GROUPS orders the kind picker. / KIND_GROUPS 决定种类下拉框的分组与顺序。 */
const KIND_GROUPS: { label: MessageKey; kinds: readonly string[] }[] = [
  { label: CLASS_LABEL.cli, kinds: LOCAL_CLI_KINDS },
  { label: CLASS_LABEL.server, kinds: LOCAL_SERVER_KINDS },
  { label: CLASS_LABEL.hosted, kinds: HOSTED_KINDS },
];

const SELECT_CLASS = "h-8 w-full min-w-0 rounded-lg border border-input bg-background px-2.5 text-sm outline-none focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50 disabled:opacity-50";

const QWEN_REGION_LABEL: Record<QwenRegion, MessageKey> = {
  beijing: "tenant.providerQwenBeijing",
  singapore: "tenant.providerQwenSingapore",
  us: "tenant.providerQwenUs",
  hongkong: "tenant.providerQwenHongKong",
  workspace: "tenant.providerQwenWorkspace",
};

const APIMART_BASE_URL = "https://api.apimart.ai";
const APIMART_MODEL = "gemini-nano-banana-3";
/** MODEL_PREVIEW caps the model chips a card shows. / MODEL_PREVIEW 限制卡片上显示的模型标签数。 */
const MODEL_PREVIEW = 8;

/**
 * suggestId proposes remote-<kind>, numbered past the ids already taken, so a
 * new runtime starts with a valid, unique id the operator can still change.
 *
 * suggestId 给出 remote-<kind>，并跳过已占用的 id 编号，让新运行时一开始就有一个合法且
 * 不重复、仍可修改的 id。
 */
function suggestId(kind: string, taken: readonly string[]): string {
  const base = `${REMOTE_ID_PREFIX}${kind}`;
  if (!taken.includes(base)) return base;
  for (let n = 2; ; n++) if (!taken.includes(`${base}-${n}`)) return `${base}-${n}`;
}

/** kindPatch is what switching to kind resets: the key always, a Model Studio region on leaving qwen, the APIMart presets in and out. / kindPatch 是切换到某个种类时要重置的字段：Key 总会清空，离开 qwen 时清除百炼地域，APIMart 的预设随之填入或清除。 */
function kindPatch(draft: ProviderDraft, kind: string): Partial<ProviderDraft> {
  const apimart = kind === "apimart";
  return {
    kind, apiKey: "",
    ...(draft.kind === "qwen" && kind !== "qwen" ? { baseUrl: "" } : {}),
    ...(apimart || draft.kind === "apimart" ? { baseUrl: apimart ? APIMART_BASE_URL : "", models: apimart ? APIMART_MODEL : "" } : {}),
  };
}

/** Editing is the open form: the draft, the row it edits, and whether the id still follows the kind. / Editing 是打开中的表单：草稿、它编辑的行，以及 id 是否仍跟随种类。 */
interface Editing { draft: ProviderDraft; saved: NodeProvider | null; autoId: boolean }

/**
 * NodeProvidersPanel lists and edits the runtimes provisioned on one node —
 * hosted providers, local CLIs and local inference servers — for the tenant
 * routes or the operator routes. They run beside the runtimes the node's own
 * agent.yaml declares. Adding and editing happen in a dialog and deleting
 * asks for confirmation naming the runtime. The key field is write-only and
 * cleared after every attempt; writes are sent once and never retried, like
 * every other write in the Console.
 *
 * NodeProvidersPanel 列出并编辑下发到一台节点的运行时（托管供应商、本机 CLI 与本地推理
 * 服务），可用于商户路由或运维路由。它们与节点自己 agent.yaml 声明的运行时同时生效。新增
 * 与编辑在对话框中进行，删除前会点名确认。Key 字段只写不读，每次尝试后清空；写操作与
 * Console 其他写操作一样只发送一次、从不重试。
 */
export function NodeProvidersPanel({ surface, nodeId, canManage }: { surface: NodeSurface; nodeId: string; canManage: boolean }) {
  const { t, locale } = useI18n();
  const run = useConsoleRequest();
  const providers = useResource(nodeProvidersRequest(surface, nodeId));
  const [editing, setEditing] = React.useState<Editing | null>(null);
  const [removing, setRemoving] = React.useState<NodeProvider | null>(null);
  const [pending, setPending] = React.useState(false);
  const inFlight = React.useRef(false);
  const [error, setError] = React.useState<React.ReactNode>(null);

  // A reload clears the resource's data; the last answer stays on screen
  // until the next one arrives, so refreshing does not flash a skeleton.
  // 重新读取会清空资源数据；上一次的结果留在屏幕上直到新结果到达，刷新时不会闪成骨架屏。
  const [shown, setShown] = React.useState<NodeProviders | null>(null);
  if (providers.data && providers.data !== shown) setShown(providers.data);

  const taken = React.useMemo(() => (shown?.items ?? []).map((p) => p.id), [shown]);

  function edit(provider: NodeProvider | null) {
    setError(null);
    if (provider) {
      setEditing({ saved: provider, autoId: false, draft: { id: provider.id, kind: provider.kind, baseUrl: provider.baseUrl, apiKey: "", models: provider.models.join(", "), accountDir: provider.accountDir } });
      return;
    }
    const kind = "openai";
    setEditing({ saved: null, autoId: true, draft: { id: suggestId(kind, taken), kind, baseUrl: "", apiKey: "", models: "", accountDir: "" } });
  }

  function close() {
    if (inFlight.current) return;
    setEditing(null);
    setError(null);
  }

  async function save(event: React.FormEvent) {
    event.preventDefault();
    if (!editing || inFlight.current) return;
    const problem = checkProviderDraft(editing.draft, editing.saved);
    if (problem) { setError(problem); return; }
    inFlight.current = true;
    setPending(true); setError(null);
    try {
      const result = await run(putNodeProviderRequest(surface, nodeId, editing.draft));
      toast.success(<Message id={result.delivered ? "tenant.providerDelivered" : "tenant.providerQueued"} />);
      setEditing(null);
      providers.reload();
    } catch (failure) {
      setError(failure instanceof ApiError && failure.kind === "conflict" ? <Message id="tenant.providerLimit" /> : <ErrorMessage error={failure} />);
      // The key never outlives an attempt. / Key 不会在一次尝试之后保留。
      setEditing((current) => (current ? { ...current, draft: { ...current.draft, apiKey: "" } } : current));
    } finally {
      inFlight.current = false; setPending(false);
    }
  }

  async function remove(provider: NodeProvider) {
    try {
      const result = await run(deleteNodeProviderRequest(surface, nodeId, provider.id));
      toast.success(<Message id={result.delivered ? "tenant.providerDelivered" : "tenant.providerQueued"} />);
    } catch (failure) {
      // Already gone is what the operator asked for. / 已经不存在正是运维想要的结果。
      if (!(failure instanceof ApiError && failure.kind === "not_found")) throw failure;
    }
    providers.reload();
  }

  if (providers.errorKind === "not_found") {
    return <p className="rounded-lg border border-dashed px-4 py-6 text-center text-sm text-muted-foreground"><Message id="tenant.providersDisabled" /></p>;
  }
  if (providers.error) return <ErrorState message={providers.error} onRetry={providers.reload} />;
  const data = shown;
  if (!data) return <LoadingState rows={2} />;
  const full = data.items.length >= MAX_NODE_PROVIDERS;
  const refreshing = providers.loading;

  return <section className="@container grid gap-4" aria-label={t("tenant.providers")} aria-busy={refreshing}>
    <div className="flex flex-wrap items-center gap-2">
      <Badge variant="outline" className="gap-1.5">
        <span aria-hidden className={cn("size-1.5 rounded-full", data.connected ? "bg-emerald-500" : "bg-muted-foreground")} />
        <Message id={data.connected ? "tenant.nodeOnline" : "tenant.nodeOffline"} />
      </Badge>
      <Badge variant={full ? "destructive" : "secondary"}>
        <Message id="tenant.providerCount" values={{ count: data.items.length, max: MAX_NODE_PROVIDERS }} />
      </Badge>
      <div className="ml-auto flex items-center gap-2">
        <Button type="button" variant="ghost" size="icon-sm" onClick={providers.reload} disabled={refreshing} aria-label={t("common.refresh")} title={t("common.refresh")}>
          <RefreshCwIcon className={cn(refreshing && "animate-spin")} />
        </Button>
        {canManage ? <Button type="button" size="sm" disabled={pending || full} onClick={() => edit(null)}>
          <PlusIcon /><Message id="tenant.providerNew" />
        </Button> : null}
      </div>
    </div>

    {!data.connected ? <p className="text-sm text-muted-foreground"><Message id="tenant.providerOffline" /></p> : data.report ? <p className={cn("text-sm", OUTCOME_FAILED.has(data.report.outcome) ? "text-destructive" : "text-muted-foreground")}>
      <Message id="tenant.providerOutcome" values={{ outcome: t(OUTCOME_LABEL[data.report.outcome]), applied: data.report.appliedVersion, version: data.version }} />
    </p> : null}
    {full && canManage ? <p className="text-sm text-muted-foreground"><Message id="tenant.providerLimit" /></p> : null}

    {data.items.length === 0 ? <EmptyState
      title={t("tenant.providersEmpty")}
      description={<Message id="tenant.providersIntro" />}
      action={canManage ? <Button type="button" size="sm" variant="outline" className="mt-2" disabled={pending} onClick={() => edit(null)}><PlusIcon /><Message id="tenant.providerNew" /></Button> : null}
    /> : <>
      <ul className="grid gap-3 @3xl:grid-cols-2">
        {data.items.map((p) => <ProviderCard key={p.id} provider={p} locale={locale} canManage={canManage} disabled={pending}
          onEdit={() => edit(p)} onDelete={() => setRemoving(p)} />)}
      </ul>
      <p className="text-xs text-muted-foreground"><Message id="tenant.providersIntro" /></p>
    </>}

    {canManage ? <Dialog open={editing !== null} onOpenChange={(open) => { if (!open) close(); }}>
      <DialogContent className="sm:max-w-xl">
        {editing ? <ProviderForm surface={surface} nodeId={nodeId} editing={editing} pending={pending} error={error}
          onChange={(patch, touchedId) => { setEditing((current) => current ? { ...current, autoId: current.autoId && !touchedId, draft: { ...current.draft, ...patch } } : current); if (typeof error === "string") setError(null); }}
          onKind={(kind) => { setEditing((current) => current ? { ...current, draft: { ...current.draft, ...kindPatch(current.draft, kind), ...(current.autoId ? { id: suggestId(kind, taken) } : {}) } } : current); if (typeof error === "string") setError(null); }}
          onSubmit={save} onCancel={close} /> : null}
      </DialogContent>
    </Dialog> : null}

    {canManage ? <ConfirmDialog
      open={removing !== null}
      onOpenChange={(open) => { if (!open) setRemoving(null); }}
      title={<Message id="tenant.providerDeleteTitle" />}
      description={<Message id="tenant.providerDeleteConfirm" />}
      confirmLabel={<Message id="tenant.providerDelete" />}
      destructive
      onConfirm={() => (removing ? remove(removing) : Promise.resolve())}
    >
      {removing ? <div className="grid gap-1 rounded-lg border bg-muted/40 px-3 py-2 text-sm">
        <code className="font-mono break-all">{removing.id}</code>
        <span className="text-xs text-muted-foreground">{removing.kind}</span>
      </div> : null}
    </ConfirmDialog> : null}
  </section>;
}

/** ProviderCard shows one provisioned runtime. / ProviderCard 展示一个已下发的运行时。 */
function ProviderCard({ provider: p, locale, canManage, disabled, onEdit, onDelete }: {
  provider: NodeProvider; locale: Locale; canManage: boolean; disabled: boolean; onEdit: () => void; onDelete: () => void;
}) {
  const { t } = useI18n();
  const cls = kindClass(p.kind);
  const updated = formatDateTime(p.updatedAt, undefined, locale);
  const extra = p.models.length - MODEL_PREVIEW;
  return <li className="grid min-w-0 content-start gap-3 rounded-lg border bg-card p-3 text-sm">
    <div className="flex min-w-0 items-start gap-2">
      <div className="grid min-w-0 flex-1 gap-1.5">
        <code className="font-mono font-medium break-all">{p.id}</code>
        <div className="flex flex-wrap items-center gap-1.5">
          <Badge variant="secondary" className="max-w-full">{cls ? `${t(CLASS_LABEL[cls])} · ${p.kind}` : p.kind}</Badge>
          <Badge variant={p.state === "conflict" || p.state === "failed" ? "destructive" : "outline"} className="gap-1.5">
            <span aria-hidden className={cn("size-1.5 rounded-full", STATE_DOT[p.state])} />
            <Message id={STATE_LABEL[p.state]} />
          </Badge>
        </div>
      </div>
      {canManage ? <div className="flex shrink-0 gap-1">
        <Button type="button" size="icon-sm" variant="ghost" disabled={disabled} onClick={onEdit} aria-label={`${t("tenant.providerEdit")} ${p.id}`} title={t("tenant.providerEdit")}>
          <PencilIcon />
        </Button>
        <Button type="button" size="icon-sm" variant="ghost" className="text-destructive hover:text-destructive" disabled={disabled} onClick={onDelete} aria-label={`${t("tenant.providerDelete")} ${p.id}`} title={t("tenant.providerDelete")}>
          <Trash2Icon />
        </Button>
      </div> : null}
    </div>
    <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1.5 text-xs">
      {cls === "cli" ? <>
        <dt className="text-muted-foreground"><Message id="tenant.providerFieldAccountDir" /></dt>
        <dd className={cn("break-all", p.accountDir && "font-mono")}>{p.accountDir || t("tenant.providerAccountDirDefault")}</dd>
      </> : <>
        <dt className="text-muted-foreground"><Message id="tenant.providerFieldEndpoint" /></dt>
        <dd className={cn("break-all", p.baseUrl && "font-mono")}>{p.baseUrl || t("tenant.providerDefaultEndpoint")}</dd>
      </>}
      {cls === "hosted" || p.models.length > 0 ? <>
        <dt className="text-muted-foreground"><Message id="tenant.providerFieldModels" /></dt>
        <dd className="min-w-0">{p.models.length === 0 ? <span className="text-muted-foreground"><Message id="tenant.providerModelsAuto" /></span> : <span className="flex flex-wrap gap-1">
          {p.models.slice(0, MODEL_PREVIEW).map((m) => <Badge key={m} variant="outline" className="h-auto max-w-full font-mono font-normal break-all whitespace-normal">{m}</Badge>)}
          {extra > 0 ? <Badge variant="ghost" title={p.models.slice(MODEL_PREVIEW).join(", ")}>+{extra}</Badge> : null}
        </span>}</dd>
      </> : null}
      {cls !== "cli" ? <>
        <dt className="text-muted-foreground"><Message id="tenant.providerFieldKey" /></dt>
        <dd>{p.hasKey ? <Message id="tenant.providerKeyMasked" values={{ last4: p.keyLast4 || "····" }} /> : <span className="text-muted-foreground"><Message id="tenant.providerKeyNone" /></span>}</dd>
      </> : null}
      <dt className="text-muted-foreground"><Message id="tenant.providerFieldUpdated" /></dt>
      <dd className="break-all text-muted-foreground">{p.updatedBy ? `${updated} · ${p.updatedBy}` : updated}</dd>
    </dl>
  </li>;
}

/**
 * ProviderForm edits one draft inside the panel's dialog. A problem found
 * before sending is a ProviderProblem and is shown under its field; a
 * refusal from the control plane is a node and is shown above the buttons.
 *
 * ProviderForm 在面板的对话框中编辑一份草稿。发送前发现的问题是 ProviderProblem，显示在
 * 对应字段下方；控制面的拒绝是一个节点，显示在按钮上方。
 */
function ProviderForm({ surface, nodeId, editing, pending, error, onChange, onKind, onSubmit, onCancel }: {
  surface: NodeSurface; nodeId: string; editing: Editing; pending: boolean; error: React.ReactNode;
  onChange: (patch: Partial<ProviderDraft>, touchedId?: boolean) => void; onKind: (kind: string) => void;
  onSubmit: (event: React.FormEvent) => void; onCancel: () => void;
}) {
  const { t } = useI18n();
  const { draft, saved } = editing;
  const field = (name: string) => `provider-${name}-${nodeId}`;
  const cls = kindClass(draft.kind);
  const problem = typeof error === "string" && error in PROBLEM_FIELD ? error as ProviderProblem : null;
  const bad = problem ? PROBLEM_FIELD[problem] : null;
  const apimart = draft.kind === "apimart";
  const region = qwenRegion(draft.baseUrl);

  /** hint renders a field's hint, or its problem when the draft was refused there. / hint 渲染字段提示；草稿在该字段被拒时改为渲染问题。 */
  function hint(name: ProblemField, text: MessageKey | null) {
    if (bad === name && problem) return <span id={`${field(name)}-hint`} role="alert" className="text-xs text-destructive"><Message id={PROBLEM_LABEL[problem]} /></span>;
    return text ? <span id={`${field(name)}-hint`} className="text-xs text-muted-foreground"><Message id={text} /></span> : null;
  }
  const described = (name: ProblemField) => ({ "aria-invalid": bad === name || undefined, "aria-describedby": `${field(name)}-hint` });

  return <form onSubmit={onSubmit} className="grid gap-4" autoComplete="off" noValidate>
    <DialogHeader className="pr-8">
      <DialogTitle><Message id={saved ? "tenant.providerEditTitle" : "tenant.providerNew"} /></DialogTitle>
      <DialogDescription className="break-all"><Message id="tenant.providerFormNode" values={{ node: nodeId }} /></DialogDescription>
    </DialogHeader>

    <div className="grid gap-4 sm:grid-cols-2">
      <label className="grid content-start gap-1.5 text-sm" htmlFor={field("kind")}>
        <span className="font-medium"><Message id="tenant.providerKind" /></span>
        <select id={field("kind")} {...described("kind")} className={SELECT_CLASS}
          value={draft.kind} disabled={pending} onChange={(e) => onKind(e.target.value)}>
          {KIND_GROUPS.map((group) => <optgroup key={group.label} label={t(group.label)}>
            {group.kinds.filter((kind) => kind !== "apimart" || surface === "operator").map((kind) => <option key={kind} value={kind}>{kind === "apimart" ? "APIMart · Gemini Nano Banana 3" : kind}</option>)}
          </optgroup>)}
        </select>
        {hint("kind", null)}
      </label>
      <label className="grid content-start gap-1.5 text-sm" htmlFor={field("id")}>
        <span className="font-medium"><Message id="tenant.providerId" /></span>
        <Input id={field("id")} {...described("id")} className="font-mono" value={draft.id} spellCheck={false} disabled={pending || saved !== null}
          onChange={(e) => onChange({ id: e.target.value }, true)}
          onBlur={() => { if (!saved && !draft.id.startsWith(REMOTE_ID_PREFIX) && isRemoteId(REMOTE_ID_PREFIX + draft.id)) onChange({ id: REMOTE_ID_PREFIX + draft.id }, true); }} />
        {hint("id", "tenant.providerIdHint")}
      </label>
    </div>

    {cls === "cli" ? <p className="rounded-lg bg-muted/60 px-3 py-2 text-xs text-muted-foreground"><Message id="tenant.providerCliHint" /></p> : null}

    {cls === "cli" && takesAccountDir(draft.kind) ? <label className="grid gap-1.5 text-sm" htmlFor={field("dir")}>
      <span className="font-medium"><Message id="tenant.providerAccountDir" /></span>
      <Input id={field("dir")} {...described("dir")} className="font-mono" value={draft.accountDir} placeholder={`~/.${draft.kind}-2`} spellCheck={false} disabled={pending} onChange={(e) => onChange({ accountDir: e.target.value })} />
      {hint("dir", "tenant.providerAccountDirHint")}
    </label> : null}

    {draft.kind === "qwen" ? <label className="grid gap-1.5 text-sm" htmlFor={field("region")}>
      <span className="font-medium"><Message id="tenant.providerQwenRegion" /></span>
      <select id={field("region")} className={SELECT_CLASS} value={region} disabled={pending} aria-describedby={region === "workspace" ? `${field("region")}-hint` : undefined}
        onChange={(e) => { if (e.target.value in QWEN_REGIONS) onChange({ baseUrl: QWEN_REGIONS[e.target.value as QwenRegion] }); }}>
        {(Object.keys(QWEN_REGIONS) as QwenRegion[]).map((name) => <option key={name} value={name}>{t(QWEN_REGION_LABEL[name])}</option>)}
        {region === "custom" ? <option value="custom">{t("tenant.providerQwenCustom")}</option> : null}
      </select>
      {region === "workspace" ? <span id={`${field("region")}-hint`} className="text-xs text-muted-foreground"><Message id="tenant.providerQwenWorkspaceHint" values={{ id: "{WorkspaceId}" }} /></span> : null}
    </label> : null}

    {cls !== "cli" ? <label className="grid gap-1.5 text-sm" htmlFor={field("base")}>
      <span className="font-medium"><Message id="tenant.providerBaseUrl" /></span>
      <Input id={field("base")} {...described("base")} className="font-mono" type="url" inputMode="url" spellCheck={false} readOnly={apimart} value={draft.baseUrl}
        placeholder={cls === "server" ? "http://127.0.0.1:11434" : "https://"} disabled={pending} onChange={(e) => onChange({ baseUrl: e.target.value })} />
      {hint("base", cls === "server" ? "tenant.providerServerBaseUrlHint" : "tenant.providerBaseUrlHint")}
    </label> : null}

    {cls !== "cli" ? <label className="grid gap-1.5 text-sm" htmlFor={field("key")}>
      <span className="font-medium"><Message id={cls === "server" ? "tenant.providerServerApiKey" : "tenant.providerApiKey"} /></span>
      <Input id={field("key")} {...described("key")} type="password" autoComplete="new-password" spellCheck={false} value={draft.apiKey} disabled={pending}
        placeholder={saved?.hasKey ? t("tenant.providerApiKeyKeep") : ""} onChange={(e) => onChange({ apiKey: e.target.value })} />
      {hint("key", "tenant.providerApiKeyHint")}
    </label> : null}

    {draft.kind === "qwen" ? <p className="rounded-lg bg-muted/60 px-3 py-2 text-xs text-muted-foreground"><Message id="tenant.providerQwenHint" /></p> : null}

    {cls === "hosted" ? <label className="grid gap-1.5 text-sm" htmlFor={field("models")}>
      <span className="font-medium"><Message id="tenant.providerModels" /></span>
      <textarea id={field("models")} {...described("models")} rows={3} spellCheck={false}
        className="min-h-20 w-full min-w-0 rounded-lg border border-input bg-background px-2.5 py-2 font-mono text-sm outline-none focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50 disabled:opacity-50 aria-invalid:border-destructive read-only:bg-muted/50"
        readOnly={apimart} value={draft.models} disabled={pending} onChange={(e) => onChange({ models: e.target.value })} />
      {hint("models", "tenant.providerModelsHint")}
    </label> : null}

    {problem ? null : <FormError message={error} />}

    <DialogFooter>
      <Button type="button" variant="outline" disabled={pending} onClick={onCancel}><Message id="tenant.providerCancel" /></Button>
      <SubmitButton pending={pending}><Message id={pending ? "tenant.providerSaving" : "tenant.providerSave"} /></SubmitButton>
    </DialogFooter>
  </form>;
}
