import { item, type Item, validSize } from "@/lib/studio/design";

// Only translate a small geometry vocabulary. No node is mounted, and no
// stylesheet, event handler, URL, foreignObject or external resource is used.
export async function parseVector(
  file: Blob,
  store: (data: Blob) => Promise<string>,
) {
  const xml = await file.text();
  if (
    /<!DOCTYPE|<!ENTITY|<script|<foreignObject|\son\w+\s*=|url\s*\(/i.test(xml)
  )
    return null;
  const root = new DOMParser().parseFromString(
    xml,
    "image/svg+xml",
  ).documentElement;
  if (root.localName !== "svg" || root.querySelectorAll("*").length > 500)
    return null;
  const box = root.getAttribute("viewBox")?.trim().split(/[ ,]+/).map(Number);
  const w = Math.ceil(
      box?.[2] || parseFloat(root.getAttribute("width") || "0"),
    ),
    h = Math.ceil(box?.[3] || parseFloat(root.getAttribute("height") || "0"));
  if (!validSize(w, h)) return null;
  const layers: Item[] = [];
  let pixels = 0;
  const walk = async (
    parent: Element,
    group?: string,
    fill = "#000000",
    ox = -(box?.[0] || 0),
    oy = -(box?.[1] || 0),
  ): Promise<boolean> => {
    for (const e of Array.from(parent.children)) {
      const a = (k: string) => e.getAttribute(k) || "",
        n = (k: string) => Number(a(k) || 0);
      const tag = e.localName;
      if (["title", "desc", "metadata"].includes(tag)) continue;
      if (
        ["filter", "clip-path", "mask", "style", "class", "stroke"].some(
          (k) => a(k) && a(k) !== "none",
        )
      )
        return false;
      const offset = a("transform").match(
        /^translate\(\s*([-\d.]+)(?:[ ,]+([-\d.]+))?\s*\)$/,
      );
      if (a("transform") && !offset) return false;
      const dx = ox + Number(offset?.[1] || 0),
        dy = oy + Number(offset?.[2] || 0),
        color = a("fill") || fill;
      if (tag === "g") {
        if (!(await walk(e, group || crypto.randomUUID(), color, dx, dy)))
          return false;
        continue;
      }
      const l = item(a("id") || tag, w, h);
      l.group = group;
      l.x = dx + n("x");
      l.y = dy + n("y");
      l.color = color;
      l.opacity = a("opacity") ? n("opacity") : 1;
      if (
        !CSS.supports("color", color) ||
        ![l.x, l.y, l.opacity].every(Number.isFinite)
      )
        return false;
      if (tag === "text" && !e.children.length) {
        l.text = e.textContent || "";
        l.fontSize = parseFloat(a("font-size")) || 16;
        l.family = a("font-family") || "sans-serif";
        l.y -= l.fontSize;
        l.h = Math.ceil(l.fontSize * 1.5);
        l.w = Math.max(1, Math.ceil(l.fontSize * l.text.length * 1.2));
      } else if (tag === "path" && a("d")) {
        l.path = a("d");
      } else if (tag === "image" || tag === "rect") {
        l.w = Math.round(n("width"));
        l.h = Math.round(n("height"));
        if (tag === "image") {
          const data = a("href") || a("xlink:href");
          if (
            !/^data:image\/(png|jpeg|webp);base64,[a-zA-Z0-9+/=\s]+$/.test(data)
          )
            return false;
          const bytes = Uint8Array.from(atob(data.split(",")[1]), (c) =>
            c.charCodeAt(0),
          );
          l.asset = await store(
            new Blob([bytes], { type: data.slice(5, data.indexOf(";")) }),
          );
          delete l.color;
        }
      } else if (tag === "circle" || tag === "ellipse") {
        const rx = n("r") || n("rx"),
          ry = n("r") || n("ry");
        l.x += n("cx") - rx;
        l.y += n("cy") - ry;
        l.w = Math.ceil(2 * rx);
        l.h = Math.ceil(2 * ry);
        l.path = `M0 ${ry}a${rx} ${ry} 0 1 0 ${2 * rx} 0a${rx} ${ry} 0 1 0 ${-2 * rx} 0`;
      } else return false;
      pixels += l.w * l.h;
      if (
        !validSize(l.w, l.h) ||
        pixels > 67108864 ||
        l.opacity < 0 ||
        l.opacity > 1
      )
        return false;
      layers.push(l);
    }
    return true;
  };
  return (await walk(root)) && layers.length
    ? { width: w, height: h, layers }
    : null;
}
