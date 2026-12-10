import { WaypointsIcon } from "lucide-react";
import { cn } from "cn";

/**
 * BrandMark is the same product glyph the Console shells lead with: a waypoints
 * icon on a brand-coloured rounded tile. The glyph scales with the tile, so callers
 * only set the tile size. It is decorative: nearby text carries the accessible name.
 *
 * BrandMark 与控制台外壳使用同一个产品图形：品牌色圆角方块上的 waypoints 图标。
 * 图标随方块缩放，调用方只需设置方块尺寸。它只是装饰：无障碍名称由旁边的文字承担。
 */
export function BrandMark({ className }: { className?: string }) {
  return (
    <span
      aria-hidden="true"
      className={cn("flex size-7 shrink-0 items-center justify-center rounded-[25%] bg-brand text-brand-foreground", className)}
    >
      <WaypointsIcon className="size-[60%]" />
    </span>
  );
}
