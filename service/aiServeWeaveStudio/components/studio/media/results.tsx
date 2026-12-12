"use client";

import * as React from "react";
import { DownloadIcon, FilmIcon, ImageIcon, ImageOffIcon, LoaderIcon, MaximizeIcon, RotateCcwIcon, SparklesIcon, XIcon } from "lucide-react";
import { cn } from "cn";

import { Player, PreviewNotice, download, usePreview } from "@/components/studio/flows/artifact-view";
import { Button } from "@/components/ui/button";
import { artifactURL } from "@/lib/studio/artifacts";
import { formatUpdatedAt } from "@/lib/studio/conversation-search";
import { statusText, type Run } from "@/lib/studio/flows";
import { mediaRunErrorText, producedOf, slotEntries, type HistoryEntry, type MediaKind, type Produced } from "@/lib/studio/media";
import type { MediaExample } from "@/lib/studio/media-examples";

/** What the right side of a media page shows. / 媒体页右侧展示的内容。 */

const overlayButton =
  "inline-flex size-9 items-center justify-center rounded-lg bg-background/90 text-foreground shadow-sm hover:bg-background focus-visible:ring-3 focus-visible:ring-ring/50 outline-none [&_svg]:size-4";

function Picture({ href, name }: { href: string; name: string }) {
  const { ref, url, pending, failure, fail, retry } = usePreview<HTMLImageElement>(href, "image");
  const dialog = React.useRef<HTMLDialogElement>(null);
  if (failure) return <PreviewNotice icon={<ImageOffIcon className="size-4 shrink-0" />} text={failure.text} onRetry={failure.retry ? retry : undefined} />;
  if (pending) return <PreviewNotice icon={<LoaderIcon className="size-4 shrink-0 animate-spin" />} text="图片加载中…" />;
  return (
    <figure className="relative overflow-hidden rounded-xl border bg-muted">
      {/* eslint-disable-next-line @next/next/no-img-element -- bytes stream through the BFF route */}
      <img key={url} ref={ref} src={url} alt={name} onError={() => void fail()} className="mx-auto block max-h-[70svh] w-full object-contain" />
      <div className="absolute top-3 right-3 flex gap-2">
        <button type="button" aria-label={`下载 ${name}`} className={overlayButton} onClick={() => void download(href, name)}><DownloadIcon /></button>
        <button type="button" aria-label={`全屏查看 ${name}`} className={overlayButton} onClick={() => dialog.current?.showModal()}><MaximizeIcon /></button>
      </div>
      <dialog ref={dialog} aria-label={name} onClick={() => dialog.current?.close()} className="m-0 h-svh max-h-none w-screen max-w-none bg-black/90 p-4">
        {/* eslint-disable-next-line @next/next/no-img-element -- bytes stream through the BFF route */}
        <img src={url} alt={name} loading="lazy" className="size-full object-contain" />
        <button type="button" aria-label="关闭全屏" className={cn(overlayButton, "absolute top-4 right-4")}><XIcon /></button>
      </dialog>
    </figure>
  );
}

function ProducedItem({ runId, item }: { runId: string; item: Produced }) {
  const href = artifactURL(runId, item.artifactId);
  if (!href) return null;
  const caption = item.name === "last_frame" ? "最后一帧" : "";
  return (
    <div className="grid content-start gap-2">
      {caption ? <p className="text-xs text-muted-foreground">{caption}</p> : null}
      {item.kind === "image" ? <><Picture href={href} name={item.name} />
        <a className="inline-flex items-center rounded-lg bg-primary px-3 py-2 text-sm text-primary-foreground" href={`/media/design?run=${encodeURIComponent(runId)}&artifact=${encodeURIComponent(item.artifactId)}`}>AI 编辑</a></> : (
        <>
          <Player src={href} label="生成的视频" />
          <Button variant="outline" className="justify-self-start" onClick={() => void download(href, "video.mp4")}>
            <DownloadIcon />
            下载视频
          </Button>
        </>
      )}
    </div>
  );
}

/** RunResult shows one generation: what it made, that it is running, or why
 * it ended without. / RunResult 展示一次生成：产出、正在运行，或为何没有产出。 */
export function RunResult({ kind, run }: { kind: MediaKind; run: Run }) {
  const produced = producedOf(run);
  const running = run.status === "running";
  return (
    <div className="grid gap-4">
      {running ? (
        <div role="status" className="flex min-h-40 flex-col items-center justify-center gap-3 rounded-xl border border-dashed p-6 text-center text-sm text-muted-foreground">
          <LoaderIcon className="size-5 animate-spin" />
          <p>{kind === "video" ? "正在生成视频，通常需要几分钟；可以离开这个页面，稍后在历史任务里查看。" : "正在生成图片…"}</p>
        </div>
      ) : run.status !== "succeeded" ? (
        <p role="alert" className="rounded-xl border border-destructive/40 bg-destructive/5 px-4 py-3 text-sm">
          {statusText(run.status)}
          {run.errorCode ? `：${mediaRunErrorText(run.errorCode)}` : "。"}
        </p>
      ) : produced.length === 0 ? (
        <p className="rounded-xl border px-4 py-3 text-sm text-muted-foreground">这次运行没有产出内容。</p>
      ) : null}
      {produced.length > 0 ? (
        <div className={cn("grid gap-4", kind === "image" && produced.length > 1 && "sm:grid-cols-2")}>
          {produced.map((item) => <ProducedItem key={item.name} runId={run.id} item={item} />)}
        </div>
      ) : null}
    </div>
  );
}

export function EmptyResult({ title, text }: { title: string; text: string }) {
  return (
    <div className="flex min-h-72 flex-1 flex-col items-center justify-center gap-1.5 rounded-xl border border-dashed bg-muted/40 p-6 text-center text-sm text-muted-foreground">
      <p>{title}</p>
      <p className="text-xs">{text}</p>
    </div>
  );
}

export function Examples<F>({ examples, onUse }: { examples: MediaExample<F>[]; onUse: (example: MediaExample<F>) => void }) {
  return (
    <section aria-label="示例" className="flex min-h-full flex-col gap-3 rounded-xl bg-muted/60 p-4">
      <p className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
        <span className="font-medium">从一个示例开始</span>
        <span className="text-xs text-muted-foreground">点一下带入提示词和参数</span>
      </p>
      <div className="grid flex-1 gap-3 md:grid-cols-[3fr_2fr] md:grid-rows-2">
        {examples.map((example, i) => (
          <button key={example.title} type="button" onClick={() => onUse(example)}
            className={cn("group relative flex min-h-52 flex-col justify-end overflow-hidden rounded-xl bg-linear-to-br p-4 text-left text-white outline-none focus-visible:ring-3 focus-visible:ring-ring", example.tone, i === 0 && "md:row-span-2")}>
            {example.media ? (
              /\.(mp4|webm)$/i.test(example.media)
                ? <video src={example.media} muted loop playsInline preload="metadata" className="absolute inset-0 size-full object-cover" />
                // eslint-disable-next-line @next/next/no-img-element -- a static asset used as a card background
                : <img src={example.media} alt="" className="absolute inset-0 size-full object-cover" />
            ) : null}
            <span className="absolute inset-0 bg-linear-to-t from-black/75 via-black/20 to-transparent" />
            <span className="absolute top-3 left-3 rounded-md bg-white/90 px-2 py-0.5 text-xs text-black">{example.tags.join(" · ")}</span>
            <span className={cn("relative font-medium", i === 0 && "text-lg")}>{example.title}</span>
            <span className="relative mt-1 line-clamp-2 text-xs text-white/85">{example.form.prompt}</span>
            {i === 0 ? (
              <span className="relative mt-3 inline-flex items-center gap-1.5 self-start rounded-lg bg-white px-3 py-1.5 text-xs font-medium text-black">
                <SparklesIcon className="size-3.5" />
                使用这个示例
              </span>
            ) : null}
          </button>
        ))}
      </div>
    </section>
  );
}

function EntryThumb({ entry }: { entry: HistoryEntry }) {
  const [broken, setBroken] = React.useState(false);
  const image = entry.produced.find((item) => item.kind === "image");
  const href = image ? artifactURL(entry.run.id, image.artifactId) : "";
  const className = "size-14 shrink-0 rounded-lg border bg-muted";
  if (href && !broken) {
    // eslint-disable-next-line @next/next/no-img-element -- bytes stream through the BFF route
    return <img src={href} alt="" loading="lazy" onError={() => setBroken(true)} className={cn(className, "object-cover")} />;
  }
  const Icon = entry.run.status === "running" ? LoaderIcon : entry.run.kind === "video" ? FilmIcon : ImageIcon;
  return (
    <span className={cn(className, "inline-flex items-center justify-center text-muted-foreground")}>
      <Icon className={cn("size-5", entry.run.status === "running" && "animate-spin")} />
    </span>
  );
}

export function History({ entries, selectedId, error, more, busy, onMore, onSelect }: {
  entries: HistoryEntry[];
  selectedId: string;
  error: string;
  more: boolean;
  busy: boolean;
  onMore: () => void;
  onSelect: (entry: HistoryEntry) => void;
}) {
  const [now] = React.useState(() => new Date());
  if (entries.length === 0 && !error) return <EmptyResult title="还没有历史任务" text="运行过的任务会显示在这里" />;
  return (
    <div className="grid gap-3">
      {entries.length > 0 ? (
        <ul className="divide-y rounded-xl border bg-background" aria-label="历史任务">
          {entries.map((entry) => (
            <li key={entry.run.id}>
              <button type="button" aria-current={entry.run.id === selectedId || undefined} onClick={() => onSelect(entry)}
                className="flex w-full items-center gap-3 p-3 text-left outline-none hover:bg-muted/50 focus-visible:ring-3 focus-visible:ring-ring/50 aria-[current]:bg-muted">
                <EntryThumb entry={entry} />
                <span className="min-w-0 flex-1">
                  <span className="line-clamp-2 text-sm">{entry.prompt || "（没有提示词）"}</span>
                  <span className="mt-0.5 block text-xs text-muted-foreground" suppressHydrationWarning>
                    {[statusText(entry.run.status), entry.params.model, formatUpdatedAt(entry.run.createdAt, now)].filter(Boolean).join(" · ")}
                  </span>
                </span>
              </button>
            </li>
          ))}
        </ul>
      ) : null}
      {error ? <p role="alert" className="text-sm text-muted-foreground">历史任务加载失败：{error}</p> : null}
      {more || error ? <Button variant="outline" className="justify-self-center" disabled={busy} onClick={onMore}>{error ? "重试" : "加载更多"}</Button> : null}
    </div>
  );
}

const PARAM_LABEL: Record<string, string> = {
  model: "模型", prompt: "提示词", size: "尺寸", count: "图像数量", resolution: "分辨率", ratio: "宽高比", duration: "时长", generate_audio: "生成音频", watermark: "水印", output_format: "输出格式",
  reference_image_urls: "参考图链接", reference_video_urls: "参考视频", reference_audio_urls: "参考音频",
};

function paramText(name: string, value: unknown): string {
  if (typeof value === "boolean") return value ? "是" : "否";
  if (Array.isArray(value)) return value.join("\n");
  if (name === "duration") return value === -1 ? "由模型决定" : `${String(value)} 秒`;
  return String(value);
}

function slotLabel(name: string): string {
  return name === "first_frame" ? "首帧" : name === "last_frame" ? "尾帧" : `参考图 ${name.slice(4)}`;
}

/** ParamDetail lists what a generation was asked for.
 * ParamDetail 列出一次生成请求了什么。 */
export function ParamDetail({ entry, onAgain }: { entry: HistoryEntry; onAgain: () => void }) {
  const rows: [string, string][] = [["任务编号", entry.run.id], ["状态", statusText(entry.run.status)]];
  const params = { model: entry.run.kind === "image" ? "部署默认" : "", ...entry.params };
  for (const [name, value] of Object.entries(params)) {
    if (value !== undefined && value !== "") rows.push([PARAM_LABEL[name] ?? name, paramText(name, value)]);
  }
  for (const [name, slot] of slotEntries(entry.slots, entry.run.kind === "image" ? "image" : "video")) rows.push([slotLabel(name), slot.kind === "reuse" ? slot.filename || slot.artifactId : slot.file.name]);
  if (entry.run.usage.completionTokens > 0) rows.push(["用量", `${entry.run.usage.completionTokens} token`]);
  return (
    <div className="grid gap-4">
      <dl className="divide-y rounded-xl border bg-background text-sm">
        {rows.map(([label, value]) => (
          <div key={label} className="grid gap-1 px-4 py-2.5 sm:grid-cols-[8rem_1fr]">
            <dt className="text-muted-foreground">{label}</dt>
            <dd className="min-w-0 break-words whitespace-pre-wrap">{value}</dd>
          </div>
        ))}
      </dl>
      <Button variant="outline" className="justify-self-start" onClick={onAgain}>
        <RotateCcwIcon />
        用这组参数再来一次
      </Button>
    </div>
  );
}
