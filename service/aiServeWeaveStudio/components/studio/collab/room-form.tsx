"use client";

import * as React from "react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { PaperclipIcon, PlusIcon, Trash2Icon, XIcon } from "lucide-react";
import { toast } from "sonner";

import { FIELD, roomFailure, uploadRoomFile } from "@/components/studio/collab/parts";
import { studioCall } from "@/components/studio/flows/api";
import { ModelPicker } from "@/components/studio/model-picker";
import { Button, buttonVariants } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { DEFAULT_TOKEN_LIMIT, draftProblem, fileSize, MAX_MEMBERS, MAX_ROOM_FILE_BYTES, MIN_MEMBERS, parseRoomState, ROLE_TEMPLATES, type DraftMember } from "@/lib/studio/collab";
import type { StudioModel } from "@/lib/studio/contract";

const TOKENS_PER_UNIT = 10_000;

/**
 * RoomForm makes a room. It starts with the built-in roles, all editable.
 * With starting files the room is made on hold, given the files and only
 * then started, so the first member finds them there.
 *
 * RoomForm 新建房间，初始为内置角色，均可修改。带有初始文件时，房间先以暂停状态创建，收下
 * 文件后才开始，因此第一位成员开工时文件已经就绪。
 */
export function RoomForm({ models, modelsError }: { models: StudioModel[]; modelsError: string }) {
  const router = useRouter();
  const first = models[0]?.id ?? "";
  const [name, setName] = React.useState("");
  const [goal, setGoal] = React.useState("");
  const [units, setUnits] = React.useState(String(DEFAULT_TOKEN_LIMIT / TOKENS_PER_UNIT));
  const [members, setMembers] = React.useState<(DraftMember & { key: number })[]>(() => ROLE_TEMPLATES.map((t, key) => ({ ...t, model: first, key })));
  const [files, setFiles] = React.useState<File[]>([]);
  const [problem, setProblem] = React.useState("");
  const [busy, setBusy] = React.useState(false);
  const nextKey = React.useRef(ROLE_TEMPLATES.length);
  const picker = React.useRef<HTMLInputElement>(null);

  const change = (key: number, patch: Partial<DraftMember>) => setMembers((all) => all.map((m) => (m.key === key ? { ...m, ...patch } : m)));

  function addMember() {
    const template = ROLE_TEMPLATES.find((t) => !members.some((m) => m.name.trim() === t.name)) ?? { name: "", role: "" };
    setMembers((all) => [...all, { ...template, model: first, key: nextKey.current++ }]);
  }

  function addFiles(chosen: FileList | null) {
    const all = Array.from(chosen ?? []);
    const large = all.find((f) => f.size > MAX_ROOM_FILE_BYTES);
    if (large) toast.error(`「${large.name}」超过 64 MB，没有添加。`);
    setFiles((now) => [...now, ...all.filter((f) => f.size <= MAX_ROOM_FILE_BYTES)]);
  }

  async function submit(event: React.FormEvent) {
    event.preventDefault();
    const draft = { name: name.trim(), goal: goal.trim(), tokenLimit: Math.round(Number(units) * TOKENS_PER_UNIT), members };
    const wrong = draftProblem(draft);
    setProblem(wrong);
    if (wrong) return;
    setBusy(true);
    const made = await studioCall("POST", "collab/rooms", {
      name: draft.name, goal: draft.goal, token_limit: draft.tokenLimit, hold: files.length > 0,
      members: members.map((m) => ({ name: m.name.trim(), role: m.role.trim(), model: m.model })),
    }, parseRoomState);
    if (!made.ok) {
      setBusy(false);
      setProblem(roomFailure(made.code));
      return;
    }
    const id = made.data.room.id;
    if (files.length > 0) {
      for (const file of files) {
        const failed = await uploadRoomFile(id, file, "");
        if (failed) {
          // The room is there, on hold: the user adds the file and resumes.
          // 房间已经建好并处于暂停状态：用户补上文件后再继续。
          toast.error(`${failed} 房间已建好但尚未开始，请补上文件后点击「继续」。`);
          router.push(`/collab/${id}`);
          return;
        }
      }
      const resumed = await studioCall("POST", `collab/rooms/${id}/resume`, {});
      if (!resumed.ok) toast.error(roomFailure(resumed.code));
    }
    router.push(`/collab/${id}`);
  }

  return (
    <form onSubmit={(event) => void submit(event)} className="mx-auto grid w-full max-w-3xl gap-6 px-4 py-8 sm:px-6">
      <div>
        <h1 className="font-heading text-2xl font-medium">新建协作房间</h1>
        <p className="mt-1 text-sm text-muted-foreground">第一位成员先开始，之后由成员自己分工和交接。所有成员地位相同，没有队长。</p>
      </div>
      {modelsError ? <p role="alert" className="text-sm text-destructive">模型列表加载失败：{modelsError}</p> : null}
      {!modelsError && models.length === 0 ? <p role="alert" className="text-sm text-destructive">当前没有可参与协作的模型。需要有在线节点开启了协作，请联系管理员。</p> : null}

      <label className="grid gap-1.5 text-sm font-medium">
        房间名称
        <Input value={name} maxLength={200} onChange={(e) => setName(e.target.value)} placeholder="例如：给订单接口加分页" className="h-9" />
      </label>
      <label className="grid gap-1.5 text-sm font-medium">
        目标
        <textarea value={goal} rows={5} onChange={(e) => setGoal(e.target.value)} placeholder="要做成什么、有哪些限制、怎样算完成" className={FIELD} />
      </label>

      <fieldset className="grid gap-3">
        <legend className="mb-1.5 text-sm font-medium">成员（{members.length}/{MAX_MEMBERS}）</legend>
        {members.map((m, i) => (
          <div key={m.key} className="grid gap-2 rounded-xl border p-3">
            <div className="flex flex-wrap items-center gap-2">
              <Input value={m.name} maxLength={32} aria-label={`第 ${i + 1} 名成员的名字`} placeholder="成员名" onChange={(e) => change(m.key, { name: e.target.value })} className="h-8 w-40" />
              {i === 0 ? <span className="text-xs text-muted-foreground">先开始</span> : null}
              <span className="ml-auto min-w-0 text-sm"><ModelPicker models={models} value={m.model} onChange={(model) => change(m.key, { model })} side="bottom" /></span>
              <button type="button" aria-label={`移除成员 ${m.name}`} disabled={members.length <= MIN_MEMBERS} onClick={() => setMembers((all) => all.filter((o) => o.key !== m.key))}
                className="inline-flex size-8 items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-40">
                <Trash2Icon className="size-4" />
              </button>
            </div>
            <textarea value={m.role} rows={3} aria-label={`${m.name || "成员"}的角色说明`} placeholder="这名成员负责什么、不负责什么" onChange={(e) => change(m.key, { role: e.target.value })} className={FIELD} />
          </div>
        ))}
        <div>
          <Button type="button" variant="outline" disabled={members.length >= MAX_MEMBERS} onClick={addMember}>
            <PlusIcon />
            添加成员
          </Button>
        </div>
      </fieldset>

      <div className="grid gap-2">
        <p className="text-sm font-medium">初始文件（可选）</p>
        <p className="text-xs text-muted-foreground">
          代码仓库请用 <code>git bundle create repo.bundle --all</code> 打包上传，成员会得到完整历史；其他文件会放进成员的收件目录。单个文件不超过 64 MB。工作区不能访问网络，请一并提供所需依赖。
        </p>
        {files.length > 0 ? (
          <ul className="flex flex-wrap gap-2">
            {files.map((file, i) => (
              <li key={`${file.name}-${i}`} className="inline-flex max-w-full items-center gap-2 rounded-lg border px-2.5 py-1.5 text-sm">
                <span className="truncate">{file.name}</span>
                <span className="text-xs text-muted-foreground">{fileSize(file.size)}</span>
                <button type="button" aria-label={`移除 ${file.name}`} onClick={() => setFiles((all) => all.filter((_, at) => at !== i))} className="text-muted-foreground hover:text-foreground"><XIcon className="size-3.5" /></button>
              </li>
            ))}
          </ul>
        ) : null}
        <div>
          <input ref={picker} type="file" multiple className="hidden" onChange={(e) => { addFiles(e.target.files); e.target.value = ""; }} />
          <Button type="button" variant="outline" onClick={() => picker.current?.click()}>
            <PaperclipIcon />
            选择文件
          </Button>
        </div>
      </div>

      <label className="grid gap-1.5 text-sm font-medium">
        用量上限（万 Token）
        <Input type="number" inputMode="numeric" min={1} max={100000} value={units} onChange={(e) => setUnits(e.target.value)} className="h-9 w-40" />
        <span className="text-xs font-normal text-muted-foreground">所有成员合计，达到后房间暂停，可以提高后继续。按实际用量计费。</span>
      </label>

      {problem ? <p role="alert" className="text-sm text-destructive">{problem}</p> : null}
      <div className="flex gap-2">
        <Button type="submit" size="lg" disabled={busy || models.length === 0}>{busy ? "正在创建…" : "创建并开始"}</Button>
        <Link href="/collab" className={buttonVariants({ variant: "ghost", size: "lg" })}>取消</Link>
      </div>
    </form>
  );
}
