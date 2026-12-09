import type { Metadata } from "next";
import Link from "next/link";
import {
  ArrowRightIcon,
  BanIcon,
  BrainCircuitIcon,
  CodeXmlIcon,
  CpuIcon,
  ExternalLinkIcon,
  EyeOffIcon,
  FolderXIcon,
  GaugeIcon,
  KeyRoundIcon,
  LockIcon,
  RouteIcon,
  ShieldCheckIcon,
  type LucideIcon,
} from "lucide-react";

import { Block } from "@/components/site/legal-page";
import { GITHUB_REPO, LEGAL_PATHS, SiteFooter } from "@/components/site/site-footer";
import { SITE_CONTAINER, SiteHeader } from "@/components/site/site-header";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { loadMessages } from "@/lib/i18n/messages";
import { createTranslator } from "@/lib/i18n/translate";
import { legalEntity } from "@/lib/server/legal";
import { readLocale } from "@/lib/server/locale";
import { trustDocument } from "@/lib/trust/documents";
import { TRUST_UPDATED, type TrustFlowId, type TrustGlanceId, type TrustSection } from "@/lib/trust/types";
import { cn } from "@/lib/utils";

const FLOW_ICONS: Record<TrustFlowId, LucideIcon> = {
  auth: KeyRoundIcon,
  route: RouteIcon,
  model: CpuIcon,
  meter: GaugeIcon,
};

const GLANCE_ICONS: Record<TrustGlanceId, LucideIcon> = {
  "no-content": EyeOffIcon,
  "no-training": BrainCircuitIcon,
  "no-tracking": BanIcon,
  "hashed-secrets": LockIcon,
  "no-session-files": FolderXIcon,
  "open-source": CodeXmlIcon,
};

/** The data-security page is public and, like the legal pages, may be indexed.
 *
 * 「数据安全」页面是公开的，与法律页面一样允许被索引。 */
export async function generateMetadata(): Promise<Metadata> {
  const entity = legalEntity();
  const { document } = trustDocument(await readLocale(), entity);
  return { title: `${document.title} · ${entity.serviceName}`, description: document.summary, robots: { index: true, follow: true } };
}

/** Section renders one detail section, with the link that belongs under it.
 *
 * Section 渲染一个详细章节，以及该章节下方的链接。 */
function Section({ section, githubLabel, privacyLabel }: { section: TrustSection; githubLabel: string; privacyLabel: string }) {
  const link = "inline-flex items-center gap-1.5 font-medium underline underline-offset-4";
  return (
    <section id={section.id} aria-labelledby={`${section.id}-heading`} className="scroll-mt-6 space-y-3">
      <h2 id={`${section.id}-heading`} className="text-lg font-semibold">{section.heading}</h2>
      {section.blocks.map((block, i) => <Block key={i} block={block} />)}
      {section.table ? (
        <div className="overflow-hidden rounded-lg border">
          <table className="w-full text-left text-sm">
            <thead className="bg-muted/50">
              <tr>
                {section.table.columns.map(column => <th key={column} scope="col" className="px-3 py-2 font-medium">{column}</th>)}
              </tr>
            </thead>
            <tbody>
              {section.table.rows.map(([kind, period]) => (
                <tr key={kind} className="border-t">
                  <th scope="row" className="px-3 py-2 font-normal">{kind}</th>
                  <td className="px-3 py-2 text-muted-foreground">{period}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : null}
      {(section.after ?? []).map((block, i) => <Block key={i} block={block} />)}
      {section.id === "open-source" ? (
        <p><a href={GITHUB_REPO} target="_blank" rel="noopener" className={link}>{githubLabel}<ExternalLinkIcon aria-hidden="true" className="size-3.5" /></a></p>
      ) : null}
      {section.id === "contact" ? (
        <p><Link href={LEGAL_PATHS.privacy} className={link}>{privacyLabel}<ArrowRightIcon aria-hidden="true" className="size-3.5" /></Link></p>
      ) : null}
    </section>
  );
}

/**
 * TrustPage explains, in plain language, what happens to a visitor's data:
 * the path a request takes, what is and is not stored, for how long, and how
 * it is protected. It is written in English, Simplified and Traditional
 * Chinese; other display languages get the English text with a notice. The
 * Privacy Policy stays the binding text; this page links to it.
 *
 * TrustPage 以通俗语言说明访客的数据会经历什么：请求的路径、哪些会保存、哪些不会、
 * 保存多久以及如何保护。正文有英文、简体与繁体中文；其他界面语言显示英文正文并附提示。
 * 具有约束力的仍是隐私政策，本页链接到它。
 */
export default async function TrustPage() {
  const locale = await readLocale();
  const t = createTranslator(locale, await loadMessages(locale));
  const { document, contentLocale, fallback } = trustDocument(locale, legalEntity());

  return (
    <>
      <SiteHeader />
      <main lang={contentLocale} className={cn(SITE_CONTAINER, "flex flex-1 flex-col gap-12 py-10 sm:py-16")}>
        {fallback ? (
          <p lang={locale} className="rounded-lg border bg-muted/40 px-4 py-3 text-sm text-muted-foreground">{t("site.englishOnly")}</p>
        ) : null}

        <header className="max-w-3xl space-y-4">
          <p className="inline-flex items-center gap-2 text-sm font-medium text-muted-foreground">
            <ShieldCheckIcon aria-hidden="true" className="size-4" />
            {document.title}
          </p>
          <h1 className="font-heading text-3xl font-semibold tracking-tight sm:text-4xl">{document.headline}</h1>
          <p className="text-base leading-7 text-muted-foreground">{document.summary}</p>
          <p lang={locale} className="text-xs text-muted-foreground">{t("site.lastUpdated", { date: TRUST_UPDATED })}</p>
        </header>

        <section aria-labelledby="flow-heading" className="space-y-4">
          <h2 id="flow-heading" className="text-lg font-semibold">{document.flow.heading}</h2>
          <ol className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
            {document.flow.steps.map((step, i) => {
              const Icon = FLOW_ICONS[step.id];
              return (
                <li key={step.id} className="flex gap-3 rounded-xl border p-4">
                  <span className="flex size-8 shrink-0 items-center justify-center rounded-full bg-muted text-sm font-semibold">{i + 1}</span>
                  <div className="space-y-1">
                    <p className="flex items-center gap-1.5 font-medium"><Icon aria-hidden="true" className="size-4 text-muted-foreground" />{step.title}</p>
                    <p className="text-sm text-muted-foreground">{step.body}</p>
                  </div>
                </li>
              );
            })}
          </ol>
          <p className="rounded-lg bg-muted/50 px-4 py-3 text-sm">{document.flow.note}</p>
        </section>

        <section aria-labelledby="glance-heading" className="space-y-4">
          <h2 id="glance-heading" className="text-lg font-semibold">{document.glance.heading}</h2>
          <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
            {document.glance.items.map(item => {
              const Icon = GLANCE_ICONS[item.id];
              return (
                <Card key={item.id}>
                  <CardHeader>
                    <CardTitle className="flex items-center gap-2"><Icon aria-hidden="true" className="size-4 shrink-0" />{item.title}</CardTitle>
                  </CardHeader>
                  <CardContent className="text-sm text-muted-foreground">{item.body}</CardContent>
                </Card>
              );
            })}
          </div>
        </section>

        <div className="max-w-3xl space-y-10 text-sm leading-7">
          {document.sections.map(section => (
            <Section key={section.id} section={section} githubLabel={document.githubLabel} privacyLabel={document.privacyLabel} />
          ))}
        </div>
      </main>
      <SiteFooter />
    </>
  );
}
