"use client";

import * as React from "react";
import { DownloadIcon, FileIcon, FilmIcon, ImageOffIcon, LoaderIcon, RotateCwIcon, VideoOffIcon } from "lucide-react";
import { toast } from "sonner";
import { cn } from "cn";

import { sendToSignIn } from "@/components/studio/session-expired";
import { PREVIEW_RETRY_DELAYS_MS, artifactURL, downloadFailureText, downloadName, kindOfFilename, parseArtifactList, previewFailure, previewURL, type ArtifactItem, type ArtifactShape, type PreviewFailure } from "@/lib/studio/artifacts";

/**
 * How a run shows what image, video and ComfyUI nodes made: an image as a
 * picture, a video as a player, a list of artifacts as thumbnails and
 * download links. The bytes come from
 * the BFF's artifact route, which serves them as attachments; an <img> still
 * renders them, and a link downloads them.
 *
 * 运行如何展示图像、视频与 ComfyUI 节点的产出：图片显示为图，视频显示为播放器，产物列表显示为
 * 缩略图与下载链接。
 * 字节来自 BFF 的产物路由，它以 attachment 提供；<img> 仍能渲染，链接则是下载。
 *
 * The same shows the files a run was started with. Stored files are kept for a
 * limited time, so one can be gone: a picture or a video that would not load
 * says why where it would be (gone, busy, not displayable), and a download is
 * first asked for its headers, so a missing file is a message and not a saved
 * error page.
 * 同样用来展示运行启动时收到的文件。存放的文件只保留一段时间，所以可能已经不在：加载不出来
 * 的图片或视频在其位置上说明原因（已不存在、繁忙、无法显示）；下载先请求响应头，因此缺失的
 * 文件是一条提示，而不是存下来的错误页。
 */

const buttonClass =
  "inline-flex h-7 shrink-0 items-center gap-1 rounded-md border px-2 text-xs text-muted-foreground hover:bg-muted hover:text-foreground";

/** usePreview loads an image or a video and explains a failure. A failure
 * that happened before hydration, which onError never sees, is found when
 * the element mounts. The bytes are then asked for once more to learn why:
 * only a missing file is reported as gone, and a passing failure is loaded
 * again on its own a few times before a retry button is offered.
 *
 * usePreview 加载图片或视频并说明失败原因。水合之前就已发生、onError 无从得知的失败，在
 * 元素挂载时被发现。随后再请求一次字节以弄清原因：只有文件缺失才报告为已不存在；暂时性的
 * 失败会先自动重新加载几次，之后才提供「重试」按钮。 */
export function usePreview<E extends HTMLImageElement | HTMLVideoElement>(src: string, kind: "image" | "video") {
  const ref = React.useRef<E>(null);
  const [attempt, setAttempt] = React.useState(0);
  const [pending, setPending] = React.useState(false);
  const [failure, setFailure] = React.useState<PreviewFailure | null>(null);
  const url = previewURL(src, attempt);
  const handled = React.useRef("");
  const timer = React.useRef<number | undefined>(undefined);

  const fail = React.useCallback(async () => {
    if (handled.current === url) return;
    handled.current = url;
    setPending(true);
    const status = await probe(url);
    const next = previewFailure(status, kind);
    const delay = PREVIEW_RETRY_DELAYS_MS[attempt];
    if (next.retry && delay !== undefined) {
      timer.current = window.setTimeout(() => {
        setPending(false);
        setAttempt(attempt + 1);
      }, delay);
      return;
    }
    setPending(false);
    setFailure(next);
  }, [url, kind, attempt]);

  React.useEffect(() => {
    const el = ref.current;
    if (!el) return;
    const broken = el instanceof HTMLImageElement ? el.complete && el.naturalWidth === 0 : el.error !== null;
    if (broken) void fail();
  }, [fail]);
  React.useEffect(() => () => window.clearTimeout(timer.current), []);

  const retry = () => {
    setFailure(null);
    setAttempt((value) => value + 1);
  };
  return { ref, url, pending, failure, fail, retry };
}

export function PreviewNotice({ icon, text, onRetry }: { icon: React.ReactNode; text: string; onRetry?: () => void }) {
  return (
    <div className="flex items-center gap-2 rounded-lg bg-muted px-3 py-2 text-xs text-muted-foreground">
      {icon}
      <span className="min-w-0 flex-1">{text}</span>
      {onRetry ? (
        <button type="button" className={buttonClass} onClick={onRetry}>
          <RotateCwIcon className="size-3.5" />
          重试
        </button>
      ) : null}
    </div>
  );
}

function Thumbnail({ src, alt }: { src: string; alt: string }) {
  const [open, setOpen] = React.useState(false);
  const { ref, url, pending, failure, fail, retry } = usePreview<HTMLImageElement>(src, "image");
  if (failure) {
    return <PreviewNotice icon={<ImageOffIcon className="size-4 shrink-0" />} text={failure.text} onRetry={failure.retry ? retry : undefined} />;
  }
  if (pending) return <PreviewNotice icon={<LoaderIcon className="size-4 shrink-0 animate-spin" />} text="图片加载中…" />;
  return (
    <button type="button" aria-label={open ? `收起 ${alt}` : `放大 ${alt}`} onClick={() => setOpen((value) => !value)}
      className="block max-w-full overflow-hidden rounded-lg border bg-muted">
      {/* eslint-disable-next-line @next/next/no-img-element -- bytes stream through the BFF route, not the image optimiser */}
      <img key={url} ref={ref} src={url} alt={alt} loading="lazy" onError={() => void fail()}
        className={cn("block h-auto w-auto max-w-full object-contain", open ? "max-h-none" : "max-h-48")} />
    </button>
  );
}

/** Player plays a video in place. The BFF serves it as an attachment, which
 * a <video> element still plays; preload="metadata" fetches only the start
 * until the user presses play.
 * Player 在原处播放视频。BFF 以 attachment 提供，<video> 元素仍可播放；
 * preload="metadata" 在用户点击播放之前只取开头部分。 */
export function Player({ src, label }: { src: string; label: string }) {
  const { ref, url, pending, failure, fail, retry } = usePreview<HTMLVideoElement>(src, "video");
  if (failure) {
    return <PreviewNotice icon={<VideoOffIcon className="size-4 shrink-0" />} text={failure.text} onRetry={failure.retry ? retry : undefined} />;
  }
  if (pending) return <PreviewNotice icon={<LoaderIcon className="size-4 shrink-0 animate-spin" />} text="视频加载中…" />;
  return (
    <video key={url} ref={ref} src={url} controls preload="metadata" playsInline aria-label={label} onError={() => void fail()}
      className="block max-h-72 w-full rounded-lg border bg-black" />
  );
}

/** probe asks for an artifact's headers and drops the body, returning the
 * status, or 0 when nothing answered.
 * probe 请求产物的响应头并丢弃响应体，返回状态码；没有应答时返回 0。 */
async function probe(href: string): Promise<number> {
  const request = new AbortController();
  try {
    const response = await fetch(href, { cache: "no-store", signal: request.signal });
    request.abort();
    return response.status;
  } catch {
    return 0;
  }
}

/** download saves an artifact. It asks for the headers first, so a refusal
 * (the file is gone, the session ended) is reported instead of a JSON error
 * being saved under the file's name.
 * download 保存一个产物。它先请求响应头，因此拒绝（文件已不存在、会话结束）会被报告出来，
 * 而不是把一份 JSON 错误以该文件名存下来。 */
export async function download(href: string, filename: string): Promise<void> {
  const status = await probe(href);
  if (status === 401) {
    sendToSignIn(window.location.pathname);
    return;
  }
  if (status < 200 || status >= 300) {
    toast.error(downloadFailureText(status));
    return;
  }
  const link = document.createElement("a");
  link.href = href;
  link.download = filename;
  document.body.append(link);
  link.click();
  link.remove();
}

function DownloadLink({ href, filename, label }: { href: string; filename: string; label: string }) {
  return (
    <button type="button" aria-label={label} className={buttonClass} onClick={() => void download(href, filename)}>
      <DownloadIcon className="size-3.5" />
      下载
    </button>
  );
}

/** ArtifactRow is one file: its name with a download, and a picture of it
 * when it is an image, a player when it is a video.
 * ArtifactRow 是一个文件：文件名加下载，是图片时再加图片预览，是视频时再加播放器。 */
export function ArtifactRow({ runId, item }: { runId: string; item: ArtifactItem }) {
  const href = artifactURL(runId, item.id);
  const name = downloadName(item);
  return (
    <li className="grid gap-2 rounded-lg border p-2">
      <div className="flex items-center gap-2">
        {item.kind === "video" ? <FilmIcon className="size-4 shrink-0 text-muted-foreground" /> : item.kind === "image" ? null : <FileIcon className="size-4 shrink-0 text-muted-foreground" />}
        <span className="min-w-0 flex-1 truncate text-xs" title={name}>
          {name}
        </span>
        {href ? <DownloadLink href={href} filename={name} label={`下载 ${name}`} /> : null}
      </div>
      {item.kind === "image" && href ? <Thumbnail src={href} alt={name} /> : null}
      {item.kind === "video" && href ? <Player src={href} label={name} /> : null}
    </li>
  );
}

/** ArtifactValue shows the value of an artifact output: label, then the
 * picture or the list. A value that is not what the shape says is shown as
 * the text it is.
 *
 * ArtifactValue 展示产物输出的值：标签，然后是图片或列表。与形式不符的值按原文展示。 */
export function ArtifactValue({ runId, label, value, shape, names }: { runId: string; label: string; value: string; shape: ArtifactShape; names?: Record<string, string> }) {
  const items = shape === "list" ? parseArtifactList(value) : null;
  const id = shape !== "list" && value.trim() !== "" ? value.trim() : "";
  const href = id ? artifactURL(runId, id) : "";
  let body: React.ReactNode;
  if (shape === "file") {
    // A file input's value is its artifact id; the name is the run's own record.
    // 文件输入的值是其产物 id；文件名取自运行自己的记录。
    const filename = names?.[id] ?? "";
    if (id === "") body = <Muted>没有文件。</Muted>;
    else if (!href) body = <Muted>{value}</Muted>;
    else body = (
      <ul className="grid">
        <ArtifactRow runId={runId} item={{ id, filename, kind: kindOfFilename(filename) }} />
      </ul>
    );
  } else if (shape === "image") {
    if (value === "") body = <Muted>没有图片。</Muted>;
    else if (!href) body = <Muted>{value}</Muted>;
    else body = <Thumbnail src={href} alt={label} />;
  } else if (shape === "video") {
    if (value === "") body = <Muted>没有视频。</Muted>;
    else if (!href) body = <Muted>{value}</Muted>;
    else body = <Player src={href} label={label} />;
  } else if (items === null) {
    body = <Muted>{value || "没有产物。"}</Muted>;
  } else if (items.length === 0) {
    body = <Muted>没有产物。</Muted>;
  } else {
    body = (
      <ul className="grid gap-2" aria-label={`${label} 的产物`}>
        {items.map((item) => (
          <ArtifactRow key={item.id} runId={runId} item={item} />
        ))}
      </ul>
    );
  }
  return (
    <div className="grid gap-1">
      <div className="flex items-center justify-between gap-2">
        <span className="font-mono text-[11px] text-muted-foreground">{label}</span>
        {href && shape !== "file" ? <DownloadLink href={href} filename={names?.[id] || label} label={`下载 ${label}`} /> : null}
      </div>
      {body}
    </div>
  );
}

function Muted({ children }: { children: React.ReactNode }) {
  return <p className="break-all rounded-lg bg-muted px-3 py-2 text-xs text-muted-foreground">{children}</p>;
}
