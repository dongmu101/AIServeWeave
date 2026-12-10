"use client";

import { sendToSignIn } from "@/components/studio/session-expired";
import { errorMessage } from "@/lib/studio/contract";
import { attachmentPart, parseAttachment } from "@/lib/studio/conversations";

export type AttachmentFilePart = ReturnType<typeof attachmentPart>;

/** UploadError carries the fixed wording for a failed upload.
 * UploadError 携带上传失败的固定文案。 */
export class UploadError extends Error {}

/**
 * uploadAttachments uploads files to a conversation one after another, in
 * order, and returns them as the message's file parts. The first failure
 * stops the rest and throws UploadError with Studio's wording; files
 * already uploaded stay until the retention removes them. A lapsed session
 * goes to sign-in.
 *
 * uploadAttachments 按顺序逐个把文件上传到对话，并以消息文件片段的形式返回。第一次失败
 * 即停止其余上传，并抛出带 Studio 文案的 UploadError；已上传的文件保留到保留期清理。会话
 * 失效时跳转登录。
 */
export async function uploadAttachments(conversationId: string, files: File[], returnTo: string): Promise<AttachmentFilePart[]> {
  const parts: AttachmentFilePart[] = [];
  for (const file of files) {
    const form = new FormData();
    form.append("file", file, file.name);
    let response: Response;
    try {
      response = await fetch(`/api/studio/conversations/${conversationId}/attachments`, { method: "POST", body: form });
    } catch {
      throw new UploadError("网络连接失败，附件没有上传成功，请稍后重试。");
    }
    if (response.status === 401) {
      sendToSignIn(returnTo);
      throw new UploadError(errorMessage("unauthorized"));
    }
    const body: unknown = await response.json().catch(() => null);
    if (!response.ok) {
      // The BFF answers a failure as {error: code}.
      // BFF 以 {error: code} 回答失败。
      const code = (body as { error?: unknown } | null)?.error;
      throw new UploadError(`「${file.name}」上传失败：${errorMessage(typeof code === "string" ? code : "")}`);
    }
    try {
      parts.push(attachmentPart(conversationId, parseAttachment(body)));
    } catch {
      throw new UploadError(errorMessage("upstream_contract"));
    }
  }
  return parts;
}
