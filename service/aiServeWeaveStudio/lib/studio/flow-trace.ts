import { edgeId } from "./flow-graph.ts";
import type { NodeState } from "./flow-run.ts";
import type { FlowDefinition, RunStep } from "./flows.ts";

/**
 * Tracing a run: the timeline of its steps, and the edges it actually went
 * along. Both are read from the run's steps alone, so the run view needs
 * nothing from the server beyond what it already has.
 *
 * 运行追踪：步骤的时间线，以及运行实际走过的连线。两者都只从运行的步骤读出，运行视图不需要
 * 服务端提供已有内容之外的任何东西。
 */

/** TimelineRow is one node's bar: where it starts and how long it lasts, in
 * milliseconds from the run's first step, plus what to show beside it.
 * TimelineRow 是一个节点的条形：起点与持续时长（从运行第一个步骤起算的毫秒数），以及旁边
 * 要显示的内容。 */
export interface TimelineRow {
  nodeId: string;
  status: NodeState;
  offset: number;
  length: number;
  model: string;
  tokens: number;
  /** taken over from an earlier run rather than run / 沿用自更早的运行，而不是运行出来的 */
  reused: boolean;
}

export interface Timeline {
  rows: TimelineRow[];
  /** the whole span in milliseconds, at least 1 / 整个跨度的毫秒数，至少为 1 */
  span: number;
}

function instant(text: string): number {
  const t = Date.parse(text);
  return Number.isNaN(t) ? NaN : t;
}

/** timeline lays out a run's steps, and the nodes still running up to now,
 * in the order they started. Skipped and reused steps take no time and show
 * as marks; a step with unreadable times is left out.
 *
 * timeline 按开始顺序排布运行的步骤，以及到 now 为止仍在运行的节点。跳过与沿用的步骤不占
 * 时间，显示为标记；时间读不出来的步骤不列出。 */
export function timeline(steps: RunStep[], running: Record<string, string>, now: number): Timeline {
  type Item = { row: Omit<TimelineRow, "offset" | "length">; start: number; end: number };
  const items: Item[] = [];
  for (const step of steps) {
    const start = instant(step.startedAt);
    const end = instant(step.finishedAt);
    if (Number.isNaN(start) || Number.isNaN(end)) continue;
    items.push({
      row: {
        nodeId: step.nodeId,
        status: step.status,
        model: step.model,
        tokens: step.usage.promptTokens + step.usage.completionTokens,
        reused: step.sourceRunId !== "",
      },
      start,
      end: Math.max(start, end),
    });
  }
  for (const [nodeId, startedAt] of Object.entries(running)) {
    const start = instant(startedAt);
    if (Number.isNaN(start) || steps.some((s) => s.nodeId === nodeId)) continue;
    items.push({ row: { nodeId, status: "running", model: "", tokens: 0, reused: false }, start, end: Math.max(start, now) });
  }
  if (items.length === 0) return { rows: [], span: 1 };
  const origin = Math.min(...items.map((i) => i.start));
  const last = Math.max(...items.map((i) => i.end));
  items.sort((a, b) => a.start - b.start || a.end - b.end || a.row.nodeId.localeCompare(b.row.nodeId));
  return {
    rows: items.map((i) => ({ ...i.row, offset: i.start - origin, length: i.end - i.start })),
    span: Math.max(1, last - origin),
  };
}

/** takenEdges is the ids of the edges the run went along: from a node that
 * succeeded — on a condition, only the branch it chose — to a node that was
 * reached rather than skipped.
 *
 * takenEdges 是运行走过的连线的 id：从成功的节点出发（条件节点只算它选择的分支），到被
 * 到达而不是被跳过的节点。 */
export function takenEdges(def: FlowDefinition, steps: RunStep[], states: Record<string, NodeState>): Set<string> {
  const byNode = new Map(steps.map((s) => [s.nodeId, s]));
  const taken = new Set<string>();
  for (const edge of def.edges) {
    const from = byNode.get(edge.from);
    const reached = states[edge.to];
    if (from?.status !== "succeeded" || reached === undefined || reached === "skipped") continue;
    if (edge.branch && from.outputs.result !== edge.branch) continue;
    taken.add(edgeId(edge));
  }
  return taken;
}
