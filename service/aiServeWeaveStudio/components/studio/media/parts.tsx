"use client";

import * as React from "react";
import { CheckIcon, ChevronDownIcon, ImageIcon, LinkIcon, XIcon } from "lucide-react";
import { cn } from "cn";

import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { artifactURL } from "@/lib/studio/artifacts";
import { isReferenceLink } from "@/lib/studio/flows";
import type { Slot } from "@/lib/studio/media";

/** The controls the media forms are made of. / 媒体表单所用的控件。 */

export const fieldClass =
  "w-full min-w-0 rounded-lg border border-input bg-background px-3 py-2 text-sm outline-none transition-colors placeholder:text-muted-foreground focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50 disabled:cursor-not-allowed disabled:opacity-60 aria-invalid:border-destructive";

export function Field({ label, hint, error, children }: { label: string; hint?: string; error?: string; children: React.ReactNode }) {
  return (
    <label className="grid gap-1.5 text-sm">
      <span className="font-medium">{label}</span>
      {children}
      {error ? <span role="alert" className="text-xs text-destructive">{error}</span> : hint ? <span className="text-xs text-muted-foreground">{hint}</span> : null}
    </label>
  );
}

export function Checkbox({ label, checked, onChange }: { label: string; checked: boolean; onChange: (checked: boolean) => void }) {
  return (
    <label className="flex items-center gap-2.5 text-sm font-medium">
      <input type="checkbox" className="size-4 accent-foreground" checked={checked} onChange={(event) => onChange(event.target.checked)} />
      {label}
    </label>
  );
}

export function Segmented<T extends string>({ label, value, options, onChange }: { label: string; value: T; options: { value: T; label: string }[]; onChange: (value: T) => void }) {
  return (
    <div role="group" aria-label={label} className="inline-flex shrink-0 rounded-lg border bg-background p-0.5">
      {options.map((option) => (
        <button key={option.value} type="button" aria-pressed={option.value === value} onClick={() => onChange(option.value)}
          className={cn("h-8 rounded-md px-3.5 text-sm", option.value === value ? "bg-muted font-medium" : "text-muted-foreground hover:text-foreground")}>
          {option.label}
        </button>
      ))}
    </div>
  );
}

export interface PickerModel {
  id: string;
  name: string;
  detail: string;
}

/** ModelPicker is the model card; its menu lists the models.
 * ModelPicker 是模型卡片，菜单中列出模型。 */
export function ModelPicker({ value, models, icon, onChange }: { value: string; models: PickerModel[]; icon: React.ReactNode; onChange: (id: string) => void }) {
  const current = models.find((model) => model.id === value);
  const name = current?.name ?? (value || "请选择模型");
  const detail = current?.detail ?? (value ? "不在模型列表中" : models.length === 0 ? "没有可选的模型" : "");
  return (
    <DropdownMenu>
      <DropdownMenuTrigger disabled={models.length === 0} aria-label={`模型：${name}`}
        className="flex w-full items-center gap-3 rounded-xl border bg-background p-3 text-left outline-none hover:bg-muted/50 focus-visible:ring-3 focus-visible:ring-ring/50 disabled:cursor-not-allowed">
        <span className="inline-flex size-10 shrink-0 items-center justify-center rounded-lg bg-foreground text-background [&_svg]:size-5">{icon}</span>
        <span className="min-w-0 flex-1">
          <span className="block truncate font-medium">{name}</span>
          {detail ? <span className="block truncate text-xs text-muted-foreground">{detail}</span> : null}
        </span>
        <ChevronDownIcon className="size-4 shrink-0 text-muted-foreground" />
      </DropdownMenuTrigger>
      <DropdownMenuContent>
        {models.map((model) => (
          <DropdownMenuItem key={model.id} onClick={() => onChange(model.id)}>
            <span className="min-w-0 flex-1">
              <span className="block truncate">{model.name}</span>
              {model.detail ? <span className="block truncate text-xs text-muted-foreground">{model.detail}</span> : null}
            </span>
            {model.id === value ? <CheckIcon /> : null}
          </DropdownMenuItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

const thumbClass = "size-10 rounded-md border object-cover";

/** FileThumb shows a file that has not been uploaded yet.
 * FileThumb 展示尚未上传的文件。 */
function FileThumb({ file }: { file: File }) {
  const show = React.useCallback((el: HTMLImageElement | null) => {
    if (!el) return;
    const url = URL.createObjectURL(file);
    el.src = url;
    return () => URL.revokeObjectURL(url);
  }, [file]);
  // eslint-disable-next-line @next/next/no-img-element -- a local object URL
  return <img ref={show} alt="" className={thumbClass} />;
}

/** SlotRow is one image of a video: choose, replace or remove it.
 * SlotRow 是视频的一张图片：选择、替换或移除。 */
export function SlotRow({ label, slot, error, disabled, multiple, onPick, onRemove }: {
  label: string;
  slot: Slot | null;
  error?: string;
  disabled?: boolean;
  multiple?: boolean;
  onPick: (files: File[]) => void;
  onRemove?: () => void;
}) {
  const input = React.useRef<HTMLInputElement>(null);
  const name = slot === null ? "添加图片" : slot.kind === "upload" ? slot.file.name : slot.filename || "历史图片";
  const reused = slot?.kind === "reuse" ? artifactURL(slot.runId, slot.artifactId) : "";
  return (
    <div className="grid gap-1">
      <div className={cn("flex items-center gap-3 rounded-lg border bg-background p-2", error && "border-destructive", disabled && "opacity-50")}>
        {slot?.kind === "upload" ? <FileThumb file={slot.file} /> : reused ? (
          // eslint-disable-next-line @next/next/no-img-element -- bytes stream through the BFF route
          <img src={reused} alt="" className={thumbClass} />
        ) : (
          <span className="inline-flex size-10 items-center justify-center rounded-md bg-muted text-muted-foreground"><ImageIcon className="size-4" /></span>
        )}
        <span className="min-w-0 flex-1 truncate text-sm text-muted-foreground" title={name}>{name}</span>
        {slot && onRemove ? (
          <button type="button" aria-label={`移除${label}`} onClick={onRemove} className="inline-flex size-8 items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground">
            <XIcon className="size-4" />
          </button>
        ) : null}
        <button type="button" disabled={disabled} aria-label={`选择${label}`} onClick={() => input.current?.click()}
          className="h-8 shrink-0 rounded-md border px-3 text-sm hover:bg-muted disabled:cursor-not-allowed">
          {slot ? "替换" : "选择"}
        </button>
        <input ref={input} type="file" accept="image/*" multiple={multiple} className="hidden" onChange={(event) => {
          const files = [...(event.target.files ?? [])];
          event.target.value = "";
          if (files.length > 0) onPick(files);
        }} />
      </div>
      {error ? <span role="alert" className="text-xs text-destructive">{error}</span> : null}
    </div>
  );
}

/** LinkList holds links a video is given, http(s) URLs or Ark asset:// ids
 * that Ark fetches itself: add (several at once, separated by spaces or new
 * lines) or remove them. room is how many more may be added.
 * LinkList 管理视频收到的链接（由方舟自行获取的 http(s) URL 或方舟 asset:// id）：添加
 * （可一次粘贴多个，以空格或换行分隔）或移除。room 是还能添加的数量。 */
export function LinkList({ label, icon, placeholder, links, room, error, onChange }: {
  label: string;
  icon?: React.ReactNode;
  placeholder?: string;
  links: string[];
  room: number;
  error?: string;
  onChange: (links: string[]) => void;
}) {
  const [draft, setDraft] = React.useState("");
  const [problem, setProblem] = React.useState("");
  const add = () => {
    const given = draft.split(/\s+/).filter((link) => link !== "");
    if (given.length === 0) return;
    const bad = given.find((link) => !isReferenceLink(link));
    if (bad !== undefined) {
      setProblem("链接须以 http://、https:// 或 asset:// 开头，不含空格与花括号。");
      return;
    }
    const fresh = [...new Set(given)].filter((link) => !links.includes(link));
    if (fresh.length > room) {
      setProblem(room > 0 ? `最多还能添加 ${room} 个。` : "已达到数量上限。");
      return;
    }
    onChange([...links, ...fresh]);
    setDraft("");
    setProblem("");
  };
  const shown = problem || error;
  return (
    <div className={cn("grid gap-2 rounded-lg border bg-muted/30 p-2", shown && "border-destructive")}>
      {links.map((link, i) => (
        <div key={i} className="flex items-center gap-2 rounded-md border bg-background p-1.5 pl-2">
          <span className="inline-flex size-7 shrink-0 items-center justify-center rounded bg-muted text-muted-foreground [&_svg]:size-3.5">{icon ?? <LinkIcon />}</span>
          <span className="min-w-0 flex-1 truncate font-mono text-xs" title={link}>{link}</span>
          <button type="button" aria-label={`移除${label} ${i + 1}`} onClick={() => onChange(links.filter((_, j) => j !== i))}
            className="inline-flex size-7 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground">
            <XIcon className="size-4" />
          </button>
        </div>
      ))}
      <div className="flex items-center gap-2">
        <input className={cn(fieldClass, "font-mono text-xs")} aria-label={`添加${label}`} value={draft} disabled={room <= 0}
          placeholder={room > 0 ? (placeholder ?? "https://… 或 asset://…") : "已达到数量上限"}
          onChange={(event) => {
            setDraft(event.target.value);
            setProblem("");
          }}
          onKeyDown={(event) => {
            if (event.key === "Enter" && !event.nativeEvent.isComposing) {
              event.preventDefault();
              add();
            }
          }} />
        <button type="button" disabled={room <= 0 || draft.trim() === ""} onClick={add}
          className="h-9 shrink-0 rounded-md border bg-background px-3 text-sm hover:bg-muted disabled:cursor-not-allowed disabled:opacity-50">
          添加
        </button>
      </div>
      {shown ? <span role="alert" className="text-xs text-destructive">{shown}</span> : null}
    </div>
  );
}
