"use client";

import { BrainIcon, ChevronDownIcon } from "lucide-react";

import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { effortLabel, readEffort, REASONING_EFFORTS, type ReasoningEffort } from "@/lib/studio/reasoning-effort";

/** EffortPicker chooses how hard the model thinks, beside the model picker.
 * EffortPicker 选择模型的思考强度，位于模型选择器旁。 */
export function EffortPicker({ value, onChange, side }: {
  value: ReasoningEffort | "";
  onChange: (effort: ReasoningEffort | "") => void;
  side: "top" | "bottom";
}) {
  const label = effortLabel(value);
  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        render={
          <button type="button" aria-label={`思考强度：${label}`} title={`思考强度：${label}`}
            className="inline-flex shrink-0 items-center gap-1.5 rounded-lg px-2 py-1 text-muted-foreground hover:bg-muted hover:text-foreground data-popup-open:bg-muted data-popup-open:text-foreground" />
        }
      >
        <BrainIcon className="size-4 shrink-0" />
        <span>{value === "" ? "思考强度" : `思考：${label}`}</span>
        <ChevronDownIcon className="size-4 shrink-0" />
      </DropdownMenuTrigger>
      <DropdownMenuContent side={side} align="end" sideOffset={6} className="w-44 rounded-xl p-1.5">
        <DropdownMenuRadioGroup value={value} onValueChange={(next) => onChange(readEffort(next))}>
          {(["", ...REASONING_EFFORTS] as const).map((effort) => (
            <DropdownMenuRadioItem key={effort} value={effort} closeOnClick className="h-8 pl-2.5">
              {effortLabel(effort)}
              {effort ? <span className="text-xs text-muted-foreground">{effort}</span> : null}
            </DropdownMenuRadioItem>
          ))}
        </DropdownMenuRadioGroup>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
