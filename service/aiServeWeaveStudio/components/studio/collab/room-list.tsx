"use client";

import * as React from "react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { PlusIcon, Trash2Icon, UsersIcon } from "lucide-react";
import { toast } from "sonner";

import { roomFailure, RoomBadge } from "@/components/studio/collab/parts";
import { studioCall } from "@/components/studio/flows/api";
import { Button, buttonVariants } from "@/components/ui/button";
import { roomReasonText, type Room } from "@/lib/studio/collab";
import { formatUpdatedAt } from "@/lib/studio/conversation-search";

/**
 * RoomList is the user's collaboration rooms: open, make and delete.
 * RoomList 是用户的协作房间列表：打开、新建与删除。
 */
export function RoomList({ rooms, error }: { rooms: Room[]; error: string }) {
  const [now] = React.useState(() => new Date());
  return (
    <div className="mx-auto grid w-full max-w-4xl gap-6 px-4 py-8 sm:px-6">
      <div className="flex flex-wrap items-center gap-3">
        <div className="min-w-0 flex-1">
          <h1 className="font-heading text-2xl font-medium">协作</h1>
          <p className="mt-1 text-sm text-muted-foreground">让几个不同角色的 Agent 围绕同一个目标工作：共用任务板，互相交接任务、代码和文件。</p>
        </div>
        <Link href="/collab/new" className={buttonVariants()}>
          <PlusIcon />
          新建房间
        </Link>
      </div>
      {error ? <p className="text-sm text-muted-foreground">房间列表加载失败：{error}</p> : null}
      {!error && rooms.length === 0 ? (
        <div className="flex flex-col items-center gap-3 rounded-2xl border border-dashed px-6 py-16 text-center">
          <UsersIcon className="size-8 text-muted-foreground" />
          <p className="font-medium">还没有协作房间</p>
          <p className="max-w-sm text-sm text-muted-foreground">写下目标，选好成员，例如开发、测试和评审，他们会自己分工并把结果交给下一位。</p>
        </div>
      ) : null}
      {rooms.length > 0 ? (
        <ul className="divide-y rounded-2xl border" aria-label="房间列表">
          {rooms.map((room) => <RoomRow key={room.id} room={room} now={now} />)}
        </ul>
      ) : null}
    </div>
  );
}

function RoomRow({ room, now }: { room: Room; now: Date }) {
  const router = useRouter();
  const [confirm, setConfirm] = React.useState(false);
  const [busy, setBusy] = React.useState(false);

  async function remove() {
    setBusy(true);
    const result = await studioCall("DELETE", `collab/rooms/${room.id}`);
    setBusy(false);
    setConfirm(false);
    if (!result.ok) toast.error(roomFailure(result.code));
    router.refresh();
  }

  if (confirm) {
    return (
      <li className="flex items-center gap-2 bg-destructive/5 px-4 py-3 text-sm">
        <span className="min-w-0 flex-1">删除「{room.name}」？成员会停止工作，任务、消息、文件和工作区都会删除。</span>
        <Button size="sm" variant="destructive" disabled={busy} onClick={() => void remove()}>删除</Button>
        <Button size="sm" variant="ghost" disabled={busy} onClick={() => setConfirm(false)}>取消</Button>
      </li>
    );
  }
  return (
    <li className="relative flex items-center gap-3 px-4 py-3 hover:bg-muted/50">
      <Link href={`/collab/${room.id}`} className="min-w-0 flex-1 after:absolute after:inset-0">
        <span className="block truncate font-medium">{room.name}</span>
        <span className="block truncate text-xs text-muted-foreground">{roomReasonText(room) || room.goal}</span>
      </Link>
      <RoomBadge status={room.status} />
      <span className="w-16 text-right text-xs text-muted-foreground max-sm:hidden" suppressHydrationWarning>{formatUpdatedAt(room.updatedAt, now)}</span>
      <button type="button" aria-label={`删除房间 ${room.name}`} onClick={() => setConfirm(true)}
        className="relative z-10 inline-flex size-8 items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground">
        <Trash2Icon className="size-4" />
      </button>
    </li>
  );
}
