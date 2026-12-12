import Link from "next/link";

import { loadMessages } from "@/lib/i18n/messages";
import { createTranslator } from "@/lib/i18n/translate";
import { legalEntity } from "@/lib/server/legal";
import { readLocale } from "@/lib/server/locale";
import { SITE_CONTAINER, SITE_CONTAINER_FULL } from "@/components/site/site-header";
import { cn } from "@/lib/utils";

/** LEGAL_PATHS are the public pages every footer points to.
 *
 * LEGAL_PATHS 是每个页脚都指向的公开页面。 */
export const LEGAL_PATHS = { terms: "/terms", privacy: "/privacy", refund: "/refund", pricing: "/pricing", trust: "/trust" } as const;

/** FOLKBENCH_BADGE is the third-party listing badge shown next to the legal links.
 *
 * FOLKBENCH_BADGE 是显示在法律链接旁的第三方收录徽章。 */
const FOLKBENCH_BADGE = {
  href: "https://folkbench.com/services/merchant-b03836a6-3ec?utm_source=badge&utm_medium=merchant&utm_campaign=merchant-b03836a6-3ec",
  src: "https://folkbench.com/badge/merchant-b03836a6-3ec.svg",
} as const;

/** GITHUB_REPO is the project's open-source repository.
 *
 * GITHUB_REPO 是项目的开源仓库地址。 */
export const GITHUB_REPO = "https://github.com/dongmu101/AIServeWeave";

/** GitHubMark is the GitHub logo; lucide-react 1.x no longer ships brand icons.
 *
 * GitHubMark 是 GitHub 标志；lucide-react 1.x 已不再提供品牌图标。 */
function GitHubMark({ className }: { className?: string }) {
  return (
    <svg viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" className={className}>
      <path d="M12 .5C5.65.5.5 5.65.5 12c0 5.08 3.29 9.39 7.86 10.91.58.11.79-.25.79-.56v-1.96c-3.2.7-3.87-1.54-3.87-1.54-.52-1.33-1.28-1.69-1.28-1.69-1.04-.71.08-.7.08-.7 1.16.08 1.76 1.19 1.76 1.19 1.03 1.76 2.7 1.25 3.36.96.1-.75.4-1.25.73-1.54-2.55-.29-5.24-1.28-5.24-5.69 0-1.26.45-2.28 1.19-3.09-.12-.29-.52-1.46.11-3.05 0 0 .97-.31 3.17 1.18a11 11 0 0 1 5.77 0c2.2-1.49 3.17-1.18 3.17-1.18.63 1.59.23 2.76.11 3.05.74.81 1.19 1.83 1.19 3.09 0 4.42-2.69 5.39-5.25 5.68.41.36.78 1.06.78 2.14v3.17c0 .31.21.68.8.56A11.5 11.5 0 0 0 23.5 12C23.5 5.65 18.35.5 12 .5Z" />
    </svg>
  );
}

/**
 * SiteFooter is the footer of every public page: links to pricing and the
 * legal documents, the operator's name and how to reach them. Payment
 * reviewers look for exactly these on every page a buyer can land on.
 *
 * SiteFooter 是每个公开页面的页脚：价格与法律文件的链接、营运方名称与联系方式。
 * 支付审核人员会在买家可能到达的每个页面上找这些内容。
 */
export async function SiteFooter({ className, fullWidth = false }: { className?: string; fullWidth?: boolean }) {
  const locale = await readLocale();
  const t = createTranslator(locale, await loadMessages(locale));
  const entity = legalEntity();
  // min-h-6 keeps each link a 24px-tall target; they are not inline in a sentence.
  // min-h-6 让每个链接至少 24px 高，便于点按；它们不是句中的行内链接。
  const link = "inline-flex min-h-6 items-center underline-offset-4 hover:text-foreground hover:underline";

  return (
    <footer className={cn("border-t py-6 text-xs text-muted-foreground", className)}>
      <div className={cn(fullWidth ? SITE_CONTAINER_FULL : SITE_CONTAINER, "flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between")}>
        <nav aria-label={t("site.legalNav")} className="flex flex-wrap gap-x-4 gap-y-1">
          <Link href={LEGAL_PATHS.pricing} className={link}>{t("site.pricing")}</Link>
          <Link href={LEGAL_PATHS.terms} className={link}>{t("site.terms")}</Link>
          <Link href={LEGAL_PATHS.privacy} className={link}>{t("site.privacy")}</Link>
          <Link href={LEGAL_PATHS.refund} className={link}>{t("site.refund")}</Link>
          <Link href={LEGAL_PATHS.trust} className={link}>{t("site.trust")}</Link>
          <a
            href={FOLKBENCH_BADGE.href}
            target="_blank"
            rel="noopener"
            className="inline-flex items-center"
          >
            {/* eslint-disable-next-line @next/next/no-img-element -- third-party SVG badge served by Folkbench, not a Next-optimized asset */}
            <img src={FOLKBENCH_BADGE.src} alt="Folkbench 中转站检测" height={28} className="h-7 w-auto" />
          </a>
          <a href={GITHUB_REPO} target="_blank" rel="noopener" className={cn(link, "gap-1.5")}>
            <GitHubMark className="size-4" />
            GitHub
          </a>
        </nav>
        <div className="space-y-1 sm:max-w-md sm:text-right">
          <p>{t("site.copyright", { year: new Date().getUTCFullYear(), company: entity.company })}</p>
          <p className="wrap-anywhere">
            {entity.email ? (
              <a href={`mailto:${entity.email}`} className={link}>{t("site.contact", { email: entity.email })}</a>
            ) : (
              t("site.contact", { email: entity.emailText })
            )}
          </p>
        </div>
      </div>
    </footer>
  );
}
