import { Message } from "@/components/i18n/message";
import { LanguageSwitcher } from "@/components/i18n/language-switcher";
import Link from "next/link";
import { notFound, redirect } from "next/navigation";

import { SignupForm } from "@/app/signup/signup-form";
import { LEGAL_PATHS, SiteFooter } from "@/components/site/site-footer";
import { internalPath, loginPath } from "@/lib/console/internal-path";
import { serverConfig } from "@/lib/server/config";
import { readSession } from "@/lib/server/session";
import { signupEmailVerification } from "@/lib/server/signup-options";

/**
 * The self-service sign-up page. It exists only when the deployment sets
 * AISW_CONSOLE_SIGNUP_ENABLED; otherwise it is a 404 like any unknown page.
 * A visitor who is already signed in is sent to the console instead. Whether
 * the form asks for a mailed code is asked of the control plane; when it
 * cannot say, the form renders without one and the sign-up itself reports
 * the failure.
 *
 * 自助注册页。只有部署设置了 AISW_CONSOLE_SIGNUP_ENABLED 时它才存在，否则与任何未知
 * 页面一样是 404。已登录的访客会被送往控制台。表单是否要求邮件验证码由控制面回答；无法回答时
 * 表单不带验证码渲染，由注册本身报告失败。
 */
export default async function SignupPage({ searchParams }: { searchParams: Promise<{ next?: string | string[] }> }) {
  if (!serverConfig().signupEnabled) {
    notFound();
  }
  const requested = (await searchParams).next;
  const target = internalPath(Array.isArray(requested) ? requested[0] : requested);
  const session = await readSession();
  if (session) {
    redirect(target);
  }

  const emailVerification = (await signupEmailVerification()) ?? false;

  return (
    <>
    <main className="flex flex-1 items-center justify-center p-6">
      <div className="w-full max-w-sm">
        <div className="mb-6 flex justify-end"><LanguageSwitcher /></div>
        <div className="mb-6 space-y-1">
          <h1 className="font-heading text-xl font-semibold"><Message id="auth.registerTenant" /></h1>
          <p className="text-sm text-muted-foreground">
            <Message id="auth.createANewTenantAndBecomeItsOwner" /></p>
        </div>
        <SignupForm next={target} captchaEnabled={serverConfig().captchaEnabled} emailVerification={emailVerification} />
        <p className="mt-4 text-xs text-muted-foreground"><Message id="site.signupConsent" values={{
          terms: <Link href={LEGAL_PATHS.terms} target="_blank" className="underline underline-offset-4"><Message id="site.terms" /></Link>,
          privacy: <Link href={LEGAL_PATHS.privacy} target="_blank" className="underline underline-offset-4"><Message id="site.privacy" /></Link>,
        }} /></p>
        <p className="mt-4 text-xs text-muted-foreground"><Message id="auth.alreadyHaveAnAccount_e11670" values={{ link: <Link href={loginPath(target)} className="underline underline-offset-4">
            <Message id="auth.signIn" /></Link> }} /></p>
      </div>
    </main>
    <SiteFooter />
    </>
  );
}
