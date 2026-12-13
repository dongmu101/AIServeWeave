"use client";

import * as React from "react";
import { toast } from "sonner";

import { ConfirmDialog } from "@/components/console/confirm-dialog";
import { ErrorState, FormError, LoadingState } from "@/components/console/states";
import { SubmitButton } from "@/components/console/submit-button";
import { useConsoleRequest } from "@/components/console/use-console-request";
import { useResource } from "@/components/console/use-resource";
import { ErrorMessage } from "@/components/i18n/error-message";
import { Message } from "@/components/i18n/message";
import { useI18n } from "@/components/i18n/provider";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  EMAIL_PROBLEM_MESSAGE,
  SMTP_DEFAULT_PORTS,
  SMTP_SECURITIES,
  checkEmailDraft,
  deleteEmailSettingsRequest,
  draftFromSettings,
  emailSaveErrorMessage,
  emailSettingsRequest,
  emailTestErrorMessage,
  isEmailAddress,
  needsSecret,
  putEmailSettingsRequest,
  secretKept,
  testEmailRequest,
  type EmailDraft,
  type EmailProvider,
  type EmailSettings,
  type SmtpSecurity,
} from "@/lib/console/email-settings";
import { ApiError } from "@/lib/console/errors";
import { formatDateTime } from "@/lib/console/format";
import type { MessageKey } from "@/lib/i18n/messages";
import { MessageError } from "@/lib/i18n/problem";

const SELECT_CLASS = "h-9 w-full min-w-0 rounded-md border border-input bg-background px-3 text-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-50";

const SECURITY_LABEL: Record<SmtpSecurity, MessageKey> = {
  starttls: "operator.emailSecurityStarttls",
  tls: "operator.emailSecurityTls",
  none: "operator.emailSecurityNone",
};

/** withFixedCopy swaps a failure for its fixed copy when there is one. / withFixedCopy 在有固定文案时把失败换成它。 */
function withFixedCopy(failure: unknown, key: MessageKey | null): unknown {
  return key ? new MessageError(key) : failure;
}

/**
 * EmailView is the platform's email delivery: Brevo's API or an SMTP server,
 * the sender, and whether sign-up asks for a mailed code. The secret (Brevo
 * API key or SMTP password) is write-only; a test message goes out with the
 * saved settings.
 *
 * EmailView 是平台的邮件发送设置：Brevo API 或 SMTP 服务器、发件人，以及注册是否要求邮件
 * 验证码。密钥（Brevo API Key 或 SMTP 密码）只写不读；测试邮件使用已保存的设置发送。
 */
export function EmailView() {
  const email = useResource(emailSettingsRequest());
  let body: React.ReactNode;
  if (email.errorKind === "not_found" || (email.data && !email.data.available)) {
    // A control plane built without platform email. / 未开启平台邮件的控制面。
    body = <p className="text-sm text-muted-foreground"><Message id="operator.emailUnavailable" /></p>;
  } else if (email.error) {
    body = <ErrorState message={email.error} onRetry={email.reload} />;
  } else if (!email.data) {
    body = <LoadingState rows={4} />;
  } else {
    const saved = email.data.settings;
    body = <>
      {/* Keyed by the saved version so a save or delete re-seeds the form with an empty secret.
          以已保存的版本为 key，保存或删除之后表单以空密钥重新初始化。 */}
      <EmailForm key={saved?.updatedAt ?? "none"} saved={saved} onChanged={email.reload} />
      {saved ? <TestEmail /> : null}
    </>;
  }
  return <div className="grid grid-cols-1 gap-6">
    <div>
      <h1 className="font-heading text-xl font-semibold tracking-tight"><Message id="operator.emailNav" /></h1>
      <p className="mt-2 text-sm text-muted-foreground"><Message id="operator.emailIntro" /></p>
    </div>
    <section className="grid gap-3 rounded-xl border bg-card p-4">{body}</section>
  </div>;
}

function EmailForm({ saved, onChanged }: { saved: EmailSettings | null; onChanged: () => void }) {
  const { t, locale } = useI18n();
  const run = useConsoleRequest();
  const [draft, setDraft] = React.useState<EmailDraft>(() => draftFromSettings(saved));
  const [pending, setPending] = React.useState(false);
  const inFlight = React.useRef(false);
  const [error, setError] = React.useState<React.ReactNode>(null);
  const [confirmDelete, setConfirmDelete] = React.useState(false);
  const set = (patch: Partial<EmailDraft>) => setDraft((current) => ({ ...current, ...patch }));
  const smtp = draft.provider === "smtp";
  const usesSecret = needsSecret(draft);
  const keeps = secretKept(draft, saved);
  const mustRetype = usesSecret && saved !== null && saved.hasSecret && !keeps;

  function setSecurity(security: SmtpSecurity) {
    // Follow the usual port unless the operator typed another one.
    // 跟随常用端口，除非运维填了别的端口。
    setDraft((current) => ({
      ...current,
      smtpSecurity: security,
      smtpPort: current.smtpPort.trim() === String(SMTP_DEFAULT_PORTS[current.smtpSecurity]) ? String(SMTP_DEFAULT_PORTS[security]) : current.smtpPort,
    }));
  }

  async function submit(event: React.FormEvent) {
    event.preventDefault();
    if (inFlight.current) return;
    const problem = checkEmailDraft(draft, saved);
    if (problem) { setError(<Message id={EMAIL_PROBLEM_MESSAGE[problem]} />); return; }
    setError(null);
    inFlight.current = true;
    setPending(true);
    try {
      await run(putEmailSettingsRequest(draft));
      toast.success(<Message id="operator.emailSavedToast" />);
      onChanged();
    } catch (failure) {
      setError(<ErrorMessage error={withFixedCopy(failure, emailSaveErrorMessage(failure))} />);
    } finally {
      // The secret never outlives an attempt. / 密钥不会在一次尝试之后保留。
      setDraft((current) => ({ ...current, secret: "" }));
      inFlight.current = false;
      setPending(false);
    }
  }

  async function remove() {
    try {
      await run(deleteEmailSettingsRequest());
    } catch (failure) {
      // Already gone: the page just needs to catch up. / 已经不存在了：页面只需跟上现状。
      if (!(failure instanceof ApiError && failure.status === 404)) throw failure;
    }
    toast.success(<Message id="operator.emailDeletedToast" />);
    onChanged();
  }

  const secretPlaceholder = keeps && saved
    ? saved.secretLast4 ? t("operator.emailSecretSavedLast4", { last4: saved.secretLast4 }) : t("operator.emailSecretSaved")
    : "";

  return <>
    <form onSubmit={submit} className="grid gap-3 text-sm" autoComplete="off" noValidate>
      <div className="flex flex-wrap items-center gap-2">
        {saved
          ? <>
            <Badge variant="secondary">{saved.provider === "smtp" ? "SMTP" : "Brevo"}</Badge>
            <Badge variant={saved.enabled ? "default" : "outline"}><Message id={saved.enabled ? "operator.emailEnabledBadge" : "operator.emailDisabledBadge"} /></Badge>
            <span className="text-muted-foreground"><Message id="operator.emailUpdated" values={{ time: formatDateTime(saved.updatedAt, undefined, locale), user: saved.updatedBy }} /></span>
          </>
          : <Badge variant="outline"><Message id="operator.emailNotConfigured" /></Badge>}
      </div>

      <label className="flex items-start gap-2">
        <input type="checkbox" className="mt-0.5" checked={draft.enabled} disabled={pending} onChange={(e) => set({ enabled: e.target.checked })} />
        <span className="grid gap-0.5"><Message id="operator.emailEnabled" /><span className="text-muted-foreground"><Message id="operator.emailEnabledHint" /></span></span>
      </label>

      <label className="grid gap-1" htmlFor="email-provider"><Message id="operator.emailProvider" />
        <select id="email-provider" className={SELECT_CLASS} value={draft.provider} disabled={pending} onChange={(e) => set({ provider: e.target.value as EmailProvider })}>
          <option value="brevo">Brevo</option>
          <option value="smtp">SMTP</option>
        </select>
      </label>

      <div className="grid gap-3 sm:grid-cols-2">
        <label className="grid gap-1" htmlFor="email-sender"><Message id="operator.emailSenderEmail" />
          <Input id="email-sender" type="email" value={draft.senderEmail} spellCheck={false} disabled={pending} placeholder="no-reply@example.com" onChange={(e) => set({ senderEmail: e.target.value })} />
        </label>
        <label className="grid gap-1" htmlFor="email-sender-name"><Message id="operator.emailSenderName" />
          <Input id="email-sender-name" value={draft.senderName} disabled={pending} onChange={(e) => set({ senderName: e.target.value })} />
        </label>
      </div>
      <p className="-mt-1 text-muted-foreground"><Message id={smtp ? "operator.emailSenderHintSmtp" : "operator.emailSenderHintBrevo"} /></p>

      {smtp ? <>
        <div className="grid gap-3 sm:grid-cols-[1fr_8rem]">
          <label className="grid gap-1" htmlFor="email-smtp-host"><Message id="operator.emailSmtpHost" />
            <Input id="email-smtp-host" value={draft.smtpHost} spellCheck={false} disabled={pending} placeholder="smtp.example.com" onChange={(e) => set({ smtpHost: e.target.value })} />
          </label>
          <label className="grid gap-1" htmlFor="email-smtp-port"><Message id="operator.emailSmtpPort" />
            <Input id="email-smtp-port" inputMode="numeric" value={draft.smtpPort} disabled={pending} onChange={(e) => set({ smtpPort: e.target.value })} />
          </label>
        </div>
        <label className="grid gap-1" htmlFor="email-smtp-security"><Message id="operator.emailSmtpSecurity" />
          <select id="email-smtp-security" className={SELECT_CLASS} value={draft.smtpSecurity} disabled={pending} onChange={(e) => setSecurity(e.target.value as SmtpSecurity)}>
            {SMTP_SECURITIES.map((security) => <option key={security} value={security}>{t(SECURITY_LABEL[security])}</option>)}
          </select>
        </label>
        <label className="grid gap-1" htmlFor="email-smtp-username"><Message id="operator.emailSmtpUsername" />
          <Input id="email-smtp-username" value={draft.smtpUsername} spellCheck={false} autoComplete="off" disabled={pending} onChange={(e) => set({ smtpUsername: e.target.value })} />
          <span className="text-muted-foreground"><Message id="operator.emailSmtpUsernameHint" /></span>
        </label>
      </> : null}

      {usesSecret ? (
        <label className="grid gap-1" htmlFor="email-secret"><Message id={smtp ? "operator.emailSmtpPassword" : "operator.emailBrevoKey"} />
          <Input id="email-secret" type="password" value={draft.secret} autoComplete="new-password" spellCheck={false} disabled={pending}
            placeholder={secretPlaceholder} onChange={(e) => set({ secret: e.target.value })} />
          <span className={mustRetype ? "text-destructive" : "text-muted-foreground"}><Message id={mustRetype ? "operator.emailSecretRetype" : "operator.emailSecretHint"} /></span>
        </label>
      ) : null}

      <FormError message={error} />

      <div className="flex flex-wrap items-center gap-2">
        <SubmitButton pending={pending}><Message id={pending ? "operator.emailSaving" : "operator.emailSave"} /></SubmitButton>
        {saved ? <Button type="button" variant="outline" disabled={pending} onClick={() => setConfirmDelete(true)}><Message id="operator.emailDelete" /></Button> : null}
      </div>
    </form>

    <ConfirmDialog
      open={confirmDelete}
      onOpenChange={setConfirmDelete}
      title={<Message id="operator.emailDeleteTitle" />}
      description={<Message id="operator.emailDeleteBody" />}
      confirmLabel={<Message id="operator.emailDelete" />}
      destructive
      onConfirm={remove}
    />
  </>;
}

/**
 * TestEmail sends one message with the saved settings, enabled or not. It is
 * sent once and never retried: a retry could mail the address twice.
 *
 * TestEmail 用已保存的设置（无论是否启用）发送一封邮件。只发送一次、从不重试：重试可能让该
 * 地址收到两封。
 */
function TestEmail() {
  const run = useConsoleRequest();
  const [to, setTo] = React.useState("");
  const [pending, setPending] = React.useState(false);
  const inFlight = React.useRef(false);
  const [error, setError] = React.useState<React.ReactNode>(null);

  async function submit(event: React.FormEvent) {
    event.preventDefault();
    if (inFlight.current) return;
    if (!isEmailAddress(to)) { setError(<Message id="operator.emailTestBadAddress" />); return; }
    setError(null);
    inFlight.current = true;
    setPending(true);
    try {
      await run(testEmailRequest(to));
      toast.success(<Message id="operator.emailTestSentToast" values={{ to: to.trim() }} />);
    } catch (failure) {
      setError(<ErrorMessage error={withFixedCopy(failure, emailTestErrorMessage(failure))} />);
    } finally {
      inFlight.current = false;
      setPending(false);
    }
  }

  return <form onSubmit={submit} className="mt-2 grid gap-3 border-t pt-4 text-sm" noValidate>
    <div>
      <h2 className="font-heading text-base font-semibold"><Message id="operator.emailTestTitle" /></h2>
      <p className="mt-1 text-muted-foreground"><Message id="operator.emailTestHint" /></p>
    </div>
    <label className="grid gap-1" htmlFor="email-test-to"><Message id="operator.emailTestTo" />
      <Input id="email-test-to" type="email" value={to} spellCheck={false} disabled={pending} placeholder="you@example.com" onChange={(e) => setTo(e.target.value)} />
    </label>
    <FormError message={error} />
    <div><SubmitButton pending={pending}><Message id={pending ? "operator.emailTestSending" : "operator.emailTestSend"} /></SubmitButton></div>
  </form>;
}
