import type { UIMessage } from "ai";

import { ContractError } from "./contract.ts";

/**
 * Parsers for the Gateway's conversation JSON, and the conversion of stored
 * messages into the AI SDK's UIMessage. Like contract.ts, a shape that is not
 * recognised throws ContractError instead of rendering as empty.
 *
 * Gateway 对话 JSON 的解析器，以及把已存储消息转换为 AI SDK 的 UIMessage。与
 * contract.ts 一样，无法识别的形状抛出 ContractError，而不是渲染成空数据。
 */

export interface Conversation {
  id: string;
  title: string;
  model: string;
  systemPrompt: string;
  updatedAt: string;
}

export interface ConversationPage {
  conversations: Conversation[];
  next: string;
}

export type MessageStatus = "complete" | "incomplete" | "error";

/** StoredAttachment is one file of a user message. / StoredAttachment 是用户消息的一个文件。 */
export interface StoredAttachment {
  id: string;
  name: string;
  contentType: string;
  size: number;
  kind: string;
}

export interface StoredMessage {
  id: string;
  role: "user" | "assistant";
  content: string;
  attachments: StoredAttachment[];
  reasoning: string;
  status: MessageStatus;
  model: string;
  usage: { promptTokens: number; completionTokens: number } | null;
  errorCode: string;
}

/** StudioMetadata rides on each UIMessage: what the stored message, or the
 * stream's finish, says about it.
 *
 * StudioMetadata 附在每条 UIMessage 上：已存储的消息或流的结束帧对它的描述。 */
export interface StudioMetadata {
  status?: MessageStatus;
  model?: string;
  usage?: { promptTokens: number; completionTokens: number };
  errorCode?: string;
  title?: string;
  /** questionId is the stored id of the user message a streamed reply
   * answers; the browser only knows its own id for that message.
   * questionId 是流式回复所回答的那条用户消息的已存储 id；浏览器只知道自己给它的 id。 */
  questionId?: string;
}

export type StudioUIMessage = UIMessage<StudioMetadata>;

function fail(): never {
  throw new ContractError();
}

function record(value: unknown): Record<string, unknown> {
  if (typeof value !== "object" || value === null || Array.isArray(value)) fail();
  return value as Record<string, unknown>;
}

function str(source: Record<string, unknown>, key: string, required = false): string {
  const value = source[key];
  if (value === undefined && !required) return "";
  if (typeof value !== "string" || (required && value === "")) fail();
  return value;
}

function count(value: unknown): number {
  return typeof value === "number" && Number.isFinite(value) && value >= 0 ? value : 0;
}

/** parseConversation reads one conversation object.
 * parseConversation 读取一个对话对象。 */
export function parseConversation(value: unknown): Conversation {
  const source = record(value);
  return {
    id: str(source, "id", true),
    title: str(source, "title"),
    model: str(source, "model"),
    systemPrompt: str(source, "system_prompt"),
    updatedAt: str(source, "updated_at"),
  };
}

/** parseConversationPage reads GET /studio/v1/conversations.
 * parseConversationPage 读取 GET /studio/v1/conversations。 */
export function parseConversationPage(value: unknown): ConversationPage {
  const source = record(value);
  const data = source.data ?? [];
  if (!Array.isArray(data)) fail();
  return { conversations: data.map(parseConversation), next: str(source, "next") };
}

/** parseAttachment reads one attachment description, as a message lists it
 * or the upload answers it.
 * parseAttachment 读取一个附件描述，即消息所列或上传应答的内容。 */
export function parseAttachment(value: unknown): StoredAttachment {
  const source = record(value);
  return {
    id: str(source, "id", true),
    name: str(source, "name", true),
    contentType: str(source, "content_type"),
    size: count(source.size),
    kind: str(source, "kind"),
  };
}

/** parseMessage reads one stored message.
 * parseMessage 读取一条已存储的消息。 */
export function parseMessage(value: unknown): StoredMessage {
  const source = record(value);
  const role = str(source, "role", true);
  if (role !== "user" && role !== "assistant") fail();
  const status = str(source, "status", true);
  if (status !== "complete" && status !== "incomplete" && status !== "error") fail();
  const usage = source.usage === undefined || source.usage === null ? null : record(source.usage);
  return {
    id: str(source, "id", true),
    role,
    content: str(source, "content"),
    attachments: source.attachments === undefined || source.attachments === null
      ? []
      : Array.isArray(source.attachments) ? source.attachments.map(parseAttachment) : fail(),
    reasoning: str(source, "reasoning"),
    status,
    model: str(source, "model"),
    usage: usage ? { promptTokens: count(usage.prompt_tokens), completionTokens: count(usage.completion_tokens) } : null,
    errorCode: str(source, "error_code"),
  };
}

/** parseMessages reads GET /studio/v1/conversations/{id}/messages.
 * parseMessages 读取 GET /studio/v1/conversations/{id}/messages。 */
export function parseMessages(value: unknown): StoredMessage[] {
  const data = record(value).data ?? [];
  if (!Array.isArray(data)) fail();
  return data.map(parseMessage);
}

/** toUIMessages converts stored messages into the messages useChat starts
 * from. Reasoning comes before the answer, as it streamed; a user message's
 * files come before its text, each a file part served from
 * conversationId's attachment route.
 *
 * toUIMessages 把已存储的消息转换为 useChat 的初始消息。思考过程位于回答之前，与流式时
 * 的顺序一致；用户消息的文件位于文字之前，每个都是由 conversationId 的附件路由提供的文件
 * 片段。 */
export function toUIMessages(messages: StoredMessage[], conversationId: string): StudioUIMessage[] {
  return messages.map((message) => {
    const parts: StudioUIMessage["parts"] = message.attachments.map((attachment) => attachmentPart(conversationId, attachment));
    if (message.reasoning) parts.push({ type: "reasoning", text: message.reasoning, state: "done" });
    if (message.content) parts.push({ type: "text", text: message.content, state: "done" });
    const metadata: StudioMetadata = { status: message.status };
    if (message.model) metadata.model = message.model;
    if (message.usage) metadata.usage = message.usage;
    if (message.errorCode) metadata.errorCode = message.errorCode;
    return { id: message.id, role: message.role, parts, metadata };
  });
}

/** messageText is the plain text of a UIMessage's text parts.
 * messageText 是 UIMessage 中文本部分的纯文本。 */
export function messageText(message: { parts: Array<{ type: string; text?: string }> }): string {
  return message.parts
    .filter((part) => part.type === "text")
    .map((part) => part.text ?? "")
    .join("");
}

/** storedQuestionId is the stored id of the user message at index, which an
 * edit replaces from, or "" while it has none yet. A message read from
 * history carries its stored id (and a status); one sent from this tab
 * learns it from the reply that answers it.
 *
 * storedQuestionId 是 index 处用户消息的已存储 id（编辑从它开始替换），尚无时为 ""。从
 * 历史读出的消息带着已存储 id（以及状态）；本标签页发出的消息从回答它的回复得知。 */
export function storedQuestionId(messages: StudioUIMessage[], index: number): string {
  const message = messages[index];
  if (!message || message.role !== "user") return "";
  const reply = messages[index + 1];
  if (reply?.role === "assistant" && reply.metadata?.questionId) return reply.metadata.questionId;
  return message.metadata?.status ? message.id : "";
}

/** formatTokens shortens a token count for the reply footer: 856, 1.2k, 3.4M.
 * formatTokens 为回复底栏缩写 token 数：856、1.2k、3.4M。 */
export function formatTokens(count: number): string {
  const short = (value: number, unit: string) => `${Number(value.toFixed(1))}${unit}`;
  if (count < 1000) return String(Math.round(count));
  if (count < 999_950) return short(count / 1000, "k");
  return short(count / 1_000_000, "M");
}

/** SYSTEM_PROMPT_MAX_BYTES is the control plane's bound on a conversation's
 * system prompt, in UTF-8 bytes.
 * SYSTEM_PROMPT_MAX_BYTES 是控制面对对话系统提示词的上限，按 UTF-8 字节计。 */
export const SYSTEM_PROMPT_MAX_BYTES = 16 * 1024;

/** thinkingLabel names a finished thinking phase by how long it took, in
 * whole seconds (at least 1): "思考了 8 秒", "思考了 1 分 5 秒".
 * thinkingLabel 按用时描述已结束的思考阶段，取整秒（至少 1 秒）：「思考了 8 秒」「思考了 1 分 5 秒」。 */
export function thinkingLabel(ms: number): string {
  const total = Math.max(1, Math.round(Number.isFinite(ms) ? ms / 1000 : 0));
  const minutes = Math.floor(total / 60);
  const seconds = total % 60;
  if (minutes === 0) return `思考了 ${seconds} 秒`;
  return seconds === 0 ? `思考了 ${minutes} 分` : `思考了 ${minutes} 分 ${seconds} 秒`;
}

/** attachmentUrl is where the browser reads an attachment: Studio's own
 * route, with the name for the download.
 * attachmentUrl 是浏览器读取附件的地址：Studio 自己的路由，带上下载用的文件名。 */
export function attachmentUrl(conversationId: string, attachmentId: string, name: string): string {
  return `/api/studio/conversations/${conversationId}/attachments/${attachmentId}?name=${encodeURIComponent(name)}`;
}

/** attachmentPart is an attachment as a UIMessage file part.
 * attachmentPart 是以 UIMessage 文件片段表示的附件。 */
export function attachmentPart(conversationId: string, attachment: StoredAttachment): { type: "file"; mediaType: string; filename: string; url: string } {
  return {
    type: "file",
    mediaType: attachment.contentType || "application/octet-stream",
    filename: attachment.name,
    url: attachmentUrl(conversationId, attachment.id, attachment.name),
  };
}

const ATTACHMENT_URL = /^\/api\/studio\/conversations\/cnv_[A-Za-z0-9_-]{1,36}\/attachments\/(satt_[A-Za-z0-9_-]{1,35})(?:\?|$)/;

/** messageAttachments lists a message's uploaded files as the send body
 * names them: id and name. File parts that are not Studio attachments are
 * skipped.
 * messageAttachments 按发送请求体的写法列出消息中已上传的文件：id 与名称。不是 Studio
 * 附件的文件片段会被跳过。 */
export function messageAttachments(message: { parts: Array<{ type: string; url?: string; filename?: string }> }): Array<{ id: string; name: string }> {
  const out: Array<{ id: string; name: string }> = [];
  for (const part of message.parts) {
    if (part.type !== "file" || !part.url) continue;
    const match = ATTACHMENT_URL.exec(part.url);
    if (match) out.push({ id: match[1], name: part.filename || match[1] });
  }
  return out;
}
