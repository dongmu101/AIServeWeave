export type Rect = { x: number; y: number; w: number; h: number };
export type Item = Rect & {
  id: string;
  name: string;
  asset?: string;
  mask?: string;
  maskOff?: boolean;
  feather?: number;
  group?: string;
  text?: string;
  path?: string;
  color?: string;
  family?: string;
  fontSize?: number;
  rotation: number;
  flipX?: boolean;
  flipY?: boolean;
  opacity: number;
  hidden?: boolean;
  locked?: boolean;
  blend: GlobalCompositeOperation;
};
export type Scene = {
  width: number;
  height: number;
  layers: Item[];
  history: { id: string; prompt: string; mode: string; svg?: string }[];
  cover?: string;
};
export type Project = {
  id: string;
  cover?: string;
  name: string;
  version: number;
  document: Scene;
  updated_at: string;
};
export type Stroke = {
  tool: "brush" | "erase" | "lasso" | "rect";
  points: number[];
  size: number;
};
export const blank = (): Scene => ({
  width: 1024,
  height: 1024,
  layers: [],
  history: [],
});
export function item(name: string, w: number, h: number): Item {
  return {
    id: crypto.randomUUID(),
    name,
    x: 0,
    y: 0,
    w,
    h,
    rotation: 0,
    opacity: 1,
    blend: "source-over",
  };
}
export function validSize(w: number, h: number) {
  return (
    Number.isInteger(w) &&
    Number.isInteger(h) &&
    w > 0 &&
    h > 0 &&
    w <= 16384 &&
    h <= 16384 &&
    w * h <= 67108864
  );
}
// Fit the crop around the selection, preserving coordinates at both edges.
// Only resample if the selected pixels themselves cannot fit the provider envelope.
export function editRegion(width: number, height: number, box: Rect) {
  const area = 4194304;
  const bounds = (pad: number) => {
    let w = Math.min(width, box.w + 2 * pad),
      h = Math.min(height, box.h + 2 * pad);
    w = Math.max(w, Math.ceil(h / 8));
    h = Math.max(h, Math.ceil(w / 8));
    if (w * h < 250000) {
      const scale = Math.sqrt(250000 / (w * h));
      w = Math.ceil(w * scale);
      h = Math.ceil(h * scale);
    }
    return {
      w,
      h,
      x: Math.max(0, Math.min(width - w, Math.floor(box.x + (box.w - w) / 2))),
      y: Math.max(0, Math.min(height - h, Math.floor(box.y + (box.h - h) / 2))),
    };
  };
  let region = bounds(0);
  for (let pad = 128; pad >= 1; pad = Math.floor(pad / 2)) {
    const test = bounds(pad);
    if (test.w * test.h <= area) {
      region = test;
      break;
    }
  }
  if (
    width * height <= area &&
    width * height >= 250000 &&
    Math.max(width, height) <= 8 * Math.min(width, height)
  )
    region = { x: 0, y: 0, w: width, h: height };
  const scale = Math.min(1, Math.sqrt(area / (region.w * region.h)));
  const w = Math.floor(region.w * scale),
    h = Math.floor(region.h * scale);
  return {
    ...region,
    width: Math.min(w, h * 8),
    height: Math.min(h, w * 8),
    scaled: scale < 1,
  };
}
export function ensureScene(doc: Scene) {
  if (
    !doc ||
    !validSize(doc.width, doc.height) ||
    !Array.isArray(doc.layers) ||
    !Array.isArray(doc.history) ||
    doc.layers.some(
      (l) =>
        !validSize(l.w, l.h) ||
        ![l.x, l.y, l.rotation, l.opacity].every(Number.isFinite),
    )
  )
    throw Error("工程数据无效");
  return doc;
}
export function snap(
  n: number,
  extent: number,
  canvas: number,
  tolerance: number,
) {
  return (
    [0, (canvas - extent) / 2, canvas - extent].find(
      (v) => Math.abs(v - n) < tolerance,
    ) ?? n
  );
}
