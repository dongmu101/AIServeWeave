# Studio 对话附件

状态：代码已交付，默认测试通过；未在浏览器与真实环境验收（2026-12-10）。

对应 [studio-chat-flows 规格](../studio-chat-flows/spec.md) 的用户故事 28–30。此前附件能选、能校验，但发送时提示「即将支持」。

## 已确认的决定

- **存储**：对象存储，与编排运行的上传相同。租户配了自有存储就写到那里，否则写部署存储；每个文件都登记到控制面 `files` 表。两者都没有时不能上传，返回 `artifact_storage_unavailable`。
- **类型**（首期，2026-12-10 调研后收窄）：
  - 图片：png、jpg/jpeg、gif、webp，以 `image_url` 的 data URI 发给模型。能收的是声明视觉能力的后端（Ollama 视觉模型、托管 Anthropic、OpenAI 兼容后端）。Claude CLI 的 Chat→原生转换只收纯文本（`native_chat.go`），Codex 等通用 CLI Agent 也只收文本，这些模型会拒绝，Studio 显示明确的错误。
  - 文本类：txt、md、csv、json，由 Gateway 转成带文件名的文字片段，所有模型都能读。
  - **PDF 暂不开放**：运行时的 `document_input` 能力没有任何适配器开放，Chat 路径上所有模型都会拒绝；只有原生 `/v1/messages` 的 Claude CLI 支持。用户选择先不改 Claude CLI 桥接。
- **历史**：每一轮都把历史里的全部附件重新读出、完整发送，和文字历史一样。超过既有上限（例如原生 Messages 隧道的 32 MiB）时，沿用既有报错，不新增上限。
- **保留期**：沿用 Studio 产物保留期（Gateway `-studio-artifact-retention`，默认 30 天），从上传时算起。
  - 过期后，历史里显示「已过期」；发给模型的是一段说明「附件已过期」的文字，而不是文件。
  - 删除对话或编辑提问不会立即删除附件，到保留期后清理。

## 接口

### Gateway

- `POST /studio/v1/conversations/{id}/attachments`：multipart，字段 `file`，一次一个文件。
  - 校验对话属于本人、扩展名在允许列表、开头字节与类型相符（图片按魔数；文本须为合法 UTF-8 且没有 NUL）。
  - 单个文件至多 20 MiB，与 Agent 附件转换和前端已有的上限一致。
  - 写入对象键 `studio/{租户}/{对话}/{附件 id}`，登记 `biz_type = studio_conversation`、`biz_id = 对话 id`、`kind = attachment`。
  - 应答 `{id, name, content_type, size, kind}`，`kind` 为 `image` 或 `text`（控制面同时接受 `pdf`，为日后开放预留），附件 id 前缀 `satt_`。
- `POST /studio/v1/conversations/{id}/messages`：请求体多一个 `attachments: [{id, name}]`，每条消息至多 10 个。
  - 有附件时 `content` 可以为空。
  - Gateway 逐个读取对象：不存在则 400 `attachment_not_found`；读到后按字节重新判定类型，把 `{id, name, content_type, size, kind}` 写进消息。
- `GET /studio/v1/conversations/{id}/attachments/{attachment_id}`：只提供本人对话的附件，加 `nosniff` 与 `Content-Security-Policy: sandbox`。图片按嗅探出的图片类型内联返回，便于 `<img>` 预览；其余为 `application/octet-stream` 下载。可选查询参数 `name` 为下载命名。附件 id 不复用、内容不变，因此 `Cache-Control: private, max-age=86400, immutable`（与运行产物的 `no-store` 不同）。
- 消息 JSON（列表与 `message_start.user_message`）多一个 `attachments` 数组。
- **派发**：用户消息有附件时，`content` 改为片段数组：先按顺序放附件，最后是消息文字（先图后问，符合视觉模型的惯例）。
  - 图片：`image_url`，值为 data URI。
  - 文本：一段 `text`，内容为「附件「name」：」加代码围栏里的原文；原文含反引号围栏时，外层围栏加长。
  - 对象已不存在：一段 `text`，说明「附件「name」已过期，无法读取」。
  - 存储暂时读不了：本轮以 `storage_unavailable` 失败。
  - 派发被拒且历史里有图片时（Chat 入口 400 `invalid_request`，或 Agent 的 `capability_unsupported`），错误码改为 `image_unsupported`，Studio 提示「当前模型不支持图片」。没有图片时 Agent 的能力拒绝为 `capability_unsupported`。
- **清理**：`fileCleaner` 对部署存储里 `studio_conversation` 的文件，套用与 `studio_run` 相同的保留期。租户存储按租户自己的保留天数（既有规则）。

### 控制面

- `studio_messages` 新增列 `attachments`（JSON 文本，没有附件时为空串），迁移 `studio/0011`，MySQL 与 PostgreSQL 各一份，并重新生成 `sql/init.sql`。
- 发送轮次的内部接口接受 `attachments`，并校验：至多 10 个；id 形如 `satt_…`；名称至多 255 个字符；类型至多 128 字节；`kind` 只能是 `image`、`pdf` 或 `text`。有附件时 `content` 可以为空，此时自动标题取第一个附件名。
- `files` 登记接受 `biz_type = studio_conversation`。

### Studio

- BFF：
  - `POST /api/studio/conversations/{id}/attachments` 流式转发上传，不另设大小上限，由 Gateway 判定。
  - `GET /api/studio/conversations/{id}/attachments/{attachment_id}` 流式转发下载。
  - 发送请求体多 `attachments`。
- 发送时，先逐个上传待发附件，再发送消息。首页先建对话、再上传，然后把消息和附件一并交给对话页。
- 用户消息显示附件：图片为缩略图（点开新标签页），其余为带图标与文件名的标签，可下载；已过期的标「已过期」。
- 编辑提问时保留原消息的附件，可以逐个移除（例如换成不支持图片的模型时），不能新增；只移除附件、不改文字也能发送。

## 不做

- PDF（见上），以及 Chat Completions 前门的 `file` 片段。
- 附件随对话删除立即清理（由保留期回收）。
- 拖入视频、Office 文件（Agent 有转换，但 Chat 前门没有对应片段）。
- 在模型选择器上标出是否支持图片（Gateway 的模型列表还没有能力字段）。
