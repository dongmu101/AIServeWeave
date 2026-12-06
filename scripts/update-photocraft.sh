#!/usr/bin/env bash
# update-photocraft.sh moves the PhotoCraft fork to another upstream tag: it
# downloads the tag's source, applies the patches in
# third_party/photocraft-patches/series, swaps it in for third_party/photocraft
# (keeping the Cargo build cache), records the tag, re-exports the patches, then
# builds the editor into the Studio and runs the end-to-end test.
#
# When a patch does not apply, nothing in the repository changes: the patched
# tree is left in a work directory with *.rej files. Resolve them there, then
# finish with --from <that directory>.
#
# update-photocraft.sh 把 PhotoCraft fork 升级到另一个上游 tag：下载该 tag 的源码，按
# third_party/photocraft-patches/series 打补丁，替换 third_party/photocraft（保留 Cargo 构建
# 缓存），记录 tag，重新导出补丁，然后构建编辑器进 Studio 并运行端到端测试。
#
# 补丁打不上时仓库不作任何改动：打过补丁的源码留在工作目录，带 *.rej 文件。在那里解决冲突后，
# 用 --from <该目录> 完成升级。
#
# Usage / 用法:
#   scripts/update-photocraft.sh <tag> [--no-build]
#   scripts/update-photocraft.sh <tag> --from <resolved source dir> [--no-build]
#   (tags: gh release list -R storytold/photocraft)
set -euo pipefail
source "$(dirname "$0")/photocraft-lib.sh"

usage() { sed -n '/^# Usage/,/^set -euo/p' "$0" | sed '$d; s/^# \{0,1\}//' >&2; exit 2; }
(( $# >= 1 )) || usage
tag="$1"; shift
from="" build=1
while (( $# > 0 )); do
  case "$1" in
    --no-build) build=0 ;;
    --from) from="${2:?--from 需要目录}"; shift ;;
    *) usage ;;
  esac
  shift
done

current="$(pc_upstream_tag)"
echo "==> 当前基于 ${current}，升级到 ${tag}"
commit="$(pc_commit "${tag}")"
if [[ -z "${from}" ]]; then
  work="$(mktemp -d /tmp/photocraft-update.XXXXXX)"
  pc_fetch "${tag}" "${work}"
  src="${work}/src"
  failed=()
  while read -r patch; do
    # -F0: a hunk applies only where its context matches exactly (an offset is fine);
    # fuzz could land it in the wrong place unnoticed.
    # -F0：上下文必须完全一致才打上（行号偏移可以）；模糊匹配可能悄悄打错位置。
    if patch -p1 -F0 -d "${src}" --dry-run -s -i "${PC_PATCHES}/${patch}" >/dev/null 2>&1; then
      patch -p1 -F0 -d "${src}" -s -i "${PC_PATCHES}/${patch}"
      echo "  ok    ${patch}"
    else
      # Apply what fits, leaving *.rej for the rest. / 能打的先打上，其余留下 *.rej。
      patch -p1 -F0 -d "${src}" -s --forward -i "${PC_PATCHES}/${patch}" >/dev/null 2>&1 || true
      failed+=("${patch}")
      echo "  FAIL  ${patch}"
    fi
  done < <(pc_series | awk '{print $2}' | awk '!seen[$0]++')
  # Backups patch leaves next to patched files are not source. / patch 留下的备份不是源码。
  (( ${#failed[@]} > 0 )) || find "${src}" -name '*.orig' -delete
  if (( ${#failed[@]} > 0 )); then
    echo
    echo "有补丁打不上，仓库未改动。打过补丁的源码在：${src}"
    echo "冲突："
    (cd "${src}" && find . -name '*.rej' -o -name '*.orig' | sed 's/^/  /')
    if printf '%s\n' "${failed[@]}" | grep -q 'web-time-panic'; then
      echo "0002-web-time-panic 打不上可能是上游已修复 #21023：确认后从 series 删除该行与补丁文件。"
    fi
    echo "解决 *.rej 后删除 *.rej、*.orig，再运行："
    echo "  scripts/update-photocraft.sh ${tag} --from ${src}"
    exit 1
  fi
else
  src="$(cd "${from}" && pwd)"
  [[ -f "${src}/Cargo.toml" && -d "${src}/apps/photocraft-web" ]] || { echo "${src} 不是 PhotoCraft 源码目录" >&2; exit 1; }
  leftover="$(cd "${src}" && find . -name '*.rej' -o -name '*.orig' | head -5)"
  [[ -z "${leftover}" ]] || { echo "还有未清理的冲突文件：" >&2; echo "${leftover}" >&2; exit 1; }
fi

echo "==> 替换 ${PC_TREE}"
[[ "${PC_TREE}" == */third_party/photocraft ]] || { echo "意外的路径 ${PC_TREE}" >&2; exit 1; }
old="${PC_TREE}.old.$$"
mv "${PC_TREE}" "${old}"
# --from may point anywhere: copy rather than move it. / --from 可能在任意位置：复制而非移动。
if [[ -z "${from}" ]]; then mv "${src}" "${PC_TREE}"; else cp -R "${src}" "${PC_TREE}"; fi
# Keep the Cargo build cache: a cold build takes far longer. / 保留 Cargo 构建缓存，冷构建慢得多。
[[ -d "${old}/target" ]] && mv "${old}/target" "${PC_TREE}/target"
rm -rf "${old}"

{
  sed -n '/^#/p' "${PC_PATCHES}/UPSTREAM"
  echo "tag=${tag}"
  [[ -n "${commit}" ]] && echo "commit=${commit}"
} > "${PC_PATCHES}/UPSTREAM.new"
mv "${PC_PATCHES}/UPSTREAM.new" "${PC_PATCHES}/UPSTREAM"

echo "==> 重新导出补丁（刷新行号）"
"${PC_ROOT}/scripts/export-photocraft-patches.sh"

if (( build )); then
  "${PC_ROOT}/scripts/build-photocraft.sh"
  "${PC_ROOT}/scripts/test-photocraft.sh"
  echo "==> 升级到 ${tag} 完成并通过端到端测试。检查 git diff 后提交。"
else
  echo "==> 已升级源码到 ${tag}（未构建）。运行 scripts/build-photocraft.sh 与 scripts/test-photocraft.sh 验证。"
fi
