"use client";

import * as React from "react";
import { ArrowUpIcon, SquareIcon, FileTextIcon, Loader2Icon, PaperclipIcon, PlusIcon, XIcon } from "lucide-react";
import { toast } from "sonner";
import { cn } from "cn";

import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuShortcut,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { ACCEPT, admit, checkAttachment, displayName, formatSize } from "@/lib/studio/attachments";
import type { StudioModel } from "@/lib/studio/contract";
import { chooseModel, MODEL_PREFERENCE_KEY } from "@/lib/studio/model-preference";
import { effortPreferenceKey, readEffort } from "@/lib/studio/reasoning-effort";
import { MAX_MESSAGE_CHARS } from "@/lib/studio/send-request";
import { EffortPicker } from "@/components/studio/effort-picker";
import { ModelPicker } from "@/components/studio/model-picker";
import { useStoredValue } from "@/components/studio/use-stored-value";

interface Attachment {
  id: string;
  file: File;
  kind: "image" | "document";
}

const MAX_INPUT_HEIGHT = 240;

function toAttachment(file: File): Attachment {
  const verdict = checkAttachment(file);
  return { id: crypto.randomUUID(), file, kind: verdict.ok ? verdict.kind : "document" };
}

/** ImageThumb previews an image the user picked, from memory.
 * ImageThumb 从内存中预览用户选择的图片。 */
function ImageThumb({ file }: { file: File }) {
  // The blob URL lives exactly as long as the <img> it is set on.
  // blob 地址的生命周期与其所在的 <img> 一致。
  const attach = React.useCallback((img: HTMLImageElement | null) => {
    if (!img) return;
    const url = URL.createObjectURL(file);
    img.src = url;
    return () => URL.revokeObjectURL(url);
  }, [file]);
  // eslint-disable-next-line @next/next/no-img-element -- a local blob, not an optimisable asset / 本地 blob，不是可优化的资源
  return <img ref={attach} alt="" className="size-8 shrink-0 rounded-md bg-muted object-cover" />;
}

/** ComposerHandle lets the page put a refused message back for editing,
 * fill in an example, and read the chosen model and effort.
 * ComposerHandle 让页面把被拒绝的消息放回输入框以便修改、填入示例，并读取所选模型与思考强度。 */
export interface ComposerHandle {
  /** restore puts a refused message's text, and its files, back when the input is empty. / restore 在输入框为空时放回被拒绝消息的文字及其文件。 */
  restore(text: string, files?: File[]): void;
  /** fill replaces the input with text and puts the caret at its end. / fill 用 text 替换输入内容，并把光标放在末尾。 */
  fill(text: string): void;
  /** model is the model the picker shows. / model 是选择器当前显示的模型。 */
  model(): string;
  /** effort is the thinking effort chosen for that model, "" for its default. / effort 是为该模型所选的思考强度，"" 即模型默认。 */
  effort(): string;
}

export interface ComposerProps {
  models: StudioModel[];
  modelsError: string;
  /** onSubmit sends the text and files; returning true clears the input. / onSubmit 发送文字与文件；返回 true 时清空输入框。 */
  onSubmit: (text: string, model: string, files: File[], effort: string) => boolean | Promise<boolean>;
  /** The conversation's own model, preferred over the stored choice. / 对话自身的模型，优先于已存的选择。 */
  conversationModel?: string;
  /** While a reply streams, the send button becomes stop. / 回复流式进行时，发送按钮变为停止。 */
  streaming?: boolean;
  onStop?: () => void;
  placeholder?: string;
  /** Where the model menu opens; "top" when the composer sits at the bottom of the screen. / 模型菜单的弹出方向；输入框位于屏幕底部时用 "top"。 */
  menuSide?: "top" | "bottom";
  ref?: React.Ref<ComposerHandle>;
}

/**
 * Composer is the message input: text, attachments, the "+" menu and the
 * model and effort pickers. Attachments are checked when added and handed to onSubmit,
 * which uploads them; a message may be files alone.
 *
 * Composer 是消息输入区：文本、附件、「+」菜单、模型与思考强度选择器。附件在加入时校验，并交给
 * onSubmit 上传；一条消息可以只有文件。
 */
export function Composer({ models, modelsError, onSubmit, conversationModel, streaming = false, onStop, placeholder = "今天我能为您做些什么？", menuSide = "bottom", ref }: ComposerProps) {
  const [text, setText] = React.useState("");
  const [attachments, setAttachments] = React.useState<Attachment[]>([]);
  const [stored, storeModel] = useStoredValue(MODEL_PREFERENCE_KEY);
  const [picked, setPicked] = React.useState<string | null>(null);
  const [sending, setSending] = React.useState(false);
  const model = chooseModel(models, picked, conversationModel, stored);
  const [storedEffort, storeEffort] = useStoredValue(effortPreferenceKey(model));
  const effort = readEffort(storedEffort);

  const [dragging, setDragging] = React.useState(false);
  const inputRef = React.useRef<HTMLTextAreaElement>(null);
  const fileRef = React.useRef<HTMLInputElement>(null);
  const composing = React.useRef(false);

  React.useImperativeHandle(ref, () => ({
    restore(value: string, files?: File[]) {
      setText((current) => (current.trim() === "" ? value : current));
      if (files && files.length > 0) {
        setAttachments((current) => (current.length > 0 ? current : files.map(toAttachment)));
      }
      inputRef.current?.focus();
    },
    fill(value: string) {
      setText(value);
      requestAnimationFrame(() => {
        const input = inputRef.current;
        if (!input) return;
        input.focus();
        input.setSelectionRange(value.length, value.length);
        input.scrollTop = input.scrollHeight;
      });
    },
    model: () => model,
    effort: () => effort,
  }), [model, effort]);

  React.useEffect(() => {
    inputRef.current?.focus();
  }, []);

  React.useEffect(() => {
    function onKey(event: KeyboardEvent) {
      if ((event.metaKey || event.ctrlKey) && !event.shiftKey && !event.altKey && event.key.toLowerCase() === "u") {
        event.preventDefault();
        fileRef.current?.click();
      }
    }
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  React.useLayoutEffect(() => {
    const input = inputRef.current;
    if (!input) return;
    input.style.height = "auto";
    input.style.height = `${Math.min(input.scrollHeight, MAX_INPUT_HEIGHT)}px`;
  }, [text]);

  function addFiles(files: File[]) {
    if (files.length === 0) return;
    const { accepted, rejected } = admit(attachments.length, files);
    for (const reason of rejected) toast.error(reason);
    if (accepted.length === 0) return;
    setAttachments((current) => [...current, ...accepted.map(toAttachment)]);
  }

  const canSend = (text.trim() !== "" || attachments.length > 0) && model !== "" && !streaming && !sending;

  async function send() {
    if (!canSend) return;
    if (text.length > MAX_MESSAGE_CHARS) {
      toast.error(`消息太长，请缩短到 ${MAX_MESSAGE_CHARS.toLocaleString()} 字以内。`);
      return;
    }
    setSending(true);
    try {
      if (await onSubmit(text, model, attachments.map((attachment) => attachment.file), effort)) {
        setText("");
        setAttachments([]);
      }
    } finally {
      setSending(false);
    }
  }

  function selectModel(id: string) {
    setPicked(id);
    storeModel(id);
  }

  return (
    <div className="w-full">
      <div
        onDragOver={(event) => {
          if (event.dataTransfer.types.includes("Files")) {
            event.preventDefault();
            setDragging(true);
          }
        }}
        onDragLeave={() => setDragging(false)}
        onDrop={(event) => {
          event.preventDefault();
          setDragging(false);
          addFiles(Array.from(event.dataTransfer.files));
        }}
        className={cn(
          "rounded-3xl border bg-card shadow-sm transition-colors focus-within:border-foreground/25",
          dragging && "border-brand ring-2 ring-brand/30"
        )}
      >
        {attachments.length > 0 ? (
          <ul className="flex flex-wrap gap-2 px-4 pt-4" aria-label="附件">
            {attachments.map((attachment) => (
              <li key={attachment.id} className="flex max-w-60 items-center gap-2 rounded-xl border bg-muted/50 py-1.5 pl-1.5 pr-1 text-xs">
                {attachment.kind === "image" ? <ImageThumb file={attachment.file} /> : <FileTextIcon className="size-4 shrink-0 text-muted-foreground" />}
                <span className="min-w-0 flex-1">
                  <span className="block truncate font-medium">{displayName(attachment.file.name)}</span>
                  <span className="block text-muted-foreground">{formatSize(attachment.file.size)}</span>
                </span>
                <button type="button" aria-label={`移除 ${attachment.file.name}`}
                  onClick={() => setAttachments((current) => current.filter((item) => item.id !== attachment.id))}
                  className="inline-flex size-6 items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground">
                  <XIcon className="size-3.5" />
                </button>
              </li>
            ))}
          </ul>
        ) : null}

        <textarea
          ref={inputRef}
          value={text}
          rows={2}
          placeholder={placeholder}
          aria-label="输入消息"
          onChange={(event) => setText(event.target.value)}
          onCompositionStart={() => (composing.current = true)}
          onCompositionEnd={() => (composing.current = false)}
          onPaste={(event) => {
            const files = Array.from(event.clipboardData.files);
            if (files.length > 0) {
              event.preventDefault();
              addFiles(files);
            }
          }}
          onKeyDown={(event) => {
            if (event.key === "Enter" && !event.shiftKey && !composing.current && !event.nativeEvent.isComposing) {
              event.preventDefault();
              void send();
            }
          }}
          className="block w-full resize-none bg-transparent px-5 pt-4 text-base outline-none placeholder:text-muted-foreground/80"
        />

        <div className="flex items-center gap-2 px-3 pb-3 pt-1">
          <DropdownMenu>
            <DropdownMenuTrigger
              render={
                <button type="button" aria-label="添加内容"
                  className="inline-flex size-9 items-center justify-center rounded-xl text-muted-foreground hover:bg-muted hover:text-foreground data-popup-open:bg-muted data-popup-open:text-foreground" />
              }
            >
              <PlusIcon className="size-5" />
            </DropdownMenuTrigger>
            <DropdownMenuContent side="bottom" align="start" sideOffset={8} className="w-64 rounded-xl p-1.5">
              <DropdownMenuItem onClick={() => fileRef.current?.click()} className="h-9 gap-3 px-2.5">
                <PaperclipIcon />
                上传或添加文件
                <DropdownMenuShortcut>⌘U</DropdownMenuShortcut>
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
          <input ref={fileRef} type="file" multiple accept={ACCEPT} className="hidden"
            onChange={(event) => {
              addFiles(Array.from(event.target.files ?? []));
              event.target.value = "";
            }} />

          <div className="flex-1" />

          {streaming ? (
            <button type="button" onClick={onStop} aria-label="停止生成" title="停止生成（Esc）"
              className="inline-flex size-9 items-center justify-center rounded-xl bg-foreground text-background">
              <SquareIcon className="size-3.5 fill-current" />
            </button>
          ) : (
            <button type="button" onClick={() => void send()} disabled={!canSend} aria-label={sending ? "发送中" : "发送"}
              className={cn("inline-flex size-9 items-center justify-center rounded-xl bg-foreground text-background transition-opacity disabled:opacity-25", sending && "disabled:opacity-60")}>
              {sending ? <Loader2Icon className="size-5 animate-spin" /> : <ArrowUpIcon className="size-5" />}
            </button>
          )}
        </div>
      </div>

      <div className="mt-3 flex items-center justify-end gap-1 px-3 text-sm">
        {modelsError ? (
          <span className="text-destructive">模型列表加载失败：{modelsError}</span>
        ) : models.length === 0 ? (
          <span className="text-muted-foreground">当前没有可用的模型</span>
        ) : (
          <>
            <EffortPicker value={effort} onChange={storeEffort} side={menuSide} />
            <ModelPicker models={models} value={model} onChange={selectModel} side={menuSide} />
          </>
        )}
      </div>
    </div>
  );
}
