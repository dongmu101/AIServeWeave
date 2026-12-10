"use client";

import * as React from "react";
import { Dialog } from "@base-ui/react/dialog";
import { Settings2Icon } from "lucide-react";
import { toast } from "sonner";
import { cn } from "cn";

import { sendToSignIn } from "@/components/studio/session-expired";
import { errorMessage } from "@/lib/studio/contract";
import { parseConversation, SYSTEM_PROMPT_MAX_BYTES } from "@/lib/studio/conversations";

const encoder = new TextEncoder();

/**
 * ConversationSettings edits a conversation's system prompt. The Gateway
 * puts it in front of the history on every later send, so it takes effect
 * from the next message; earlier replies stay as they were.
 *
 * ConversationSettings 编辑对话的系统提示词。Gateway 在之后的每次发送里把它放在历史之前，
 * 因此从下一条消息起生效，已有的回复保持不变。
 */
export function ConversationSettings({
  conversationId,
  systemPrompt,
  onSaved,
}: {
  conversationId: string;
  systemPrompt: string;
  onSaved: (systemPrompt: string) => void;
}) {
  const [open, setOpen] = React.useState(false);
  const [draft, setDraft] = React.useState(systemPrompt);
  const [saving, setSaving] = React.useState(false);
  const inputRef = React.useRef<HTMLTextAreaElement>(null);

  const bytes = encoder.encode(draft).length;
  const tooLong = bytes > SYSTEM_PROMPT_MAX_BYTES;
  const changed = draft !== systemPrompt;
  const set = systemPrompt.trim() !== "";

  function change(next: boolean) {
    if (next) setDraft(systemPrompt);
    setOpen(next);
  }

  async function save() {
    if (!changed || tooLong || saving) return;
    setSaving(true);
    try {
      const response = await fetch(`/api/studio/conversations/${conversationId}`, {
        method: "PATCH",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ system_prompt: draft }),
      });
      if (response.status === 401) {
        sendToSignIn(`/c/${conversationId}`);
        return;
      }
      if (!response.ok) {
        const parsed = (await response.json().catch(() => ({}))) as { error?: string };
        toast.error(errorMessage(parsed.error ?? ""));
        return;
      }
      let saved = draft;
      try {
        saved = parseConversation(await response.json()).systemPrompt;
      } catch {
        // The PATCH succeeded; keep what was sent.
        // PATCH 已成功，沿用发送的内容。
      }
      onSaved(saved);
      setOpen(false);
      toast.success(saved.trim() === "" ? "已清除系统提示词" : "系统提示词已保存，从下一条消息起生效");
    } catch {
      toast.error("网络连接失败，请稍后重试。");
    } finally {
      setSaving(false);
    }
  }

  return (
    <Dialog.Root open={open} onOpenChange={change}>
      <Dialog.Trigger
        render={
          <button type="button" aria-label="对话设置" title={set ? "对话设置（已设置系统提示词）" : "对话设置"}
            className="relative inline-flex h-8 shrink-0 items-center gap-1.5 rounded-lg px-2 text-sm text-muted-foreground hover:bg-muted hover:text-foreground data-popup-open:bg-muted" />
        }
      >
        <Settings2Icon className="size-4" />
        <span className="hidden sm:inline">{set ? "系统提示词已设置" : "系统提示词"}</span>
        {set ? <span className="absolute top-1.5 left-5 size-1.5 rounded-full bg-brand sm:hidden" /> : null}
      </Dialog.Trigger>
      <Dialog.Portal>
        <Dialog.Backdrop className="fixed inset-0 z-50 bg-black/40 duration-100 data-open:animate-in data-open:fade-in-0 data-closed:animate-out data-closed:fade-out-0" />
        <Dialog.Popup
          initialFocus={inputRef}
          className="fixed top-[12vh] left-1/2 z-50 flex max-h-[76vh] w-[calc(100%-2rem)] max-w-xl -translate-x-1/2 flex-col gap-3 rounded-xl bg-popover p-5 text-popover-foreground shadow-xl ring-1 ring-foreground/10 outline-none duration-100 data-open:animate-in data-open:fade-in-0 data-open:zoom-in-95 data-closed:animate-out data-closed:fade-out-0 data-closed:zoom-out-95"
        >
          <div>
            <Dialog.Title className="text-base font-semibold">系统提示词</Dialog.Title>
            <Dialog.Description className="mt-1 text-sm text-muted-foreground">
              设定模型在本对话中的角色与要求。从下一条消息起生效，已有回复不变；留空即不使用。
            </Dialog.Description>
          </div>
          <textarea
            ref={inputRef}
            value={draft}
            onChange={(event) => setDraft(event.target.value)}
            onKeyDown={(event) => {
              if (event.key === "Enter" && (event.metaKey || event.ctrlKey) && !event.nativeEvent.isComposing) {
                event.preventDefault();
                void save();
              }
            }}
            rows={8}
            placeholder="例如：你是一名资深 Go 工程师，回答简洁，先给结论再给代码。"
            aria-label="系统提示词"
            aria-invalid={tooLong}
            className="min-h-40 w-full flex-1 resize-y rounded-lg border bg-transparent px-3 py-2 text-sm leading-relaxed outline-none focus:border-foreground/25 aria-invalid:border-destructive"
          />
          <div className="flex items-center gap-2">
            <span className={cn("flex-1 text-xs", tooLong ? "text-destructive" : "text-muted-foreground")}>
              {tooLong ? `超出上限：${bytes.toLocaleString()} / ${SYSTEM_PROMPT_MAX_BYTES.toLocaleString()} 字节` : "⌘ / Ctrl + Enter 保存"}
            </span>
            <Dialog.Close className="h-8 rounded-lg px-3 text-sm hover:bg-muted">取消</Dialog.Close>
            <button type="button" onClick={() => void save()} disabled={!changed || tooLong || saving}
              className="h-8 rounded-lg bg-foreground px-3 text-sm font-medium text-background transition-opacity disabled:opacity-40">
              {saving ? "保存中…" : "保存"}
            </button>
          </div>
        </Dialog.Popup>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
