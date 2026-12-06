"use client";

import * as React from "react";
import { DownloadIcon, FolderOpenIcon, LoaderCircleIcon, MonitorIcon } from "lucide-react";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import { artifactURL } from "@/lib/studio/artifacts";
import { PHOTOCRAFT_URL, PhotocraftBridge, PhotocraftBridgeError, type ExportFormat } from "@/lib/studio/photocraft-bridge";

/** How long the editor may take to start before the page says so. / 编辑器启动超过这么久就提示。 */
const START_TIMEOUT_MS = 90_000;

type Phase = { kind: "loading" } | { kind: "ready"; version: string } | { kind: "missing" } | { kind: "stalled" };

/**
 * EditPage hosts the PhotoCraft editor in a same-origin iframe and drives it
 * through the host bridge: open an image (a local file, or the run artifact
 * named in the URL), export the result.
 *
 * EditPage 在同源 iframe 中承载 PhotoCraft 编辑器，经宿主桥驱动它：打开图片（本地文件，
 * 或 URL 指定的运行产物），导出结果。
 */
export function EditPage({ runId, artifactId, filename }: { runId: string; artifactId: string; filename: string }) {
  const frame = React.useRef<HTMLIFrameElement>(null);
  const [bridge, setBridge] = React.useState<PhotocraftBridge | null>(null);
  const [phase, setPhase] = React.useState<Phase>({ kind: "loading" });
  const [busy, setBusy] = React.useState("");
  const fileInput = React.useRef<HTMLInputElement>(null);

  const run = React.useCallback(async (label: string, task: () => Promise<void>) => {
    setBusy(label);
    try {
      await task();
    } catch (error) {
      toast.error(`${label}失败：${error instanceof PhotocraftBridgeError || error instanceof Error ? error.message : String(error)}`);
    } finally {
      setBusy("");
    }
  }, []);

  React.useEffect(() => {
    let cancelled = false;
    // A missing build answers 404: say how to deploy it instead of waiting.
    // 未部署时返回 404：直接说明如何部署，而不是一直等待。
    fetch(PHOTOCRAFT_URL.split("?")[0], { method: "HEAD" }).then((r) => {
      if (!cancelled && r.status === 404) setPhase({ kind: "missing" });
    }).catch(() => {});
    const win = frame.current?.contentWindow;
    if (!win) return;
    const instance = new PhotocraftBridge({ post: (message, transfer) => win.postMessage(message, window.location.origin, transfer) });
    const listener = (event: MessageEvent) => {
      if (event.origin !== window.location.origin || event.source !== frame.current?.contentWindow) return;
      instance.receive(event.data);
    };
    window.addEventListener("message", listener);
    // The server-rendered frame may start before this listener, missing `ready`.
    // 服务端渲染的 iframe 可能早于本监听启动，错过 `ready`。
    const stopGreeting = instance.greet();
    const stalled = setTimeout(() => setPhase((p) => (p.kind === "loading" ? { kind: "stalled" } : p)), START_TIMEOUT_MS);
    instance.ready.then((version) => {
      if (cancelled) return;
      clearTimeout(stalled);
      setPhase({ kind: "ready", version });
      setBridge(instance);
      // Open the artifact named in the URL once the editor is ready.
      // 编辑器就绪后打开 URL 指定的产物。
      const url = runId && artifactId ? artifactURL(runId, artifactId) : "";
      if (url) {
        void run("打开产物", async () => {
          const response = await fetch(url);
          if (!response.ok) throw new Error(response.status === 404 ? "产物已不存在，可能超过保留期被清理" : `HTTP ${response.status}`);
          await instance.open(filename || "image.png", await response.arrayBuffer());
        });
      }
    });
    return () => {
      cancelled = true;
      stopGreeting();
      clearTimeout(stalled);
      window.removeEventListener("message", listener);
      instance.dispose();
    };
  }, [runId, artifactId, filename, run]);

  const openFile = (file: File) => {
    if (!bridge) return;
    void run("打开图片", async () => bridge.open(file.name, await file.arrayBuffer()));
  };

  const exportAs = (format: ExportFormat) => {
    if (!bridge) return;
    void run("导出", async () => {
      const result = await bridge.export(format, format === "png" ? undefined : 90);
      const url = URL.createObjectURL(new Blob([result.bytes], { type: result.mime }));
      const a = document.createElement("a");
      a.href = url;
      a.download = result.name;
      a.click();
      setTimeout(() => URL.revokeObjectURL(url), 10_000);
      await bridge.markSaved();
      for (const warning of result.warnings) toast.warning(warning);
    });
  };

  const ready = phase.kind === "ready" && bridge !== null;
  return (
    <div className="flex min-h-0 flex-1 flex-col p-3 sm:p-4">
      <h1 className="sr-only">图片编辑</h1>
      <div className="flex min-h-0 flex-1 flex-col overflow-hidden rounded-2xl border bg-background">
        <div className="flex min-h-14 flex-wrap items-center gap-2 border-b bg-muted/40 px-4 py-2">
          <div className="min-w-0 flex-1">
            <p className="font-medium">图片编辑</p>
            <p className="truncate text-xs text-muted-foreground">
              {phase.kind === "ready" ? `PhotoCraft ${phase.version}，在浏览器本地编辑；关闭页面前请先导出` : "PhotoCraft 网页版，首次加载约 30 MB"}
            </p>
          </div>
          {busy ? <span className="inline-flex items-center gap-1 text-xs text-muted-foreground"><LoaderCircleIcon className="size-3.5 animate-spin" />{busy}…</span> : null}
          <input ref={fileInput} type="file" accept="image/png,image/jpeg,image/webp,image/gif,.psd" className="hidden"
            onChange={(e) => { const f = e.target.files?.[0]; if (f) openFile(f); e.target.value = ""; }} />
          <Button variant="outline" size="sm" disabled={!ready || busy !== ""} onClick={() => fileInput.current?.click()}>
            <FolderOpenIcon />打开图片
          </Button>
          <Button variant="outline" size="sm" disabled={!ready || busy !== ""} onClick={() => exportAs("jpeg")}>
            <DownloadIcon />导出 JPEG
          </Button>
          <Button size="sm" disabled={!ready || busy !== ""} onClick={() => exportAs("png")}>
            <DownloadIcon />导出 PNG
          </Button>
        </div>
        <p className="flex items-center gap-2 border-b px-4 py-2 text-xs text-muted-foreground md:hidden">
          <MonitorIcon className="size-3.5 shrink-0" />编辑器为桌面布局，建议在电脑上使用。
        </p>
        <div className="relative min-h-[28rem] flex-1">
          <iframe ref={frame} src={PHOTOCRAFT_URL} title="PhotoCraft 图片编辑器" className="absolute inset-0 size-full border-0" />
          {phase.kind === "missing" || phase.kind === "stalled" ? (
            <div role="alert" className="absolute inset-0 flex items-center justify-center bg-background/95 p-6 text-center text-sm">
              <div className="max-w-md space-y-2">
                {phase.kind === "missing" ? (
                  <>
                    <p className="font-medium">编辑器尚未部署</p>
                    <p className="text-muted-foreground">在仓库根目录运行 scripts/build-photocraft.sh 构建 PhotoCraft 网页版，再重新构建 Studio。</p>
                  </>
                ) : (
                  <>
                    <p className="font-medium">编辑器启动时间过长</p>
                    <p className="text-muted-foreground">需要支持 WebGPU 或 WebGL2 的浏览器。请刷新重试；若仍不行，换用最新版 Chrome、Edge 或 Safari。</p>
                  </>
                )}
              </div>
            </div>
          ) : null}
        </div>
      </div>
    </div>
  );
}
