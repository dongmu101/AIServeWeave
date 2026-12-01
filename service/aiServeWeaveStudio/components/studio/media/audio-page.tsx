import { AudioLinesIcon, RotateCcwIcon } from "lucide-react";

import { Field, fieldClass } from "@/components/studio/media/parts";
import { EmptyResult } from "@/components/studio/media/results";
import { MediaFrame, Tabs } from "@/components/studio/media/workspace";
import { Button } from "@/components/ui/button";

/** AudioPage is the shape of audio generation to come: the Gateway has none
 * yet, so every control is disabled.
 * AudioPage 是将来音频生成的样子：Gateway 还没有这项能力，因此全部控件都是禁用的。 */
export function AudioPage() {
  return (
    <MediaFrame
      heading="音频"
      subtitle="用提示词与歌词生成音乐"
      note="音频生成上线后，文件按部署的保留期保存（默认 30 天）。"
      form={
        <>
          <p role="status" className="flex items-center gap-2 rounded-lg bg-amber-500/10 px-3 py-2 text-sm text-amber-700 dark:text-amber-300">
            <AudioLinesIcon className="size-4 shrink-0" />
            音频生成即将上线，暂时不能使用。
          </p>
          <Field label="生成模式"><select disabled className={fieldClass}><option>生成</option></select></Field>
          <Field label="模型版本"><select disabled className={fieldClass}><option>尚未接入</option></select></Field>
          <Field label="标题"><input disabled className={fieldClass} placeholder="歌曲标题" /></Field>
          <Field label="提示词" hint="0 / 2000"><textarea disabled rows={4} className={fieldClass} placeholder="例如：轻快的流行乐，钢琴伴奏" /></Field>
          <Field label="歌词" hint="0 / 3000"><textarea disabled rows={6} className={fieldClass} placeholder="[Verse] …" /></Field>
          <Field label="BPM"><input disabled className={fieldClass} placeholder="自动" /></Field>
        </>
      }
      footer={
        <>
          <Button variant="outline" disabled aria-label="重置参数" className="h-11 w-14"><RotateCcwIcon /></Button>
          <Button disabled className="h-11 flex-1">即将上线</Button>
        </>
      }
      tabs={<Tabs value="result" disabled />}
    >
      <EmptyResult title="暂无生成的音乐" text="生成的音乐会显示在这里" />
    </MediaFrame>
  );
}
