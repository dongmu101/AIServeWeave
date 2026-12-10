"use client";

import * as React from "react";
import { CheckIcon, CopyIcon } from "lucide-react";
import { toast } from "sonner";
import { cn } from "cn";

/**
 * CopyButton copies text and shows a check for a moment. With a label it
 * shows the label beside the icon (code blocks); without, it is icon only.
 *
 * CopyButton 复制文本并短暂显示对勾。带 label 时在图标旁显示文字（代码块），否则只有图标。
 */
export function CopyButton({ text, label, className }: { text: string; label?: string; className?: string }) {
  const [copied, setCopied] = React.useState(false);
  const timer = React.useRef<ReturnType<typeof setTimeout>>(undefined);

  React.useEffect(() => () => clearTimeout(timer.current), []);

  async function copy() {
    try {
      await navigator.clipboard.writeText(text);
      setCopied(true);
      clearTimeout(timer.current);
      timer.current = setTimeout(() => setCopied(false), 1500);
    } catch {
      toast.error("复制失败。");
    }
  }

  const Icon = copied ? CheckIcon : CopyIcon;
  return (
    <button type="button" onClick={copy} aria-label={label ?? "复制"} title={label ?? "复制"}
      className={cn(
        "inline-flex items-center justify-center gap-1 rounded-md hover:bg-muted hover:text-foreground",
        label ? "h-6 px-1.5 text-xs" : "size-7",
        className
      )}>
      <Icon className="size-3.5" />
      {label ? <span>{copied ? "已复制" : label}</span> : null}
    </button>
  );
}
