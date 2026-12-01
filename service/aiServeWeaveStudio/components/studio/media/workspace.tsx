"use client";

import * as React from "react";
import { RotateCcwIcon, SparklesIcon, SquareIcon } from "lucide-react";
import { toast } from "sonner";
import { cn } from "cn";

import { studioCall } from "@/components/studio/flows/api";
import { followRun } from "@/components/studio/flows/run-stream";
import { fieldClass, Segmented } from "@/components/studio/media/parts";
import { EmptyResult, Examples, History, ParamDetail, RunResult } from "@/components/studio/media/results";
import { Button } from "@/components/ui/button";
import { errorMessage } from "@/lib/studio/contract";
import { issueText, parseRun, type Run } from "@/lib/studio/flows";
import { generationErrors, historyEntry, mediaErrorText, parseGenerationPage, type GenerationBody, type HistoryEntry, type MediaKind } from "@/lib/studio/media";
import type { MediaExample } from "@/lib/studio/media-examples";

/**
 * The two-column frame of the media pages: settings on the left, the result,
 * past tasks and parameters on the right. MediaFrame is the layout;
 * MediaWorkspace adds what the image and video pages share — starting,
 * following and stopping a generation, and its history.
 *
 * 媒体页的双栏框架：左侧是设置，右侧是结果、历史任务与参数。MediaFrame 是布局；
 * MediaWorkspace 加上图像页与视频页共有的部分——启动、跟随、停止一次生成，以及历史。
 */
export function MediaFrame({ heading, subtitle, toggle, form, footer, tabs, view, note, children }: {
  heading: string;
  subtitle: string;
  toggle?: React.ReactNode;
  form: React.ReactNode;
  footer: React.ReactNode;
  tabs: React.ReactNode;
  view?: React.ReactNode;
  note: string;
  children: React.ReactNode;
}) {
  return (
    <div className="flex shrink-0 flex-col p-3 sm:p-4 lg:min-h-0 lg:flex-1">
      <h1 className="sr-only">{heading}</h1>
      <div className="flex flex-col overflow-hidden rounded-2xl border bg-background lg:grid lg:min-h-0 lg:flex-1 lg:grid-cols-[minmax(20rem,26rem)_minmax(0,1fr)] lg:grid-rows-[minmax(0,1fr)]">
        <section aria-label="生成设置" className="flex min-h-0 flex-col border-b lg:border-r lg:border-b-0">
          <div className="flex min-h-16 items-center gap-3 border-b bg-muted/40 px-5 py-3">
            <div className="min-w-0 flex-1">
              <p className="font-medium">生成设置</p>
              <p className="truncate text-xs text-muted-foreground" title={subtitle}>{subtitle}</p>
            </div>
            {toggle}
          </div>
          <div className="grid min-h-0 flex-1 content-start gap-5 overflow-y-auto p-5">{form}</div>
          <div className="flex gap-2 border-t bg-muted/40 px-5 py-4">{footer}</div>
        </section>
        <section aria-label="结果" className="flex min-h-96 min-w-0 flex-col lg:min-h-0">
          <div className="flex min-h-16 flex-wrap items-center gap-2 border-b bg-muted/40 px-5 py-3">
            {tabs}
            <span className="flex-1" />
            {view}
          </div>
          <div className="flex min-h-0 flex-1 flex-col overflow-y-auto p-5">{children}</div>
          <p className="px-5 pb-4 text-xs text-muted-foreground">{note}</p>
        </section>
      </div>
    </div>
  );
}

export type Tab = "result" | "history" | "params";
const TABS: { value: Tab; label: string }[] = [
  { value: "result", label: "生成结果" },
  { value: "history", label: "历史任务" },
  { value: "params", label: "参数详情" },
];

export function Tabs({ value, onChange, disabled }: { value: Tab; onChange?: (tab: Tab) => void; disabled?: boolean }) {
  return (
    <div role="group" aria-label="右侧内容" className="flex gap-2">
      {TABS.map((tab) => (
        <Button key={tab.value} variant="outline" size="lg" aria-pressed={tab.value === value} disabled={disabled && tab.value !== value}
          className={cn(tab.value === value ? "bg-muted" : "text-muted-foreground")} onClick={() => onChange?.(tab.value)}>
          {tab.label}
        </Button>
      ))}
    </div>
  );
}

export interface HistoryLoad {
  entries: HistoryEntry[];
  next: string;
  error: string;
}

export function MediaWorkspace<F>({ kind, heading, subtitle, form, json, applyJson, cost, blocked, body, examples, initial, emptyText, onErrors, onReset, onExample, onAgain }: {
  kind: MediaKind;
  heading: string;
  subtitle: string;
  form: React.ReactNode;
  /** the form's parameters as JSON / 表单参数的 JSON */
  json: string;
  /** applies an edited JSON to the form, returning what is wrong with it
   * 把编辑过的 JSON 应用到表单，返回其中的问题 */
  applyJson: (text: string) => string;
  cost: string;
  /** why the form cannot run, "" when it can / 表单不能运行的原因，可以运行时为 "" */
  blocked: string;
  body: () => GenerationBody | FormData;
  examples: MediaExample<F>[];
  initial: HistoryLoad;
  emptyText: string;
  onErrors: (errors: Record<string, string>) => void;
  onReset: () => void;
  onExample: (example: MediaExample<F>) => void;
  onAgain: (entry: HistoryEntry) => void;
}) {
  const [history, setHistory] = React.useState(initial);
  const [loadingMore, setLoadingMore] = React.useState(false);
  // A task still running when the page opens is shown and followed.
  // 打开页面时仍在运行的任务会被展示并跟随。
  const [run, setRun] = React.useState<Run | null>(() => initial.entries.find((entry) => entry.run.status === "running")?.run ?? null);
  const [tab, setTab] = React.useState<Tab>("result");
  const [view, setView] = React.useState<"preview" | "json">("preview");
  const [draft, setDraft] = React.useState<string | null>(null);
  const [draftError, setDraftError] = React.useState("");
  const [starting, setStarting] = React.useState(false);
  const [stopping, setStopping] = React.useState(false);
  const [message, setMessage] = React.useState("");

  const followed = run !== null && run.status === "running" ? run : null;
  const followedId = followed?.id ?? "";
  const runRef = React.useRef(run);
  React.useEffect(() => {
    runRef.current = run;
  }, [run]);

  const record = React.useCallback((next: Run) => {
    setRun((current) => (current?.id === next.id ? next : current));
    setHistory((current) => ({ ...current, entries: current.entries.map((entry) => (entry.run.id === next.id ? historyEntry(next) : entry)) }));
  }, []);

  React.useEffect(() => {
    if (followedId === "" || runRef.current?.id !== followedId) return;
    const controller = new AbortController();
    void (async () => {
      const last = await followRun(runRef.current as Run, controller.signal, (state) => {
        if (!controller.signal.aborted) record(state.run);
      });
      if (controller.signal.aborted) return;
      // What is stored is final: it has the outputs and every step.
      // 存下的才是最终结果：含输出与全部步骤。
      const stored = await studioCall("GET", `runs/${followedId}`, undefined, parseRun);
      if (controller.signal.aborted) return;
      if (stored.ok && stored.data.status !== "running") record(stored.data);
      else if (last?.finished) record(last.run);
      else {
        setRun(null);
        toast.error(mediaErrorText(stored.ok ? "upstream" : stored.code, errorMessage));
      }
    })();
    return () => controller.abort();
  }, [followedId, record]);

  async function start() {
    setStarting(true);
    setMessage("");
    onErrors({});
    const result = await studioCall("POST", "generations/start", body(), parseRun);
    setStarting(false);
    if (!result.ok) {
      const errors = generationErrors(result.issues, issueText);
      onErrors(errors);
      setMessage(errors[""] ?? mediaErrorText(result.code, errorMessage));
      return;
    }
    setRun(result.data);
    setHistory((current) => ({ ...current, entries: [historyEntry(result.data), ...current.entries] }));
    setTab("result");
    setView("preview");
  }

  async function stop(id: string) {
    setStopping(true);
    const result = await studioCall("POST", `runs/${id}/cancel`);
    setStopping(false);
    if (!result.ok) toast.error(mediaErrorText(result.code, errorMessage));
  }

  async function loadMore() {
    setLoadingMore(true);
    const query = new URLSearchParams({ kind, limit: "20" });
    if (history.next) query.set("cursor", history.next);
    const result = await studioCall("GET", `generations?${query}`, undefined, parseGenerationPage);
    setLoadingMore(false);
    setHistory((current) => {
      if (!result.ok) return { ...current, error: mediaErrorText(result.code, errorMessage) };
      const known = new Set(current.entries.map((entry) => entry.run.id));
      return { entries: [...current.entries, ...result.data.entries.filter((entry) => !known.has(entry.run.id))], next: result.data.next, error: "" };
    });
  }

  async function select(entry: HistoryEntry) {
    setRun(entry.run);
    setTab("result");
    setView("preview");
    if (entry.run.status === "running") return;
    // A list entry has no steps, which a failed run's pictures come from.
    // 列表条目不含步骤，而失败运行的图片取自步骤。
    const stored = await studioCall("GET", `runs/${entry.run.id}`, undefined, parseRun);
    if (stored.ok) record(stored.data);
  }

  /** leaveJSON puts the form back in charge after it changed elsewhere.
   * leaveJSON 在表单被其他途径改动后让表单重新生效。 */
  function leaveJSON() {
    setDraft(null);
    setDraftError("");
    setMessage("");
    onErrors({});
  }

  const entry = run ? historyEntry(run) : null;
  const reason = draft !== null && draftError ? "JSON 有误，请先改正。" : blocked;
  return (
    <MediaFrame
      heading={heading}
      subtitle={subtitle}
      toggle={
        <Segmented label="参数编辑方式" value={draft === null ? "form" : "json"} options={[{ value: "form", label: "表单" }, { value: "json", label: "JSON" }]}
          onChange={(value) => (value === "json" ? setDraft(draft ?? json) : leaveJSON())} />
      }
      form={draft === null ? form : (
        <div className="grid gap-2">
          <textarea aria-label="参数 JSON" spellCheck={false} rows={18} value={draft} aria-invalid={draftError !== "" || undefined} className={cn(fieldClass, "font-mono text-xs leading-5")}
            onChange={(event) => {
              setDraft(event.target.value);
              setDraftError(applyJson(event.target.value));
            }} />
          {draftError ? <p role="alert" className="text-xs text-destructive">{draftError}</p> : (
            <p className="text-xs text-muted-foreground">{kind === "video" ? "首帧、尾帧与参考图请在表单里选择，运行时会一并发送。" : "修改会同步到表单。"}</p>
          )}
        </div>
      )}
      footer={
        <div className="grid min-w-0 flex-1 gap-2">
          {message || reason ? <p role={message ? "alert" : undefined} className={cn("text-xs", message ? "text-destructive" : "text-muted-foreground")}>{message || reason}</p> : null}
          <div className="flex gap-2">
            <Button variant="outline" aria-label="重置参数" title="重置参数" className="h-11 w-14" onClick={() => {
              onReset();
              leaveJSON();
              setRun(null);
              setTab("result");
            }}>
              <RotateCcwIcon />
            </Button>
            {followed ? (
              <Button variant="outline" className="h-11 min-w-0 flex-1" disabled={stopping} onClick={() => void stop(followed.id)}>
                <SquareIcon />
                停止
              </Button>
            ) : (
              <Button className="h-11 min-w-0 flex-1" disabled={starting || reason !== ""} onClick={() => void start()}>
                {starting ? "提交中…" : "运行"}
                {cost ? <><SparklesIcon /><span className="truncate">{cost}</span></> : null}
              </Button>
            )}
          </div>
        </div>
      }
      tabs={<Tabs value={tab} onChange={setTab} />}
      view={tab === "history" ? null : (
        <Segmented label="展示方式" value={view} options={[{ value: "preview", label: "预览" }, { value: "json", label: "JSON" }]} onChange={setView} />
      )}
      note="文件按部署的保留期保存（默认 30 天），请及时下载。"
    >
      {tab === "history" ? (
        <History entries={history.entries} selectedId={run?.id ?? ""} error={history.error} more={history.next !== ""} busy={loadingMore} onMore={() => void loadMore()} onSelect={(chosen) => void select(chosen)} />
      ) : entry === null ? (
        tab === "result" && view === "preview" ? (
          <Examples examples={examples} onUse={(example) => {
            onExample(example);
            leaveJSON();
          }} />
        ) : <EmptyResult title={emptyText} text="运行一次，或在历史任务里选一个" />
      ) : view === "json" ? (
        <pre className="overflow-x-auto rounded-xl border bg-muted/40 p-4 font-mono text-xs leading-5 break-words whitespace-pre-wrap">
          {JSON.stringify(tab === "params" ? { kind, params: entry.params, inputs: entry.run.inputs } : entry.run, null, 2)}
        </pre>
      ) : tab === "params" ? (
        <ParamDetail entry={entry} onAgain={() => {
          onAgain(entry);
          leaveJSON();
        }} />
      ) : (
        <RunResult kind={kind} run={entry.run} />
      )}
    </MediaFrame>
  );
}
