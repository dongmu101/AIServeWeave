/**
 * The editor's undo history over immutable snapshots. A change made with a
 * key merges into the previous one when it carries the same key and follows
 * within MERGE_MS, so a burst of typing is one step. A transient change (a
 * node being dragged) moves the present without recording; the next settled
 * change, or settle, records the whole drag as one step.
 *
 * 编辑器基于不可变快照的撤销历史。带 key 的修改若与上一次的 key 相同且在 MERGE_MS 之内，就
 * 并入上一次，因此一阵连续键入只算一步。临时修改（正在拖动的节点）只移动当前状态而不记录；
 * 下一次落定的修改或 settle 把整个拖动记为一步。
 */

export const MERGE_MS = 1000;
export const MAX_STEPS = 100;

export interface History<T> {
  past: T[];
  present: T;
  future: T[];
  /** the present before the transient changes since the last record
   * 自上次记录以来、临时修改之前的当前状态 */
  base: T | null;
  lastKey: string;
  lastAt: number;
}

export function createHistory<T>(present: T): History<T> {
  return { past: [], present, future: [], base: null, lastKey: "", lastAt: 0 };
}

function push<T>(past: T[], item: T): T[] {
  const next = [...past, item];
  return next.length > MAX_STEPS ? next.slice(next.length - MAX_STEPS) : next;
}

/** change moves to next. / change 移动到 next。 */
export function change<T>(h: History<T>, next: T, options: { key?: string; now?: number; transient?: boolean } = {}): History<T> {
  if (next === h.present) return h;
  const now = options.now ?? Date.now();
  if (options.transient) return { ...h, present: next, base: h.base ?? h.present, future: [] };
  const key = options.key ?? "";
  if (h.base === null && key !== "" && key === h.lastKey && now - h.lastAt < MERGE_MS) return { ...h, present: next, future: [], lastAt: now };
  return { past: push(h.past, h.base ?? h.present), present: next, future: [], base: null, lastKey: key, lastAt: now };
}

/** settle records the transient changes since the last record as one step.
 * settle 把自上次记录以来的临时修改记为一步。 */
export function settle<T>(h: History<T>): History<T> {
  if (h.base === null) return h;
  if (h.base === h.present) return { ...h, base: null };
  return { ...h, past: push(h.past, h.base), base: null, lastKey: "" };
}

export function undo<T>(h: History<T>): History<T> {
  const s = settle(h);
  if (s.past.length === 0) return s;
  return { ...s, past: s.past.slice(0, -1), present: s.past[s.past.length - 1], future: [s.present, ...s.future], lastKey: "" };
}

export function redo<T>(h: History<T>): History<T> {
  const s = settle(h);
  if (s.future.length === 0) return s;
  return { ...s, past: push(s.past, s.present), present: s.future[0], future: s.future.slice(1), lastKey: "" };
}
