import { notFound } from "next/navigation";

import { RoomPage } from "@/components/studio/collab/room-view";
import { collabErrorText } from "@/lib/studio/collab";
import { errorMessage } from "@/lib/studio/contract";
import { loadRoom, requireSession } from "@/lib/server/studio";

/**
 * One collaboration room. / 单个协作房间。
 */
export default async function CollabRoomPage({ params }: PageProps<"/collab/[id]">) {
  const { id } = await params;
  const returnTo = `/collab/${id}`;
  const session = await requireSession(returnTo);
  const loaded = await loadRoom(session, id, returnTo);
  if (loaded.kind === "not_found") notFound();
  if (loaded.kind === "error") {
    return <div className="flex flex-1 items-center justify-center px-6 text-sm text-muted-foreground">房间加载失败：{collabErrorText(loaded.code, errorMessage)}</div>;
  }
  return <RoomPage key={id} initial={loaded.value} />;
}
