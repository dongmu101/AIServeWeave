"use client";

import * as React from "react";
import { AudioLinesIcon, FilmIcon, ImageIcon, VideoIcon } from "lucide-react";
import { cn } from "cn";

import { Checkbox, Field, LinkList, ModelPicker, SlotRow, fieldClass, type PickerModel } from "@/components/studio/media/parts";
import { MediaWorkspace, type HistoryLoad } from "@/components/studio/media/workspace";
import type { VideoModel, VideoModelCatalog } from "@/lib/studio/flow-catalog";
import { MAX_REFERENCE_AUDIOS, MAX_REFERENCE_IMAGES, MAX_REFERENCE_VIDEOS, VIDEO_OUTPUT_FORMATS, VIDEO_RATIOS, VIDEO_RESOLUTIONS } from "@/lib/studio/flows";
import { VIDEO_DURATION, buildGenerationBody, costText, emptySlots, formToJSON, formatCredits, jsonToVideoForm, newVideoForm, videoCost, videoEntryForm, videoParams, type Slot, type VideoForm, type VideoSlots } from "@/lib/studio/media";
import { VIDEO_EXAMPLES } from "@/lib/studio/media-examples";

/** VideoPage generates videos from a form. / VideoPage 用表单生成视频。 */
export function VideoPage({ catalog, error, history }: { catalog: VideoModelCatalog | null; error: string; history: HistoryLoad }) {
  const fresh = React.useCallback((): VideoForm => ({ ...newVideoForm(), model: catalog?.models[0]?.id ?? "" }), [catalog]);
  const [form, setForm] = React.useState(fresh);
  const [slots, setSlots] = React.useState<VideoSlots>(emptySlots);
  const [errors, setErrors] = React.useState<Record<string, string>>({});
  const set = (patch: Partial<VideoForm>) => setForm((current) => ({ ...current, ...patch }));
  const setSlot = (patch: Partial<VideoSlots>) => setSlots((current) => ({ ...current, ...patch }));
  const upload = (file: File): Slot => ({ kind: "upload", file });
  // Uploaded and linked reference images share one limit.
  // 上传与链接的参考图共用一个上限。
  const refCount = slots.refs.length + form.imageLinks.length;

  const source = catalog?.source ?? "";
  const freeForm = catalog?.freeForm ?? false;
  const models: PickerModel[] = (catalog?.models ?? []).map((m: VideoModel) => {
    const second = videoCost({ ...form, duration: 1 }, m, source);
    const price = second.kind === "estimate" ? `≈ ${formatCredits(second.credits)} 点/秒` : costText(second);
    return { id: m.id, name: m.name, detail: ["火山方舟", price].filter(Boolean).join(" · ") };
  });
  const cost = costText(videoCost(form, catalog?.models.find((m) => m.id === form.model), source));
  const blocked = error ? `视频模型加载失败：${error}`
    : !catalog?.available ? "还没有可用的火山方舟 Key：请租户管理员在控制台配置，或联系运维配置平台 Key。"
    : form.model.trim() === "" ? "请选择一个视频模型。"
    : !freeForm && !models.some((m) => m.id === form.model) ? "这个视频模型当前不可用，请换一个。"
    : form.prompt.trim() === "" ? "请填写提示词。" : "";
  return (
    <MediaWorkspace
      kind="video"
      heading="视频"
      subtitle={source === "tenant" ? "使用你们自己的火山方舟 Key" : source === "platform" ? "使用平台的火山方舟 Key" : "用提示词与图片生成视频"}
      json={formToJSON(videoParams(form))}
      applyJson={(text) => {
        const parsed = jsonToVideoForm(text);
        if (!parsed.ok) return parsed.error;
        setForm(parsed.form);
        return "";
      }}
      cost={cost}
      blocked={blocked}
      body={() => buildGenerationBody("video", videoParams(form), slots)}
      examples={VIDEO_EXAMPLES}
      initial={history}
      emptyText="暂无生成的视频"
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
        setForm(videoEntryForm(entry));
        setSlots(entry.slots);
      }}
      form={
        <>
          <div className="grid gap-2">
            {models.length > 0 || !freeForm ? <ModelPicker value={form.model} models={models} icon={<FilmIcon />} onChange={(model) => set({ model })} /> : null}
            {freeForm ? (
              <Field label="模型或接入点 ID" hint="使用自己的 Key，可以填写任意模型或接入点 ID">
                <input className={cn(fieldClass, "font-mono")} value={form.model} placeholder="例如：doubao-seedance-1-0-pro-250528" onChange={(event) => set({ model: event.target.value.trim() })} />
              </Field>
            ) : null}
            {errors["params.model"] ? <p role="alert" className="text-xs text-destructive">{errors["params.model"]}</p> : null}
          </div>
          <Field label="提示词" error={errors["params.prompt"] ?? errors["inputs.prompt"]}>
            <textarea className={fieldClass} rows={7} value={form.prompt} placeholder="描述画面、镜头与声音" onChange={(event) => set({ prompt: event.target.value })} />
          </Field>
          <div className="grid gap-2 text-sm">
            <div className="flex items-center justify-between gap-3">
              <span className="font-medium">时长</span>
              <span className="flex items-center gap-3 text-muted-foreground">
                <label className="flex items-center gap-1.5">
                  <input type="checkbox" className="size-4 accent-foreground" checked={form.duration === -1} onChange={(event) => set({ duration: event.target.checked ? -1 : VIDEO_DURATION.initial })} />
                  自动
                </label>
                <span className="w-10 text-right tabular-nums">{form.duration === -1 ? "—" : `${form.duration}s`}</span>
              </span>
            </div>
            <input type="range" aria-label="时长（秒）" className="w-full accent-foreground disabled:opacity-40" min={VIDEO_DURATION.min} max={Math.max(VIDEO_DURATION.max, form.duration)} step={1}
              disabled={form.duration === -1} value={form.duration === -1 ? VIDEO_DURATION.initial : form.duration} onChange={(event) => set({ duration: Number(event.target.value) })} />
            {errors["params.duration"] ? <p role="alert" className="text-xs text-destructive">{errors["params.duration"]}</p> : <p className="text-xs text-muted-foreground">能用的时长取决于模型；自动表示由模型决定。</p>}
          </div>
          <Field label="宽高比" error={errors["params.ratio"]}>
            <select className={fieldClass} value={form.ratio} onChange={(event) => set({ ratio: event.target.value as VideoForm["ratio"] })}>
              {VIDEO_RATIOS.map((r) => <option key={r} value={r}>{r === "adaptive" ? "自适应" : r}</option>)}
            </select>
          </Field>
          <Field label="分辨率" error={errors["params.resolution"]}>
            <select className={fieldClass} value={form.resolution} onChange={(event) => set({ resolution: event.target.value as VideoForm["resolution"] })}>
              {VIDEO_RESOLUTIONS.map((r) => <option key={r} value={r}>{r}</option>)}
            </select>
          </Field>
          <Field label="输出格式" error={errors["params.output_format"]}>
            <select className={fieldClass} value={form.outputFormat} onChange={(event) => set({ outputFormat: event.target.value as VideoForm["outputFormat"] })}>
              {VIDEO_OUTPUT_FORMATS.map((f) => <option key={f} value={f}>{f}</option>)}
            </select>
          </Field>
          <div className="grid gap-3">
            <Checkbox label="生成音频" checked={form.generateAudio} onChange={(generateAudio) => set({ generateAudio })} />
            <Checkbox label="水印" checked={form.watermark} onChange={(watermark) => set({ watermark })} />
          </div>
          <div className="grid gap-3">
            <div>
              <p className="text-sm font-medium">首帧与尾帧</p>
              <p className="text-xs text-muted-foreground">设置首帧即图生视频，首帧与尾帧一起可以控制起止画面。</p>
            </div>
            {([["firstFrame", "首帧", "first_frame"], ["lastFrame", "尾帧", "last_frame"]] as const).map(([key, label, name]) => (
              <div key={key} className="grid gap-1.5">
                <p className="text-xs text-muted-foreground">{label}</p>
                <SlotRow label={label} slot={slots[key]} error={errors[`inputs.${name}`]} onPick={([file]) => setSlot({ [key]: upload(file) })} onRemove={() => setSlot({ [key]: null })} />
              </div>
            ))}
          </div>
          <div className="grid gap-2">
            <div className="flex items-baseline justify-between gap-3">
              <p className="text-sm font-medium">参考图</p>
              <p className="text-xs text-muted-foreground">{refCount}/{MAX_REFERENCE_IMAGES}</p>
            </div>
            {slots.refs.map((slot, i) => (
              <SlotRow key={i} label={`参考图 ${i + 1}`} slot={slot} error={errors[`inputs.ref_${i + 1}`]}
                onPick={([file]) => setSlot({ refs: slots.refs.map((ref, j) => (j === i ? upload(file) : ref)) })}
                onRemove={() => setSlot({ refs: slots.refs.filter((_, j) => j !== i) })} />
            ))}
            {refCount < MAX_REFERENCE_IMAGES ? (
              <SlotRow label="参考图" slot={null} multiple onPick={(files) => setSlot({ refs: [...slots.refs, ...files.map(upload)].slice(0, MAX_REFERENCE_IMAGES - form.imageLinks.length) })} />
            ) : null}
            <LinkList label="参考图链接" icon={<ImageIcon />} placeholder="https://example.com/reference.png 或 asset://…" links={form.imageLinks}
              room={MAX_REFERENCE_IMAGES - refCount} error={errors["params.reference_image_urls"]} onChange={(imageLinks) => set({ imageLinks })} />
            {errors["params.reference_images"] ? <p role="alert" className="text-xs text-destructive">{errors["params.reference_images"]}</p> : null}
            <p className="text-xs text-muted-foreground">可上传图片，也可填写外链或方舟素材 asset:// 链接，两者合计最多 {MAX_REFERENCE_IMAGES} 张。参考图与首尾帧能否同时使用取决于模型。</p>
          </div>
          {([
            ["videoLinks", "参考视频", <VideoIcon key="v" />, "https://example.com/reference.mp4 或 asset://…", MAX_REFERENCE_VIDEOS, "reference_video_urls"],
            ["audioLinks", "参考音频", <AudioLinesIcon key="a" />, "https://example.com/reference.mp3 或 asset://…", MAX_REFERENCE_AUDIOS, "reference_audio_urls"],
          ] as const).map(([key, label, icon, placeholder, max, param]) => (
            <div key={key} className="grid gap-2">
              <div className="flex items-baseline justify-between gap-3">
                <p className="text-sm font-medium">{label}</p>
                <p className="text-xs text-muted-foreground">{form[key].length}/{max}</p>
              </div>
              <LinkList label={label} icon={icon} placeholder={placeholder} links={form[key]} room={max - form[key].length}
                error={errors[`params.${param}`]} onChange={(links) => set({ [key]: links })} />
            </div>
          ))}
          <p className="-mt-2 text-xs text-muted-foreground">参考视频与音频只支持外链或方舟素材 asset:// 链接，由方舟直接获取；模型是否支持、支持几个由方舟检查。</p>
        </>
      }
    />
  );
}
