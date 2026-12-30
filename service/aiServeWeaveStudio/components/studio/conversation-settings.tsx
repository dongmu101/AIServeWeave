"use client";

import * as React from "react";
import { Dialog } from "@base-ui/react/dialog";
import { Settings2Icon } from "lucide-react";
import { toast } from "sonner";
import { cn } from "cn";

import { sendToSignIn } from "@/components/studio/session-expired";
import { errorMessage } from "@/lib/studio/contract";
import {
  generationBody,
  generationDraft,
  parseConversation,
  readGenerationDraft,
  sameGeneration,
  settingsSummary,
  SYSTEM_PROMPT_MAX_BYTES,
  TEMPERATURE_MAX,
  type Generation,
  type GenerationDraft,
} from "@/lib/studio/conversations";

const encoder = new TextEncoder();

/** ConversationSettingsValue is what the dialog edits and saves.
 * ConversationSettingsValue 是对话框编辑并保存的内容。 */
export interface ConversationSettingsValue {
  systemPrompt: string;
  generation: Generation;
}

/**
 * ConversationSettings edits a conversation's system prompt, temperature and
 * maximum output length. The Gateway applies them on every later send, so
 * they take effect from the next message (a regenerate or an edit included);
 * earlier replies stay as they were. An empty field is the model's default.
 *
 * ConversationSettings 编辑对话的系统提示词、温度与最大输出长度。Gateway 在之后的每次发送
 * 中使用它们，因此从下一条消息起生效（包括重新生成与编辑重发），已有的回复保持不变。留空即
 * 模型默认。
 */
export function ConversationSettings({
  conversationId,
  value,
  onSaved,
}: {
  conversationId: string;
  value: ConversationSettingsValue;
  onSaved: (value: ConversationSettingsValue) => void;
}) {
  const [open, setOpen] = React.useState(false);
  const [prompt, setPrompt] = React.useState(value.systemPrompt);
  const [draft, setDraft] = React.useState<GenerationDraft>(() => generationDraft(value.generation));
  const [saving, setSaving] = React.useState(false);
  const inputRef = React.useRef<HTMLTextAreaElement>(null);

  const bytes = encoder.encode(prompt).length;
  const tooLong = bytes > SYSTEM_PROMPT_MAX_BYTES;
  const read = readGenerationDraft(draft);
  const promptChanged = prompt !== value.systemPrompt;
  const generationChanged = read.ok && !sameGeneration(read.generation, value.generation);
  const valid = !tooLong && read.ok;
  const canSave = valid && (promptChanged || generationChanged) && !saving;
  const summary = settingsSummary(value.systemPrompt, value.generation);

  function change(next: boolean) {
    if (next) {
      setPrompt(value.systemPrompt);
      setDraft(generationDraft(value.generation));
    }
    setOpen(next);
  }

  async function save() {
    if (!canSave || !read.ok) return;
    setSaving(true);
    const body: Record<string, unknown> = {};
    if (promptChanged) body.system_prompt = prompt;
    if (generationChanged) body.generation = generationBody(read.generation);
    try {
      const response = await fetch(`/api/studio/conversations/${conversationId}`, {
        method: "PATCH",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(body),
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
      let saved: ConversationSettingsValue = {
        systemPrompt: promptChanged ? prompt : value.systemPrompt,
        generation: generationChanged ? read.generation : value.generation,
      };
      try {
        const conversation = parseConversation(await response.json());
        saved = { systemPrompt: conversation.systemPrompt, generation: conversation.generation };
      } catch {
        // The PATCH succeeded; keep what was sent.
        // PATCH 已成功，沿用发送的内容。
      }
      onSaved(saved);
      setOpen(false);
      toast.success("对话设置已保存，从下一条消息起生效");
    } catch {
      toast.error("网络连接失败，请稍后重试。");
    } finally {
      setSaving(false);
    }
  }

  function onKeyDown(event: React.KeyboardEvent) {
    if (event.key === "Enter" && (event.metaKey || event.ctrlKey) && !event.nativeEvent.isComposing) {
      event.preventDefault();
      void save();
    }
  }

  const fieldError = read.ok ? null : read;

  return (
    <Dialog.Root open={open} onOpenChange={change}>
      <Dialog.Trigger
        render={
          <button type="button" aria-label="对话设置" title={summary ? `对话设置（${summary}）` : "对话设置"}
            className="relative inline-flex h-8 shrink-0 items-center gap-1.5 rounded-lg px-2 text-sm text-muted-foreground hover:bg-muted hover:text-foreground data-popup-open:bg-muted" />
        }
      >
        <Settings2Icon className="size-4" />
        <span className="hidden sm:inline">对话设置</span>
        {summary ? <span className="absolute top-1.5 left-5 size-1.5 rounded-full bg-brand sm:static sm:size-1.5" aria-hidden /> : null}
      </Dialog.Trigger>
      <Dialog.Portal>
        <Dialog.Backdrop className="fixed inset-0 z-50 bg-black/40 duration-100 data-open:animate-in data-open:fade-in-0 data-closed:animate-out data-closed:fade-out-0" />
        <Dialog.Popup
          initialFocus={inputRef}
          className="fixed top-[8vh] left-1/2 z-50 flex max-h-[84vh] w-[calc(100%-2rem)] max-w-xl -translate-x-1/2 flex-col gap-4 overflow-y-auto rounded-xl bg-popover p-5 text-popover-foreground shadow-xl ring-1 ring-foreground/10 outline-none duration-100 data-open:animate-in data-open:fade-in-0 data-open:zoom-in-95 data-closed:animate-out data-closed:fade-out-0 data-closed:zoom-out-95"
        >
          <div>
            <Dialog.Title className="text-base font-semibold">对话设置</Dialog.Title>
            <Dialog.Description className="mt-1 text-sm text-muted-foreground">
              从下一条消息起生效（包括重新生成），已有回复不变；留空即使用模型默认。
            </Dialog.Description>
          </div>

          <label className="flex flex-col gap-1.5">
            <span className="text-sm font-medium">系统提示词</span>
            <textarea
              ref={inputRef}
              value={prompt}
              onChange={(event) => setPrompt(event.target.value)}
              onKeyDown={onKeyDown}
              rows={6}
              placeholder="例如：你是一名资深 Go 工程师，回答简洁，先给结论再给代码。"
              aria-invalid={tooLong}
              className="min-h-32 w-full resize-y rounded-lg border bg-transparent px-3 py-2 text-sm leading-relaxed outline-none focus:border-foreground/25 aria-invalid:border-destructive"
            />
            <span className={cn("text-xs", tooLong ? "text-destructive" : "text-muted-foreground")}>
              {tooLong ? `超出上限：${bytes.toLocaleString()} / ${SYSTEM_PROMPT_MAX_BYTES.toLocaleString()} 字节` : "设定模型在本对话中的角色与要求。"}
            </span>
          </label>

          <div className="grid gap-4 sm:grid-cols-2">
            <label className="flex flex-col gap-1.5">
              <span className="text-sm font-medium">温度</span>
              <input
                type="number" inputMode="decimal" min={0} max={TEMPERATURE_MAX} step={0.1}
                value={draft.temperature}
                onChange={(event) => setDraft({ ...draft, temperature: event.target.value })}
                onKeyDown={onKeyDown}
                placeholder="模型默认"
                aria-invalid={fieldError?.field === "temperature" || undefined}
                aria-describedby="settings-temperature-hint"
                className="h-9 rounded-lg border bg-transparent px-3 text-sm outline-none focus:border-foreground/25 aria-invalid:border-destructive"
              />
              <span id="settings-temperature-hint" className={cn("text-xs", fieldError?.field === "temperature" ? "text-destructive" : "text-muted-foreground")}>
                {fieldError?.field === "temperature" ? fieldError.reason : `0–${TEMPERATURE_MAX}，越低越稳定、越高越发散；Claude 只接受 0–1。`}
              </span>
            </label>
            <label className="flex flex-col gap-1.5">
              <span className="text-sm font-medium">最大输出长度</span>
              <input
                type="number" inputMode="numeric" min={1} step={1}
                value={draft.maxTokens}
                onChange={(event) => setDraft({ ...draft, maxTokens: event.target.value })}
                onKeyDown={onKeyDown}
                placeholder="模型默认"
                aria-invalid={fieldError?.field === "maxTokens" || undefined}
                aria-describedby="settings-max-tokens-hint"
                className="h-9 rounded-lg border bg-transparent px-3 text-sm outline-none focus:border-foreground/25 aria-invalid:border-destructive"
              />
              <span id="settings-max-tokens-hint" className={cn("text-xs", fieldError?.field === "maxTokens" ? "text-destructive" : "text-muted-foreground")}>
                {fieldError?.field === "maxTokens" ? fieldError.reason : "单条回复最多生成的 token 数；Claude 未设置时为 4096，选了思考强度时另加思考预算。"}
              </span>
            </label>
          </div>

          <div className="flex items-center gap-2">
            <span className="flex-1 text-xs text-muted-foreground">⌘ / Ctrl + Enter 保存</span>
            <Dialog.Close className="h-8 rounded-lg px-3 text-sm hover:bg-muted">取消</Dialog.Close>
            <button type="button" onClick={() => void save()} disabled={!canSave}
              className="h-8 rounded-lg bg-foreground px-3 text-sm font-medium text-background transition-opacity disabled:opacity-40">
              {saving ? "保存中…" : "保存"}
            </button>
          </div>
        </Dialog.Popup>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
