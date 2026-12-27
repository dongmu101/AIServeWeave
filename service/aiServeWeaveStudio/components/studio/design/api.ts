import {
  blank,
  ensureScene,
  type Project,
  type Scene,
} from "@/lib/studio/design";
import { decode, type Sources } from "./pixels";
const base = "/api/studio/";
export const projects = "image-projects";
const part = (s: string) => {
  if (!/^[\w-]{1,128}$/.test(s)) throw Error("无效的素材地址");
  return s;
};
export function projectPath(id: string) {
  return projects + "/" + part(id);
}
export function assetUrl(id: string, asset: string) {
  return base + projectPath(id) + "/assets/" + part(asset);
}
export function resultUrl(run: string, asset: string) {
  return base + "runs/" + part(run) + "/artifacts/" + part(asset);
}
export async function request<T>(
  path: string,
  method = "GET",
  value?: unknown,
): Promise<T> {
  const data = value instanceof FormData;
  const res = await fetch(base + path, {
    method,
    cache: "no-store",
    headers: !data && value ? { "Content-Type": "application/json" } : {},
    body: data ? value : value ? JSON.stringify(value) : undefined,
  });
  if (res.status === 401) throw Error("登录已过期，请重新登录");
  if (res.status === 409)
    throw Error("工程版本冲突或保存数量已达上限，请另存为或刷新");
  if (res.status === 413) throw Error("文件过大，请减小图片或工程尺寸");
  if (res.status === 404) throw Error("工程或素材已不存在");
  if (!res.ok)
    throw Error(
      res.status === 400
        ? "输入或模型参数不符合要求，请检查图片尺寸、数量和模式"
        : "服务暂不可用，请检查连接和对象存储",
    );
  return res.json();
}
export async function file(url: string) {
  const r = await fetch(url);
  if (!r.ok) throw Error("素材读取失败，请检查保留期或访问权限");
  return r.blob();
}
export async function create(name = "未命名工程") {
  const { project } = await request<{ project: Project }>(projects, "POST", {
    name,
    document: blank(),
  });
  return project;
}
export async function hydrate(project: Project, src: Sources) {
  const scene = ensureScene(project.document);
  const assets = new Set(scene.layers.flatMap((l) => [l.asset, l.mask]));
  for (const a of assets)
    if (a && !src.has(a))
      src.set(a, await decode(await file(assetUrl(project.id, a))));
}
export type RunAsset = { run_id: string; artifact_id: string };
export async function upload(id: string, data: Blob, source?: RunAsset) {
  if (source)
    return (
      await request<{ id: string }>(projectPath(id) + "/assets", "POST", source)
    ).id;
  const f = new FormData();
  f.append("file", data, "asset");
  const res = await request<{ id: string }>(
    projectPath(id) + "/assets",
    "POST",
    f,
  );
  return res.id;
}
export async function duplicate(id: string, name: string, scene: Scene) {
  const next = await create(name + " 副本");
  const copy = structuredClone(scene),
    ids = new Map<string, string>();
  const clone = async (a: string) => {
    if (!ids.has(a))
      ids.set(a, await upload(next.id, await file(assetUrl(id, a))));
    return ids.get(a)!;
  };
  try {
    for (const l of copy.layers) {
      if (l.asset) l.asset = await clone(l.asset);
      if (l.mask) l.mask = await clone(l.mask);
    }
    for (const h of copy.history) if (h.svg) h.svg = await clone(h.svg);
    if (copy.cover) copy.cover = await clone(copy.cover);
    await request(projectPath(next.id), "PATCH", {
      name: next.name,
      base_version: next.version,
      document: copy,
    });
    return next.id;
  } catch (e) {
    await request(projectPath(next.id), "DELETE").catch(() => {});
    throw e;
  }
}
export type Profile = {
  id: string;
  name: string;
  provider?: string;
  studio: { ratios: string[]; resolutions: string[]; modes: string[]; transparent?: boolean; max_count?: number };
};
type Output = { artifact_id: string; filename: string; kind: string };
type Run = {
  id: string;
  status: string;
  steps?: Array<{ outputs?: { artifacts?: string } }>;
};
export async function generate(
  model: string,
  prompt: string,
  studio: Record<string, unknown>,
  refs: Blob[],
  mask: Blob | undefined,
  onStart: (id: string) => void,
) {
  if (
    refs.length > 14 ||
    refs.some((b) => b.size > 20 * 1024 ** 2) ||
    refs.reduce((n, b) => n + b.size, 0) > 64 * 1024 ** 2 ||
    (mask?.size ?? 0) > 20 * 1024 ** 2
  )
    throw Error(
      "最多 14 张图片，每张及蒙版不超过 20 MiB，参考图合计不超过 64 MiB",
    );
  const form = new FormData();
  form.append(
    "request",
    JSON.stringify({ kind: "image", params: { model, prompt, studio } }),
  );
  refs.forEach((b, i) =>
    form.append(
      "ref_" + (i + 1),
      b,
      "reference." +
        (b.type === "image/jpeg"
          ? "jpg"
          : b.type === "image/webp"
            ? "webp"
            : "png"),
    ),
  );
  if (mask) form.append("mask", mask, "mask.png");
  let run = await request<Run>("generations/start", "POST", form);
  onStart(run.id);
  while (run.status === "running" || run.status === "pending") {
    await new Promise((r) => setTimeout(r, 1800));
    run = await request<Run>("runs/" + part(run.id));
  }
  if (run.status !== "succeeded")
    throw Error(
      run.status === "canceled"
        ? "已停止等待，上游任务可能仍会计费"
        : "图片任务失败，请查看生成历史并检查额度、图片及提示词",
    );
  const items: Output[] = JSON.parse(
    run.steps?.find((s) => s.outputs?.artifacts)?.outputs?.artifacts || "[]",
  );
  if (!items.length) throw Error("未获得图像产物");
  return { id: run.id, items };
}
