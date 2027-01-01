"use client";

import * as React from "react";
import { AudioLinesIcon, ImageIcon, PlusIcon, Trash2Icon, TriangleAlertIcon, VideoIcon } from "lucide-react";
import { cn } from "cn";

import { NODE_KIND } from "@/components/studio/flows/flow-node";
import { TemplateField } from "@/components/studio/flows/template-field";
import { LinkList } from "@/components/studio/media/parts";
import { Button } from "@/components/ui/button";
import type { StudioModel } from "@/lib/studio/contract";
import { imageCharge, imageReferenceLimit, videoSecondPrices, type FlowCatalog, type ImageModelCatalog, type TemplateInput, type TemplateInputType, type VideoModelCatalog, type WorkflowTemplate } from "@/lib/studio/flow-catalog";
import { maxVideoDuration, videoProblem } from "@/lib/studio/video-profile";
import { artifactOutputs } from "@/lib/studio/artifacts";
import {
  comfyConfig,
  conditionConfig,
  imageConfig,
  isIdentifier,
  isImageSize,
  llmConfig,
  nodeVideoUse,
  OPERATORS,
  referencesFor,
  setConfig,
  templateConfig,
  updateNode,
  videoConfig,
  type Reference,
} from "@/lib/studio/flow-graph";
import { templateRefs } from "@/lib/studio/flow-template";
import {
  isFileInput,
  issueText,
  MAX_REFERENCE_AUDIOS,
  MAX_REFERENCE_IMAGES,
  MAX_REFERENCE_VIDEOS,
  MAX_VIDEO_DURATION,
  VIDEO_OUTPUT_FORMATS,
  VIDEO_RATIOS,
  VIDEO_RESOLUTIONS,
  VIDEO_UNAVAILABLE_TEXT,
  type FlowDefinition,
  type FlowInput,
  type FlowIssue,
  type FlowOutput,
  type InputType,
  type JSONField,
  type ValueType,
} from "@/lib/studio/flows";

/**
 * NodeInspector edits the selected node: its display name and its config,
 * or — for the input and output nodes — the flow's run-time inputs and result
 * fields. Every change goes straight into the definition; nothing is saved
 * until the editor saves.
 *
 * NodeInspector 编辑选中的节点：显示名称与配置；对输入与输出节点，则是编排的运行时输入与
 * 结果字段。每次修改都直接写入定义；编辑器保存之前不会存储任何东西。
 */

const fieldClass =
  "w-full min-w-0 rounded-lg border border-input bg-background px-2.5 py-1.5 text-sm outline-none transition-colors placeholder:text-muted-foreground focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50 aria-invalid:border-destructive";

const TYPE_LABEL: Record<ValueType, string> = { text: "文本", number: "数字", boolean: "是/否" };
const INPUT_TYPE_LABEL: Record<InputType, string> = { ...TYPE_LABEL, image: "图片", file: "文件" };

export function NodeInspector({
  def,
  nodeId,
  models,
  catalog,
  issues,
  warnings,
  hints = [],
  onChange,
  onDelete,
}: {
  def: FlowDefinition;
  nodeId: string;
  models: StudioModel[];
  catalog: FlowCatalog;
  issues: FlowIssue[];
  /** why the node cannot run now, such as an unavailable model or template
   * 节点当前无法运行的原因，例如不可用的模型或模板 */
  warnings: FlowIssue[];
  /** why a run would not show the node's result; it can still run
   * 运行结果为什么不会展示这个节点的结果；它仍然可以运行 */
  hints?: FlowIssue[];
  onChange: (def: FlowDefinition) => void;
  onDelete: (id: string) => void;
}) {
  const node = def.nodes.find((n) => n.id === nodeId);
  if (!node) return null;
  const kind = NODE_KIND[node.type];
  // An artifact (a file input, or the image and files a node makes) may only be
  // the whole of an output's result field, of a ComfyUI template's file input,
  // or, when it is one image, of a video node's image slot; no other variable
  // menu lists one.
  // 产物（文件输入，或节点产出的图片与文件）只能作为输出结果字段、ComfyUI 模板文件型输入的
  // 全部内容，是单张图片时还可以作为视频节点图片槽位的全部内容；其他变量菜单都不列出它们。
  const references = referencesFor(def, node.id, node.type === "output" ? "output" : "text");
  const fileReferences = node.type === "comfyui_template" ? referencesFor(def, node.id, "file") : [];
  const imageReferences = node.type === "video_generation" || node.type === "image_generation" ? referencesFor(def, node.id, "image") : [];
  const config = (next: Record<string, unknown>) => onChange(setConfig(def, node.id, next));
  const invalid = (field: string) => issues.some((issue) => issue.field === field || issue.field.startsWith(`${field}.`));

  return (
    <div className="grid gap-4 p-4">
      <div className="flex items-center gap-2">
        <span className={cn("inline-flex size-7 items-center justify-center rounded-md [&_svg]:size-4", kind.tint)}>{kind.icon}</span>
        <div className="min-w-0 flex-1">
          <p className="text-sm font-medium">{kind.label}节点</p>
          <p className="font-mono text-xs text-muted-foreground">ID：{node.id}</p>
        </div>
        {node.type !== "input" && node.type !== "output" ? (
          <Button variant="ghost" size="icon-sm" aria-label="删除节点" onClick={() => onDelete(node.id)}>
            <Trash2Icon />
          </Button>
        ) : null}
      </div>

      {issues.length > 0 ? (
        <ul className="grid gap-1 rounded-lg bg-destructive/10 px-3 py-2 text-xs text-destructive" aria-label="这个节点的问题">
          {issues.map((issue, i) => (
            <li key={i}>{issueText(issue)}</li>
          ))}
        </ul>
      ) : null}

      {warnings.length > 0 ? (
        <ul className="grid gap-1 rounded-lg bg-amber-500/10 px-3 py-2 text-xs text-amber-700 dark:text-amber-300" aria-label="这个节点暂时无法运行">
          {warnings.map((warning, i) => (
            <li key={i} className="flex items-start gap-1.5">
              <TriangleAlertIcon className="mt-px size-3.5 shrink-0" />
              {issueText(warning)}
            </li>
          ))}
        </ul>
      ) : null}

      {hints.length > 0 ? (
        <ul className="grid gap-1 rounded-lg bg-amber-500/10 px-3 py-2 text-xs text-amber-700 dark:text-amber-300" aria-label="运行结果提醒">
          {hints.map((hint, i) => (
            <li key={i} className="flex items-start gap-1.5">
              <TriangleAlertIcon className="mt-px size-3.5 shrink-0" />
              {issueText(hint)}
            </li>
          ))}
        </ul>
      ) : null}

      <Field label="显示名称">
        <input className={fieldClass} value={node.label ?? ""} maxLength={100} placeholder={kind.label}
          onChange={(event) => onChange(updateNode(def, node.id, (n) => ({ ...n, label: event.target.value })))} />
      </Field>

      {node.type === "input" ? <InputsEditor inputs={def.inputs} issues={issues} onChange={(inputs) => onChange({ ...def, inputs })} /> : null}
      {node.type === "output" ? <OutputsEditor def={def} outputs={def.outputs} references={references} issues={issues} onChange={(outputs) => onChange({ ...def, outputs })} /> : null}

      {node.type === "llm" ? (
        <LLMForm config={llmConfig(node)} models={models} references={references} invalid={invalid} onChange={config} />
      ) : null}

      {node.type === "image_generation" ? (
        <ImageForm config={imageConfig(node)} catalog={catalog.imageModels} references={references} imageReferences={imageReferences} invalid={invalid} onChange={config} />
      ) : null}

      {node.type === "video_generation" ? (
        <VideoForm config={videoConfig(node)} catalog={catalog.videoModels} references={references} imageReferences={imageReferences} invalid={invalid} onChange={config} />
      ) : null}

      {node.type === "comfyui_template" ? (
        <ComfyForm config={comfyConfig(node)} templates={catalog.templates} references={references} fileReferences={fileReferences} invalid={invalid} onChange={config} />
      ) : null}

      {node.type === "template" ? (
        <TemplateField label="模板" rows={8} value={templateConfig(node).template} references={references} invalid={invalid("config.template")}
          placeholder="例如：标题：{{draft.text}}" onChange={(template) => config({ template })} />
      ) : null}

      {node.type === "condition" ? (
        <ConditionForm node={conditionConfig(node)} references={references} invalid={invalid} onChange={config} />
      ) : null}
    </div>
  );
}

function Field({ label, hint, children }: { label: string; hint?: string; children: React.ReactNode }) {
  return (
    <label className="grid gap-1.5">
      <span className="text-xs font-medium text-muted-foreground">{label}</span>
      {children}
      {hint ? <span className="text-xs text-muted-foreground/80">{hint}</span> : null}
    </label>
  );
}

function numberOrUndefined(text: string): number | undefined {
  if (text.trim() === "") return undefined;
  const value = Number(text);
  return Number.isFinite(value) ? value : undefined;
}

function LLMForm({
  config,
  models,
  references,
  invalid,
  onChange,
}: {
  config: ReturnType<typeof llmConfig>;
  models: StudioModel[];
  references: Reference[];
  invalid: (field: string) => boolean;
  onChange: (config: Record<string, unknown>) => void;
}) {
  const offered = models.some((m) => m.id === config.model);
  const set = (patch: Record<string, unknown>) => {
    const next: Record<string, unknown> = { ...config, ...patch };
    for (const key of Object.keys(next)) if (next[key] === undefined) delete next[key];
    onChange(next);
  };
  const fields = config.json_fields ?? [];
  return (
    <>
      <Field label="模型">
        <select className={fieldClass} value={config.model} aria-invalid={invalid("config.model") || !offered || undefined} onChange={(event) => set({ model: event.target.value })}>
          {config.model === "" ? <option value="">请选择模型</option> : null}
          {!offered && config.model !== "" ? <option value={config.model}>{config.model}（当前不可用）</option> : null}
          {models.map((m) => (
            <option key={m.id} value={m.id}>
              {m.name}
            </option>
          ))}
        </select>
      </Field>
      {!offered && config.model !== "" ? (
        <p className="flex items-center gap-1.5 text-xs text-amber-600">
          <TriangleAlertIcon className="size-3.5" />
          这个模型当前不可用，运行前请换一个。
        </p>
      ) : null}
      <TemplateField label="系统提示词（可选）" rows={3} value={config.system ?? ""} references={references} invalid={invalid("config.system")}
        placeholder="模型扮演的角色或回答要求" onChange={(system) => set({ system: system === "" ? undefined : system })} />
      <TemplateField label="提示词" rows={6} value={config.prompt} references={references} invalid={invalid("config.prompt")}
        placeholder="例如：用三句话总结：{{inputs.topic}}" onChange={(prompt) => set({ prompt })} />
      <div className="grid grid-cols-2 gap-3">
        <Field label="温度（可选）" hint="0–2，越高越发散">
          <input className={fieldClass} type="number" min={0} max={2} step={0.1} value={config.temperature ?? ""} aria-invalid={invalid("config.temperature") || undefined}
            onChange={(event) => set({ temperature: numberOrUndefined(event.target.value) })} />
        </Field>
        <Field label="最大输出长度（可选）" hint="单位为 token">
          <input className={fieldClass} type="number" min={1} step={1} value={config.max_tokens ?? ""} aria-invalid={invalid("config.max_tokens") || undefined}
            onChange={(event) => set({ max_tokens: numberOrUndefined(event.target.value) })} />
        </Field>
      </div>
      <div className="grid gap-2 rounded-lg border p-3">
        <label className="flex items-center gap-2 text-sm">
          <input type="checkbox" checked={fields.length > 0}
            onChange={(event) => set({ json_fields: event.target.checked ? [{ name: "result", type: "text" }] : undefined })} />
          要求按 JSON 返回指定字段
        </label>
        {fields.length > 0 ? (
          <>
            <p className="text-xs text-muted-foreground">下游节点可以用 {"{{节点ID.字段名}}"} 取到每个字段；回复全文仍是 {"{{节点ID.text}}"}。</p>
            {fields.map((field, i) => (
              <JSONFieldRow key={i} field={field} invalid={invalid(`config.json_fields[${i}]`)}
                onChange={(next) => set({ json_fields: fields.map((f, j) => (j === i ? next : f)) })}
                onRemove={() => set({ json_fields: fields.length > 1 ? fields.filter((_, j) => j !== i) : undefined })} />
            ))}
            <Button variant="outline" size="sm" className="justify-self-start" onClick={() => set({ json_fields: [...fields, { name: `field_${fields.length + 1}`, type: "text" }] })}>
              <PlusIcon />
              添加字段
            </Button>
          </>
        ) : null}
      </div>
    </>
  );
}

function JSONFieldRow({ field, invalid, onChange, onRemove }: { field: JSONField; invalid: boolean; onChange: (field: JSONField) => void; onRemove: () => void }) {
  return (
    <div className="grid grid-cols-[1fr_auto_auto] gap-2">
      <input className={cn(fieldClass, "font-mono")} value={field.name} aria-label="字段名" aria-invalid={invalid || !isIdentifier(field.name) || undefined}
        onChange={(event) => onChange({ ...field, name: event.target.value })} />
      <select className={cn(fieldClass, "w-24")} value={field.type} aria-label="字段类型" onChange={(event) => onChange({ ...field, type: event.target.value as ValueType })}>
        {(Object.keys(TYPE_LABEL) as ValueType[]).map((type) => (
          <option key={type} value={type}>
            {TYPE_LABEL[type]}
          </option>
        ))}
      </select>
      <Button variant="ghost" size="icon-sm" aria-label="删除字段" onClick={onRemove}>
        <Trash2Icon />
      </Button>
      <input className={cn(fieldClass, "col-span-3")} value={field.description ?? ""} placeholder="字段说明（可选，会告诉模型）" aria-label="字段说明"
        onChange={(event) => onChange({ ...field, description: event.target.value })} />
    </div>
  );
}

const TEMPLATE_TYPE_LABEL: Record<TemplateInputType, string> = { string: "文本", integer: "整数", number: "数字", boolean: "是/否", file: "文件" };

function ImageForm({
  config,
  catalog,
  references,
  imageReferences,
  invalid,
  onChange,
}: {
  config: ReturnType<typeof imageConfig>;
  catalog: ImageModelCatalog | null;
  references: Reference[];
  /** the images a reference image may be / 参考图可选的图片 */
  imageReferences: Reference[];
  invalid: (field: string) => boolean;
  onChange: (config: Record<string, unknown>) => void;
}) {
  const set = (patch: Record<string, unknown>) => {
    const next: Record<string, unknown> = { ...config, ...patch };
    for (const key of Object.keys(next)) if (next[key] === undefined) delete next[key];
    onChange(next);
  };
  const known = catalog?.models.some((m) => m.id === config.model) ?? true;
  const noDefault = catalog !== null && !catalog.defaultAvailable;
  const gone = config.model !== "" && !known;
  const sizeBad = config.size !== undefined && !isImageSize(config.size);
  const refs = config.reference_images ?? [];
  const setRefs = (next: string[]) => set({ reference_images: next.length > 0 ? next : undefined });
  // Unknown while the catalog has not loaded; the deployment default never takes them.
  // 目录未加载时不得而知；部署默认从不接受参考图。
  const selected = catalog?.models.find((m) => m.id === config.model);
  const maxRefs = imageReferenceLimit({ id: config.model });
  const takesRefs = catalog === null ? config.model !== "" : (selected?.referenceImages ?? false);
  return (
    <>
      <Field label="图像模型" hint={imageCharge(selected)}>
        <select className={fieldClass} value={config.model} aria-invalid={invalid("config.model") || gone || (config.model === "" && noDefault) || undefined}
          onChange={(event) => set({ model: event.target.value })}>
          {catalog === null ? (
            <option value={config.model}>{config.model || "部署默认"}</option>
          ) : (
            <>
              {catalog.defaultAvailable ? <option value="">部署默认</option> : <option value="" disabled>请选择模型</option>}
              {gone ? <option value={config.model}>{config.model}（当前不可用）</option> : null}
              {catalog.models.map((m) => (
                <option key={m.id} value={m.id}>
                  {m.name}
                </option>
              ))}
            </>
          )}
        </select>
      </Field>
      {gone ? (
        <p className="flex items-center gap-1.5 text-xs text-amber-600">
          <TriangleAlertIcon className="size-3.5" />
          这个图像模型当前不可用，运行前请换一个。
        </p>
      ) : null}
      {config.model === "" && noDefault ? (
        <p className="flex items-center gap-1.5 text-xs text-amber-600">
          <TriangleAlertIcon className="size-3.5" />
          部署没有默认的图像生成，运行前请选择一个图像模型。
        </p>
      ) : null}
      <TemplateField label="提示词" rows={6} value={config.prompt} references={references} invalid={invalid("config.prompt")}
        placeholder="例如：一只在雨中打伞的猫，{{inputs.style}} 风格" onChange={(prompt) => set({ prompt })} />
      <Field label="尺寸（可选）"
        hint={config.model === "" ? "宽x高，每边 1–16384，例如 1024x1024；留空由模型决定" : "宽x高，每边 1–16384；图像模型无法精确控制尺寸，只作为提示交给模型，实际尺寸可能不同"}>
        <input className={cn(fieldClass, "font-mono")} value={config.size ?? ""} placeholder="1024x1024" aria-invalid={invalid("config.size") || sizeBad || undefined}
          onChange={(event) => set({ size: event.target.value.trim() === "" ? undefined : event.target.value.trim() })} />
      </Field>
      {takesRefs || refs.length > 0 ? (
        <div className="grid gap-3 rounded-lg border p-3">
          <div>
            <p className="text-xs font-medium text-muted-foreground">参考图（可选）</p>
            <p className="mt-0.5 text-xs text-muted-foreground/80">最多 {maxRefs} 张，PNG/JPEG/WebP/GIF，合计不超过 24 MiB。</p>
          </div>
          {!takesRefs ? (
            <p className="flex items-center gap-1.5 text-xs text-amber-600">
              <TriangleAlertIcon className="size-3.5 shrink-0" />
              这个图像模型不支持参考图，运行前请换一个模型或删除参考图。
            </p>
          ) : null}
          {refs.map((value, i) => (
            <div key={i} className="grid grid-cols-[1fr_auto] items-end gap-2">
              <ImageSource label={`参考图 ${i + 1}`} value={value} sources={imageReferences} invalid={invalid(`config.reference_images[${i}]`)} required
                onChange={(next) => setRefs(refs.map((r, j) => (j === i ? next : r)))} />
              <Button variant="ghost" size="icon-sm" aria-label={`删除参考图 ${i + 1}`} onClick={() => setRefs(refs.filter((_, j) => j !== i))}>
                <Trash2Icon />
              </Button>
            </div>
          ))}
          {takesRefs ? (
            <Button variant="outline" size="sm" className="justify-self-start" disabled={refs.length >= maxRefs} onClick={() => setRefs([...refs, ""])}>
              <PlusIcon />
              添加参考图
            </Button>
          ) : null}
          {imageReferences.length === 0 ? (
            <p className="text-xs text-muted-foreground">还没有可选的图片：在输入节点添加一个图片输入，或让图像生成、ComfyUI 模板、视频生成节点连到这个节点之前。</p>
          ) : null}
        </div>
      ) : null}
      <p className="text-xs text-muted-foreground">
        产出的图片是 {"{{节点ID.image}}"}：可以在输出节点的结果字段里整个引用，或整个作为后续 ComfyUI 模板节点的文件型输入、视频生成节点的首帧、尾帧或参考图、图像生成节点的参考图；不能放进提示词、模板或条件。
      </p>
    </>
  );
}

const RATIO_LABEL: Record<string, string> = { adaptive: "自适应" };

function VideoForm({
  config,
  catalog,
  references,
  imageReferences,
  invalid,
  onChange,
}: {
  config: ReturnType<typeof videoConfig>;
  catalog: VideoModelCatalog | null;
  references: Reference[];
  /** the images a frame or reference image may be: image inputs of the flow
   * and the images upstream nodes make
   * 首帧、尾帧与参考图可选的图片：编排的图片输入，以及上游节点产出的图片 */
  imageReferences: Reference[];
  invalid: (field: string) => boolean;
  onChange: (config: Record<string, unknown>) => void;
}) {
  const set = (patch: Record<string, unknown>) => {
    const next: Record<string, unknown> = { ...config, ...patch };
    for (const key of Object.keys(next)) if (next[key] === undefined) delete next[key];
    onChange(next);
  };
  const freeForm = catalog?.freeForm ?? false;
  const known = catalog === null || freeForm || catalog.models.some((m) => m.id === config.model);
  const gone = config.model !== "" && !known;
  const unavailable = catalog !== null && !catalog.available;
  const refs = config.reference_images ?? [];
  const setRefs = (next: string[]) => set({ reference_images: next.length > 0 ? next : undefined });
  const imageLinks = config.reference_image_urls ?? [];
  const videoLinks = config.reference_video_urls ?? [];
  const audioLinks = config.reference_audio_urls ?? [];
  type LinkKey = "reference_image_urls" | "reference_video_urls" | "reference_audio_urls";
  const setLinks = (key: LinkKey, next: string[]) => set({ [key]: next.length > 0 ? next : undefined });
  const linkError = (key: LinkKey) =>
    invalid(`config.${key}`) || (config[key] ?? []).some((_, i) => invalid(`config.${key}[${i}]`)) ? "有链接不可用或数量超出上限，请检查。" : undefined;
  // A model that says what it accepts limits the form to that. A setting it
  // does not take is shown while it is set, so it can be cleared.
  // 模型说明了自己接受什么时，表单只提供这些选项。模型不接受的设置在已设置时仍然显示，
  // 以便清除。
  const selected = catalog?.models.find((m) => m.id === config.model);
  const profile = selected?.profile;
  const problem = profile ? videoProblem(profile, nodeVideoUse(config)) : null;
  const wrong = (field: string) => invalid(`config.${field}`) || problem?.field === field;
  const longest = profile ? maxVideoDuration(profile, videoLinks.length) : MAX_VIDEO_DURATION;
  const maxRefs = profile ? Math.min(profile.maxReferenceImages, MAX_REFERENCE_IMAGES) : MAX_REFERENCE_IMAGES;
  const maxVideos = profile ? Math.min(profile.maxReferenceVideos, MAX_REFERENCE_VIDEOS) : MAX_REFERENCE_VIDEOS;
  const maxAudios = profile ? Math.min(profile.maxAudios, MAX_REFERENCE_AUDIOS) : MAX_REFERENCE_AUDIOS;
  const auto = !profile || profile.autoDuration;
  const needsReference = profile !== undefined && maxRefs > 0 && !profile.referencesOptional;
  const showFirst = !profile || profile.firstFrame !== "" || config.first_frame !== undefined;
  const showLast = !profile || profile.lastFrame || config.last_frame !== undefined;
  const showRefs = maxRefs > 0 || refs.length + imageLinks.length > 0;
  const showVideos = maxVideos > 0 || videoLinks.length > 0;
  const showAudios = maxAudios > 0 || audioLinks.length > 0;
  const options = (accepted: readonly string[], value: string | undefined) => (value === undefined || accepted.includes(value) ? accepted : [value, ...accepted]);
  const resolutions = options(profile?.resolutions ?? VIDEO_RESOLUTIONS, config.resolution);
  const ratios = options(profile?.ratios ?? VIDEO_RATIOS, config.ratio);
  const durationBad = config.duration !== undefined && !(auto && config.duration === -1) && (config.duration < (profile?.minDuration ?? 1) || config.duration > longest);
  return (
    <>
      {unavailable ? (
        <p className="flex items-start gap-1.5 rounded-lg bg-amber-500/10 px-3 py-2 text-xs text-amber-700 dark:text-amber-300">
          <TriangleAlertIcon className="mt-px size-3.5 shrink-0" />
          {VIDEO_UNAVAILABLE_TEXT}
        </p>
      ) : null}
      <Field label="视频模型" hint={[
        selected?.unit === "second" ? `阿里云百炼 · ${videoSecondPrices(selected)}` : "",
        freeForm ? "使用你们自己的火山方舟 Key，可以填写任意方舟模型或接入点 ID" : "",
      ].filter(Boolean).join("；") || undefined}>
        {freeForm || catalog === null ? (
          <>
            <input className={cn(fieldClass, "font-mono")} value={config.model} list={freeForm ? "video-model-options" : undefined} placeholder="例如：doubao-seedance-1-0-pro-250528"
              aria-invalid={invalid("config.model") || undefined} onChange={(event) => set({ model: event.target.value.trim() })} />
            {freeForm ? (
              <datalist id="video-model-options">
                {catalog?.models.map((m) => <option key={m.id} value={m.id}>{m.name}</option>)}
              </datalist>
            ) : null}
          </>
        ) : (
          <select className={fieldClass} value={config.model} aria-invalid={invalid("config.model") || gone || config.model === "" || undefined}
            onChange={(event) => set({ model: event.target.value })}>
            {config.model === "" ? <option value="">请选择模型</option> : null}
            {gone ? <option value={config.model}>{config.model}（当前不可用）</option> : null}
            {catalog.models.map((m) => (
              <option key={m.id} value={m.id}>
                {m.name}
              </option>
            ))}
          </select>
        )}
      </Field>
      {gone ? (
        <p className="flex items-center gap-1.5 text-xs text-amber-600">
          <TriangleAlertIcon className="size-3.5" />
          平台没有开放这个视频模型，运行前请换一个。
        </p>
      ) : null}
      {problem ? (
        <p className="flex items-center gap-1.5 text-xs text-amber-600">
          <TriangleAlertIcon className="size-3.5 shrink-0" />
          {problem.text}
        </p>
      ) : null}
      <TemplateField label="提示词" rows={6} value={config.prompt} references={references} invalid={invalid("config.prompt")}
        placeholder="例如：镜头缓缓推近，{{inputs.subject}} 在海边奔跑" onChange={(prompt) => set({ prompt })} />

      {showFirst || showLast || showRefs ? <div className="grid gap-3 rounded-lg border p-3">
        <div>
          <p className="text-xs font-medium text-muted-foreground">{profile?.firstFrame === "required" || needsReference ? "图片" : "图片（可选）"}</p>
          <p className="mt-0.5 text-xs text-muted-foreground/80">{profile
            ? profile.firstFrame === "required" ? "这个模型从首帧图片生成视频，必须设置首帧。" : needsReference ? `这个模型需要参考图或参考视频，两者合计 1 到 ${maxRefs} 个。` : maxRefs > 0 ? `可以设置首尾帧，或最多 ${maxRefs} 张参考图。${profile.framesExclusive ? "首尾帧不能与参考图、参考视频或参考音频同时使用。" : ""}` : "这个模型不接受图片。"
            : "设置首帧即图生视频；首帧与尾帧一起使用可以控制起止画面。参考图与首尾帧是否能同时使用取决于模型。"}</p>
        </div>
        {showFirst ? <ImageSource label="首帧" value={config.first_frame ?? ""} sources={imageReferences} invalid={wrong("first_frame")}
          onChange={(value) => set({ first_frame: value === "" ? undefined : value })} /> : null}
        {showLast ? <ImageSource label="尾帧" value={config.last_frame ?? ""} sources={imageReferences} invalid={wrong("last_frame")}
          onChange={(value) => set({ last_frame: value === "" ? undefined : value })} /> : null}
        {refs.map((value, i) => (
          <div key={i} className="grid grid-cols-[1fr_auto] items-end gap-2">
            <ImageSource label={`参考图 ${i + 1}`} value={value} sources={imageReferences} invalid={invalid(`config.reference_images[${i}]`)} required
              onChange={(next) => setRefs(refs.map((r, j) => (j === i ? next : r)))} />
            <Button variant="ghost" size="icon-sm" aria-label={`删除参考图 ${i + 1}`} onClick={() => setRefs(refs.filter((_, j) => j !== i))}>
              <Trash2Icon />
            </Button>
          </div>
        ))}
        {showRefs ? <>
          <Button variant="outline" size="sm" className="justify-self-start" disabled={refs.length + imageLinks.length >= maxRefs} onClick={() => setRefs([...refs, ""])}>
            <PlusIcon />
            添加参考图
          </Button>
          <div className="grid gap-1.5">
            <p className="text-xs text-muted-foreground">参考图链接（{profile ? "外链" : "外链或方舟 asset://"}，与上面的参考图合计最多 {maxRefs} 张）</p>
            <LinkList label="参考图链接" icon={<ImageIcon />} links={imageLinks} room={maxRefs - refs.length - imageLinks.length}
              error={linkError("reference_image_urls")} onChange={(next) => setLinks("reference_image_urls", next)} />
          </div>
        </> : null}
        {imageReferences.length === 0 ? (
          <p className="text-xs text-muted-foreground">还没有可选的图片：在输入节点添加一个图片输入，或让图像生成、ComfyUI 模板、视频生成节点连到这个节点之前。</p>
        ) : null}
      </div> : null}

      {showVideos || showAudios ? <div className="grid gap-3 rounded-lg border p-3">
        <div>
          <p className="text-xs font-medium text-muted-foreground">{showVideos && showAudios ? "参考视频与音频（可选）" : showVideos ? "参考视频（可选）" : "参考音频（可选）"}</p>
          <p className="mt-0.5 text-xs text-muted-foreground/80">{profile
            ? `填写外链，由阿里云百炼直接获取。${showVideos ? "参考视频的时长也计入费用。" : ""}`
            : "填写外链或方舟素材 asset:// 链接，由方舟直接获取；模型是否支持由方舟检查。"}</p>
        </div>
        {showVideos ? <div className="grid gap-1.5">
          <p className="text-xs text-muted-foreground">参考视频 {videoLinks.length}/{maxVideos}</p>
          <LinkList label="参考视频" icon={<VideoIcon />} links={videoLinks} room={maxVideos - videoLinks.length}
            error={linkError("reference_video_urls")} onChange={(next) => setLinks("reference_video_urls", next)} />
        </div> : null}
        {showAudios ? <div className="grid gap-1.5">
          <p className="text-xs text-muted-foreground">参考音频 {audioLinks.length}/{maxAudios}</p>
          <LinkList label="参考音频" icon={<AudioLinesIcon />} links={audioLinks} room={maxAudios - audioLinks.length}
            error={linkError("reference_audio_urls")} onChange={(next) => setLinks("reference_audio_urls", next)} />
        </div> : null}
      </div> : null}

      <div className="grid grid-cols-2 gap-3">
        <Field label="分辨率（可选）">
          <select className={fieldClass} value={config.resolution ?? ""} aria-invalid={wrong("resolution") || undefined}
            onChange={(event) => set({ resolution: event.target.value === "" ? undefined : event.target.value })}>
            <option value="">模型默认</option>
            {resolutions.map((r) => <option key={r} value={r}>{r}</option>)}
          </select>
        </Field>
        <Field label="宽高比（可选）" hint={profile?.ratios.length === 0 ? "跟随首帧图片" : undefined}>
          <select className={fieldClass} value={config.ratio ?? ""} aria-invalid={wrong("ratio") || undefined}
            onChange={(event) => set({ ratio: event.target.value === "" ? undefined : event.target.value })}>
            <option value="">模型默认</option>
            {ratios.map((r) => <option key={r} value={r}>{RATIO_LABEL[r] ?? r}</option>)}
          </select>
        </Field>
      </div>
      {!profile || config.output_format !== undefined ? <Field label="输出格式（可选）">
        <select className={fieldClass} value={config.output_format ?? ""} aria-invalid={wrong("output_format") || undefined}
          onChange={(event) => set({ output_format: event.target.value === "" ? undefined : event.target.value })}>
          <option value="">默认（mp4）</option>
          {VIDEO_OUTPUT_FORMATS.map((f) => <option key={f} value={f}>{f}</option>)}
        </select>
      </Field> : null}
      <Field label="时长（可选）" hint={profile ? `单位为秒，${profile.minDuration} 到 ${longest}${auto ? "，-1 表示由模型决定" : ""}；留空为 ${profile.defaultDuration} 秒` : "单位为秒；-1 表示由模型决定；留空使用模型默认"}>
        <input className={fieldClass} type="number" min={auto ? -1 : profile?.minDuration} max={longest} step={1} value={config.duration ?? ""} aria-invalid={invalid("config.duration") || durationBad || undefined}
          onChange={(event) => {
            const value = numberOrUndefined(event.target.value);
            set({ duration: value === undefined || value === 0 || !Number.isInteger(value) ? undefined : value });
          }} />
      </Field>
      <div className="grid gap-2">
        {!profile || profile.audioOptional || config.generate_audio !== undefined ? <TriState label="生成音频" value={config.generate_audio} onChange={(generate_audio) => set({ generate_audio })} /> : null}
        <TriState label="添加水印" value={config.watermark} onChange={(watermark) => set({ watermark })} />
      </div>
      <p className="text-xs text-muted-foreground">
        产出的视频是 {"{{节点ID.video}}"}，最后一帧是 {"{{节点ID.last_frame}}"}（模型返回时才有）。视频可以在输出节点的结果字段里整个引用；视频与最后一帧都可以作为后续 ComfyUI
        模板节点的文件型输入，最后一帧还可以作为后续视频节点的首帧、尾帧或参考图。生成通常需要几分钟，节点最长等待 60 分钟。
      </p>
    </>
  );
}

/** TriState sets an optional boolean: unset leaves the model's default.
 * TriState 设置一个可选的布尔值：不设置则使用模型默认。 */
function TriState({ label, value, onChange }: { label: string; value: boolean | undefined; onChange: (value: boolean | undefined) => void }) {
  return (
    <label className="flex items-center justify-between gap-2 text-sm">
      <span>{label}</span>
      <select className={cn(fieldClass, "w-32")} value={value === undefined ? "" : value ? "on" : "off"} aria-label={label}
        onChange={(event) => onChange(event.target.value === "" ? undefined : event.target.value === "on")}>
        <option value="">模型默认</option>
        <option value="on">开启</option>
        <option value="off">关闭</option>
      </select>
    </label>
  );
}

/** ImageSource picks the one image a video node's frame or reference image
 * is, the way FileSource does for a template's file input.
 *
 * ImageSource 选择视频节点的首帧、尾帧或参考图所用的那一张图片，做法同模板文件型输入的
 * FileSource。 */
function ImageSource({ label, value, sources, invalid, required, onChange }: {
  label: string;
  value: string;
  sources: Reference[];
  invalid: boolean;
  required?: boolean;
  onChange: (value: string) => void;
}) {
  const { refs, sole } = templateRefs(value);
  const canonical = sole ? `{{${refs[0].scope}.${refs[0].field}}}` : "";
  const known = sources.some((source) => source.ref === canonical);
  const chosen = known ? canonical : value;
  const stale = value.trim() !== "" && !known;
  const bad = invalid || stale || (required === true && value.trim() === "");
  return (
    <div className="grid gap-1.5">
      <label className="grid gap-1.5">
        <span className="text-xs font-medium text-muted-foreground">{label}</span>
        <select className={fieldClass} value={chosen} aria-invalid={bad || undefined} aria-label={`${label}的图片来源`} onChange={(event) => onChange(event.target.value)}>
          <option value="">{required ? "请选择图片来源" : "不设置"}</option>
          {stale ? <option value={value}>{value}（不是可用的图片来源）</option> : null}
          {sources.map((source) => (
            <option key={source.ref} value={source.ref}>
              {source.label}
            </option>
          ))}
        </select>
      </label>
      {stale ? (
        <p className="flex items-center gap-1.5 text-xs text-amber-600">
          <TriangleAlertIcon className="size-3.5 shrink-0" />
          这里只能选一张图片，请重新选择。
        </p>
      ) : null}
    </div>
  );
}

/** inputHint is the one line of facts about a workflow template input.
 * inputHint 是关于工作流模板某个输入的一行说明。 */
function inputHint(input: TemplateInput): string {
  const parts: string[] = [TEMPLATE_TYPE_LABEL[input.type]];
  parts.push(input.required ? "必填" : "选填");
  if (input.default !== undefined) parts.push(`默认 ${String(input.default)}`);
  if (input.maxLength !== undefined) parts.push(`最长 ${input.maxLength} 字符`);
  if (input.min !== undefined || input.max !== undefined) parts.push(`范围 ${input.min ?? "…"} – ${input.max ?? "…"}`);
  return parts.join(" · ");
}

function ComfyForm({
  config,
  templates,
  references,
  fileReferences,
  invalid,
  onChange,
}: {
  config: ReturnType<typeof comfyConfig>;
  templates: WorkflowTemplate[] | null;
  references: Reference[];
  /** the sources a file input may take: image and file inputs of the flow
   * and the image of an upstream node
   * 文件型输入可选的来源：编排的 image 与 file 输入，以及上游节点的 image */
  fileReferences: Reference[];
  invalid: (field: string) => boolean;
  onChange: (config: Record<string, unknown>) => void;
}) {
  const template = templates?.find((t) => t.id === config.template);
  const gone = templates !== null && config.template !== "" && !template;
  const declared = new Set(template?.inputs.map((input) => input.name));
  const stale = template ? Object.keys(config.inputs).filter((name) => !declared.has(name)) : [];
  const setInput = (name: string, value: string) => {
    const inputs = { ...config.inputs };
    if (value === "") delete inputs[name];
    else inputs[name] = value;
    onChange({ ...config, inputs });
  };
  function pick(id: string) {
    // Inputs the new template also declares keep their values; the rest would
    // only be refused at run time.
    // 新模板同样声明的输入保留取值；其余的只会在运行时被拒绝。
    const next = templates?.find((t) => t.id === id);
    const keep = new Set(next?.inputs.map((input) => input.name));
    onChange({ template: id, inputs: Object.fromEntries(Object.entries(config.inputs).filter(([name]) => keep.has(name))) });
  }
  return (
    <>
      <Field label="工作流模板">
        <select className={fieldClass} value={config.template} aria-invalid={invalid("config.template") || gone || undefined} onChange={(event) => pick(event.target.value)}>
          {templates === null ? <option value={config.template}>{config.template || "（模板列表加载失败）"}</option> : null}
          {templates !== null && config.template === "" ? <option value="">请选择模板</option> : null}
          {gone ? <option value={config.template}>{config.template}（当前不可用）</option> : null}
          {templates?.map((t) => (
            <option key={t.id} value={t.id}>
              {t.id}
            </option>
          ))}
        </select>
        {template?.description ? <span className="text-xs text-muted-foreground/80">{template.description}</span> : null}
      </Field>
      {gone ? (
        <p className="flex items-center gap-1.5 text-xs text-amber-600">
          <TriangleAlertIcon className="size-3.5" />
          这个模板当前不可用（未发布或对你不可见），运行前请换一个。
        </p>
      ) : null}
      {template ? (
        <div className="grid gap-3">
          <div>
            <p className="text-xs font-medium text-muted-foreground">模板输入</p>
            <p className="mt-0.5 text-xs text-muted-foreground/80">留空则使用模板自己的默认值；可以用「插入变量」引用输入或上游结果。</p>
          </div>
          {template.inputs.length === 0 ? <p className="text-xs text-muted-foreground">这个模板没有输入。</p> : null}
          {template.inputs.map((input) =>
            input.type === "file" ? (
              <FileSource key={input.name} input={input} value={config.inputs[input.name] ?? ""} sources={fileReferences} invalid={invalid(`config.inputs.${input.name}`)}
                onChange={(value) => setInput(input.name, value)} />
            ) : (
              <TemplateField key={input.name} label={`${input.name}（${inputHint(input)}）`} rows={input.type === "string" ? 3 : 1} single={input.type !== "string"}
                value={config.inputs[input.name] ?? ""} references={references} invalid={invalid(`config.inputs.${input.name}`)}
                placeholder={input.default !== undefined ? String(input.default) : undefined} onChange={(value) => setInput(input.name, value)} />
            )
          )}
          {stale.map((name) => (
            <div key={name} className="flex items-center gap-2 rounded-lg border border-amber-500 p-2 text-xs">
              <TriangleAlertIcon className="size-3.5 shrink-0 text-amber-600" />
              <span className="min-w-0 flex-1 truncate">
                <span className="font-mono">{name}</span>：模板没有这个输入
              </span>
              <Button variant="ghost" size="icon-sm" aria-label={`移除输入 ${name}`} onClick={() => setInput(name, "")}>
                <Trash2Icon />
              </Button>
            </div>
          ))}
          {template.outputs.length > 0 ? (
            <p className="text-xs text-muted-foreground">模板产出：{template.outputs.map((o) => o.name).join("、")}。</p>
          ) : null}
        </div>
      ) : templates !== null && config.template === "" ? (
        <p className="text-xs text-muted-foreground">选择模板后，在这里为它的输入赋值。</p>
      ) : null}
      <p className="text-xs text-muted-foreground">
        第一张图片是 {"{{节点ID.image}}"}，全部产物是 {"{{节点ID.artifacts}}"}。它们可以在输出节点的结果字段里整个引用；{"{{节点ID.image}}"} 还可以整个作为后续
        ComfyUI 模板节点的文件型输入，或视频生成节点的首帧、尾帧或参考图，{"{{节点ID.artifacts}}"} 不行。
      </p>
    </>
  );
}

/** FileSource picks where a workflow template's file input gets its file: a
 * file input of the flow, or the image an upstream node makes. It is a choice
 * among those and nothing typed, since only one whole file may go there. A
 * value that is no longer one of them (a removed input, a hand-written text)
 * stays visible, marked, so it can be replaced.
 *
 * FileSource 选择工作流模板的文件型输入从哪里取文件：编排的文件输入，或上游节点产出的图片。
 * 只能在这些里选而不能键入，因为那里只能整个放一个文件。不再属于它们的取值（已删除的输入、
 * 手写的文本）仍保持可见并加以标注，以便替换。 */
function FileSource({ input, value, sources, invalid, onChange }: { input: TemplateInput; value: string; sources: Reference[]; invalid: boolean; onChange: (value: string) => void }) {
  const { refs, sole } = templateRefs(value);
  // Written as {{ inputs.photo }}, it is still the source {{inputs.photo}}.
  // 写成 {{ inputs.photo }} 时，它仍是来源 {{inputs.photo}}。
  const canonical = sole ? `{{${refs[0].scope}.${refs[0].field}}}` : "";
  const known = sources.some((source) => source.ref === canonical);
  const chosen = known ? canonical : value;
  const stale = value.trim() !== "" && !known;
  const bad = invalid || stale || (input.required && input.default === undefined && value.trim() === "");
  return (
    <div className="grid gap-1.5">
      <label className="grid gap-1.5">
        <span className="text-xs font-medium text-muted-foreground">
          <span className="font-mono">{input.name}</span>（{inputHint(input)}）
        </span>
        <select className={fieldClass} value={chosen} aria-invalid={bad || undefined} aria-label={`${input.name} 的文件来源`} onChange={(event) => onChange(event.target.value)}>
          <option value="">{input.required && input.default === undefined ? "请选择文件来源" : "不设置（使用模板默认值）"}</option>
          {stale ? <option value={value}>{value}（不是可用的文件来源）</option> : null}
          {sources.map((source) => (
            <option key={source.ref} value={source.ref}>
              {source.label}
            </option>
          ))}
        </select>
      </label>
      {stale ? (
        <p className="flex items-center gap-1.5 text-xs text-amber-600">
          <TriangleAlertIcon className="size-3.5 shrink-0" />
          这里只能选一个文件来源，请重新选择。
        </p>
      ) : null}
      {sources.length === 0 ? (
        <p className="text-xs text-muted-foreground">
          还没有可选的文件来源：在输入节点添加一个图片或文件输入，或让图像生成、ComfyUI 模板、视频生成节点连到这个节点之前。
        </p>
      ) : null}
    </div>
  );
}

function ConditionForm({
  node,
  references,
  invalid,
  onChange,
}: {
  node: ReturnType<typeof conditionConfig>;
  references: Reference[];
  invalid: (field: string) => boolean;
  onChange: (config: Record<string, unknown>) => void;
}) {
  const operator = OPERATORS.find((o) => o.value === node.op);
  return (
    <>
      <TemplateField label="比较的值" rows={2} single clearable value={node.left} references={references} invalid={invalid("config.left")}
        placeholder="{{draft.text}}" onChange={(left) => onChange({ ...node, left })} />
      <Field label="比较方式">
        <select className={fieldClass} value={node.op} onChange={(event) => onChange({ ...node, op: event.target.value })}>
          {OPERATORS.map((o) => (
            <option key={o.value} value={o.value}>
              {o.label}
            </option>
          ))}
        </select>
      </Field>
      {operator?.unary ? null : (
        <TemplateField label={operator?.numeric ? "与之比较的数字" : "与之比较的文本"} single clearable value={node.right ?? ""} references={references}
          invalid={invalid("config.right")} placeholder={operator?.numeric ? "7" : "TODO"} onChange={(right) => onChange({ ...node, right })} />
      )}
      <p className="text-xs text-muted-foreground">两侧会先去掉首尾空白。结果为「是」时走右侧上方的连接点，「否」时走下方的连接点。</p>
    </>
  );
}

function InputsEditor({ inputs, issues, onChange }: { inputs: FlowInput[]; issues: FlowIssue[]; onChange: (inputs: FlowInput[]) => void }) {
  const update = (i: number, next: FlowInput) => onChange(inputs.map((input, j) => (j === i ? next : input)));
  return (
    <div className="grid gap-3">
      <div>
        <p className="text-xs font-medium text-muted-foreground">运行时输入</p>
        <p className="mt-0.5 text-xs text-muted-foreground/80">
          每次运行时填写，在任何节点中以 {"{{inputs.名称}}"} 引用。图片与文件输入在运行时上传，只能整个作为结果字段的取值，或整个填入 ComfyUI 模板的文件型输入；图片输入还可以整个作为视频生成节点的首帧、尾帧或参考图。
        </p>
      </div>
      {inputs.map((input, i) => {
        const invalid = issues.some((issue) => issue.field === `inputs.${input.name}` || issue.field.startsWith(`inputs.${input.name}.`) || issue.field.startsWith(`inputs[${i}]`));
        return (
          <div key={i} className={cn("grid gap-2 rounded-lg border p-3", invalid && "border-destructive")}>
            <div className="grid grid-cols-[1fr_auto_auto] gap-2">
              <input className={cn(fieldClass, "font-mono")} value={input.name} aria-label="变量名" aria-invalid={!isIdentifier(input.name) || undefined}
                onChange={(event) => update(i, { ...input, name: event.target.value })} />
              <select className={cn(fieldClass, "w-20")} value={input.type} aria-label="类型"
                onChange={(event) => update(i, { ...input, type: event.target.value as InputType, default: undefined })}>
                {(Object.keys(INPUT_TYPE_LABEL) as InputType[]).map((type) => (
                  <option key={type} value={type}>
                    {INPUT_TYPE_LABEL[type]}
                  </option>
                ))}
              </select>
              <Button variant="ghost" size="icon-sm" aria-label="删除输入" onClick={() => onChange(inputs.filter((_, j) => j !== i))}>
                <Trash2Icon />
              </Button>
            </div>
            <input className={fieldClass} value={input.label ?? ""} maxLength={100} placeholder="显示名称（可选）" aria-label="显示名称"
              onChange={(event) => update(i, { ...input, label: event.target.value })} />
            <div className="flex items-center gap-3">
              <label className="flex items-center gap-1.5 text-sm">
                <input type="checkbox" checked={input.required} onChange={(event) => update(i, { ...input, required: event.target.checked })} />
                必填
              </label>
              {isFileInput(input) ? (
                <span className="text-xs text-muted-foreground">运行时上传{input.type === "image" ? "图片" : "文件"}，不能设默认值。</span>
              ) : input.type === "boolean" ? (
                <label className="flex items-center gap-1.5 text-sm">
                  <input type="checkbox" checked={input.default === true} onChange={(event) => update(i, { ...input, default: event.target.checked })} />
                  默认为「是」
                </label>
              ) : (
                <input className={fieldClass} type={input.type === "number" ? "number" : "text"} value={input.default === undefined ? "" : String(input.default)}
                  placeholder="默认值（可选）" aria-label="默认值"
                  onChange={(event) => {
                    const text = event.target.value;
                    update(i, { ...input, default: text === "" ? undefined : input.type === "number" ? numberOrUndefined(text) : text });
                  }} />
              )}
            </div>
          </div>
        );
      })}
      <Button variant="outline" size="sm" className="justify-self-start"
        onClick={() => onChange([...inputs, { name: `input_${inputs.length + 1}`, type: "text", required: false }])}>
        <PlusIcon />
        添加输入
      </Button>
    </div>
  );
}

function OutputsEditor({ def, outputs, references, issues, onChange }: { def: FlowDefinition; outputs: FlowOutput[]; references: Reference[]; issues: FlowIssue[]; onChange: (outputs: FlowOutput[]) => void }) {
  const artifacts = artifactOutputs(def);
  const update = (i: number, next: FlowOutput) => onChange(outputs.map((output, j) => (j === i ? next : output)));
  return (
    <div className="grid gap-3">
      <div>
        <p className="text-xs font-medium text-muted-foreground">结果字段</p>
        <p className="mt-0.5 text-xs text-muted-foreground/80">运行结束后展示的内容，通常引用某个上游节点的结果。图片与文件结果要在这里整个引用，不能与其他文字混写。</p>
      </div>
      {outputs.map((output, i) => {
        const invalid = issues.some((issue) => issue.field.startsWith(`outputs.${output.name}`) || issue.field.startsWith(`outputs[${i}]`));
        return (
          <div key={i} className={cn("grid gap-2 rounded-lg border p-3", invalid && "border-destructive")}>
            <div className="flex gap-2">
              <input className={cn(fieldClass, "font-mono")} value={output.name} aria-label="字段名" aria-invalid={!isIdentifier(output.name) || undefined}
                onChange={(event) => update(i, { ...output, name: event.target.value })} />
              <Button variant="ghost" size="icon-sm" aria-label="删除结果字段" onClick={() => onChange(outputs.filter((_, j) => j !== i))}>
                <Trash2Icon />
              </Button>
            </div>
            <TemplateField label="取值" single clearable value={output.ref} references={references} invalid={invalid} placeholder="{{draft.text}}"
              onChange={(ref) => update(i, { ...output, ref })} />
            {artifacts[output.name] ? (
              <p className="text-xs text-muted-foreground">
                {artifacts[output.name] === "image" ? "这是一张图片" : artifacts[output.name] === "file" ? "这是一个文件" : "这是一组产物文件"}，运行结果里会直接展示并可下载。需要整个引用，不能和其他文字混写。
              </p>
            ) : null}
          </div>
        );
      })}
      <Button variant="outline" size="sm" className="justify-self-start"
        onClick={() => onChange([...outputs, { name: `result_${outputs.length + 1}`, ref: references.find((r) => !r.ref.startsWith("{{inputs."))?.ref ?? "" }])}>
        <PlusIcon />
        添加结果字段
      </Button>
    </div>
  );
}
