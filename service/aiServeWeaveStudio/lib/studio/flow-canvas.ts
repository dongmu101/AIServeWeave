import { addNode, connect, edgeId, NODE_SIZE, nextNodeId, type Box } from "./flow-graph.ts";
import { templateRefs } from "./flow-template.ts";
import type { FlowDefinition, FlowEdge, FlowNode, NodeType } from "./flows.ts";

/**
 * Canvas operations of the editor that change the definition — copying and
 * pasting nodes, adding a node after another or in the middle of an edge,
 * laying the graph out — and those that only inform the view: alignment
 * guides while dragging, a node's variable dependencies, finding nodes by
 * name. Like flow-graph.ts, every function returns a new definition and
 * never mutates its argument; the input and output nodes are never copied,
 * pasted or duplicated.
 *
 * 编辑器中改动定义的画布操作——复制与粘贴节点、在节点之后或连线中间添加节点、排布整个图——
 * 以及只服务于视图的操作：拖动时的对齐线、节点的变量依赖、按名称查找节点。与 flow-graph.ts
 * 一样，每个函数都返回新的定义，从不修改实参；输入与输出节点从不被复制、粘贴或创建副本。
 */

/** Fragment is what a copy holds: some nodes and the edges between them.
 * Fragment 是一次复制的内容：若干节点及其之间的连线。 */
export interface Fragment {
  nodes: FlowNode[];
  edges: FlowEdge[];
}

function copyable(node: FlowNode): boolean {
  return node.type !== "input" && node.type !== "output";
}

/** copyNodes takes the nodes of ids, except the input and output nodes, with
 * the edges that run between two of them.
 * copyNodes 取出 ids 中的节点（输入与输出节点除外），以及两端都在其中的连线。 */
export function copyNodes(def: FlowDefinition, ids: Iterable<string>): Fragment {
  const wanted = new Set(ids);
  const nodes = def.nodes.filter((n) => wanted.has(n.id) && copyable(n));
  const kept = new Set(nodes.map((n) => n.id));
  return { nodes: structuredClone(nodes), edges: def.edges.filter((e) => kept.has(e.from) && kept.has(e.to)).map((e) => ({ ...e })) };
}

const REFERENCE = /\{\{(\s*)([A-Za-z_][A-Za-z0-9_]*)\.([A-Za-z_][A-Za-z0-9_]*)(\s*)\}\}/g;

/** renameRefs rewrites, in every string of value, the references to a node
 * renamed in names; references to anything else stay as they are.
 * renameRefs 在 value 的每个字符串中，改写指向 names 中被改名节点的引用；指向其他任何东西的
 * 引用保持不变。 */
export function renameRefs<T>(value: T, names: Map<string, string>): T {
  if (typeof value === "string") {
    return value.replace(REFERENCE, (whole, lead: string, scope: string, field: string, tail: string) => {
      const to = names.get(scope);
      return to ? `{{${lead}${to}.${field}${tail}}}` : whole;
    }) as T;
  }
  if (Array.isArray(value)) return value.map((item) => renameRefs(item, names)) as T;
  if (typeof value === "object" && value !== null) {
    return Object.fromEntries(Object.entries(value).map(([k, v]) => [k, renameRefs(v, names)])) as T;
  }
  return value;
}

/** pasteNodes adds a copy of fragment, offset by offset, under fresh ids.
 * References between the pasted nodes follow them to their new ids, and so
 * do the edges between them; references to nodes outside the fragment are
 * kept, and the editor flags them if they no longer resolve.
 *
 * pasteNodes 以新的 id 添加 fragment 的副本，并整体偏移 offset。被粘贴节点之间的引用随之
 * 指向新的 id，它们之间的连线也是如此；指向片段之外节点的引用保持不变，失效时由编辑器标出。 */
export function pasteNodes(def: FlowDefinition, fragment: Fragment, offset: { x: number; y: number }): { def: FlowDefinition; ids: string[] } {
  const names = new Map<string, string>();
  let next = def;
  for (const node of fragment.nodes) {
    if (!copyable(node)) continue;
    const id = nextNodeId(next, node.type);
    names.set(node.id, id);
    next = { ...next, nodes: [...next.nodes, { ...node, id }] };
  }
  const added = new Set(names.values());
  next = {
    ...next,
    nodes: next.nodes.map((n) =>
      added.has(n.id)
        ? { ...n, position: { x: Math.round(n.position.x + offset.x), y: Math.round(n.position.y + offset.y) }, ...(n.config ? { config: renameRefs(n.config, names) } : {}) }
        : n
    ),
    edges: [
      ...next.edges,
      ...fragment.edges.filter((e) => names.has(e.from) && names.has(e.to)).map((e) => ({ ...e, from: names.get(e.from)!, to: names.get(e.to)! })),
    ],
  };
  return { def: next, ids: [...added] };
}

/** appendAfter adds a node of type to the right of from, connected from it
 * (from the given branch of a condition).
 * appendAfter 在 from 右侧添加一个 type 类型的节点，并从它连过来（条件节点从给定的分支连出）。 */
export function appendAfter(def: FlowDefinition, from: string, handle: string | null, type: NodeType, position: { x: number; y: number }, model = "", imageModel = "", videoModel = ""): { def: FlowDefinition; id: string } | { error: string } {
  const added = addNode(def, type, position, model, imageModel, videoModel);
  const linked = connect(added.def, from, added.id, handle);
  return linked.ok ? { def: linked.def, id: added.id } : { error: linked.reason };
}

/** insertOnEdge puts a node of type in the middle of the edge with id
 * edge: the edge now enters the new node, and a new edge leaves it for the
 * old target (from its "true" branch, when the new node is a condition).
 * insertOnEdge 在 id 为 edge 的连线中间放入一个 type 类型的节点：原连线改为进入新节点，新节点
 * 再连出一条到原目标的线（新节点是条件节点时从「是」分支连出）。 */
export function insertOnEdge(def: FlowDefinition, edge: string, type: NodeType, position: { x: number; y: number }, model = "", imageModel = "", videoModel = ""): { def: FlowDefinition; id: string } | { error: string } {
  const old = def.edges.find((e) => edgeId(e) === edge);
  if (!old) return { error: "这条连线不存在。" };
  const added = addNode(def, type, position, model, imageModel, videoModel);
  const into: FlowEdge = old.branch ? { from: old.from, to: added.id, branch: old.branch } : { from: old.from, to: added.id };
  const out: FlowEdge = type === "condition" ? { from: added.id, to: old.to, branch: "true" } : { from: added.id, to: old.to };
  const edges = [...added.def.edges.filter((e) => edgeId(e) !== edge), into];
  if (!edges.some((e) => edgeId(e) === edgeId(out))) edges.push(out);
  return { def: { ...added.def, edges }, id: added.id };
}

const LAYER_GAP = 80;
const ROW_GAP = 32;

/** layout arranges the nodes left to right in layers: each node one layer
 * after the furthest of its sources, ordered within a layer by where their
 * sources sit, so edges mostly run forward without crossing. sizes gives the
 * measured sizes; a node not measured yet counts as NODE_SIZE. The graph is
 * acyclic (connect refuses a cycle); should it not be, the nodes on a cycle
 * keep their positions.
 *
 * layout 自左向右分层排布节点：每个节点位于其最远来源的下一层，同层内按来源的位置排序，使
 * 连线大多向前、少有交叉。sizes 给出测量到的尺寸；尚未测量的节点按 NODE_SIZE 计。图是无环的
 * （connect 拒绝成环）；万一有环，环上的节点保持原位。 */
export function layout(def: FlowDefinition, sizes: Record<string, { width: number; height: number }> = {}): FlowDefinition {
  const size = (id: string) => sizes[id] ?? NODE_SIZE;
  const incoming = new Map<string, string[]>(def.nodes.map((n) => [n.id, []]));
  for (const e of def.edges) incoming.get(e.to)?.push(e.from);
  const layer = new Map<string, number>();
  const visiting = new Set<string>();
  const depth = (id: string): number => {
    if (layer.has(id)) return layer.get(id)!;
    if (visiting.has(id)) return -1;
    visiting.add(id);
    let d = 0;
    for (const from of incoming.get(id) ?? []) {
      const up = depth(from);
      if (up < 0) {
        visiting.delete(id);
        return -1;
      }
      d = Math.max(d, up + 1);
    }
    visiting.delete(id);
    layer.set(id, d);
    return d;
  };
  for (const n of def.nodes) depth(n.id);
  // The output node closes the flow: last layer, whatever feeds it.
  // 输出节点收尾：无论谁连向它，都放在最后一层。
  const last = Math.max(0, ...layer.values());
  for (const n of def.nodes) if (n.type === "output" && layer.has(n.id)) layer.set(n.id, Math.max(last, layer.get(n.id)!));

  const columns: string[][] = [];
  for (const n of def.nodes) {
    const l = layer.get(n.id);
    if (l === undefined) continue;
    (columns[l] ??= []).push(n.id);
  }
  const row = new Map<string, number>();
  const placed = new Map<string, { x: number; y: number }>();
  let x = 0;
  for (const column of columns) {
    if (!column) continue;
    const key = (id: string) => {
      const sources = (incoming.get(id) ?? []).filter((from) => row.has(from));
      const original = def.nodes.find((n) => n.id === id)!.position.y;
      return sources.length > 0 ? sources.reduce((sum, from) => sum + row.get(from)!, 0) / sources.length : original;
    };
    const ordered = [...column].sort((a, b) => key(a) - key(b) || a.localeCompare(b));
    const total = ordered.reduce((sum, id) => sum + size(id).height, 0) + ROW_GAP * (ordered.length - 1);
    let y = -total / 2;
    for (const id of ordered) {
      placed.set(id, { x, y });
      row.set(id, y + size(id).height / 2);
      y += size(id).height + ROW_GAP;
    }
    x += Math.max(...ordered.map((id) => size(id).width)) + LAYER_GAP;
  }
  return { ...def, nodes: def.nodes.map((n) => (placed.has(n.id) ? { ...n, position: { x: Math.round(placed.get(n.id)!.x), y: Math.round(placed.get(n.id)!.y) } } : n)) };
}

/** Guide is a line to draw while dragging: vertical at x, or horizontal at y.
 * Guide 是拖动时要画的线：位于 x 的竖线，或位于 y 的横线。 */
export type Guide = { axis: "x"; at: number } | { axis: "y"; at: number };

export const SNAP_DISTANCE = 6;

/** snap moves a dragged box onto the nearest left, centre or right line (and
 * top, middle or bottom) of another box within SNAP_DISTANCE, and returns the
 * lines it snapped to.
 * snap 把被拖动的矩形吸附到 SNAP_DISTANCE 以内、另一个矩形最近的左、中、右线（以及上、中、下
 * 线）上，并返回吸附到的线。 */
export function snap(box: Box, others: Box[]): { x: number; y: number; guides: Guide[] } {
  const lines = (start: number, length: number) => [start, start + length / 2, start + length];
  let bestX: { delta: number; at: number } | null = null;
  let bestY: { delta: number; at: number } | null = null;
  const mine = { x: lines(box.x, box.width), y: lines(box.y, box.height) };
  for (const other of others) {
    for (const at of lines(other.x, other.width)) {
      for (const own of mine.x) {
        const delta = at - own;
        if (Math.abs(delta) <= SNAP_DISTANCE && (!bestX || Math.abs(delta) < Math.abs(bestX.delta))) bestX = { delta, at };
      }
    }
    for (const at of lines(other.y, other.height)) {
      for (const own of mine.y) {
        const delta = at - own;
        if (Math.abs(delta) <= SNAP_DISTANCE && (!bestY || Math.abs(delta) < Math.abs(bestY.delta))) bestY = { delta, at };
      }
    }
  }
  const guides: Guide[] = [];
  if (bestX) guides.push({ axis: "x", at: bestX.at });
  if (bestY) guides.push({ axis: "y", at: bestY.at });
  return { x: box.x + (bestX?.delta ?? 0), y: box.y + (bestY?.delta ?? 0), guides };
}

/** variableLinks are the nodes id takes variables from, and the nodes that
 * take variables from id (the output node, for its result fields).
 * variableLinks 是 id 从中取变量的节点，以及从 id 取变量的节点（输出节点按其结果字段计）。 */
export function variableLinks(def: FlowDefinition, id: string): { uses: Set<string>; usedBy: Set<string> } {
  const scopes = (node: FlowNode): Set<string> => {
    const out = new Set<string>();
    const walk = (value: unknown) => {
      if (typeof value === "string") for (const r of templateRefs(value).refs) out.add(r.scope);
      else if (Array.isArray(value)) value.forEach(walk);
      else if (typeof value === "object" && value !== null) Object.values(value).forEach(walk);
    };
    walk(node.config);
    if (node.type === "output") def.outputs.forEach((o) => walk(o.ref));
    return out;
  };
  const uses = new Set<string>();
  const usedBy = new Set<string>();
  const inputNode = def.nodes.find((n) => n.type === "input")?.id;
  for (const node of def.nodes) {
    const s = scopes(node);
    if (node.id === id) {
      for (const scope of s) {
        if (scope === "inputs" && inputNode) uses.add(inputNode);
        else if (def.nodes.some((n) => n.id === scope)) uses.add(scope);
      }
    }
    if (node.id !== id && (s.has(id) || (s.has("inputs") && id === inputNode))) usedBy.add(node.id);
  }
  return { uses, usedBy };
}

/** findNodes lists the nodes whose name, id or type label contains query.
 * findNodes 列出名称、id 或类型名包含 query 的节点。 */
export function findNodes(def: FlowDefinition, query: string, kindLabel: (type: NodeType) => string): FlowNode[] {
  const q = query.trim().toLowerCase();
  return def.nodes.filter((n) => q === "" || `${n.label ?? ""} ${n.id} ${kindLabel(n.type)}`.toLowerCase().includes(q));
}
