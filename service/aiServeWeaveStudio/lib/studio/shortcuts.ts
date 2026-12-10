/**
 * Chat keyboard shortcuts that are not tied to one input: ⌘⇧O / Ctrl+Shift+O
 * starts a new conversation, Esc stops a streaming reply. Both are decided
 * here from the event's fields alone so the rules can be tested without a
 * browser.
 *
 * 不依附于某个输入框的对话快捷键：⌘⇧O / Ctrl+Shift+O 新建对话，Esc 停止正在生成的回复。
 * 判断只依据事件字段，便于脱离浏览器测试。
 */

export interface KeyLike {
  key: string;
  metaKey: boolean;
  ctrlKey: boolean;
  shiftKey: boolean;
  altKey: boolean;
  isComposing?: boolean;
  defaultPrevented?: boolean;
}

/** isNewConversationShortcut reports ⌘⇧O / Ctrl+Shift+O.
 * isNewConversationShortcut 判断是否为 ⌘⇧O / Ctrl+Shift+O。 */
export function isNewConversationShortcut(event: KeyLike): boolean {
  return (event.metaKey || event.ctrlKey) && event.shiftKey && !event.altKey && event.key.toLowerCase() === "o";
}

/** isStopShortcut reports a bare Esc that nothing else has taken: not while
 * an input method is composing, not one a field or popup already handled
 * (popupOpen: a dialog, menu or picker is showing, and Esc belongs to it).
 *
 * isStopShortcut 判断是否为未被占用的单独 Esc：输入法组合期间不算，已被输入框或弹层处理过
 * 的不算（popupOpen：有对话框、菜单或选择器打开，Esc 归它关闭）。 */
export function isStopShortcut(event: KeyLike, popupOpen: boolean): boolean {
  return (
    event.key === "Escape" &&
    !event.metaKey && !event.ctrlKey && !event.shiftKey && !event.altKey &&
    !event.isComposing && !event.defaultPrevented && !popupOpen
  );
}
