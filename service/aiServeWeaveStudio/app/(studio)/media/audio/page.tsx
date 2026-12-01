import type { Metadata } from "next";

import { AudioPage } from "@/components/studio/media/audio-page";
import { requireSession } from "@/lib/server/studio";

export const metadata: Metadata = { title: "音频" };

/** Audio generation, not available yet. / 音频生成，尚未上线。 */
export default async function Page() {
  await requireSession("/media/audio");
  return <AudioPage />;
}
