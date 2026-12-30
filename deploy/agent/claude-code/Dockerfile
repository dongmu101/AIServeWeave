ARG GO_VERSION=1.27
FROM golang:${GO_VERSION}-bookworm AS go

FROM node:26-bookworm-slim
ARG TARGETARCH
# APT_MIRROR replaces deb.debian.org with a closer mirror host, e.g. mirrors.aliyun.com.
# APT_MIRROR 把 deb.debian.org 换成更近的镜像站，如 mirrors.aliyun.com。
ARG APT_MIRROR=
# Toolchains for building and testing code in the network-disabled workspace.
# The cache mounts keep apt's package lists and downloads in the builder, not
# in the image, so a rebuild fetches only what changed. docker-clean would
# delete the cached downloads, so it is set aside while installing.
# 工作区没有网络，常用编译器和工具在构建时预装。缓存挂载把 apt 的索引与下载的包留在
# builder 里、不进镜像，重新构建只下载有变化的部分。docker-clean 会删掉缓存的包，安装期间移开。
RUN --mount=type=cache,id=aisw-apt-lists-${TARGETARCH},target=/var/lib/apt/lists,sharing=locked \
    --mount=type=cache,id=aisw-apt-archives-${TARGETARCH},target=/var/cache/apt,sharing=locked \
    if [ -n "${APT_MIRROR}" ]; then sed -i "s|deb.debian.org|${APT_MIRROR}|g" /etc/apt/sources.list.d/debian.sources; fi \
    && mv /etc/apt/apt.conf.d/docker-clean /tmp/docker-clean \
    && apt-get update \
    && apt-get install --yes --no-install-recommends \
       build-essential file git jq less patch procps python-is-python3 python3 ripgrep sqlite3 tree unzip zip \
    && mv /tmp/docker-clean /etc/apt/apt.conf.d/docker-clean \
    && git config --system user.name agent \
    && git config --system user.email agent@localhost \
    && git config --system init.defaultBranch main
# git needs a system identity: HOME is a fresh tmpfs for every request.
COPY --from=go /usr/local/go /usr/local/go
# Without a network, fail module downloads at once and never fetch a toolchain.
ENV PATH=/usr/local/go/bin:$PATH GOTOOLCHAIN=local GOPROXY=off
# The Agent layers each newer release over this image once a day.
# Agent 每天检查一次，把更新的版本叠加到这个镜像上。
ARG CLAUDE_VERSION=latest
RUN npm install --global --no-audit --no-fund "@anthropic-ai/claude-code@${CLAUDE_VERSION}" \
    && claude --version
COPY --chown=node:node profile/ /opt/aisw/profile/
COPY --chown=node:node project/ /opt/aisw/project/
# A collaboration room member's volume is mounted here and takes over this
# owner. The Agent offers collaboration only on images that have it.
# 协作房间成员的卷挂载在这里，并继承此属主。只有具备它的镜像，Agent 才会上报协作能力。
RUN install -d -o node -g node -m 0755 /workspace
USER node
