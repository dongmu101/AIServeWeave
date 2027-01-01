import { refArtifactShape, refFileShape, refIsImage } from "./artifacts.ts";
import type { FlowCatalog } from "./flow-catalog.ts";
import { templateRefs } from "./flow-template.ts";
import type {
  Branch,
  ComfyUIConfig,
  ConditionConfig,
  FlowDefinition,
  FlowEdge,
  FlowIssue,
  FlowNode,
  ImageConfig,
  JSONField,
  LLMConfig,
  NodeType,
  Operator,
  TemplateConfig,
  VideoConfig,
} from "./flows.ts";
import { videoProblem, type VideoUse } from "./video-profile.ts";
import { isFileInput, VIDEO_OUTPUT_FORMATS, VIDEO_RATIOS, VIDEO_RESOLUTIONS } from "./flows.ts";

/**
 * The editor's model of a flow: pure functions over a FlowDefinition that the
 * canvas calls, and the conversion of edges to the canvas's shape. Every
 * function returns a new definition; none mutates its argument. The rules
 * here give immediate feedback while editing; the authority on validity is
 * common/flowdef, applied when the flow is saved.
 *
 * 编辑器对编排的模型：画布调用的、作用于 FlowDefinition 的纯函数，以及把连线转换为画布
 * 形状的函数。每个函数都返回新的定义，从不修改实参。这里的规则在编辑时给出即时反馈；
 * 有效性的权威是保存时执行的 common/flowdef。
 */

/** CanvasEdge is an edge in the shape the canvas draws.
 * CanvasEdge 是画布所绘连线的形状。 */
export interface CanvasEdge {
  id: string;
  source: string;
  target: string;
  sourceHandle: string | null;
  label?: string;
}

/** EditableTypes are the node types a user can add; the input and output
 * nodes come with every flow and cannot be added or removed.
 *
 * EditableTypes 是用户可以添加的节点类型；输入与输出节点随每个编排自带，不能添加或删除。 */
export const EDITABLE_TYPES: NodeType[] = ["llm", "template", "condition", "image_generation", "comfyui_template", "video_generation"];

/** MAX_IMAGE_SIDE bounds each side of an image node's size, as in flowdef.
 * MAX_IMAGE_SIDE 是图像节点尺寸每一边的上限，与 flowdef 一致。 */
const MAX_IMAGE_SIDE = 16384;

/** isImageSize mirrors flowdef's size rule: "<width>x<height>", each side a
 * decimal integer from 1 to 16384 without sign or leading zero.
 * isImageSize 对应 flowdef 的尺寸规则：「宽x高」，每边是 1 到 16384 的十进制整数，无符号、
 * 无前导零。 */
export function isImageSize(value: string): boolean {
  const match = /^([1-9][0-9]{0,4})x([1-9][0-9]{0,4})$/.exec(value);
  return match !== null && Number(match[1]) <= MAX_IMAGE_SIDE && Number(match[2]) <= MAX_IMAGE_SIDE;
}

export const OPERATORS: { value: Operator; label: string; unary?: boolean; numeric?: boolean }[] = [
  { value: "contains", label: "包含" },
  { value: "not_contains", label: "不包含" },
  { value: "equals", label: "等于" },
  { value: "not_equals", label: "不等于" },
  { value: "gt", label: "大于", numeric: true },
  { value: "gte", label: "大于等于", numeric: true },
  { value: "lt", label: "小于", numeric: true },
  { value: "lte", label: "小于等于", numeric: true },
  { value: "empty", label: "为空", unary: true },
  { value: "not_empty", label: "不为空", unary: true },
];

const IDENT = /^[A-Za-z_][A-Za-z0-9_]{0,63}$/;

/** isIdentifier mirrors flowdef's identifier rule for names and node ids.
 * isIdentifier 对应 flowdef 对名称与节点 id 的标识符规则。 */
export function isIdentifier(value: string): boolean {
  return IDENT.test(value) && value !== "inputs";
}

/** newDefinition is a fresh flow: an input node wired to an output node,
 * which is already a valid flow, so a new one can be saved at once.
 *
 * newDefinition 是一个全新的编排：输入节点连到输出节点，这已是一个有效的编排，因此新建后
 * 可以立即保存。 */
export function newDefinition(): FlowDefinition {
  return {
    inputs: [{ name: "topic", label: "主题", type: "text", required: true }],
    nodes: [
      { id: "start", type: "input", position: { x: 0, y: 0 } },
      { id: "end", type: "output", position: { x: 640, y: 0 } },
    ],
    edges: [{ from: "start", to: "end" }],
    outputs: [],
  };
}

export function llmConfig(node: FlowNode): LLMConfig {
  const c = node.config ?? {};
  const out: LLMConfig = { model: typeof c.model === "string" ? c.model : "", prompt: typeof c.prompt === "string" ? c.prompt : "" };
  if (typeof c.system === "string" && c.system !== "") out.system = c.system;
  if (typeof c.temperature === "number") out.temperature = c.temperature;
  if (typeof c.max_tokens === "number") out.max_tokens = c.max_tokens;
  if (Array.isArray(c.json_fields) && c.json_fields.length > 0) out.json_fields = c.json_fields as JSONField[];
  return out;
}

export function templateConfig(node: FlowNode): TemplateConfig {
  const c = node.config ?? {};
  return { template: typeof c.template === "string" ? c.template : "" };
}

export function conditionConfig(node: FlowNode): ConditionConfig {
  const c = node.config ?? {};
  const op = OPERATORS.some((o) => o.value === c.op) ? (c.op as Operator) : "contains";
  const out: ConditionConfig = { left: typeof c.left === "string" ? c.left : "", op };
  if (typeof c.right === "string" && c.right !== "") out.right = c.right;
  return out;
}

export function imageConfig(node: FlowNode): ImageConfig {
  const c = node.config ?? {};
  const out: ImageConfig = { model: typeof c.model === "string" ? c.model : "", prompt: typeof c.prompt === "string" ? c.prompt : "" };
  if (typeof c.size === "string" && c.size !== "") out.size = c.size;
  if (Array.isArray(c.reference_images)) out.reference_images = c.reference_images.map((value) => (typeof value === "string" ? value : ""));
  return out;
}

export function comfyConfig(node: FlowNode): ComfyUIConfig {
  const c = node.config ?? {};
  const inputs: Record<string, string> = {};
  if (typeof c.inputs === "object" && c.inputs !== null && !Array.isArray(c.inputs)) {
    for (const [name, value] of Object.entries(c.inputs)) if (typeof value === "string") inputs[name] = value;
  }
  return { template: typeof c.template === "string" ? c.template : "", inputs };
}

export function videoConfig(node: FlowNode): VideoConfig {
  const c = node.config ?? {};
  const text = (value: unknown) => (typeof value === "string" ? value : "");
  const out: VideoConfig = { model: text(c.model), prompt: text(c.prompt) };
  if (text(c.first_frame) !== "") out.first_frame = text(c.first_frame);
  if (text(c.last_frame) !== "") out.last_frame = text(c.last_frame);
  if (Array.isArray(c.reference_images)) out.reference_images = c.reference_images.map(text);
  for (const key of ["reference_image_urls", "reference_video_urls", "reference_audio_urls"] as const) {
    if (Array.isArray(c[key])) out[key] = (c[key] as unknown[]).map(text);
  }
  if ((VIDEO_RESOLUTIONS as readonly string[]).includes(text(c.resolution))) out.resolution = text(c.resolution);
  if ((VIDEO_RATIOS as readonly string[]).includes(text(c.ratio))) out.ratio = text(c.ratio);
  if (typeof c.duration === "number" && Number.isInteger(c.duration) && c.duration !== 0) out.duration = c.duration;
  if (typeof c.generate_audio === "boolean") out.generate_audio = c.generate_audio;
  if (typeof c.watermark === "boolean") out.watermark = c.watermark;
  if ((VIDEO_OUTPUT_FORMATS as readonly string[]).includes(text(c.output_format))) out.output_format = text(c.output_format);
  return out;
}

/** defaultConfig is a new node's config; model, imageModel and videoModel
 * are the defaults for llm, image and video nodes.
 * defaultConfig 是新节点的配置；model、imageModel 与 videoModel 分别是 llm、图像与视频
 * 节点的默认模型。 */
export function defaultConfig(type: NodeType, model: string, imageModel = "", videoModel = ""): Record<string, unknown> | undefined {
  switch (type) {
    case "llm":
      return { model, prompt: "" };
    case "image_generation":
      return { model: imageModel, prompt: "" };
    case "video_generation":
      return { model: videoModel, prompt: "" };
    case "comfyui_template":
      return { template: "", inputs: {} };
    case "template":
      return { template: "" };
    case "condition":
      return { left: "", op: "contains", right: "" };
    default:
      return undefined;
  }
}

/** nextNodeId picks the first free "<type>_<n>". / nextNodeId 选出第一个空闲的「类型_序号」。 */
export function nextNodeId(def: FlowDefinition, type: NodeType): string {
  const taken = new Set(def.nodes.map((n) => n.id));
  for (let n = 1; ; n++) {
    const id = `${type}_${n}`;
    if (!taken.has(id)) return id;
  }
}

/** addNode adds a node of type at position and returns its id.
 * addNode 在 position 处添加一个 type 类型的节点并返回其 id。 */
export function addNode(def: FlowDefinition, type: NodeType, position: { x: number; y: number }, model = "", imageModel = "", videoModel = ""): { def: FlowDefinition; id: string } {
  const id = nextNodeId(def, type);
  const node: FlowNode = { id, type, position: { x: Math.round(position.x), y: Math.round(position.y) } };
  const config = defaultConfig(type, model, imageModel, videoModel);
  if (config) node.config = config;
  return { def: { ...def, nodes: [...def.nodes, node] }, id };
}

/** Box is a node's rectangle on the canvas: top-left corner and size.
 * Box 是节点在画布上的矩形：左上角与尺寸。 */
export type Box = { x: number; y: number; width: number; height: number };

/** NODE_SIZE is a node card's size before the canvas has measured it.
 * NODE_SIZE 是画布测量之前节点卡片的尺寸。 */
export const NODE_SIZE = { width: 224, height: 96 };

const NODE_GAP = 24;
const MAX_RING = 12;

function overlaps(a: Box, b: Box): boolean {
  return a.x < b.x + b.width + NODE_GAP && b.x < a.x + a.width + NODE_GAP && a.y < b.y + b.height + NODE_GAP && b.y < a.y + a.height + NODE_GAP;
}

/** freePosition returns where a node of size can go nearest to desired (its
 * top-left corner) without overlapping any of taken: desired itself when it is
 * free, else the closest free cell of a grid one node plus a gap apart,
 * searched ring by ring. When every cell out to the last ring is taken it
 * returns desired, as before.
 * freePosition 返回 size 大小的节点离 desired（其左上角）最近且不与 taken 中任何矩形重叠的位置：
 * desired 空闲时就是它，否则按一个节点加间距为步长的网格逐圈查找最近的空格。直到最后一圈都被占用时
 * 返回 desired，与原来一致。 */
export function freePosition(taken: Box[], desired: { x: number; y: number }, size: { width: number; height: number } = NODE_SIZE): { x: number; y: number } {
  const stepX = size.width + NODE_GAP;
  const stepY = size.height + NODE_GAP;
  const free = (x: number, y: number) => !taken.some((box) => overlaps({ x, y, ...size }, box));
  for (let ring = 0; ring <= MAX_RING; ring++) {
    const cells: { x: number; y: number; d: number }[] = [];
    for (let i = -ring; i <= ring; i++) {
      for (let j = -ring; j <= ring; j++) {
        if (Math.max(Math.abs(i), Math.abs(j)) !== ring) continue;
        const x = desired.x + i * stepX;
        const y = desired.y + j * stepY;
        cells.push({ x, y, d: Math.hypot(i * stepX, j * stepY) });
      }
    }
    // Ties go right before left and down before up, so new nodes trail the
    // existing ones in reading order.
    // 距离相同时先右后左、先下后上，使新节点按阅读顺序排在已有节点之后。
    cells.sort((a, b) => a.d - b.d || b.x - a.x || b.y - a.y);
    const cell = cells.find((c) => free(c.x, c.y));
    if (cell) return { x: cell.x, y: cell.y };
  }
  return desired;
}

/** removeNodes removes nodes and their edges; the input and output nodes stay.
 * removeNodes 删除节点及其连线；输入与输出节点保留。 */
export function removeNodes(def: FlowDefinition, ids: string[]): FlowDefinition {
  const drop = new Set(def.nodes.filter((n) => ids.includes(n.id) && n.type !== "input" && n.type !== "output").map((n) => n.id));
  if (drop.size === 0) return def;
  return {
    ...def,
    nodes: def.nodes.filter((n) => !drop.has(n.id)),
    edges: def.edges.filter((e) => !drop.has(e.from) && !drop.has(e.to)),
  };
}

export function updateNode(def: FlowDefinition, id: string, change: (node: FlowNode) => FlowNode): FlowDefinition {
  return { ...def, nodes: def.nodes.map((n) => (n.id === id ? change(n) : n)) };
}

export function moveNode(def: FlowDefinition, id: string, position: { x: number; y: number }): FlowDefinition {
  return updateNode(def, id, (n) => ({ ...n, position: { x: Math.round(position.x), y: Math.round(position.y) } }));
}

export function setConfig(def: FlowDefinition, id: string, config: Record<string, unknown>): FlowDefinition {
  return updateNode(def, id, (n) => ({ ...n, config }));
}

export function edgeId(e: FlowEdge): string {
  return `${e.from}->${e.to}${e.branch ? `:${e.branch}` : ""}`;
}

/** toCanvasEdges converts the definition's edges for the canvas. An edge
 * leaving a condition leaves from that branch's handle and is labelled.
 *
 * toCanvasEdges 把定义中的连线转换给画布。从条件节点出发的连线从对应分支的连接点引出并
 * 带标签。 */
export function toCanvasEdges(def: FlowDefinition): CanvasEdge[] {
  return def.edges.map((e) => {
    const out: CanvasEdge = { id: edgeId(e), source: e.from, target: e.to, sourceHandle: e.branch ?? null };
    if (e.branch) out.label = e.branch === "true" ? "是" : "否";
    return out;
  });
}

export function removeEdges(def: FlowDefinition, ids: string[]): FlowDefinition {
  const drop = new Set(ids);
  return { ...def, edges: def.edges.filter((e) => !drop.has(edgeId(e))) };
}

/** output is the name of the result field connect added, when it added one.
 * output 是 connect 添加的结果字段名（若有添加）。 */
export type ConnectResult = { ok: true; def: FlowDefinition; output?: string } | { ok: false; reason: string };

/** MAX_OUTPUTS mirrors flowdef.MaxOutputs. / MAX_OUTPUTS 与 flowdef.MaxOutputs 一致。 */
const MAX_OUTPUTS = 20;

/** RESULT_FIELD is, for each node type whose result is worth showing, the
 * field a result field refers to by default: the text a model or template
 * writes, the image or video a node makes, every file a ComfyUI template
 * makes (its `image` is empty when the template makes only video or files).
 *
 * RESULT_FIELD 对每种结果值得展示的节点类型，给出结果字段默认引用的字段：模型或模板写出的
 * 文本、节点生成的图片或视频、ComfyUI 模板产出的全部文件（模板只产出视频或文件时它的
 * `image` 为空）。 */
const RESULT_FIELD: Partial<Record<NodeType, string>> = {
  llm: "text",
  template: "text",
  image_generation: "image",
  comfyui_template: "artifacts",
  video_generation: "video",
};

/** producesResult is whether a node of type makes a result worth showing.
 * producesResult 表示 type 类型的节点是否产出值得展示的结果。 */
export function producesResult(type: NodeType | string): boolean {
  return (type as NodeType) in RESULT_FIELD;
}

/** usedScopes is every scope a template in def names: the nodes some node
 * or result field reads, and "inputs".
 * usedScopes 是 def 中模板引用到的全部作用域：被某个节点或结果字段读取的节点，以及 "inputs"。 */
function usedScopes(def: FlowDefinition, withNodes = true): Set<string> {
  const used = new Set<string>();
  const collect = (value: unknown) => {
    if (typeof value === "string") {
      for (const ref of templateRefs(value).refs) used.add(ref.scope);
    } else if (Array.isArray(value)) {
      value.forEach(collect);
    } else if (value && typeof value === "object") {
      Object.values(value).forEach(collect);
    }
  };
  if (withNodes) for (const node of def.nodes) collect(node.config);
  for (const output of def.outputs) collect(output.ref);
  return used;
}

/** withResultField adds a result field showing node's result, named after
 * the node, unless one already refers to it, the node makes nothing worth
 * showing, or the output already has as many fields as flowdef allows.
 *
 * withResultField 添加一个展示 node 结果、以节点命名的结果字段；已有结果字段引用它、节点
 * 不产出值得展示的结果，或结果字段已达 flowdef 上限时不添加。 */
function withResultField(def: FlowDefinition, node: FlowNode): { def: FlowDefinition; output?: string } {
  const field = RESULT_FIELD[node.type];
  if (!field || def.outputs.length >= MAX_OUTPUTS || usedScopes(def, false).has(node.id)) return { def };
  const taken = new Set(def.outputs.map((o) => o.name));
  const base = isIdentifier(node.id) ? node.id : "result";
  let name = base;
  for (let i = 2; taken.has(name); i++) name = `${base}_${i}`;
  return { def: { ...def, outputs: [...def.outputs, { name, ref: `{{${node.id}.${field}}}` }] }, output: name };
}

/** resultHints points out, without blocking a run, why a run would show no
 * result: an output node with no result fields, and nodes whose result no
 * node and no result field reads.
 *
 * resultHints 指出（不阻止运行）运行为什么会没有结果：没有结果字段的输出节点，以及结果
 * 没有被任何节点或结果字段读取的节点。 */
export function resultHints(def: FlowDefinition): FlowIssue[] {
  const out: FlowIssue[] = [];
  const output = def.nodes.find((n) => n.type === "output");
  if (output && def.outputs.length === 0) out.push({ node: output.id, field: "", code: "no_outputs" });
  const used = usedScopes(def);
  for (const node of def.nodes) {
    if (producesResult(node.type) && !used.has(node.id)) out.push({ node: node.id, field: "", code: "unused_result" });
  }
  return out;
}

/** connect adds the edge a drag on the canvas asks for, or says why not. An
 * edge into the output node from a node whose result no result field shows
 * yet also adds a result field showing it.
 *
 * connect 添加画布上一次拖拽所要求的连线，否则说明原因。从一个结果尚无结果字段展示的节点
 * 连到输出节点时，同时添加一个展示其结果的结果字段。 */
export function connect(def: FlowDefinition, source: string, target: string, handle: string | null): ConnectResult {
  const from = def.nodes.find((n) => n.id === source);
  const to = def.nodes.find((n) => n.id === target);
  if (!from || !to) return { ok: false, reason: "节点不存在。" };
  if (source === target) return { ok: false, reason: "节点不能连到自己。" };
  if (to.type === "input") return { ok: false, reason: "输入节点是起点，不能有连入的线。" };
  if (from.type === "output") return { ok: false, reason: "输出节点是终点，不能再连出去。" };
  let branch: Branch | undefined;
  if (from.type === "condition") {
    if (handle !== "true" && handle !== "false") return { ok: false, reason: "请从条件节点的「是」或「否」连出。" };
    branch = handle;
  }
  const edge: FlowEdge = branch ? { from: source, to: target, branch } : { from: source, to: target };
  if (def.edges.some((e) => edgeId(e) === edgeId(edge))) return { ok: false, reason: "这条线已经存在。" };
  if (reachable(def, target).has(source)) return { ok: false, reason: "这样连会形成环。" };
  const next = { ...def, edges: [...def.edges, edge] };
  if (to.type !== "output") return { ok: true, def: next };
  const added = withResultField(next, from);
  return added.output ? { ok: true, def: added.def, output: added.output } : { ok: true, def: added.def };
}

/** reachable is every node downstream of id. / reachable 是 id 下游的全部节点。 */
function reachable(def: FlowDefinition, id: string): Set<string> {
  const seen = new Set<string>();
  const queue = [id];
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

/** upstreamOf is every node upstream of id. / upstreamOf 是 id 上游的全部节点。 */
export function upstreamOf(def: FlowDefinition, id: string): Set<string> {
  const seen = new Set<string>();
  const queue = [id];
  while (queue.length > 0) {
    const current = queue.shift()!;
    for (const e of def.edges) {
      if (e.to === current && !seen.has(e.from)) {
        seen.add(e.from);
        queue.push(e.from);
      }
    }
  }
  return seen;
}

/** nodeFields is what {{<node>.<field>}} may name on a node.
 * nodeFields 是 {{<节点>.<字段>}} 可以引用的字段。 */
export function nodeFields(node: FlowNode): string[] {
  switch (node.type) {
    case "llm":
      return ["text", ...(llmConfig(node).json_fields ?? []).map((f) => f.name).filter((name) => name !== "text")];
    case "template":
      return ["text"];
    case "condition":
      return ["result"];
    case "image_generation":
      return ["image"];
    case "comfyui_template":
      return ["image", "artifacts"];
    case "video_generation":
      return ["video", "last_frame"];
    default:
      return [];
  }
}

/** Reference is one variable a template may use: the text to insert, how to
 * name it, where it comes from (an input, or a node and its type), and what
 * it holds.
 * Reference 是模板可以使用的一个变量：要插入的文本、显示名称、来源（输入，或节点及其类型）
 * 以及它承载的内容。 */
export interface Reference {
  ref: string;
  label: string;
  scope: string;
  field: string;
  /** what the variable holds / 变量承载的内容 */
  type: RefType;
  /** the producing node's type, or "input" for a run input
   * 产生它的节点的类型；运行输入为 "input" */
  nodeType: NodeType;
  /** the group to list it under: the input node's or the node's name
   * 列在哪一组下：输入节点或该节点的名称 */
  group: string;
}

/** RefType is what a variable holds. / RefType 是变量承载的内容。 */
export type RefType = "text" | "number" | "boolean" | "image" | "file" | "video" | "files";

function refType(def: FlowDefinition, scope: string, field: string): RefType {
  if (scope === "inputs") return def.inputs.find((i) => i.name === field)?.type ?? "text";
  const node = def.nodes.find((n) => n.id === scope);
  if (!node) return "text";
  switch (node.type) {
    case "image_generation":
    case "comfyui_template":
      return field === "artifacts" ? "files" : "image";
    case "video_generation":
      return field === "video" ? "video" : "image";
    case "condition":
      return "boolean";
    case "llm": {
      const declared = llmConfig(node).json_fields?.find((f) => f.name === field)?.type;
      return declared ?? "text";
    }
    default:
      return "text";
  }
}

/** RefSlot is where a reference is going: "text" is anything fed to a model,
 * compared or shown as text; "output" is the whole of an output's result
 * field; "file" is the whole of a ComfyUI template's file input; "image" is
 * the whole of a video node's image slot.
 * RefSlot 是引用的去处："text" 是喂给模型、用于比较或作为文本展示的任何位置；"output" 是输出
 * 结果字段的全部内容；"file" 是 ComfyUI 模板文件型输入的全部内容；"image" 是视频节点图片槽位
 * 的全部内容。 */
export type RefSlot = "text" | "output" | "file" | "image";

/** referencesFor lists the variables a template on node id may use in slot:
 * the flow's inputs and the fields of every upstream node. What names an
 * artifact is restricted as flowdef restricts it: a text slot lists none of
 * it (not the file inputs, not the image and files a node makes); an output
 * lists all; a file slot lists exactly the references that name one file —
 * the image and file inputs and the `image` of an upstream node — and
 * nothing else, not even text; an image slot lists the image inputs and the
 * images upstream nodes make.
 *
 * referencesFor 列出节点 id 上的模板在 slot 中可以使用的变量：编排的输入，以及每个上游节点
 * 的字段。凡指向产物的，限制与 flowdef 一致：文本位置一个也不列（文件输入、节点产出的图片与
 * 文件都不列）；输出全部列出；文件位置恰好列出指向单个文件的引用——image 与 file 输入，以及
 * 上游节点的 image——此外一概不列，文本也不列；图片位置列出 image 输入与上游节点产出的图片。 */
export function referencesFor(def: FlowDefinition, id: string, slot: RefSlot = "text"): Reference[] {
  const out: Reference[] = [];
  const inputNode = def.nodes.find((n) => n.type === "input");
  const offer = (ref: string, label: string, scope: string, field: string) => {
    const target = { scope, field };
    let ok: boolean;
    switch (slot) {
      case "output":
        ok = true;
        break;
      case "text":
        ok = refArtifactShape(def, target) === null;
        break;
      case "image":
        ok = refIsImage(def, target);
        break;
      default:
        ok = refFileShape(def, target) !== null;
    }
    if (!ok) return;
    const node = scope === "inputs" ? inputNode : def.nodes.find((n) => n.id === scope);
    out.push({
      ref,
      label,
      scope,
      field,
      type: refType(def, scope, field),
      nodeType: scope === "inputs" ? "input" : (node?.type ?? "input"),
      group: (scope === "inputs" ? inputNode?.label || "输入" : node?.label || node?.id) ?? scope,
    });
  };
  for (const input of def.inputs) {
    if (isIdentifier(input.name)) offer(`{{inputs.${input.name}}}`, `输入 · ${input.label || input.name}`, "inputs", input.name);
  }
  const upstream = upstreamOf(def, id);
  for (const node of def.nodes) {
    if (!upstream.has(node.id)) continue;
    for (const field of nodeFields(node)) offer(`{{${node.id}.${field}}}`, `${node.label || node.id} · ${field}`, node.id, field);
  }
  return out;
}

/** unavailableModels flags llm nodes whose model is not among those the user
 * may call now, as issues located on those nodes.
 *
 * unavailableModels 把模型不在用户当前可用列表中的 llm 节点标出来，作为定位到这些节点
 * 的问题。 */
export function unavailableModels(def: FlowDefinition, models: string[]): FlowIssue[] {
  const offered = new Set(models);
  return def.nodes
    .filter((n) => n.type === "llm" && !offered.has(llmConfig(n).model))
    .map((n) => ({ node: n.id, field: "config.model", code: "model_unavailable" }));
}

/** nodeVideoUse reads a video node's config as the settings videoProblem
 * checks; a frame or reference counts once it names an image.
 * nodeVideoUse 把视频节点的配置读作 videoProblem 检查的设置；首尾帧或参考图在指名图片后
 * 才算数。 */
export function nodeVideoUse(config: VideoConfig): VideoUse {
  const set = (value: string | undefined) => (value ?? "").trim() !== "";
  return {
    resolution: config.resolution, ratio: config.ratio, duration: config.duration, generateAudio: config.generate_audio, outputFormat: config.output_format,
    firstFrame: set(config.first_frame), lastFrame: set(config.last_frame), images: (config.reference_images ?? []).filter(set).length,
    imageLinks: config.reference_image_urls ?? [], videoLinks: config.reference_video_urls ?? [], audioLinks: config.reference_audio_urls ?? [],
  };
}

/** catalogWarnings flags image_generation and comfyui_template nodes that
 * cannot run against what the catalogs offer now, as issues located on the
 * nodes: an image model that is gone (or no model while the deployment has
 * no default), a workflow template that is not offered, an input the
 * template lacks, a required input left unset, a file input bound to
 * anything but one file, or a text input bound to a file. A video node's
 * setting its model does not take is flagged as well. A catalog that failed
 * to load flags nothing. Reference images on an image node whose
 * model does not take them (or with no model) are flagged too.
 *
 * catalogWarnings 把按目录当前内容无法运行的 image_generation 与 comfyui_template 节点标出
 * 来，作为定位到这些节点的问题：图像模型已不存在（或未指定模型而部署没有默认生图）、
 * 工作流模板不在可用列表中、模板没有的输入、必填却未设置的输入、文件型输入绑定了文件以外的
 * 内容，以及文本型输入绑定了文件。视频节点上模型不接受的设置也会标出。加载失败的目录不标记任何东西。图像节点设置了参考图而所选
 * 模型不接受（或未指定模型）时也会标出。 */
export function catalogWarnings(def: FlowDefinition, catalog: FlowCatalog): FlowIssue[] {
  const out: FlowIssue[] = [];
  for (const node of def.nodes) {
    if (node.type === "video_generation" && catalog.videoModels) {
      const config = videoConfig(node);
      const { model } = config;
      const videos = catalog.videoModels;
      const profile = videos.models.find((m) => m.id === model)?.profile;
      const problem = profile ? videoProblem(profile, nodeVideoUse(config)) : null;
      if (!videos.available) out.push({ node: node.id, field: "config.model", code: "video_generation_unavailable" });
      else if (model !== "" && !videos.freeForm && !videos.models.some((m) => m.id === model)) out.push({ node: node.id, field: "config.model", code: "model_unavailable" });
      else if (problem) out.push({ node: node.id, field: `config.${problem.field}`, code: problem.missing ? "required" : "invalid_input" });
    }
    if (node.type === "image_generation" && catalog.imageModels) {
      const { model, reference_images: refs } = imageConfig(node);
      const known = catalog.imageModels.models.find((m) => m.id === model);
      if (model === "" && !catalog.imageModels.defaultAvailable) out.push({ node: node.id, field: "config.model", code: "image_generation_unavailable" });
      else if (model !== "" && !known) out.push({ node: node.id, field: "config.model", code: "model_unavailable" });
      // Reference images need an image model that takes them; the deployment
      // default never does.
      // 参考图需要接受参考图的图像模型；部署默认从不接受。
      else if ((refs ?? []).length > 0 && !known?.referenceImages) out.push({ node: node.id, field: "config.model", code: "image_reference_unsupported" });
    }
    if (node.type === "comfyui_template" && catalog.templates) {
      const config = comfyConfig(node);
      const template = catalog.templates.find((t) => t.id === config.template);
      if (!template) {
        out.push({ node: node.id, field: "config.template", code: "template_unavailable" });
        continue;
      }
      const declared = new Set(template.inputs.map((input) => input.name));
      for (const name of Object.keys(config.inputs)) {
        if (!declared.has(name)) out.push({ node: node.id, field: `config.inputs.${name}`, code: "invalid_input" });
      }
      for (const input of template.inputs) {
        const field = `config.inputs.${input.name}`;
        const value = config.inputs[input.name] ?? "";
        const { refs, sole } = templateRefs(value);
        const file = sole ? refFileShape(def, refs[0]) : null;
        if (value.trim() === "") {
          if (input.required && input.default === undefined) out.push({ node: node.id, field, code: "required" });
        } else if (input.type === "file" ? file === null : file !== null) {
          // The Gateway refuses these when the node runs.
          // Gateway 在节点运行时会拒绝这些。
          out.push({ node: node.id, field, code: "invalid_input" });
        }
      }
    }
  }
  return out;
}

/** artifactReferenceIssues finds artifact references — a file input, or the
 * image or files an image or ComfyUI node makes — anywhere flowdef refuses
 * them, as the issues the server reports on save. An artifact may be the
 * whole of an output's ref, and the whole of a ComfyUI template input when it
 * is one file (an image or file input, or a node's `image`, not its
 * `artifacts`); in a prompt, a template, a condition, an image prompt, or
 * mixed with other text anywhere, it is refused. Output problems sit on the
 * output node, as the server places them.
 *
 * artifactReferenceIssues 找出 flowdef 不允许出现产物引用的地方——文件输入，或图像与 ComfyUI
 * 节点产出的图片与文件——给出与服务端保存时报告的相同的问题。产物可以是输出 ref 的全部内容，
 * 也可以是 ComfyUI 模板输入的全部内容（限于单个文件：image 或 file 输入，或节点的 image，
 * 而不是它的 artifacts）；在提示词、模板、条件、图像提示词里，或在任何位置与其他文字混写，
 * 一律不允许。输出的问题与服务端一样位于输出节点上。 */
export function artifactReferenceIssues(def: FlowDefinition): FlowIssue[] {
  const names = (text: string) => templateRefs(text).refs.some((ref) => refArtifactShape(def, ref) !== null);
  const out: FlowIssue[] = [];
  const check = (node: string, field: string, text: string) => {
    if (names(text)) out.push({ node, field, code: "artifact_reference" });
  };
  // An image slot holds a single reference to one image.
  // 图片槽位只能是对单张图片的单个引用。
  const imageSlot = (node: string, field: string, value: string | undefined) => {
    if (!value || value.trim() === "") return;
    const { refs, sole } = templateRefs(value);
    if (!sole || !refIsImage(def, refs[0])) out.push({ node, field, code: "image_reference_required" });
  };
  for (const node of def.nodes) {
    const c = node.config ?? {};
    const text = (value: unknown) => (typeof value === "string" ? value : "");
    switch (node.type) {
      case "llm":
        check(node.id, "config.system", text(c.system));
        check(node.id, "config.prompt", text(c.prompt));
        break;
      case "template":
        check(node.id, "config.template", text(c.template));
        break;
      case "condition":
        check(node.id, "config.left", text(c.left));
        check(node.id, "config.right", text(c.right));
        break;
      case "image_generation":
        check(node.id, "config.prompt", text(c.prompt));
        (imageConfig(node).reference_images ?? []).forEach((value, i) => imageSlot(node.id, `config.reference_images[${i}]`, value));
        break;
      case "video_generation": {
        check(node.id, "config.prompt", text(c.prompt));
        const config = videoConfig(node);
        const slot = (field: string, value: string | undefined) => imageSlot(node.id, field, value);
        slot("config.first_frame", config.first_frame);
        slot("config.last_frame", config.last_frame);
        (config.reference_images ?? []).forEach((value, i) => slot(`config.reference_images[${i}]`, value));
        break;
      }
      case "comfyui_template":
        for (const [name, value] of Object.entries(comfyConfig(node).inputs)) {
          const { refs, sole } = templateRefs(value);
          // A single reference to one file is the one thing an input may hold.
          // 对单个文件的单个引用，是输入唯一可以持有的产物。
          if (sole && refFileShape(def, refs[0]) !== null) continue;
          check(node.id, `config.inputs.${name}`, value);
        }
        break;
    }
  }
  const outputNode = def.nodes.find((n) => n.type === "output")?.id ?? "";
  for (const output of def.outputs) {
    if (names(output.ref) && !templateRefs(output.ref).sole) out.push({ node: outputNode, field: `outputs.${output.name}.ref`, code: "artifact_reference" });
  }
  return out;
}

/** mergeIssues adds the locally found issues to those the server reported,
 * leaving out one the server already reported for the same node and field
 * (on the output node, any of its fields, since the server may number a
 * result field where the editor names it).
 *
 * mergeIssues 把本地发现的问题并入服务端报告的问题，服务端已对同一节点与字段报告过的则
 * 略去（对输出节点，其任何字段都算，因为服务端可能按序号而编辑器按名称称呼结果字段）。 */
export function mergeIssues(def: FlowDefinition, server: FlowIssue[], local: FlowIssue[]): FlowIssue[] {
  const output = def.nodes.find((n) => n.type === "output")?.id;
  const known = (issue: FlowIssue) =>
    server.some((s) => s.node === issue.node && s.code === issue.code && (s.field === issue.field || (issue.node === output && s.field.startsWith("outputs"))));
  return [...server, ...local.filter((issue) => !known(issue))];
}

/** serialize is the definition as it is sent to save: the nodes' configs
 * without empty optional fields.
 *
 * serialize 是保存时发送的定义：节点配置中去掉为空的可选字段。 */
export function serialize(def: FlowDefinition): FlowDefinition {
  return {
    inputs: def.inputs.map((input) => {
      const out = { ...input };
      if (!out.label) delete out.label;
      if (isFileInput(out) || out.default === undefined || out.default === "") delete out.default;
      return out;
    }),
    nodes: def.nodes.map((node) => {
      const out: FlowNode = { id: node.id, type: node.type, position: node.position };
      if (node.label) out.label = node.label;
      if (node.type === "llm") out.config = { ...llmConfig(node) };
      else if (node.type === "template") out.config = { ...templateConfig(node) };
      else if (node.type === "image_generation") {
        const c = imageConfig(node);
        const references = (c.reference_images ?? []).filter((value) => value.trim() !== "");
        out.config = { ...(c.model ? { model: c.model } : {}), prompt: c.prompt, ...(c.size ? { size: c.size } : {}), ...(references.length > 0 ? { reference_images: references } : {}) };
      } else if (node.type === "video_generation") {
        const c = videoConfig(node);
        const references = (c.reference_images ?? []).filter((value) => value.trim() !== "");
        const links = (key: "reference_image_urls" | "reference_video_urls" | "reference_audio_urls") => {
          const list = (c[key] ?? []).map((value) => value.trim()).filter((value) => value !== "");
          return list.length > 0 ? { [key]: list } : {};
        };
        out.config = {
          model: c.model,
          prompt: c.prompt,
          ...(c.first_frame ? { first_frame: c.first_frame } : {}),
          ...(c.last_frame ? { last_frame: c.last_frame } : {}),
          ...(references.length > 0 ? { reference_images: references } : {}),
          ...links("reference_image_urls"),
          ...links("reference_video_urls"),
          ...links("reference_audio_urls"),
          ...(c.resolution ? { resolution: c.resolution } : {}),
          ...(c.ratio ? { ratio: c.ratio } : {}),
          ...(c.duration ? { duration: c.duration } : {}),
          ...(c.generate_audio !== undefined ? { generate_audio: c.generate_audio } : {}),
          ...(c.watermark !== undefined ? { watermark: c.watermark } : {}),
          ...(c.output_format ? { output_format: c.output_format } : {}),
        };
      } else if (node.type === "comfyui_template") {
        const c = comfyConfig(node);
        const inputs = Object.fromEntries(Object.entries(c.inputs).filter(([, value]) => value !== ""));
        out.config = { template: c.template, ...(Object.keys(inputs).length > 0 ? { inputs } : {}) };
      } else if (node.type === "condition") {
        const c = conditionConfig(node);
        const unary = OPERATORS.find((o) => o.value === c.op)?.unary;
        out.config = unary ? { left: c.left, op: c.op } : { ...c, right: c.right ?? "" };
      }
      return out;
    }),
    edges: def.edges,
    outputs: def.outputs,
  };
}
