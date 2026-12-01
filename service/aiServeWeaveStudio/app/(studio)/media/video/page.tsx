import type { Metadata } from "next";

import { VideoPage } from "@/components/studio/media/video-page";
import { errorMessage } from "@/lib/studio/contract";
import { loadGenerations, loadVideoModels, requireSession } from "@/lib/server/studio";

export const metadata: Metadata = { title: "视频" };

/** Video generation and its past tasks. / 视频生成及其历史任务。 */
export default async function Page() {
  const returnTo = "/media/video";
  const session = await requireSession(returnTo);
  const [models, history] = await Promise.all([loadVideoModels(session, returnTo), loadGenerations(session, "video", returnTo)]);
  return (
    <VideoPage
      catalog={models.kind === "ok" ? models.value : null}
      error={models.kind === "ok" ? "" : errorMessage(models.kind === "error" ? models.code : "upstream")}
      history={history.kind === "ok" ? { ...history.value, error: "" } : { entries: [], next: "", error: errorMessage(history.kind === "error" ? history.code : "upstream") }}
    />
  );
}
