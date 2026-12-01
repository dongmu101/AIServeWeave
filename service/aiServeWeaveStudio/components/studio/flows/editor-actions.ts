"use client";

import * as React from "react";

import type { NodeType } from "@/lib/studio/flows";

/**
 * EditorActions are what the canvas's own controls — a node's toolbar and
 * "+" buttons, an edge's "+" — ask the editor to do. The run view provides
 * none, so the same node and edge components show no controls there.
 *
 * EditorActions 是画布自身控件（节点工具栏与「+」按钮、连线上的「+」）请求编辑器执行的操作。
 * 运行视图不提供，因此同样的节点与连线组件在那里不显示这些控件。
 */
export interface EditorActions {
  append: (from: string, handle: string | null, type: NodeType) => void;
  insert: (edge: string, type: NodeType) => void;
  debug: (node: string, mode: "node" | "from") => void;
  duplicate: (node: string) => void;
  remove: (node: string) => void;
  /** whether a debug run is going, which disables starting another
   * 是否有调试运行在进行，进行时不能再启动 */
  debugging: boolean;
}

export const EditorActionsContext = React.createContext<EditorActions | null>(null);
