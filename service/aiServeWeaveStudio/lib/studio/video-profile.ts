import { ContractError } from "./contract.ts";

/**
 * What a video model served by a node accepts, as GET /studio/v1/video-models
 * describes it, and whether a set of settings fits it. Volcengine Ark's models
 * come without a profile: Ark itself checks those requests.
 *
 * 节点提供的视频模型接受什么（由 GET /studio/v1/video-models 描述），以及一组设置是否符合。
 * 火山方舟的模型没有 profile，由方舟自己检查请求。
 */

/** VideoProfile mirrors runtime.VideoProfile. An empty ratios means the video
 * follows its first frame; maxReferences counts images and videos together,
 * and a model that takes references needs at least one unless
 * referencesOptional.
 *
 * VideoProfile 镜像 runtime.VideoProfile。ratios 为空表示画面比例跟随首帧；maxReferences 把
 * 参考图与参考视频合计，接受参考的模型至少需要一个，除非 referencesOptional。 */
export interface VideoProfile {
  resolutions: string[];
  ratios: string[];
  minDuration: number;
  maxDuration: number;
  defaultDuration: number;
  /** a duration of -1 lets the model choose / 时长为 -1 时由模型决定 */
  autoDuration: boolean;
  firstFrame: "" | "optional" | "required";
  lastFrame: boolean;
  /** the last frame needs no first frame beside it / 尾帧可以不带首帧单独使用 */
  lastFrameAlone: boolean;
  /** frames cannot be combined with references or audio / 首尾帧不能与参考素材同时使用 */
  framesExclusive: boolean;
  maxReferences: number;
  /** the limits of each kind on its own / 参考图与参考视频各自的上限 */
  maxReferenceImages: number;
  maxReferenceVideos: number;
  referencesOptional: boolean;
  /** the longest video once a reference video is used, 0 for no such limit
   * 使用参考视频时的最长时长，0 表示没有这一限制 */
  maxReferenceVideoDuration: number;
  maxAudios: number;
  /** the audio track can be turned off / 可以不生成音轨 */
  audioOptional: boolean;
}

/** VideoUse is the settings of one video, from the media form or a flow node.
 * An unset field is the model's default.
 * VideoUse 是一段视频的设置，来自媒体表单或编排节点。未设置的字段取模型默认值。 */
export interface VideoUse {
  resolution?: string;
  ratio?: string;
  duration?: number;
  generateAudio?: boolean;
  outputFormat?: string;
  firstFrame: boolean;
  lastFrame: boolean;
  /** reference images that are files, not links / 以文件而非链接给出的参考图数量 */
  images: number;
  imageLinks: readonly string[];
  videoLinks: readonly string[];
  audioLinks: readonly string[];
}

/** VideoProblem is a setting the model cannot honour, by the field name the
 * Gateway reports it under.
 * VideoProblem 是模型无法满足的一项设置，以 Gateway 报告时所用的字段名标识。 */
export interface VideoProblem {
  field: string;
  text: string;
  /** set when the model needs an input that was not given
   * 模型需要而未给出的输入 */
  missing?: true;
}

/** parseVideoProfile reads a model's profile, undefined when it has none.
 * parseVideoProfile 读取模型的 profile，没有时为 undefined。 */
export function parseVideoProfile(value: unknown): VideoProfile | undefined {
  if (value === undefined || value === null) return undefined;
  if (typeof value !== "object" || Array.isArray(value)) throw new ContractError();
  const source = value as Record<string, unknown>;
  const names = (key: string): string[] => {
    const items = source[key] ?? [];
    if (!Array.isArray(items) || items.some((item) => typeof item !== "string" || item === "")) throw new ContractError();
    return items as string[];
  };
  const count = (key: string): number => {
    const n = source[key] ?? 0;
    if (typeof n !== "number" || !Number.isInteger(n) || n < 0) throw new ContractError();
    return n;
  };
  const flag = (key: string): boolean => source[key] === true;
  const first = source.first_frame ?? "";
  if (first !== "" && first !== "optional" && first !== "required") throw new ContractError();
  const references = count("max_references");
  const profile: VideoProfile = {
    resolutions: names("resolutions"), ratios: names("ratios"),
    minDuration: count("min_duration"), maxDuration: count("max_duration"), defaultDuration: count("default_duration"), autoDuration: flag("auto_duration"),
    firstFrame: first, lastFrame: flag("last_frame"), lastFrameAlone: flag("last_frame_alone"), framesExclusive: flag("frames_exclusive"),
    maxReferences: references, maxReferenceImages: count("max_reference_images") || references, maxReferenceVideos: count("max_reference_videos") || references,
    referencesOptional: flag("references_optional"), maxReferenceVideoDuration: count("max_reference_video_duration"), maxAudios: count("max_audios"),
    audioOptional: flag("audio_optional"),
  };
  if (profile.resolutions.length === 0 || profile.minDuration < 1 || profile.maxDuration < profile.minDuration) throw new ContractError();
  return profile;
}

/** maxVideoDuration is the longest video the model makes, which a reference
 * video may shorten.
 * maxVideoDuration 是模型能生成的最长时长，使用参考视频时可能更短。 */
export function maxVideoDuration(profile: VideoProfile, referenceVideos: number): number {
  return referenceVideos > 0 && profile.maxReferenceVideoDuration > 0 ? profile.maxReferenceVideoDuration : profile.maxDuration;
}

/** videoProblem is the first setting in use the model cannot honour, or null,
 * by the rules the Gateway applies before it creates a paid task. Settings a
 * form has not chosen yet (inputs false) leave the missing ones out.
 *
 * videoProblem 是 use 中模型无法满足的第一项设置，没有时为 null；规则与 Gateway 在创建付费
 * 任务前所用的一致。inputs 为 false 时不报告尚未选择的必填项。 */
export function videoProblem(profile: VideoProfile, use: VideoUse, inputs = true): VideoProblem | null {
  const images = use.images + use.imageLinks.length;
  const references = images + use.videoLinks.length;
  const longest = maxVideoDuration(profile, use.videoLinks.length);
  if (use.generateAudio === false && !profile.audioOptional) return { field: "generate_audio", text: "这个模型生成的视频始终带音频，不能关闭。" };
  if (use.outputFormat && use.outputFormat !== "mp4") return { field: "output_format", text: "这个模型只输出 mp4。" };
  for (const [field, links] of [["reference_image_urls", use.imageLinks], ["reference_video_urls", use.videoLinks], ["reference_audio_urls", use.audioLinks]] as const) {
    if (links.some((link) => !/^https?:\/\//.test(link))) return { field, text: "这个模型只接受 http(s) 链接，不能使用方舟素材 asset:// 链接。" };
  }
  if (use.resolution && !profile.resolutions.includes(use.resolution)) return { field: "resolution", text: `这个模型的分辨率须是 ${profile.resolutions.join("、")} 之一。` };
  if (use.ratio && profile.ratios.length === 0 && use.ratio !== "adaptive") return { field: "ratio", text: "这个模型的画面比例跟随首帧，不能另外设置。" };
  if (use.ratio && profile.ratios.length > 0 && !profile.ratios.includes(use.ratio)) return { field: "ratio", text: `这个模型的宽高比须是 ${profile.ratios.join("、")} 之一。` };
  if (use.duration && !(use.duration === -1 && profile.autoDuration) && (use.duration < profile.minDuration || use.duration > longest)) return { field: "duration", text: `时长须是 ${profile.minDuration} 到 ${longest} 秒${longest < profile.maxDuration ? "（使用了参考视频）" : ""}。` };
  if (inputs && profile.firstFrame === "required" && !use.firstFrame) return { field: "first_frame", text: "这个模型需要一张首帧图片。", missing: true };
  if (profile.firstFrame === "" && use.firstFrame) return { field: "first_frame", text: "这个模型不接受首帧。" };
  if (!profile.lastFrame && use.lastFrame) return { field: "last_frame", text: "这个模型不接受尾帧。" };
  if (inputs && use.lastFrame && !use.firstFrame && !profile.lastFrameAlone) return { field: "first_frame", text: "使用尾帧时还需要一张首帧图片。", missing: true };
  if (profile.framesExclusive && (use.firstFrame || use.lastFrame) && references + use.audioLinks.length > 0) {
    return { field: use.firstFrame ? "first_frame" : "last_frame", text: "首尾帧不能与参考图、参考视频或参考音频同时使用，请只保留一种。" };
  }
  if (references > profile.maxReferences) {
    return { field: "reference_images", text: profile.maxReferences === 0 ? "这个模型不接受参考图和参考视频。" : `参考图和参考视频合计最多 ${profile.maxReferences} 个。` };
  }
  if (images > profile.maxReferenceImages) return { field: "reference_images", text: `参考图最多 ${profile.maxReferenceImages} 张。` };
  if (use.videoLinks.length > profile.maxReferenceVideos) return { field: "reference_video_urls", text: `参考视频最多 ${profile.maxReferenceVideos} 个。` };
  if (inputs && profile.maxReferences > 0 && !profile.referencesOptional && references === 0) return { field: "reference_images", text: "这个模型至少需要一张参考图或一段参考视频。", missing: true };
  if (use.audioLinks.length > profile.maxAudios) {
    return { field: "reference_audio_urls", text: profile.maxAudios === 0 ? "这个模型不接受参考音频。" : `参考音频最多 ${profile.maxAudios} 个。` };
  }
  return null;
}
