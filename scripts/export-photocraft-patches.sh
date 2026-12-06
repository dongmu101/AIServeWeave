#!/usr/bin/env bash
# export-photocraft-patches.sh rewrites the fork's patches from the working
# tree: it diffs third_party/photocraft against the pristine upstream tag in
# UPSTREAM and splits the diff by file into the patches the series file names
# (the first row whose regex matches a path takes it). Run it after changing
# the fork; commit the tree and the patches together.
#
# export-photocraft-patches.sh 从工作区重新生成 fork 的补丁：把 third_party/photocraft 与
# UPSTREAM 中 tag 的原版上游源码对比，按文件把差异分进 series 文件列出的补丁（路径匹配的
# 第一行取走该文件）。修改 fork 后运行；源码与补丁一起提交。
set -euo pipefail
source "$(dirname "$0")/photocraft-lib.sh"

tag="$(pc_upstream_tag)"
[[ -n "${tag}" ]] || { echo "${PC_PATCHES}/UPSTREAM 中没有 tag=" >&2; exit 1; }
work="$(mktemp -d /tmp/photocraft-export.XXXXXX)"
trap 'rm -rf "${work}"' EXIT

echo "==> 下载上游 ${tag}"
pc_fetch "${tag}" "${work}" >/dev/null
mv "${work}/src" "${work}/a"
ln -s "${PC_TREE}" "${work}/b"

# Build output and caches are not part of the fork. / 构建产物与缓存不属于 fork。
set +e
(cd "${work}" && diff -ruN -x target -x dist -x .DS_Store -x craft-i18n -x '*.orig' -x '*.rej' a b) > "${work}/all.diff"
status=$?
set -e
(( status <= 1 )) || { echo "diff 失败（退出码 ${status}）" >&2; exit 1; }

# Split per file: each file's section starts at its "diff -ruN" line.
# 按文件拆分：每个文件的片段从它的 "diff -ruN" 行开始。
rules="$(pc_series)"
while read -r _ patch; do : > "${PC_PATCHES}/${patch}"; done <<<"${rules}"
printf '%s\n' "${rules}" > "${work}/rules"
awk -v rulefile="${work}/rules" -v dir="${PC_PATCHES}" '
  BEGIN { n = 0; while ((getline line < rulefile) > 0) { split(line, f, " "); n++; re[n] = f[1]; out[n] = f[2] } }
  /^diff -ruN / {
    path = $NF; sub(/^b\//, "", path); target = ""
    for (i = 1; i <= n; i++) if (path ~ re[i]) { target = dir "/" out[i]; break }
    if (target == "") { print "没有补丁接收 " path "：在 series 中加一行" > "/dev/stderr"; exit 2 }
    # Drop the exclude options from the header. / 去掉头部的排除参数。
    $0 = "diff -ruN a/" path " b/" path
  }
  # File times would change every export. / 文件时间每次导出都会变。
  /^(---|\+\+\+) / { sub(/\t.*$/, "") }
  { if (target != "") print > target }
' "${work}/all.diff"

files=$(grep -c '^diff -ruN ' "${work}/all.diff" || true)
echo "==> ${files} 个文件的改动已写入："
while read -r _ patch; do
  printf '  %-32s %s 个文件\n' "${patch}" "$(grep -c '^diff -ruN ' "${PC_PATCHES}/${patch}" || true)"
done <<<"${rules}"
