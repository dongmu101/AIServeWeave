"use client";

import * as React from "react";
import { useRouter } from "next/navigation";
import { CodeIcon, LightbulbIcon, ListChecksIcon, PenLineIcon } from "lucide-react";
import { toast } from "sonner";

import { Composer, type ComposerHandle } from "@/components/studio/composer";
import { holdFirstMessage } from "@/components/studio/first-message";
import { sendToSignIn } from "@/components/studio/session-expired";
import { errorMessage, type StudioModel } from "@/lib/studio/contract";
import { parseConversation } from "@/lib/studio/conversations";

/** Starting points under the home composer. A card fills the input rather
 * than sending, so the prompt can be adjusted first; the ones ending in a
 * blank line wait for the reader's own text.
 * 首页输入框下方的起手示例。点击卡片只填入输入框、不直接发送，便于先修改；以空行结尾的
 * 示例等待读者贴入自己的内容。 */
const EXAMPLES = [
  { icon: CodeIcon, label: "写代码", prompt: "用 Go 写一个带超时与指数退避重试的 HTTP 客户端，并附上单元测试。" },
  { icon: LightbulbIcon, label: "解释概念", prompt: "用通俗的语言解释什么是向量数据库，并举一个实际的使用场景。" },
  { icon: PenLineIcon, label: "润色文字", prompt: "帮我润色下面这段话，使它更简洁、专业，并说明改了哪些地方：\n\n" },
  { icon: ListChecksIcon, label: "整理纪要", prompt: "把下面的会议记录整理成要点与待办事项（含负责人和截止时间）：\n\n" },
] as const;

/**
 * NewConversation is the home page composer: the first send creates the
 * conversation, hands the message to its page, and goes there. Example cards
 * below it fill the input.
 *
 * NewConversation 是首页的输入框：首次发送时创建对话，把消息交给对话页，然后跳转过去。
 * 下方的示例卡片可填入输入框。
 */
export function NewConversation({ models, modelsError }: { models: StudioModel[]; modelsError: string }) {
  const router = useRouter();
  const composer = React.useRef<ComposerHandle>(null);

  async function start(text: string, model: string): Promise<boolean> {
    let response: Response;
    try {
      response = await fetch("/api/studio/conversations", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ model }),
      });
    } catch {
      toast.error("网络连接失败，请稍后重试。");
      return false;
    }
    if (response.status === 401) {
      sendToSignIn("/");
      return false;
    }
    if (!response.ok) {
      const body = (await response.json().catch(() => ({}))) as { error?: string };
      toast.error(errorMessage(body.error ?? ""));
      return false;
    }
    let id: string;
    try {
      id = parseConversation(await response.json()).id;
    } catch {
      toast.error(errorMessage("upstream_contract"));
      return false;
    }
    holdFirstMessage(id, text, model);
    router.push(`/c/${id}`);
    return true;
  }

  return (
    <div className="flex w-full flex-col gap-6">
      <Composer ref={composer} models={models} modelsError={modelsError} onSubmit={start} />
      <ul className="grid grid-cols-2 gap-2 sm:grid-cols-4" aria-label="示例">
        {EXAMPLES.map(({ icon: Icon, label, prompt }) => (
          <li key={label}>
            <button type="button" onClick={() => composer.current?.fill(prompt)} title={prompt.trim()}
              className="flex h-full w-full items-center gap-2 rounded-xl border px-3 py-2.5 text-left text-sm text-muted-foreground transition-colors hover:bg-muted hover:text-foreground">
              <Icon className="size-4 shrink-0 text-brand" />
              <span className="truncate">{label}</span>
            </button>
          </li>
        ))}
      </ul>
    </div>
  );
}
