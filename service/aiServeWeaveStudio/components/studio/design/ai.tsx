"use client";
import { useEffect, useState } from "react";
import { Sparkles, Paperclip, X } from "lucide-react";
import { item, type Scene, type Item } from "@/lib/studio/design";
import {
  generate,
  request,
  file,
  resultUrl,
  type Profile,
  type RunAsset,
} from "./api";
import {
  blob,
  canvas,
  context,
  compose,
  prepareMask,
  type Sources,
} from "./pixels";
import { imageCharge } from "@/lib/studio/flow-catalog";
import { parseVector } from "./svg";
const tools = {
  edit: ["自由改图", ""],
  create: ["文生图", ""],
  mask: ["局部重绘", "只修改选区，保持光照和透视一致。"],
  remove: ["消除物体", "移除选区内的物体，自然补全背景。"],
  replace: ["替换物体", "将选区内的物体替换为"],
  color: ["修改颜色", "仅更改目标颜色，保留材质和纹理。"],
  text: ["修改文字", "保留原有排版，修改文字为"],
  background: ["更换背景", "保留主体，将背景更换为"],
  cutout: ["透明抠图", "移除背景，仅保留主体和自然边缘。"],
  style: ["风格迁移", "以附加参考图的视觉风格重绘第一张图。"],
  expand: ["智能扩图", "自然延续画面内容，补全周边区域。"],
  layers: ["拆分图层", "分离主体和各个独立物体，补全背景，保持图层对齐。"],
  svg: ["分层 SVG", ""],
  upscale: ["超分放大", ""],
};
type Action = keyof typeof tools;
type Props = {
  scene: Scene;
  src: Sources;
  selected?: string;
  mask?: HTMLCanvasElement;
  add: (s: Scene, id: string) => void;
  store: (b: Blob, image?: boolean, source?: RunAsset) => Promise<string>;
  color: string;
  busy: boolean;
  setBusy: (s: string) => void;
  notify: (s: string) => void;
  editSelection: () => void;
};
export default function Ai(p: Props) {
  const [models, setModels] = useState<Profile[]>([]),
    [model, setModel] = useState(""),
    [action, choose] = useState<Action>("edit"),
    [prompt, setPrompt] = useState(""),
    [ratio, setRatio] = useState("auto"),
    [resolution, setResolution] = useState("2K"),
    [refs, setRefs] = useState<File[]>([]),
    [run, setRun] = useState(""),
    [scope, setScope] = useState("整图"),
    [count, setCount] = useState(1),
    [transparent, setTransparent] = useState(false);
  const [catalog, setCatalog] = useState("正在查询模型…");
  const profile = models.find((m) => m.id === model);
  useEffect(() => {
    let alive = true;
    request<{ data: Profile[] }>("image-models")
      .then((r) => {
        if (!alive) return;
        const options = r.data.filter((m) => m.studio?.modes?.includes("mask"));
        setModels(options);
        setModel(options[0]?.id || "");
        setCatalog("暂无已授权的高级图像模型，请联系管理员启用图片编辑模型");
      })
      .catch(() => setCatalog("模型目录暂不可用"));
    return () => {
      alive = false;
    };
  }, []);
  const special =
    action === "layers" || action === "svg" || action === "upscale";
  const masked =
    ["mask", "remove", "replace", "expand"].includes(action) ||
    (!special &&
      action !== "create" &&
      action !== "cutout" &&
      scope === "选区");
  const mode = masked ? "mask" : special ? action : "generate";
  const canTransparent = profile?.studio.transparent !== false;
  const maxCount = profile?.studio.max_count ?? 4;
  const tiers =
    action === "upscale"
      ? ["2K", "4K", "8K"]
      : special
        ? ["1K", "2K"]
        : (profile?.studio.resolutions ?? ["1K", "2K", "4K", "8K"]);
  const autoSize = mode === "generate" && profile?.provider === "openai" && ratio === "auto";
  const tier = tiers.includes(resolution) ? resolution : tiers[0];
  const quantity = tier === "8K" ? 1 : Math.min(count, maxCount);
  const supports = (a: Action) => {
    if (a === "cutout") return canTransparent;
    if (["layers", "svg", "upscale"].includes(a)) return profile?.studio.modes.includes(a);
    return true;
  };
  function select(a: Action) {
    choose(a);
    if (scope === "选区" && ["layers", "svg", "upscale", "cutout"].includes(a))
      setScope("整图");
    setResolution("2K");
    setCount(1);
    if (["mask", "remove", "replace"].includes(a)) p.editSelection();
  }
  async function submit() {
    const s = p.scene,
      layerOnly = scope === "图层" && action !== "create" && !masked;
    if (layerOnly && !p.selected) throw Error("请先选择图层");
    const desc =
      action === "upscale"
        ? ""
        : (
            tools[action][1] +
            (action === "color" ? p.color + " " : "") +
            prompt
          ).trim();
    const base =
      action !== "create" && s.layers.length
        ? compose(s, p.src, layerOnly ? p.selected : undefined)
        : undefined;
    const inputs: Blob[] = [];
    const opts: Record<string, unknown> = { mode };
    let region: Awaited<ReturnType<typeof prepareMask>> | undefined;
    let width = s.width,
      height = s.height,
      offsetX = 0,
      offsetY = 0;
    if (masked) {
      if (!base) throw Error("请先导入一张图片");
      if (action === "expand") {
        offsetX = Math.round(width * 0.2);
        offsetY = Math.round(height * 0.2);
        width += offsetX * 2;
        height += offsetY * 2;
        const b = canvas(width, height),
          m = canvas(width, height);
        context(b).drawImage(base, offsetX, offsetY);
        const g = context(m);
        g.fillStyle = "white";
        g.fillRect(0, 0, width, height);
        g.clearRect(offsetX, offsetY, s.width, s.height);
        region = await prepareMask(b, m);
      } else {
        if (!p.mask) throw Error("请先在画布上绘制选区");
        region = await prepareMask(base, p.mask);
      }
      inputs.push(region.base);
      opts.format = "png";
    } else {
      if (!autoSize) opts.resolution = tier;
      if (base) {
        let input = await blob(base);
        if (
          input.size > 20 * 1024 ** 2 &&
          confirm(
            "合成图片超过 20 MiB。是否以 JPEG 提交？透明区域会填白，工程原图保持不变。",
          )
        ) {
          const g = context(base);
          g.globalCompositeOperation = "destination-over";
          g.fillStyle = "#fff";
          g.fillRect(0, 0, base.width, base.height);
          input = await blob(base, "image/jpeg");
        }
        inputs.push(input);
      }
      if (mode === "generate") {
        opts.ratio = ratio;
        opts.count = quantity;
        if (canTransparent && (action === "cutout" || transparent)) {
          opts.background = "transparent";
          opts.format = "png";
        }
      }
    }
    inputs.push(...refs);
    if (!desc && mode !== "upscale" && !(mode === "svg" && inputs.length))
      throw Error("请填写编辑指令");
    if (!inputs.length && ["layers", "upscale"].includes(mode))
      throw Error("请提供原图");
    if (
      action === "layers" &&
      !confirm(
        "APIMart 将按 7 张图片预扣费用，完成后按实际用量结算。确认拆分图层？",
      )
    )
      return;
    if (action === "upscale" && tier === "8K")
      for (const input of inputs) {
        const bitmap = await createImageBitmap(input);
        const area = bitmap.width * bitmap.height;
        bitmap.close();
        if (area <= 2097152)
          throw Error("8K 超分的每张原图必须大于 2,097,152 像素");
      }
    const result = await generate(
      model,
      desc,
      opts,
      inputs,
      region?.mask,
      setRun,
    );
    const layers: Item[] = [];
    let svg: string | undefined;
    let fallback = false;
    for (const output of result.items) {
      const source = { run_id: result.id, artifact_id: output.artifact_id };
      const data = await file(resultUrl(result.id, output.artifact_id));
      if (output.kind === "file") {
        svg = await p.store(data, false, source);
        const vector = await parseVector(data, p.store).catch(() => null);
        if (vector) {
          width = vector.width;
          height = vector.height;
          layers.push(...vector.layers);
        } else fallback = true;
        continue;
      }
      if (svg && layers.length) continue;
      const asset = await p.store(data, true, source);
      const im = p.src.get(asset)!;
      const name =
        action === "layers"
          ? layers.length
            ? "主体 " + layers.length
            : "背景"
          : tools[action][0] + " " + (layers.length + 1);
      const l = { ...item(name, im.naturalWidth, im.naturalHeight), asset };
      if (region) {
        const { x, y, w, h } = region.area;
        Object.assign(l, { x, y, w, h });
        l.mask = await p.store(region.clip);
      } else if (!layers.length) {
        width = l.w;
        height = l.h;
      }
      if (action !== "layers" && layers.length) l.hidden = true;
      layers.push(l);
    }
    if (!layers.length) throw Error("结果尚未就绪，请打开图像历史查看");
    const original = s.layers.map((l) => ({
      ...l,
      x: l.x + offsetX,
      y: l.y + offsetY,
      hidden: region
        ? l.hidden
        : layerOnly
          ? l.hidden || l.id === p.selected
          : true,
    }));
    const scene = {
      ...s,
      width,
      height,
      layers: [...original, ...layers],
      history: [
        ...s.history,
        { id: result.id, prompt: desc, mode: action, svg },
      ],
    };
    p.add(scene, action === "layers" ? layers.at(-1)!.id : layers[0].id);
    p.notify(
      fallback
        ? "复杂 SVG 已保留原件，画布显示 PNG 预览"
        : "已添加 " + layers.length + " 个图层，原图已保留",
    );
  }
  return (
    <div className="design-stack">
      <div className="design-row">
        <Sparkles size={17} />
        <strong>AI 图片工具</strong>
      </div>
      {profile ? (
        <select
          aria-label="模型"
          value={model}
          onChange={(e) => {
            setModel(e.target.value);
            setTransparent(false);
            setRatio("auto");
            select("edit");
          }}
        >
          {models.map((m) => (
            <option key={m.id} value={m.id}>
              {m.name || m.id}
            </option>
          ))}
        </select>
      ) : (
        <p>{catalog}</p>
      )}
      <div className="design-tools">
        {(Object.keys(tools) as Action[]).filter(supports).map((a) => (
          <button key={a} aria-pressed={action === a} onClick={() => select(a)}>
            {tools[a][0]}
          </button>
        ))}
      </div>
      {action !== "create" && action !== "expand" && (
        <label>
          编辑范围
          <select
            value={masked ? "选区" : scope}
            disabled={["mask", "remove", "replace"].includes(action)}
            onChange={(e) => {
              setScope(e.target.value);
              if (e.target.value === "选区") p.editSelection();
            }}
          >
            {["整图", "图层", "选区"].map((v) => (
              <option
                disabled={v === "选区" && (special || action === "cutout")}
                key={v}
              >
                {v}
              </option>
            ))}
          </select>
        </label>
      )}
      {action !== "upscale" && (
        <textarea
          rows={4}
          aria-label="编辑指令"
          value={prompt}
          onChange={(e) => setPrompt(e.target.value)}
          placeholder={tools[action][1] || "描述希望看到的画面或修改…"}
        />
      )}
      {action === "color" && <p>目标色 {p.color} · 在工具栏选择颜色</p>}
      {masked ? (
        <p>仅显示选区内的修改。可在图层面板调整羽化或关闭蒙版查看完整结果。</p>
      ) : (
        <div className="design-row">
          <select
            aria-label="分辨率"
            disabled={autoSize}
            value={autoSize ? "自动" : tier}
            onChange={(e) => setResolution(e.target.value)}
          >
            {autoSize && <option>自动</option>}
            {tiers.map((t) => (
              <option key={t}>{t}</option>
            ))}
          </select>
          {mode === "generate" && (
            <>
              <select
                aria-label="比例"
                value={ratio}
                onChange={(e) => setRatio(e.target.value)}
              >
                {(profile?.studio.ratios || ["auto"]).map((t) => (
                  <option key={t} value={t}>
                    {t === "auto" ? "自动" : t}
                  </option>
                ))}
              </select>
              <select
                aria-label="生成数量"
                value={quantity}
                disabled={tier === "8K" || maxCount === 1}
                onChange={(e) => setCount(+e.target.value)}
              >
                {[1, 2, 3, 4].slice(0, maxCount).map((n) => (
                  <option key={n} value={n}>
                    {n} 张
                  </option>
                ))}
              </select>
            </>
          )}
        </div>
      )}
      {autoSize && <p>选择固定比例后可指定分辨率。</p>}
      {mode === "generate" && canTransparent && (
        <label>
          <input
            type="checkbox"
            checked={transparent || action === "cutout"}
            disabled={action === "cutout"}
            onChange={(e) => setTransparent(e.target.checked)}
          />
          透明 PNG
        </label>
      )}
      <label className="design-upload">
        <Paperclip size={15} />
        {action === "upscale" ? "批量上传" : "添加参考图"} · {refs.length} 张
        <input
          hidden
          type="file"
          multiple
          accept="image/jpeg,image/png,image/webp"
          onChange={(e) => {
            setRefs([...refs, ...Array.from(e.target.files || [])]);
            e.target.value = "";
          }}
        />
      </label>
      {refs.map((f, i) => (
        <button key={i} onClick={() => setRefs(refs.filter((_, j) => j !== i))}>
          {f.name}
          <X size={12} />
        </button>
      ))}
      <button
        className="design-primary"
        disabled={!profile || p.busy}
        onClick={async () => {
          p.setBusy("正在处理图片…");
          try {
            await submit();
          } catch (e) {
            p.notify(e instanceof Error ? e.message : "生成失败");
          } finally {
            setRun("");
            p.setBusy("");
          }
        }}
      >
        <Sparkles size={16} />
        {run ? "生成中…" : "开始" + tools[action][0]}
      </button>
      {run && (
        <button
          onClick={() =>
            request("runs/" + run + "/cancel", "POST", {})
              .then(() => p.notify("已请求停止，上游仍可能计费"))
              .catch(() => p.notify("停止失败，请在历史中重试"))
          }
        >
          停止任务
        </button>
      )}
      <p>
        {profile && imageCharge(profile, "上游可能按用量计费")}
        {action === "layers" ? "拆层按 7 张图预扣。" : ""}
      </p>
    </div>
  );
}
