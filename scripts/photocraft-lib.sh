# photocraft-lib.sh holds what the PhotoCraft fork scripts share; source it.
# The fork is the upstream source of the tag in third_party/photocraft-patches/UPSTREAM
# plus the patches listed in third_party/photocraft-patches/series.
#
# photocraft-lib.sh 是 PhotoCraft fork 各脚本共用的部分，以 source 引入。fork 等于
# third_party/photocraft-patches/UPSTREAM 中 tag 的上游源码，加上
# third_party/photocraft-patches/series 列出的补丁。

PC_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
PC_TREE="${PC_ROOT}/third_party/photocraft"
PC_PATCHES="${PC_ROOT}/third_party/photocraft-patches"
PC_REPO="storytold/photocraft"

# pc_upstream_tag prints the tag the fork is based on.
# pc_upstream_tag 输出 fork 所基于的 tag。
pc_upstream_tag() {
  sed -n 's/^tag=//p' "${PC_PATCHES}/UPSTREAM"
}

# pc_fetch <tag> <dir>: download the upstream source of <tag> into <dir>/src
# (pristine, no git history).
# pc_fetch <tag> <dir>：把 <tag> 的上游源码（原样、不含 git 历史）下载到 <dir>/src。
pc_fetch() {
  local tag="$1" dir="$2"
  [[ "${tag}" =~ ^[A-Za-z0-9._-]+$ ]] || { echo "tag 只能包含字母、数字与 . _ -：${tag}" >&2; return 1; }
  curl -fsSL --retry 3 -o "${dir}/src.tgz" "https://codeload.github.com/${PC_REPO}/tar.gz/refs/tags/${tag}" || {
    echo "下载 ${PC_REPO} ${tag} 失败" >&2; return 1; }
  mkdir -p "${dir}/src"
  tar -xzf "${dir}/src.tgz" -C "${dir}/src" --strip-components=1
}

# pc_commit <tag> prints the commit the tag points at ("^{}" peels an annotated
# tag); empty when GitHub cannot be reached.
# pc_commit <tag> 输出 tag 指向的提交（"^{}" 解开附注标签）；连不上 GitHub 时为空。
pc_commit() {
  git ls-remote "https://github.com/${PC_REPO}" "refs/tags/$1" "refs/tags/$1^{}" 2>/dev/null \
    | sort -k2 | awk 'END { print $1 }'
}

# pc_series prints "<regex> <patch>" rows of the series file, comments dropped.
# pc_series 输出 series 文件中 "<正则> <补丁>" 的行，去掉注释。
pc_series() {
  grep -vE '^[[:space:]]*(#|$)' "${PC_PATCHES}/series"
}
