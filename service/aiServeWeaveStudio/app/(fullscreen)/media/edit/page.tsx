import type { Metadata } from "next";

import { EditPage } from "@/components/studio/media/edit-page";
import { requireSession } from "@/lib/server/studio";

export const metadata: Metadata = { title: "图片编辑" };

/** The PhotoCraft image editor; `?run=&artifact=&name=` opens a run artifact. / PhotoCraft 图片编辑器；`?run=&artifact=&name=` 打开一个运行产物。 */
export default async function Page({ searchParams }: { searchParams: Promise<Record<string, string | string[] | undefined>> }) {
  const params = await searchParams;
  const one = (key: string) => (typeof params[key] === "string" ? params[key] : "");
  const query = new URLSearchParams();
  for (const key of ["run", "artifact", "name"]) if (one(key)) query.set(key, one(key));
  await requireSession(query.size > 0 ? `/media/edit?${query}` : "/media/edit");
  return <EditPage runId={one("run")} artifactId={one("artifact")} filename={one("name")} />;
}
