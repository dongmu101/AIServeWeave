"use client";
import { useState, useRef, useEffect, useMemo } from "react";
import type Konva from "konva";
import {
  Stage,
  Layer,
  Group,
  Image as KImage,
  Line,
  Rect,
  Transformer,
} from "react-konva";
import { type Item, type Scene, type Stroke, snap } from "@/lib/studio/design";
import { raster, type Sources } from "./pixels";
export type Tool = Stroke["tool"] | "move" | "hand" | "pick";
type Props = {
  scene: Scene;
  src: Sources;
  tool: Tool;
  size: number;
  selected?: string;
  select: (id: string) => void;
  change: (id: string, patch: Partial<Item>) => void;
  mask?: HTMLCanvasElement;
  stroke: (s: Stroke) => void;
  pick: (c: string) => void;
  zoom: number;
  setZoom: (n: number) => void;
};
function Sprite({
  l,
  src,
  editable,
  select,
  change,
  scale,
  scene,
}: {
  l: Item;
  src: Sources;
  editable: boolean;
  select: Props["select"];
  change: Props["change"];
  scale: number;
  scene: Scene;
}) {
  const image = useMemo(() => raster(l, src), [l, src]);
  const node = useRef<Konva.Image>(null);
  useEffect(() => {
    const n = node.current;
    if (!n || !editable) return;
    // Alpha hit testing skips transparent holes in foreground cutouts.
    const ratio = Math.min(1, 2048 / Math.max(l.w, l.h));
    n.cache({ pixelRatio: ratio, hitCanvasPixelRatio: ratio });
    n.drawHitFromCache(8);
    return () => {
      n.clearCache();
    };
  }, [image, editable, l.w, l.h]);
  const x = l.x + l.w / 2,
    y = l.y + l.h / 2;
  return (
    <KImage
      ref={node}
      id={l.id}
      image={image}
      width={l.w}
      height={l.h}
      x={x}
      y={y}
      offsetX={l.w / 2}
      offsetY={l.h / 2}
      rotation={l.rotation}
      scaleX={l.flipX ? -1 : 1}
      scaleY={l.flipY ? -1 : 1}
      opacity={l.opacity}
      globalCompositeOperation={l.blend}
      listening={editable}
      draggable={editable && !l.locked}
      onPointerDown={() => select(l.id)}
      onDragMove={(e) => {
        const n = e.target;
        n.x(snap(n.x() - l.w / 2, l.w, scene.width, 5 / scale) + l.w / 2);
        n.y(snap(n.y() - l.h / 2, l.h, scene.height, 5 / scale) + l.h / 2);
      }}
      onDragEnd={(e) =>
        change(l.id, {
          x: Math.round(e.target.x() - l.w / 2),
          y: Math.round(e.target.y() - l.h / 2),
        })
      }
      onTransformEnd={(e) => {
        const n = e.target,
          w = Math.max(1, Math.round(l.w * Math.abs(n.scaleX()))),
          h = Math.max(1, Math.round(l.h * Math.abs(n.scaleY())));
        const patch = {
          x: Math.round(n.x() - w / 2),
          y: Math.round(n.y() - h / 2),
          w,
          h,
          rotation: n.rotation(),
          flipX: n.scaleX() < 0,
          flipY: n.scaleY() < 0,
        };
        n.scale({ x: l.flipX ? -1 : 1, y: l.flipY ? -1 : 1 });
        change(l.id, patch);
      }}
    />
  );
}

export default function Board(p: Props) {
  const host = useRef<HTMLDivElement>(null),
    stage = useRef<Konva.Stage>(null),
    tr = useRef<Konva.Transformer>(null);
  const [view, setView] = useState({ w: 800, h: 600 }),
    [pan, setPan] = useState({ x: 0, y: 0 });
  const [draft, setDraft] = useState<Stroke>(),
    pinch = useRef(0);
  const { scene: s, tool, selected } = p;
  const scale = Math.max(
    0.001,
    Math.min((view.w - 56) / s.width, (view.h - 56) / s.height) * p.zoom,
  );
  const x = (view.w - s.width * scale) / 2 + pan.x,
    y = (view.h - s.height * scale) / 2 + pan.y;
  useEffect(() => {
    const observer = new ResizeObserver(([e]) =>
      setView({ w: e.contentRect.width, h: e.contentRect.height }),
    );
    observer.observe(host.current!);
    return () => observer.disconnect();
  }, []);
  useEffect(() => {
    const n = stage.current?.findOne("#" + selected);
    tr.current?.nodes(n && tool === "move" && n.draggable() ? [n] : []);
  }, [selected, tool, s, scale]);
  function point() {
    const q = stage.current?.getPointerPosition();
    return q ? [(q.x - x) / scale, (q.y - y) / scale] : [0, 0];
  }
  function start() {
    if (tool === "pick") {
      const a = stage.current!,
        pt = a.getPointerPosition()!;
      const color = a
        .getLayers()[0]
        .getCanvas()
        .getContext()
        .getImageData(
          Math.floor(pt.x * a.getLayers()[0].getCanvas().getPixelRatio()),
          Math.floor(pt.y * a.getLayers()[0].getCanvas().getPixelRatio()),
          1,
          1,
        ).data;
      p.pick(
        "#" +
          Array.from(color.slice(0, 3))
            .map((n) => n.toString(16).padStart(2, "0"))
            .join(""),
      );
      return;
    }
    if (tool !== "move" && tool !== "hand")
      setDraft({ tool, points: point(), size: p.size });
  }
  function finish() {
    if (draft) {
      p.stroke(draft);
      setDraft(undefined);
    }
  }
  function zoom(n: number) {
    p.setZoom(Math.max(0.1, Math.min(16, n)));
  }
  const pts = draft?.points || [];
  return (
    <div className="design-board" ref={host}>
      <Stage
        width={view.w}
        height={view.h}
        ref={stage}
        draggable={tool === "hand"}
        onDragEnd={(e) => {
          if (e.target === stage.current) {
            setPan({ x: pan.x + e.target.x(), y: pan.y + e.target.y() });
            e.target.position({ x: 0, y: 0 });
          }
        }}
        onPointerDown={start}
        onPointerMove={() => {
          if (draft)
            setDraft({ ...draft, points: [...draft.points, ...point()] });
        }}
        onPointerUp={finish}
        onPointerLeave={finish}
        onWheel={(e) => {
          e.evt.preventDefault();
          zoom(p.zoom * (e.evt.deltaY > 0 ? 0.9 : 1.1));
        }}
        onTouchMove={(e) => {
          const t = e.evt.touches;
          if (t.length !== 2) return;
          e.evt.preventDefault();
          setDraft(undefined);
          const d = Math.hypot(
            t[0].clientX - t[1].clientX,
            t[0].clientY - t[1].clientY,
          );
          if (pinch.current) zoom((p.zoom * d) / pinch.current);
          pinch.current = d;
        }}
        onTouchEnd={() => {
          pinch.current = 0;
        }}
      >
        <Layer>
          <Group
            x={x}
            y={y}
            scaleX={scale}
            scaleY={scale}
            clipWidth={s.width}
            clipHeight={s.height}
          >
            {s.layers
              .filter((l) => !l.hidden)
              .map((l) => (
                <Sprite
                  key={l.id}
                  l={l}
                  src={p.src}
                  scene={s}
                  scale={scale}
                  select={p.select}
                  change={p.change}
                  editable={tool === "move"}
                />
              ))}
          </Group>
        </Layer>
        <Layer>
          <Group x={x} y={y} scaleX={scale} scaleY={scale} listening={false}>
            <Rect
              width={s.width}
              height={s.height}
              stroke="#85858c"
              strokeWidth={1 / scale}
            />
            {p.mask && <KImage image={p.mask} opacity={0.47} />}
            {draft &&
              (draft.tool === "rect" ? (
                <Rect
                  x={pts[0]}
                  y={pts[1]}
                  width={pts.at(-2)! - pts[0]}
                  height={pts.at(-1)! - pts[1]}
                  fill="#8771ff77"
                />
              ) : (
                <Line
                  points={pts}
                  closed={draft.tool === "lasso"}
                  fill="#8771ff77"
                  stroke={draft.tool === "erase" ? "#f87171" : "#a28aff"}
                  opacity={0.7}
                  strokeWidth={draft.tool === "lasso" ? 2 / scale : draft.size}
                  lineCap="round"
                  lineJoin="round"
                />
              ))}
          </Group>
          <Transformer
            ref={tr}
            anchorSize={9}
            borderStroke="#ad98ff"
            anchorStroke="#ad98ff"
            rotateAnchorOffset={24}
          />
        </Layer>
      </Stage>
      <div className="design-zoom">
        <button onClick={() => zoom(p.zoom / 1.2)}>−</button>
        <button
          onClick={() => {
            setPan({ x: 0, y: 0 });
            zoom(1);
          }}
          title="适应窗口"
        >
          {Math.round(scale * 100)}%
        </button>
        <button onClick={() => zoom(p.zoom * 1.2)}>＋</button>
        <button onClick={() => zoom(p.zoom / scale)}>1:1</button>
        <span>
          {s.width} × {s.height}
        </span>
      </div>
    </div>
  );
}
