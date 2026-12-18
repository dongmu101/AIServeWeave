FROM node:24-bookworm-slim
# The Agent layers each newer release over this image once a day.
# Agent 每天检查一次，把更新的版本叠加到这个镜像上。
ARG CLAUDE_VERSION=latest
RUN npm install --global --no-audit --no-fund "@anthropic-ai/claude-code@${CLAUDE_VERSION}" \
    && claude --version
COPY --chown=node:node profile/ /opt/aisw/profile/
COPY --chown=node:node project/ /opt/aisw/project/
USER node
