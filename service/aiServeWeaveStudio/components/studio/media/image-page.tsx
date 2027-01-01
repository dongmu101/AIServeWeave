"use client";

import * as React from "react";
import { ImageIcon } from "lucide-react";

import { Field, ModelPicker, SlotRow, fieldClass, type PickerModel } from "@/components/studio/media/parts";
import { MediaWorkspace, type HistoryLoad } from "@/components/studio/media/workspace";
import { imageCharge, imageReferenceLimit, type ImageModelCatalog } from "@/lib/studio/flow-catalog";
import { MAX_IMAGE_REFERENCE_IMAGES } from "@/lib/studio/flows";
import {
  IMAGE_RATIOS, IMAGE_RESOLUTIONS, MAX_IMAGE_COUNT, buildGenerationBody, emptySlots, formToJSON, imageEntryForm, imageParams, imageReferencesTooLarge, imageSize,
  jsonToImageForm, newImageForm, sizeParts, type ImageForm, type Slot, type VideoSlots,
} from "@/lib/studio/media";
import { IMAGE_EXAMPLES } from "@/lib/studio/media-examples";

const RESOLUTION_LABEL: Record<(typeof IMAGE_RESOLUTIONS)[number], string> = { "1k": "1K", "2k": "2K", "4k": "4K" };

/** ImagePage generates images from a form. Reference images are kept when
 * the model changes to one that does not take them, but are not sent then.
 * ImagePage 用表单生成图片。切换到不接受参考图的模型时，已选的参考图保留但不发送。 */
export function ImagePage({ catalog, error, history }: { catalog: ImageModelCatalog | null; error: string; history: HistoryLoad }) {
  const fresh = React.useCallback((): ImageForm => ({ ...newImageForm(), model: catalog && !catalog.defaultAvailable ? (catalog.models[0]?.id ?? "") : "" }), [catalog]);
  const [form, setForm] = React.useState(fresh);
  // An image has reference images only; its frames stay null.
  // 图像只有参考图，首尾帧始终为 null。
  const [slots, setSlots] = React.useState<VideoSlots>(emptySlots);
  const [errors, setErrors] = React.useState<Record<string, string>>({});
  const set = (patch: Partial<ImageForm>) => setForm((current) => ({ ...current, ...patch }));
  const setRefs = (refs: Slot[]) => setSlots((current) => ({ ...current, refs }));
  const upload = (file: File): Slot => ({ kind: "upload", file });

  const selected = catalog?.models.find((m) => m.id === form.model);
  const openai = selected?.provider === "openai";
  const apimart = selected?.provider === "apimart" || form.model === "gemini-nano-banana-3";
  const maxRefs = apimart ? 14 : selected ? imageReferenceLimit(selected) : MAX_IMAGE_REFERENCE_IMAGES;
  const charge = catalog ? "不扣费" : "";
  const models: PickerModel[] = (catalog?.models ?? []).map((m) => ({ id: m.id, name: m.name, detail: [m.id, m.referenceImages ? "支持参考图" : "", imageCharge(m, charge)].filter(Boolean).join(" · ") }));
  if (catalog?.defaultAvailable) models.unshift({ id: "", name: "部署默认", detail: ["部署自己的图像生成，按设置的尺寸输出", charge].filter(Boolean).join(" · ") });

  const takesRefs = form.model !== "" && (selected?.referenceImages ?? false);
  const refs = takesRefs ? slots.refs : [];
  const parts = sizeParts(form.size);
  const blocked = error ? `图像模型加载失败：${error}`
    : models.length === 0 ? "没有可用的图像模型，请联系管理员。"
    : !models.some((m) => m.id === form.model) ? "请选择一个图像模型。"
    : form.prompt.trim() === "" ? "请填写提示词。"
    : refs.length > maxRefs ? `当前模型最多接受 ${maxRefs} 张参考图。`
    : openai && refs.some((r) => r.kind === "upload" && r.file.type === "image/gif") ? "OpenAI 参考图请使用 PNG、JPEG 或 WebP。"
    : apimart && refs.some((r) => r.kind === "upload" && r.file.size > 20 * 1024 * 1024) ? "APIMart 单张参考图不能超过 20 MiB。"
    : imageReferencesTooLarge(refs) ? "参考图合计超过 24 MiB，请换小一点的图片或减少张数。" : "";
  return (
    <MediaWorkspace
      kind="image"
      heading="图像"
      subtitle={takesRefs ? "用提示词与参考图生成图片" : "用提示词生成图片"}
      json={formToJSON(imageParams(form))}
      applyJson={(text) => {
        const parsed = jsonToImageForm(text);
        if (!parsed.ok) return parsed.error;
        setForm(parsed.form);
        return "";
      }}
      cost={imageCharge(selected, charge, form.count)}
      blocked={blocked}
      body={() => buildGenerationBody("image", imageParams(form), { ...emptySlots(), refs })}
      examples={IMAGE_EXAMPLES}
      initial={history}
      emptyText="暂无生成的图片"
      onErrors={setErrors}
      onReset={() => {
        setForm(fresh());
        setSlots(emptySlots());
      }}
      onExample={(example) => {
        setForm((current) => ({ ...example.form, model: current.model }));
        setSlots(emptySlots());
      }}
      onAgain={(entry) => {
        setForm(imageEntryForm(entry));
        setSlots(entry.slots);
      }}
      form={
        <>
          <div className="grid gap-1.5">
            <a className="text-sm font-medium text-primary underline underline-offset-4" href="/media/design?new=1">打开 AI 图片编辑器 ↗</a>
            <ModelPicker value={form.model} models={models} icon={<ImageIcon />} onChange={(model) => set({ model })} />
            {errors["params.model"] ? <p role="alert" className="text-xs text-destructive">{errors["params.model"]}</p> : null}
          </div>
          <Field label="提示词" error={errors["params.prompt"] ?? errors["inputs.prompt"]}>
            <textarea className={fieldClass} rows={6} value={form.prompt} placeholder="描述你想要的画面" onChange={(event) => set({ prompt: event.target.value })} />
          </Field>
          {takesRefs ? (
            <div className="grid gap-2">
              <div className="flex items-baseline justify-between gap-3">
                <p className="text-sm font-medium">参考图像</p>
                <p className="text-xs text-muted-foreground">{slots.refs.length}/{maxRefs}</p>
              </div>
              {slots.refs.map((slot, i) => (
                <SlotRow key={i} label={`参考图 ${i + 1}`} slot={slot} error={errors[`inputs.ref_${i + 1}`]}
                  onPick={([file]) => setRefs(slots.refs.map((ref, j) => (j === i ? upload(file) : ref)))}
                  onRemove={() => setRefs(slots.refs.filter((_, j) => j !== i))} />
              ))}
              {slots.refs.length < maxRefs ? (
                <SlotRow label="参考图" slot={null} multiple onPick={(files) => setRefs([...slots.refs, ...files.map(upload)].slice(0, maxRefs))} />
              ) : null}
              <p className="text-xs text-muted-foreground">最多 {maxRefs} 张，PNG/JPEG/WebP{openai ? "" : "/GIF"}，{apimart ? "单张不超过 20 MiB，" : ""}合计不超过 24 MiB。</p>
            </div>
          ) : slots.refs.length > 0 ? (
            <div className="flex items-center justify-between gap-3 text-xs text-muted-foreground">
              <p>已选的 {slots.refs.length} 张参考图不会发送：这个模型不支持参考图。</p>
              <button type="button" className="shrink-0 underline underline-offset-2 hover:text-foreground" onClick={() => setRefs([])}>清空</button>
            </div>
          ) : null}
          <Field label="分辨率" error={errors["params.size"]}>
            <select className={fieldClass} value={form.size === "" ? "" : (parts?.resolution ?? "custom")}
              onChange={(event) => {
                const value = event.target.value;
                if (value === "custom") return;
                set({ size: value === "" ? "" : imageSize(value as (typeof IMAGE_RESOLUTIONS)[number], parts?.ratio ?? "1:1") });
              }}>
              <option value="">由模型决定</option>
              {IMAGE_RESOLUTIONS.map((r) => <option key={r} value={r}>{RESOLUTION_LABEL[r]}</option>)}
              {form.size !== "" && parts === null ? <option value="custom">自定义（{form.size}）</option> : null}
            </select>
          </Field>
          {parts ? (
            <Field label="宽高比" hint={form.model === "" ? `输出 ${form.size}` : `提示 ${form.size}`}>
              <select className={fieldClass} value={parts.ratio} onChange={(event) => set({ size: imageSize(parts.resolution, event.target.value) })}>
                {IMAGE_RATIOS.map((r) => <option key={r} value={r}>{r}</option>)}
              </select>
            </Field>
          ) : null}
          {form.model !== "" ? (
            <p className="text-xs text-muted-foreground">图像模型无法精确控制尺寸：分辨率与宽高比只作为提示交给模型，实际尺寸可能不同。</p>
          ) : null}
          <Field label="图像数量" error={errors["params.count"]}>
            <select className={fieldClass} value={form.count} onChange={(event) => set({ count: Number(event.target.value) })}>
              {Array.from({ length: MAX_IMAGE_COUNT }, (_, i) => <option key={i + 1} value={i + 1}>{i + 1}</option>)}
            </select>
          </Field>
        </>
      }
    />
  );
}
