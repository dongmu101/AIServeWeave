"use client";

import * as React from "react";
import { SearchIcon } from "lucide-react";
import { cn } from "cn";

import { NODE_KIND } from "@/components/studio/flows/flow-node";
import type { FlowNode } from "@/lib/studio/flows";

/**
 * The canvas's right-click menu and its "find a node" box.
 * 画布的右键菜单与「查找节点」框。
 */

export type MenuItem =
  | { kind: "item"; label: string; icon?: React.ReactNode; shortcut?: string; disabled?: boolean; danger?: boolean; onClick: () => void }
  | { kind: "label"; label: string }
  | { kind: "separator" };

export function ContextMenu({ x, y, items, onClose }: { x: number; y: number; items: MenuItem[]; onClose: () => void }) {
  const box = React.useRef<HTMLDivElement>(null);
  const [at, setAt] = React.useState({ x, y });

  React.useLayoutEffect(() => {
    const rect = box.current?.getBoundingClientRect();
    if (!rect) return;
    setAt({ x: Math.max(4, Math.min(x, window.innerWidth - rect.width - 4)), y: Math.max(4, Math.min(y, window.innerHeight - rect.height - 4)) });
  }, [x, y]);

  React.useEffect(() => {
    box.current?.querySelector<HTMLButtonElement>("button:not(:disabled)")?.focus();
    function onDown(event: MouseEvent) {
      if (!box.current?.contains(event.target as Node)) onClose();
    }
    function onKey(event: KeyboardEvent) {
      if (event.key === "Escape") onClose();
    }
    document.addEventListener("mousedown", onDown);
    window.addEventListener("keydown", onKey);
    window.addEventListener("blur", onClose);
    return () => {
      document.removeEventListener("mousedown", onDown);
      window.removeEventListener("keydown", onKey);
      window.removeEventListener("blur", onClose);
    };
  }, [onClose]);

  return (
    <div ref={box} role="menu" className="fixed z-50 grid max-h-[80svh] min-w-44 overflow-y-auto rounded-lg bg-popover p-1 text-popover-foreground shadow-md ring-1 ring-foreground/10"
      style={{ left: at.x, top: at.y }} onContextMenu={(event) => event.preventDefault()}>
      {items.map((item, i) =>
        item.kind === "separator" ? (
          <div key={i} role="separator" className="-mx-1 my-1 h-px bg-border" />
        ) : item.kind === "label" ? (
          <p key={i} className="px-2 pt-1.5 pb-0.5 text-[10px] font-medium text-muted-foreground">{item.label}</p>
        ) : (
          <button key={i} type="button" role="menuitem" disabled={item.disabled}
            onClick={() => {
              onClose();
              item.onClick();
            }}
            className={cn("flex items-center gap-2 rounded-md px-2 py-1.5 text-left text-sm outline-none hover:bg-accent focus-visible:bg-accent disabled:pointer-events-none disabled:opacity-50 [&_svg]:size-4", item.danger && "text-destructive")}>
            {item.icon}
            <span className="flex-1">{item.label}</span>
            {item.shortcut ? <span className="text-xs text-muted-foreground">{item.shortcut}</span> : null}
          </button>
        )
      )}
    </div>
  );
}

/** FindNodes is the ⌘K box: type to filter, arrows to move, Enter to go.
 * FindNodes 是 ⌘K 查找框：键入过滤，方向键移动，回车跳转。 */
export function FindNodes({ find, onPick, onClose }: { find: (query: string) => FlowNode[]; onPick: (id: string) => void; onClose: () => void }) {
  const [query, setQuery] = React.useState("");
  const [active, setActive] = React.useState(0);
  const found = find(query);
  return (
    <div className="absolute top-3 left-1/2 z-20 grid w-80 max-w-[calc(100%-2rem)] -translate-x-1/2 gap-1 rounded-lg border bg-popover p-1 shadow-lg" role="dialog" aria-label="查找节点">
      <div className="flex items-center gap-1.5 px-2">
        <SearchIcon className="size-4 text-muted-foreground" />
        <input autoFocus value={query} placeholder="按名称、ID 或类型查找节点" aria-label="查找节点"
          onChange={(event) => {
            setQuery(event.target.value);
            setActive(0);
          }}
          onBlur={() => setTimeout(onClose, 120)}
          onKeyDown={(event) => {
            if (event.key === "Escape") onClose();
            else if (event.key === "ArrowDown" || event.key === "ArrowUp") {
              event.preventDefault();
              if (found.length > 0) setActive((i) => (i + (event.key === "ArrowDown" ? 1 : found.length - 1)) % found.length);
            } else if (event.key === "Enter" && found[active]) {
              event.preventDefault();
              onPick(found[active].id);
            }
          }}
          className="h-8 min-w-0 flex-1 bg-transparent text-sm outline-none" />
      </div>
      <ul role="listbox" className="grid max-h-64 overflow-y-auto">
        {found.length === 0 ? <li className="px-2 py-1.5 text-xs text-muted-foreground">没有匹配的节点</li> : null}
        {found.map((node, i) => (
          <li key={node.id}>
            <button type="button" role="option" aria-selected={i === active} onMouseDown={(event) => event.preventDefault()} onMouseEnter={() => setActive(i)} onClick={() => onPick(node.id)}
              className={cn("flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-sm", i === active && "bg-muted")}>
              <span className={cn("inline-flex size-5 items-center justify-center rounded [&_svg]:size-3.5", NODE_KIND[node.type].tint)}>{NODE_KIND[node.type].icon}</span>
              <span className="min-w-0 flex-1 truncate">{node.label || NODE_KIND[node.type].label}</span>
              <span className="font-mono text-[10px] text-muted-foreground">{node.id}</span>
            </button>
          </li>
        ))}
      </ul>
    </div>
  );
}
