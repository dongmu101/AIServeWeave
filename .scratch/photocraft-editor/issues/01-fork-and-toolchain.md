# 01 fork 与构建环境

Status: resolved

## 内容

- fork storytold/photocraft（基线 tag v0.24.1），建分支 `aiserveweave-embed`。
- 本机构建环境：rustup（工具链 1.100.0，`wasm32-unknown-unknown`，由仓库 `rust-toolchain.toml` 决定）、trunk（版本取上游 release workflow 的 `TRUNK_VERSION`）、wasm-bindgen-cli。
- 验证：未改动的 `apps/photocraft-web` 能 `trunk build --release` 并在浏览器打开、打开图片、导出。

## 待定（需用户决定）

- fork 放在哪：GitHub 上 fork 到用户账号/组织；或只在本地克隆（例如本仓库之外的同级目录）。
- 是否允许在本机安装 rustup 与 trunk（本机当前没有 Rust 工具链）。

## Comments

2026-12-06：用户决定放进本仓库；Rust 由用户安装。源码快照 `third_party/photocraft/`（v0.24.1 tarball），trunk 0.21.14 预编译版（sha256 已核对）装在 `~/.cargo/bin`。未改动的网页版在 v0.24.1 上启动即 panic（上游 #21023），已在 fork 中修复，见 spec「fork 的位置与改动」。
