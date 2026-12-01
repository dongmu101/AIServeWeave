import type { Metadata } from "next";

import { ImagePage } from "@/components/studio/media/image-page";
import { errorMessage } from "@/lib/studio/contract";
import { loadGenerations, loadImageModels, requireSession } from "@/lib/server/studio";

export const metadata: Metadata = { title: "图像" };

/** Image generation and its past tasks. / 图像生成及其历史任务。 */
export default async function Page() {
  const returnTo = "/media/image";
  const session = await requireSession(returnTo);
  const [models, history] = await Promise.all([loadImageModels(session, returnTo), loadGenerations(session, "image", returnTo)]);
  return (
    <ImagePage
      catalog={models.kind === "ok" ? models.value : null}
      error={models.kind === "ok" ? "" : errorMessage(models.kind === "error" ? models.code : "upstream")}
      history={history.kind === "ok" ? { ...history.value, error: "" } : { entries: [], next: "", error: errorMessage(history.kind === "error" ? history.code : "upstream") }}
    />
  );
}
