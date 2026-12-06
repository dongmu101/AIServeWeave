# 03 Studio 托管 /photocraft/

Status: resolved
Blocked by: 01

## 内容

- 选定托管方式（构建时复制进 Studio `public/photocraft/`，或单独静态容器 + 反向代理），写进构建脚本与部署文档。
- 静态资源缓存头：带哈希的资源长期缓存；`index.html`、`app/photocraft-web.js`、`app/parts.txt` 需重新验证（见上游 `packaging/web/README.md`）。
- 确认 `proxy.ts` 对 `/photocraft/` 要求会话，且 wasm、分片的 MIME 正确。

## Comments

2026-12-06：选用「构建时复制进 Studio `public/photocraft/`」（`scripts/build-photocraft.sh`，目录已 gitignore，ESLint 忽略）。Next 开发服务实测：未登录访问 `/photocraft/index.html` 307 到登录；wasm 以 `application/wasm` 提供。生产部署需在反向代理对 wasm 启用压缩（约 70 MB → gzip 约 28.5 MB），`deploy/nginx.example.conf` 尚未调整。
