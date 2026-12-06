# 04 Studio 编辑页与打开/存回

Status: claimed
Blocked by: 02, 03

## 内容

- `lib/studio/photocraft-bridge.ts`：宿主侧协议客户端（请求 id、超时、错误码、ArrayBuffer transfer），带单元测试。
- 页面 `/media/edit`（`components/studio/media/edit-page.tsx`），侧边栏入口；iframe 加载状态、WebGPU/WebGL2 不可用与手机宽度提示。
- 从生图结果、历史、编排产物「在编辑器中打开」。
- 「保存到 Studio」：export → 上传为文件，可在生图参考图、视频首尾帧与编排输入中复用。

## Comments

2026-12-06：已做：`lib/studio/photocraft-bridge.ts`（8 项单元测试）、`/media/edit` 页与侧边栏「图片编辑」、本地打开、导出 PNG/JPEG 下载、`?run=&artifact=&name=` 打开运行产物、未部署与启动超时提示、手机宽度提示。浏览器验证（开发服务 + 测试会话 + 无头 Chrome）：就绪、打开本地 PNG、导出下载均通过。
未做：生图结果、历史、编排产物上的「在编辑器中打开」入口；「保存到 Studio」——Studio 没有独立的文件上传接口（文件只能随生成/运行请求上传），持久保存需要 Gateway 新接口，待定；从产物打开未经真实 Gateway 验证。

2026-12-06：按用户要求改为铺满浏览器：路由移到 `app/(fullscreen)/media/edit`（不带侧边栏），只留 40px 暗色细栏（返回、打开、导出、全屏）；返回前对未导出的修改确认。无头 Chrome 截图核对：1440×900 下 iframe 为 1440×860、无滚动；打开 1200×800 图片后工作区铺满；390 宽时细栏只显示图标，不溢出。
