import { redirect } from "next/navigation";
import { readSession } from "@/lib/server/session";
import { OverviewView } from "@/app/console/overview-view";

/** OverviewPage authenticates before rendering the overview for the session user.
 * OverviewPage 在为会话用户渲染概览之前完成身份校验。 */
export default async function OverviewPage() {
  const session = await readSession();
  if (!session) redirect("/login");
  return <OverviewView user={session.user} />;
}
