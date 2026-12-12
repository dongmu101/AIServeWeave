import { requireSession } from "@/lib/server/studio";
import { Design } from "@/components/studio/design/entry";

export const metadata = { title: "AI 图片编辑器" };
export default async function Page() {
  await requireSession("/media/design");
  return <Design />;
}
