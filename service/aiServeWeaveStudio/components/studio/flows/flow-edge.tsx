"use client";

import * as React from "react";
import { BaseEdge, EdgeLabelRenderer, getBezierPath, type Edge, type EdgeProps } from "@xyflow/react";
import { PlusIcon } from "lucide-react";
import { cn } from "cn";

import { EditorActionsContext } from "@/components/studio/flows/editor-actions";
import { NodeTypeMenu } from "@/components/studio/flows/flow-node";

/**
 * FlowEdge is an edge of the editor's canvas: a curve, the branch label of a
 * condition's edge, and — on hover or when selected — a "+" in the middle
 * that puts a new node there.
 *
 * FlowEdge 是编辑器画布上的连线：一条曲线、条件分支连线的标签，以及（悬停或选中时）中间的
 * 「+」，用于在此处放入新节点。
 */
export type FlowEdgeData = { branch?: "true" | "false"; taken?: boolean; dim?: boolean };
export type FlowCanvasEdge = Edge<FlowEdgeData, "flow">;

export function FlowEdge({ id, sourceX, sourceY, targetX, targetY, sourcePosition, targetPosition, style, markerEnd, selected, data }: EdgeProps<FlowCanvasEdge>) {
  const actions = React.useContext(EditorActionsContext);
  const [hover, setHover] = React.useState(false);
  const [menu, setMenu] = React.useState(false);
  const [path, labelX, labelY] = getBezierPath({ sourceX, sourceY, targetX, targetY, sourcePosition, targetPosition });
  const branch = data?.branch;
  const stroke = branch === "true" ? "var(--color-emerald-500)" : branch === "false" ? "var(--color-rose-500)" : undefined;
  return (
    <>
      <BaseEdge id={id} path={path} markerEnd={markerEnd} interactionWidth={24}
        style={{ ...style, ...(stroke ? { stroke } : {}), ...(data?.taken ? { strokeWidth: 2.5 } : {}), ...(data?.dim ? { opacity: 0.25 } : {}) }} />
      {/* A wide invisible path keeps the "+" from vanishing on the way to it. 一条宽的不可见路径，使移向「+」时它不会消失。 */}
      {actions ? <path d={path} fill="none" stroke="transparent" strokeWidth={24} onMouseEnter={() => setHover(true)} onMouseLeave={() => setHover(false)} /> : null}
      <EdgeLabelRenderer>
        <div className="nodrag nopan pointer-events-auto absolute flex items-center gap-1" style={{ transform: `translate(-50%, -50%) translate(${labelX}px, ${labelY}px)` }}
          onMouseEnter={() => setHover(true)} onMouseLeave={() => setHover(false)}>
          {branch ? <span className={cn("rounded bg-background px-1 text-[10px]", branch === "true" ? "text-emerald-600" : "text-rose-600")}>{branch === "true" ? "是" : "否"}</span> : null}
          {actions && (hover || selected || menu) ? (
            <NodeTypeMenu open={menu} onOpenChange={setMenu} onPick={(type) => actions.insert(id, type)} title="在这条连线中间插入节点">
              <PlusIcon className="size-3" />
            </NodeTypeMenu>
          ) : null}
        </div>
      </EdgeLabelRenderer>
    </>
  );
}

export const FLOW_EDGE_TYPES = { flow: FlowEdge };
