import Link from "next/link";
import { ArrowRightIcon, BrainCircuitIcon, CodeXmlIcon, EyeOffIcon, LockIcon, ShieldCheckIcon } from "lucide-react";

import { buttonVariants } from "@/components/ui/button";
import type { Translator } from "@/lib/i18n/translate";
import { cn } from "@/lib/utils";

/**
 * TrustSummary is the data-security summary shown on the landing page and
 * under the console's model prices: four commitments and a link to the full
 * /trust page. It takes the translator so server and client pages share it,
 * and imports nothing server-only (site-footer reads server config).
 *
 * TrustSummary 是首页与控制台模型价格下方共用的数据安全摘要：四项承诺加一个通往完整
 * /trust 页面的链接。它接收翻译函数，因此服务端与客户端页面都能使用；它不引入任何仅限
 * 服务端的模块（site-footer 会读取服务端配置）。
 */
export function TrustSummary({ t, className }: { t: Translator; className?: string }) {
  const assurances = [
    { icon: EyeOffIcon, title: t("site.trustNoContentTitle"), body: t("site.trustNoContentBody") },
    { icon: BrainCircuitIcon, title: t("site.trustNoTrainingTitle"), body: t("site.trustNoTrainingBody") },
    { icon: LockIcon, title: t("site.trustHashedTitle"), body: t("site.trustHashedBody") },
    { icon: CodeXmlIcon, title: t("site.trustOpenTitle"), body: t("site.trustOpenBody") },
  ];
  return (
    <section aria-labelledby="trust-heading" className={cn("grid gap-6 rounded-xl border bg-muted/30 p-5 sm:p-8", className)}>
      <div className="flex flex-col gap-4 sm:flex-row sm:items-end sm:justify-between">
        <div className="max-w-2xl space-y-1">
          <h2 id="trust-heading" className="flex items-center gap-2 text-lg font-medium">
            <ShieldCheckIcon aria-hidden="true" className="size-5 shrink-0" />
            {t("site.trustHeading")}
          </h2>
          <p className="text-sm text-muted-foreground">{t("site.trustSubtitle")}</p>
        </div>
        <Link href="/trust" className={cn(buttonVariants({ variant: "outline" }), "self-start sm:self-auto")}>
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
  );
}
