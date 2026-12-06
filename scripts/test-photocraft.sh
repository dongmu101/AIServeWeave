#!/usr/bin/env bash
# test-photocraft.sh runs the host-bridge end-to-end test against the built
# editor (third_party/photocraft/dist/web, from scripts/build-photocraft.sh) in
# headless Chrome, then compares the editor's command ids with the recorded
# list (third_party/photocraft-patches/commands.txt): commands the Studio uses
# may have been renamed or removed upstream. --accept-commands records the new list.
#
# test-photocraft.sh 在无头 Chrome 中对已构建的编辑器（third_party/photocraft/dist/web，由
# scripts/build-photocraft.sh 生成）运行宿主桥端到端测试，再把编辑器的命令 id 与记录的列表
# （third_party/photocraft-patches/commands.txt）对比：Studio 用到的命令可能在上游被改名或删除。
# --accept-commands 把新列表记为基准。
#
# Needs / 需要: Node.js 22+ and Chrome (CHROME=<binary> where it is not the default path).
set -euo pipefail
source "$(dirname "$0")/photocraft-lib.sh"

accept=0
[[ "${1:-}" == "--accept-commands" ]] && accept=1
site="${PC_TREE}/dist/web"
[[ -f "${site}/index.html" ]] || { echo "没有构建产物 ${site}；先运行 scripts/build-photocraft.sh" >&2; exit 1; }
command -v node >/dev/null 2>&1 || { echo "需要 Node.js" >&2; exit 1; }

out="$(mktemp /tmp/photocraft-commands.XXXXXX)"
trap 'rm -f "${out}"' EXIT
echo "==> 端到端测试（无头 Chrome）"
node "${PC_ROOT}/scripts/photocraft-e2e/drive.mjs" "${site}" "${out}"

baseline="${PC_PATCHES}/commands.txt"
if (( accept )) || [[ ! -f "${baseline}" ]]; then
  cp "${out}" "${baseline}"
  echo "==> 已记录 $(wc -l < "${baseline}" | tr -d ' ') 个命令 id 到 ${baseline}"
  exit 0
fi
removed="$(comm -23 "${baseline}" "${out}")"
added="$(comm -13 "${baseline}" "${out}")"
if [[ -z "${removed}${added}" ]]; then
  echo "==> 命令 id 与记录一致"
  exit 0
fi
echo "==> 命令 id 有变化（核对 Studio 用到的命令后，以 --accept-commands 记录）"
[[ -n "${removed}" ]] && { echo "  删除："; sed 's/^/    - /' <<<"${removed}"; }
[[ -n "${added}" ]] && { echo "  新增："; sed 's/^/    + /' <<<"${added}"; }
exit 3
