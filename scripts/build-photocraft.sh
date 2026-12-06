#!/usr/bin/env bash
# build-photocraft.sh builds the PhotoCraft web editor (third_party/photocraft,
# the AIServeWeave fork with the host bridge) and copies the static site into
# the Studio's public/photocraft/, where the Studio serves it same-origin. Run
# it before scripts/build-web.sh service/aiServeWeaveStudio.
#
# build-photocraft.sh 构建 PhotoCraft 网页编辑器（third_party/photocraft，带宿主桥的
# AIServeWeave fork），并把静态站复制到 Studio 的 public/photocraft/，由 Studio 同源提供。
# 在 scripts/build-web.sh service/aiServeWeaveStudio 之前运行。
#
# Needs / 需要: rustup (the toolchain in third_party/photocraft/rust-toolchain.toml,
# with wasm32-unknown-unknown) and trunk 0.21.14.
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
src="${root}/third_party/photocraft"
dest="${root}/service/aiServeWeaveStudio/public/photocraft"

command -v trunk >/dev/null 2>&1 || {
  echo "需要 trunk 0.21.14（https://github.com/trunk-rs/trunk/releases/tag/v0.21.14）" >&2; exit 1; }
command -v cargo >/dev/null 2>&1 || { echo "需要 Rust 工具链（rustup）" >&2; exit 1; }

echo "==> 构建 PhotoCraft 网页版"
(cd "${src}/apps/photocraft-web" && trunk build --release)
[[ -f "${src}/dist/web/index.html" ]] || { echo "构建后缺少 ${src}/dist/web/index.html" >&2; exit 1; }

echo "==> 复制到 ${dest}"
rm -rf "${dest}"
mkdir -p "${dest}"
cp -R "${src}/dist/web/." "${dest}/"
echo "完成：Studio 将在 /photocraft/index.html 提供编辑器"
