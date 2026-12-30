import { RoomForm } from "@/components/studio/collab/room-form";
import { collabErrorText } from "@/lib/studio/collab";
import { errorMessage } from "@/lib/studio/contract";
import { loadCollabModels, requireSession } from "@/lib/server/studio";

/**
 * Making a room: its goal, its members and what they are for.
 * 新建房间：目标、成员及其职责。
 */
export default async function NewRoomPage() {
  const session = await requireSession("/collab/new");
  const models = await loadCollabModels(session, "/collab/new");
  const error = models.kind === "ok" ? "" : models.kind === "not_found" ? "当前部署没有开启协作。" : collabErrorText(models.code, errorMessage);
  return <RoomForm models={models.kind === "ok" ? models.value : []} modelsError={error} />;
}
