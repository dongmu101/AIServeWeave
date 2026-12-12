import {
  editRegion,
  validSize,
  type Item,
  type Scene,
  type Stroke,
  type Rect,
} from "@/lib/studio/design";

export type Sources = Map<string, HTMLImageElement>;
export function canvas(w: number, h: number) {
  if (!validSize(w, h)) throw Error("画布尺寸超出限制");
  const c = document.createElement("canvas");
  c.width = w;
  c.height = h;
  return c;
}
export function context(c: HTMLCanvasElement) {
  const ctx = c.getContext("2d");
  if (!ctx) throw Error("浏览器无法创建此尺寸的画布");
  return ctx;
}
export function blob(c: HTMLCanvasElement, type = "image/png") {
  return new Promise<Blob>((resolve, reject) =>
    c.toBlob(
      (b) => (b ? resolve(b) : reject(Error("导出失败，请减小画布尺寸"))),
      type,
      0.95,
    ),
  );
}
export async function decode(file: Blob) {
  const url = URL.createObjectURL(file);
  try {
    const im = new Image();
    im.src = url;
    await im.decode();
    if (!validSize(im.naturalWidth, im.naturalHeight)) throw Error("图片过大");
    return im;
  } finally {
    URL.revokeObjectURL(url);
  }
}

export function raster(l: Item, src: Sources) {
  const im = l.asset ? src.get(l.asset) : null;
  if (im && (!l.mask || l.maskOff) && !l.color) return im;
  const c = canvas(l.w, l.h),
    g = context(c);
  if (l.asset && !im) throw Error("图层素材未加载");
  g.fillStyle = l.color || "#ffffff";
  if (im) {
    g.drawImage(im, 0, 0, l.w, l.h);
    if (l.color) {
      g.globalCompositeOperation = "source-in";
      g.fillRect(0, 0, l.w, l.h);
    }
  } else if (l.text !== undefined) {
    const size = l.fontSize || 48;
    g.font = size + "px " + (l.family || "sans-serif");
    g.textBaseline = "top";
    l.text.split("\n").forEach((s, i) => g.fillText(s, 0, i * size * 1.2, l.w));
  } else if (l.path) g.fill(new Path2D(l.path));
  else g.fillRect(0, 0, l.w, l.h);
  if (l.mask && !l.maskOff) {
    const m = src.get(l.mask);
    if (!m) throw Error("蒙版未加载");
    g.globalCompositeOperation = "destination-in";
    if (l.feather) g.filter = "blur(" + l.feather + "px)";
    g.drawImage(m, 0, 0, l.w, l.h);
  }
  return c;
}
export function transform(l: Item) {
  return new DOMMatrix()
    .translate(l.x + l.w / 2, l.y + l.h / 2)
    .rotate(l.rotation)
    .scale(l.flipX ? -1 : 1, l.flipY ? -1 : 1)
    .translate(-l.w / 2, -l.h / 2);
}
export function compose(scene: Scene, src: Sources, only?: string) {
  const c = canvas(scene.width, scene.height),
    g = context(c);
  for (const l of scene.layers) {
    if (only ? l.id !== only : l.hidden) continue;
    g.save();
    g.setTransform(transform(l));
    g.globalAlpha = l.opacity;
    g.globalCompositeOperation = l.blend;
    g.drawImage(raster(l, src), 0, 0, l.w, l.h);
    g.restore();
  }
  return c;
}
export function selection(
  w: number,
  h: number,
  strokes: Stroke[],
  invert = false,
) {
  const c = canvas(w, h),
    g = context(c);
  g.lineJoin = g.lineCap = "round";
  g.strokeStyle = g.fillStyle = "#895bff";
  for (const { points: p, tool, size } of strokes) {
    g.globalCompositeOperation =
      tool === "erase" ? "destination-out" : "source-over";
    if (tool === "rect") {
      g.fillRect(p[0], p[1], p[p.length - 2] - p[0], p[p.length - 1] - p[1]);
      continue;
    }
    g.beginPath();
    g.moveTo(p[0], p[1]);
    for (let i = 2; i < p.length; i += 2) g.lineTo(p[i], p[i + 1]);
    if (tool === "lasso") {
      g.closePath();
      g.fill();
    } else {
      g.lineWidth = size;
      g.lineTo(p[p.length - 2] + 0.01, p[p.length - 1]);
      g.stroke();
    }
  }
  if (invert) {
    g.globalCompositeOperation = "xor";
    g.fillRect(0, 0, w, h);
  }
  return c;
}
export function bounds(mask: HTMLCanvasElement): Rect {
  const g = context(mask),
    w = mask.width,
    h = mask.height;
  let left = w,
    top = h,
    right = -1,
    bottom = -1;
  for (let y = 0; y < h; y += 128) {
    const buf = g.getImageData(0, y, w, Math.min(128, h - y)).data;
    for (let i = 3; i < buf.length; i += 4) {
      if (!buf[i]) continue;
      const x = (i >> 2) % w,
        row = y + Math.floor((i >> 2) / w);
      left = Math.min(left, x);
      right = Math.max(right, x);
      top = Math.min(top, row);
      bottom = Math.max(bottom, row);
    }
  }
  if (right < 0) throw Error("请先用画笔或套索选中要编辑的区域");
  return { x: left, y: top, w: right - left + 1, h: bottom - top + 1 };
}
export async function prepareMask(
  base: HTMLCanvasElement,
  mask: HTMLCanvasElement,
) {
  const area = editRegion(base.width, base.height, bounds(mask));
  if (
    area.scaled &&
    !confirm("选区超过官方蒙版像素上限。是否缩小选区处理后贴回原尺寸？")
  )
    throw Error("已取消缩放");
  const crop = (im: HTMLCanvasElement, bg?: string, native = false) => {
    const c = canvas(
        native ? area.w : area.width,
        native ? area.h : area.height,
      ),
      g = context(c);
    g.drawImage(im, area.x, area.y, area.w, area.h, 0, 0, c.width, c.height);
    if (bg) {
      if (im === mask) {
        g.globalCompositeOperation = "source-in";
        g.fillStyle = "#fff";
        g.fillRect(0, 0, c.width, c.height);
      }
      g.globalCompositeOperation = "destination-over";
      g.fillStyle = bg;
      g.fillRect(0, 0, c.width, c.height);
    }
    return c;
  };
  return {
    area,
    base: await blob(crop(base, "#fff")),
    mask: await blob(crop(mask, "#000")),
    clip: await blob(crop(mask, undefined, true)),
  };
}
