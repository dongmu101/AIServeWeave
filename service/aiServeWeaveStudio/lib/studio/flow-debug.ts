import { artifactFieldShape } from "./artifacts.ts";
import type { FlowDefinition, FlowIssue, Run, RunStep } from "./flows.ts";
import type { RunInputValue } from "./run-inputs.ts";

/**
 * Debugging in the editor: the values the editing session has seen for each
 * node, which the member may edit for later debug runs only, and the request
 * that starts a debug run. A debug run takes the nodes it does not execute
 * from one earlier run (source_run_id) and from text given by hand; a file
 * can only come from the earlier run, never by hand, so the session never
 * sends one.
 *
 * 编辑器中的调试：本次编辑会话中各节点出现过的取值（成员可以修改，只影响之后的调试运行），以及
 * 启动调试运行的请求。调试运行不执行的节点取自一次更早的运行（source_run_id）和手工给出的
 * 文本；文件只能来自更早的运行，永远不能手工给出，因此会话从不发送文件。
 */

/** Variable is one field of a node as the session last saw it.
 * Variable 是会话最后看到的某个节点的一个字段。 */
export interface Variable {
  value: string;
  /** the value as the run left it, for restoring / 运行留下的取值，用于还原 */
  original: string;
  /** the run the value came from / 取值所来自的运行 */
  runId: string;
  /** names a file, and so cannot be edited / 指向文件，因此不能修改 */
  file: boolean;
  /** cut when it was stored; a debug run cannot take it over unless edited
   * 保存时被截断；除非被修改，调试运行不能沿用 */
  truncated: boolean;
}

/** Variables are the session's values, node id → field → value.
 * Variables 是会话的取值：节点 id → 字段 → 取值。 */
export type Variables = Record<string, Record<string, Variable>>;

/** absorbRun takes the outputs of every step of run that succeeded, over the
 * values the session had. A node the run did not reach keeps its value.
 * absorbRun 用 run 中每个成功步骤的输出覆盖会话已有的取值。运行没有到达的节点保留原值。 */
export function absorbRun(vars: Variables, run: Run): Variables {
  const next: Variables = { ...vars };
  for (const step of run.steps) {
    if (step.status !== "succeeded" || step.nodeType === "input" || step.nodeType === "output") continue;
    const fields: Record<string, Variable> = {};
    for (const [field, value] of Object.entries(step.outputs)) {
      fields[field] = { value, original: value, runId: run.id, file: artifactFieldShape(step.nodeType, field) !== null, truncated: step.outputsTruncated };
    }
    next[step.nodeId] = fields;
  }
  return next;
}

/** edited reports whether a variable was changed by hand.
 * edited 报告取值是否被手工修改过。 */
export function edited(v: Variable): boolean {
  return v.value !== v.original;
}

export function editVariable(vars: Variables, node: string, field: string, value: string): Variables {
  const current = vars[node]?.[field];
  if (!current || current.file) return vars;
  return { ...vars, [node]: { ...vars[node], [field]: { ...current, value } } };
}

export function restoreVariable(vars: Variables, node: string, field?: string): Variables {
  if (!vars[node]) return vars;
  const fields = Object.fromEntries(Object.entries(vars[node]).map(([f, v]) => [f, field === undefined || f === field ? { ...v, value: v.original } : v]));
  return { ...vars, [node]: fields };
}

export function restoreAll(vars: Variables): Variables {
  return Object.fromEntries(Object.entries(vars).map(([node, fields]) => [node, Object.fromEntries(Object.entries(fields).map(([f, v]) => [f, { ...v, value: v.original }]))]));
}

/** valueMap is the session's values as node → field → text, for previews.
 * valueMap 以「节点 → 字段 → 文本」的形式给出会话的取值，供预览使用。 */
export function valueMap(vars: Variables): Record<string, Record<string, string>> {
  return Object.fromEntries(Object.entries(vars).map(([node, fields]) => [node, Object.fromEntries(Object.entries(fields).map(([f, v]) => [f, v.value]))]));
}

/** handValues is what a debug run sends by hand: every text value the member
 * edited, and every text value of a node the source run does not hold as it
 * stands (taken from another run, or not cut there). Files are never sent.
 * Nodes the run executes, and the input and output nodes, are left out.
 *
 * handValues 是调试运行要手工发送的取值：成员修改过的每个文本取值，以及来源运行中没有原样
 * 保存的节点的每个文本取值（取自另一次运行，或在来源运行中未被截断）。文件从不发送。运行要
 * 执行的节点以及输入、输出节点不包含在内。 */
export function handValues(vars: Variables, source: RunStep[], executes: Set<string>): Record<string, Record<string, string>> {
  const held = new Map(source.filter((s) => s.status === "succeeded").map((s) => [s.nodeId, s]));
  const out: Record<string, Record<string, string>> = {};
  for (const [node, fields] of Object.entries(vars)) {
    if (executes.has(node)) continue;
    const step = held.get(node);
    for (const [field, v] of Object.entries(fields)) {
      if (v.file) continue;
      const usable = step !== undefined && !step.outputsTruncated && step.outputs[field] === v.value;
      if (edited(v) || (!usable && !v.truncated)) (out[node] ??= {})[field] = v.value;
    }
  }
  return out;
}

/** executedBy is the nodes a debug run of mode on node executes.
 * executedBy 是以 mode 调试 node 时会执行的节点。 */
export function executedBy(def: FlowDefinition, mode: "node" | "from", node: string): Set<string> {
  const seen = new Set([node]);
  if (mode === "node") return seen;
  const queue = [node];
  while (queue.length > 0) {
    const current = queue.shift()!;
    for (const e of def.edges) {
      if (e.from === current && !seen.has(e.to)) {
        seen.add(e.to);
        queue.push(e.to);
      }
    }
  }
  return seen;
}

/** DebugRequest is the JSON body of a debug run.
 * DebugRequest 是调试运行的 JSON 请求体。 */
export interface DebugRequest {
  inputs: Record<string, RunInputValue>;
  partial: { mode: "node" | "from"; node: string; source_run_id?: string; values?: Record<string, Record<string, string>> };
  definition?: FlowDefinition;
}

export function debugRequest(options: {
  mode: "node" | "from";
  node: string;
  inputs: Record<string, RunInputValue>;
  sourceRunId: string;
  values: Record<string, Record<string, string>>;
  /** the unsaved definition, for a node run of a draft / 未保存的定义，用于调试草稿中的节点 */
  draft?: FlowDefinition;
}): DebugRequest {
  const body: DebugRequest = { inputs: options.inputs, partial: { mode: options.mode, node: options.node } };
  if (options.sourceRunId) body.partial.source_run_id = options.sourceRunId;
  if (Object.keys(options.values).length > 0) body.partial.values = options.values;
  if (options.draft && options.mode === "node") body.definition = options.draft;
  return body;
}

/** MissingValue is one value a refused debug run asked for.
 * MissingValue 是被拒绝的调试运行所要求的一个取值。 */
export interface MissingValue {
  node: string;
  field: string;
  truncated: boolean;
  /** a file, which cannot be typed: the upstream node must run first
   * 文件，无法手工填写：必须先运行上游节点 */
  file: boolean;
}

/** missingValues reads the issues of a missing_values or value_truncated
 * refusal. / missingValues 读取 missing_values 或 value_truncated 拒绝中的问题。 */
export function missingValues(def: FlowDefinition, issues: FlowIssue[]): MissingValue[] {
  return issues
    .filter((i) => (i.code === "missing_value" || i.code === "value_truncated") && i.node !== "" && i.field !== "")
    .map((i) => {
      const type = def.nodes.find((n) => n.id === i.node)?.type ?? "";
      return { node: i.node, field: i.field, truncated: i.code === "value_truncated", file: artifactFieldShape(type, i.field) !== null };
    });
}

/** sourceFor picks the run a debug run takes its values from: among the runs
 * the session's values of nodes came from, the one holding most of them —
 * files first, since only the source run can provide a file. fallback, the
 * session's latest run, decides when nothing does.
 *
 * sourceFor 选出调试运行取值的来源运行：在 nodes 的会话取值所来自的运行中，选持有最多取值的
 * 那次——文件优先，因为文件只能由来源运行提供。都没有时取 fallback，即会话最近的运行。 */
export function sourceFor(vars: Variables, nodes: Iterable<string>, fallback: string): string {
  const score = new Map<string, number>();
  for (const node of nodes) {
    for (const v of Object.values(vars[node] ?? {})) {
      if (v.runId === "") continue;
      score.set(v.runId, (score.get(v.runId) ?? 0) + (v.file ? 1000 : 1));
    }
  }
  let best = fallback;
  let top = 0;
  for (const [run, points] of score) {
    if (points > top || (points === top && run === fallback)) {
      best = run;
      top = points;
    }
  }
  return best;
}

/** putVariable sets a value given by hand for a field the session has not
 * seen, such as one a refused debug run asked for.
 * putVariable 为会话没有见过的字段设置手工取值，例如被拒绝的调试运行所要求的字段。 */
export function putVariable(vars: Variables, node: string, field: string, value: string): Variables {
  const current = vars[node]?.[field];
  if (current) return editVariable(vars, node, field, value);
  return { ...vars, [node]: { ...vars[node], [field]: { value, original: "", runId: "", file: false, truncated: false } } };
}
