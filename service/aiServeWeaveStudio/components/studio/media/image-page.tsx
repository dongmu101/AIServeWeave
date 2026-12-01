"use client";

import * as React from "react";
import { ImageIcon } from "lucide-react";

import { Field, ModelPicker, fieldClass, type PickerModel } from "@/components/studio/media/parts";
import { MediaWorkspace, type HistoryLoad } from "@/components/studio/media/workspace";
import type { ImageModelCatalog } from "@/lib/studio/flow-catalog";
import { IMAGE_RATIOS, IMAGE_RESOLUTIONS, MAX_IMAGE_COUNT, buildGenerationBody, formToJSON, imageEntryForm, imageParams, imageSize, jsonToImageForm, newImageForm, sizeParts, type ImageForm } from "@/lib/studio/media";
import { IMAGE_EXAMPLES } from "@/lib/studio/media-examples";

/** ImagePage generates images from a form. / ImagePage 用表单生成图片。 */
export function ImagePage({ catalog, error, history }: { catalog: ImageModelCatalog | null; error: string; history: HistoryLoad }) {
  const fresh = React.useCallback((): ImageForm => ({ ...newImageForm(), model: catalog && !catalog.defaultAvailable ? (catalog.models[0]?.id ?? "") : "" }), [catalog]);
  const [form, setForm] = React.useState(fresh);
  const [errors, setErrors] = React.useState<Record<string, string>>({});
  const set = (patch: Partial<ImageForm>) => setForm((current) => ({ ...current, ...patch }));

  const charge = catalog && !catalog.billed ? "不扣点" : "";
  const models: PickerModel[] = (catalog?.models ?? []).map((m) => ({ id: m.id, name: m.name, detail: [m.id, charge].filter(Boolean).join(" · ") }));
  if (catalog?.defaultAvailable) models.unshift({ id: "", name: "部署默认", detail: ["部署自己的图像生成，可以设置尺寸", charge].filter(Boolean).join(" · ") });

  const parts = sizeParts(form.size);
  const blocked = error ? `图像模型加载失败：${error}`
    : models.length === 0 ? "没有可用的图像模型，请联系管理员。"
    : !models.some((m) => m.id === form.model) ? "请选择一个图像模型。"
    : form.prompt.trim() === "" ? "请填写提示词。" : "";
  return (
    <MediaWorkspace
      kind="image"
      heading="图像"
      subtitle="用提示词生成图片"
      json={formToJSON(imageParams(form))}
      applyJson={(text) => {
        const parsed = jsonToImageForm(text);
        if (!parsed.ok) return parsed.error;
        setForm(parsed.form);
        return "";
      }}
      cost={charge}
      blocked={blocked}
      body={() => buildGenerationBody("image", imageParams(form))}
      examples={IMAGE_EXAMPLES}
      initial={history}
      emptyText="暂无生成的图片"
      onErrors={setErrors}
      onReset={() => setForm(fresh())}
      onExample={(example) => setForm((current) => ({ ...example.form, model: current.model }))}
      onAgain={(entry) => setForm(imageEntryForm(entry))}
      form={
        <>
          <div className="grid gap-1.5">
            <ModelPicker value={form.model} models={models} icon={<ImageIcon />} onChange={(model) => set({ model })} />
            {errors["params.model"] ? <p role="alert" className="text-xs text-destructive">{errors["params.model"]}</p> : null}
          </div>
          <Field label="提示词" error={errors["params.prompt"] ?? errors["inputs.prompt"]}>
            <textarea className={fieldClass} rows={6} value={form.prompt} placeholder="描述你想要的画面" onChange={(event) => set({ prompt: event.target.value })} />
          </Field>
          {form.model === "" && catalog?.defaultAvailable ? (
            <>
              <Field label="分辨率" error={errors["params.size"]}>
                <select className={fieldClass} value={form.size === "" ? "" : (parts?.resolution ?? "custom")}
                  onChange={(event) => {
                    const value = event.target.value;
                    if (value === "custom") return;
                    set({ size: value === "" ? "" : imageSize(value as (typeof IMAGE_RESOLUTIONS)[number], parts?.ratio ?? "1:1") });
                  }}>
                  <option value="">由模型决定</option>
                  {IMAGE_RESOLUTIONS.map((r) => <option key={r} value={r}>{r}</option>)}
                  {form.size !== "" && parts === null ? <option value="custom">自定义（{form.size}）</option> : null}
                </select>
              </Field>
              {parts ? (
                <Field label="宽高比" hint={`输出 ${form.size}`}>
                  <select className={fieldClass} value={parts.ratio} onChange={(event) => set({ size: imageSize(parts.resolution, event.target.value) })}>
                    {IMAGE_RATIOS.map((r) => <option key={r} value={r}>{r}</option>)}
                  </select>
                </Field>
              ) : null}
            </>
          ) : (
            <p className="text-xs text-muted-foreground">指定图像模型时由模型决定尺寸，只有「部署默认」可以设置分辨率与宽高比。</p>
          )}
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
