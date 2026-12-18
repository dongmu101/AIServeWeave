ARG GO_VERSION=1.27
FROM golang:${GO_VERSION}-bookworm AS go

FROM node:26-bookworm-slim
# Toolchains for building and testing code in the network-disabled workspace.
# 工作区没有网络，常用编译器和工具在构建时预装。
RUN apt-get update \
    && apt-get install --yes --no-install-recommends \
       build-essential file git jq less patch procps python-is-python3 python3 ripgrep sqlite3 tree unzip zip \
    && rm -rf /var/lib/apt/lists/* \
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
USER node
