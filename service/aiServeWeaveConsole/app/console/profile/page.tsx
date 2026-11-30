import { redirect } from "next/navigation";
import { readSession } from "@/lib/server/session";
import { ProfileView } from "@/app/console/profile/profile-view";

/** ProfilePage authenticates before exposing session facts to the view.
 * ProfilePage 在向视图提供会话事实之前完成身份校验。 */
export default async function ProfilePage() {
  const session = await readSession();
  if (!session) redirect("/login");
  return <ProfileView user={session.user} expiresAt={session.expiresAt} />;
}
