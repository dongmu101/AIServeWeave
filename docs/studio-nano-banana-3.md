# Gemini Nano Banana 3 与 Studio 图片工程

## 部署与启用

1. 从同一版本构建服务。按[数据库升级流程](../deploy/database-recovery.md)执行控制面迁移，包括 MySQL 或 PostgreSQL 的 `studio/0013_image_projects`。已有库不要重放 `sql/init.sql`。先部署控制面、Gateway 与 Agent，再部署 Console 和 Studio。旧 Agent 不发布高级编辑能力。
2. 启用节点远程供应商下发、Studio 会话、文件登记和可写对象存储。检查代理上传限制和超时，参照 [Nginx 示例](../deploy/nginx.example.conf)。部署存储和租户存储都需允许写入、读取、删除对象。Agent 需要临时文件空间和出站 HTTPS，支持访问 APIMart 与返回的公共 HTTPS 图片地址。
3. 用平台运维账号打开 [节点供应商](https://www.open7x.com/operator/node-providers)，选择平台 Agent，新建运行时（例如 `remote-apimart`），选择 **APIMart · Gemini Nano Banana 3**，输入 API Key 并保存。地址固定为 `https://api.apimart.ai`，模型固定为 `gemini-nano-banana-3`。密钥由控制面加密保存，下发到对应节点，列表仅显示末四位。更新同地址同类型时留空沿用。离线节点需等重新连接并应用配置。
4. 检查节点运行时状态、模型授权和路由。目标成员的 `GET /studio/v1/image-models` 应有对应模型、`reference_images: true` 和 `studio.modes`。本地发现不调用付费接口，运行时就绪不证明密钥有效或余额充足。撤销时删除运行时，确认节点已应用新版本，必要时在上游撤销密钥。

## 生成与编辑

图像生成页、历史结果的 **AI 编辑** 和侧栏 **图片编辑** 均可进入 `/media/design`。新建空白工程可文生图，也可先上传照片。选区用框选、套索或笔刷绘制，橡皮擦除选区。按住画布平移工具可移动视图。移动工具可变换图层。图层支持顺序、复制、分组联动、锁定、隐藏、透明度、混合、蒙版、羽化、文字和合并。导出支持 PNG、JPEG、WebP，透明图片请选择 PNG。PhotoCraft 仍在 `/media/edit`，接收合成图，保留原有独立部署要求。

- 自由改图支持追加参考图。局部重绘、替换、消除和扩图将原图与同尺寸黑白 PNG 蒙版送往上游。画布将返回图作为新图层，用原始选区在本地裁切，避免改变未选区域。关闭或羽化蒙版会改变这个显示范围。超过 4194304 像素时优先按选区原尺寸裁切，选区本身超限时先提示再缩小、贴回。小图或狭长区域会补边。
- 拆层前需确认上游预扣费用。拆分得到的 PNG 可在画布上点选，也能从图层面板选中。SVG 保留原文件，按白名单转换简单图形、路径、文字、组和内嵌图片。复杂结构回退到 PNG 预览。不会把上游 SVG 插入页面。
- 超分支持多张输入，结果分别保留为图层。8K 超分要求每张原图大于 2097152 像素。单张输入和蒙版分别最多 20 MiB，参考图含原图最多 14 张、合计 64 MiB。大图合成、蒙版和导出需要浏览器内存。
- 每次执行 AI 工具都可能产生 APIMart 费用。平台原有的图像扣费字段与 APIMart 上游结算独立。提交后本地取消只停止等待，不保证上游退款。Agent 不自动重提任务，完成日志包含任务号、结果数和上游报告的成本。详见 [APIMart 接口说明](https://docs.apimart.ai/cn/api-reference/images/gemini-nano-banana-3/generation)。

## 工程与接口

工程仅当前租户的本人可见。更改后约两秒自动保存，也可用 Ctrl/Cmd+S 手动保存。等待保存成功后再关闭页面。每人最多 200 个工程，保留最近 100 个版本。恢复会创建新版本。发生并发修改时请另存为副本或重新加载。工程文档上限 1 MiB，不内嵌图片。素材存储为独立对象，单件上限 128 MiB。删除图层或版本滚动不会删除旧素材。删除整个工程后素材交给待清理文件扫描器，实际移除受扫描周期和存储配置影响。

- [Gateway OpenAPI](../service/aiServeWeaveGateway/openapi.yaml) 描述个人工程、版本、素材和生成接口。Studio BFF 在同源 `/api/studio` 转发会话，素材读写走专用流式路由。Gateway 通过控制面内部 `POST /internal/v1/studio/image-projects` 按登录身份操作工程。
- 高级请求走 `POST /studio/v1/generations`。例如表单 `request` 填 `{"kind":"image","params":{"model":"gemini-nano-banana-3","prompt":"移除选区中的路人","studio":{"mode":"mask"}}}`，另传 `ref_1` 和 `mask` 文件。用返回的运行 ID 查询运行详情和下载产物。原有图像 API 与编排只开放基础生成和参考图，尺寸为比例与分辨率提示。
- 本地验证可在 Studio 和 Console 安装锁定依赖、构建 Studio 后，从根目录执行 `node scripts/test-studio-design.mjs`。该测试使用本机 Chrome、模拟网关和临时工程，检查蒙版、选区外像素、重载及移动端。设置测试专用 DSN 后运行 `go test ./service/aiServeWeaveControlPlane/internal/store/gormstore -run TestLiveImageProjects`，测试会创建和删除隔离数据库。生产验收另需有权限的节点和 APIMart 测试额度。
