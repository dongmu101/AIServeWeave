#!/bin/sh
# Runs as uid 1000 in a disposable networkless container with an empty HOME.
set -eu
cd "$HOME"
case "$PROBE_MODE" in
  pool|serve)
    # /tmp is a fresh tmpfs on every restart, including proof files and UI state.
    export HOME=/tmp/home
    export ANTHROPIC_CUSTOM_HEADERS='X-AISW-VSCode-Hop: 1'
    ;;
esac
mkdir -p server work "$HOME/data/User" "$HOME/.claude"
mkdir -m 700 /tmp/aisw-proof
if [ ! -x server/bin/openvscode-server ]; then
  tar -xzf /server.tar.gz -C server --strip-components=1
fi
cat >"$HOME/data/User/settings.json" <<'JSON'
{
  "workbench.startupEditor":"none",
  "telemetry.telemetryLevel":"off",
  "extensions.autoUpdate":false,
  "extensions.autoCheckUpdates":false,
  "claudeCode.hideOnboarding":true,
  "claudeCode.disableLoginPrompt":true,
  "claudeCode.useTerminal":false,
  "claudeCode.initialPermissionMode":"default",
  "claudeCode.promptSuggestions":false
}
JSON
cat >"$HOME/.claude/settings.json" <<'JSON'
{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"/probe stop"}]}]}}
JSON
export ANTHROPIC_BASE_URL=http://127.0.0.1:9090 ANTHROPIC_AUTH_TOKEN=offline-probe
export CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1
if [ "$PROBE_MODE" != live ]; then /probe mock & fi
set -- --user-data-dir "$HOME/data" --extensions-dir "$PWD/ext" --server-data-dir "$HOME/state"
if [ ! -f .installed ]; then
  server/bin/openvscode-server "$@" --install-extension /claude.vsix
  touch .installed
fi
exec server/bin/openvscode-server "$@" --host 127.0.0.1 --port 3000 --connection-token "$PROBE_TOKEN"
