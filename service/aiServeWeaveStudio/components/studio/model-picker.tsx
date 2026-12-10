"use client";

import * as React from "react";
import { Popover } from "@base-ui/react/popover";
import { CheckIcon, ChevronDownIcon, SearchIcon } from "lucide-react";
import { cn } from "cn";

import type { StudioModel } from "@/lib/studio/contract";
import { filterModels, MODEL_SEARCH_THRESHOLD } from "@/lib/studio/model-search";

/**
 * ModelPicker chooses the model under the composer. With more than a few
 * models it opens with a search box (name or id, every word must match);
 * ↑↓ move, Enter picks, Esc closes, and the list starts on the current model.
 *
 * ModelPicker 是输入框下方的模型选择器。模型较多时带搜索框（按名称或 id，每个词都要匹配）；
 * ↑↓ 移动、Enter 选择、Esc 关闭，打开时停在当前模型上。
 */
export function ModelPicker({
  models,
  value,
  onChange,
  side,
}: {
  models: StudioModel[];
  value: string;
  onChange: (id: string) => void;
  side: "top" | "bottom";
}) {
  const [open, setOpen] = React.useState(false);
  const [query, setQuery] = React.useState("");
  const [active, setActive] = React.useState(0);
  const searchRef = React.useRef<HTMLInputElement>(null);
  const listRef = React.useRef<HTMLDivElement>(null);
  const listId = React.useId();

  const searchable = models.length >= MODEL_SEARCH_THRESHOLD;
  const shown = filterModels(models, query);
  const selected = models.find((model) => model.id === value);

  function change(next: boolean) {
    if (next) {
      setQuery("");
      setActive(Math.max(0, models.findIndex((model) => model.id === value)));
    }
    setOpen(next);
  }

  function pick(id: string) {
    onChange(id);
    setOpen(false);
  }

  React.useEffect(() => {
    if (!open) return;
    listRef.current?.querySelector(`[data-index="${active}"]`)?.scrollIntoView({ block: "nearest" });
  }, [open, active]);

  function onKeyDown(event: React.KeyboardEvent) {
    if (event.nativeEvent.isComposing || shown.length === 0) return;
    const last = shown.length - 1;
    const moves: Record<string, number> = {
      ArrowDown: active >= last ? 0 : active + 1,
      ArrowUp: active <= 0 ? last : active - 1,
      Home: 0,
      End: last,
    };
    if (event.key in moves && !(searchable && (event.key === "Home" || event.key === "End"))) {
      event.preventDefault();
      setActive(moves[event.key]);
    } else if (event.key === "Enter") {
      event.preventDefault();
      const model = shown[Math.min(active, last)];
      if (model) pick(model.id);
    }
  }

  const activeId = shown[active] ? `${listId}-${active}` : undefined;

  return (
    <Popover.Root open={open} onOpenChange={change}>
      <Popover.Trigger
        render={
          <button type="button" className="inline-flex max-w-72 items-center gap-1.5 rounded-lg px-2 py-1 font-medium hover:bg-muted data-popup-open:bg-muted" />
        }
      >
        <span className="truncate">{selected?.name ?? "选择模型"}</span>
        <ChevronDownIcon className="size-4 shrink-0 text-muted-foreground" />
      </Popover.Trigger>
      <Popover.Portal>
        <Popover.Positioner side={side} align="end" sideOffset={6} className="z-50">
          <Popover.Popup
            initialFocus={searchable ? searchRef : listRef}
            onKeyDown={onKeyDown}
            aria-label="选择模型"
            className="flex max-h-[min(24rem,var(--available-height))] w-72 origin-(--transform-origin) flex-col overflow-hidden rounded-xl bg-popover text-popover-foreground shadow-md ring-1 ring-foreground/10 outline-none duration-100 data-open:animate-in data-open:fade-in-0 data-open:zoom-in-95 data-closed:animate-out data-closed:fade-out-0 data-closed:zoom-out-95"
          >
            {searchable ? (
              <div className="flex items-center gap-2 border-b px-3">
                <SearchIcon className="size-4 shrink-0 text-muted-foreground" />
                <input
                  ref={searchRef}
                  value={query}
                  onChange={(event) => {
                    setQuery(event.target.value);
                    setActive(0);
                  }}
                  placeholder="搜索模型"
                  aria-label="搜索模型"
                  role="combobox"
                  aria-expanded="true"
                  aria-controls={listId}
                  aria-activedescendant={activeId}
                  className="h-10 min-w-0 flex-1 bg-transparent text-sm outline-none placeholder:text-muted-foreground"
                />
              </div>
            ) : null}
            <div ref={listRef} id={listId} role="listbox" aria-label="模型" aria-activedescendant={searchable ? undefined : activeId}
              tabIndex={searchable ? -1 : 0} className="min-h-0 flex-1 overflow-y-auto p-1.5 outline-none">
              {shown.length === 0 ? (
                <p className="px-2.5 py-6 text-center text-sm text-muted-foreground">没有匹配的模型</p>
              ) : (
                shown.map((model, index) => (
                  <div
                    key={model.id}
                    id={`${listId}-${index}`}
                    data-index={index}
                    role="option"
                    aria-selected={model.id === value}
                    onPointerMove={() => setActive(index)}
                    onClick={() => pick(model.id)}
                    className={cn(
                      "flex min-h-9 cursor-default items-center gap-2 rounded-md px-2.5 py-1.5 text-sm",
                      index === active && "bg-accent text-accent-foreground"
                    )}
                  >
                    <span className="min-w-0 flex-1">
                      <span className="block truncate">{model.name}</span>
                      {model.name !== model.id ? <span className="block truncate text-xs text-muted-foreground">{model.id}</span> : null}
                    </span>
                    {model.id === value ? <CheckIcon className="size-4 shrink-0 text-brand" /> : null}
                  </div>
                ))
              )}
            </div>
          </Popover.Popup>
        </Popover.Positioner>
      </Popover.Portal>
    </Popover.Root>
  );
}
