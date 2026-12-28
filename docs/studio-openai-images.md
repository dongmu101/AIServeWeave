# Studio 使用 OpenAI 图片 API

## 启用

先更新 Gateway 和 Studio，再更新 Agent。三端沿用现有隧道和 Studio 运行记录，不新增数据库迁移。已有 Studio 部署需启用会话、文件登记和可写对象存储。图片工程还需要[图片工程迁移](studio-nano-banana-3.md)。

在 Agent 实际加载的 YAML 里合并以下运行时。已有 `kind: openai` 时，保留原 ID、Key 和聊天模型，在该项的 `models` 中追加有权限的图片模型。不要提交真实 Key。

```yaml
runtimes:
  - id: openai-official
    kind: openai
    api_key: "<仅在 Agent 本机填写>"
    models:
      - gpt-4o
      - gpt-image-2.5-flare
      - gpt-image-2.5-sunburst
```

省略 `base_url` 使用 `https://api.openai.com/v1`。显式指定 `models` 时以该列表为准。省略时 Agent 从上游模型目录识别下列受支持型号。不希望新模型自动可用时请在升级前设置列表。模型发现仍会读取 `GET /v1/models`，不发起付费生图，也不能证明账号有生图权限或余额。

受支持型号（需与 ID 完全一致）：

| 型号 | 自定义尺寸与 2K | 透明背景 |
| --- | --- | --- |
| `gpt-image-2.6-flare`、`gpt-image-2.6-sunburst` | 支持 | 支持 |
| `gpt-image-2.5-flare`、`gpt-image-2.5-sunburst` 及其 `-2026-09-08` 快照 | 支持 | 支持 |
| `gpt-image-2`（OpenAI 已弃用，计划 2027-02-10 停用） | 支持 | 不支持 |
| `gpt-image-1.5`、`gpt-image-1`、`gpt-image-1-mini` | 不支持 | 支持 |

OpenAI 没有 `gpt-image-2.5` 或 `gpt-image-2.6` 这样不带后缀的 ID。`models` 中不在表内的 ID 会被当作聊天模型上报，不会出现在图片模型列表。2.5 和 2.6 型号需要 Gateway 与 Agent 都升级到包含本表的版本。

重载 Agent 配置，确认运行时健康、隧道连接正常。按当前路由和租户权限开放目标图片模型。通过目标成员的 Studio 会话查看 `GET /studio/v1/image-models`，检查返回的公开模型名、`provider`、`reference_images` 和 `studio.modes`。单一 OpenAI 路由应返回 `provider: openai`。跨供应商混合高级编辑路由不发布高级工具，建议分别配置别名。

## 使用和计费

- Studio 图像生成页和编排的图像生成节点支持文生图及参考图。普通生图一次选择 1 至 4 张，每张独立调用并计费。批量任务并行执行，需要足够的空闲推理槽位和运行时并发额度。资源不足时可能出现限流，已发送的请求仍可能计费。PNG、JPEG、WebP 参考图最多 16 张，合计不超过 24 MiB。结果沿用运行历史和下载接口。
- 图片编辑页的 AI 工具可生成、自由改图和局部重绘。每次输出 1 张，原图和参考图共最多 14 张，单张不超过 20 MiB，合计不超过 64 MiB。蒙版另传同尺寸黑白 PNG，白色为编辑区。画布裁切后按最多 4194304 像素提交，Agent 将白色转换为透明，画布按原选区裁切结果。选区内的具体效果取决于模型。
- 画布按模型隐藏不支持的功能。OpenAI 选择自动比例时由上游决定输出尺寸，选择固定比例后可指定分辨率。OpenAI 路径不提供拆层、SVG 和超分。GPT Image 2 不提供透明背景。普通生图的尺寸作为提示，GPT Image 2 及更新型号按 16 像素网格、长边 3840、最长宽比 3:1 和像素预算调整。其他型号使用 1024×1024、1536×1024、1024×1536 或自动尺寸。
- 官方 Key 仅由 Agent 使用。Studio 的 `billed` 表示平台是否扣费，独立于 OpenAI 账单。图片计费以供应商记录为准。Gateway 不对已派发失败的 OpenAI 图片请求自动换节点重放，取消或超时仍可能产生费用。
- Gateway 的 `POST /v1/images/generations` 和 `POST /v1/images/edits` 沿用单图、参考图和 `b64_json` 响应契约。局部蒙版走 Studio 的 `POST /studio/v1/generations` 高级编辑路径，公共 edits 接口仍不接受 mask。

## 验证

`TestStudioOpenAIImages` 使用内存隧道和模拟 HTTP 上游，覆盖模型目录、单张和批量生图、带参考图、画布生成、蒙版和产物下载。真实环境请分别核对账号权限、实际输出和上游费用。用一张对比明显的测试图标记小选区，核实选区外显示不变，再从历史记录下载结果。真实生成会产生费用。
