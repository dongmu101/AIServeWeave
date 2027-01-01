"use client";

import * as React from "react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import {
  Background,
  ControlButton,
  Controls,
  MiniMap,
  ReactFlow,
  ReactFlowProvider,
  useReactFlow,
  ViewportPortal,
  type Connection,
  type EdgeChange,
  type NodeChange,
} from "@xyflow/react";
import "@xyflow/react/dist/style.css";
import {
  ArrowLeftIcon,
  ClipboardPasteIcon,
  CopyIcon,
  CopyPlusIcon,
  DownloadIcon,
  EllipsisIcon,
  ExternalLinkIcon,
  FastForwardIcon,
  HistoryIcon,
  MaximizeIcon,
  NetworkIcon,
  PlayIcon,
  Redo2Icon,
  SaveIcon,
  SearchIcon,
  SquareIcon,
  Trash2Icon,
  TriangleAlertIcon,
  Undo2Icon,
  XIcon,
} from "lucide-react";
import { toast } from "sonner";
import { cn } from "cn";

import { failureText, startFlowRun, studioCall } from "@/components/studio/flows/api";
import { ContextMenu, FindNodes, type MenuItem } from "@/components/studio/flows/canvas-menu";
import { MissingValuesDialog, VariablePanel } from "@/components/studio/flows/debug-panel";
import { EditorActionsContext, type EditorActions } from "@/components/studio/flows/editor-actions";
import { FLOW_EDGE_TYPES, type FlowCanvasEdge } from "@/components/studio/flows/flow-edge";
import { ARIA_LABELS, FLOW_NODE_TYPES, NODE_KIND, type FlowCanvasNode } from "@/components/studio/flows/flow-node";
import { NodeInspector } from "@/components/studio/flows/node-inspector";
import { RunForm } from "@/components/studio/flows/run-form";
import { followRun } from "@/components/studio/flows/run-stream";
import { NodeDetail, StatusBadge } from "@/components/studio/flows/run-view";
import { VariableValues } from "@/components/studio/flows/template-field";
import { useHydrated } from "@/components/studio/flows/use-hydrated";
import { Button } from "@/components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import type { StudioModel } from "@/lib/studio/contract";
import { stepFileInputs } from "@/lib/studio/artifacts";
import { appendAfter, copyNodes, findNodes, insertOnEdge, layout, pasteNodes, snap, variableLinks, type Fragment, type Guide } from "@/lib/studio/flow-canvas";
import {
  absorbRun,
  debugRequest,
  editVariable,
  executedBy,
  handValues,
  missingValues,
  putVariable,
  restoreAll,
  restoreVariable,
  sourceFor,
  valueMap,
  type MissingValue,
  type Variables,
} from "@/lib/studio/flow-debug";
import {
  addNode,
  artifactReferenceIssues,
  catalogWarnings,
  connect,
  edgeId,
  EDITABLE_TYPES,
  freePosition,
  llmConfig,
  mergeIssues,
  moveNode,
  NODE_SIZE,
  nodeFields,
  removeEdges,
  removeNodes,
  resultHints,
  serialize,
  toCanvasEdges,
  unavailableModels,
  type Box,
} from "@/lib/studio/flow-graph";
import { change, createHistory, redo, settle, undo } from "@/lib/studio/flow-history";
import { parseImageModels, parseVideoModels, parseWorkflowTemplates, type FlowCatalog, type ImageModelCatalog, type VideoModelCatalog, type WorkflowTemplate } from "@/lib/studio/flow-catalog";
import { initialRunState, type RunState } from "@/lib/studio/flow-run";
import { templateRefs } from "@/lib/studio/flow-template";
import { takenEdges } from "@/lib/studio/flow-trace";
import {
  issueText,
  parseFlow,
  parseRun,
  parseRunPage,
  runErrorText,
  type Flow,
  type FlowDefinition,
  type FlowInput,
  type FlowIssue,
  type NodeType,
  type Run,
  type RunStep,
} from "@/lib/studio/flows";
import { buildRunInputs, flowFile, initialFormValues, runStartBody, serverInputErrors, type BuiltRun } from "@/lib/studio/run-inputs";

/**
 * FlowEditor is the canvas editor of one flow. The definition in memory is
 * the single source of truth; the canvas and the inspector are views of it,
 * and every change to it goes through an undo history. Saving sends the whole
 * definition with the version it was loaded at, so a save made elsewhere in
 * between is refused rather than overwritten.
 *
 * Debugging stays in the editor: a node runs alone ("调试", on the unsaved
 * draft if need be) or with everything after it ("从此处运行", on the saved
 * version), taking the other nodes' values from an earlier run of this
 * session and from text the member edited. Debug runs are stored like any
 * run but left out of the run history unless asked for.
 *
 * FlowEditor 是单个编排的画布编辑器。内存中的定义是唯一事实来源，画布与配置面板都是它的
 * 视图，对它的每次修改都经过撤销历史。保存时连同加载时的版本号一起发送整份定义，因此期间在
 * 别处的保存会使本次保存被拒绝，而不是被覆盖。
 *
 * 调试不离开编辑器：单独运行一个节点（「调试」，必要时运行未保存的草稿），或运行它及其后的
 * 全部节点（「从此处运行」，运行已保存的版本）；其他节点的取值来自本次会话中更早的运行，以及
 * 成员修改过的文本。调试运行与普通运行一样落库，但运行记录默认不列出。
 */
export function FlowEditor(props: EditorProps) {
  return (
    <ReactFlowProvider>
      <Editor {...props} />
    </ReactFlowProvider>
  );
}

/** NODE_DRAG_TYPE carries a node type dragged from the palette to the canvas.
 * NODE_DRAG_TYPE 承载从节点栏拖到画布上的节点类型。 */
const NODE_DRAG_TYPE = "application/x-aiserveweave-flow-node";

/** PASTE_STEP is how far each paste of the same copy moves from the last.
 * PASTE_STEP 是同一次复制每粘贴一次相对上一次的偏移。 */
const PASTE_STEP = 40;

interface EditorProps {
  flow: Flow;
  models: StudioModel[];
  modelsError: string;
  /** null when the list failed to load / 加载失败时为 null */
  imageModels: ImageModelCatalog | null;
  templates: WorkflowTemplate[] | null;
  videoModels: VideoModelCatalog | null;
  catalogError: string;
}

type DebugMode = "node" | "from";
type Menu = { x: number; y: number } & ({ kind: "node"; id: string } | { kind: "pane" } | { kind: "edge"; id: string });

function fingerprint(name: string, def: FlowDefinition): string {
  return JSON.stringify([name.trim(), serialize(def)]);
}

function warningText(issue: FlowIssue | undefined): string {
  return issue ? issueText(issue) : "";
}

function download(name: string, text: string) {
  const url = URL.createObjectURL(new Blob([text], { type: "application/json" }));
  const link = document.createElement("a");
  link.href = url;
  link.download = `${name.trim() || "flow"}.json`;
  link.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

/** typing reports whether a key press goes to a text box, where the canvas's
 * shortcuts must not act. / typing 报告按键是否落在文本框中；此时画布快捷键不应生效。 */
function typing(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false;
  return target.isContentEditable || target.tagName === "INPUT" || target.tagName === "TEXTAREA" || target.tagName === "SELECT";
}

/** inputsUsedBy are the run inputs a node refers to. / inputsUsedBy 是节点引用的运行输入。 */
function inputsUsedBy(def: FlowDefinition, id: string): FlowInput[] {
  const node = def.nodes.find((n) => n.id === id);
  const names = new Set(templateRefs(JSON.stringify(node?.config ?? {})).refs.filter((r) => r.scope === "inputs").map((r) => r.field));
  return def.inputs.filter((i) => names.has(i.name));
}

function useNow(active: boolean): number {
  const [now, setNow] = React.useState(() => Date.now());
  React.useEffect(() => {
    if (!active) return;
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [active]);
  return now;
}

function Editor({ flow, models, modelsError, imageModels: initialImageModels, templates: initialTemplates, videoModels: initialVideoModels, catalogError }: EditorProps) {
  const router = useRouter();
  const reactFlow = useReactFlow();
  const hydrated = useHydrated();
  const [canvas, setCanvas] = React.useState<HTMLDivElement | null>(null);

  const [history, setHistory] = React.useState(() => createHistory(flow.definition));
  const def = history.present;
  const setDef = React.useCallback((next: FlowDefinition, options?: { key?: string; transient?: boolean }) => setHistory((h) => change(h, next, options)), []);
  const [name, setName] = React.useState(flow.name);
  const [version, setVersion] = React.useState(flow.version);
  const [saved, setSaved] = React.useState(() => fingerprint(flow.name, flow.definition));
  const [selection, setSelection] = React.useState<string[]>([]);
  const [selectedEdges, setSelectedEdges] = React.useState<string[]>([]);
  const [issues, setIssues] = React.useState<FlowIssue[]>([]);
  const [busy, setBusy] = React.useState<"save" | "run" | "debug" | null>(null);
  const [runOpen, setRunOpen] = React.useState(false);
  const [runErrors, setRunErrors] = React.useState<Record<string, string>>({});
  const [catalog, setCatalog] = React.useState<FlowCatalog>({ imageModels: initialImageModels, templates: initialTemplates, videoModels: initialVideoModels });
  const [guides, setGuides] = React.useState<Guide[]>([]);
  const [menu, setMenu] = React.useState<Menu | null>(null);
  const [finding, setFinding] = React.useState(false);
  const [shift, setShift] = React.useState(false);
  const [clipboard, setClipboard] = React.useState<{ fragment: Fragment; pastes: number } | null>(null);
  const canvasActive = React.useRef(false);
  const dirty = fingerprint(name, def) !== saved;

  // Debugging. 调试。
  const [vars, setVars] = React.useState<Variables>({});
  const [sessionRun, setSessionRun] = React.useState<Run | null>(null);
  const [lastSteps, setLastSteps] = React.useState<Record<string, { step: RunStep; runId: string }>>({});
  const [debugState, setDebugState] = React.useState<RunState | null>(null);
  const [debugAsk, setDebugAsk] = React.useState<{ mode: DebugMode; node: string; inputs: FlowInput[] } | null>(null);
  const [debugErrors, setDebugErrors] = React.useState<Record<string, string>>({});
  const [missing, setMissing] = React.useState<{ mode: DebugMode; node: string; built: BuiltRun; items: MissingValue[] } | null>(null);
  const [panelOpen, setPanelOpen] = React.useState(false);
  const [tab, setTab] = React.useState<"settings" | "last">("settings");
  // The runs absorbed this session, by id, and the follow of the debug run.
  // 本次会话吸收过的运行（按 id），以及对调试运行的跟随。
  const [runCache, setRunCache] = React.useState<Record<string, Run>>({});
  const [following, setFollowing] = React.useState<AbortController | null>(null);
  const debugging = busy === "debug" || (debugState !== null && !debugState.finished);
  const now = useNow(debugState !== null && !debugState.finished);

  // A selection can name nodes an undo took away.
  // 选择中可能有被撤销拿掉的节点。
  const liveSelection = React.useMemo(() => selection.filter((id) => def.nodes.some((n) => n.id === id)), [selection, def]);
  const selected = liveSelection.length === 1 ? liveSelection[0] : null;
  const setSelected = (id: string | null) => setSelection(id ? [id] : []);

  const warningsFor = React.useCallback(
    (from: FlowCatalog) => [...(models.length > 0 ? unavailableModels(def, models.map((m) => m.id)) : []), ...catalogWarnings(def, from)],
    [def, models]
  );
  const warnings = React.useMemo(() => warningsFor(catalog), [warningsFor, catalog]);
  // Why a run would show no result; unlike warnings these never block a run.
  // 运行为什么会没有结果；与 warnings 不同，它们从不阻止运行。
  const hints = React.useMemo(() => resultHints(def), [def]);
  // Server issues plus the ones the editor can see itself, such as an artifact
  // referenced where only an output may.
  // 服务端的问题，加上编辑器自己能看出的，例如在只有输出才能引用产物的地方引用了产物。
  const shownIssues = React.useMemo(() => mergeIssues(def, issues, artifactReferenceIssues(def)), [def, issues]);
  const issueCount = React.useMemo(() => {
    const counts: Record<string, number> = {};
    for (const issue of shownIssues) counts[issue.node] = (counts[issue.node] ?? 0) + 1;
    return counts;
  }, [shownIssues]);

  // Holding Shift with one node selected shows where its variables come from
  // and where they go. 选中一个节点时按住 Shift，显示其变量的来处与去处。
  const links = React.useMemo(() => (shift && selected ? variableLinks(def, selected) : null), [shift, selected, def]);
  const taken = React.useMemo(() => (debugState ? takenEdges(def, debugState.run.steps, debugState.nodes) : null), [def, debugState]);

  // The canvas measures each node once it renders and needs those sizes
  // back; everything else about a node comes from the definition.
  // 画布在节点渲染后测量其尺寸，并需要拿回这些尺寸；节点的其他一切都来自定义。
  const [measured, setMeasured] = React.useState<Record<string, { width: number; height: number }>>({});
  const nodes: FlowCanvasNode[] = React.useMemo(
    () =>
      def.nodes.map((node) => ({
        id: node.id,
        type: "flow" as const,
        position: node.position,
        selected: liveSelection.includes(node.id),
        deletable: node.type !== "input" && node.type !== "output",
        measured: measured[node.id],
        data: {
          node,
          definition: def,
          issues: issueCount[node.id] ?? 0,
          warning: warningText(warnings.find((w) => w.node === node.id) ?? hints.find((h) => h.node === node.id)),
          state: debugState?.nodes[node.id],
          reused: debugState?.run.steps.some((s) => s.nodeId === node.id && s.sourceRunId !== "") ?? false,
          toolbar: selected === node.id && !shift,
          highlight: links ? (node.id === selected ? "self" : links.uses.has(node.id) ? "uses" : links.usedBy.has(node.id) ? "usedBy" : "dim") : undefined,
        },
      })),
    [def, liveSelection, selected, issueCount, warnings, hints, measured, debugState, links, shift]
  );

  const edges: FlowCanvasEdge[] = React.useMemo(
    () =>
      toCanvasEdges(def).map((e) => ({
        id: e.id,
        type: "flow" as const,
        source: e.source,
        target: e.target,
        sourceHandle: e.sourceHandle,
        selected: selectedEdges.includes(e.id),
        animated: debugState?.nodes[e.target] === "running",
        data: { branch: e.sourceHandle === "true" || e.sourceHandle === "false" ? e.sourceHandle : undefined, taken: taken?.has(e.id), dim: links !== null },
      })),
    [def, selectedEdges, debugState, taken, links]
  );

  const boxes = React.useCallback(
    (except?: string): Box[] => def.nodes.filter((n) => n.id !== except).map((n) => ({ ...n.position, ...(measured[n.id] ?? NODE_SIZE) })),
    [def, measured]
  );

  function onNodesChange(changes: NodeChange<FlowCanvasNode>[]) {
    const sizes = changes.flatMap((c) => (c.type === "dimensions" && c.dimensions ? [[c.id, c.dimensions] as const] : []));
    if (sizes.length > 0) setMeasured((prev) => ({ ...prev, ...Object.fromEntries(sizes) }));
    const moves = changes.filter((c) => c.type === "position");
    let next = def;
    let dragging = false;
    let shownGuides: Guide[] = [];
    const removed: string[] = [];
    for (const c of changes) {
      if (c.type === "position") {
        if (c.dragging) dragging = true;
        if (c.position) {
          let position = c.position;
          // One node dragged alone snaps to the lines of the others.
          // 单独拖动一个节点时，吸附到其他节点的对齐线。
          if (c.dragging && moves.length === 1) {
            const snapped = snap({ ...position, ...(measured[c.id] ?? NODE_SIZE) }, boxes(c.id));
            position = { x: snapped.x, y: snapped.y };
            shownGuides = snapped.guides;
          }
          next = moveNode(next, c.id, position);
        }
      }
      if (c.type === "remove") removed.push(c.id);
    }
    const selects = changes.filter((c) => c.type === "select");
    if (selects.length > 0 || removed.length > 0) {
      setSelection((current) => {
        let s = current.filter((id) => !removed.includes(id));
        for (const c of selects) s = c.selected ? [...s.filter((id) => id !== c.id), c.id] : s.filter((id) => id !== c.id);
        return s;
      });
    }
    if (moves.length > 0) setGuides(dragging ? shownGuides : []);
    if (removed.length > 0) next = removeNodes(next, removed);
    if (next !== def) setDef(next, dragging ? { transient: true } : undefined);
  }

  function onEdgesChange(changes: EdgeChange<FlowCanvasEdge>[]) {
    const removed = changes.filter((c) => c.type === "remove").map((c) => c.id);
    if (removed.length > 0) setDef(removeEdges(def, removed));
    setSelectedEdges((current) => {
      let next = current.filter((id) => !removed.includes(id));
      for (const c of changes) {
        if (c.type !== "select") continue;
        next = c.selected ? [...next.filter((id) => id !== c.id), c.id] : next.filter((id) => id !== c.id);
      }
      return next;
    });
  }

  function onDragStop() {
    setHistory(settle);
    setGuides([]);
  }

  function onConnect(connection: Connection) {
    const result = connect(def, connection.source, connection.target, connection.sourceHandle ?? null);
    if (!result.ok) {
      toast.error(result.reason);
      return;
    }
    setDef(result.def);
    if (result.output) toast.success(`已在输出节点添加结果字段「${result.output}」。`);
  }

  /** defaults are the models a new node starts with: the last LLM's model,
   * and the first image and video models when there is no deployment default.
   * defaults 是新节点的初始模型：最后一个 LLM 节点的模型，以及没有部署默认值时的第一个图像与
   * 视频模型。 */
  function defaults(): [string, string, string] {
    const model = [...def.nodes].reverse().map((n) => (n.type === "llm" ? llmConfig(n).model : "")).find((m) => m !== "") ?? models[0]?.id ?? "";
    const imageModel = catalog.imageModels && !catalog.imageModels.defaultAvailable ? (catalog.imageModels.models[0]?.id ?? "") : "";
    const videoModel = catalog.videoModels?.models[0]?.id ?? "";
    return [model, imageModel, videoModel];
  }

  // add places a node of type centred on the screen point at, where it was
  // dropped. Clicked from the palette, it goes at the canvas centre, or at the
  // nearest spot there that no node covers.
  // add 把 type 类型的节点居中放在拖放处的屏幕坐标 at。从节点栏点击时放在画布中心，
  // 或中心附近最近的无节点覆盖处。
  function add(type: NodeType, at?: { x: number; y: number }) {
    const half = { x: NODE_SIZE.width / 2, y: NODE_SIZE.height / 2 };
    let position: { x: number; y: number };
    if (at) {
      const point = reactFlow.screenToFlowPosition(at);
      position = { x: point.x - half.x, y: point.y - half.y };
    } else {
      const box = canvas?.getBoundingClientRect();
      const center = box ? reactFlow.screenToFlowPosition({ x: box.left + box.width / 2, y: box.top + box.height / 2 }) : { x: 0, y: 0 };
      position = freePosition(boxes(), { x: center.x - half.x, y: center.y - half.y });
    }
    const added = addNode(def, type, position, ...defaults());
    setDef(added.def);
    setSelected(added.id);
  }

  function append(from: string, handle: string | null, type: NodeType) {
    const source = def.nodes.find((n) => n.id === from);
    if (!source) return;
    const size = measured[from] ?? NODE_SIZE;
    const desired = { x: source.position.x + size.width + 80, y: source.position.y + (handle === "false" ? size.height + 40 : 0) };
    const result = appendAfter(def, from, handle, type, freePosition(boxes(), desired), ...defaults());
    if ("error" in result) {
      toast.error(result.error);
      return;
    }
    setDef(result.def);
    setSelected(result.id);
  }

  function insert(edge: string, type: NodeType) {
    const e = def.edges.find((x) => edgeId(x) === edge);
    const from = def.nodes.find((n) => n.id === e?.from);
    const to = def.nodes.find((n) => n.id === e?.to);
    if (!from || !to) return;
    const desired = { x: Math.round((from.position.x + to.position.x) / 2), y: Math.round((from.position.y + to.position.y) / 2) };
    const result = insertOnEdge(def, edge, type, freePosition(boxes(), desired), ...defaults());
    if ("error" in result) {
      toast.error(result.error);
      return;
    }
    setDef(result.def);
    setSelected(result.id);
  }

  function copy(ids: string[] = liveSelection) {
    const fragment = copyNodes(def, ids);
    if (fragment.nodes.length === 0) {
      if (ids.length > 0) toast.error("输入、输出节点不能复制。");
      return;
    }
    setClipboard({ fragment, pastes: 0 });
    toast.success(`已复制 ${fragment.nodes.length} 个节点`);
  }

  /** paste puts the copy down again: each time a step further from the
   * original, or with its top-left corner at a point of the canvas.
   * paste 再次放下复制的内容：每次比上一次多偏移一步，或使其左上角位于画布上的某一点。 */
  function paste(at?: { x: number; y: number }) {
    const held = clipboard;
    if (!held) return;
    let offset: { x: number; y: number };
    if (at) {
      const point = reactFlow.screenToFlowPosition(at);
      offset = { x: point.x - Math.min(...held.fragment.nodes.map((n) => n.position.x)), y: point.y - Math.min(...held.fragment.nodes.map((n) => n.position.y)) };
    } else {
      const pastes = held.pastes + 1;
      setClipboard({ ...held, pastes });
      offset = { x: PASTE_STEP * pastes, y: PASTE_STEP * pastes };
    }
    const result = pasteNodes(def, held.fragment, offset);
    setDef(result.def);
    setSelection(result.ids);
  }

  function duplicate(ids: string[] = liveSelection) {
    const fragment = copyNodes(def, ids);
    if (fragment.nodes.length === 0) {
      if (ids.length > 0) toast.error("输入、输出节点不能创建副本。");
      return;
    }
    const result = pasteNodes(def, fragment, { x: PASTE_STEP, y: PASTE_STEP });
    setDef(result.def);
    setSelection(result.ids);
  }

  function removeSelected(ids: string[] = liveSelection) {
    const removable = ids.filter((id) => {
      const type = def.nodes.find((n) => n.id === id)?.type;
      return type !== "input" && type !== "output";
    });
    if (removable.length === 0) return;
    setDef(removeNodes(def, removable));
    setSelection((current) => current.filter((id) => !removable.includes(id)));
  }

  function arrange() {
    setDef(layout(def, measured));
    requestAnimationFrame(() => void reactFlow.fitView({ padding: 0.2, maxZoom: 1, duration: 300 }));
  }

  function goTo(id: string) {
    const node = def.nodes.find((n) => n.id === id);
    if (!node) return;
    const size = measured[id] ?? NODE_SIZE;
    setSelected(id);
    setFinding(false);
    void reactFlow.setCenter(node.position.x + size.width / 2, node.position.y + size.height / 2, { zoom: Math.max(reactFlow.getZoom(), 0.8), duration: 300 });
  }

  function draggedType(event: React.DragEvent): NodeType | null {
    const type = event.dataTransfer.getData(NODE_DRAG_TYPE);
    return (EDITABLE_TYPES as readonly string[]).includes(type) ? (type as NodeType) : null;
  }

  function onDragOver(event: React.DragEvent) {
    if (!event.dataTransfer.types.includes(NODE_DRAG_TYPE)) return;
    event.preventDefault();
    event.dataTransfer.dropEffect = "copy";
  }

  function onDrop(event: React.DragEvent) {
    const type = draggedType(event);
    if (!type) return;
    event.preventDefault();
    add(type, { x: event.clientX, y: event.clientY });
  }

  async function save(): Promise<boolean> {
    if (name.trim() === "") {
      toast.error("请填写编排名称。");
      return false;
    }
    setBusy("save");
    const result = await studioCall("PATCH", `flows/${flow.id}`, { name: name.trim(), definition: serialize(def), base_version: version }, parseFlow);
    setBusy(null);
    if (!result.ok) {
      if (result.code === "invalid_flow" && result.issues.length > 0) {
        setIssues(result.issues);
        toast.error(`编排有 ${result.issues.length} 个问题，已在画布上标出。`);
      } else {
        toast.error(failureText(result.code));
      }
      return false;
    }
    setIssues([]);
    setSaved(fingerprint(name, def));
    toast.success(result.data.version !== version ? `已保存为第 ${result.data.version} 版` : "已保存");
    setVersion(result.data.version);
    return true;
  }

  /** refreshCatalog reads the catalogs again, so a template unpublished since
   * the page loaded is caught before a run; a list that cannot be read keeps
   * what the editor had.
   * refreshCatalog 重新读取目录，这样页面加载后被取消发布的模板能在运行前被发现；读不到的
   * 列表保留编辑器已有的内容。 */
  async function refreshCatalog(): Promise<FlowCatalog> {
    const [imageModels, templates, videoModels] = await Promise.all([
      studioCall("GET", "image-models", undefined, parseImageModels),
      studioCall("GET", "workflow-templates", undefined, parseWorkflowTemplates),
      studioCall("GET", "video-models", undefined, parseVideoModels),
    ]);
    const next: FlowCatalog = {
      imageModels: imageModels.ok ? imageModels.data : catalog.imageModels,
      templates: templates.ok ? templates.data : catalog.templates,
      videoModels: videoModels.ok ? videoModels.data : catalog.videoModels,
    };
    setCatalog(next);
    return next;
  }

  async function openRun() {
    if (dirty && !(await save())) return;
    const blocked = warningsFor(await refreshCatalog());
    if (blocked.length > 0) {
      toast.error("有节点暂时无法运行（模型或模板不可用、必填项未设置），请先处理。");
      setSelected(blocked[0].node);
      return;
    }
    setRunErrors({});
    setRunOpen(true);
  }

  /** unavailable reports a refusal for models or templates that cannot run
   * now, marking the nodes. / unavailable 处理因模型或模板当前不可用而被拒绝的情况，并标出节点。 */
  function unavailable(code: string, refused: FlowIssue[]): boolean {
    if ((code === "model_unavailable" || code === "template_unavailable" || code === "image_generation_unavailable" || code === "image_reference_unsupported" || code === "video_generation_unavailable") && refused.length > 0) {
      setIssues(refused);
      toast.error("有节点的模型或模板当前不可用，或设置不被模型接受，已在画布上标出。");
      return true;
    }
    return false;
  }

  async function startRun(built: BuiltRun) {
    setBusy("run");
    const result = await startFlowRun(flow.id, built);
    setBusy(null);
    if (result.ok) {
      router.push(`/flows/${flow.id}/runs/${result.data.id}`);
      return;
    }
    if (result.code === "invalid_inputs") {
      setRunErrors(serverInputErrors(result.issues));
      return;
    }
    if (unavailable(result.code, result.issues)) {
      setRunOpen(false);
      return;
    }
    setRunErrors({ "": failureText(result.code) });
  }

  // ---- debugging / 调试 ----

  /** absorb takes in a finished run: its values for the variable panel and the
   * next debug runs, and each node's step for the "上次运行" tab.
   * absorb 吸收一次已结束的运行：其取值用于变量面板与之后的调试运行，各节点的步骤用于「上次
   * 运行」标签。 */
  const absorb = React.useCallback((run: Run) => {
    setRunCache((cache) => ({ ...cache, [run.id]: run }));
    setVars((v) => absorbRun(v, run));
    setSessionRun(run);
    setLastSteps((prev) => {
      const next = { ...prev };
      for (const step of run.steps) {
        // A value taken over is not a run of the node; keep the one that was.
        // 沿用的取值不是该节点的一次运行；保留真正运行过的那次。
        if (step.sourceRunId !== "" && next[step.nodeId]) continue;
        next[step.nodeId] = { step, runId: run.id };
      }
      return next;
    });
  }, []);

  // The latest run, debug runs included, seeds the session.
  // 最近的一次运行（含调试运行）作为会话的起点。
  React.useEffect(() => {
    let gone = false;
    void (async () => {
      const page = await studioCall("GET", `flows/${flow.id}/runs?limit=1&debug=true`, undefined, parseRunPage);
      if (gone || !page.ok || page.data.runs.length === 0 || page.data.runs[0].status === "running") return;
      const full = await studioCall("GET", `runs/${page.data.runs[0].id}`, undefined, parseRun);
      if (!gone && full.ok) absorb(full.data);
    })();
    return () => {
      gone = true;
    };
  }, [flow.id, absorb]);
  // A new follow, or leaving the editor, ends the previous one.
  // 新的跟随或离开编辑器会结束之前的跟随。
  React.useEffect(() => () => following?.abort(), [following]);

  /** knownVars are the session's values that still fit the definition: nodes
   * that exist, fields their type has. / knownVars 是仍与定义相符的会话取值：存在的节点、其类型
   * 具有的字段。 */
  function knownVars(from: Variables): Variables {
    const out: Variables = {};
    for (const node of def.nodes) {
      if (!from[node.id]) continue;
      const fields = new Set(nodeFields(node));
      const kept = Object.fromEntries(Object.entries(from[node.id]).filter(([field]) => fields.has(field)));
      if (Object.keys(kept).length > 0) out[node.id] = kept;
    }
    return out;
  }

  /** sessionInputs are the inputs to reuse from the session's latest run, or
   * null when the member must give them.
   * sessionInputs 是从会话最近一次运行沿用的输入；需要成员填写时为 null。 */
  function sessionInputs(needed: FlowInput[]): BuiltRun | null {
    if (needed.length === 0) return { inputs: {}, files: {} };
    if (!sessionRun) return null;
    const built = buildRunInputs(needed, initialFormValues(needed, sessionRun.inputs, sessionRun.id));
    return built.ok ? { inputs: built.inputs, files: built.files } : null;
  }

  async function debug(mode: DebugMode, node: string) {
    const target = def.nodes.find((n) => n.id === node);
    if (!target || target.type === "input" || target.type === "output") {
      toast.error("输入、输出节点不能单独调试。");
      return;
    }
    if (debugging) return;
    setMenu(null);
    // Running on from a node uses the saved version; a node alone can run the draft.
    // 从某节点开始运行使用已保存的版本；单独运行一个节点可以运行草稿。
    if (mode === "from" && dirty && !(await save())) return;
    const needed = mode === "node" ? inputsUsedBy(def, node) : def.inputs;
    const built = sessionInputs(needed);
    if (!built) {
      setDebugErrors({});
      setDebugAsk({ mode, node, inputs: needed });
      return;
    }
    await startDebug(mode, node, built, vars);
  }

  async function startDebug(mode: DebugMode, node: string, built: BuiltRun, from: Variables) {
    const executes = executedBy(def, mode, node);
    const known = knownVars(from);
    const needed = mode === "node" ? variableLinks(def, node).uses : new Set(def.nodes.map((n) => n.id).filter((id) => !executes.has(id)));
    const sourceRunId = sessionRun ? sourceFor(known, needed, sessionRun.id) : "";
    const source = runCache[sourceRunId]?.steps ?? [];
    const values = Object.fromEntries(Object.entries(handValues(known, source, executes)).filter(([id]) => needed.has(id)));
    const request = debugRequest({ mode, node, inputs: built.inputs, sourceRunId, values, draft: mode === "node" && dirty ? serialize(def) : undefined });
    setBusy("debug");
    const result = await studioCall("POST", `flows/${flow.id}/runs/start`, runStartBody(built, undefined, request.definition ? { partial: request.partial, definition: request.definition } : { partial: request.partial }), parseRun);
    setBusy(null);
    if (result.ok) {
      setDebugAsk(null);
      setMissing(null);
      setSelected(node);
      setTab("last");
      follow(result.data, node);
      return;
    }
    if (result.code === "missing_values" || result.code === "value_truncated") {
      const items = missingValues(def, result.issues);
      if (items.length > 0) {
        setDebugAsk(null);
        setMissing({ mode, node, built, items });
        return;
      }
    }
    if (result.code === "invalid_inputs") {
      setDebugErrors(serverInputErrors(result.issues));
      setDebugAsk({ mode, node, inputs: mode === "node" ? inputsUsedBy(def, node) : def.inputs });
      return;
    }
    setDebugAsk(null);
    if (result.code === "invalid_flow" && result.issues.length > 0) {
      setIssues(result.issues);
      toast.error(`还有 ${result.issues.length} 个问题需要先修正，已在画布上标出。`);
      return;
    }
    if (unavailable(result.code, result.issues)) return;
    toast.error(failureText(result.code));
  }

  function follow(run: Run, node: string) {
    const controller = new AbortController();
    setFollowing(controller);
    setDebugState(initialRunState(run));
    void followRun(run, controller.signal, setDebugState).then(async () => {
      if (controller.signal.aborted) return;
      const full = await studioCall("GET", `runs/${run.id}`, undefined, parseRun);
      if (controller.signal.aborted || !full.ok) return;
      absorb(full.data);
      setDebugState((s) => (s ? { ...s, run: full.data, nodes: { ...s.nodes, ...Object.fromEntries(full.data.steps.map((st) => [st.nodeId, st.status])) }, finished: true } : s));
      const label = def.nodes.find((n) => n.id === node)?.label || node;
      if (full.data.status === "succeeded") toast.success(`「${label}」调试完成`);
      else if (full.data.status === "failed") toast.error(`调试失败：${runErrorText(full.data.errorCode)}`);
    });
  }

  async function stopDebug() {
    if (!debugState) return;
    const result = await studioCall("POST", `runs/${debugState.run.id}/cancel`);
    if (!result.ok) toast.error(failureText(result.code));
  }

  function fillMissing(values: { node: string; field: string; value: string }[]) {
    if (!missing) return;
    let next = vars;
    for (const v of values) next = putVariable(next, v.node, v.field, v.value);
    setVars(next);
    void startDebug(missing.mode, missing.node, missing.built, next);
  }

  const inputValues = React.useMemo(() => {
    const inputs: Record<string, string> = {};
    for (const [key, value] of Object.entries(sessionRun?.inputs ?? {})) if (typeof value === "string" || typeof value === "number" || typeof value === "boolean") inputs[key] = String(value);
    return inputs;
  }, [sessionRun]);
  const previews = React.useMemo(() => ({ ...valueMap(vars), inputs: inputValues }), [vars, inputValues]);

  const actions: EditorActions = {
    append,
    insert,
    debug: (node, mode) => void debug(mode, node),
    duplicate: (node) => duplicate([node]),
    remove: (node) => removeSelected([node]),
    debugging,
  };

  async function duplicateFlow() {
    const result = await studioCall("POST", "flows", { name: `${name.trim() || flow.name} 副本`, definition: serialize(def) }, parseFlow);
    if (!result.ok) {
      toast.error(result.code === "invalid_flow" ? "当前编排有错误，请先修正再复制。" : failureText(result.code));
      return;
    }
    router.push(`/flows/${result.data.id}`);
  }

  async function remove() {
    if (!window.confirm(`删除编排「${flow.name}」？它的所有版本与运行记录也会一并删除。`)) return;
    const result = await studioCall("DELETE", `flows/${flow.id}`);
    if (!result.ok) {
      toast.error(failureText(result.code));
      return;
    }
    setSaved(fingerprint(name, def) + "deleted");
    router.push("/flows");
    router.refresh();
  }

  // ---- shortcuts / 快捷键 ----
  // Shortcuts do not act while typing, except ⌘S. ⌘C, ⌘V, ⌘D and ⌘K act only
  // when the canvas was the last place clicked, so the browser keeps them
  // elsewhere. 键入时快捷键不生效（⌘S 除外）。⌘C、⌘V、⌘D、⌘K 只在最后一次点击落在画布上时
  // 生效，其他地方仍归浏览器。
  function onKey(event: KeyboardEvent) {
    const mod = event.metaKey || event.ctrlKey;
    const key = event.key.toLowerCase();
    if (mod && key === "s") {
      event.preventDefault();
      void save();
      return;
    }
    if (typing(event.target) || runOpen || debugAsk || missing) return;
    if (event.key === "Shift") setShift(true);
    if (mod && key === "z") {
      event.preventDefault();
      setHistory(event.shiftKey ? redo : undo);
      return;
    }
    if (event.ctrlKey && !event.metaKey && key === "y") {
      event.preventDefault();
      setHistory(redo);
      return;
    }
    if (mod && event.shiftKey && key === "o") {
      event.preventDefault();
      arrange();
      return;
    }
    if (event.code === "Digit1" && (mod || event.shiftKey) && !(mod && event.shiftKey)) {
      event.preventDefault();
      if (mod) void reactFlow.fitView({ padding: 0.2, maxZoom: 1, duration: 200 });
      else void reactFlow.zoomTo(1, { duration: 200 });
      return;
    }
    if (!canvasActive.current || !mod) return;
    if (key === "c") copy();
    else if (key === "v") paste();
    else if (key === "d") {
      event.preventDefault();
      duplicate();
    } else if (key === "k") {
      event.preventDefault();
      setFinding(true);
    }
  }
  const keyRef = React.useRef(onKey);
  React.useEffect(() => {
    keyRef.current = onKey;
  });
  React.useEffect(() => {
    const down = (event: KeyboardEvent) => keyRef.current(event);
    const up = (event: KeyboardEvent) => {
      if (event.key === "Shift") setShift(false);
    };
    const blur = () => setShift(false);
    window.addEventListener("keydown", down);
    window.addEventListener("keyup", up);
    window.addEventListener("blur", blur);
    return () => {
      window.removeEventListener("keydown", down);
      window.removeEventListener("keyup", up);
      window.removeEventListener("blur", blur);
    };
  }, []);
  React.useEffect(() => {
    const pointer = (event: PointerEvent) => {
      canvasActive.current = canvas?.contains(event.target as Node) ?? false;
    };
    document.addEventListener("pointerdown", pointer, true);
    return () => document.removeEventListener("pointerdown", pointer, true);
  }, [canvas]);
  React.useEffect(() => {
    if (!dirty) return;
    function onLeave(event: BeforeUnloadEvent) {
      event.preventDefault();
    }
    window.addEventListener("beforeunload", onLeave);
    return () => window.removeEventListener("beforeunload", onLeave);
  }, [dirty]);

  function menuItems(m: Menu): MenuItem[] {
    if (m.kind === "node") {
      const node = def.nodes.find((n) => n.id === m.id);
      const fixed = node?.type === "input" || node?.type === "output";
      const many = liveSelection.length > 1 && liveSelection.includes(m.id);
      const ids = many ? liveSelection : [m.id];
      return [
        { kind: "item", label: "调试此节点", icon: <PlayIcon />, disabled: fixed || many || debugging, onClick: () => void debug("node", m.id) },
        { kind: "item", label: "从此处运行", icon: <FastForwardIcon />, disabled: fixed || many || debugging, onClick: () => void debug("from", m.id) },
        { kind: "separator" },
        { kind: "item", label: many ? `复制所选 ${ids.length} 个节点` : "复制", icon: <CopyIcon />, shortcut: "⌘C", onClick: () => copy(ids) },
        { kind: "item", label: "创建副本", icon: <CopyPlusIcon />, shortcut: "⌘D", disabled: fixed && !many, onClick: () => duplicate(ids) },
        { kind: "separator" },
        { kind: "item", label: many ? "删除所选节点" : "删除", icon: <Trash2Icon />, danger: true, disabled: fixed && !many, onClick: () => removeSelected(ids) },
      ];
    }
    if (m.kind === "edge") {
      return [
        { kind: "label", label: "在中间插入节点" },
        ...EDITABLE_TYPES.map((type): MenuItem => ({ kind: "item", label: NODE_KIND[type].label, icon: NODE_KIND[type].icon, onClick: () => insert(m.id, type) })),
        { kind: "separator" },
        { kind: "item", label: "删除连线", icon: <Trash2Icon />, danger: true, onClick: () => setDef(removeEdges(def, [m.id])) },
      ];
    }
    return [
      { kind: "item", label: "粘贴到这里", icon: <ClipboardPasteIcon />, shortcut: "⌘V", disabled: !clipboard, onClick: () => paste({ x: m.x, y: m.y }) },
      { kind: "separator" },
      { kind: "label", label: "添加节点" },
      ...EDITABLE_TYPES.map((type): MenuItem => ({ kind: "item", label: NODE_KIND[type].label, icon: NODE_KIND[type].icon, onClick: () => add(type, { x: m.x, y: m.y }) })),
      { kind: "separator" },
      { kind: "item", label: "自动排布", icon: <NetworkIcon />, shortcut: "⌘⇧O", onClick: arrange },
      { kind: "item", label: "适应画布", icon: <MaximizeIcon />, shortcut: "⌘1", onClick: () => void reactFlow.fitView({ padding: 0.2, maxZoom: 1, duration: 200 }) },
      { kind: "item", label: "查找节点", icon: <SearchIcon />, shortcut: "⌘K", onClick: () => setFinding(true) },
    ];
  }

  const selectedIssues = selected ? shownIssues.filter((issue) => issue.node === selected) : [];
  const selectedWarnings = selected ? warnings.filter((issue) => issue.node === selected) : [];
  const flowIssues = shownIssues.filter((issue) => !issue.node || !def.nodes.some((n) => n.id === issue.node));
  const label = (id: string) => def.nodes.find((n) => n.id === id)?.label || id;
  const selectedNode = selected ? def.nodes.find((n) => n.id === selected) : undefined;
  const liveStep = selected ? debugState?.run.steps.find((s) => s.nodeId === selected) : undefined;
  const last = selected ? (liveStep && debugState ? { step: liveStep, runId: debugState.run.id } : lastSteps[selected]) : undefined;
  const selectedRunning = selected ? debugState?.nodes[selected] === "running" : false;
  const hasLast = Boolean(last) || selectedRunning;

  return (
    <EditorActionsContext.Provider value={actions}>
      <VariableValues.Provider value={previews}>
        <div className="flex min-h-0 flex-1 flex-col">
          <header className="flex h-14 shrink-0 items-center gap-2 border-b px-3">
            <Link href="/flows" aria-label="返回编排列表" className="inline-flex size-8 items-center justify-center rounded-lg text-muted-foreground hover:bg-muted hover:text-foreground">
              <ArrowLeftIcon className="size-4" />
            </Link>
            <input value={name} maxLength={200} aria-label="编排名称" onChange={(event) => setName(event.target.value)}
              className="h-8 min-w-0 max-w-xs flex-1 rounded-md bg-transparent px-2 font-heading text-[15px] font-medium outline-none hover:bg-muted focus-visible:bg-muted" />
            <span className="shrink-0 rounded bg-muted px-1.5 py-0.5 text-xs text-muted-foreground">第 {version} 版</span>
            {dirty ? <span className="shrink-0 text-xs text-amber-600 max-sm:hidden">未保存</span> : null}
            <div className="flex-1" />
            <Button variant="ghost" size="icon" aria-label="撤销" title="撤销（⌘Z / Ctrl+Z）" disabled={history.past.length === 0 && history.base === null} onClick={() => setHistory(undo)}>
              <Undo2Icon />
            </Button>
            <Button variant="ghost" size="icon" aria-label="重做" title="重做（⇧⌘Z / Ctrl+Y）" disabled={history.future.length === 0} onClick={() => setHistory(redo)}>
              <Redo2Icon />
            </Button>
            <Link href={`/flows/${flow.id}/runs`} className="inline-flex h-8 items-center gap-1.5 rounded-lg px-2.5 text-sm text-muted-foreground hover:bg-muted hover:text-foreground">
              <HistoryIcon className="size-4" />
              <span className="max-sm:hidden">运行记录</span>
            </Link>
            <Button variant="outline" disabled={busy !== null} onClick={() => void save()} title="保存（⌘S / Ctrl+S）">
              <SaveIcon />
              <span className="max-sm:hidden">{busy === "save" ? "保存中…" : "保存"}</span>
            </Button>
            <Button disabled={busy !== null} onClick={() => void openRun()}>
              <PlayIcon />
              运行
            </Button>
            <DropdownMenu>
              <DropdownMenuTrigger render={<Button variant="ghost" size="icon" aria-label="更多操作" />}>
                <EllipsisIcon />
              </DropdownMenuTrigger>
              <DropdownMenuContent side="bottom" align="end" className="w-40">
                <DropdownMenuItem onClick={() => download(name, flowFile(name.trim() || flow.name, serialize(def)))}>
                  <DownloadIcon />
                  导出 JSON
                </DropdownMenuItem>
                <DropdownMenuItem onClick={() => void duplicateFlow()}>
                  <CopyIcon />
                  复制编排
                </DropdownMenuItem>
                <DropdownMenuSeparator />
                <DropdownMenuItem variant="destructive" onClick={() => void remove()}>
                  <Trash2Icon />
                  删除编排
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          </header>

          <div className="flex min-h-0 flex-1 max-md:flex-col">
            <nav aria-label="添加节点" className="flex shrink-0 gap-1 overflow-auto border-b p-2 md:w-28 md:flex-col md:border-r md:border-b-0">
              {EDITABLE_TYPES.map((type) => (
                <button key={type} type="button" onClick={() => add(type)} title={`添加${NODE_KIND[type].label}节点（点击或拖到画布）`} aria-label={`添加${NODE_KIND[type].label}节点`}
                  draggable
                  onDragStart={(event) => {
                    event.dataTransfer.setData(NODE_DRAG_TYPE, type);
                    event.dataTransfer.effectAllowed = "copy";
                  }}
                  className="flex cursor-grab items-center gap-2 whitespace-nowrap rounded-lg px-2 py-1.5 text-xs hover:bg-muted active:cursor-grabbing md:flex-col md:gap-1 md:py-2">
                  <span className={cn("inline-flex size-7 items-center justify-center rounded-md [&_svg]:size-4", NODE_KIND[type].tint)}>{NODE_KIND[type].icon}</span>
                  {NODE_KIND[type].label}
                </button>
              ))}
            </nav>

            <aside aria-label="配置" className="flex shrink-0 flex-col overflow-hidden border-t max-md:order-last max-md:max-h-[45%] md:w-80 md:border-t-0 md:border-r">
              {selectedNode ? (
                <>
                  {selectedNode.type !== "input" && selectedNode.type !== "output" ? (
                    <div role="tablist" aria-label="节点面板" className="flex shrink-0 items-center gap-1 border-b px-3 pt-2">
                      {(["settings", "last"] as const).map((t) => (
                        <button key={t} type="button" role="tab" aria-selected={tab === t} disabled={t === "last" && !hasLast} onClick={() => setTab(t)}
                          className={cn("-mb-px border-b-2 px-2 pb-1.5 text-xs disabled:opacity-40", tab === t ? "border-foreground font-medium" : "border-transparent text-muted-foreground hover:text-foreground")}>
                          {t === "settings" ? "设置" : "上次运行"}
                        </button>
                      ))}
                      <div className="flex-1" />
                      <Button variant="ghost" size="xs" disabled={debugging} title="单独运行这个节点，上游取值沿用上次运行" onClick={() => void debug("node", selectedNode.id)}>
                        <PlayIcon />
                        调试
                      </Button>
                      <Button variant="ghost" size="xs" disabled={debugging} title="运行这个节点及其后的全部节点（会先保存）" onClick={() => void debug("from", selectedNode.id)}>
                        <FastForwardIcon />
                        从此处运行
                      </Button>
                    </div>
                  ) : null}
                  <div className="min-h-0 flex-1 overflow-y-auto">
                    {tab === "last" && hasLast && selectedNode.type !== "input" && selectedNode.type !== "output" ? (
                      <div className="grid gap-3 p-4 text-sm">
                        <NodeDetail runId={last?.runId ?? debugState?.run.id ?? ""} nodeType={selectedNode.type} fileInputs={stepFileInputs(def, selectedNode.id)} fileNames={{}}
                          label={label(selectedNode.id)} kind={NODE_KIND[selectedNode.type].label} step={last?.step} live={debugState?.live[selectedNode.id]}
                          started={debugState?.started[selectedNode.id]} running={selectedRunning} now={now} />
                        {last ? (
                          <Link href={`/flows/${flow.id}/runs/${last.runId}`} className="inline-flex items-center gap-1 text-xs text-muted-foreground hover:text-foreground hover:underline">
                            <ExternalLinkIcon className="size-3.5" />
                            在运行详情中查看
                          </Link>
                        ) : null}
                      </div>
                    ) : (
                      <NodeInspector
                        def={def}
                        nodeId={selectedNode.id}
                        models={models}
                        catalog={catalog}
                        issues={selectedIssues}
                        warnings={selectedWarnings}
                        hints={hints.filter((hint) => hint.node === selected)}
                        onChange={(next) => setDef(next, { key: `inspector:${selectedNode.id}` })}
                        onDelete={(id) => removeSelected([id])}
                      />
                    )}
                  </div>
                </>
              ) : (
                <div className="min-h-0 flex-1 overflow-y-auto">
                  <Overview def={def} issues={shownIssues} flowIssues={flowIssues} warnings={[...warnings, ...hints]} modelsError={modelsError} catalogError={catalogError}
                    selectedCount={liveSelection.length} onSelect={setSelected} />
                </div>
              )}
            </aside>

            <div className="flex min-h-0 min-w-0 flex-1 flex-col">
              <div ref={setCanvas} onDragOver={onDragOver} onDrop={onDrop} className="relative min-h-[320px] min-w-0 flex-1">
                {hydrated ? (
                  <ReactFlow<FlowCanvasNode, FlowCanvasEdge>
                    nodes={nodes}
                    edges={edges}
                    nodeTypes={FLOW_NODE_TYPES}
                    edgeTypes={FLOW_EDGE_TYPES}
                    onNodesChange={onNodesChange}
                    onEdgesChange={onEdgesChange}
                    onConnect={onConnect}
                    onNodeDragStop={onDragStop}
                    onSelectionDragStop={onDragStop}
                    onPaneClick={() => {
                      setSelection([]);
                      setMenu(null);
                    }}
                    onNodeContextMenu={(event, node) => {
                      event.preventDefault();
                      if (!liveSelection.includes(node.id)) setSelected(node.id);
                      setMenu({ kind: "node", id: node.id, x: event.clientX, y: event.clientY });
                    }}
                    onEdgeContextMenu={(event, edge) => {
                      event.preventDefault();
                      setMenu({ kind: "edge", id: edge.id, x: event.clientX, y: event.clientY });
                    }}
                    onPaneContextMenu={(event) => {
                      event.preventDefault();
                      setMenu({ kind: "pane", x: event.clientX, y: event.clientY });
                    }}
                    deleteKeyCode={["Backspace", "Delete"]}
                    colorMode="system"
                    ariaLabelConfig={ARIA_LABELS}
                    fitView
                    fitViewOptions={{ maxZoom: 1, padding: 0.2 }}
                    minZoom={0.2}
                    proOptions={{ hideAttribution: true }}
                  >
                    <Background gap={20} />
                    <Controls showInteractive={false}>
                      <ControlButton onClick={arrange} title="自动排布（⌘⇧O）" aria-label="自动排布">
                        <NetworkIcon />
                      </ControlButton>
                      <ControlButton onClick={() => setFinding(true)} title="查找节点（⌘K）" aria-label="查找节点">
                        <SearchIcon />
                      </ControlButton>
                    </Controls>
                    <MiniMap pannable zoomable className="max-md:!hidden" />
                    <ViewportPortal>
                      {guides.map((guide, i) => (
                        <div key={i} aria-hidden className="pointer-events-none absolute border-sky-500/70"
                          style={guide.axis === "x"
                            ? { left: guide.at, top: -100000, height: 200000, borderLeftWidth: 1, borderStyle: "dashed" }
                            : { top: guide.at, left: -100000, width: 200000, borderTopWidth: 1, borderStyle: "dashed" }} />
                      ))}
                    </ViewportPortal>
                  </ReactFlow>
                ) : null}
                {finding ? <FindNodes find={(query) => findNodes(def, query, (type) => NODE_KIND[type].label)} onPick={goTo} onClose={() => setFinding(false)} /> : null}
                {shift && selected ? (
                  <div className="pointer-events-none absolute top-3 left-3 z-10 flex items-center gap-3 rounded-lg border bg-background/90 px-2.5 py-1 text-[11px] shadow-sm">
                    <span className="flex items-center gap-1"><span className="size-2 rounded-full bg-sky-500" />取用的变量</span>
                    <span className="flex items-center gap-1"><span className="size-2 rounded-full bg-violet-500" />使用它的节点</span>
                  </div>
                ) : null}
                {debugState ? (
                  <div className="absolute bottom-3 left-1/2 z-10 flex -translate-x-1/2 items-center gap-2 rounded-full border bg-background px-3 py-1 text-xs shadow-md">
                    <StatusBadge status={debugState.finished ? debugState.run.status : "running"} />
                    <span className="max-w-48 truncate">
                      {debugState.run.mode === "from" ? "从" : "调试"}「{label(debugState.run.targetNode)}」{debugState.run.mode === "from" ? "运行" : ""}
                    </span>
                    {!debugState.finished ? (
                      <Button variant="ghost" size="xs" onClick={() => void stopDebug()}>
                        <SquareIcon />
                        停止
                      </Button>
                    ) : (
                      <Link href={`/flows/${flow.id}/runs/${debugState.run.id}`} className="inline-flex items-center gap-1 text-muted-foreground hover:text-foreground hover:underline">
                        <ExternalLinkIcon className="size-3.5" />
                        详情
                      </Link>
                    )}
                    {debugState.finished ? (
                      <button type="button" aria-label="收起运行状态" className="inline-flex size-5 items-center justify-center rounded text-muted-foreground hover:bg-muted hover:text-foreground" onClick={() => setDebugState(null)}>
                        <XIcon className="size-3.5" />
                      </button>
                    ) : null}
                  </div>
                ) : null}
              </div>
              <VariablePanel
                vars={knownVars(vars)}
                label={label}
                open={panelOpen}
                onToggle={() => setPanelOpen((o) => !o)}
                onEdit={(node, field, value) => setVars((v) => editVariable(v, node, field, value))}
                onRestore={(node, field) => setVars((v) => restoreVariable(v, node, field))}
                onRestoreAll={() => setVars(restoreAll)}
                onSelect={goTo}
              />
            </div>
          </div>

          {menu ? <ContextMenu x={menu.x} y={menu.y} items={menuItems(menu)} onClose={() => setMenu(null)} /> : null}

          {runOpen ? (
            <RunForm inputs={def.inputs} busy={busy === "run"} serverErrors={runErrors} onSubmit={(built) => void startRun(built)} onClose={() => setRunOpen(false)} />
          ) : null}

          {debugAsk ? (
            <RunForm inputs={debugAsk.inputs} previous={sessionRun?.inputs} previousRunId={sessionRun?.id} busy={busy === "debug"} serverErrors={debugErrors}
              title={debugAsk.mode === "node" ? `调试「${label(debugAsk.node)}」` : `从「${label(debugAsk.node)}」运行`}
              note={debugAsk.mode === "node" ? "只需要这个节点用到的输入。" : undefined}
              onSubmit={(built) => void startDebug(debugAsk.mode, debugAsk.node, built, vars)} onClose={() => setDebugAsk(null)} />
          ) : null}

          {missing ? (
            <MissingValuesDialog missing={missing.items} vars={vars} label={label} onSubmit={fillMissing}
              onRunUpstream={(node) => {
                setMissing(null);
                void debug("node", node);
              }}
              onClose={() => setMissing(null)} />
          ) : null}
        </div>
      </VariableValues.Provider>
    </EditorActionsContext.Provider>
  );
}

function Overview({
  def,
  issues,
  flowIssues,
  warnings,
  modelsError,
  catalogError,
  selectedCount,
  onSelect,
}: {
  def: FlowDefinition;
  issues: FlowIssue[];
  flowIssues: FlowIssue[];
  warnings: FlowIssue[];
  modelsError: string;
  catalogError: string;
  selectedCount: number;
  onSelect: (id: string) => void;
}) {
  const label = (id: string) => def.nodes.find((n) => n.id === id)?.label || id;
  return (
    <div className="grid gap-4 p-4 text-sm">
      <div>
        <p className="font-medium">编排概览</p>
        <p className="mt-1 text-muted-foreground">
          {def.nodes.length} 个节点，{def.edges.length} 条连线，{def.inputs.length} 个输入，{def.outputs.length} 个结果字段。
        </p>
        {selectedCount > 1 ? <p className="mt-1 text-muted-foreground">已选中 {selectedCount} 个节点：可以一起拖动、复制（⌘C）、创建副本（⌘D）或删除。</p> : null}
      </div>
      {modelsError ? <p className="text-xs text-amber-600">模型列表加载失败：{modelsError}</p> : null}
      {catalogError ? <p className="text-xs text-amber-600">{catalogError}。</p> : null}
      {issues.length > 0 ? (
        <div className="grid gap-1.5">
          <p className="font-medium text-destructive">发现 {issues.length} 个问题</p>
          <ul className="grid gap-1">
            {flowIssues.map((issue, i) => (
              <li key={`f${i}`} className="text-xs text-destructive">{issueText(issue)}</li>
            ))}
            {issues.filter((issue) => !flowIssues.includes(issue)).map((issue, i) => (
              <li key={i}>
                <button type="button" onClick={() => onSelect(issue.node)} className="text-left text-xs text-destructive hover:underline">
                  {label(issue.node)}：{issueText(issue)}
                </button>
              </li>
            ))}
          </ul>
        </div>
      ) : null}
      {warnings.length > 0 ? (
        <div className="grid gap-1">
          {warnings.map((warning, i) => (
            <button key={`${warning.node}:${warning.code}:${i}`} type="button" onClick={() => onSelect(warning.node)} className="flex items-center gap-1.5 text-left text-xs text-amber-600 hover:underline">
              <TriangleAlertIcon className="size-3.5 shrink-0" />
              {label(warning.node)}：{issueText(warning)}
            </button>
          ))}
        </div>
      ) : null}
      <div className="grid gap-1.5 text-xs text-muted-foreground">
        <p>从左侧添加节点，从节点右侧的圆点拖到另一个节点即可连线；也可以点节点右侧或连线中间的「+」接着添加。</p>
        <p>选中节点后在这里编辑；选中节点或连线后按 Delete 删除。按住 Shift 拖动可框选，⌘ / Ctrl 点击可多选。</p>
        <p>在提示词里键入 {"{{"} 或 /，或点「插入变量」，引用输入或上游节点的结果；标红的变量无效。</p>
        <p>选中节点后点「调试」单独运行它（未保存的修改也可以），或「从此处运行」运行它及其后的节点；上游取值沿用上次运行，可在底部「变量」面板修改。调试运行默认不出现在运行记录里。</p>
        <p>图像生成与 ComfyUI 模板产出的图片或文件，只能在输出节点的结果字段里整个引用。</p>
        <p>快捷键：⌘S 保存，⌘Z / ⇧⌘Z 撤销与重做，⌘C / ⌘V / ⌘D 复制、粘贴与创建副本，⌘⇧O 自动排布，⌘1 适应画布，⇧1 缩放到 100%，⌘K 查找节点；按住 Shift 查看选中节点的变量依赖；右键打开菜单。Windows 与 Linux 上用 Ctrl 代替 ⌘。</p>
      </div>
    </div>
  );
}
