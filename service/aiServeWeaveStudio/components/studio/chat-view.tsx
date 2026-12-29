"use client";

import * as React from "react";
import { useRouter } from "next/navigation";
import { useChat } from "@ai-sdk/react";
import { ArrowDownIcon, BrainIcon, ChevronRightIcon, FileTextIcon, ImageOffIcon, PencilIcon, RotateCcwIcon, TriangleAlertIcon, XIcon } from "lucide-react";
import { toast } from "sonner";
import { cn } from "cn";

import { BrandMark } from "@/components/studio/brand";
import { Composer, type ComposerHandle } from "@/components/studio/composer";
import { ConversationSettings, type ConversationSettingsValue } from "@/components/studio/conversation-settings";
import { CopyButton } from "@/components/studio/copy-button";
import { takeFirstMessage } from "@/components/studio/first-message";
import { Markdown } from "@/components/studio/markdown";
import { sendToSignIn } from "@/components/studio/session-expired";
import { UploadError, uploadAttachments } from "@/components/studio/upload-attachments";
import { StudioChatTransport } from "@/lib/studio/chat-transport";
import { errorMessage, type StudioModel } from "@/lib/studio/contract";
import { formatTokens, messageText, storedQuestionId, thinkingLabel, type Conversation, type StudioUIMessage } from "@/lib/studio/conversations";
import { buildSendBody, MAX_MESSAGE_CHARS } from "@/lib/studio/send-request";
import { isStopShortcut } from "@/lib/studio/shortcuts";

// Open popups own Esc: dialogs (settings, search), menus and the model picker.
// 打开的弹层自己处理 Esc：对话框（设置、搜索）、菜单与模型选择器。
const POPUP_SELECTOR = '[role="dialog"], [role="alertdialog"], [role="menu"]';

type FilePart = Extract<StudioUIMessage["parts"][number], { type: "file" }>;

/** messageFiles is a message's file parts (its attachments), in order.
 * messageFiles 是消息的文件片段（即附件），按顺序排列。 */
function messageFiles(message: StudioUIMessage): FilePart[] {
  return message.parts.filter((part): part is FilePart => part.type === "file");
}

/** An edit being written: the draft and the attachments it keeps.
 * 正在编写的编辑：草稿以及保留的附件。 */
interface EditDraft {
  id: string;
  draft: string;
  files: FilePart[];
}

/** An edit in flight: what to put back if the Gateway refuses it before
 * storing anything. / 进行中的编辑：Gateway 在写入前拒绝时要恢复的内容。 */
interface PendingEdit {
  before: StudioUIMessage[];
  messageId: string;
  text: string;
  files: FilePart[];
}

/**
 * ChatView is one conversation: the messages, streaming replies through the
 * AI SDK's useChat, and the composer. The server is the source of truth; the
 * messages here are the stored history plus what this tab is streaming.
 *
 * ChatView 是一个对话：消息列表、经 AI SDK 的 useChat 流式接收的回复，以及输入框。
 * 服务端是唯一事实来源；这里的消息是已存储的历史加上本标签页正在接收的内容。
 */
export function ChatView({
  conversation,
  initialMessages,
  models,
  modelsError,
}: {
  conversation: Conversation;
  initialMessages: StudioUIMessage[];
  models: StudioModel[];
  modelsError: string;
}) {
  const router = useRouter();
  const composer = React.useRef<ComposerHandle>(null);
  const [title, setTitle] = React.useState(conversation.title);
  const [settings, setSettings] = React.useState<ConversationSettingsValue>({
    systemPrompt: conversation.systemPrompt,
    generation: conversation.generation,
  });
  // The user message being edited, by its id in this tab, with the draft.
  // 正在编辑的用户消息（按本标签页中的 id）及其草稿。
  const [editing, setEditing] = React.useState<EditDraft | null>(null);
  const pendingEdit = React.useRef<PendingEdit | null>(null);
  // The files of the newest send, to hand back to the composer if it is refused.
  // 最近一次发送的文件；被拒绝时交还给输入框。
  const lastFiles = React.useRef<File[]>([]);
  const [stopped, setStopped] = React.useState<ReadonlySet<string>>(new Set());
  // A refusal before the turn was stored: retrying would regenerate the
  // previous answer instead, so no retry is offered.
  // 轮次写入前的拒绝：此时重试会重新生成上一条回答，因此不提供重试。
  const [refused, setRefused] = React.useState(false);
  const latest = React.useRef<StudioUIMessage[]>(initialMessages);
  const returnTo = `/c/${conversation.id}`;

  const transport = React.useMemo(
    () =>
      new StudioChatTransport<StudioUIMessage>({
        api: `/api/studio/conversations/${conversation.id}/stream`,
        fetch: async (input, init) => {
          const response = await fetch(input, init);
          if (response.status === 401) sendToSignIn(returnTo);
          return response;
        },
        // The model and effort ride in each call's body: the ones chosen for that send.
        // 模型与思考强度随每次调用的 body 传入：即这次发送所选的值。
        prepareSendMessagesRequest: ({ messages, trigger, body }) => ({
          body: buildSendBody({
            trigger,
            messages,
            model: typeof body?.model === "string" ? body.model : "",
            effort: typeof body?.effort === "string" ? body.effort : "",
            replaceFrom: typeof body?.replaceFrom === "string" ? body.replaceFrom : undefined,
          }),
        }),
      }),
    [conversation.id, returnTo]
  );

  const { messages, setMessages, sendMessage, regenerate, stop, status, error, clearError } = useChat<StudioUIMessage>({
    id: conversation.id,
    messages: initialMessages,
    transport,
    onFinish: ({ message }) => {
      pendingEdit.current = null;
      if (message.metadata?.title) setTitle(message.metadata.title);
      router.refresh();
    },
    onError: () => {
      // A send refused before it was stored leaves only the optimistic user
      // message; put its text back in the composer instead of showing a
      // question the server never saw.
      // 在写入前就被拒绝的发送只留下乐观添加的用户消息；把文字放回输入框，而不是展示一条
      // 服务端从未收到的提问。
      const last = latest.current.at(-1);
      const beforeStored = last?.role === "user";
      setRefused(beforeStored);
      const edit = pendingEdit.current;
      pendingEdit.current = null;
      // A refused edit changed nothing on the server: bring back the history
      // it cut off locally and reopen the editor with the draft.
      // 被拒绝的编辑没有改动服务端：恢复本地被截掉的历史，并带着草稿重新打开编辑框。
      if (edit && beforeStored) {
        setMessages(edit.before);
        setEditing({ id: edit.messageId, draft: edit.text, files: edit.files });
        return;
      }
      if (last && beforeStored) {
        composer.current?.restore(messageText(last), lastFiles.current);
        setMessages((current) => (current.at(-1)?.id === last.id ? current.slice(0, -1) : current));
      }
    },
  });

  const streaming = status === "submitted" || status === "streaming";

  React.useEffect(() => {
    latest.current = messages;
  }, [messages]);

  React.useEffect(() => {
    const first = takeFirstMessage(conversation.id);
    if (first) {
      void sendMessage(outgoing(first.text, first.files ?? []), { body: { model: first.model, effort: first.effort } });
    }
  }, [conversation.id, sendMessage]);

  const { ref: scroller, atBottom, scrollToBottom } = useStickToBottom(messages);

  // submit uploads the files first, then sends; a failed upload keeps the
  // text and files in the composer.
  // submit 先上传文件再发送；上传失败时文字与文件留在输入框中。
  async function submit(text: string, chosen: string, files: File[], effort: string): Promise<boolean> {
    if (streaming) return false;
    let parts: FilePart[] = [];
    if (files.length > 0) {
      try {
        parts = await uploadAttachments(conversation.id, files, returnTo);
      } catch (error) {
        toast.error(error instanceof UploadError ? error.message : errorMessage(""));
        return false;
      }
    }
    clearError();
    setEditing(null);
    pendingEdit.current = null;
    lastFiles.current = files;
    void sendMessage(outgoing(text, parts), { body: { model: chosen, effort } });
    return true;
  }

  // edit sends text in place of a stored question, dropping it and every
  // message after it, here and on the server.
  // edit 用 text 替换一条已存储的提问，在本地与服务端都丢弃它及其后的所有消息。
  function edit(message: StudioUIMessage, storedId: string, text: string, files: FilePart[]) {
    if (streaming || !storedId) return;
    if (text.trim() === "" && files.length === 0) return;
    if (text.length > MAX_MESSAGE_CHARS) {
      toast.error(`消息太长，请缩短到 ${MAX_MESSAGE_CHARS.toLocaleString()} 字以内。`);
      return;
    }
    clearError();
    setEditing(null);
    pendingEdit.current = { before: messages, messageId: message.id, text, files };
    lastFiles.current = [];
    void sendMessage(
      { ...outgoing(text, files), messageId: message.id },
      { body: { model: composer.current?.model() ?? conversation.model, effort: composer.current?.effort() ?? "", replaceFrom: storedId } }
    );
  }

  function stopReply() {
    const last = messages.at(-1);
    if (last?.role === "assistant") setStopped((current) => new Set(current).add(last.id));
    void stop();
  }

  function retry() {
    clearError();
    setEditing(null);
    // Regenerate with the model and effort the pickers show now.
    // 使用选择器当前显示的模型与思考强度重新生成。
    void regenerate({ body: { model: composer.current?.model() ?? conversation.model, effort: composer.current?.effort() ?? "" } });
  }

  // Esc stops the reply from anywhere on the page. It listens in the capture
  // phase so that a popup Esc is about to close still counts as open.
  // Esc 在页面任意位置停止回复。在捕获阶段监听，使即将被 Esc 关闭的弹层仍被视为打开。
  const onStopKey = React.useEffectEvent((event: KeyboardEvent) => {
    if (!isStopShortcut(event, document.querySelector(POPUP_SELECTOR) !== null)) return;
    event.preventDefault();
    stopReply();
  });
  React.useEffect(() => {
    if (!streaming) return;
    const listener = (event: KeyboardEvent) => onStopKey(event);
    window.addEventListener("keydown", listener, true);
    return () => window.removeEventListener("keydown", listener, true);
  }, [streaming]);

  const lastAssistant = messages.findLast((message) => message.role === "assistant");
  const modelName = (id: string) => models.find((candidate) => candidate.id === id)?.name ?? id;

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <header className="flex h-12 shrink-0 items-center gap-2 px-4 md:px-6">
        <h1 className="min-w-0 flex-1 truncate text-sm font-medium">{title || "新对话"}</h1>
        <ConversationSettings conversationId={conversation.id} value={settings} onSaved={setSettings} />
      </header>

      <div className="relative flex min-h-0 flex-1 flex-col">
      <div ref={scroller} className="min-h-0 flex-1 overflow-y-auto">
        <div className="mx-auto flex w-full max-w-3xl flex-col gap-6 px-4 pb-8 pt-2 sm:px-6">
          {messages.map((message, index) => {
            if (message.role === "user") {
              const storedId = storedQuestionId(messages, index);
              return (
                <UserMessage
                  key={message.id}
                  message={message}
                  canEdit={!streaming && storedId !== ""}
                  editing={editing?.id === message.id ? editing : null}
                  onStartEdit={() => setEditing({ id: message.id, draft: messageText(message), files: messageFiles(message) })}
                  onEditChange={(next) => setEditing(next)}
                  onCancelEdit={() => setEditing(null)}
                  onSubmitEdit={(text, files) => edit(message, storedId, text, files)}
                />
              );
            }
            return (
              <AssistantMessage
                key={message.id}
                message={message}
                modelName={message.metadata?.model ? modelName(message.metadata.model) : ""}
                streaming={streaming && message.id === messages.at(-1)?.id}
                interrupted={message.metadata?.status === "incomplete" || stopped.has(message.id)}
                canRegenerate={!streaming && message.id === lastAssistant?.id && messages.at(-1)?.id === message.id}
                onRegenerate={retry}
              />
            );
          })}
          {status === "submitted" && messages.at(-1)?.role === "user" ? <Thinking /> : null}
          {error ? (
            <div role="alert" className="flex items-start gap-2 rounded-xl border border-destructive/30 bg-destructive/5 px-4 py-3 text-sm">
              <TriangleAlertIcon className="mt-0.5 size-4 shrink-0 text-destructive" />
              <span className="flex-1">{error.message || errorMessage("")}</span>
              {!refused && messages.at(-1)?.role === "assistant" ? (
                <button type="button" onClick={retry} className="shrink-0 font-medium text-foreground underline-offset-2 hover:underline">
                  重试
                </button>
              ) : null}
            </div>
          ) : null}
        </div>
      </div>
      {!atBottom ? (
        <button type="button" onClick={scrollToBottom} aria-label="回到底部" title="回到底部"
          className="absolute bottom-3 left-1/2 z-10 inline-flex size-9 -translate-x-1/2 items-center justify-center rounded-full border bg-background text-muted-foreground shadow-md hover:text-foreground">
          <ArrowDownIcon className="size-4" />
        </button>
      ) : null}
      </div>

      <div className="shrink-0 px-4 pb-4 sm:px-6">
        <div className="mx-auto w-full max-w-3xl">
          <Composer
            ref={composer}
            models={models}
            modelsError={modelsError}
            conversationModel={conversation.model}
            onSubmit={submit}
            streaming={streaming}
            onStop={stopReply}
            placeholder="继续提问…"
            menuSide="top"
          />
        </div>
      </div>
    </div>
  );
}

const BOTTOM_SLACK_PX = 80;

/** useStickToBottom keeps the list scrolled to the newest content while the
 * reader is at the bottom, and leaves them alone once they scroll up;
 * atBottom tells whether to offer the way back, scrollToBottom takes it.
 *
 * useStickToBottom 在读者位于底部时让列表跟随最新内容滚动；读者向上滚动后不再打扰。
 * atBottom 表示是否需要提供「回到底部」，scrollToBottom 执行它。 */
function useStickToBottom(dependency: unknown) {
  const ref = React.useRef<HTMLDivElement>(null);
  const pinned = React.useRef(true);
  const [atBottom, setAtBottom] = React.useState(true);

  const measure = React.useCallback(() => {
    const element = ref.current;
    if (!element) return;
    const bottom = element.scrollHeight - element.scrollTop - element.clientHeight < BOTTOM_SLACK_PX;
    pinned.current = bottom;
    setAtBottom(bottom);
  }, []);

  React.useEffect(() => {
    const element = ref.current;
    if (!element) return;
    element.addEventListener("scroll", measure, { passive: true });
    return () => element.removeEventListener("scroll", measure);
  }, [measure]);

  React.useLayoutEffect(() => {
    const element = ref.current;
    if (!element) return;
    if (pinned.current) element.scrollTop = element.scrollHeight;
    // New content below the fold while scrolled up: offer the way back.
    // 向上翻看时下方出现新内容：提供回到底部。
    else measure();
  }, [dependency, measure]);

  const scrollToBottom = React.useCallback(() => {
    const element = ref.current;
    if (!element) return;
    pinned.current = true;
    setAtBottom(true);
    element.scrollTo({ top: element.scrollHeight, behavior: "smooth" });
  }, []);

  return { ref, atBottom, scrollToBottom };
}

const ACTIONS_REVEAL = "opacity-0 transition-opacity group-hover:opacity-100 focus-within:opacity-100 [@media(hover:none)]:opacity-100";

function UserMessage({
  message,
  canEdit,
  editing,
  onStartEdit,
  onEditChange,
  onCancelEdit,
  onSubmitEdit,
}: {
  message: StudioUIMessage;
  canEdit: boolean;
  /** editing is the edit in progress, or null when not editing. / editing 是进行中的编辑，未编辑时为 null。 */
  editing: EditDraft | null;
  onStartEdit: () => void;
  onEditChange: (next: EditDraft) => void;
  onCancelEdit: () => void;
  onSubmitEdit: (text: string, files: FilePart[]) => void;
}) {
  const text = messageText(message);
  const files = messageFiles(message);
  if (editing !== null) {
    return (
      <EditMessage original={text} originalFiles={files} editing={editing} canSend={canEdit}
        onChange={onEditChange} onCancel={onCancelEdit} onSubmit={onSubmitEdit} />
    );
  }
  return (
    <div className="group flex flex-col items-end gap-1">
      {files.length > 0 ? <AttachmentList files={files} /> : null}
      {text ? (
        <div className="max-w-[85%] whitespace-pre-wrap break-words rounded-2xl bg-muted px-4 py-2.5 text-[15px] leading-relaxed">
          {text}
        </div>
      ) : null}
      <div className={cn("flex items-center gap-1 text-muted-foreground", ACTIONS_REVEAL)}>
        {text ? <CopyButton text={text} /> : null}
        {canEdit ? (
          <button type="button" onClick={onStartEdit} aria-label="编辑" title="编辑"
            className="inline-flex size-7 items-center justify-center rounded-md hover:bg-muted hover:text-foreground">
            <PencilIcon className="size-3.5" />
          </button>
        ) : null}
      </div>
    </div>
  );
}

/** AttachmentList shows a user message's files: images as thumbnails that
 * open full size, other files as named chips that download. With onRemove,
 * each has a remove button (while editing).
 *
 * AttachmentList 展示用户消息的文件：图片为缩略图，点击打开原图；其他文件为带名称的标签，
 * 点击下载。传入 onRemove 时每个都有移除按钮（编辑时）。 */
function AttachmentList({ files, onRemove }: { files: FilePart[]; onRemove?: (url: string) => void }) {
  return (
    <ul className="flex max-w-[85%] flex-wrap justify-end gap-2" aria-label="附件">
      {files.map((file) => (
        <li key={file.url} className="relative">
          {file.mediaType.startsWith("image/") ? <ImageAttachment file={file} /> : (
            <a href={file.url} download={file.filename} title={file.filename}
              className="flex max-w-60 items-center gap-2 rounded-xl border bg-card px-3 py-2 text-sm hover:bg-muted">
              <FileTextIcon className="size-4 shrink-0 text-muted-foreground" />
              <span className="truncate">{file.filename || "附件"}</span>
            </a>
          )}
          {onRemove ? (
            <button type="button" onClick={() => onRemove(file.url)} aria-label={`移除 ${file.filename ?? "附件"}`}
              className="absolute -top-1.5 -right-1.5 inline-flex size-5 items-center justify-center rounded-full border bg-background text-muted-foreground shadow-sm hover:text-foreground">
              <XIcon className="size-3" />
            </button>
          ) : null}
        </li>
      ))}
    </ul>
  );
}

/** ImageAttachment is a thumbnail; once the file is gone (past the
 * retention) it says so instead of showing a broken image.
 * ImageAttachment 是缩略图；文件已不在（超过保留期）时如实说明，而不是显示破损的图片。 */
function ImageAttachment({ file }: { file: FilePart }) {
  const [failed, setFailed] = React.useState(false);
  if (failed) {
    return (
      <span title={file.filename} className="flex h-20 max-w-60 items-center gap-2 rounded-xl border bg-muted/50 px-3 text-xs text-muted-foreground">
        <ImageOffIcon className="size-4 shrink-0" />
        <span className="truncate">{file.filename || "图片"} 已过期</span>
      </span>
    );
  }
  return (
    <a href={file.url} target="_blank" rel="noopener noreferrer" title={file.filename} className="block overflow-hidden rounded-xl border bg-muted">
      {/* eslint-disable-next-line @next/next/no-img-element -- a private, authenticated file / 需鉴权的私有文件 */}
      <img src={file.url} alt={file.filename ?? "图片附件"} onError={() => setFailed(true)} loading="lazy"
        className="block h-28 max-w-56 object-cover" />
    </a>
  );
}

function EditMessage({
  original,
  originalFiles,
  editing,
  canSend,
  onChange,
  onCancel,
  onSubmit,
}: {
  original: string;
  originalFiles: FilePart[];
  editing: EditDraft;
  canSend: boolean;
  onChange: (next: EditDraft) => void;
  onCancel: () => void;
  onSubmit: (text: string, files: FilePart[]) => void;
}) {
  const inputRef = React.useRef<HTMLTextAreaElement>(null);
  const composing = React.useRef(false);
  const { draft, files } = editing;
  const changed = draft !== original || files.length !== originalFiles.length;
  const ready = canSend && (draft.trim() !== "" || files.length > 0) && changed;

  React.useEffect(() => {
    const input = inputRef.current;
    if (!input) return;
    input.focus();
    input.setSelectionRange(input.value.length, input.value.length);
  }, []);

  React.useLayoutEffect(() => {
    const input = inputRef.current;
    if (!input) return;
    input.style.height = "auto";
    input.style.height = `${Math.min(input.scrollHeight, 320)}px`;
  }, [draft]);

  return (
    <div className="ml-auto w-full max-w-[85%] rounded-2xl border bg-card p-3 shadow-sm focus-within:border-foreground/25">
      {files.length > 0 ? (
        <div className="mb-2 flex justify-end pt-1.5 pr-1.5">
          <AttachmentList files={files} onRemove={(url) => onChange({ ...editing, files: files.filter((file) => file.url !== url) })} />
        </div>
      ) : null}
      <textarea
        ref={inputRef}
        value={draft}
        aria-label="编辑消息"
        onChange={(event) => onChange({ ...editing, draft: event.target.value })}
        onCompositionStart={() => (composing.current = true)}
        onCompositionEnd={() => (composing.current = false)}
        onKeyDown={(event) => {
          if (event.key === "Escape") {
            event.preventDefault();
            onCancel();
          } else if (event.key === "Enter" && !event.shiftKey && !composing.current && !event.nativeEvent.isComposing) {
            event.preventDefault();
            if (ready) onSubmit(draft, files);
          }
        }}
        className="block w-full resize-none bg-transparent px-1 text-[15px] leading-relaxed outline-none"
      />
      <div className="mt-2 flex items-center justify-end gap-2">
        <span className="mr-auto text-xs text-muted-foreground">发送后，这条消息之后的对话将被替换</span>
        <button type="button" onClick={onCancel} className="h-8 rounded-lg px-3 text-sm hover:bg-muted">取消</button>
        <button type="button" onClick={() => onSubmit(draft, files)} disabled={!ready}
          className="h-8 rounded-lg bg-foreground px-3 text-sm font-medium text-background transition-opacity disabled:opacity-40">
          发送
        </button>
      </div>
    </div>
  );
}

function AssistantMessage({
  message,
  modelName,
  streaming,
  interrupted,
  canRegenerate,
  onRegenerate,
}: {
  message: StudioUIMessage;
  /** modelName is how the picker names the model that answered, or "". / modelName 是回答所用模型在选择器中的名称，或 ""。 */
  modelName: string;
  streaming: boolean;
  interrupted: boolean;
  canRegenerate: boolean;
  onRegenerate: () => void;
}) {
  const text = messageText(message);
  const reasoning = message.parts
    .filter((part) => part.type === "reasoning")
    .map((part) => part.text)
    .join("");
  const thinking = streaming && text === "";
  const failed = message.metadata?.status === "error";
  const usage = message.metadata?.usage;
  const tokens = usage && usage.promptTokens + usage.completionTokens > 0 ? usage : null;

  return (
    <div className="group flex gap-3">
      <BrandMark className="mt-1 size-6 shrink-0" />
      <div className="min-w-0 flex-1">
        {reasoning ? <Reasoning text={reasoning} active={thinking} /> : null}
        {text ? <Markdown text={text} /> : null}
        {!text && !reasoning && streaming ? <Dots /> : null}
        {failed && !text ? <p className="text-sm text-muted-foreground">{errorMessage(message.metadata?.errorCode ?? "upstream_error")}</p> : null}
        {!streaming ? (
          <div className="mt-2 flex items-center gap-1 text-muted-foreground">
            {interrupted ? <span className="mr-1 rounded bg-muted px-1.5 py-0.5 text-xs">已中断</span> : null}
            {text ? <CopyButton text={text} /> : null}
            {canRegenerate ? (
              <button type="button" onClick={onRegenerate} aria-label="重新生成" title="重新生成"
                className="inline-flex size-7 items-center justify-center rounded-md hover:bg-muted hover:text-foreground">
                <RotateCcwIcon className="size-3.5" />
              </button>
            ) : null}
            {modelName || tokens ? (
              <span className="ml-1 min-w-0 truncate text-xs"
                title={tokens ? `输入 ${tokens.promptTokens.toLocaleString()} tokens，输出 ${tokens.completionTokens.toLocaleString()} tokens` : undefined}>
                {modelName}
                {modelName && tokens ? " · " : ""}
                {tokens ? `${formatTokens(tokens.promptTokens)} 输入 / ${formatTokens(tokens.completionTokens)} 输出` : ""}
              </span>
            ) : null}
          </div>
        ) : null}
      </div>
    </div>
  );
}

/** Reasoning shows the model's thinking: open while it streams, folded
 * away once the answer starts (unless the reader toggled it), then labelled
 * with how long it took. Stored history has no timing, so it just says
 * 「思考过程」.
 *
 * Reasoning 展示模型的思考：流式进行时展开，回答开始后自动收起（读者手动切换过则保持），
 * 并标注用时。已存储的历史没有计时，只显示「思考过程」。 */
function Reasoning({ text, active }: { text: string; active: boolean }) {
  const [toggled, setToggled] = React.useState<boolean | null>(null);
  const [took, setTook] = React.useState<number | null>(null);
  const startedAt = React.useRef<number | null>(null);
  const bodyRef = React.useRef<HTMLDivElement>(null);
  const open = toggled ?? active;

  React.useEffect(() => {
    if (active) {
      startedAt.current ??= performance.now();
      return;
    }
    const started = startedAt.current;
    if (started === null) return;
    startedAt.current = null;
    const elapsed = performance.now() - started;
    // Reported after the frame, not synchronously inside the effect.
    // 在下一帧报告用时，而不是在 effect 中同步更新状态。
    const frame = requestAnimationFrame(() => setTook(elapsed));
    return () => cancelAnimationFrame(frame);
  }, [active]);

  // Follow the newest thinking while it streams.
  // 流式进行时跟随最新的思考内容。
  React.useLayoutEffect(() => {
    const body = bodyRef.current;
    if (body && active) body.scrollTop = body.scrollHeight;
  }, [text, active]);

  return (
    <div className="mb-3">
      <button type="button" onClick={() => setToggled(!open)} aria-expanded={open}
        className="inline-flex items-center gap-1.5 text-sm text-muted-foreground hover:text-foreground">
        <BrainIcon className={cn("size-4", active && "animate-pulse")} />
        {active ? "思考中…" : took !== null ? thinkingLabel(took) : "思考过程"}
        <ChevronRightIcon className={cn("size-3.5 transition-transform", open && "rotate-90")} />
      </button>
      {open ? (
        <div ref={bodyRef}
          className={cn("mt-2 whitespace-pre-wrap border-l-2 pl-3 text-sm leading-relaxed text-muted-foreground", active && "max-h-48 overflow-y-auto")}>
          {text}
        </div>
      ) : null}
    </div>
  );
}

function Thinking() {
  return (
    <div className="flex gap-3">
      <BrandMark className="mt-1 size-6 shrink-0" />
      <Dots />
    </div>
  );
}

function Dots() {
  return (
    <span className="mt-2.5 inline-flex gap-1" aria-label="正在生成">
      {[0, 150, 300].map((delay) => (
        <span key={delay} className="size-1.5 animate-bounce rounded-full bg-muted-foreground/60" style={{ animationDelay: `${delay}ms` }} />
      ))}
    </span>
  );
}

/** outgoing is what useChat's sendMessage takes for a message of text and
 * uploaded files; a message may be files alone.
 * outgoing 是 useChat 的 sendMessage 对一条由文字与已上传文件构成的消息所接受的参数；
 * 一条消息可以只有文件。 */
function outgoing(text: string, files: FilePart[]): { text: string; files?: FilePart[] } | { files: FilePart[] } {
  if (files.length === 0) return { text };
  return text.trim() === "" ? { files } : { text, files };
}
