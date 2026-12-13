#!/usr/bin/env bash
# curl -fsSL --proto '=https' https://PLATFORM/agent/uninstall.sh | bash
# Ubuntu uses sudo bash. On macOS run as the installing user.
set -Eeuo pipefail
umask 077

main() {
  local platform='__AISW_PLATFORM_URL__'
  if [[ ${1:-} == --platform ]]; then
    platform=${2:-}
    shift 2
  fi
  if [[ ! "$platform" =~ ^https://[^/?#[:space:]]+$ ]]; then
    echo 'Usage: bash uninstall.sh --platform https://PLATFORM [--root PATH]' >&2
    exit 1
  fi
  # Download completely before running the same verified uninstall flow as install.sh.
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  curl --fail --silent --show-error --location --proto '=https' --proto-redir '=https' \
    --connect-timeout 15 --max-time 60 --retry 2 "$platform/agent/install.sh" -o "$tmp/install.sh" </dev/null
  bash "$tmp/install.sh" --platform "$platform" --uninstall "$@" </dev/null
}

main "$@"
