"use client";

import { cn } from "cn";

import { sendToSignIn } from "@/components/studio/session-expired";
import { collabErrorText, MEMBER_STATUS_TEXT, ROOM_STATUS_TEXT, TASK_STATUS_TEXT, type MemberStatus, type RoomStatus, type TaskStatus } from "@/lib/studio/collab";
import { errorMessage } from "@/lib/studio/contract";

/** roomFailure is the wording for a refused room call. / roomFailure 是房间调用被拒绝时的文案。 */
export function roomFailure(code: string): string {
  return collabErrorText(code, errorMessage);
}

export const FIELD = "w-full rounded-lg border border-input bg-background px-2.5 py-2 text-sm outline-none placeholder:text-muted-foreground focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50";

const TONE = {
  going: "bg-sky-500/10 text-sky-700 dark:text-sky-300",
  good: "bg-emerald-500/10 text-emerald-700 dark:text-emerald-300",
  look: "bg-amber-500/10 text-amber-700 dark:text-amber-300",
  bad: "bg-destructive/10 text-destructive",
  quiet: "bg-muted text-muted-foreground",
};

function Badge({ tone, text }: { tone: keyof typeof TONE; text: string }) {
  return <span className={cn("inline-flex h-6 shrink-0 items-center rounded-full px-2 text-xs font-medium", TONE[tone])}>{text}</span>;
}

const ROOM_TONE: Record<RoomStatus, keyof typeof TONE> = { active: "going", waiting: "look", paused: "quiet", done: "good" };
const MEMBER_TONE: Record<MemberStatus, keyof typeof TONE> = { idle: "quiet", queued: "quiet", working: "going", asking: "look", stopped: "bad" };
const TASK_TONE: Record<TaskStatus, keyof typeof TONE> = { open: "quiet", doing: "going", blocked: "bad", done: "good" };

export const RoomBadge = ({ status }: { status: RoomStatus }) => <Badge tone={ROOM_TONE[status] ?? "quiet"} text={ROOM_STATUS_TEXT[status] ?? status} />;
export const MemberBadge = ({ status }: { status: MemberStatus }) => <Badge tone={MEMBER_TONE[status] ?? "quiet"} text={MEMBER_STATUS_TEXT[status] ?? status} />;
export const TaskBadge = ({ status }: { status: TaskStatus }) => <Badge tone={TASK_TONE[status] ?? "quiet"} text={TASK_STATUS_TEXT[status] ?? status} />;

/** uploadRoomFile gives a room one file and returns "" or why it failed.
 * uploadRoomFile 把一个文件交给房间，返回 "" 或失败原因。 */
export async function uploadRoomFile(roomId: string, file: File, to: string): Promise<string> {
  const form = new FormData();
  form.append("file", file, file.name);
  let response: Response;
  try {
    response = await fetch(`/api/studio/collab/rooms/${roomId}/files?to=${encodeURIComponent(to)}`, { method: "POST", body: form });
  } catch {
    return `「${file.name}」没有上传成功，请检查网络后重试。`;
  }
  if (response.ok) return "";
  if (response.status === 401) sendToSignIn(window.location.pathname);
  const body = (await response.json().catch(() => null)) as { error?: unknown } | null;
  const code = typeof body?.error === "string" ? body.error : response.status === 413 ? "too_large" : "";
  return `「${file.name}」上传失败：${roomFailure(code)}`;
}
