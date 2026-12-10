"use client";

import Link from "next/link";
import { useResource } from "@/components/console/use-resource";
import { useI18n } from "@/components/i18n/provider";
import { Message } from "@/components/i18n/message";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { buttonVariants } from "@/components/ui/button";
import { formatCredits, formatCreditsUsd, parseBillingOverview, type BillingOverview } from "@/lib/console/billing";
import type { SessionUser } from "@/lib/console/session-payload";
import { canCreateApiKey } from "@/lib/console/permissions";
import { TenantPrices } from "@/components/console/tenant-prices";

/** OverviewView renders the balance, quick start links and model prices; session facts live on /console/profile.
 * OverviewView 渲染余额、快速开始与模型价格；会话信息位于 /console/profile。 */
export function OverviewView({ user }: { user: SessionUser }) {
  return (
    <div className="grid gap-6">
      <h1 className="font-heading text-xl font-semibold tracking-tight"><Message id="tenant.overview" /></h1>

      <BalanceCard />

      <Card>
        <CardHeader>
          <CardTitle><Message id="tenant.quickStart" /></CardTitle>
        </CardHeader>
        <CardContent className="flex flex-wrap gap-2">
          {canCreateApiKey(user.role) ? (
            <Link href="/console/keys" className={buttonVariants({ variant: "outline" })}><Message id="tenant.createApiKey" /></Link>
          ) : null}
          <Link href="/console/docs/clients" className={buttonVariants({ variant: "outline" })}><Message id="tenant.docsClientsTitle" /></Link>
          <Link href="/console/docs#quick-start" className={buttonVariants({ variant: "outline" })}><Message id="tenant.quickStartExample" /></Link>
          <Link href="/console/usage" className={buttonVariants({ variant: "outline" })}><Message id="tenant.usage" /></Link>
        </CardContent>
      </Card>

      <TenantPrices optional hideNote />
    </div>
  );
}

/** BalanceCard shows the tenant's remaining credits. It renders nothing while
 * loading, when billing is off (404) or when the read fails: the overview
 * should not be blocked by billing.
 *
 * BalanceCard 展示租户剩余美元。加载中、计费未开启（404）或读取失败时不渲染：
 * 概览页不应被计费阻塞。 */
function BalanceCard() {
  const { t, locale } = useI18n();
  const overview = useResource<BillingOverview>({ method: "GET", path: "/admin/v1/billing", parse: parseBillingOverview });
  const data = overview.data;
  if (!data) return null;
  const exempt = data.mode === "exempt";
  return (
    <Card>
      <CardContent className="grid gap-3">
        <div className="flex flex-wrap items-end justify-between gap-3">
          <dl className="grid min-w-0 gap-1">
            <dt className="text-xs text-muted-foreground"><Message id="tenant.billingBalance" /></dt>
            <dd className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
              <span className="font-heading text-2xl font-semibold break-all">
                {formatCreditsUsd(data.balanceMicro, locale, "amount")}
              </span>
              {/* Usage, not cash: the terms say credits have no cash value. A zero
                  or overdrawn balance covers nothing, so it says nothing.
                  说的是用量而不是现金：服务条款写明美元不具现金价值。余额为零或透支时抵不了用量，不显示。 */}
              {data.balanceMicro > 0 ? <span className="text-sm text-muted-foreground break-all">{t("tenant.billingBalanceUsage", { amount: formatCreditsUsd(data.balanceMicro, locale) })}</span> : null}
            </dd>
            <dd className="text-xs text-muted-foreground break-all">{t("tenant.billingBalanceSplit", { purchased: formatCredits(data.purchasedBalanceMicro, locale), gift: formatCredits(data.giftBalanceMicro, locale) })}</dd>
          </dl>
          <Link href="/console/billing" className={buttonVariants({ variant: "outline" })}><Message id="tenant.billing" /></Link>
        </div>
        {!exempt && data.blocked ? <p role="alert" className="rounded-md border border-destructive/30 bg-destructive/5 px-3 py-2 text-sm font-medium text-destructive"><Message id="tenant.billingBlocked" /></p> : null}
      </CardContent>
    </Card>
  );
}
