import type { RequestSpec } from "./api-client.ts";
import { ApiError } from "./errors.ts";

/**
 * This module mirrors the node provider endpoints of the control plane, which
 * provision runtimes of three classes: hosted providers, local CLIs and local
 * inference servers (common/remoteprovider):
 * GET/PUT/DELETE /admin/v1/nodes/:node_id/providers[/:runtime_id] for a
 * tenant's own nodes and /operator/v1/nodes/:id/providers[/:runtime_id] for
 * platform nodes (internal/types NodeProvidersResponse,
 * NodeProviderWriteResponse). The input checks mirror
 * common/remoteprovider.ValidateProvider so a typo is caught before a request;
 * the control plane checks again. The key is write-only: no response carries
 * it, only its last four characters.
 *
 * 本模块镜像控制面的节点供应商端点，可下发三类运行时：托管供应商、本机 CLI 与本地推理服务
 * （common/remoteprovider）：商户自有节点用 GET/PUT/DELETE
 * /admin/v1/nodes/:node_id/providers[/:runtime_id]，平台节点用
 * /operator/v1/nodes/:id/providers[/:runtime_id]（internal/types 的
 * NodeProvidersResponse、NodeProviderWriteResponse）。输入检查镜像
 * common/remoteprovider.ValidateProvider，让笔误在请求前就被发现；控制面会再检查一次。
 * Key 只写不读：任何响应都不携带它，只给末四位。
 */

/** REMOTE_ID_PREFIX mirrors remoteprovider.IDPrefix. / REMOTE_ID_PREFIX 镜像 remoteprovider.IDPrefix。 */
export const REMOTE_ID_PREFIX = "remote-";
/** MAX_NODE_PROVIDERS mirrors remoteprovider.MaxProviders. / MAX_NODE_PROVIDERS 镜像 remoteprovider.MaxProviders。 */
export const MAX_NODE_PROVIDERS = 32;
const MAX_ID_BYTES = 64;
const MAX_KEY_BYTES = 16 << 10;
const MAX_URL_BYTES = 2048;
const MAX_MODELS = 256;
const MAX_MODEL_BYTES = 256;
const MAX_ACCOUNT_DIR_BYTES = 1024;

/** HOSTED_KINDS mirrors runtime.Kind.IsHosted. / HOSTED_KINDS 镜像 runtime.Kind.IsHosted。 */
export const HOSTED_KINDS = ["apimart", "openai", "anthropic", "gemini", "deepseek", "kimi", "qwen", "zhipu", "minimax", "openai_compatible", "anthropic_compatible"] as const;
/** HostedKind is one hosted provider kind. / HostedKind 是一种托管供应商种类。 */
export type HostedKind = (typeof HOSTED_KINDS)[number];

/** LOCAL_CLI_KINDS mirrors runtime.Kind.IsLocalCLI. / LOCAL_CLI_KINDS 镜像 runtime.Kind.IsLocalCLI。 */
export const LOCAL_CLI_KINDS = ["claude", "codex", "grok", "opencode", "cursor", "codebuddy", "qoder", "pi", "antigravity", "gemini-cli"] as const;
/** LOCAL_SERVER_KINDS mirrors runtime.Kind.IsLocalServer. / LOCAL_SERVER_KINDS 镜像 runtime.Kind.IsLocalServer。 */
export const LOCAL_SERVER_KINDS = ["ollama", "vllm", "sglang", "trtllm", "tokenspeed", "comfyui"] as const;
/** ACCOUNT_DIR_KINDS mirrors remoteprovider.TakesAccountDir. / ACCOUNT_DIR_KINDS 镜像 remoteprovider.TakesAccountDir。 */
export const ACCOUNT_DIR_KINDS = ["claude", "codex"] as const;

/** KindClass groups the provisionable kinds, every kind the Agent can run. / KindClass 对可下发的种类分组，即 Agent 能运行的全部种类。 */
export type KindClass = "hosted" | "cli" | "server";

/** kindClass returns kind's class, or null for a kind that cannot be provisioned. / kindClass 返回种类所属的类，不能下发的种类返回 null。 */
export function kindClass(kind: string): KindClass | null {
  if ((HOSTED_KINDS as readonly string[]).includes(kind)) return "hosted";
  if ((LOCAL_CLI_KINDS as readonly string[]).includes(kind)) return "cli";
  if ((LOCAL_SERVER_KINDS as readonly string[]).includes(kind)) return "server";
  return null;
}

/** takesAccountDir reports whether kind accepts an account directory. / takesAccountDir 报告种类是否接受账户目录。 */
export function takesAccountDir(kind: string): boolean {
  return (ACCOUNT_DIR_KINDS as readonly string[]).includes(kind);
}

/** kindNeedsBaseURL reports the kinds without a default endpoint. / kindNeedsBaseURL 报告没有默认端点的种类。 */
export function kindNeedsBaseURL(kind: string): boolean {
  return kind === "openai_compatible" || kind === "anthropic_compatible" || kindClass(kind) === "server";
}

/** ProviderState mirrors the per-runtime states the Agent reports. / ProviderState 镜像 Agent 回报的单个运行时状态。 */
export type ProviderState = "" | "active" | "conflict" | "failed" | "unknown";
const STATES: readonly ProviderState[] = ["", "active", "conflict", "failed", "unknown"];

/** ProviderOutcome mirrors remoteprovider.Outcome's String forms. / ProviderOutcome 镜像 remoteprovider.Outcome 的 String 形式。 */
export type ProviderOutcome = "none" | "applied" | "disabled" | "open_failed" | "invalid" | "stale" | "store_failed";
const OUTCOMES: readonly ProviderOutcome[] = ["none", "applied", "disabled", "open_failed", "invalid", "stale", "store_failed"];

/** NodeProvider mirrors types.NodeProvider. / NodeProvider 镜像 types.NodeProvider。 */
export interface NodeProvider {
  id: string;
  kind: string;
  baseUrl: string;
  models: string[];
  /** accountDir is a codex or claude login directory, empty for the Agent's own. / accountDir 是 codex 或 claude 的登录目录，为空表示 Agent 自己的。 */
  accountDir: string;
  /** hasKey is false for a runtime saved without a key. / hasKey 对保存时没有 Key 的运行时为 false。 */
  hasKey: boolean;
  keyLast4: string;
  updatedBy: string;
  updatedAt: string;
  state: ProviderState;
}

/** NodeProviderReport mirrors types.NodeProviderReport. / NodeProviderReport 镜像 types.NodeProviderReport。 */
export interface NodeProviderReport {
  appliedVersion: number;
  attemptedVersion: number;
  outcome: ProviderOutcome;
  updatedAt: string | null;
}

/** NodeProviders mirrors types.NodeProvidersResponse. / NodeProviders 镜像 types.NodeProvidersResponse。 */
export interface NodeProviders {
  version: number;
  connected: boolean;
  report: NodeProviderReport | null;
  items: NodeProvider[];
}

/** NodeProviderWrite mirrors types.NodeProviderWriteResponse. / NodeProviderWrite 镜像 types.NodeProviderWriteResponse。 */
export interface NodeProviderWrite {
  item: NodeProvider | null;
  version: number;
  delivered: boolean;
}

function object(value: unknown): Record<string, unknown> {
  if (!value || typeof value !== "object" || Array.isArray(value)) throw new ApiError("contract");
  return value as Record<string, unknown>;
}

function version(value: unknown): number {
  if (typeof value !== "number" || !Number.isSafeInteger(value) || value < 0) throw new ApiError("contract");
  return value;
}

function time(value: unknown): string {
  if (typeof value !== "string" || !Number.isFinite(Date.parse(value))) throw new ApiError("contract");
  return value;
}

function parseProvider(raw: unknown): NodeProvider {
  const item = object(raw);
  if (typeof item.id !== "string" || !isRemoteId(item.id)) throw new ApiError("contract");
  if (typeof item.kind !== "string" || typeof item.base_url !== "string" || typeof item.key_last4 !== "string" || item.key_last4.length > 8) throw new ApiError("contract");
  if (!Array.isArray(item.models) || item.models.length > MAX_MODELS || !item.models.every((m) => typeof m === "string")) throw new ApiError("contract");
  if (typeof item.updated_by !== "string") throw new ApiError("contract");
  const state = item.state === undefined ? "" : item.state;
  if (!STATES.includes(state as ProviderState)) throw new ApiError("contract");
  // A control plane older than local kinds sends neither field; every row it has carries a key.
  // 早于本地种类的控制面不发送这两个字段；它的每一行都带 Key。
  const accountDir = item.account_dir === undefined ? "" : item.account_dir;
  const hasKey = item.has_key === undefined ? true : item.has_key;
  if (typeof accountDir !== "string" || typeof hasKey !== "boolean") throw new ApiError("contract");
  return {
    id: item.id, kind: item.kind, baseUrl: item.base_url, models: item.models as string[], accountDir, hasKey, keyLast4: item.key_last4,
    updatedBy: item.updated_by, updatedAt: time(item.updated_at), state: state as ProviderState,
  };
}

/** parseNodeProviders validates GET .../providers. / parseNodeProviders 校验 GET .../providers。 */
export function parseNodeProviders(value: unknown): NodeProviders {
  const data = object(value);
  if (typeof data.connected !== "boolean" || !Array.isArray(data.items) || data.items.length > MAX_NODE_PROVIDERS) throw new ApiError("contract");
  const items = data.items.map(parseProvider);
  if (new Set(items.map((p) => p.id)).size !== items.length) throw new ApiError("contract");
  let report: NodeProviderReport | null = null;
  if (data.report !== undefined && data.report !== null) {
    const r = object(data.report);
    if (!OUTCOMES.includes(r.outcome as ProviderOutcome)) throw new ApiError("contract");
    report = {
      appliedVersion: version(r.applied_version), attemptedVersion: version(r.attempted_version),
      outcome: r.outcome as ProviderOutcome, updatedAt: r.updated_at === undefined || r.updated_at === null ? null : time(r.updated_at),
    };
  }
  return { version: version(data.version), connected: data.connected, report, items };
}

/** parseNodeProviderWrite validates a PUT or DELETE answer. / parseNodeProviderWrite 校验 PUT 或 DELETE 的响应。 */
export function parseNodeProviderWrite(value: unknown): NodeProviderWrite {
  const data = object(value);
  if (typeof data.delivered !== "boolean") throw new ApiError("contract");
  return { item: data.item === undefined || data.item === null ? null : parseProvider(data.item), version: version(data.version), delivered: data.delivered };
}

const utf8 = new TextEncoder();

/** isRemoteId mirrors remoteprovider.ValidID. / isRemoteId 镜像 remoteprovider.ValidID。 */
export function isRemoteId(id: string): boolean {
  const rest = id.startsWith(REMOTE_ID_PREFIX) ? id.slice(REMOTE_ID_PREFIX.length) : "";
  return rest !== "" && id.length <= MAX_ID_BYTES && /^[A-Za-z0-9._-]+$/.test(rest);
}

/**
 * ProviderDraft is the edit form's content. An empty apiKey keeps the saved
 * key. Fields the kind does not take are ignored rather than sent.
 *
 * ProviderDraft 是编辑表单的内容。apiKey 为空表示保留已保存的 Key。种类不接受的字段被
 * 忽略，不会发送。
 */
export interface ProviderDraft {
  id: string;
  kind: string;
  baseUrl: string;
  apiKey: string;
  models: string;
  accountDir: string;
}

/** QWEN_REGIONS are the Alibaba Cloud Model Studio endpoints the form offers
 * for kind qwen. Beijing is the adapter's default, kept as an empty base URL.
 * The last one is a workspace's own domain, whose ID the user fills in.
 *
 * QWEN_REGIONS 是 qwen 种类在表单中提供的阿里云百炼地址。北京是适配器的默认值，保存为空
 * base URL。最后一项是业务空间的专属域名，其 ID 由用户填写。 */
export const QWEN_REGIONS = {
  beijing: "",
  singapore: "https://dashscope-intl.aliyuncs.com/compatible-mode/v1",
  us: "https://dashscope-us.aliyuncs.com/compatible-mode/v1",
  hongkong: "https://cn-hongkong.dashscope.aliyuncs.com/compatible-mode/v1",
  workspace: "https://{WorkspaceId}.cn-beijing.maas.aliyuncs.com/compatible-mode/v1",
} as const;
export type QwenRegion = keyof typeof QWEN_REGIONS;

/** qwenRegion names the region a base URL belongs to, or "custom".
 * qwenRegion 给出 base URL 所属的地域；无法识别时为 "custom"。 */
export function qwenRegion(baseUrl: string): QwenRegion | "custom" {
  const url = baseUrl.trim().replace(/\/+$/, "");
  if (url === "https://dashscope.aliyuncs.com/compatible-mode/v1") return "beijing";
  for (const region of Object.keys(QWEN_REGIONS) as QwenRegion[]) if (QWEN_REGIONS[region] === url) return region;
  return /^https:\/\/[^/]+\.maas\.aliyuncs\.com\//.test(url) ? "workspace" : "custom";
}

/** ProviderProblem names why a draft cannot be sent. / ProviderProblem 说明草稿为何不能发送。 */
export type ProviderProblem = "id" | "kind" | "base_url" | "key" | "key_required" | "models" | "account_dir";

/** parseModelList splits a comma or newline separated list. / parseModelList 拆分以逗号或换行分隔的列表。 */
export function parseModelList(text: string): string[] {
  return text.split(/[,\n]/).map((m) => m.trim()).filter((m) => m !== "");
}

function privateHost(host: string): boolean {
  const h = host.toLowerCase().replace(/^\[|\]$/g, "");
  if (h === "localhost" || h.endsWith(".localhost")) return true;
  const v4 = /^(\d+)\.(\d+)\.(\d+)\.(\d+)$/.exec(h);
  if (v4) {
    const [a, b] = [Number(v4[1]), Number(v4[2])];
    return a === 0 || a === 10 || a === 127 || (a === 169 && b === 254) || (a === 172 && b >= 16 && b <= 31) || (a === 192 && b === 168) || (a === 100 && b >= 64 && b <= 127);
  }
  return h.includes(":") && (h === "::" || h === "::1" || h.startsWith("fe80:") || h.startsWith("fc") || h.startsWith("fd"));
}

/**
 * forbiddenLocalHost mirrors the addresses a local inference server may not
 * use: link-local (cloud metadata lives there), multicast and unspecified.
 *
 * forbiddenLocalHost 镜像本地推理服务不能使用的地址：链路本地（云厂商元数据服务在那里）、
 * 组播与未指定地址。
 */
function forbiddenLocalHost(host: string): boolean {
  const h = host.toLowerCase().replace(/^\[|\]$/g, "");
  const v4 = /^(\d+)\.(\d+)\.(\d+)\.(\d+)$/.exec(h);
  if (v4) {
    const [a, b] = [Number(v4[1]), Number(v4[2])];
    return a === 0 || (a === 169 && b === 254) || (a >= 224 && a <= 239);
  }
  return h.includes(":") && (h === "::" || h.startsWith("fe80:") || h.startsWith("ff"));
}

/** checkAccountDir mirrors remoteprovider's account_dir rule. / checkAccountDir 镜像 remoteprovider 的 account_dir 规则。 */
function checkAccountDir(dir: string): boolean {
  if (utf8.encode(dir).length > MAX_ACCOUNT_DIR_BYTES || /[\u0000-\u001f\u007f]/.test(dir)) return false;
  const rest = dir.startsWith("~/") ? dir.slice(2) : dir.startsWith("/") ? dir.slice(1) : null;
  if (rest === null) return false;
  if (rest === "") return !dir.startsWith("~/");
  return rest.split("/").every((part) => part !== "" && part !== "." && part !== "..");
}

function checkKey(key: string): boolean {
  return key === key.trim() && !/[\r\n]/.test(key) && utf8.encode(key).length <= MAX_KEY_BYTES;
}

/**
 * checkProviderDraft returns the first problem with draft, or null, by the
 * kind's class. For a hosted provider a key is required when it is new and
 * whenever kind or base URL changes, the control plane's rule that a key
 * never follows its runtime to another endpoint; a local server's key is
 * optional and a local CLI has none.
 *
 * checkProviderDraft 按种类所属的类返回草稿的第一个问题，没有时返回 null。托管供应商新建
 * 以及种类或 base URL 改变时都要求填写 Key，即控制面「Key 从不跟随运行时换到另一个端点」
 * 的规则；本地推理服务的 Key 可选，本机 CLI 没有 Key。
 */
export function checkProviderDraft(draft: ProviderDraft, saved: NodeProvider | null): ProviderProblem | null {
  if (!isRemoteId(draft.id)) return "id";
  const cls = kindClass(draft.kind);
  if (cls === null) return "kind";
  const dir = draft.accountDir.trim();
  if (takesAccountDir(draft.kind) && dir !== "" && !checkAccountDir(dir)) return "account_dir";
  if (cls === "cli") return null;
  const base = draft.baseUrl.trim();
  if (cls === "server") {
    let url: URL;
    try { url = new URL(base); } catch { return "base_url"; }
    if ((url.protocol !== "http:" && url.protocol !== "https:") || url.hostname === "" || url.username !== "" || url.password !== ""
      || url.search !== "" || url.hash !== "" || utf8.encode(base).length > MAX_URL_BYTES || forbiddenLocalHost(url.hostname)) return "base_url";
    return draft.apiKey === "" || checkKey(draft.apiKey) ? null : "key";
  }
  if (base === "") {
    if (kindNeedsBaseURL(draft.kind)) return "base_url";
  } else {
    let url: URL;
    try { url = new URL(base); } catch { return "base_url"; }
    if (url.protocol !== "https:" || url.hostname === "" || url.username !== "" || url.password !== "" || utf8.encode(base).length > MAX_URL_BYTES || privateHost(url.hostname) || /[{}]/.test(base)) return "base_url";
  }
  const key = draft.apiKey;
  if (key === "") {
    if (saved === null || saved.kind !== draft.kind || saved.baseUrl !== base || !saved.hasKey) return "key_required";
  } else if (!checkKey(key)) {
    return "key";
  }
  const models = parseModelList(draft.models);
  if (models.length > MAX_MODELS || new Set(models).size !== models.length || models.some((m) => utf8.encode(m).length > MAX_MODEL_BYTES || /[\s,]/.test(m))) return "models";
  return null;
}

/** NodeSurface picks the tenant or operator routes. / NodeSurface 选择商户或运维路由。 */
export type NodeSurface = "admin" | "operator";

function base(surface: NodeSurface, nodeId: string): string {
  return `/${surface}/v1/nodes/${encodeURIComponent(nodeId)}/providers`;
}

/** nodeProvidersRequest reads a node's providers. / nodeProvidersRequest 读取节点的供应商。 */
export function nodeProvidersRequest(surface: NodeSurface, nodeId: string): RequestSpec<NodeProviders> {
  return { surface, method: "GET", path: base(surface, nodeId), parse: parseNodeProviders };
}

/**
 * putNodeProviderRequest writes one provider, sending only the fields its
 * kind takes; an empty key is omitted.
 *
 * putNodeProviderRequest 写入一个供应商，只发送该种类接受的字段；空 Key 被省略。
 */
export function putNodeProviderRequest(surface: NodeSurface, nodeId: string, draft: ProviderDraft): RequestSpec<NodeProviderWrite> {
  const cls = kindClass(draft.kind);
  const body: Record<string, unknown> = {
    kind: draft.kind,
    base_url: cls === "cli" ? "" : draft.baseUrl.trim(),
    models: cls === "hosted" ? parseModelList(draft.models) : [],
  };
  if (cls !== "cli" && draft.apiKey !== "") body.api_key = draft.apiKey;
  if (takesAccountDir(draft.kind) && draft.accountDir.trim() !== "") body.account_dir = draft.accountDir.trim();
  return { surface, method: "PUT", path: `${base(surface, nodeId)}/${encodeURIComponent(draft.id)}`, body, parse: parseNodeProviderWrite };
}

/** deleteNodeProviderRequest removes one provider. / deleteNodeProviderRequest 移除一个供应商。 */
export function deleteNodeProviderRequest(surface: NodeSurface, nodeId: string, id: string): RequestSpec<NodeProviderWrite> {
  return { surface, method: "DELETE", path: `${base(surface, nodeId)}/${encodeURIComponent(id)}`, parse: parseNodeProviderWrite };
}
