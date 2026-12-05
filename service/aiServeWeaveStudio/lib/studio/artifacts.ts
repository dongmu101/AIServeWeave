import { isFileInput, type FileValue, type FlowDefinition, type NodeType } from "./flows.ts";
import { templateRefs, type TemplateRef } from "./flow-template.ts";

/**
 * Artifacts (images and files) that image_generation and comfyui_template
 * nodes produce. A run records only the public artifact id; the bytes come
 * from the BFF's download route. Whether an output is an artifact is decided
 * from the definition the run ran, never from the shape of the value.
 *
 * image_generation 与 comfyui_template 节点产出的产物（图片与文件）。运行只记录公开的
 * 产物 id；字节来自 BFF 的下载路由。一个输出是不是产物，由运行所用的定义决定，而不是由
 * 值的形状决定。
 *
 * An image or file input of a run is an artifact too: the file the run was
 * started with, stored under the run and downloaded the same way.
 * 运行的 image 或 file 输入同样是产物：运行启动时收到的文件，存放在该运行之下，下载方式
 * 相同。
 */

export type ArtifactKind = "image" | "video" | "file";

export interface ArtifactItem {
  id: string;
  filename: string;
  kind: ArtifactKind;
}

/** ArtifactShape is how an artifact output is shown: "image" is one artifact
 * id of a picture, "video" one of a video, "file" one artifact id of a file
 * of any kind (its name is looked up in the run's input files), "list" a
 * JSON array of artifacts.
 * ArtifactShape 是产物输出的展示形式："image" 是一张图片的一个产物 id，"video" 是一段视频的
 * 一个产物 id，"file" 是任意文件的一个产物 id（其文件名到运行的输入文件里查），"list" 是产物
 * 组成的 JSON 数组。 */
export type ArtifactShape = "image" | "video" | "file" | "list";

/** FileShape is an ArtifactShape that names exactly one file.
 * FileShape 是恰好指向一个文件的 ArtifactShape。 */
export type FileShape = Exclude<ArtifactShape, "list">;

export const RUN_ID_PATTERN = /^frn_[A-Za-z0-9_-]{1,36}$/;
export const ARTIFACT_ID_PATTERN = /^[A-Za-z0-9_-]{1,128}$/;

const KINDS: ArtifactKind[] = ["image", "video", "file"];

/** artifactFieldShape is how field of a node of type is shown when it names
 * an artifact, or null when it is plain text.
 * artifactFieldShape 在 type 类型节点的 field 指向产物时给出其展示形式，纯文本时为 null。 */
export function artifactFieldShape(type: NodeType | string, field: string): ArtifactShape | null {
  if (type === "image_generation") return field === "image" ? "image" : null;
  if (type === "comfyui_template") return field === "image" ? "image" : field === "artifacts" ? "list" : null;
  if (type === "video_generation") return field === "video" ? "video" : field === "last_frame" ? "image" : null;
  return null;
}

/** refArtifactShape is how the value of ref is shown when it names an
 * artifact in def — an image or file input, or an artifact field of a node —
 * or null when it is plain text or names nothing.
 *
 * refArtifactShape 在 ref 指向 def 中的产物时给出其值的展示形式——image 或 file 输入，或节点
 * 的产物字段；纯文本或不指向任何东西时为 null。 */
export function refArtifactShape(def: FlowDefinition, ref: TemplateRef): ArtifactShape | null {
  if (ref.scope === "inputs") {
    const input = def.inputs.find((i) => i.name === ref.field);
    if (!input || !isFileInput(input)) return null;
    return input.type === "image" ? "image" : "file";
  }
  const node = def.nodes.find((n) => n.id === ref.scope);
  return node ? artifactFieldShape(node.type, ref.field) : null;
}

/** refFileShape is the same for a reference that names exactly one file: an
 * image or file input, or a node field that names one file (an image, a
 * video, a last frame). Only such a reference may be the whole of a ComfyUI
 * template's file input; a node's `artifacts` list may not.
 *
 * refFileShape 对恰好指向一个文件的引用给出同样的结果：image 或 file 输入，或指向单个文件的
 * 节点字段（图片、视频、尾帧）。只有这样的引用才能作为 ComfyUI 模板文件型输入的全部内容；节点
 * 的 artifacts 列表不行。 */
export function refFileShape(def: FlowDefinition, ref: TemplateRef): FileShape | null {
  const shape = refArtifactShape(def, ref);
  return shape === "list" ? null : shape;
}

/** refIsImage reports whether ref names exactly one image: an image input,
 * or a node's image or last_frame. Only such a reference may fill a video
 * node's image slot.
 *
 * refIsImage 报告 ref 是否恰好指向一张图片：image 输入，或节点的 image 或 last_frame。只有
 * 这样的引用才能填入视频节点的图片槽位。 */
export function refIsImage(def: FlowDefinition, ref: TemplateRef): boolean {
  return refArtifactShape(def, ref) === "image";
}

/** artifactOutputs maps each result field whose ref is the sole reference to
 * an artifact — a node's artifact field or a file input — to how it is shown.
 *
 * artifactOutputs 把「ref 是对某个产物的唯一引用」——节点的产物字段或文件输入——的每个结果
 * 字段映射到其展示形式。 */
export function artifactOutputs(def: FlowDefinition): Record<string, ArtifactShape> {
  const out: Record<string, ArtifactShape> = {};
  for (const output of def.outputs) {
    const { refs, sole } = templateRefs(output.ref);
    if (!sole) continue;
    const shape = refArtifactShape(def, refs[0]);
    if (shape) out[output.name] = shape;
  }
  return out;
}

/** stepFileInputs maps each input of a comfyui_template node that is bound to
 * exactly one file to how that file is shown, so a node's detail can show
 * the file where its input would otherwise be an artifact id.
 *
 * stepFileInputs 把 comfyui_template 节点中绑定到恰好一个文件的每个输入映射到该文件的展示
 * 形式，节点详情因此能在输入原本只是产物 id 的地方展示文件。 */
export function stepFileInputs(def: FlowDefinition, nodeId: string): Record<string, FileShape> {
  const node = def.nodes.find((n) => n.id === nodeId);
  if (node?.type === "video_generation") {
    // A video node's image slots are recorded under these step input keys.
    // 视频节点的图片槽位以这些步骤输入键记录。
    const out: Record<string, FileShape> = { first_frame: "image", last_frame: "image" };
    const refs = Array.isArray(node.config?.reference_images) ? node.config.reference_images : [];
    refs.forEach((_, i) => (out[`reference_images.${i}`] = "image"));
    return out;
  }
  if (node?.type === "image_generation") {
    // An image node's reference images are recorded like a video node's.
    // 图像节点的参考图与视频节点的一样记录。
    const out: Record<string, FileShape> = {};
    const refs = Array.isArray(node.config?.reference_images) ? node.config.reference_images : [];
    refs.forEach((_, i) => (out[`reference_images.${i}`] = "image"));
    return out;
  }
  const inputs = node?.type === "comfyui_template" && typeof node.config?.inputs === "object" && node.config.inputs !== null ? node.config.inputs : {};
  const out: Record<string, FileShape> = {};
  for (const [name, value] of Object.entries(inputs)) {
    if (typeof value !== "string") continue;
    const { refs, sole } = templateRefs(value);
    const shape = sole ? refFileShape(def, refs[0]) : null;
    if (shape) out[name] = shape;
  }
  return out;
}

/** parseFileValue reads the FileValue a run records for an image or file
 * input, or null for anything else.
 * parseFileValue 读取运行为 image 或 file 输入记录的 FileValue，其他内容返回 null。 */
export function parseFileValue(value: unknown): FileValue | null {
  if (typeof value !== "object" || value === null || Array.isArray(value)) return null;
  const source = value as Record<string, unknown>;
  if (typeof source.artifact_id !== "string" || !ARTIFACT_ID_PATTERN.test(source.artifact_id)) return null;
  return { artifactId: source.artifact_id, filename: typeof source.filename === "string" ? source.filename : "" };
}

export interface RunInputFile {
  name: string;
  label: string;
  type: "image" | "file";
  file: FileValue;
}

/** runInputFiles lists the files a run was started with, in the order the
 * definition declares its inputs.
 * runInputFiles 按定义声明输入的顺序，列出运行启动时收到的文件。 */
export function runInputFiles(def: FlowDefinition, inputs: Record<string, unknown>): RunInputFile[] {
  const out: RunInputFile[] = [];
  for (const input of def.inputs) {
    if (input.type !== "image" && input.type !== "file") continue;
    const file = parseFileValue(inputs[input.name]);
    if (file) out.push({ name: input.name, label: input.label || input.name, type: input.type, file });
  }
  return out;
}

const IMAGE_EXTENSIONS = ["png", "jpg", "jpeg", "webp", "gif", "bmp"];
const VIDEO_EXTENSIONS = ["mp4", "webm", "mov"];

/** kindOfFilename guesses how a file is shown from its extension.
 * kindOfFilename 按扩展名推断文件的展示方式。 */
export function kindOfFilename(filename: string): ArtifactKind {
  const dot = filename.lastIndexOf(".");
  const ext = dot < 0 ? "" : filename.slice(dot + 1).toLowerCase();
  if (IMAGE_EXTENSIONS.includes(ext)) return "image";
  if (VIDEO_EXTENSIONS.includes(ext)) return "video";
  return "file";
}

/** downloadFailureText is what a failed artifact download says. A 404 is the
 * retention sweep: stored objects are kept for a limited time.
 * downloadFailureText 是产物下载失败时的提示。404 是保留期清理：存放的对象只保留一段时间。 */
export function downloadFailureText(status: number): string {
  if (status === 404) return "这个文件已不存在，可能超过保留期被清理了。";
  if (status === 401) return "登录已过期，请重新登录。";
  return "下载失败，请稍后重试。";
}

/** PreviewFailure is what an image or a video that would not load says, and
 * whether loading it again may help.
 * PreviewFailure 是加载不出来的图片或视频要说明的内容，以及再加载一次是否可能有用。 */
export type PreviewFailure = { text: string; retry: boolean };

/** PREVIEW_RETRY_DELAYS_MS are the waits before a preview that failed for a
 * passing reason is loaded again on its own; after the last one it offers a
 * button instead.
 * PREVIEW_RETRY_DELAYS_MS 是因暂时原因加载失败的预览自动重新加载前的等待；用完之后改为
 * 提供按钮。 */
export const PREVIEW_RETRY_DELAYS_MS = [1000, 2000, 4000];

/** previewFailure explains a preview that would not load, from the status a
 * request for its bytes got (0 when there was no answer). Only a 404 means
 * the file is gone; a busy or unreachable server is worth another try; a
 * file that is there but would not render is offered as a download.
 *
 * previewFailure 依据请求其字节得到的状态码（没有应答为 0）说明预览为何加载不出来。只有
 * 404 表示文件已不在；服务端繁忙或不可达时值得再试；文件还在却显示不了时，引导下载。 */
export function previewFailure(status: number, kind: "image" | "video"): PreviewFailure {
  const noun = kind === "image" ? "图片" : "视频";
  if (status === 404) return { text: `${noun}已不存在，可能超过保留期被清理。`, retry: false };
  if (status === 401) return { text: `登录已过期，请重新登录后查看${noun}。`, retry: false };
  if (status >= 200 && status < 300) {
    return { text: kind === "image" ? "这张图片无法在这里显示，请下载查看。" : "视频无法在这里播放，请下载后观看。", retry: false };
  }
  if (status === 0 || status === 408 || status === 429 || status >= 500) return { text: `${noun}暂时加载不出来，请稍后重试。`, retry: true };
  return { text: `${noun}无法加载。`, retry: false };
}

/** previewURL is src for the attempt-th load of a preview. A later attempt
 * has its own address, so the browser asks again instead of reusing a
 * failure.
 * previewURL 是预览第 attempt 次加载所用的地址。之后的尝试使用各自的地址，使浏览器重新
 * 请求，而不是沿用一次失败。 */
export function previewURL(src: string, attempt: number): string {
  return attempt === 0 ? src : `${src}?attempt=${attempt}`;
}

/** parseArtifactList reads an `artifacts` value: a JSON array of
 * {"artifact_id","filename","kind"}. It returns null for anything else, so
 * the caller can show the raw text instead. An unknown kind is treated as a
 * plain file.
 *
 * parseArtifactList 读取 `artifacts` 的值：由 {"artifact_id","filename","kind"} 组成的
 * JSON 数组。其他任何内容返回 null，调用方可改为展示原文。未知的 kind 当作普通文件。 */
export function parseArtifactList(value: string): ArtifactItem[] | null {
  let parsed: unknown;
  try {
    parsed = JSON.parse(value);
  } catch {
    return null;
  }
  if (!Array.isArray(parsed)) return null;
  const out: ArtifactItem[] = [];
  for (const entry of parsed) {
    if (typeof entry !== "object" || entry === null) return null;
    const source = entry as Record<string, unknown>;
    if (typeof source.artifact_id !== "string" || !ARTIFACT_ID_PATTERN.test(source.artifact_id)) return null;
    const filename = typeof source.filename === "string" ? source.filename : "";
    const kind = KINDS.find((k) => k === source.kind) ?? "file";
    out.push({ id: source.artifact_id, filename, kind });
  }
  return out;
}

/** artifactURL is where the browser fetches an artifact of a run from, or ""
 * when either id is not one the BFF would accept.
 *
 * artifactURL 是浏览器获取某次运行的产物的地址；任一 id 不是 BFF 会接受的形式时为空串。 */
export function artifactURL(runId: string, artifactId: string): string {
  if (!RUN_ID_PATTERN.test(runId) || !ARTIFACT_ID_PATTERN.test(artifactId)) return "";
  return `/api/studio/runs/${runId}/artifacts/${artifactId}`;
}

/** downloadName is the file name a download of an artifact is offered under.
 * downloadName 是产物下载时提供的文件名。 */
export function downloadName(item: Pick<ArtifactItem, "id" | "filename">): string {
  return item.filename.trim() || item.id;
}

const PASSED_HEADERS = ["content-type", "content-length", "content-disposition"] as const;

/** artifactResponseHeaders is the header set the BFF answers a download
 * with: the Gateway's type, length and disposition, plus the headers that
 * make the bytes inert in the browser. A length is passed only when the body
 * was not re-encoded on the way, since the two would then disagree.
 *
 * artifactResponseHeaders 是 BFF 应答下载时的头集合：Gateway 给出的类型、长度与
 * disposition，加上让这些字节在浏览器中保持惰性的头。只有响应体在途中没有被重新编码时
 * 才传递长度，否则两者会不一致。 */
export function artifactResponseHeaders(upstream: Headers): Headers {
  const out = new Headers();
  const encoded = (upstream.get("content-encoding") ?? "identity").toLowerCase() !== "identity";
  for (const name of PASSED_HEADERS) {
    if (name === "content-length" && encoded) continue;
    const value = upstream.get(name);
    if (value !== null) out.set(name, value);
  }
  if (!out.has("content-type")) out.set("content-type", "application/octet-stream");
  // Never inline: an <img> still renders an attachment, a navigation downloads it.
  // 绝不内联：<img> 仍能渲染 attachment，直接打开则是下载。
  if (!out.has("content-disposition")) out.set("content-disposition", "attachment");
  out.set("X-Content-Type-Options", "nosniff");
  out.set("Content-Security-Policy", "sandbox");
  out.set("Cache-Control", "private, no-store");
  return out;
}
