# 阿里云百炼

本包实现 `kind: qwen`，提供阿里云百炼（Model Studio、DashScope）的对话、向量、重排、图像与视频模型。

## 由谁付费

费用归属由 Key 所在的节点决定，适配器本身不区分：

| Key | 放在哪里 | 谁能用 | 费用 |
| --- | --- | --- | --- |
| 平台 Key | 平台节点 | 获得节点与模型授权的租户 | 平台付给阿里云，按[定价](../../../docs/billing-token-pricing.md#图像与视频)向租户扣费 |
| 租户 Key | 租户自有节点（`tnode.`） | 只有该租户 | 阿里云向租户的账号收费，平台记录用量但不扣费 |

租户需要自己运行 Agent。两种 Key 都可以在 Console 填写后加密下发，也可以写在节点的 YAML 里。

同一模型在两类节点上都可用时，Gateway 只用租户自有节点，失败也不转到平台节点。自有节点离线时按平台模型处理，并正常扣费。不希望转到平台的租户，可以用模型授权排除平台上的同名模型。

## 配置

```yaml
runtimes:
  - id: bailian
    kind: qwen
    api_key: "sk-REPLACE-ME"
    # 省略 base_url 时使用北京地域
    models:
      - qwen4-max
      - qwen3.8-flash
      - glm-5.4
      - deepseek-v4.1-flash-1214
      - kimi-k3.1-pro
      - happywan
      - wan3.0-video-prime
```

| 地域 | `base_url` |
| --- | --- |
| 北京（默认） | `https://dashscope.aliyuncs.com/compatible-mode/v1` |
| 新加坡 | `https://dashscope-intl.aliyuncs.com/compatible-mode/v1` |
| 美国 | `https://dashscope-us.aliyuncs.com/compatible-mode/v1` |
| 香港 | `https://cn-hongkong.dashscope.aliyuncs.com/compatible-mode/v1` |
| 业务空间专属域名 | `https://{WorkspaceId}.cn-beijing.maas.aliyuncs.com/compatible-mode/v1` |

- Key 与地域绑定，不能跨地域使用。各地域提供的模型也不同，以阿里云控制台为准。
- **HappyWan 只能用业务空间专属域名。** 使用表中其他地址时，节点不发布 `happywan*`，Console 在该运行时下以「降级」显示原因。业务空间 ID 在[百炼控制台](https://bailian.console.aliyun.com/cn-beijing/settings/workspace)查看。
- 阿里云说明 DashScope 域名自 2026-09-30 起不再支持新特性，并推荐改用业务空间专属域名。专属域名同样提供对话、向量等其他模型，一个供应商配置即可。
- Coding Plan 与 Token Plan 的 Key 不得用于后端服务，请使用按量付费的 Key。
- `base_url` 不以 `/compatible-mode/v1` 结尾时（例如经过代理），无法推出原生接口地址，只开放对话与向量。

Key 的存放、远程下发与端点校验规则与其他托管供应商相同，见 [hosted](../hosted/README.md#key-只留在-agent-本机)。

## 模型与能力

| 类别 | 模型 | 能力 | 不写 `models` 时 |
| --- | --- | --- | --- |
| 对话 | 其余文本与视觉模型 | `chat`、`chat_stream`、`tools` | 开放 |
| 向量 | `text-embedding-*` | `embeddings` | 开放 |
| 重排 | `qwen3-rerank`、`qwen3.7-text-rerank` | `rerank` | 开放 |
| 图像 | `qwen-image-2.0*`、`wan2.7-image*` | `image_generation`、`image_edit` | **不开放** |
| 视频 | `happywan*`、`wan3.0-video*`、`wan2.7-t2v*`、`wan2.7-i2v*`、`wan2.7-r2v*` | `video_generation` | **不开放** |

图像与视频必须写进 `models` 才开放：它们单次费用高，升级不应让已有节点突然开始提供。

写了 `models` 之后，节点只提供列表里的模型，因此对话模型也要一并列出。其他图像与视频模型族（例如 `happyhorse-*`）没有对应的客户端，写进列表也不发布，Discover 会给出警告。

视觉与结构化输出取决于具体模型，在通过 `capability_overrides` 声明之前保持未知。

## 调用方式

- **对话、向量与模型列表**使用 OpenAI 官方 Go SDK，这是阿里云为 Go 给出的方式。只用单项服务，不用 `openai.NewClient`，后者会读取 `OPENAI_*` 环境变量。SDK 的重试已关闭，由 Gateway 决定是否重试。
- **重排、图像与视频**用 `net/http` 调用原生接口，因为阿里云没有 Go 版 DashScope SDK。
- 重定向一律不跟随。结果文件由 [mediafetch](../../mediafetch/mediafetch.go) 下载，只连公网 https 地址，不携带 Key。

### 向量

一次请求超过 10 条时自动分批，按原顺序合并。

### 图像

- 每次请求一张，按张计费。请求的尺寸会换算成模型允许的像素数，宽高比最多 8:1，因此实际尺寸可能与请求不同。
- 参考图：`qwen-image-2.0*` 最多 3 张、每张 10 MiB；`wan2.7-image*` 最多 9 张、每张 20 MiB。支持 PNG、JPEG、WebP。
- 派发失败后不换节点重试，以免重复付费。

### 视频

视频只通过 Studio 使用，没有公开 API。

| 模型 | 输入 | 时长（秒） | 比例 |
| --- | --- | --- | --- |
| `happywan`、`happywan-prime` | 提示词，可选首尾帧（可以只有其一），或参考图、参考视频各最多 50 张、10 段，参考音频最多 10 段 | 2–45，或自动 | 可选，或自适应 |
| `wan3.0-video`、`wan3.0-video-prime` | 提示词，可选首帧或首尾帧，或最多 10 张参考图、5 段参考视频、5 段参考音频 | 2–30，或自动；使用参考视频时与其合计最长 30 | 可选，或自适应 |
| `wan2.7-t2v*` | 提示词，可选一段音频 | 2–15 | 可选 |
| `wan2.7-i2v*` | 首帧必填，可选尾帧与一段音频 | 2–15 | 跟随首帧 |
| `wan2.7-r2v*` | 1–5 个参考图或参考视频，可选首帧 | 2–15，使用参考视频时最长 10 | 可选 |

默认 720p、5 秒，输出带声音的 mp4。`happywan*` 与 `wan3.0-video*` 可选 480p、720p、1080p，并可关闭声音；`wan2.7-*` 只有 720p 与 1080p。参数定义在 [video.go](../video.go)，不支持的参数在创建任务前拒绝。

使用 `happywan*` 与 `wan3.0-video*` 时：

- 首尾帧不能与参考素材同时使用。
- Studio 的表单把参考图、参考视频、参考音频各限制为最多 10 个。
- 参考视频与音频的时长、格式由百炼在任务运行时检查。不符合时任务失败并提示参数不被接受，不计费。`happywan*` 的参考视频合计最长 45 秒，`wan3.0-video*` 最长 15 秒，参考音频同样。
- 编辑参考视频时，比例选「自适应」，时长选「自动」。
- 没有接入的功能：`happywan-prime` 的 4K 与 HDR、视频尾帧图，`wan3.0-video*` 的文件与网页输入。

- 任务沿用现有的工作流操作，运行 ID 就是百炼的任务 ID，Agent 重启不影响已提交的任务。
- 创建任务从不重试。一次运行固定在提交它的节点。
- 计费秒数取百炼返回的 `usage.duration`，包含参考视频的时长，不足一秒按一秒计。`happywan-prime` 的参考视频在阿里云单价较低，平台对两者用同一单价。
- 资源紧张时，百炼可能改用 `wan3.0-video` 完成 `wan3.0-video-prime` 的任务，并按前者收费。平台仍按租户请求的 `wan3.0-video-prime` 计价。
- 百炼只能取消排队中的任务。已开始的任务会继续运行，阿里云仍可能收费，平台不向租户记账。

## 验证

用 httptest 模拟的百炼服务验证过请求形状、错误处理与计量。**尚未用真实 Key 验收**，模型名、尺寸与时长上限依据阿里云文档，最近一次核对为 2027-01-01。

首次启用时建议依次检查：

1. Gateway `/v1/models` 出现预期的模型。
2. 各发一条非流式与流式对话，再各测一次向量与重排。
3. 生成一张图像和一段最短的 720p 视频，核对 Console 用量明细中的张数与秒数，并与阿里云账单对照。
