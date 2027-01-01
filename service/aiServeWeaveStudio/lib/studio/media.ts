import { UNPRICED, type VideoModel } from "./flow-catalog.ts";
import { formatCredits } from "./credits.ts";
import { maxVideoDuration, type VideoProfile, type VideoUse } from "./video-profile.ts";
import { ARTIFACT_ID_PATTERN, RUN_ID_PATTERN } from "./artifacts.ts";
import {
  MAX_IMAGE_REFERENCE_BYTES, MAX_IMAGE_REFERENCE_IMAGES, MAX_REFERENCE_AUDIOS, MAX_REFERENCE_IMAGES, MAX_REFERENCE_VIDEOS, VIDEO_OUTPUT_FORMATS, VIDEO_RATIOS, VIDEO_RESOLUTIONS,
  flowErrorText, isReferenceLink, parseRun, runErrorText, type FlowIssue, type Run,
} from "./flows.ts";

/**
 * The media pages' logic: what the image and video forms hold, how they turn
 * into a POST /studio/v1/generations request and into the JSON a user may
 * edit instead, what a video is expected to cost, and how a generation run
 * reads back as a history entry. Everything here is pure.
 *
 * 媒体页的逻辑：图像与视频表单的内容、它们如何变成 POST /studio/v1/generations 请求以及可供
 * 用户改写的 JSON、一段视频预计的花费，以及一次生成运行如何读回为历史条目。这里全部是纯函数。
 */

export type MediaKind = "image" | "video";

// ---- image / 图像 ----

/** IMAGE_RESOLUTIONS are the long sides a size is built from.
 * IMAGE_RESOLUTIONS 是构成尺寸的长边。 */
export const IMAGE_RESOLUTIONS = ["1k", "2k", "4k"] as const;
export const IMAGE_RATIOS = ["1:1", "16:9", "9:16", "4:3", "3:4", "3:2", "2:3", "21:9"] as const;
export const MAX_IMAGE_COUNT = 4;

const LONG_SIDE: Record<(typeof IMAGE_RESOLUTIONS)[number], number> = { "1k": 1024, "2k": 2048, "4k": 4096 };

export interface ImageForm {
  /** "" is the deployment's own image generation / "" 表示部署默认的图像生成 */
  model: string;
  prompt: string;
  /** "<width>x<height>", "" leaves it to the model; exact for the deployment
   * default, only a hint to an image model
   * 「<宽>x<高>」，"" 表示由模型决定；对部署默认是精确尺寸，对图像模型只是提示 */
  size: string;
  count: number;
}

export function newImageForm(): ImageForm {
  return { model: "", prompt: "", size: "", count: 1 };
}

/** imageSize is the "<width>x<height>" of a resolution and an aspect ratio:
 * the long side of the resolution, the short side rounded to a multiple of 8.
 * imageSize 是分辨率与宽高比对应的「<宽>x<高>」：长边取分辨率，短边按 8 取整。 */
export function imageSize(resolution: (typeof IMAGE_RESOLUTIONS)[number], ratio: string): string {
  const [w, h] = ratio.split(":").map(Number);
  const long = LONG_SIDE[resolution];
  const short = Math.max(8, Math.round((long * Math.min(w, h)) / Math.max(w, h) / 8) * 8);
  return w >= h ? `${long}x${short}` : `${short}x${long}`;
}

/** sizeParts reads a size back as the picker's resolution and ratio, or null
 * when it is none of the picker's sizes.
 * sizeParts 把尺寸读回为选择器中的分辨率与宽高比；不是选择器中的尺寸时返回 null。 */
export function sizeParts(size: string): { resolution: (typeof IMAGE_RESOLUTIONS)[number]; ratio: (typeof IMAGE_RATIOS)[number] } | null {
  for (const resolution of IMAGE_RESOLUTIONS) {
    for (const ratio of IMAGE_RATIOS) {
      if (imageSize(resolution, ratio) === size) return { resolution, ratio };
    }
  }
  return null;
}

/** isSize reports whether a size has the form the Gateway takes.
 * isSize 报告尺寸是否是 Gateway 接受的形式。 */
export function isSize(size: string): boolean {
  return /^[1-9][0-9]{0,4}x[1-9][0-9]{0,4}$/.test(size);
}

export interface ImageParams {
  model?: string;
  prompt: string;
  size?: string;
  count?: number;
}

export function imageParams(form: ImageForm): ImageParams {
  const out: ImageParams = { prompt: form.prompt };
  if (form.model !== "") out.model = form.model;
  // An image model takes the size as a hint; the deployment default exactly.
  // 图像模型把尺寸当作提示；部署默认按尺寸精确输出。
  if (form.size !== "") out.size = form.size;
  if (form.count !== 1) out.count = form.count;
  return out;
}

// ---- video / 视频 ----

export interface VideoForm {
  model: string;
  prompt: string;
  /** seconds, or -1 for the model to choose / 秒数，-1 表示由模型决定 */
  duration: number;
  resolution: (typeof VIDEO_RESOLUTIONS)[number];
  ratio: (typeof VIDEO_RATIOS)[number];
  generateAudio: boolean;
  watermark: boolean;
  outputFormat: (typeof VIDEO_OUTPUT_FORMATS)[number];
  /** linked references (http(s) URLs or Ark asset:// ids), sent as they are
   * 链接形式的参考（http(s) URL 或方舟 asset:// id），原样发送 */
  imageLinks: string[];
  videoLinks: string[];
  audioLinks: string[];
}

/** VIDEO_DURATION bounds the form's slider; the JSON view takes any value
 * the Gateway takes.
 * VIDEO_DURATION 限制表单滑块的范围；JSON 视图接受 Gateway 接受的任何值。 */
export const VIDEO_DURATION = { min: 2, max: 30, initial: 5 } as const;

export function newVideoForm(): VideoForm {
  return { model: "", prompt: "", duration: VIDEO_DURATION.initial, resolution: "720p", ratio: "16:9", generateAudio: true, watermark: false, outputFormat: "mp4", imageLinks: [], videoLinks: [], audioLinks: [] };
}

export interface VideoParams {
  model: string;
  prompt: string;
  resolution?: string;
  ratio?: string;
  duration?: number;
  generate_audio?: boolean;
  watermark?: boolean;
  output_format?: string;
  reference_image_urls?: string[];
  reference_video_urls?: string[];
  reference_audio_urls?: string[];
}

/** VIDEO_LINK_PARAMS pairs each list of links in the form with its parameter.
 * VIDEO_LINK_PARAMS 把表单中的每组链接与其参数对应起来。 */
export const VIDEO_LINK_PARAMS = [
  ["imageLinks", "reference_image_urls"],
  ["videoLinks", "reference_video_urls"],
  ["audioLinks", "reference_audio_urls"],
] as const;

export function videoParams(form: VideoForm): VideoParams {
  const out: VideoParams = {
    model: form.model, prompt: form.prompt, resolution: form.resolution, ratio: form.ratio, duration: form.duration,
    generate_audio: form.generateAudio, watermark: form.watermark, output_format: form.outputFormat,
  };
  // Links are sent only when there are some, to keep the JSON short.
  // 只有在有链接时才发送，让 JSON 保持简短。
  for (const [key, param] of VIDEO_LINK_PARAMS) if (form[key].length > 0) out[param] = form[key];
  return out;
}

/** VideoSources are the form's settings and images of one video.
 * VideoSources 是一段视频的表单设置与图片。 */
export interface VideoSources {
  form: VideoForm;
  slots: VideoSlots;
}

/** fitVideo is what of a form is sent to a model with profile: settings it
 * cannot honour take the nearest value it can, and frames, references and
 * audio it does not take are left out. The form itself keeps them for the
 * next model. Without a profile everything is sent.
 *
 * fitVideo 是表单中实际发送给带 profile 的模型的部分：模型无法满足的设置取它能满足的最接近
 * 的值，它不接受的首尾帧、参考与音频不发送。表单本身保留它们，供换到下一个模型时使用。没有
 * profile 时全部发送。 */
export function fitVideo({ form, slots }: VideoSources, profile: VideoProfile | undefined): VideoSources {
  if (!profile) return { form, slots };
  const referenced = profile.maxReferences > 0;
  const videoLinks = referenced ? form.videoLinks : [];
  const ratio = profile.ratios.length === 0 ? "adaptive" : profile.ratios.includes(form.ratio) ? form.ratio : profile.ratios[0];
  const auto = form.duration < 1 && profile.autoDuration;
  const duration = form.duration < 1 ? profile.defaultDuration : form.duration;
  return {
    form: {
      ...form,
      resolution: (profile.resolutions.includes(form.resolution) ? form.resolution : profile.resolutions[0]) as VideoForm["resolution"],
      ratio: ratio as VideoForm["ratio"],
      duration: auto ? -1 : Math.min(Math.max(duration, profile.minDuration), maxVideoDuration(profile, videoLinks.length)),
      generateAudio: form.generateAudio || !profile.audioOptional,
      outputFormat: "mp4",
      imageLinks: referenced ? form.imageLinks : [],
      videoLinks,
      audioLinks: profile.maxAudios > 0 ? form.audioLinks : [],
    },
    slots: {
      firstFrame: profile.firstFrame === "" ? null : slots.firstFrame,
      lastFrame: profile.lastFrame ? slots.lastFrame : null,
      refs: referenced ? slots.refs : [],
    },
  };
}

/** videoUse reads a form as the settings videoProblem checks.
 * videoUse 把表单读作 videoProblem 检查的设置。 */
export function videoUse({ form, slots }: VideoSources): VideoUse {
  return {
    resolution: form.resolution, ratio: form.ratio, duration: form.duration, generateAudio: form.generateAudio, outputFormat: form.outputFormat,
    firstFrame: slots.firstFrame !== null, lastFrame: slots.lastFrame !== null, images: slots.refs.length,
    imageLinks: form.imageLinks, videoLinks: form.videoLinks, audioLinks: form.audioLinks,
  };
}

/** The output sizes of Volcengine Ark's Seedance models, by resolution and
 * ratio: what a video's tokens are counted from.
 * 火山方舟 Seedance 模型按分辨率与宽高比的输出尺寸：视频的 token 数据此计算。 */
const VIDEO_SIZES: Record<string, Record<string, [number, number]>> = {
  "480p": { "16:9": [864, 480], "4:3": [736, 544], "1:1": [640, 640], "3:4": [544, 736], "9:16": [480, 864], "21:9": [960, 416] },
  "720p": { "16:9": [1248, 704], "4:3": [1120, 832], "1:1": [960, 960], "3:4": [832, 1120], "9:16": [704, 1248], "21:9": [1504, 640] },
  "1080p": { "16:9": [1920, 1088], "4:3": [1664, 1248], "1:1": [1440, 1440], "3:4": [1248, 1664], "9:16": [1088, 1920], "21:9": [2176, 928] },
};
const VIDEO_FPS = 24;

/** videoSize is the size a video comes out at; an "adaptive" ratio follows
 * the first frame, so it is estimated as 16:9, and 4k as twice 1080p.
 * videoSize 是视频的输出尺寸；「adaptive」跟随首帧，按 16:9 估算；4k 按 1080p 的两倍估算。 */
export function videoSize(resolution: string, ratio: string): [number, number] | null {
  const shape = ratio === "adaptive" || ratio === "" ? "16:9" : ratio;
  const size = VIDEO_SIZES[resolution === "4k" ? "1080p" : resolution]?.[shape];
  if (!size) return null;
  return resolution === "4k" ? [size[0] * 2, size[1] * 2] : size;
}

/** Cost is what a generation is expected to cost: nothing (the tenant's own
 * key, or not charged), an estimate in credits (atLeast when the input adds
 * to it), nothing because no price is set, or not known beforehand.
 * Cost 是一次生成预计的花费：不扣费（租户自己的 Key 或本来不计费）、按美元估算（输入还会
 * 增加花费时带 atLeast）、因未设置单价而不扣费，或事先无法得知。 */
export type Cost =
  | { kind: "free"; reason: "own_key" | "not_billed" }
  | { kind: "estimate"; credits: number; atLeast?: true }
  | { kind: "by_length" }
  | { kind: "unpriced" }
  | { kind: "unknown" };

/** videoCost estimates a video at the tenant's price: by the second at its
 * resolution for a node's model, which also counts the seconds of reference
 * videos; else by width × height × 24 × seconds / 1024 output tokens. source
 * is whose Ark key pays for a model not listed.
 *
 * videoCost 按租户的单价估算一段视频：节点的模型按其分辨率的秒数计，参考视频的秒数也计入；
 * 其他按宽 × 高 × 24 × 秒数 / 1024 个输出 token 计。source 说明不在列表中的模型由谁的方舟
 * Key 付费。 */
export function videoCost(form: Pick<VideoForm, "duration" | "resolution" | "ratio" | "videoLinks">, model: VideoModel | undefined, source: "tenant" | "platform" | ""): Cost {
  if ((model?.source ?? source) === "tenant") return { kind: "free", reason: "own_key" };
  if (model?.unit === "second") {
    const price = model.secondMicroPerM?.[form.resolution];
    if (price === undefined) return { kind: "unpriced" };
    if (form.duration < 1) return { kind: "by_length" };
    return { kind: "estimate", credits: (form.duration * price) / 1e12, ...(form.videoLinks.length > 0 ? { atLeast: true as const } : {}) };
  }
  if (model?.outputMicroPerM === undefined) return { kind: "unknown" };
  if (form.duration < 1) return { kind: "by_length" };
  const size = videoSize(form.resolution, form.ratio);
  if (!size) return { kind: "unknown" };
  const tokens = (size[0] * size[1] * VIDEO_FPS * form.duration) / 1024;
  return { kind: "estimate", credits: (tokens * model.outputMicroPerM) / 1e12 };
}

/** costText is the run button's price, "" when nothing can be said.
 * costText 是运行按钮上的价格，说不出时为 ""。 */
export function costText(cost: Cost): string {
  switch (cost.kind) {
    case "estimate":
      return `${cost.atLeast ? "至少" : "≈"} ${formatCredits(cost.credits)} 点`;
    case "unpriced":
      return UNPRICED;
    case "by_length":
      return "按实际时长计";
    case "free":
      return cost.reason === "own_key" ? "自有 Key，不扣费" : "不扣费";
    default:
      return "";
  }
}

// ---- JSON view / JSON 视图 ----

export function formToJSON(params: ImageParams | VideoParams): string {
  return JSON.stringify(params, null, 2);
}

export type ParsedForm<F> = { ok: true; form: F } | { ok: false; error: string };

type Fields = Record<string, (value: unknown) => boolean>;

const isText = (v: unknown) => typeof v === "string";
const isBool = (v: unknown) => typeof v === "boolean";
const isInt = (v: unknown) => typeof v === "number" && Number.isInteger(v);
const isLinks = (max: number) => (v: unknown) => Array.isArray(v) && v.length <= max && v.every((link) => typeof link === "string" && isReferenceLink(link));

const IMAGE_FIELDS: Fields = {
  model: isText,
  prompt: isText,
  size: (v) => isText(v) && isSize(v as string),
  count: (v) => isInt(v) && (v as number) >= 1 && (v as number) <= MAX_IMAGE_COUNT,
};

const VIDEO_FIELDS: Fields = {
  model: isText,
  prompt: isText,
  resolution: (v) => (VIDEO_RESOLUTIONS as readonly unknown[]).includes(v),
  ratio: (v) => (VIDEO_RATIOS as readonly unknown[]).includes(v),
  duration: (v) => isInt(v) && ((v as number) === -1 || (v as number) >= 1),
  generate_audio: isBool,
  watermark: isBool,
  output_format: (v) => (VIDEO_OUTPUT_FORMATS as readonly unknown[]).includes(v),
  reference_image_urls: isLinks(MAX_REFERENCE_IMAGES),
  reference_video_urls: isLinks(MAX_REFERENCE_VIDEOS),
  reference_audio_urls: isLinks(MAX_REFERENCE_AUDIOS),
};

const FIELD_HINT: Record<string, string> = {
  size: "size 须形如 1024x576",
  count: `count 须是 1 到 ${MAX_IMAGE_COUNT} 的整数`,
  resolution: `resolution 须是 ${VIDEO_RESOLUTIONS.join("、")} 之一`,
  ratio: `ratio 须是 ${VIDEO_RATIOS.join("、")} 之一`,
  duration: "duration 须是正整数，或 -1",
  output_format: `output_format 须是 ${VIDEO_OUTPUT_FORMATS.join("、")} 之一`,
  reference_image_urls: `reference_image_urls 须是至多 ${MAX_REFERENCE_IMAGES} 个 http(s) 或 asset:// 链接组成的数组`,
  reference_video_urls: `reference_video_urls 须是至多 ${MAX_REFERENCE_VIDEOS} 个 http(s) 或 asset:// 链接组成的数组`,
  reference_audio_urls: `reference_audio_urls 须是至多 ${MAX_REFERENCE_AUDIOS} 个 http(s) 或 asset:// 链接组成的数组`,
};

function readParams(text: string, fields: Fields): { ok: true; value: Record<string, unknown> } | { ok: false; error: string } {
  let parsed: unknown;
  try {
    parsed = JSON.parse(text);
  } catch {
    return { ok: false, error: "不是合法的 JSON。" };
  }
  if (typeof parsed !== "object" || parsed === null || Array.isArray(parsed)) return { ok: false, error: "须是一个 JSON 对象。" };
  const value = parsed as Record<string, unknown>;
  for (const [name, v] of Object.entries(value)) {
    const check = Object.hasOwn(fields, name) ? fields[name] : undefined;
    if (!check) return { ok: false, error: `不认识的字段 ${name}。` };
    if (!check(v)) return { ok: false, error: FIELD_HINT[name] ? `${FIELD_HINT[name]}。` : `字段 ${name} 的值不对。` };
  }
  return { ok: true, value };
}

/** jsonToImageForm reads an edited JSON back as a form.
 * jsonToImageForm 把编辑过的 JSON 读回为表单。 */
export function jsonToImageForm(text: string): ParsedForm<ImageForm> {
  const read = readParams(text, IMAGE_FIELDS);
  if (!read.ok) return read;
  const p = read.value as unknown as ImageParams;
  const form = newImageForm();
  form.model = p.model ?? "";
  form.prompt = p.prompt ?? "";
  form.count = p.count ?? 1;
  form.size = p.size ?? "";
  return { ok: true, form };
}

/** jsonToVideoForm reads an edited JSON back as a form. Fields left out take
 * the form's initial value.
 * jsonToVideoForm 把编辑过的 JSON 读回为表单。没有写的字段取表单的初始值。 */
export function jsonToVideoForm(text: string): ParsedForm<VideoForm> {
  const read = readParams(text, VIDEO_FIELDS);
  if (!read.ok) return read;
  const p = read.value as unknown as Partial<VideoParams>;
  const form = newVideoForm();
  if (p.model !== undefined) form.model = p.model;
  if (p.prompt !== undefined) form.prompt = p.prompt;
  if (p.resolution !== undefined) form.resolution = p.resolution as VideoForm["resolution"];
  if (p.ratio !== undefined) form.ratio = p.ratio as VideoForm["ratio"];
  if (p.duration !== undefined) form.duration = p.duration;
  if (p.generate_audio !== undefined) form.generateAudio = p.generate_audio;
  if (p.watermark !== undefined) form.watermark = p.watermark;
  if (p.output_format !== undefined) form.outputFormat = p.output_format as VideoForm["outputFormat"];
  for (const [key, param] of VIDEO_LINK_PARAMS) if (p[param] !== undefined) form[key] = p[param];
  return { ok: true, form };
}

// ---- image slots / 图片槽位 ----

/** Slot is one image a generation is given: a file to upload, or one an
 * earlier run was given.
 * Slot 是一次生成收到的一张图片：待上传的文件，或更早的运行收到过的文件。 */
export type Slot = { kind: "upload"; file: File } | { kind: "reuse"; runId: string; artifactId: string; filename: string };

/** VideoSlots are the images a generation is given. An image has reference
 * images only; its frames stay null.
 * VideoSlots 是一次生成收到的图片。图像只有参考图，首尾帧始终为 null。 */
export interface VideoSlots {
  firstFrame: Slot | null;
  lastFrame: Slot | null;
  refs: Slot[];
}

export function emptySlots(): VideoSlots {
  return { firstFrame: null, lastFrame: null, refs: [] };
}

/** slotEntries lists the filled slots by the input name they are sent as:
 * a video's frames and up to 10 reference images, an image's up to 16
 * reference images.
 * slotEntries 按发送时的输入名列出已填的槽位：视频的首尾帧与至多 10 张参考图，图像的至多
 * 16 张参考图。 */
export function slotEntries(slots: VideoSlots, kind: MediaKind = "video"): [string, Slot][] {
  const out: [string, Slot][] = [];
  if (kind === "video" && slots.firstFrame) out.push(["first_frame", slots.firstFrame]);
  if (kind === "video" && slots.lastFrame) out.push(["last_frame", slots.lastFrame]);
  const max = kind === "video" ? MAX_REFERENCE_IMAGES : MAX_IMAGE_REFERENCE_IMAGES;
  slots.refs.slice(0, max).forEach((slot, i) => out.push([`ref_${i + 1}`, slot]));
  return out;
}

/** uploadBytes is the size of the files to upload among the slots; an image
 * reused from an earlier run is not counted, its size is not known here.
 * uploadBytes 是槽位中待上传文件的总大小；复用更早运行的图片不计入，这里不知道它的大小。 */
export function uploadBytes(slots: Slot[]): number {
  return slots.reduce((sum, slot) => sum + (slot.kind === "upload" ? slot.file.size : 0), 0);
}

/** imageReferencesTooLarge reports whether an image's reference images to
 * upload are over what the Gateway takes (24 MiB together).
 * imageReferencesTooLarge 报告图像待上传的参考图是否超过 Gateway 接受的上限（合计 24 MiB）。 */
export function imageReferencesTooLarge(refs: Slot[]): boolean {
  return uploadBytes(refs.slice(0, MAX_IMAGE_REFERENCE_IMAGES)) > MAX_IMAGE_REFERENCE_BYTES;
}

// ---- request / 请求 ----

export interface GenerationBody {
  kind: MediaKind;
  params: ImageParams | VideoParams;
  inputs?: Record<string, { run_id: string; artifact_id: string }>;
}

/** buildGenerationBody makes the request body: JSON, or a form whose
 * "request" field holds that JSON when images are uploaded with it. A video
 * sends its frames and reference images, an image its reference images.
 * buildGenerationBody 生成请求体：JSON；带上传图片时为表单，其「request」字段放同样的
 * JSON。视频发送首尾帧与参考图，图像发送参考图。 */
export function buildGenerationBody(kind: MediaKind, params: ImageParams | VideoParams, slots: VideoSlots = emptySlots()): GenerationBody | FormData {
  const body: GenerationBody = { kind, params };
  const inputs: Record<string, { run_id: string; artifact_id: string }> = {};
  const files: [string, File][] = [];
  for (const [name, slot] of slotEntries(slots, kind)) {
    if (slot.kind === "upload") files.push([name, slot.file]);
    else if (RUN_ID_PATTERN.test(slot.runId) && ARTIFACT_ID_PATTERN.test(slot.artifactId)) inputs[name] = { run_id: slot.runId, artifact_id: slot.artifactId };
  }
  if (Object.keys(inputs).length > 0) body.inputs = inputs;
  if (files.length === 0) return body;
  const form = new FormData();
  form.append("request", JSON.stringify(body));
  for (const [name, file] of files) form.append(name, file, file.name);
  return form;
}

/** generationErrors turns a refused start's issues into text by form field
 * ("params.<field>" or "inputs.<slot>"); anything else goes under "".
 * generationErrors 把被拒绝的启动的问题转换为按表单字段（「params.<字段>」或
 * 「inputs.<槽位>」）归类的文字，其余归到 ""。 */
export function generationErrors(issues: FlowIssue[], text: (issue: FlowIssue) => string): Record<string, string> {
  const out: Record<string, string> = {};
  for (const issue of issues) {
    const key = /^(?:params|inputs)\.[a-z0-9_]+$/.test(issue.field) ? issue.field : "";
    if (!(key in out)) out[key] = issue.code === "invalid_input" ? "所选模型不接受这个设置，请调整。" : text({ ...issue, field: "" });
  }
  return out;
}

/** mediaErrorText is the wording of a refused generation.
 * mediaErrorText 是生成请求被拒绝时的文案。 */
export function mediaErrorText(code: string, fallback: (code: string) => string): string {
  switch (code) {
    case "invalid_params":
      return "参数有误，请按提示修改。";
    case "not_found":
      return "任务不存在，可能超过保留期被清理了。";
    case "storage_unavailable":
      return "任务或上传图片的存储暂不可用，请稍后重试。";
    case "too_large":
    case "body_too_large":
      return "上传的图片太大（整个请求最大 200 MiB），请换小一点的图片。";
    case "image_generation_unavailable":
      return "部署没有默认的图像生成，请选择一个图像模型。";
    case "image_reference_unsupported":
    case "image_reference_too_large":
    case "image_missing":
      return mediaRunErrorText(code);
    case "video_generation_unavailable":
    case "size_unsupported":
      return runErrorText(code);
    default:
      return flowErrorText(code, fallback);
  }
}

/** mediaRunErrorText explains why a generation failed, without the flow
 * editor's words. / mediaRunErrorText 说明一次生成失败的原因，不用编排编辑器的措辞。 */
export function mediaRunErrorText(code: string): string {
  switch (code) {
    case "image_generation_unavailable":
      return "部署没有默认的图像生成，请选择一个图像模型。";
    case "image_missing":
      return "用到的图片（参考图、首帧或尾帧）已不存在，可能超过保留期被清理了。";
    case "image_reference_unsupported":
      return "这个图像模型不支持参考图，请换一个模型或去掉参考图。";
    case "image_reference_too_large":
      return "参考图太大或格式不支持：最多 16 张 PNG/JPEG/WebP/GIF，合计不超过 24 MiB。";
    case "invalid_input":
      return "所选模型不接受这组参数，请调整参数或换一个模型。";
    default:
      return runErrorText(code);
  }
}

// ---- history / 历史 ----

/** Produced is one thing a generation made, as the page shows it.
 * Produced 是一次生成产出的一项，供页面展示。 */
export interface Produced {
  name: string;
  kind: "image" | "video";
  artifactId: string;
}

/** HistoryEntry is one generation as the pages show it.
 * HistoryEntry 是媒体页展示的一次生成。 */
export interface HistoryEntry {
  run: Run;
  prompt: string;
  /** the request's parameters, without the prompt / 请求的参数，不含提示词 */
  params: ImageParams | VideoParams;
  /** images the generation was given / 这次生成收到的图片 */
  slots: VideoSlots;
  produced: Produced[];
}

function configOf(run: Run, type: string): Record<string, unknown> | null {
  const node = run.draftDefinition?.nodes.find((n) => n.type === type);
  const config = node?.config;
  return typeof config === "object" && config !== null ? (config as Record<string, unknown>) : null;
}

function fileSlot(run: Run, name: string): Slot | null {
  const value = run.inputs[name];
  if (typeof value !== "object" || value === null) return null;
  const { artifact_id: id, filename } = value as { artifact_id?: unknown; filename?: unknown };
  if (typeof id !== "string" || !ARTIFACT_ID_PATTERN.test(id)) return null;
  return { kind: "reuse", runId: run.id, artifactId: id, filename: typeof filename === "string" ? filename : "" };
}

function refSlots(run: Run): Slot[] {
  return Object.keys(run.inputs)
    .filter((name) => /^ref_[1-9][0-9]?$/.test(name))
    .sort((a, b) => Number(a.slice(4)) - Number(b.slice(4)))
    .map((name) => fileSlot(run, name))
    .filter((slot): slot is Slot => slot !== null);
}

/** producedOf lists what a run made: its result fields, or, when it ended
 * without them (one of several images failed, or it is still running), what
 * its finished nodes made.
 * producedOf 列出一次运行的产出：其结果字段；没有结果字段时（多张图片中有一张失败，或仍在
 * 运行），取已完成节点的产出。 */
export function producedOf(run: Run): Produced[] {
  const out: Produced[] = [];
  const add = (name: string, kind: Produced["kind"], value: string | undefined) => {
    const artifactId = (value ?? "").trim();
    if (ARTIFACT_ID_PATTERN.test(artifactId)) out.push({ name, kind, artifactId });
  };
  for (const step of run.steps) {
    if (step.nodeType !== "image_generation" || !step.outputs.artifacts) continue;
    try {
      const files: unknown = JSON.parse(step.outputs.artifacts);
      if (Array.isArray(files)) for (const f of files) {
        if (f?.kind === "image" && typeof f.artifact_id === "string") add(f.filename || step.nodeId, "image", f.artifact_id);
      }
    } catch { /* Use the primary image if an older run has no artifact list. */ }
  }
  if (out.length) return out;
  for (const name of Object.keys(run.outputs).sort()) add(name, name === "video" ? "video" : "image", run.outputs[name]);
  if (out.length > 0) return out.sort((a, b) => Number(b.kind === "video") - Number(a.kind === "video"));
  for (const step of [...run.steps].sort((a, b) => a.nodeId.localeCompare(b.nodeId))) {
    if (step.status !== "succeeded") continue;
    if (step.nodeType === "image_generation") add(step.nodeId, "image", step.outputs.image);
    if (step.nodeType === "video_generation") {
      add("video", "video", step.outputs.video);
      add("last_frame", "image", step.outputs.last_frame);
    }
  }
  return out;
}

/** historyEntry reads a generation run as a history entry.
 * historyEntry 把一次生成运行读作历史条目。 */
export function historyEntry(run: Run): HistoryEntry {
  const prompt = typeof run.inputs.prompt === "string" ? run.inputs.prompt : "";
  const produced = producedOf(run);
  if (run.kind === "video") {
    const config = configOf(run, "video_generation") ?? {};
    const params: VideoParams = { model: typeof config.model === "string" ? config.model : "", prompt };
    for (const key of ["resolution", "ratio", "output_format"] as const) if (typeof config[key] === "string") params[key] = config[key] as string;
    if (typeof config.duration === "number") params.duration = config.duration;
    for (const key of ["generate_audio", "watermark"] as const) if (typeof config[key] === "boolean") params[key] = config[key] as boolean;
    for (const [, param] of VIDEO_LINK_PARAMS) {
      const links = config[param];
      if (Array.isArray(links) && links.length > 0) params[param] = links.filter((link): link is string => typeof link === "string");
    }
    const slots: VideoSlots = { firstFrame: fileSlot(run, "first_frame"), lastFrame: fileSlot(run, "last_frame"), refs: refSlots(run) };
    return { run, prompt, params, slots, produced };
  }
  const config = configOf(run, "image_generation") ?? {};
  const count = run.draftDefinition?.nodes.filter((n) => n.type === "image_generation").length ?? 1;
  const params: ImageParams = { prompt };
  if (typeof config.model === "string" && config.model !== "") params.model = config.model;
  if (typeof config.size === "string" && config.size !== "") params.size = config.size;
  if (count > 1) params.count = count;
  return { run, prompt, params, slots: { ...emptySlots(), refs: refSlots(run) }, produced };
}

/** imageEntryForm and videoEntryForm turn a history entry's parameters back
 * into a form, for "again with these parameters". A value the form cannot
 * hold falls back to its initial value.
 * imageEntryForm 与 videoEntryForm 把历史条目的参数变回表单，用于「用这组参数再来一次」。
 * 表单放不下的值退回初始值。 */
export function imageEntryForm(entry: HistoryEntry): ImageForm {
  const p = entry.params as ImageParams;
  return { model: p.model ?? "", prompt: entry.prompt, size: p.size ?? "", count: Math.min(Math.max(p.count ?? 1, 1), MAX_IMAGE_COUNT) };
}

export function videoEntryForm(entry: HistoryEntry): VideoForm {
  const p = entry.params as VideoParams;
  const initial = newVideoForm();
  return {
    model: p.model,
    prompt: entry.prompt,
    duration: p.duration ?? initial.duration,
    resolution: (VIDEO_RESOLUTIONS as readonly string[]).includes(p.resolution ?? "") ? (p.resolution as VideoForm["resolution"]) : initial.resolution,
    ratio: (VIDEO_RATIOS as readonly string[]).includes(p.ratio ?? "") ? (p.ratio as VideoForm["ratio"]) : initial.ratio,
    generateAudio: p.generate_audio ?? initial.generateAudio,
    watermark: p.watermark ?? initial.watermark,
    outputFormat: (VIDEO_OUTPUT_FORMATS as readonly string[]).includes(p.output_format ?? "") ? (p.output_format as VideoForm["outputFormat"]) : initial.outputFormat,
    imageLinks: p.reference_image_urls ?? [],
    videoLinks: p.reference_video_urls ?? [],
    audioLinks: p.reference_audio_urls ?? [],
  };
}

export interface GenerationPage {
  entries: HistoryEntry[];
  next: string;
}

/** parseGenerationPage reads GET /studio/v1/generations.
 * parseGenerationPage 读取 GET /studio/v1/generations。 */
export function parseGenerationPage(value: unknown): GenerationPage {
  const source = value as { data?: unknown; next?: unknown } | null;
  if (typeof source !== "object" || source === null || !Array.isArray(source.data)) throw new Error("unexpected generation page");
  return { entries: source.data.map((item) => historyEntry(parseRun(item))), next: typeof source.next === "string" ? source.next : "" };
}
