import type { ContactMenuLabels } from "@/components/site/contact-menu";
import type { Translator } from "@/lib/i18n/translate";

/** contactMenuLabels translates the contact menu text. It lives outside the
 * client component so server headers can call it.
 *
 * contactMenuLabels 翻译联系菜单的文字。它不放在客户端组件里，使服务端页首也能调用。 */
export function contactMenuLabels(t: Translator): ContactMenuLabels {
  return {
    title: t("common.contactUs"),
    description: t("common.contactUsHint"),
    telegram: t("common.telegramSupport"),
    wechat: t("common.wechatContact"),
    wechatHint: t("common.wechatContactHint"),
    qqGroup: t("common.qqGroup"),
    qqGroupHint: t("common.qqGroupHint"),
  };
}
