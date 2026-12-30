"use client";

import * as React from "react";
import Link from "next/link";
import { ArrowUpIcon, DownloadIcon, FileCodeIcon, FileTextIcon, Loader2Icon, PaperclipIcon, PauseIcon, PlayIcon, PlusIcon, RotateCcwIcon, SquareIcon } from "lucide-react";
import { toast } from "sonner";
import { cn } from "cn";

import { FIELD, MemberBadge, roomFailure, RoomBadge, TaskBadge, uploadRoomFile } from "@/components/studio/collab/parts";
import { followRoom } from "@/components/studio/collab/room-stream";
import { studioCall } from "@/components/studio/flows/api";
import { Markdown } from "@/components/studio/markdown";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  addEvents, eventText, fileHref, fileLabel, fileSize, HUMAN, latestFiles, MAX_ROOM_FILE_BYTES, MAX_TOKEN_LIMIT, memberLabel, parseEvents, parseRoomState, roomReasonText, turnErrorText,
  type Member, type RoomEvent, type RoomState, type RoomView, type Task,
} from "@/lib/studio/collab";

type Act = (path: string, body: object) => Promise<boolean>;
const TABS = { feed: "动态", tasks: "任务", people: "成员与文件" } as const;

/**
 * RoomPage shows a collaboration room as it goes: what was said and done, the
 * task board, the members and the files; and lets the user speak, hand over
 * files, add or reassign tasks, restart a stopped member, pause and go on.
 *
 * RoomPage 实时展示一个协作房间：说过与做过的事、任务板、成员与文件；用户可以发言、交付文件、
 * 新增或改派任务、重启停下的成员，以及暂停与继续。
 */
export function RoomPage({ initial }: { initial: RoomState }) {
  const [view, setView] = React.useState<RoomView>({ state: initial, events: [], live: {}, deleted: false });
  const [connected, setConnected] = React.useState(true);
  const [tab, setTab] = React.useState<keyof typeof TABS>("feed");
  const { room, members, tasks } = view.state;

  React.useEffect(() => {
    const controller = new AbortController();
    void followRoom(initial.room.id, controller.signal, setView, setConnected);
    return () => controller.abort();
  }, [initial.room.id]);

  const act: Act = async (path, body) => {
    const result = await studioCall("POST", `collab/rooms/${room.id}/${path}`, body, parseRoomState);
    if (!result.ok) {
      toast.error(roomFailure(result.code));
      return false;
    }
    setView((now) => ({ ...now, state: result.data }));
    return true;
  };

  if (view.deleted) {
    return (
      <div className="flex flex-1 flex-col items-center justify-center gap-3 px-6 text-sm text-muted-foreground">
        这个房间已被删除。
        <Link href="/collab" className="font-medium text-foreground hover:underline">返回房间列表</Link>
      </div>
    );
  }
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <header className="flex shrink-0 flex-wrap items-center gap-x-3 gap-y-1 border-b px-4 py-2 md:px-6">
        <h1 className="min-w-0 truncate text-sm font-medium" title={room.goal}>{room.name}</h1>
        <RoomBadge status={room.status} />
        <span className="text-xs text-muted-foreground tabular-nums">已用 {tokens(room.tokensUsed)} / {tokens(room.tokenLimit)} Token</span>
        {connected ? null : <span className="text-xs text-amber-700 dark:text-amber-300">正在重新连接…</span>}
        <span className="ml-auto"><Controls state={view.state} act={act} /></span>
      </header>
      <Notice state={view.state} act={act} />
      <div className="flex shrink-0 gap-1 border-b px-4 py-1.5 lg:hidden" role="tablist" aria-label="房间内容">
        {(Object.keys(TABS) as (keyof typeof TABS)[]).map((key) => (
          <button key={key} type="button" role="tab" aria-selected={tab === key} onClick={() => setTab(key)} className={cn("rounded-md px-3 py-1 text-sm", tab === key ? "bg-muted font-medium" : "text-muted-foreground")}>{TABS[key]}</button>
        ))}
      </div>
      <div className="flex min-h-0 flex-1">
        <section className={cn("flex min-h-0 min-w-0 flex-1 flex-col", tab !== "feed" && "max-lg:hidden")} aria-label="动态">
          <Feed roomId={room.id} view={view} onEarlier={(page) => setView((now) => addEvents(now, page))} />
          <Speak roomId={room.id} members={members} act={act} />
        </section>
        <aside className={cn("w-full shrink-0 space-y-6 overflow-y-auto p-4 lg:w-88 lg:border-l", tab === "feed" && "max-lg:hidden")}>
          <div className={cn(tab === "people" && "max-lg:hidden")}><Tasks tasks={tasks} members={members} act={act} /></div>
          <div className={cn("space-y-6", tab === "tasks" && "max-lg:hidden")}>
            <Members members={members} act={act} />
            <Files roomId={room.id} events={view.events} />
          </div>
        </aside>
      </div>
    </div>
  );
}

const tokens = (n: number) => (n < 10_000 ? String(n) : `${(n / 10_000).toFixed(n < 1_000_000 ? 1 : 0)} 万`);

function Heading({ children }: { children: React.ReactNode }) {
  return <h2 className="mb-2 text-xs font-medium text-muted-foreground">{children}</h2>;
}

/** useBusy runs one action at a time. / useBusy 一次只执行一个操作。 */
function useBusy(): [boolean, (work: () => Promise<unknown>) => void] {
  const [busy, setBusy] = React.useState(false);
  return [busy, (work) => {
    setBusy(true);
    void work().finally(() => setBusy(false));
  }];
}

function Controls({ state, act }: { state: RoomState; act: Act }) {
  const [busy, run] = useBusy();
  const working = state.members.some((m) => m.status === "working");
  if (state.room.status === "paused") {
    return state.room.reason === "token_limit" ? null : <Button size="sm" disabled={busy} onClick={() => run(() => act("resume", {}))}><PlayIcon />继续</Button>;
  }
  if (state.room.status === "done") return null;
  return (
    <span className="flex gap-2">
      <Button size="sm" variant="outline" disabled={busy} title="让进行中的回合做完，之后不再开始新的回合" onClick={() => run(() => act("pause", {}))}><PauseIcon />暂停</Button>
      {working ? <Button size="sm" variant="destructive" disabled={busy} title="立即停止进行中的回合，未提交的结果会丢弃" onClick={() => run(() => act("pause", { stop: true }))}><SquareIcon />停止</Button> : null}
    </span>
  );
}

function Notice({ state: { room }, act }: { state: RoomState; act: Act }) {
  const [busy, run] = useBusy();
  const [units, setUnits] = React.useState("");
  const text = roomReasonText(room);
  if (text === "" || room.status === "active" || room.status === "done") return null;
  const least = Math.ceil((Math.max(room.tokenLimit, room.tokensUsed) + 1) / 10_000);
  const limit = Math.round(Number(units === "" ? least * 2 : units) * 10_000);
  return (
    <div role="status" className="flex shrink-0 flex-wrap items-center gap-2 border-b bg-amber-500/10 px-4 py-2 text-sm md:px-6">
      <span className="flex-1">{text}</span>
      {room.reason === "token_limit" ? (
        <>
          <Input type="number" min={least} max={MAX_TOKEN_LIMIT / 10_000} value={units === "" ? least * 2 : units} aria-label="新的用量上限（万 Token）" onChange={(e) => setUnits(e.target.value)} className="h-7 w-28" />
          <span className="text-xs text-muted-foreground">万 Token</span>
          <Button size="sm" disabled={busy || !(limit > room.tokensUsed && limit >= room.tokenLimit && limit <= MAX_TOKEN_LIMIT)} onClick={() => run(() => act("resume", { token_limit: limit }))}>提高并继续</Button>
        </>
      ) : null}
    </div>
  );
}

function Feed({ roomId, view, onEarlier }: { roomId: string; view: RoomView; onEarlier: (page: RoomEvent[]) => void }) {
  const scroller = React.useRef<HTMLDivElement>(null);
  const pinned = React.useRef(true);
  const [busy, run] = useBusy();
  const live = Object.entries(view.live);
  const firstSeq = view.events[0]?.seq ?? 1;

  // Stay at the bottom while the reader is there. / 读者停在底部时保持在底部。
  React.useLayoutEffect(() => {
    const at = scroller.current;
    if (at && pinned.current) at.scrollTop = at.scrollHeight;
  }, [view.events, view.live]);

  async function earlier() {
    const result = await studioCall("GET", `collab/rooms/${roomId}/events?before=${firstSeq}`, undefined, parseEvents);
    if (result.ok) onEarlier(result.data);
    else toast.error(roomFailure(result.code));
  }

  return (
    <div ref={scroller} className="min-h-0 flex-1 overflow-y-auto" onScroll={(e) => {
      const at = e.currentTarget;
      pinned.current = at.scrollHeight - at.scrollTop - at.clientHeight < 40;
    }}>
      <ol className="mx-auto flex w-full max-w-3xl flex-col gap-3 px-4 py-4 sm:px-6">
        {firstSeq > 1 ? <li className="text-center"><Button size="sm" variant="ghost" disabled={busy} onClick={() => run(earlier)}>加载更早的动态</Button></li> : null}
        {view.events.map((event) => <Entry key={event.seq} roomId={roomId} event={event} goal={view.state.room.goal} />)}
        {live.map(([id, turn]) => (
          <li key={id} className="grid gap-1">
            <p className="flex items-center gap-1.5 text-xs text-muted-foreground"><Loader2Icon className="size-3 animate-spin" />{turn.member} 正在工作</p>
            <div className="max-h-72 overflow-y-auto rounded-xl border border-dashed px-4 py-2.5 text-sm break-words whitespace-pre-wrap text-muted-foreground">{turn.text}</div>
          </li>
        ))}
        {live.length === 0 ? view.state.members.filter((m) => m.status === "working").map((m) => (
          <li key={m.name} className="flex items-center gap-1.5 text-xs text-muted-foreground"><Loader2Icon className="size-3 animate-spin" />{m.name} 正在工作</li>
        )) : null}
      </ol>
    </div>
  );
}

/** Entry is one event: something said as a message, anything else as a line.
 * Entry 是一个事件：发言显示为消息，其他显示为一行。 */
function Entry({ roomId, event, goal }: { roomId: string; event: RoomEvent; goal: string }) {
  const time = <time dateTime={event.at} className="shrink-0 text-xs text-muted-foreground/70" suppressHydrationWarning>{clock(event.at)}</time>;
  const said = event.kind === "message" || event.kind === "question" || (event.kind === "turn" && event.detail === "succeeded" && event.text !== "");
  if (said || (event.kind === "room" && event.detail === "created")) {
    const text = said ? event.text : goal;
    const mine = event.from === HUMAN;
    return (
      <li className={cn("grid gap-1", mine && "justify-items-end")}>
        <p className="flex items-center gap-2 text-xs">
          <span className="font-medium">{memberLabel(event.from)}</span>
          {event.kind === "question" ? <span className="text-amber-700 dark:text-amber-300">向你提问</span> : null}
          {event.kind === "room" ? <span className="text-muted-foreground">设定了目标</span> : null}
          {event.kind === "turn" ? <span className="text-muted-foreground">回合小结</span> : null}
          {event.kind === "message" ? <span className="text-muted-foreground">对{event.to === "" ? "所有人" : memberLabel(event.to)}说</span> : null}
          {time}
        </p>
        <div className={cn("max-w-full min-w-0 rounded-2xl px-4 py-2.5 text-sm", mine ? "bg-muted" : "border", event.kind === "question" && "border-amber-500/50 bg-amber-500/5")}>
          {mine ? <p className="break-words whitespace-pre-wrap">{text}</p> : <Markdown text={text} />}
        </div>
      </li>
    );
  }
  const note = event.kind === "task" && event.detail !== "blocked" ? event.text : "";
  return (
    <li className={cn("grid gap-1 border-l-2 pl-3 text-xs", event.kind === "rejected" || event.detail === "blocked" || (event.kind === "turn" && event.detail !== "succeeded") ? "border-amber-500/60" : "border-border")}>
      <p className="flex items-center gap-2 text-muted-foreground"><span className="min-w-0 break-words">{eventText(event)}</span>{time}</p>
      {note ? <p className="text-sm break-words whitespace-pre-wrap">{note}</p> : null}
      {event.file ? <FileLink roomId={roomId} event={event} /> : null}
    </li>
  );
}

function clock(iso: string): string {
  const at = new Date(iso);
  return Number.isNaN(at.getTime()) ? "" : at.toLocaleTimeString("zh-CN", { hour: "2-digit", minute: "2-digit" });
}

function FileLink({ roomId, event }: { roomId: string; event: RoomEvent }) {
  if (!event.file) return null;
  const name = fileLabel(event);
  const Icon = event.file.kind === "attachment" ? FileTextIcon : FileCodeIcon;
  return (
    <a href={fileHref(roomId, event.file.id, name)} download={name} className="inline-flex w-fit max-w-full items-center gap-2 rounded-lg border px-2.5 py-1.5 text-sm hover:bg-muted">
      <Icon className="size-4 shrink-0 text-muted-foreground" />
      <span className="truncate">{name}</span>
      <span className="shrink-0 text-xs text-muted-foreground">{fileSize(event.file.size)}</span>
      <DownloadIcon className="size-3.5 shrink-0 text-muted-foreground" />
    </a>
  );
}

function ToSelect({ members, value, onChange, all, label, id }: { members: Member[]; value: string; onChange: (to: string) => void; all: string; label: string; id?: string }) {
  return (
    <select id={id} aria-label={label} value={value} onChange={(e) => onChange(e.target.value)} className="h-7 max-w-40 rounded-md border border-input bg-background px-1.5 text-sm outline-none focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50">
      <option value="">{all}</option>
      {members.map((m) => <option key={m.name} value={m.name}>{m.name}</option>)}
    </select>
  );
}

function Speak({ roomId, members, act }: { roomId: string; members: Member[]; act: Act }) {
  const [text, setText] = React.useState("");
  const [picked, setPicked] = React.useState<string | null>(null);
  const [busy, run] = useBusy();
  const file = React.useRef<HTMLInputElement>(null);
  // An answer goes to whoever asked, unless the user chose someone.
  // 回答默认给提问的成员，除非用户另选了人。
  const asking = members.filter((m) => m.status === "asking");
  const to = picked ?? (asking.length === 1 ? asking[0].name : "");

  function send() {
    if (busy || text.trim() === "") return;
    run(async () => {
      if (await act("messages", { to, text: text.trim() })) {
        setText("");
        setPicked(null);
      }
    });
  }

  async function give(chosen: File[]) {
    for (const one of chosen) {
      const failed = one.size > MAX_ROOM_FILE_BYTES ? `「${one.name}」超过 64 MB。` : await uploadRoomFile(roomId, one, to);
      if (failed) toast.error(failed);
    }
  }

  return (
    <div className="shrink-0 px-4 pb-4 sm:px-6">
      <div className="mx-auto w-full max-w-3xl rounded-2xl border bg-background p-2 shadow-sm focus-within:border-ring">
        <textarea value={text} rows={2} aria-label="给房间发消息" placeholder={asking.length > 0 ? `回答${asking.map((m) => m.name).join("、")}的问题…` : "补充要求、纠正方向，或让某个成员做一件事…"}
          onChange={(e) => setText(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
              e.preventDefault();
              send();
            }
          }}
          className="max-h-48 w-full resize-none bg-transparent px-2 py-1 text-[15px] outline-none field-sizing-content placeholder:text-muted-foreground" />
        <div className="flex items-center gap-2">
          <ToSelect members={members} value={to} onChange={setPicked} all="所有人" label="发给谁" />
          <input ref={file} type="file" multiple className="hidden" onChange={(e) => {
            const chosen = Array.from(e.target.files ?? []);
            e.target.value = "";
            run(() => give(chosen));
          }} />
          <Button size="icon-sm" variant="ghost" aria-label="发送文件" title="发送文件；.bundle 会作为代码交给成员" disabled={busy} onClick={() => file.current?.click()}><PaperclipIcon /></Button>
          <Button size="icon" className="ml-auto rounded-full" aria-label="发送" disabled={busy || text.trim() === ""} onClick={send}>{busy ? <Loader2Icon className="animate-spin" /> : <ArrowUpIcon />}</Button>
        </div>
      </div>
    </div>
  );
}

function Tasks({ tasks, members, act }: { tasks: Task[]; members: Member[]; act: Act }) {
  const [adding, setAdding] = React.useState(false);
  const done = tasks.filter((t) => t.status === "done").length;
  return (
    <section aria-label="任务">
      <div className="flex items-start justify-between">
        <Heading>任务 {tasks.length > 0 ? `${done}/${tasks.length}` : ""}</Heading>
        <Button size="xs" variant="ghost" onClick={() => setAdding(!adding)}><PlusIcon />新增</Button>
      </div>
      {adding ? <TaskForm members={members} act={act} onClose={() => setAdding(false)} /> : null}
      {tasks.length === 0 && !adding ? <p className="text-sm text-muted-foreground">成员还没有拆分任务。</p> : null}
      <ul className="space-y-2">{tasks.map((task) => <TaskCard key={task.number} task={task} members={members} act={act} />)}</ul>
    </section>
  );
}

function TaskForm({ members, act, onClose }: { members: Member[]; act: Act; onClose: () => void }) {
  const [title, setTitle] = React.useState("");
  const [text, setText] = React.useState("");
  const [to, setTo] = React.useState("");
  const [busy, run] = useBusy();
  return (
    <form className="mb-3 grid gap-2 rounded-xl border p-3" onSubmit={(e) => {
      e.preventDefault();
      if (title.trim() !== "") run(async () => { if (await act("tasks", { title: title.trim(), text: text.trim(), to })) onClose(); });
    }}>
      <Input autoFocus value={title} maxLength={200} aria-label="任务标题" placeholder="任务标题" onChange={(e) => setTitle(e.target.value)} />
      <textarea value={text} rows={2} aria-label="任务说明" placeholder="说明（可选）" onChange={(e) => setText(e.target.value)} className={FIELD} />
      <div className="flex items-center gap-2">
        <ToSelect members={members} value={to} onChange={setTo} all="由成员认领" label="交给谁" />
        <Button type="submit" size="sm" className="ml-auto" disabled={busy || title.trim() === ""}>添加</Button>
        <Button type="button" size="sm" variant="ghost" onClick={onClose}>取消</Button>
      </div>
    </form>
  );
}

function TaskCard({ task, members, act }: { task: Task; members: Member[]; act: Act }) {
  const [moving, setMoving] = React.useState(false);
  const [to, setTo] = React.useState(task.assignee);
  const [text, setText] = React.useState("");
  const [busy, run] = useBusy();
  const going = task.status === "doing" && members.some((m) => m.name === task.assignee && (m.status === "working" || m.status === "queued"));
  const waitsFor = task.status === "open" && task.dependsOn.length > 0 ? `等待 ${task.dependsOn.map((n) => `#${n}`).join("、")}` : "";
  return (
    <li className="rounded-xl border p-3 text-sm">
      <div className="flex items-start gap-2">
        <p className="min-w-0 flex-1 font-medium break-words"><span className="text-muted-foreground">#{task.number}</span> {task.title}</p>
        <TaskBadge status={task.status} />
      </div>
      <p className="mt-1 text-xs text-muted-foreground">
        {[task.assignee ? `由${memberLabel(task.assignee)}负责` : task.asked ? `正在询问${memberLabel(task.asked)}` : "未指定", waitsFor, task.block ? turnErrorText(task.block) : ""].filter(Boolean).join(" · ")}
      </p>
      {task.body || task.result ? (
        <details className="mt-1.5 text-xs">
          <summary className="cursor-pointer text-muted-foreground">详情</summary>
          {task.body ? <p className="mt-1 break-words whitespace-pre-wrap">{task.body}</p> : null}
          {task.result ? <p className="mt-1 break-words whitespace-pre-wrap"><span className="text-muted-foreground">结果：</span>{task.result}</p> : null}
        </details>
      ) : null}
      {moving ? (
        <form className="mt-2 grid gap-2" onSubmit={(e) => {
          e.preventDefault();
          run(async () => { if (await act(`tasks/${task.number}/retry`, { to, text: text.trim(), version: task.version })) setMoving(false); });
        }}>
          <textarea value={text} rows={2} aria-label="补充说明" placeholder="补充说明（可选）" onChange={(e) => setText(e.target.value)} className={FIELD} />
          <div className="flex items-center gap-2">
            <ToSelect members={members} value={to} onChange={setTo} all="由成员认领" label="改派给谁" />
            <Button type="submit" size="sm" className="ml-auto" disabled={busy}>确定</Button>
            <Button type="button" size="sm" variant="ghost" onClick={() => setMoving(false)}>取消</Button>
          </div>
        </form>
      ) : going ? null : (
        <Button size="xs" variant="ghost" className="mt-1 -ml-2" onClick={() => { setTo(task.assignee); setMoving(true); }}><RotateCcwIcon />{task.status === "done" ? "重新打开" : task.status === "blocked" ? "重试或改派" : "改派"}</Button>
      )}
    </li>
  );
}

function Members({ members, act }: { members: Member[]; act: Act }) {
  const [busy, run] = useBusy();
  return (
    <section aria-label="成员">
      <Heading>成员</Heading>
      <ul className="space-y-2">
        {members.map((m) => (
          <li key={m.name} className="rounded-xl border p-3 text-sm">
            <div className="flex items-center gap-2">
              <span className="min-w-0 flex-1 truncate font-medium">{m.name}</span>
              <MemberBadge status={m.status} />
            </div>
            <p className="mt-0.5 truncate text-xs text-muted-foreground" title={m.model}>{m.model}</p>
            {m.error ? <p className="mt-1 text-xs text-amber-700 dark:text-amber-300">{turnErrorText(m.error)}</p> : null}
            {m.role ? <details className="mt-1 text-xs"><summary className="cursor-pointer text-muted-foreground">角色说明</summary><p className="mt-1 break-words whitespace-pre-wrap">{m.role}</p></details> : null}
            {m.status === "stopped" ? (
              <div className="mt-2 flex flex-wrap gap-2">
                <Button size="xs" variant="outline" disabled={busy} onClick={() => run(() => act("members/retry", { member: m.name }))}><RotateCcwIcon />重试</Button>
                <Button size="xs" variant="ghost" disabled={busy} title="在另一个节点新建工作区，只恢复已提交的代码和收到的文件" onClick={() => run(() => act("members/retry", { member: m.name, move: true }))}>换节点重试</Button>
              </div>
            ) : null}
          </li>
        ))}
      </ul>
    </section>
  );
}

function Files({ roomId, events }: { roomId: string; events: RoomEvent[] }) {
  const files = latestFiles(events);
  return (
    <section aria-label="文件">
      <Heading>文件</Heading>
      {files.length === 0 ? <p className="text-sm text-muted-foreground">还没有文件。</p> : (
        <ul className="grid gap-2">{files.map((event) => (
          <li key={event.seq} className="grid gap-0.5"><FileLink roomId={roomId} event={event} /><span className="text-xs text-muted-foreground">来自{memberLabel(event.from)}{event.to ? `，给${memberLabel(event.to)}` : ""}</span></li>
        ))}</ul>
      )}
    </section>
  );
}
