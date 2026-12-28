#!/usr/bin/env bash
set -euo pipefail
assets=$(cd "${1:?pass directory with server.tar.gz and claude.vsix}" && pwd)
cd "$(dirname "$0")"
check() {
  local sum
  sum=$(shasum -a 256 "$assets/$1")
  [[ ${sum%% *} == "$2" ]] || { echo "Invalid checksum for $1" >&2; exit 1; }
}
check server.tar.gz 36d9c14036489b63de84ebace837fcacf7e60e669a0dc715802c5443684ea4dc
check claude.vsix 3f5e598db151e297044a1b73cd5f18ac8f0ce1d2d495780fabe6aad9296d62fb

mode=${2:-single}
case "$mode" in
  single|live) lanes=(A) ;;
  pair|pool|serve) lanes=(A B) ;;
  *) echo "Expected single, pair, live, pool or serve" >&2; exit 2 ;;
esac
PROBE_ID=$(openssl rand -hex 6)
export PROBE_ID
tmp=$(mktemp -d)
ids=()
cleanup() {
  trap '' INT TERM
  for id in ${ids[@]+"${ids[@]}"}; do
    if [[ "$mode" != pool && "$mode" != serve ]]; then
      docker logs "$id" 2>&1 | grep -E 'mock request=|mock observed|first: ' >&2 || true
    fi
    docker rm -f "$id" >/dev/null || true
  done
  rm -f "$tmp/probe" "$tmp/controller"
  rmdir "$tmp"
}
trap cleanup EXIT
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o "$tmp/probe" .
extra=()
if [[ "$mode" == pool || "$mode" == serve ]]; then
  AISW_PROBE_KEY=${AISW_PROBE_KEY:-}
  if [[ "$mode" == serve && ${#AISW_PROBE_KEY} -lt 16 ]]; then
    echo 'Set AISW_PROBE_KEY (at least 16 characters)' >&2
    exit 2
  fi
  extra=(--tmpfs /tmp:exec,mode=1777)
  go build -o "$tmp/controller" .
  PROBE_START=$(date +%s)
  export PROBE_START
fi
for lane in "${lanes[@]}"; do
  PROBE_TOKEN=$(openssl rand -hex 24)
  export PROBE_TOKEN "TOKEN_$lane=$PROBE_TOKEN"
  id=$(docker run -d ${extra[@]+"${extra[@]}"} --platform linux/arm64 --network none --cap-drop=ALL --security-opt=no-new-privileges \
    --user 1000:1000 --init -e HOME=/home/ubuntu -e PROBE_TOKEN -e PROBE_ID \
    -e PROBE_LANE="$lane" -e PROBE_MODE="$mode" \
    -v "$assets/server.tar.gz:/server.tar.gz:ro" -v "$assets/claude.vsix:/claude.vsix:ro" \
    -v "$tmp/probe:/probe:ro" -v "$PWD/container.sh:/container.sh:ro" \
    ubuntu:24.04@sha256:541f4bc68ba6724c7bbf055e3f8e9fd1be134f690a5521a22e7904249ed82f09 sh /container.sh)
  ids+=("$id")
done
for id in "${ids[@]}"; do
  for i in {1..60}; do
    if docker logs "$id" 2>&1 | grep -q 'listening on'; then break; fi
    if [[ $(docker inspect -f '{{.State.Running}}' "$id") != true || $i == 60 ]]; then
      echo "OpenVSCode startup failed" >&2
      exit 1
    fi
    sleep 1
  done
done
if [[ "$mode" == pool || "$mode" == serve ]]; then
  "$tmp/controller" drive "$mode" "${ids[@]}"
  exit 0
fi
echo 'OpenVSCode is listening. Sampling processes for 10s without a client.' >&2
docker exec "${ids[0]}" sh -ec 'for i in $(seq 1 10); do
  sleep 1
  if ps -eo args | grep -Eq "[t]ype=extensionHost|[n]ative-binary/claude"; then
    echo "Extension host or Claude process observed at sample $i"
    exit 0
  fi
done; echo "No extension host or Claude process observed"' >&2
go run . drive "$mode" "${ids[@]}"
