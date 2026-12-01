"use client";

import * as React from "react";
import { ChevronDownIcon, ChevronUpIcon, FileIcon, PlayIcon, RotateCcwIcon, XIcon } from "lucide-react";
import { cn } from "cn";

import { Button } from "@/components/ui/button";
import { edited, type MissingValue, type Variables } from "@/lib/studio/flow-debug";

/**
 * The editor's debugging panels. VariablePanel lists the latest value of each
 * node the editing session has seen; text can be changed for later debug runs
 * and restored one by one or all at once, and nothing in the run history
 * changes. MissingValuesDialog asks for the values a refused debug run named.
 *
 * 编辑器的调试面板。VariablePanel 列出本次编辑会话见过的各节点最近取值；文本可以修改，只影响
 * 之后的调试运行，可以逐个或全部还原，运行记录不会改变。MissingValuesDialog 收集被拒绝的
 * 调试运行列出的取值。
 */

export function VariablePanel({
  vars,
  label,
  open,
  onToggle,
  onEdit,
  onRestore,
  onRestoreAll,
  onSelect,
}: {
  vars: Variables;
  label: (id: string) => string;
  open: boolean;
  onToggle: () => void;
  onEdit: (node: string, field: string, value: string) => void;
  onRestore: (node: string, field?: string) => void;
  onRestoreAll: () => void;
  onSelect: (node: string) => void;
}) {
  const nodes = Object.entries(vars).filter(([, fields]) => Object.keys(fields).length > 0);
  const changed = nodes.some(([, fields]) => Object.values(fields).some(edited));
  return (
    <section aria-label="变量检查" className={cn("flex shrink-0 flex-col border-t bg-background", open && "h-64")}>
      <div className="flex h-9 shrink-0 items-center gap-2 px-3">
        <button type="button" onClick={onToggle} aria-expanded={open} className="inline-flex items-center gap-1.5 text-xs font-medium">
          {open ? <ChevronDownIcon className="size-3.5" /> : <ChevronUpIcon className="size-3.5" />}
          变量
          <span className="font-normal text-muted-foreground">{nodes.length > 0 ? `${nodes.length} 个节点` : "调试后在这里查看各节点的取值"}</span>
        </button>
        <div className="flex-1" />
        {open && changed ? (
          <Button variant="ghost" size="xs" onClick={onRestoreAll}>
            <RotateCcwIcon />
            全部还原
          </Button>
        ) : null}
      </div>
      {open ? (
        <div className="min-h-0 flex-1 overflow-y-auto px-3 pb-3">
          {nodes.length === 0 ? (
            <p className="py-6 text-center text-xs text-muted-foreground">选中节点后点「调试」或「从此处运行」，各节点的输出会出现在这里。修改文本只影响之后的调试，不改运行记录。</p>
          ) : (
            <ul className="grid gap-3">
              {nodes.map(([node, fields]) => (
                <li key={node} className="grid gap-1.5">
                  <div className="flex items-center gap-2">
                    <button type="button" onClick={() => onSelect(node)} className="text-xs font-medium hover:underline">
                      {label(node)}
                    </button>
                    <span className="font-mono text-[10px] text-muted-foreground">{node}</span>
                    {Object.values(fields).some(edited) ? (
                      <Button variant="ghost" size="xs" onClick={() => onRestore(node)}>
                        还原
                      </Button>
                    ) : null}
                  </div>
                  {Object.entries(fields).map(([field, v]) => (
                    <div key={field} className="grid grid-cols-[6rem_1fr_auto] items-start gap-2">
                      <span className="truncate pt-1 font-mono text-[11px] text-muted-foreground" title={field}>
                        {field}
                        {edited(v) ? <span className="ml-1 text-amber-600" title="已修改">●</span> : null}
                      </span>
                      {v.file ? (
                        <span className="flex items-center gap-1 pt-1 text-[11px] text-muted-foreground">
                          <FileIcon className="size-3.5" />
                          文件（只能沿用运行产出的文件，不能修改）
                        </span>
                      ) : (
                        <textarea value={v.value} rows={Math.min(4, Math.max(1, v.value.split("\n").length))} aria-label={`${label(node)} 的 ${field}`}
                          onChange={(event) => onEdit(node, field, event.target.value)}
                          className="w-full min-w-0 resize-y rounded-md border border-input bg-background px-2 py-1 text-xs leading-relaxed outline-none focus-visible:border-ring" />
                      )}
                      <span className="flex items-center gap-1 pt-0.5">
                        {v.truncated && !edited(v) ? <span className="text-[10px] text-amber-600" title="保存时被截断，调试不能直接沿用；修改后可以使用">已截断</span> : null}
                        {edited(v) ? (
                          <button type="button" aria-label={`还原 ${field}`} title="还原" onClick={() => onRestore(node, field)}
                            className="inline-flex size-6 items-center justify-center rounded text-muted-foreground hover:bg-muted hover:text-foreground">
                            <RotateCcwIcon className="size-3.5" />
                          </button>
                        ) : null}
                      </span>
                    </div>
                  ))}
                </li>
              ))}
            </ul>
          )}
        </div>
      ) : null}
    </section>
  );
}

export function MissingValuesDialog({
  missing,
  vars,
  label,
  onSubmit,
  onRunUpstream,
  onClose,
}: {
  missing: MissingValue[];
  vars: Variables;
  label: (id: string) => string;
  onSubmit: (values: { node: string; field: string; value: string }[]) => void;
  onRunUpstream: (node: string) => void;
  onClose: () => void;
}) {
  const [values, setValues] = React.useState<Record<string, string>>(() =>
    Object.fromEntries(missing.filter((m) => !m.file).map((m) => [`${m.node}.${m.field}`, vars[m.node]?.[m.field]?.value ?? ""]))
  );
  const files = missing.filter((m) => m.file);
  const texts = missing.filter((m) => !m.file);

  React.useEffect(() => {
    function onKey(event: KeyboardEvent) {
      if (event.key === "Escape") onClose();
    }
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center p-4">
      <button type="button" aria-label="关闭" className="absolute inset-0 bg-black/40" onClick={onClose} />
      <form role="dialog" aria-modal="true" aria-labelledby="missing-values-title"
        onSubmit={(event) => {
          event.preventDefault();
          onSubmit(texts.map((m) => ({ node: m.node, field: m.field, value: values[`${m.node}.${m.field}`] ?? "" })));
        }}
        className="relative grid max-h-[85svh] w-full max-w-lg gap-4 overflow-y-auto rounded-2xl border bg-background p-5 shadow-xl">
        <div className="flex items-center justify-between">
          <h2 id="missing-values-title" className="font-heading text-lg font-medium">补全调试需要的取值</h2>
          <Button variant="ghost" size="icon-sm" aria-label="关闭" onClick={onClose}>
            <XIcon />
          </Button>
        </div>
        <p className="text-sm text-muted-foreground">这些上游节点还没有可沿用的结果。文本可以直接填写，只用于这次及之后的调试；图片与文件必须先运行产生它的节点。</p>
        {files.map((m) => (
          <div key={`${m.node}.${m.field}`} className="flex items-center gap-2 rounded-lg bg-muted px-3 py-2 text-xs">
            <FileIcon className="size-4 shrink-0 text-muted-foreground" />
            <span className="min-w-0 flex-1">
              「{label(m.node)}」的 <span className="font-mono">{m.field}</span> 是文件{m.truncated ? "，上次保存时被截断" : ""}，需要先运行该节点。
            </span>
            <Button type="button" variant="outline" size="xs" onClick={() => onRunUpstream(m.node)}>
              <PlayIcon />
              调试它
            </Button>
          </div>
        ))}
        {texts.map((m) => {
          const key = `${m.node}.${m.field}`;
          return (
            <label key={key} className="grid gap-1.5">
              <span className="text-sm font-medium">
                {label(m.node)} <span className="font-mono text-xs font-normal text-muted-foreground">{m.field}</span>
                {m.truncated ? <span className="ml-1.5 text-xs font-normal text-amber-600">上次的取值保存时被截断，请填写完整内容</span> : null}
              </span>
              <textarea rows={3} value={values[key] ?? ""} onChange={(event) => setValues({ ...values, [key]: event.target.value })}
                className="resize-y rounded-lg border border-input bg-background px-2.5 py-1.5 text-sm leading-relaxed outline-none focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50" />
            </label>
          );
        })}
        <div className="flex justify-end gap-2">
          <Button variant="outline" onClick={onClose}>
            取消
          </Button>
          {texts.length > 0 ? (
            <Button type="submit" disabled={files.length > 0} title={files.length > 0 ? "请先运行产出文件的节点" : undefined}>
              <PlayIcon />
              填好了，开始调试
            </Button>
          ) : null}
        </div>
      </form>
    </div>
  );
}
