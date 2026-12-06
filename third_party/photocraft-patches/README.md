# PhotoCraft fork 的补丁

`third_party/photocraft/` 是上游 [storytold/photocraft](https://github.com/storytold/photocraft) 某个 tag 的源码，再加上本目录的补丁。Studio 的「图片编辑」页（`/media/edit`）嵌入它的网页版。

| 文件 | 内容 |
|---|---|
| `UPSTREAM` | 基于的上游 tag 与提交，由升级脚本写入 |
| `series` | 每个改动文件归入哪个补丁（`<路径正则> <补丁文件>`，第一条匹配生效），也是打补丁的顺序 |
| `0001-host-bridge.patch` | 宿主桥：Studio 通过 postMessage 打开、编辑、导出图片。协议见 [规格](../../.scratch/photocraft-editor/spec.md) |
| `0002-web-time-panic.patch` | 修复网页版启动即 panic（上游 #21023）。上游修复后删除此补丁及 `series` 中对应的一行 |
| `commands.txt` | 编辑器命令 id 的基准列表，由端到端测试比对 |

改动处在源码中都带 `AIServeWeave fork` 注释。

## 升级上游

```sh
gh release list -R storytold/photocraft          # 查看可用 tag
scripts/update-photocraft.sh <tag>               # 下载 → 打补丁 → 替换 → 构建 → 端到端测试
```

- 补丁要求上下文完全一致（`patch -F0`，允许行号偏移），不做模糊匹配。
- **补丁打不上**时仓库不会改动，脚本会打印工作目录和 `*.rej` 冲突文件。在工作目录里解决冲突，删掉 `*.rej`、`*.orig` 后运行 `scripts/update-photocraft.sh <tag> --from <工作目录>`。
- **编译失败**通常是上游改了宿主桥依赖的接口（`PhotocraftApp::run`、`open_bytes`、`jobs.last_started`、`programmatic_playback`，以及 `menus::allows`、`type_box_preview::end_drag`）。在 `third_party/photocraft/` 里修好后运行 `scripts/export-photocraft-patches.sh` 更新补丁。
- **命令 id 有变化**时测试脚本退出码为 3，并列出删除和新增的命令。核对 Studio 用到的命令（AI 工具白名单等）后，运行 `scripts/test-photocraft.sh --accept-commands` 记录新基准。
- 完成后检查 `git diff`，再把源码、补丁、`UPSTREAM`、`commands.txt` 一起提交。

## 修改 fork

直接编辑 `third_party/photocraft/`，然后：

```sh
scripts/export-photocraft-patches.sh   # 由工作区重新生成补丁（新文件要能匹配 series 中的某一行）
scripts/build-photocraft.sh            # 构建并复制到 service/aiServeWeaveStudio/public/photocraft/
scripts/test-photocraft.sh             # 无头 Chrome 端到端测试
```

## 构建与测试的依赖

- Rust：rustup，按 `third_party/photocraft/rust-toolchain.toml` 安装（含 `wasm32-unknown-unknown`）。
- [trunk 0.21.14](https://github.com/trunk-rs/trunk/releases/tag/v0.21.14)，与上游 release 流程一致。
- 端到端测试：Node.js 22 及以上、Chrome（非默认路径时设置 `CHROME=<可执行文件>`）。测试用 SwiftShader 提供 WebGL2，不需要 GPU。
- 首次构建约需十几 GB 的 `target/` 缓存；升级时会保留这个缓存。
