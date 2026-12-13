"use client";
import { ErrorMessage } from "@/components/i18n/error-message";


import { Message } from "@/components/i18n/message";


import * as React from "react";
import { useRouter } from "next/navigation";

import { CaptchaField, type CaptchaFieldHandle } from "@/components/console/captcha-field";
import { FormError } from "@/components/console/states";
import { SubmitButton } from "@/components/console/submit-button";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { sendSignupCode, signUp } from "@/lib/console/api-client";
import { MessageError } from "@/lib/i18n/problem";
import {
  MAX_TENANT_NAME_LENGTH,
  MIN_SIGNUP_PASSWORD_LENGTH,
  RESEND_COOLDOWN_SECONDS,
  VERIFICATION_CODE_LENGTH,
  signupProblem,
} from "@/lib/console/signup";

/**
 * SignupForm posts a new tenant and its owner to the Console's own sign-up
 * route, which signs the owner in on success. As on the sign-in form, the
 * passwords live in component state for one submission and are cleared when
 * it settles, whichever way it settled.
 *
 * With emailVerification on, the person first has a code mailed to the
 * address and types it in. The human check then guards sending the code,
 * not the sign-up itself.
 *
 * SignupForm 把新租户及其 owner 提交给 Console 自己的注册路由，成功后该路由会为 owner
 * 登录。与登录表单一样，密码只在一次提交期间存活于组件状态中，无论结果如何，尘埃落定即
 * 清除。
 *
 * 开启 emailVerification 时，先向邮箱发送验证码并填写。此时人机验证守卫的是发码，而不是注册本身。
 */
export function SignupForm({
  next,
  captchaEnabled,
  emailVerification = false,
}: {
  next: string;
  captchaEnabled: boolean;
  emailVerification?: boolean;
}) {
  const router = useRouter();
  const [tenantName, setTenantName] = React.useState("");
  const [email, setEmail] = React.useState("");
  const [password, setPassword] = React.useState("");
  const [confirmPassword, setConfirmPassword] = React.useState("");
  const [verificationCode, setVerificationCode] = React.useState("");
  const [pending, setPending] = React.useState(false);
  const [sendingCode, setSendingCode] = React.useState(false);
  const [codeSentTo, setCodeSentTo] = React.useState<string | null>(null);
  const [cooldown, setCooldown] = React.useState(0);
  const [error, setError] = React.useState<React.ReactNode>(null);
  const [captcha, setCaptcha] = React.useState<string | null>(null);
  const captchaField = React.useRef<CaptchaFieldHandle>(null);
  // With email verification the human check guards the send, not the submit.
  // 开启邮箱验证时，人机验证守卫的是发码，而不是提交。
  const awaitingCaptcha = captchaEnabled && captcha === null;
  const submitAwaitsCaptcha = !emailVerification && awaitingCaptcha;

  React.useEffect(() => {
    if (cooldown <= 0) {
      return;
    }
    const timer = setTimeout(() => setCooldown((left) => Math.max(0, left - 1)), 1000);
    return () => clearTimeout(timer);
  }, [cooldown]);

  async function sendCode() {
    if (sendingCode || pending || cooldown > 0 || awaitingCaptcha) {
      return;
    }
    const address = email.trim();
    if (address === "") {
      setError(<ErrorMessage error={new MessageError("tenant.enterAnEmailAddress")} />);
      return;
    }
    setSendingCode(true);
    setError(null);
    try {
      await sendSignupCode({ email: address, ...(captcha === null ? {} : { captcha }) });
      setCodeSentTo(address);
      setCooldown(RESEND_COOLDOWN_SECONDS);
    } catch (failure) {
      setError(<ErrorMessage error={failure} />);
    } finally {
      captchaField.current?.reset();
      setSendingCode(false);
    }
  }

  async function submit(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (pending || submitAwaitsCaptcha) {
      return;
    }
    const problem = signupProblem(
      { tenantName, email, password, confirmPassword, verificationCode },
      { emailVerification }
    );
    if (problem) {
      setError(<ErrorMessage error={problem} />);
      return;
    }
    setPending(true);
    setError(null);
    try {
      await signUp({
        tenantName: tenantName.trim(),
        email: email.trim(),
        password,
        ...(emailVerification ? { verificationCode: verificationCode.trim() } : {}),
        ...(!emailVerification && captcha !== null ? { captcha } : {}),
      });
      setPassword("");
      setConfirmPassword("");
      if (!emailVerification) {
        captchaField.current?.reset();
      }
      router.replace(next);
      router.refresh();
    } catch (failure) {
      setPassword("");
      setConfirmPassword("");
      if (!emailVerification) {
        captchaField.current?.reset();
      }
      setError(<ErrorMessage error={failure} />);
      setPending(false);
    }
  }

  return (
    <form onSubmit={submit} className="grid gap-4" noValidate>
      <div className="grid gap-2">
        <label htmlFor="tenant-name" className="text-sm font-medium">
          <Message id="auth.tenantName" /></label>
        <Input
          id="tenant-name"
          name="tenant-name"
          autoComplete="organization"
          maxLength={MAX_TENANT_NAME_LENGTH}
          required
          value={tenantName}
          onChange={(event) => setTenantName(event.target.value)}
          disabled={pending}
        />
      </div>
      <div className="grid gap-2">
        <label htmlFor="email" className="text-sm font-medium">
          <Message id="tenant.email" /></label>
        <Input
          id="email"
          name="email"
          type="email"
          autoComplete="username"
          required
          value={email}
          onChange={(event) => setEmail(event.target.value)}
          disabled={pending}
        />
      </div>
      {emailVerification ? (
        <div className="grid gap-2">
          {captchaEnabled ? <CaptchaField ref={captchaField} onChange={setCaptcha} /> : null}
          <label htmlFor="verification-code" className="text-sm font-medium">
            <Message id="auth.verificationCode" /></label>
          <div className="flex gap-2">
            <Input
              id="verification-code"
              name="verification-code"
              inputMode="numeric"
              autoComplete="one-time-code"
              pattern="[0-9]*"
              maxLength={VERIFICATION_CODE_LENGTH}
              aria-describedby={codeSentTo ? "code-hint" : undefined}
              value={verificationCode}
              onChange={(event) => setVerificationCode(event.target.value.replace(/[^0-9]/g, ""))}
              disabled={pending}
              className="min-w-0 flex-1"
            />
            <Button
              type="button"
              variant="outline"
              onClick={sendCode}
              disabled={pending || sendingCode || cooldown > 0 || awaitingCaptcha || email.trim() === ""}
              className="shrink-0"
            >
              {cooldown > 0 ? (
                <Message id="auth.resendCodeIn" values={{ seconds: cooldown }} />
              ) : (
                <Message id="auth.sendCode" />
              )}
            </Button>
          </div>
          {codeSentTo ? (
            <p id="code-hint" className="text-xs text-muted-foreground" aria-live="polite">
              <Message id="auth.codeSentTo" values={{ email: codeSentTo }} /></p>
          ) : null}
        </div>
      ) : null}
      <div className="grid gap-2">
        <label htmlFor="password" className="text-sm font-medium">
          <Message id="auth.password" /></label>
        <Input
          id="password"
          name="password"
          type="password"
          autoComplete="new-password"
          aria-describedby="password-hint"
          value={password}
          onChange={(event) => setPassword(event.target.value)}
          disabled={pending}
        />
        <p id="password-hint" className="text-xs text-muted-foreground"><Message id="auth.atLeastCharacters" values={{ MIN_SIGNUP_PASSWORD_LENGTH: MIN_SIGNUP_PASSWORD_LENGTH }} /></p>
      </div>
      <div className="grid gap-2">
        <label htmlFor="confirm-password" className="text-sm font-medium">
          <Message id="auth.confirmPassword" /></label>
        <Input
          id="confirm-password"
          name="confirm-password"
          type="password"
          autoComplete="new-password"
          value={confirmPassword}
          onChange={(event) => setConfirmPassword(event.target.value)}
          disabled={pending}
        />
      </div>
      {captchaEnabled && !emailVerification ? <CaptchaField ref={captchaField} onChange={setCaptcha} /> : null}
      <FormError message={error} />
      <SubmitButton pending={pending} disabled={pending || submitAwaitsCaptcha} size="lg">
        <Message id="auth.register" /></SubmitButton>
    </form>
  );
}
