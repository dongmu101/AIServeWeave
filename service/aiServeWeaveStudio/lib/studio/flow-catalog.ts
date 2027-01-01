import { ContractError, parseModels, type StudioModel } from "./contract.ts";
import { formatCredits } from "./credits.ts";
import { MAX_IMAGE_REFERENCE_IMAGES } from "./flows.ts";
import { parseVideoProfile, type VideoProfile } from "./video-profile.ts";

/**
 * What the flow editor may pick from besides chat models: the image models
 * (GET /studio/v1/image-models) and the published ComfyUI workflow templates
 * visible to the tenant (GET /studio/v1/workflow-templates). The parsers
 * throw ContractError on a shape they do not know.
 *
 * 编排编辑器除对话模型外可以选择的东西：图像模型（GET /studio/v1/image-models）与本租户
 * 可见的已发布 ComfyUI 工作流模板（GET /studio/v1/workflow-templates）。解析器遇到无法
 * 识别的形状时抛出 ContractError。
 */

/** ImageModel is an image model and whether it takes reference images. billed
 * says whether the platform charges for its images; imageMicroPerM is what
 * the tenant pays per million of them, in micro-credits, when it is known.
 * ImageModel 是一个图像模型，以及它是否接受参考图。billed 说明平台是否为它的图像扣费；
 * imageMicroPerM 是租户每百万张支付的微美元，已知时才有。 */
export interface ImageModel extends StudioModel {
  referenceImages: boolean;
  provider?: string;
  billed?: boolean;
  imageMicroPerM?: number;
}

/** imageCharge says what count images of model cost: the platform's price, a
 * provider that bills on its own, or fallback.
 * imageCharge 说明用 model 生成 count 张图像的花费：平台的单价、由供应商自行计费，或
 * fallback。 */
export function imageCharge(model?: Pick<ImageModel, "id" | "provider" | "billed" | "imageMicroPerM">, fallback = "", count?: number) {
  if (model?.billed) {
    if (model.imageMicroPerM === undefined) return UNPRICED;
    const each = model.imageMicroPerM / 1e12;
    return count === undefined ? `${formatCredits(each)} 点/张` : `≈ ${formatCredits(each * count)} 点`;
  }
  if (model?.provider === "openai") return "OpenAI API 按用量计费";
  if (model?.provider === "mixed") return "上游可能按用量计费";
  if (model?.provider === "apimart" || model?.id === "gemini-nano-banana-3") return "APIMart 按用量计费";
  return fallback;
}

/** imageReferenceLimit is how many reference images model takes, by the name
 * Alibaba Cloud Model Studio gives its models; others take the Gateway's
 * limit.
 * imageReferenceLimit 是 model 接受的参考图张数，依据阿里云百炼的模型名判断；其他模型以
 * Gateway 的上限为准。 */
export function imageReferenceLimit(model: Pick<ImageModel, "id">): number {
  if (/^qwen-image-/i.test(model.id)) return 3;
  if (/^wan2\.7-image/i.test(model.id)) return 9;
  return MAX_IMAGE_REFERENCE_IMAGES;
}

/** UNPRICED marks a charged model nobody set a price for: it costs nothing
 * until an operator does.
 * UNPRICED 标出应扣费但没有设置单价的模型：在运维设置之前不扣费。 */
export const UNPRICED = "未定价";

export interface ImageModelCatalog {
  models: ImageModel[];
  /** an image node with no model can run: the deployment has its own image
   * generation
   * 不指定模型的图像生成节点可以运行：部署有自己的图像生成 */
  defaultAvailable: boolean;
  /** whether any of the models is charged for
   * 是否有模型需要扣费 */
  billed: boolean;
}

/** VideoModel is a video model and who pays its provider. Volcengine Ark's
 * are billed by output tokens, a node's (Alibaba Cloud Model Studio) by the
 * second at each resolution, and only the latter say what they accept.
 * Prices are micro-credits per million units, given when the platform pays
 * and a price is set.
 *
 * VideoModel 是一个视频模型，以及由谁向供应商付费。火山方舟的按输出 token 计费，节点的
 * （阿里云百炼）按每种分辨率的秒数计费，且只有后者说明自己接受什么。单价为微美元 / 百万
 * 单位，由平台付费且设置了单价时才有。 */
export interface VideoModel extends StudioModel {
  source: "tenant" | "platform";
  unit: "token" | "second";
  outputMicroPerM?: number;
  secondMicroPerM?: Record<string, number>;
  profile?: VideoProfile;
}

/** videoVendor names the provider behind a video model.
 * videoVendor 说明视频模型背后的供应商。 */
export function videoVendor(model: Pick<VideoModel, "unit">): string {
  return model.unit === "second" ? "阿里云百炼" : "火山方舟";
}

/** videoSecondPrices writes what a model billed by the second costs at each
 * resolution, or why it costs nothing; "" for one billed by tokens.
 * videoSecondPrices 写出按秒计费的模型在每种分辨率下的单价，或为何不扣费；按 token 计费的
 * 模型为 ""。 */
export function videoSecondPrices(model: VideoModel): string {
  if (model.unit !== "second") return "";
  if (model.source === "tenant") return "自有 Key，不扣费";
  const prices = (model.profile?.resolutions ?? Object.keys(model.secondMicroPerM ?? {})).map((resolution) => {
    const price = model.secondMicroPerM?.[resolution];
    return `${resolution} ${price === undefined ? UNPRICED : `${formatCredits(price / 1e12)} 点/秒`}`;
  });
  return prices.join("，") || UNPRICED;
}

/** VideoModelCatalog is GET /studio/v1/video-models: whether any video model
 * can run, and the models to pick from. source and freeForm are about the
 * Volcengine Ark key alone: freeForm means it is the tenant's own, with which
 * any model id may be typed.
 * VideoModelCatalog 是 GET /studio/v1/video-models：是否有视频模型可以运行，以及可选的模型。
 * source 与 freeForm 只针对火山方舟 Key：freeForm 表示它是租户自己的，此时可以填写任意模型
 * id。 */
export interface VideoModelCatalog {
  models: VideoModel[];
  available: boolean;
  source: "tenant" | "platform" | "";
  freeForm: boolean;
}

export type TemplateInputType = "string" | "integer" | "number" | "boolean" | "file";

export interface TemplateInput {
  name: string;
  type: TemplateInputType;
  required: boolean;
  default?: string | number | boolean;
  maxLength?: number;
  min?: number;
  max?: number;
}

export interface TemplateOutput {
  name: string;
  type: string;
  description: string;
}

export interface WorkflowTemplate {
  id: string;
  description: string;
  inputs: TemplateInput[];
  outputs: TemplateOutput[];
}

/** FlowCatalog is what the editor knows of the above; a part that failed to
 * load is null, and nothing is flagged unavailable against it.
 *
 * FlowCatalog 是编辑器对上述内容的了解；加载失败的部分为 null，不据此把任何东西标为
 * 不可用。 */
export interface FlowCatalog {
  imageModels: ImageModelCatalog | null;
  templates: WorkflowTemplate[] | null;
  videoModels: VideoModelCatalog | null;
}

const INPUT_TYPES: TemplateInputType[] = ["string", "integer", "number", "boolean", "file"];

function fail(): never {
  throw new ContractError();
}

function record(value: unknown): Record<string, unknown> {
  if (typeof value !== "object" || value === null || Array.isArray(value)) fail();
  return value as Record<string, unknown>;
}

function text(source: Record<string, unknown>, key: string): string {
  const value = source[key];
  if (value === undefined || value === null) return "";
  if (typeof value !== "string") fail();
  return value;
}

function optionalNumber(source: Record<string, unknown>, key: string): number | undefined {
  const value = source[key];
  if (value === undefined || value === null) return undefined;
  if (typeof value !== "number" || !Number.isFinite(value)) fail();
  return value;
}

function list(value: unknown): unknown[] {
  if (value === undefined || value === null) return [];
  if (!Array.isArray(value)) fail();
  return value;
}

/** parseImageModels reads GET /studio/v1/image-models.
 * parseImageModels 读取 GET /studio/v1/image-models。 */
export function parseImageModels(value: unknown): ImageModelCatalog {
  const source = record(value);
  for (const key of ["default_available", "billed"]) {
    const flag = source[key];
    if (flag !== undefined && flag !== null && typeof flag !== "boolean") fail();
  }
  // Like parseModels, the first of duplicate ids wins.
  // 与 parseModels 一样，重复 id 以第一个为准。
  const details = new Map<string, Pick<ImageModel, "referenceImages" | "provider" | "billed" | "imageMicroPerM">>();
  for (const item of list(source.data)) {
    const entry = record(item);
    const flag = entry.reference_images;
    if (flag !== undefined && flag !== null && typeof flag !== "boolean") fail();
    const price = optionalNumber(entry, "image_micro_per_m");
    if (typeof entry.id === "string" && !details.has(entry.id)) {
      const provider = entry.provider;
      details.set(entry.id, {
        referenceImages: flag === true,
        ...(typeof provider === "string" ? { provider } : {}),
        ...(entry.billed === true ? { billed: true } : {}),
        ...(price !== undefined && price >= 0 ? { imageMicroPerM: price } : {}),
      });
    }
  }
  const models: ImageModel[] = parseModels(source).map((m) => ({ ...m, referenceImages: false, ...details.get(m.id) }));
  return { models, defaultAvailable: source.default_available === true, billed: source.billed === true };
}

/** parseVideoModels reads GET /studio/v1/video-models.
 * parseVideoModels 读取 GET /studio/v1/video-models。 */
export function parseVideoModels(value: unknown): VideoModelCatalog {
  const source = record(value);
  for (const key of ["available", "free_form"]) {
    const flag = source[key];
    if (flag !== undefined && flag !== null && typeof flag !== "boolean") fail();
  }
  const kind = text(source, "source");
  if (kind !== "" && kind !== "tenant" && kind !== "platform") fail();
  // A Gateway from before node models names neither source nor unit: every
  // model is then the Ark key's.
  // 支持节点模型之前的 Gateway 不给出 source 与 unit：此时所有模型都属于方舟 Key。
  const details = new Map<string, Omit<VideoModel, keyof StudioModel>>();
  for (const item of list(source.data)) {
    const entry = record(item);
    if (typeof entry.id !== "string" || details.has(entry.id)) continue;
    const owner = text(entry, "source") || kind || "platform";
    const unit = text(entry, "unit") || "token";
    if ((owner !== "tenant" && owner !== "platform") || (unit !== "token" && unit !== "second")) fail();
    const output = optionalNumber(entry, "output_micro_per_m");
    const seconds: Record<string, number> = {};
    const bySecond = entry.second_micro_per_m ?? {};
    for (const resolution of Object.keys(record(bySecond))) {
      const price = optionalNumber(record(bySecond), resolution);
      if (price !== undefined && price >= 0) seconds[resolution] = price;
    }
    const profile = parseVideoProfile(entry.profile);
    details.set(entry.id, {
      source: owner, unit,
      ...(output !== undefined && output >= 0 ? { outputMicroPerM: output } : {}),
      ...(Object.keys(seconds).length > 0 ? { secondMicroPerM: seconds } : {}),
      ...(profile ? { profile } : {}),
    });
  }
  const models: VideoModel[] = parseModels(source).map((m) => ({ ...m, ...(details.get(m.id) ?? { source: kind || "platform", unit: "token" as const }) }));
  return { models, available: source.available === true, source: kind, freeForm: source.free_form === true };
}

function parseInput(value: unknown): TemplateInput {
  const source = record(value);
  const name = text(source, "name");
  if (name === "") fail();
  const type = text(source, "type");
  if (!(INPUT_TYPES as string[]).includes(type)) fail();
  const out: TemplateInput = { name, type: type as TemplateInputType, required: source.required === true };
  const fallback = source.default;
  if (typeof fallback === "string" || typeof fallback === "number" || typeof fallback === "boolean") out.default = fallback;
  const maxLength = optionalNumber(source, "max_length");
  if (maxLength !== undefined) out.maxLength = maxLength;
  const min = optionalNumber(source, "min");
  if (min !== undefined) out.min = min;
  const max = optionalNumber(source, "max");
  if (max !== undefined) out.max = max;
  return out;
}

/** parseWorkflowTemplates reads GET /studio/v1/workflow-templates. Duplicate
 * ids keep the first, so a picker never shows one template twice.
 *
 * parseWorkflowTemplates 读取 GET /studio/v1/workflow-templates。重复的 id 只保留第一个，
 * 选择器因此不会把同一个模板显示两次。 */
export function parseWorkflowTemplates(value: unknown): WorkflowTemplate[] {
  const seen = new Set<string>();
  const out: WorkflowTemplate[] = [];
  for (const item of list(record(value).data)) {
    const source = record(item);
    const id = text(source, "id");
    if (id === "") fail();
    const inputs = list(source.inputs).map(parseInput);
    const outputs = list(source.outputs).map((entry): TemplateOutput => {
      const output = record(entry);
      const name = text(output, "name");
      if (name === "") fail();
      return { name, type: text(output, "type"), description: text(output, "description") };
    });
    if (seen.has(id)) continue;
    seen.add(id);
    out.push({ id, description: text(source, "description"), inputs, outputs });
  }
  return out;
}
