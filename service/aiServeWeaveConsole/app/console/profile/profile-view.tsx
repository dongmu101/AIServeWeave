"use client";

import { useI18n } from "@/components/i18n/provider";
import { Message } from "@/components/i18n/message";
import { LocalDateTime } from "@/components/i18n/local-date-time";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { roleLabels, type Role } from "@/lib/console/contract";
import type { SessionUser } from "@/lib/console/session-payload";

/** ProfileView renders the signed-in identity and session expiry in the current display language.
 * ProfileView 使用当前显示语言渲染已登录身份与会话到期时间。 */
export function ProfileView({ user, expiresAt }: { user: SessionUser; expiresAt: string }) {
  const { locale, t } = useI18n();

  const facts: { label: string; value: React.ReactNode }[] = [
    { label: t("tenant.signInEmail"), value: user.email },
    { label: t("tenant.name_be4c26"), value: user.name || t("tenant.notProvided") },
    { label: t("tenant.role"), value: roleLabels(locale)[user.role as Role] ?? user.role },
    { label: t("tenant.tenantId"), value: user.tenantId },
    { label: t("tenant.userId"), value: user.id },
    {
      label: t("tenant.sessionExpires"),
      value: <LocalDateTime value={expiresAt} />,
    },
  ];

  return (
    <div className="grid gap-6">
      <div>
        <h1 className="font-heading text-xl font-semibold tracking-tight"><Message id="tenant.profile" /></h1>
        <p className="text-sm text-muted-foreground"><Message id="tenant.profileDescription" /></p>
      </div>

      <Card>
        <CardHeader>
          <CardTitle><Message id="tenant.currentSession" /></CardTitle>
        </CardHeader>
        <CardContent>
          <dl className="grid gap-x-6 gap-y-3 sm:grid-cols-2">
            {facts.map((fact) => (
              <div key={fact.label} className="grid gap-1">
                <dt className="text-xs text-muted-foreground">{fact.label}</dt>
                <dd className="font-mono text-sm break-all">{fact.value}</dd>
              </div>
            ))}
          </dl>
        </CardContent>
      </Card>
    </div>
  );
}
