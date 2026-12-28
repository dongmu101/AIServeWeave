#!/bin/bash
# Opt-in macOS desktop validation. Run from the directory containing probe and browser.cjs.
set -euo pipefail
umask 077
: "${AISW_CODE_SERVER:?absolute path to code-server}"
: "${AISW_EXTENSION:?absolute path to the installed Claude Code extension}"
[[ "$(uname -s)" == Darwin && -x "$AISW_CODE_SERVER" && -x "$AISW_EXTENSION/resources/native-binary/claude" && -x ./probe ]]
root=$(mktemp -d /private/tmp/aisw-vscode.XXXXXXXX)
web=
controller=
cleanup() {
  trap '' INT TERM
  if [[ -n "$controller" ]]; then kill -TERM "$controller" 2>/dev/null || true; wait "$controller" || true; fi
  if [[ -n "$web" ]]; then kill -TERM "$web" 2>/dev/null || true; wait "$web" || true; fi
  rm -rf -- "$root"
}
trap cleanup EXIT
trap 'exit 130' INT TERM
mkdir -p "$root/work" "$root/extensions" "$root/data/User" "$root/proof"
cp -R "$AISW_EXTENSION" "$root/extensions/"
cp ./probe "$root/probe"
# All workspace settings and hooks belong to this run. Use only the official
# extension binary, with no built-in tools, MCP actions or user-defined hooks.
cat >"$root/wrapper" <<'SH'
#!/bin/sh
set -eu
root=$(dirname "$0")
unset PASSWORD HASHED_PASSWORD ANTHROPIC_API_KEY ANTHROPIC_AUTH_TOKEN ANTHROPIC_BASE_URL
export CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1 CLAUDE_CODE_DISABLE_AUTO_MEMORY=1
# workspace-trust is a separate CLI subcommand, not a chat invocation.
for arg in "$@"; do
  if [ "$arg" = workspace-trust ]; then exec "$@"; fi
done
touch "$root/proof/restricted"
exec "$@" --restricted --tools "" --strict-mcp-config --disallowedTools 'mcp__*' --settings "$root/policy.json"
SH
chmod 700 "$root/wrapper"
cat >"$root/policy.json" <<JSON
{"hooks":{
 "Stop":[{"hooks":[{"type":"command","command":"$root/probe native-hook"}]}],
 "StopFailure":[{"hooks":[{"type":"command","command":"$root/probe native-hook"}]}],
 "UserPromptSubmit":[{"hooks":[{"type":"command","command":"$root/probe native-hook"}]}]
}}
JSON
cat >"$root/data/User/settings.json" <<JSON
{
  "workbench.startupEditor":"none",
  "telemetry.telemetryLevel":"off",
  "extensions.autoUpdate":false,
  "extensions.autoCheckUpdates":false,
  "claudeCode.hideOnboarding":true,
  "claudeCode.useTerminal":false,
  "claudeCode.disableLoginPrompt":true,
  "claudeCode.initialPermissionMode":"default",
  "claudeCode.attachOpenFile":false,
  "claudeCode.attachSelection":false,
  "claudeCode.promptSuggestions":false,
  "claudeCode.claudeProcessWrapper":"$root/wrapper"
}
JSON
# Machine-scoped settings are read by the remote extension host.
mkdir -p "$root/data/Machine"
cp "$root/data/User/settings.json" "$root/data/Machine/settings.json"
# Do not inherit personal provider overrides or API keys in the Web server.
token=$(openssl rand -hex 24)
printf 'bind-addr: 127.0.0.1:0\nauth: password\ncert: false\n' >"$root/web.yaml"
env -i HOME="$HOME" USER="$USER" PATH="$PATH" LANG=en_US.UTF-8 TMPDIR="$root" \
  XDG_CONFIG_HOME="$root/config" XDG_DATA_HOME="$root/share" XDG_CACHE_HOME="$root/cache" \
  PASSWORD="$token" "$AISW_CODE_SERVER" --config "$root/web.yaml" --user-data-dir "$root/data" \
  --extensions-dir "$root/extensions" --disable-telemetry --disable-update-check --disable-proxy \
  --disable-file-downloads --disable-file-uploads --disable-getting-started-override \
  >"$root/web.log" 2>&1 &
web=$!
url=
for i in {1..120}; do
  kill -0 "$web" || break
  url=$(sed -nE 's#.*HTTP server listening on (http://127\.0\.0\.1:[0-9]+).*#\1#p' "$root/web.log" | head -1)
  [[ -n "$url" ]] && break
  sleep 0.25
done
[[ -n "$url" && "$url" != *:0 ]] || { echo 'No dynamic web port' >&2; exit 1; }
echo "Isolated web server $url" >&2
AISW_WEB_URL="$url" AISW_WEB_PASSWORD="$token" AISW_NATIVE_ROOT="$root" ./probe native &
controller=$!
wait "$controller"
controller=
