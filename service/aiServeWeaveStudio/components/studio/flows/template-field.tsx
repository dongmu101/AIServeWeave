"use client";

import * as React from "react";
import { BracesIcon, ClapperboardIcon, FileIcon, FilesIcon, HashIcon, ImageIcon, SearchIcon, ToggleLeftIcon, TypeIcon, XIcon } from "lucide-react";
import { cn } from "cn";

import type { RefType, Reference } from "@/lib/studio/flow-graph";
import { applyPick, filterReferences, preview, segments, triggerAt, type Trigger } from "@/lib/studio/var-picker";

/**
 * TemplateField is a template input with a variable picker: typing "{{" or a
 * "/" opens it at the caret's text, the button opens it with a search box.
 * Entries are grouped by source, carry a type icon and, when the editing
 * session has seen one, a preview of the latest value. References in the text
 * are coloured by a layer drawn behind a transparent textarea of the same
 * size, red when the field may not use them. The stored text is exactly what
 * was typed or picked.
 *
 * TemplateField 是带变量选择器的模板输入框：键入「{{」或「/」时按光标前的文本打开，点击按钮时
 * 带搜索框打开。条目按来源分组，带类型图标；本次编辑会话见过取值时，显示最近一次的取值预览。
 * 文本中的引用由画在同尺寸透明 textarea 后面的一层着色，该输入框不能使用的引用标红。存储的
 * 文本就是键入或选中的内容。
 */

/** VariableValues gives the latest value of each variable the editing
 * session has seen, node id (or "inputs") → field → text.
 * VariableValues 给出本次编辑会话见过的每个变量的最近取值：节点 id（或 "inputs"）→ 字段 → 文本。 */
export const VariableValues = React.createContext<Record<string, Record<string, string>>>({});

const TYPE_ICON: Record<RefType, React.ReactElement> = {
  text: <TypeIcon />,
  number: <HashIcon />,
  boolean: <ToggleLeftIcon />,
  image: <ImageIcon />,
  file: <FileIcon />,
  video: <ClapperboardIcon />,
  files: <FilesIcon />,
};

const TYPE_LABEL: Record<RefType, string> = { text: "文本", number: "数字", boolean: "是/否", image: "图片", file: "文件", video: "视频", files: "文件列表" };

export function RefTypeIcon({ type, className }: { type: RefType; className?: string }) {
  return (
    <span title={TYPE_LABEL[type]} className={cn("inline-flex size-4 shrink-0 items-center justify-center text-muted-foreground [&_svg]:size-3.5", className)}>
      {TYPE_ICON[type]}
    </span>
  );
}

const shellClass =
  "relative w-full min-w-0 rounded-lg border border-input bg-background text-sm transition-colors focus-within:border-ring focus-within:ring-3 focus-within:ring-ring/50 has-aria-invalid:border-destructive";
// The textarea and the layer behind it must lay text out identically.
// textarea 与其背后的一层必须以完全相同的方式排布文本。
const textClass = "px-2.5 py-1.5 text-sm leading-relaxed break-words";

type Open = { kind: "trigger"; trigger: Trigger } | { kind: "button"; start: number; end: number; query: string };

export function TemplateField({
  label,
  value,
  onChange,
  references,
  rows = 4,
  placeholder,
  invalid,
  single,
  clearable,
}: {
  label: string;
  value: string;
  onChange: (value: string) => void;
  references: Reference[];
  rows?: number;
  placeholder?: string;
  invalid?: boolean;
  single?: boolean;
  /** shows a button that empties the field / 显示清空按钮 */
  clearable?: boolean;
}) {
  const field = React.useRef<HTMLTextAreaElement & HTMLInputElement>(null);
  const layer = React.useRef<HTMLDivElement>(null);
  const shell = React.useRef<HTMLDivElement>(null);
  const composing = React.useRef(false);
  const [open, setOpen] = React.useState<Open | null>(null);
  const [active, setActive] = React.useState(0);
  const values = React.useContext(VariableValues);
  const listId = React.useId();

  const allowed = React.useMemo(() => new Set(references.map((r) => r.ref)), [references]);
  const parts = React.useMemo(() => segments(value, allowed), [value, allowed]);
  const query = open ? (open.kind === "trigger" ? open.trigger.query : open.query) : "";
  const groups = React.useMemo(() => (open ? filterReferences(references, query) : []), [open, references, query]);
  const flat = React.useMemo(() => groups.flatMap((g) => g.items), [groups]);

  React.useEffect(() => {
    if (!open || open.kind !== "button") return;
    function onDown(event: MouseEvent) {
      if (!shell.current?.parentElement?.contains(event.target as Node)) setOpen(null);
    }
    document.addEventListener("mousedown", onDown);
    return () => document.removeEventListener("mousedown", onDown);
  }, [open]);

  function look(text: string, caret: number) {
    if (composing.current || references.length === 0) return;
    const trigger = triggerAt(text, caret);
    setOpen((current) => (trigger ? { kind: "trigger", trigger } : current?.kind === "button" ? current : null));
    setActive(0);
  }

  function pick(ref: string) {
    if (!open) return;
    const trigger: Trigger = open.kind === "trigger" ? open.trigger : { start: open.start, end: open.end, query: "" };
    const next = applyPick(value, trigger, ref);
    onChange(next.text);
    setOpen(null);
    requestAnimationFrame(() => {
      field.current?.focus();
      field.current?.setSelectionRange(next.caret, next.caret);
    });
  }

  function onKeyDown(event: React.KeyboardEvent) {
    if (!open || flat.length === 0) {
      if (event.key === "Escape" && open) {
        event.stopPropagation();
        setOpen(null);
      }
      return;
    }
    if (event.key === "ArrowDown" || event.key === "ArrowUp") {
      event.preventDefault();
      setActive((i) => (i + (event.key === "ArrowDown" ? 1 : flat.length - 1)) % flat.length);
    } else if ((event.key === "Enter" || event.key === "Tab") && !event.nativeEvent.isComposing) {
      event.preventDefault();
      pick(flat[Math.min(active, flat.length - 1)].ref);
    } else if (event.key === "Escape") {
      event.preventDefault();
      event.stopPropagation();
      setOpen(null);
    }
  }

  function openButton() {
    const element = field.current;
    setOpen({ kind: "button", start: element?.selectionStart ?? value.length, end: element?.selectionEnd ?? value.length, query: "" });
    setActive(0);
  }

  function sync() {
    if (layer.current && field.current) {
      layer.current.scrollTop = field.current.scrollTop;
      layer.current.scrollLeft = field.current.scrollLeft;
    }
  }

  const common = {
    ref: field,
    value,
    placeholder,
    "aria-label": label,
    "aria-invalid": invalid || undefined,
    "aria-expanded": open !== null,
    "aria-controls": open ? listId : undefined,
    "aria-autocomplete": "list" as const,
    spellCheck: false,
    onChange: (event: React.ChangeEvent<HTMLTextAreaElement | HTMLInputElement>) => {
      onChange(event.target.value);
      if (!(event.nativeEvent as InputEvent).isComposing) look(event.target.value, event.target.selectionStart ?? event.target.value.length);
    },
    onCompositionStart: () => {
      composing.current = true;
    },
    onCompositionEnd: (event: React.CompositionEvent<HTMLTextAreaElement | HTMLInputElement>) => {
      composing.current = false;
      look(event.currentTarget.value, event.currentTarget.selectionStart ?? event.currentTarget.value.length);
    },
    onKeyDown,
    onScroll: sync,
    onBlur: () => {
      if (open?.kind === "trigger") setOpen(null);
    },
    onClick: (event: React.MouseEvent<HTMLTextAreaElement | HTMLInputElement>) => look(event.currentTarget.value, event.currentTarget.selectionStart ?? 0),
  };

  const usedRefs = parts.filter((p) => p.kind !== "plain");
  return (
    <div className="grid gap-1.5">
      <div className="flex items-center justify-between gap-2">
        <span className="text-xs font-medium text-muted-foreground">{label}</span>
        <button type="button" disabled={references.length === 0} onMouseDown={(event) => event.preventDefault()} onClick={() => (open ? setOpen(null) : openButton())}
          title="插入变量（也可在输入框中键入 {{ 或 /）"
          className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-xs text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50">
          <BracesIcon className="size-3.5" />
          插入变量
        </button>
      </div>
      <div ref={shell} className={shellClass}>
        <div ref={layer} aria-hidden className={cn("pointer-events-none absolute inset-0 overflow-hidden", textClass, single ? "whitespace-pre font-mono" : "whitespace-pre-wrap")}>
          {parts.map((part, i) =>
            part.kind === "plain" ? (
              <span key={i}>{part.text}</span>
            ) : (
              <span key={i} className={cn("rounded-sm", part.kind === "ref" ? "bg-sky-500/15 text-sky-700 dark:text-sky-300" : "bg-destructive/15 text-destructive underline decoration-wavy")}>
                {part.text}
              </span>
            )
          )}
          {/* A trailing newline needs a character after it to take up a line. 末尾的换行需要其后有字符才会占一行。 */}
          {!single ? "​" : null}
        </div>
        {single ? (
          <input {...common} className={cn("relative block w-full bg-transparent font-mono text-transparent caret-foreground outline-none placeholder:text-muted-foreground", textClass, clearable && value ? "pr-8" : "")} />
        ) : (
          <textarea {...common} rows={rows} className={cn("relative block w-full resize-y bg-transparent [scrollbar-width:none] text-transparent caret-foreground outline-none placeholder:text-muted-foreground", textClass)} />
        )}
        {clearable && value ? (
          <button type="button" aria-label={`清空${label}`} onClick={() => onChange("")}
            className="absolute top-1/2 right-1.5 inline-flex size-6 -translate-y-1/2 items-center justify-center rounded text-muted-foreground hover:bg-muted hover:text-foreground">
            <XIcon className="size-3.5" />
          </button>
        ) : null}
      </div>
      {usedRefs.some((p) => p.kind === "bad") ? (
        <p className="text-xs text-destructive">标红的变量不存在，或不在这个节点的上游。</p>
      ) : null}
      {open ? (
        <div className="relative">
          <div id={listId} role="listbox" aria-label="可插入的变量"
            className="absolute inset-x-0 top-0 z-30 grid max-h-72 overflow-y-auto rounded-lg border bg-popover p-1 text-popover-foreground shadow-lg">
            {open.kind === "button" ? (
              <div className="sticky top-0 z-10 flex items-center gap-1.5 border-b bg-popover px-2 pb-1">
                <SearchIcon className="size-3.5 text-muted-foreground" />
                <input autoFocus value={open.query} placeholder="搜索变量" aria-label="搜索变量" onKeyDown={onKeyDown}
                  onChange={(event) => {
                    setOpen({ ...open, query: event.target.value });
                    setActive(0);
                  }}
                  className="h-7 min-w-0 flex-1 bg-transparent text-xs outline-none" />
              </div>
            ) : null}
            {flat.length === 0 ? <p className="px-2 py-1.5 text-xs text-muted-foreground">没有匹配的变量</p> : null}
            {groups.map((group) => (
              <div key={group.scope} className="grid">
                <p className="px-2 pt-1.5 pb-0.5 text-[10px] font-medium text-muted-foreground">{group.group}</p>
                {group.items.map((reference) => {
                  const index = flat.indexOf(reference);
                  const seen = values[reference.scope]?.[reference.field];
                  return (
                    <button key={reference.ref} type="button" role="option" aria-selected={index === active}
                      onMouseDown={(event) => event.preventDefault()} onMouseEnter={() => setActive(index)} onClick={() => pick(reference.ref)}
                      className={cn("grid grid-cols-[auto_1fr_auto] items-center gap-x-1.5 rounded px-2 py-1 text-left text-xs", index === active && "bg-muted")}>
                      <RefTypeIcon type={reference.type} />
                      <span className="min-w-0 truncate">{reference.label}</span>
                      <span className="font-mono text-[10px] text-muted-foreground">{reference.field}</span>
                      {seen !== undefined ? <span className="col-span-2 col-start-2 truncate text-[10px] text-muted-foreground">{preview(seen) || "（空）"}</span> : null}
                    </button>
                  );
                })}
              </div>
            ))}
          </div>
        </div>
      ) : null}
    </div>
  );
}
