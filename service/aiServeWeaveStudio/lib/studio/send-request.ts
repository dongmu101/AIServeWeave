import { messageAttachments, messageText } from "./conversations.ts";
import { isReasoningEffort, readEffort, type ReasoningEffort } from "./reasoning-effort.ts";

/**
 * The body of a send, built in the browser from what useChat hands the
 * transport, and checked again on the Studio server before it is forwarded.
 * Only the newest message travels: the server holds the history.
 *
 * 发送请求体：在浏览器中依据 useChat 交给 transport 的内容构造，在 Studio 服务端转发前
 * 再校验一次。只发送最新一条消息，历史由服务端保存。
 */

// At four UTF-8 bytes a character this stays under the control plane's 128 KiB.
// 按每字符四个 UTF-8 字节计，也不超过控制面的 128 KiB 上限。
export const MAX_MESSAGE_CHARS = 32_000;

/** replace_from_message_id sends content in place of that stored user
 * message, dropping it and everything after it (an edit of an earlier
 * question).
 * replace_from_message_id 让 content 替换那条已存储的用户消息，并丢弃它及其后的所有消息
 * （即编辑之前的提问）。 */
/** attachments names files already uploaded to the conversation; with any,
 * content may be empty.
 * attachments 列出已上传到对话的文件；有附件时 content 可以为空。 */
/** reasoning_effort is how hard the model thinks for this turn; left out, the
 * model's own default applies.
 * reasoning_effort 是本轮的思考强度；省略时沿用模型默认。 */
export type SendBody = (
  | { content: string; model: string; replace_from_message_id?: string; attachments?: AttachmentRef[] }
  | { regenerate: true; model: string }
) & { reasoning_effort?: ReasoningEffort };

export interface AttachmentRef {
  id: string;
  name: string;
}

/** MAX_SEND_ATTACHMENTS matches the Gateway's and control plane's bound.
 * MAX_SEND_ATTACHMENTS 与 Gateway、控制面的上限一致。 */
export const MAX_SEND_ATTACHMENTS = 10;

// An attachment id as the Gateway mints it: "satt_" and at most 40 characters.
// Gateway 铸造的附件 id：以 "satt_" 开头，至多 40 个字符。
const ATTACHMENT_ID = /^satt_[A-Za-z0-9_-]{1,35}$/;
const MAX_ATTACHMENT_NAME = 255;

// A stored message id as the Gateway issues it: "msg_" and at most 40 characters.
// Gateway 签发的已存储消息 id：以 "msg_" 开头，至多 40 个字符。
const MESSAGE_ID = /^msg_[A-Za-z0-9_-]{1,36}$/;

/** buildSendBody turns a useChat request into a send body. replaceFrom is
 * the stored id of the user message an edit replaces.
 * buildSendBody 把 useChat 的请求转换为发送请求体。replaceFrom 是编辑所替换的用户消息的
 * 已存储 id。 */
export function buildSendBody(input: {
  trigger: "submit-message" | "regenerate-message";
  messages: Array<{ role: string; parts: Array<{ type: string; text?: string; url?: string; filename?: string }> }>;
  model: string;
  effort?: string;
  replaceFrom?: string;
}): SendBody {
  const effort = readEffort(input.effort);
  const thinking = effort ? { reasoning_effort: effort } : {};
  if (input.trigger === "regenerate-message") return { regenerate: true, model: input.model, ...thinking };
  const last = input.messages.at(-1);
  const isUser = last !== undefined && last.role === "user";
  const body: SendBody = { content: isUser ? messageText(last) : "", model: input.model, ...thinking };
  if (input.replaceFrom) body.replace_from_message_id = input.replaceFrom;
  const attachments = isUser ? messageAttachments(last) : [];
  if (attachments.length > 0) body.attachments = attachments;
  return body;
}

function parseAttachmentRefs(value: unknown): AttachmentRef[] | null {
  if (!Array.isArray(value) || value.length === 0 || value.length > MAX_SEND_ATTACHMENTS) return null;
  const out: AttachmentRef[] = [];
  const seen = new Set<string>();
  for (const item of value) {
    if (typeof item !== "object" || item === null || Array.isArray(item)) return null;
    const ref = item as Record<string, unknown>;
    if (Object.keys(ref).sort().join(",") !== "id,name") return null;
    const { id, name } = ref;
    if (typeof id !== "string" || !ATTACHMENT_ID.test(id) || seen.has(id)) return null;
    if (typeof name !== "string" || name.trim() === "" || [...name].length > MAX_ATTACHMENT_NAME) return null;
    seen.add(id);
    out.push({ id, name });
  }
  return out;
}

/** parseSendBody validates a send body, returning null when it is not one.
 * parseSendBody 校验发送请求体，不合法时返回 null。 */
export function parseSendBody(value: unknown): SendBody | null {
  if (typeof value !== "object" || value === null || Array.isArray(value)) return null;
  const source = value as Record<string, unknown>;
  const model = source.model;
  if (typeof model !== "string" || model === "" || model.length > 128) return null;
  const effort = source.reasoning_effort;
  if (effort !== undefined && !isReasoningEffort(effort)) return null;
  const thinking = effort ? { reasoning_effort: effort } : {};
  const keys = Object.keys(source).filter((key) => key !== "reasoning_effort").sort().join(",");
  if (source.regenerate === true && keys === "model,regenerate") return { regenerate: true, model, ...thinking };
  const content = source.content;
  if (typeof content !== "string" || content.length > MAX_MESSAGE_CHARS) return null;
  const allowed = new Set(["content", "model", "replace_from_message_id", "attachments", "reasoning_effort"]);
  if (!Object.keys(source).every((key) => allowed.has(key))) return null;
  const body: SendBody = { content, model, ...thinking };
  if ("replace_from_message_id" in source) {
    const replaceFrom = source.replace_from_message_id;
    if (typeof replaceFrom !== "string" || !MESSAGE_ID.test(replaceFrom)) return null;
    body.replace_from_message_id = replaceFrom;
  }
  if ("attachments" in source) {
    const attachments = parseAttachmentRefs(source.attachments);
    if (!attachments) return null;
    body.attachments = attachments;
  }
  // A message is its text, its files, or both.
  // 一条消息由文字、文件或两者构成。
  if (content.trim() === "" && !body.attachments) return null;
  return body;
}
