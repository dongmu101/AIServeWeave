import type { Reference } from "./flow-graph.ts";

/**
 * The variable picker of a template field: when typing opens it, what it
 * lists for a query, what picking an entry does to the text, and how the
 * text is coloured so that references stand out and broken ones show. The
 * text stored is exactly what the member typed or picked; nothing here
 * changes how templates are checked or rendered.
 *
 * 模板输入框的变量选择器：键入什么会打开它、对一个查询列出什么、选中一项会怎样改动文本，
 * 以及文本如何着色以突出引用、标出失效的引用。存储的文本就是成员键入或选中的内容；这里不改变
 * 模板的校验与渲染方式。
 */

/** Trigger is the text the picker replaces when an entry is picked: from
 * start up to the caret, holding the query typed so far.
 * Trigger 是选中一项时选择器替换的文本：从 start 到光标处，包含迄今键入的查询。 */
export interface Trigger {
  start: number;
  end: number;
  query: string;
}

const QUERY = /^[A-Za-z0-9_.一-鿿]*$/;
const MAX_QUERY = 64;

/** triggerAt finds an open trigger ending at caret: "{{" not yet closed, or a
 * "/" at the start of the text, a line or after white space, each followed
 * only by query characters. It returns null when the picker should be shut.
 *
 * triggerAt 查找结束于光标处的、尚未关闭的触发：还没闭合的「{{」，或位于文本开头、行首或
 * 空白之后的「/」，且其后只有查询字符。选择器应当关闭时返回 null。 */
export function triggerAt(text: string, caret: number): Trigger | null {
  const before = text.slice(0, caret);
  const braces = before.lastIndexOf("{{");
  if (braces >= 0) {
    const query = before.slice(braces + 2).trimStart();
    if (!before.slice(braces).includes("}}") && query.length <= MAX_QUERY && QUERY.test(query)) return { start: braces, end: caret, query };
  }
  const slash = before.lastIndexOf("/");
  if (slash >= 0 && (slash === 0 || /\s/.test(before[slash - 1]))) {
    const query = before.slice(slash + 1);
    if (query.length <= MAX_QUERY && QUERY.test(query)) return { start: slash, end: caret, query };
  }
  return null;
}

/** RefGroup is the entries of one source, in the order they were given.
 * RefGroup 是同一来源的条目，保持给定的顺序。 */
export interface RefGroup {
  group: string;
  scope: string;
  items: Reference[];
}

/** filterReferences keeps the references whose ref, field, label or group
 * contains every word of query, case-insensitively, grouped by source in the
 * order the sources first appear.
 *
 * filterReferences 保留 ref、字段、显示名称或分组名包含查询中每个词（不区分大小写）的引用，
 * 按来源分组，组的顺序为来源首次出现的顺序。 */
export function filterReferences(references: Reference[], query: string): RefGroup[] {
  const words = query.toLowerCase().split(/[\s.]+/).filter(Boolean);
  const groups: RefGroup[] = [];
  for (const reference of references) {
    const haystack = `${reference.ref} ${reference.label} ${reference.group}`.toLowerCase();
    if (!words.every((word) => haystack.includes(word))) continue;
    let group = groups.find((g) => g.scope === reference.scope);
    if (!group) {
      group = { group: reference.group, scope: reference.scope, items: [] };
      groups.push(group);
    }
    group.items.push(reference);
  }
  return groups;
}

/** applyPick replaces the trigger with ref and returns the new text and where
 * the caret goes. A "}}" the member already typed right after the caret is
 * absorbed, so picking inside "{{|}}" does not leave a stray pair.
 *
 * applyPick 用 ref 替换触发文本，返回新文本与光标位置。成员已在光标后键入的「}}」会被吸收，
 * 在「{{|}}」中选择时不会留下多余的一对括号。 */
export function applyPick(text: string, trigger: Trigger, ref: string): { text: string; caret: number } {
  let end = trigger.end;
  if (text.startsWith("{{", trigger.start) && text.slice(end).trimStart().startsWith("}}")) end = text.indexOf("}}", end) + 2;
  return { text: text.slice(0, trigger.start) + ref + text.slice(end), caret: trigger.start + ref.length };
}

/** Segment is a run of the text with how to colour it.
 * Segment 是文本中的一段及其着色方式。 */
export type Segment = { text: string; kind: "plain" } | { text: string; kind: "ref" | "bad"; ref: string };

const REFERENCE = /\{\{\s*([A-Za-z_][A-Za-z0-9_]*)\.([A-Za-z_][A-Za-z0-9_]*)\s*\}\}/g;

/** segments splits text into plain runs and references, each reference
 * marked bad when it is not one of the variables this field may use.
 * Concatenating the segments gives text back unchanged.
 *
 * segments 把文本拆分为普通片段与引用，不属于该输入框可用变量的引用标为失效。把各片段拼接
 * 起来即得到原文本。 */
export function segments(text: string, allowed: Set<string>): Segment[] {
  const out: Segment[] = [];
  let last = 0;
  for (const match of text.matchAll(REFERENCE)) {
    const at = match.index ?? 0;
    if (at > last) out.push({ text: text.slice(last, at), kind: "plain" });
    const ref = `{{${match[1]}.${match[2]}}}`;
    out.push({ text: match[0], kind: allowed.has(ref) ? "ref" : "bad", ref });
    last = at + match[0].length;
  }
  if (last < text.length) out.push({ text: text.slice(last), kind: "plain" });
  return out;
}

/** preview shortens a value for a one-line preview.
 * preview 把取值缩短为一行预览。 */
export function preview(value: string, max = 60): string {
  const line = value.replace(/\s+/g, " ").trim();
  return line.length > max ? `${line.slice(0, max - 1)}…` : line;
}
