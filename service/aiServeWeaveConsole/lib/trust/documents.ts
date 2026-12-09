import type { Locale } from "../i18n/locale.ts";
import type { LegalEntity } from "../legal/entity.ts";
import { enUS } from "./content/en-US.ts";
import { zhCN } from "./content/zh-CN.ts";
import { zhTW } from "./content/zh-TW.ts";
import type { TrustDocument } from "./types.ts";

/**
 * CONTENT is every language the data-security page is written in, the same
 * three as the legal documents. Other display languages are shown the English
 * text with a notice, as the legal pages are.
 *
 * CONTENT 是「数据安全」页面实际撰写的语言，与法律文件相同的三种。其他界面语言与法律页面
 * 一样，显示英文正文并附提示。
 */
const CONTENT: Partial<Record<Locale, (entity: LegalEntity) => TrustDocument>> = {
  "en-US": enUS,
  "zh-CN": zhCN,
  "zh-TW": zhTW,
};

/** TRUST_LOCALES are the languages with their own page text. / TRUST_LOCALES 是有自己页面正文的语言。 */
export const TRUST_LOCALES = Object.keys(CONTENT) as Locale[];

/** ResolvedTrustDocument is the page plus the language it is actually written in.
 *
 * ResolvedTrustDocument 是页面正文以及它实际撰写所用的语言。 */
export interface ResolvedTrustDocument {
  document: TrustDocument;
  contentLocale: Locale;
  /** fallback is true when the display language has no text of its own. / fallback 为 true 表示该界面语言没有自己的正文。 */
  fallback: boolean;
}

/** trustDocument returns the page in locale, or in English when locale has no text.
 *
 * trustDocument 返回 locale 语言的页面正文；该语言没有正文时返回英文。 */
export function trustDocument(locale: Locale, entity: LegalEntity): ResolvedTrustDocument {
  const own = CONTENT[locale];
  const contentLocale: Locale = own ? locale : "en-US";
  return { document: (own ?? enUS)(entity), contentLocale, fallback: !own };
}
