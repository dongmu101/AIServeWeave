import type { Metadata } from "next";
import Link from "next/link";
import { redirect } from "next/navigation";
import { ArrowRightIcon, BrainCircuitIcon, CodeXmlIcon, EyeOffIcon, LockIcon, ShieldCheckIcon } from "lucide-react";

import { ModelPriceTable } from "@/components/site/model-price-table";
import { LEGAL_PATHS, SiteFooter } from "@/components/site/site-footer";
import { SITE_CONTAINER, SiteHeader } from "@/components/site/site-header";
import { buttonVariants } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { DEFAULT_LANDING, loginPath } from "@/lib/console/internal-path";
import { loadMessages } from "@/lib/i18n/messages";
import { createTranslator } from "@/lib/i18n/translate";
import { loadCatalog } from "@/lib/server/catalog";
import { serverConfig } from "@/lib/server/config";
import { legalEntity } from "@/lib/server/legal";
import { readLocale } from "@/lib/server/locale";
import { readSession } from "@/lib/server/session";
import { cn } from "@/lib/utils";

export async function generateMetadata(): Promise<Metadata> {
  const locale = await readLocale();
  const t = createTranslator(locale, await loadMessages(locale));
  // The root layout marks every page noindex; the landing page is meant to be found.
  // 根布局把所有页面标为 noindex；首页是希望被找到的。
  return {
    title: `${legalEntity().serviceName} · ${t("site.title")}`,
    description: t("site.heroSubtitle"),
    robots: { index: true, follow: true },
  };
}

/**
 * The public landing page. A signed-in member still goes straight to the
 * overview, as before; everyone else — including payment reviewers — sees what
 * is sold, where the prices are and where the terms are, without signing in.
 *
 * 公开首页。已登录成员照旧直接进入概览页；其他人（包括支付审核人员）无需登录，就能看到
 * 销售的产品、价格在哪里以及条款在哪里。
 */
export default async function Home() {
  const session = await readSession();
  if (session) redirect(DEFAULT_LANDING);

  const locale = await readLocale();
  const [messages, catalog] = await Promise.all([loadMessages(locale), loadCatalog()]);
  const t = createTranslator(locale, messages);
  const startHref = serverConfig().signupEnabled ? "/signup" : loginPath(DEFAULT_LANDING);
  const offers = [
    { title: t("site.offerApiTitle"), body: t("site.offerApiBody") },
    { title: t("site.offerCreditsTitle"), body: t("site.offerCreditsBody") },
    { title: t("site.offerPlansTitle"), body: t("site.offerPlansBody") },
  ];
  const assurances = [
    { icon: EyeOffIcon, title: t("site.trustNoContentTitle"), body: t("site.trustNoContentBody") },
    { icon: BrainCircuitIcon, title: t("site.trustNoTrainingTitle"), body: t("site.trustNoTrainingBody") },
    { icon: LockIcon, title: t("site.trustHashedTitle"), body: t("site.trustHashedBody") },
    { icon: CodeXmlIcon, title: t("site.trustOpenTitle"), body: t("site.trustOpenBody") },
  ];

  return (
    <>
      <SiteHeader />
      <main className={cn(SITE_CONTAINER, "flex flex-1 flex-col gap-12 py-12 sm:py-20")}>
        <section className="max-w-3xl">
          <div className="flex flex-wrap gap-3">
            <Link href="/pricing" className={cn(buttonVariants({ size: "lg" }))}>{t("site.viewPricing")}</Link>
            <Link href={startHref} className={cn(buttonVariants({ variant: "outline", size: "lg" }))}>{t("site.getStarted")}</Link>
            <Link href="#models" className={cn(buttonVariants({ variant: "ghost", size: "lg" }))}>{t("pricing.prices")}</Link>
          </div>
        </section>

        <section className="grid gap-4">
          <div className="grid gap-4 sm:grid-cols-3">
            {offers.map(offer => (
              <Card key={offer.title}>
                <CardHeader><CardTitle>{offer.title}</CardTitle></CardHeader>
                <CardContent className="text-sm text-muted-foreground">{offer.body}</CardContent>
              </Card>
            ))}
          </div>
        </section>

        <section aria-labelledby="trust-heading" className="grid gap-6 rounded-xl border bg-muted/30 p-5 sm:p-8">
          <div className="flex flex-col gap-4 sm:flex-row sm:items-end sm:justify-between">
            <div className="max-w-2xl space-y-1">
              <h2 id="trust-heading" className="flex items-center gap-2 text-lg font-medium">
                <ShieldCheckIcon aria-hidden="true" className="size-5 shrink-0" />
                {t("site.trustHeading")}
              </h2>
              <p className="text-sm text-muted-foreground">{t("site.trustSubtitle")}</p>
            </div>
            <Link href={LEGAL_PATHS.trust} className={cn(buttonVariants({ variant: "outline" }), "self-start sm:self-auto")}>
              {t("site.trustLearnMore")}
              <ArrowRightIcon aria-hidden="true" />
            </Link>
          </div>
          <ul className="grid gap-5 sm:grid-cols-2 lg:grid-cols-4">
            {assurances.map(item => (
              <li key={item.title} className="space-y-1">
                <p className="flex items-center gap-2 text-sm font-medium"><item.icon aria-hidden="true" className="size-4 shrink-0 text-muted-foreground" />{item.title}</p>
                <p className="text-sm text-muted-foreground">{item.body}</p>
              </li>
            ))}
          </ul>
        </section>

        <section id="models" className="grid scroll-mt-4 grid-cols-1 gap-3">
          <div className="space-y-1">
            <h2 className="text-lg font-medium">{t("pricing.prices")}</h2>
            <p className="text-sm text-muted-foreground">{t("pricing.pricesHint")}</p>
          </div>
          {typeof catalog === "string" ? (
            <p className="rounded-lg border p-6 text-sm text-muted-foreground">{t(catalog === "disabled" ? "pricing.unavailable" : "pricing.catalogLoadFailed")}</p>
          ) : (
            <ModelPriceTable prices={catalog.prices} locale={locale} t={t} />
          )}
        </section>
      </main>
      <SiteFooter />
    </>
  );
}
