FROM node:24-bookworm-slim
ARG CLAUDE_VERSION=2.1.346
RUN npm install --global --no-audit --no-fund "@anthropic-ai/claude-code@${CLAUDE_VERSION}" \
    && claude --version
COPY --chown=node:node profile/ /opt/aisw/profile/
COPY --chown=node:node project/ /opt/aisw/project/
USER node
