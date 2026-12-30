import { RoomList } from "@/components/studio/collab/room-list";
import { collabErrorText } from "@/lib/studio/collab";
import { errorMessage } from "@/lib/studio/contract";
import { loadRooms, requireSession } from "@/lib/server/studio";

/**
 * The user's collaboration rooms. / 用户的协作房间列表。
 */
export default async function CollabPage() {
  const session = await requireSession("/collab");
  const loaded = await loadRooms(session, "/collab");
  const error = loaded.kind === "ok" ? "" : loaded.kind === "not_found" ? "当前部署没有开启协作。" : collabErrorText(loaded.code, errorMessage);
  return <RoomList rooms={loaded.kind === "ok" ? loaded.value : []} error={error} />;
}
