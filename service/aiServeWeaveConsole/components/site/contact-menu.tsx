"use client";

import Image from "next/image";
import { Popover as PopoverPrimitive } from "@base-ui/react/popover";
import { ChevronDownIcon, ExternalLinkIcon, HeadsetIcon, MessageCircleIcon, SendIcon, UsersIcon } from "lucide-react";

import { buttonVariants } from "@/components/ui/button";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { cn } from "@/lib/utils";

/** TELEGRAM_SUPPORT is the Telegram account that answers customer questions.
 *
 * TELEGRAM_SUPPORT 是回答客户问题的 Telegram 客服账号。 */
const TELEGRAM_SUPPORT = "xiuming142857";

/** QR images under public/. Replace public/wechat-qr.jpg or public/qq-group-qr.jpg
 * to change the account or group.
 *
 * public/ 下的二维码图片。更换账号或群时替换 public/wechat-qr.jpg 或 public/qq-group-qr.jpg 即可。 */
const WECHAT_QR = "/wechat-qr.jpg";
const QQ_GROUP_QR = "/qq-group-qr.jpg";

/** ContactMenuLabels is the already-translated text of the contact menu.
 *
 * ContactMenuLabels 是联系菜单中已翻译的文字。 */
export type ContactMenuLabels = {
  title: string;
  description: string;
  telegram: string;
  wechat: string;
  wechatHint: string;
  qqGroup: string;
  qqGroupHint: string;
};

/**
 * ContactMenu is the single header button for every support channel. Clicking
 * it opens a panel with the Telegram chat link above and the WeChat and QQ group
 * QR codes below, one at a time behind a switch so each stays large enough to scan. It takes translated text so both server and client
 * headers can render it.
 *
 * ContactMenu 是页首唯一的客服入口按钮。点击后弹出面板，上方是 Telegram 客服链接，
 * 下方用切换标签逐张显示微信与 QQ 群二维码，使每张都足够大以便扫码。它接收已翻译的文字，使服务端与客户端页首都能渲染。
 */
export function ContactMenu({ labels }: { labels: ContactMenuLabels }) {
  return (
    <PopoverPrimitive.Root>
      <PopoverPrimitive.Trigger
        aria-label={labels.title}
        title={labels.title}
        className={cn(buttonVariants({ variant: "ghost", size: "sm" }), "group shrink-0")}
      >
        <HeadsetIcon aria-hidden="true" className="text-brand" />
        <span className="hidden sm:inline">{labels.title}</span>
        <ChevronDownIcon
          aria-hidden="true"
          className="hidden size-3.5 text-muted-foreground transition-transform group-data-popup-open:rotate-180 sm:inline"
        />
      </PopoverPrimitive.Trigger>
      <PopoverPrimitive.Portal>
        <PopoverPrimitive.Positioner side="bottom" align="end" sideOffset={6} className="isolate z-50 outline-none">
          <PopoverPrimitive.Popup
            className="w-80 max-w-[calc(100vw-2rem)] origin-(--transform-origin) rounded-xl bg-popover p-4 text-popover-foreground shadow-lg ring-1 ring-foreground/10 duration-100 outline-none data-open:animate-in data-open:fade-in-0 data-open:zoom-in-95 data-closed:animate-out data-closed:fade-out-0 data-closed:zoom-out-95"
          >
            <PopoverPrimitive.Title className="font-heading text-sm font-semibold">{labels.title}</PopoverPrimitive.Title>
            <PopoverPrimitive.Description className="mt-1 text-xs text-muted-foreground">{labels.description}</PopoverPrimitive.Description>

            <a
              href={`https://t.me/${TELEGRAM_SUPPORT}`}
              target="_blank"
              rel="noopener noreferrer"
              aria-label={`${labels.telegram} @${TELEGRAM_SUPPORT}`}
              className="group/tg mt-3 flex items-center gap-3 rounded-lg border p-2.5 transition-colors hover:bg-muted focus-visible:ring-3 focus-visible:ring-ring/50 focus-visible:outline-none"
            >
              <span className="flex size-9 shrink-0 items-center justify-center rounded-full bg-sky-500/10">
                <SendIcon aria-hidden="true" className="size-4 text-sky-500" />
              </span>
              <span className="min-w-0 flex-1">
                <span className="block text-sm font-medium">{labels.telegram}</span>
                <span className="block truncate text-xs text-muted-foreground">@{TELEGRAM_SUPPORT}</span>
              </span>
              <ExternalLinkIcon aria-hidden="true" className="size-4 shrink-0 text-muted-foreground transition-colors group-hover/tg:text-foreground" />
            </a>

            <Tabs defaultValue="wechat" className="mt-3 gap-3">
              <TabsList className="w-full">
                <TabsTrigger value="wechat"><MessageCircleIcon aria-hidden="true" className="text-green-600" />{labels.wechat}</TabsTrigger>
                <TabsTrigger value="qqGroup"><UsersIcon aria-hidden="true" className="text-sky-600" />{labels.qqGroup}</TabsTrigger>
              </TabsList>
              <TabsContent value="wechat"><QrCode image={WECHAT_QR} label={labels.wechat} hint={labels.wechatHint} /></TabsContent>
              <TabsContent value="qqGroup"><QrCode image={QQ_GROUP_QR} label={labels.qqGroup} hint={labels.qqGroupHint} /></TabsContent>
            </Tabs>
          </PopoverPrimitive.Popup>
        </PopoverPrimitive.Positioner>
      </PopoverPrimitive.Portal>
    </PopoverPrimitive.Root>
  );
}

function QrCode({ image, label, hint }: { image: string; label: string; hint: string }) {
  return (
    <figure className="rounded-lg border bg-white p-2">
      <Image src={image} alt={label} width={320} height={320} unoptimized className="mx-auto h-72 w-full object-contain" />
      <figcaption className="mt-1.5 text-center text-xs text-neutral-500">{hint}</figcaption>
    </figure>
  );
}
