"use client";
import { useCallback, useState, useEffect, useRef, useMemo } from "react";
import {
  ArrowLeft,
  Brush,
  CopyPlus,
  Crop,
  Eraser,
  Hand,
  ImagePlus,
  Lasso,
  Maximize2,
  MousePointer2,
  Pipette,
  Redo2,
  Square,
  SquareDashed,
  Type,
  Undo2,
  Download,
  Layers3,
  Sparkles,
  History,
  Plus,
  Trash2,
  ChevronRight,
} from "lucide-react";
import {
  blank,
  ensureScene,
  item,
  type Scene,
  type Project,
  type Item,
  type Stroke,
} from "@/lib/studio/design";
import {
  assetUrl,
  create,
  duplicate,
  file,
  hydrate,
  projectPath,
  projects,
  request,
  resultUrl,
  upload,
  type RunAsset,
} from "./api";
import {
  blob,
  bounds,
  canvas,
  compose,
  context,
  decode,
  raster,
  selection,
  transform,
  type Sources,
} from "./pixels";
import Board, { type Tool } from "./board";
import Layers from "./layers";
import Ai from "./ai";
import "./design.css";
const home = "/media/design";
const message = (e: unknown) =>
  e instanceof Error ? e.message : "操作失败，请重试";
type Loaded = { project: Project; src: Sources; initial?: Scene };

async function addImage(
  id: string,
  src: Sources,
  b: Blob,
  name: string,
  decoded?: HTMLImageElement,
) {
  const im = decoded || (await decode(b)),
    asset = await upload(id, b);
  src.set(asset, im);
  return { ...item(name, im.naturalWidth, im.naturalHeight), asset };
}
export default function Workspace() {
  const [list, setList] = useState<Project[]>(),
    [loaded, setLoaded] = useState<Loaded>(),
    [error, notify] = useState(""),
    [working, work] = useState(false);
  const once = useRef(false);
  const start = useCallback(async (id?: string, source?: Blob) => {
    work(true);
    try {
      const image = source ? await decode(source) : undefined;
      const project = id
        ? (await request<{ project: Project }>(projectPath(id))).project
        : await create();
      const src: Sources = new Map();
      await hydrate(project, src);
      const layer = source
        ? await addImage(project.id, src, source, "原图", image)
        : undefined;
      history.replaceState(
        null,
        "",
        home + "?id=" + encodeURIComponent(project.id),
      );
      setLoaded({
        project,
        src,
        initial: layer
          ? {
              ...blank(),
              width: layer.w,
              height: layer.h,
              layers: [layer],
              cover: layer.asset,
            }
          : undefined,
      });
    } catch (e) {
      notify(message(e));
    } finally {
      work(false);
    }
  }, []);
  useEffect(() => {
    if (once.current) return;
    once.current = true;
    const q = new URLSearchParams(location.search),
      run = q.get("run"),
      asset = q.get("artifact"),
      id = q.get("id");
    async function init() {
      if (run && asset)
        return start(undefined, await file(resultUrl(run, asset)));
      if (id || q.has("new")) return start(id || undefined);
      setList((await request<{ items?: Project[] }>(projects)).items || []);
    }
    void init().catch((e) => notify(message(e)));
  }, [start]);
  if (loaded) return <Editor {...loaded} />;
  return (
    <main className="design design-home">
      <section>
        <a href="/media/image">
          <ArrowLeft />
          返回图像生成
        </a>
        <div className="design-intro">
          <div>
            <small>STUDIO / IMAGE</small>
            <h1>图片编辑</h1>
            <p>从一张照片或一段描述开始。涂抹选区，拆出主体，逐层创作。</p>
          </div>
          <div className="design-row">
            <button
              className="design-primary"
              disabled={working}
              onClick={() => void start()}
            >
              <Plus />
              新建工程
            </button>
            <label className="design-upload">
              <ImagePlus />
              打开图片
              <input
                hidden
                type="file"
                accept="image/png,image/jpeg,image/webp"
                onChange={(e) => {
                  const f = e.target.files?.[0];
                  if (f && !working) void start(undefined, f);
                }}
              />
            </label>
            <a href="/media/edit">
              PhotoCraft <ChevronRight />
            </a>
          </div>
        </div>
        <h2>我的工程</h2>
        {error && (
          <p role="alert">
            {error} <a href={home}>返回工程库</a>
          </p>
        )}
        {working || (!list && !error) ? <p>正在准备工程…</p> : null}
        {list?.length === 0 && <p>尚无工程。新建后将自动保存到当前账号。</p>}
        <div className="project-grid">
          {list?.map((p) => (
            <article key={p.id}>
              <button disabled={working} onClick={() => void start(p.id)}>
                <span
                  className="project-preview"
                  style={
                    p.cover
                      ? {
                          backgroundImage:
                            "url(" + assetUrl(p.id, p.cover) + ")",
                        }
                      : {}
                  }
                >
                  {!p.cover && <Layers3 />}
                </span>
                <strong>{p.name}</strong>
                <small>
                  v{p.version} · {new Date(p.updated_at).toLocaleString()}
                </small>
              </button>
              <button
                title="删除工程"
                onClick={async () => {
                  if (!confirm("永久删除此工程和所有历史版本？")) return;
                  try {
                    await request(projectPath(p.id), "DELETE");
                    setList(list.filter((x) => x.id !== p.id));
                  } catch (e) {
                    notify(message(e));
                  }
                }}
              >
                <Trash2 />
              </button>
            </article>
          ))}
        </div>
      </section>
    </main>
  );
}

const toolbar = [
  ["move", "移动", MousePointer2],
  ["hand", "平移", Hand],
  ["rect", "框选", SquareDashed],
  ["lasso", "套索", Lasso],
  ["brush", "画笔", Brush],
  ["erase", "橡皮", Eraser],
  ["pick", "吸管", Pipette],
] as const;

function Editor({ project, src, initial }: Loaded) {
  const { id } = project;
  const [doc, setDoc] = useState(initial || project.document),
    [name, rename] = useState(project.name);
  const [busy, work] = useState(""),
    [note, notify] = useState(""),
    [tab, panel] = useState("AI 编辑");
  const [selected, select] = useState(doc.layers.at(-1)?.id || ""),
    [tool, setTool] = useState<Tool>("move");
  const [strokes, draw] = useState<Stroke[]>([]),
    [undone, undoStroke] = useState<Stroke[]>([]),
    [invert, reverse] = useState(false),
    [size, setSize] = useState(48);
  const [zoom, setZoom] = useState(1),
    [color, setColor] = useState("#997bff"),
    [format, setFormat] = useState("png");
  const [compare, showOriginal] = useState(false),
    [versions, setVersions] = useState<Project[]>([]);
  const [past, back] = useState<Scene[]>([]),
    [future, forward] = useState<Scene[]>([]);
  const [state, status] = useState("已保存"),
    [mobile, setMobile] = useState(false);
  const saved = useRef({
    doc: project.document,
    name: project.name,
    version: project.version,
  });
  const saving = useRef(false),
    [tick, touch] = useState(0);
  const [original, setOriginal] = useState(initial || project.document);
  const layer = doc.layers.find((l) => l.id === selected);
  const mask = useMemo(
    () =>
      strokes.length || invert
        ? selection(doc.width, doc.height, strokes, invert)
        : undefined,
    [doc.width, doc.height, strokes, invert],
  );
  function clear() {
    draw([]);
    undoStroke([]);
    reverse(false);
  }
  function commit(next: Scene, focus?: string) {
    try {
      ensureScene(next);
    } catch (e) {
      notify(message(e));
      return;
    }
    if (!original.layers.length && next.layers.length) setOriginal(next);
    back([...past.slice(-39), doc]);
    forward([]);
    setDoc(next);
    showOriginal(false);
    if (focus !== undefined) select(focus);
    if (next.width !== doc.width || next.height !== doc.height) clear();
  }
  function replace(layers: Item[], focus?: string) {
    commit({ ...doc, layers }, focus);
  }
  function change(key: string, patch: Partial<Item>) {
    const active = doc.layers.find((l) => l.id === key);
    if (
      !active ||
      (active.locked &&
        patch.locked === undefined &&
        patch.hidden === undefined)
    )
      return;
    replace(
      doc.layers.map((l) => {
        if (l.id === key) return { ...l, ...patch };
        if (active.group && active.group === l.group && !l.locked) {
          return {
            ...l,
            x: l.x + (patch.x ?? active.x) - active.x,
            y: l.y + (patch.y ?? active.y) - active.y,
            hidden: patch.hidden ?? l.hidden,
          };
        }
        return l;
      }),
    );
  }
  function undo() {
    if (strokes.length) {
      undoStroke([...undone, strokes.at(-1)!]);
      draw(strokes.slice(0, -1));
      return;
    }
    if (!past.length) return;
    forward([doc, ...future]);
    setDoc(past.at(-1)!);
    back(past.slice(0, -1));
    clear();
  }
  function redo() {
    if (undone.length) {
      draw([...strokes, undone.at(-1)!]);
      undoStroke(undone.slice(0, -1));
      return;
    }
    if (!future.length) return;
    back([...past, doc]);
    setDoc(future[0]);
    forward(future.slice(1));
    clear();
  }
  const save = useCallback(async () => {
    if (saving.current) return;
    const last = saved.current;
    if (last.doc === doc && last.name === name) return;
    if (!name.trim()) {
      status("请填写工程名");
      return;
    }
    saving.current = true;
    status("保存中…");
    try {
      const document = {
        ...doc,
        cover: doc.layers.findLast((l) => !l.hidden && l.asset)?.asset,
      };
      const out = await request<{ project: Project }>(
        projectPath(id),
        "PATCH",
        { base_version: last.version, name, document },
      );
      saved.current = { doc, name, version: out.project.version };
      status("已保存 · v" + out.project.version);
      touch((n) => n + 1);
    } catch (e) {
      status("保存失败，点击重试");
      notify(message(e));
    } finally {
      saving.current = false;
    }
  }, [doc, id, name]);
  useEffect(() => {
    const dirty = () =>
      doc !== saved.current.doc || name !== saved.current.name;
    const warn = (e: BeforeUnloadEvent) => {
      if (dirty() || busy) {
        e.preventDefault();
        e.returnValue = true;
      }
    };
    window.addEventListener("beforeunload", warn);
    const timer = setTimeout(() => {
      if (dirty()) void save();
    }, 2000);
    return () => {
      clearTimeout(timer);
      window.removeEventListener("beforeunload", warn);
    };
  }, [save, tick, doc, name, busy]);
  useEffect(() => {
    if (!note) return;
    const t = setTimeout(() => notify(""), 7000);
    return () => clearTimeout(t);
  }, [note]);
  useEffect(() => {
    function keys(e: KeyboardEvent) {
      if ((e.target as HTMLElement).matches("input,textarea,select")) return;
      if (e.key === "Escape") {
        clear();
        setMobile(false);
      }
      if (e.ctrlKey || e.metaKey) {
        if (e.key.toLowerCase() === "s") {
          e.preventDefault();
          void save();
        }
        if (e.key.toLowerCase() === "z" && !busy) {
          e.preventDefault();
          if (e.shiftKey) redo();
          else undo();
        }
      }
    }
    window.addEventListener("keydown", keys);
    return () => window.removeEventListener("keydown", keys);
  });
  async function task(fn: () => Promise<void>) {
    if (busy) return;
    work("处理中…");
    try {
      await fn();
    } catch (e) {
      notify(message(e));
    } finally {
      work("");
    }
  }
  async function store(b: Blob, image = true, source?: RunAsset) {
    const im = image ? await decode(b) : null,
      asset = await upload(id, b, source);
    if (im) src.set(asset, im);
    return asset;
  }
  function added(next: Scene, key: string) {
    commit(next, key);
    clear();
    setTool("move");
    panel("图层");
    setMobile(false);
  }
  async function insert(b: Blob, title: string) {
    const l = await addImage(id, src, b, title);
    added(
      {
        ...doc,
        ...(!doc.layers.length ? { width: l.w, height: l.h } : {}),
        layers: [...doc.layers, l],
      },
      l.id,
    );
  }
  function pickTool(t: Tool) {
    setTool(t);
    showOriginal(false);
    setMobile(false);
  }
  function applyMask() {
    void task(async () => {
      if (!mask || !layer) throw Error("请先选择图层并绘制选区");
      const m = canvas(layer.w, layer.h),
        g = context(m);
      g.setTransform(transform(layer).inverse());
      g.drawImage(mask, 0, 0);
      change(layer.id, { mask: await store(await blob(m)), maskOff: false });
      clear();
    });
  }
  function crop() {
    if (!mask) {
      pickTool("rect");
      notify("先拖出选区，再点击裁剪");
      return;
    }
    try {
      const b = bounds(mask);
      commit({
        ...doc,
        width: b.w,
        height: b.h,
        layers: doc.layers.map((l) => ({ ...l, x: l.x - b.x, y: l.y - b.y })),
      });
      clear();
    } catch (e) {
      notify(message(e));
    }
  }
  function merge() {
    void task(async () => {
      const merged = await addImage(
        id,
        src,
        await blob(compose(doc, src)),
        "合并图层",
      );
      replace([...doc.layers.filter((l) => l.hidden), merged], merged.id);
    });
  }
  function shape(text: boolean) {
    const w = Math.min(doc.width, Math.max(100, Math.round(doc.width * 0.5))),
      h = Math.min(
        doc.height,
        Math.max(40, Math.round(doc.height * (text ? 0.12 : 0.4))),
      );
    const l = {
      ...item(text ? "文字" : "矩形", w, h),
      x: Math.round((doc.width - w) / 2),
      y: Math.round((doc.height - h) / 2),
      color,
      ...(text
        ? { text: "编辑文字", fontSize: Math.round(Math.min(w / 7, h * 0.7)) }
        : {}),
    };
    replace([...doc.layers, l], l.id);
    panel("图层");
    pickTool("move");
  }
  function output(only = false) {
    void task(async () => {
      const c = only && layer ? canvas(layer.w, layer.h) : compose(doc, src);
      if (only && layer)
        context(c).drawImage(raster(layer, src), 0, 0, c.width, c.height);
      const data = await blob(c, "image/" + format);
      const a = document.createElement("a");
      a.download = (only ? layer?.name : name) + "." + format;
      a.href = URL.createObjectURL(data);
      a.click();
      setTimeout(() => URL.revokeObjectURL(a.href), 10000);
    });
  }
  async function showVersions() {
    await save();
    setVersions(
      (await request<{ items: Project[] }>(projectPath(id) + "/versions"))
        .items || [],
    );
  }
  async function restore(version: number) {
    if (!confirm("将所选版本恢复为最新版本？当前版本仍会保留。")) return;
    await save();
    if (
      saving.current ||
      saved.current.doc !== doc ||
      saved.current.name !== name
    )
      throw Error("请先保存当前工程");
    const { project: p } = await request<{ project: Project }>(
      projectPath(id) + "/versions/" + version + "/restore",
      "POST",
      { base_version: saved.current.version },
    );
    await hydrate(p, src);
    saved.current = { doc: p.document, name: p.name, version: p.version };
    rename(p.name);
    setDoc(p.document);
    clear();
    back([]);
    forward([]);
    select(p.document.layers.at(-1)?.id || "");
    panel("图层");
    status("已恢复 · v" + p.version);
  }
  const root = useRef<HTMLElement>(null);
  return (
    <main className="design design-app" ref={root}>
      <header>
        <a href={home} aria-label="工程库">
          <ArrowLeft />
        </a>
        <input
          className="design-name"
          aria-label="工程名称"
          value={name}
          maxLength={160}
          onChange={(e) => rename(e.target.value)}
        />
        <button onClick={() => void save()} title="立即保存">
          {state}
        </button>
        <button
          title="另存为"
          onClick={() =>
            void task(async () => {
              const key = await duplicate(id, name, doc);
              work("");
              window.open(home + "?id=" + key, "_blank", "noopener");
              notify("已保存副本，可从工程库打开");
            })
          }
        >
          <CopyPlus />
        </button>
        <div className="design-spacer" />
        <button
          title="撤销"
          disabled={!!busy || (!past.length && !strokes.length)}
          onClick={undo}
        >
          <Undo2 />
        </button>
        <button
          title="重做"
          disabled={!!busy || (!future.length && !undone.length)}
          onClick={redo}
        >
          <Redo2 />
        </button>
        <button aria-pressed={compare} onClick={() => showOriginal(!compare)}>
          原图对比
        </button>
        <button
          title="全屏"
          onClick={() =>
            void (document.fullscreenElement
              ? document.exitFullscreen()
              : root.current?.requestFullscreen())
          }
        >
          <Maximize2 />
        </button>
        <select
          value={format}
          aria-label="导出格式"
          onChange={(e) => setFormat(e.target.value)}
        >
          {["png", "jpeg", "webp"].map((f) => (
            <option key={f} value={f}>
              {f.toUpperCase()}
            </option>
          ))}
        </select>
        <button onClick={() => output()} className="design-primary">
          <Download />
          导出
        </button>
      </header>
      <div className="design-body">
        <fieldset className="design-rail" disabled={!!busy}>
          <label title="导入图像" className="design-upload">
            <ImagePlus />
            <input
              hidden
              type="file"
              accept="image/png,image/jpeg,image/webp"
              onChange={(e) => {
                const f = e.target.files?.[0];
                if (f) void task(() => insert(f, f.name));
                e.target.value = "";
              }}
            />
          </label>
          {toolbar.map(([key, name, Icon]) => (
            <button
              key={key}
              title={name}
              aria-label={name}
              aria-pressed={tool === key}
              onClick={() => pickTool(key)}
            >
              <Icon />
            </button>
          ))}
          <button title="裁剪" onClick={crop}>
            <Crop />
          </button>
          <button title="文字" onClick={() => shape(true)}>
            <Type />
          </button>
          <button title="矩形" onClick={() => shape(false)}>
            <Square />
          </button>
          <input
            type="color"
            aria-label="当前颜色"
            value={color}
            onChange={(e) => setColor(e.target.value)}
          />
        </fieldset>
        <section className="design-main">
          <div className="design-options">
            <span>{toolbar.find((t) => t[0] === tool)?.[1]}</span>
            {["brush", "erase"].includes(tool) && (
              <label>
                笔刷 {size}px
                <input
                  type="range"
                  min={1}
                  max={500}
                  value={size}
                  onChange={(e) => setSize(+e.target.value)}
                />
              </label>
            )}
            <button onClick={() => reverse(!invert)}>反选</button>
            <button onClick={clear}>取消选区</button>
            <button
              disabled={!mask || !!busy}
              onClick={() =>
                void task(async () => {
                  if (!mask) return;
                  const c = canvas(doc.width, doc.height),
                    g = context(c);
                  g.drawImage(mask, 0, 0);
                  g.globalCompositeOperation = "source-in";
                  g.fillStyle = color;
                  g.fillRect(0, 0, c.width, c.height);
                  await insert(await blob(c), "画笔");
                })
              }
            >
              填充选区
            </button>
            <button disabled={!layer} onClick={() => output(true)}>
              导出图层
            </button>
          </div>
          <Board
            scene={compare ? original : doc}
            src={src}
            tool={compare || busy ? "hand" : tool}
            size={size}
            selected={selected}
            select={select}
            change={change}
            mask={compare ? undefined : mask}
            stroke={(s) => {
              draw([...strokes, s]);
              undoStroke([]);
            }}
            pick={setColor}
            zoom={zoom}
            setZoom={setZoom}
          />
          {(note || busy) && (
            <div className="design-toast" role="status">
              {note || busy}
            </div>
          )}
        </section>
        <aside className={mobile ? "is-open" : ""}>
          <nav>
            {(["AI 编辑", "图层", "历史"] as const).map((t, i) => {
              const Icon = [Sparkles, Layers3, History][i];
              return (
                <button
                  key={t}
                  aria-pressed={t === tab}
                  onClick={() => {
                    setMobile(t !== tab || !mobile);
                    panel(t);
                    if (t === "历史")
                      void showVersions().catch((e) => notify(message(e)));
                  }}
                >
                  <Icon />
                  {t}
                </button>
              );
            })}
          </nav>
          <div className="design-panel">
            <div hidden={tab !== "AI 编辑"}>
              <Ai
                scene={doc}
                src={src}
                selected={selected}
                mask={mask}
                add={added}
                store={store}
                color={color}
                busy={!!busy}
                setBusy={work}
                notify={notify}
                editSelection={() => pickTool("brush")}
              />
            </div>
            {tab === "图层" && (
              <fieldset disabled={!!busy}>
                <Layers
                  layers={doc.layers}
                  id={id}
                  selected={layer}
                  change={change}
                  select={select}
                  replace={replace}
                  merge={merge}
                  applyMask={applyMask}
                />
              </fieldset>
            )}
            {tab === "历史" && (
              <div className="design-stack">
                <strong>AI 记录</strong>
                {[...doc.history].reverse().map((h) => (
                  <div className="design-stack" key={h.id}>
                    <p>{h.prompt || h.mode}</p>
                    {h.svg && (
                      <a download="layers.svg" href={assetUrl(id, h.svg)}>
                        下载分层 SVG
                      </a>
                    )}
                  </div>
                ))}
                <strong>工程版本</strong>
                {versions.map((v) => (
                  <button
                    key={v.version}
                    disabled={!!busy}
                    onClick={() => void task(() => restore(v.version))}
                  >
                    恢复 v{v.version} ·{" "}
                    {new Date(v.updated_at).toLocaleString()}
                  </button>
                ))}
              </div>
            )}
            <button
              className="design-photo"
              disabled={!!busy}
              onClick={() =>
                void task(async () => {
                  const data = await blob(compose(doc, src)),
                    asset = await upload(id, data);
                  window.open(
                    "/media/edit?run=" + id + "&artifact=" + asset,
                    "_blank",
                    "noopener",
                  );
                })
              }
            >
              在 PhotoCraft 打开合成图 ↗
            </button>
          </div>
        </aside>
      </div>
    </main>
  );
}
