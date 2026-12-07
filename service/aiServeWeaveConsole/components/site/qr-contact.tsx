"use client";

import Image from "next/image";
import { MessageCircleIcon, UsersIcon } from "lucide-react";

import { buttonVariants } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { cn } from "@/lib/utils";

/** QR_CONTACTS maps each QR contact to its icon, icon color and the image under public/.
 * Replace public/wechat-qr.jpg or public/qq-group-qr.jpg to change the account or group.
 *
 * QR_CONTACTS 把每个扫码联系方式映射到图标、图标颜色与 public/ 下的二维码图片。
 * 更换账号或群时替换 public/wechat-qr.jpg 或 public/qq-group-qr.jpg 即可。 */
const QR_CONTACTS = {
  wechat: { icon: MessageCircleIcon, color: "text-green-600", image: "/wechat-qr.jpg" },
  qqGroup: { icon: UsersIcon, color: "text-sky-600", image: "/qq-group-qr.jpg" },
} as const;

/** QrContact is a header button that opens a dialog with a QR code to scan.
 * It takes translated text so both server and client headers can render it.
 *
 * QrContact 是页首按钮，点击后弹层显示供扫码的二维码。它接收已翻译的文字，使服务端与客户端页首都能渲染。 */
export function QrContact({ kind, label, hint }: { kind: keyof typeof QR_CONTACTS; label: string; hint: string }) {
  const { icon: Icon, color, image } = QR_CONTACTS[kind];
  return (
    <Dialog>
      <DialogTrigger
        aria-label={label}
        title={label}
        className={cn(buttonVariants({ variant: "ghost", size: "sm" }), "shrink-0")}
      >
        <Icon aria-hidden="true" className={color} />
        <span className="hidden sm:inline">{label}</span>
      </DialogTrigger>
      <DialogContent className="sm:max-w-xs">
        <DialogHeader>
          <DialogTitle>{label}</DialogTitle>
          <DialogDescription>{hint}</DialogDescription>
        </DialogHeader>
        <Image
          src={image}
          alt={label}
          width={240}
          height={240}
          unoptimized
          className="mx-auto size-60 rounded-md border bg-white object-contain"
        />
      </DialogContent>
    </Dialog>
  );
}
