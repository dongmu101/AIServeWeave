#!/usr/bin/env bash
set -euo pipefail

protoc_version=36.2
go_plugin_version=v1.36.12
grpc_plugin_version=1.6.2

repo_root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
tool_dir=$(mktemp -d)
trap 'rm -rf "$tool_dir"' EXIT
mkdir -p "$tool_dir/bin"
export PATH="$tool_dir/bin:$PATH"

if [[ $(protoc --version 2>/dev/null || true) != "libprotoc $protoc_version" ]]; then
    case "$(uname -s):$(uname -m)" in
        Linux:x86_64)
            platform=linux-x86_64
            digest=121f6c7afe1d4d0e3ea6aab9432038599250134cbf4474cb1167d2c7decd4278 ;;
        Linux:aarch64)
            platform=linux-aarch_64
            digest=8b8f18bd2b30346efbc698dd5a73dd7c805f3ef8380f6dfc95c768f3f1852f6a ;;
        Darwin:*)
            platform=osx-universal_binary
            digest=83d0dc80672f53486f54299bca6177159f9cad1fd54d4d3143eeea53c4423e1b ;;
        *)
            printf 'Install protoc %s and add it to PATH before regenerating.\n' "$protoc_version" >&2
            exit 1 ;;
    esac
    archive="$tool_dir/protoc.zip"
    curl --fail --silent --show-error --location --retry 3 \
        "https://github.com/protocolbuffers/protobuf/releases/download/v$protoc_version/protoc-$protoc_version-$platform.zip" \
        --output "$archive"
    if command -v sha256sum >/dev/null 2>&1; then
        printf '%s  %s\n' "$digest" "$archive" | sha256sum -c -
    else
        printf '%s  %s\n' "$digest" "$archive" | shasum -a 256 -c -
    fi
    unzip -q "$archive" -d "$tool_dir"
fi

if [[ $(protoc-gen-go --version 2>/dev/null || true) != "protoc-gen-go $go_plugin_version" ]]; then
    GOBIN="$tool_dir/bin" go install "google.golang.org/protobuf/cmd/protoc-gen-go@$go_plugin_version"
fi
if [[ $(protoc-gen-go-grpc --version 2>/dev/null || true) != "protoc-gen-go-grpc $grpc_plugin_version" ]]; then
    GOBIN="$tool_dir/bin" go install "google.golang.org/grpc/cmd/protoc-gen-go-grpc@v$grpc_plugin_version"
fi

cd "$repo_root"
protoc --proto_path=. --go_out=. --go_opt=module=AIServeWeave \
    --go-grpc_out=. --go-grpc_opt=module=AIServeWeave api/proto/tunnel/v1/tunnel.proto
