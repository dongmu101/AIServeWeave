import {
  Eye,
  EyeOff,
  Lock,
  LockOpen,
  Copy,
  Trash2,
  MoveUp,
  MoveDown,
} from "lucide-react";
import type { Item, Scene } from "@/lib/studio/design";
import { assetUrl } from "./api";
export default function Layers({
  layers,
  id,
  selected,
  change,
  select,
  replace,
  merge,
  applyMask,
}: {
  layers: Item[];
  id: string;
  selected?: Item;
  change: (id: string, x: Partial<Item>) => void;
  select: (id: string) => void;
  replace: (ls: Scene["layers"], id?: string) => void;
  merge: () => void;
  applyMask: () => void;
}) {
  const l = selected;
  const patch = (part: Partial<Item>) => l && change(l.id, part);
  const i = layers.findIndex((v) => v.id === l?.id);
  function move(by: number) {
    const copy = layers.slice();
    copy.splice(i, 1);
    copy.splice(i + by, 0, l!);
    replace(copy);
  }
  return (
    <div className="design-stack">
      <strong>图层 · {layers.length}</strong>
      {layers.length === 0 && <p>导入或生成图片后，在这里调整图层和蒙版。</p>}
      <div>
        {[...layers].reverse().map((v) => (
          <div
            className="design-row design-item"
            key={v.id}
            data-active={v.id === l?.id}
          >
            <button
              title="显示或隐藏"
              onClick={() => change(v.id, { hidden: !v.hidden })}
            >
              {v.hidden ? <EyeOff /> : <Eye />}
            </button>
            <button className="layer-title" onClick={() => select(v.id)}>
              {v.asset && (
                <span
                  className="layer-icon"
                  style={{
                    backgroundImage: "url(" + assetUrl(id, v.asset) + ")",
                  }}
                />
              )}
              {v.group ? "▸ " : ""}
              {v.name}
            </button>
            <button
              title="锁定或解锁"
              onClick={() => change(v.id, { locked: !v.locked })}
            >
              {v.locked ? <Lock /> : <LockOpen />}
            </button>
          </div>
        ))}
      </div>
      {l && (
        <>
          <div className="design-row">
            <button
              title="上移"
              disabled={i === layers.length - 1}
              onClick={() => move(1)}
            >
              <MoveUp />
            </button>
            <button title="下移" disabled={i === 0} onClick={() => move(-1)}>
              <MoveDown />
            </button>
            <button
              title="复制图层"
              onClick={() => {
                const v = {
                  ...l,
                  id: crypto.randomUUID(),
                  name: l.name + " 副本",
                  group: undefined,
                };
                replace([...layers, v], v.id);
              }}
            >
              <Copy />
            </button>
            <button
              title="删除图层"
              disabled={l.locked}
              onClick={() => {
                const ls = layers.filter((v) => v !== l);
                replace(ls, ls.at(-1)?.id || "");
              }}
            >
              <Trash2 />
            </button>
          </div>
          <fieldset disabled={l.locked} className="design-stack">
            <input
              aria-label="图层名"
              value={l.name}
              onChange={(e) => patch({ name: e.target.value })}
            />
            {l.text !== undefined && (
              <>
                <textarea
                  aria-label="文字"
                  value={l.text}
                  onChange={(e) => patch({ text: e.target.value })}
                />
                <div className="design-row">
                  <input
                    aria-label="字体"
                    value={l.family || "sans-serif"}
                    onChange={(e) => patch({ family: e.target.value })}
                  />
                  <input
                    aria-label="字号"
                    type="number"
                    min={1}
                    max={800}
                    value={l.fontSize || 48}
                    onChange={(e) =>
                      patch({
                        fontSize: Math.min(800, Math.max(1, +e.target.value)),
                      })
                    }
                  />
                </div>
              </>
            )}
            <label>
              颜色
              <input
                type="color"
                value={
                  /^#[0-9a-f]{6}$/i.test(l.color || "") ? l.color : "#ffffff"
                }
                onChange={(e) => patch({ color: e.target.value })}
              />
              {l.asset && (
                <button onClick={() => patch({ color: undefined })}>
                  还原颜色
                </button>
              )}
            </label>
            <label>
              不透明度 {Math.round(l.opacity * 100)}%
              <input
                type="range"
                min={0}
                max={100}
                value={l.opacity * 100}
                onChange={(e) => patch({ opacity: +e.target.value / 100 })}
              />
            </label>
            <select
              aria-label="混合模式"
              value={l.blend}
              onChange={(e) =>
                patch({ blend: e.target.value as GlobalCompositeOperation })
              }
            >
              {Object.entries({
                "source-over": "正常",
                multiply: "正片叠底",
                screen: "滤色",
                overlay: "叠加",
                lighten: "变亮",
                darken: "变暗",
                difference: "差值",
                "soft-light": "柔光",
                color: "颜色",
              }).map(([k, v]) => (
                <option value={k} key={k}>
                  {v}
                </option>
              ))}
            </select>
            <div className="design-tools">
              <button onClick={() => patch({ flipX: !l.flipX })}>
                水平翻转
              </button>
              <button onClick={() => patch({ flipY: !l.flipY })}>
                垂直翻转
              </button>
              <button
                onClick={() => patch({ rotation: (l.rotation + 90) % 360 })}
              >
                旋转 90°
              </button>
              <button
                disabled={!l.group && i === 0}
                onClick={() => {
                  const group = l.group;
                  const key = layers[i - 1]?.group || crypto.randomUUID();
                  replace(
                    layers.map((v, j) =>
                      group
                        ? v.group === group
                          ? { ...v, group: undefined }
                          : v
                        : j === i || j === i - 1
                          ? { ...v, group: key }
                          : v,
                    ),
                  );
                }}
              >
                {l.group ? "取消分组" : "与下层分组"}
              </button>
              <button onClick={applyMask}>选区转蒙版</button>
              <button onClick={merge}>合并可见层</button>
            </div>
            {l.mask && (
              <>
                <label>
                  蒙版羽化 {l.feather || 0}px
                  <input
                    type="range"
                    min={0}
                    max={64}
                    value={l.feather || 0}
                    onChange={(e) => patch({ feather: +e.target.value })}
                  />
                </label>
                <div className="design-row">
                  <button onClick={() => patch({ maskOff: !l.maskOff })}>
                    {l.maskOff ? "启用蒙版" : "停用蒙版"}
                  </button>
                  <button onClick={() => patch({ mask: undefined })}>
                    删除蒙版
                  </button>
                </div>
              </>
            )}
          </fieldset>
        </>
      )}
    </div>
  );
}
