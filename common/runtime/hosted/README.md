# 托管供应商（OpenAI 兼容）

本包实现以下种类：

- `kind: openai`
- `kind: gemini`
- `kind: deepseek`
- `kind: kimi`
- `kind: qwen`
- `kind: zhipu`
- `kind: minimax`
- `kind: openai_compatible`

这些供应商都提供 OpenAI 兼容的 `chat/completions`，因此共用 `internal/oaibase` 的客户端、并发上限、能力门禁和流式转换。本包只补充每家供应商的差异。Claude 官方 API 走 Messages 协议，见 [anthropic](../anthropic/README.md)。

dbx 界面上的「Custom」对应 `openai_compatible`；如果端点是 Messages 协议，对应 `anthropic_compatible`。

## 端点

`base_url` 是带版本号的根路径，请求路径在它后面直接拼 `/models` 和 `/chat/completions`，不再额外加 `/v1`。留空时使用下表的官方端点：

| kind | 默认 base_url | 说明 |
| --- | --- | --- |
| `openai` | `https://api.openai.com/v1` | 输出上限以 `max_completion_tokens` 发送 |
| `gemini` | `https://generativelanguage.googleapis.com/v1beta/openai` | 使用 Google 的 OpenAI 兼容端点（dbx 用的是原生 API）；模型 ID 去掉 `models/` 前缀 |
| `deepseek` | `https://api.deepseek.com/v1` | |
| `kimi` | `https://api.moonshot.cn/v1` | 国际站可改为 `https://api.moonshot.ai/v1` |
| `qwen` | `https://dashscope.aliyuncs.com/compatible-mode/v1` | |
| `zhipu` | `https://open.bigmodel.cn/api/paas/v4` | 国际站可改为 `https://api.z.ai/api/paas/v4` |
| `minimax` | `https://api.minimaxi.com/v1` | 国际站可改为 `https://api.minimax.io/v1`；输出上限以 `max_completion_tokens` 发送 |
| `openai_compatible` | 无，必填 | |

Key 以 `Authorization: Bearer` 发送。重定向一律不跟随，以 `protocol_error`（"redirect not followed"）返回，Key 不会被带到未声明的主机。

## 声明

在 Agent 本地配置中声明：

```yaml
runtimes:
  - id: openai
    kind: openai
    api_key_env: AISW_OPENAI_KEY     # 只存环境变量名
  - id: deepseek
    kind: deepseek
    api_key_file: /etc/aisw/keys/deepseek.key   # 私有文件路径，优先于 api_key_env
  - id: my-gateway
    kind: openai_compatible
    base_url: https://llm.example.com/v1
    api_key_env: MY_GATEWAY_KEY
    models: qwen3-coder glm-4.6      # 可选，空格或逗号分隔
```

### Key 只留在 Agent 本机

Key 在 Agent 启动和运行时重新加载时读取：设置了 `api_key_file` 时读该私有文件（Agent 本地设置页面填写 Key 时写入配置目录的 `keys/<id>.key`，0600），否则读 `api_key_env` 指定的环境变量。Key 不写进配置文件，本地声明的 Key 也不过隧道（控制面远程下发的 Key 只以密文过隧道，见下文）。文件读不到或环境变量没有设置时 Key 为空：供应商会以 `unauthorized` 拒绝，Agent 本身照常启动。`api_key_file`、`api_key_env` 与 `models` 只对托管种类生效，写在其他种类上会被忽略。

建议给这些变量起 Agent 专用的名字（例如 `AISW_OPENAI_KEY`），不要直接用 `OPENAI_API_KEY`：本机 CLI 中的 OpenCode 与 Pi 会透传所有 `*_API_KEY` 变量，用通用名字会让它们也拿到这把 Key。

`models` 可以写成空格或逗号分隔的字符串，也可以写成 YAML 列表；重复项会被去掉。

这些 ID 只能在本地声明，Gateway 下发的配置（`GatewayControl.config`）不能新建它们。唯一的例外是下一节的控制面远程下发，它走另一条消息，且只能新建 `remote-` 前缀的 ID。

Gateway 下发同一个 ID 时，`base_url` 必须与本地声明指向同一地址（协议与主机名不区分大小写，忽略默认端口与末尾斜杠），否则拒绝创建。端点、Key、Headers、TLS 与模型目录始终取本地值，所以即使 Gateway 被攻破，也无法把本机 Key 发到其他地址；下发的配置只能调整超时、并发与能力覆盖。

## 控制面远程下发

商户（自有节点 `tnode.`）与平台运维（平台节点）可以在 Console 填写接口与 Key，由控制面下发到 Agent，不必登录节点机器（2026-11-02）。这是「Key 只留在本机、不过隧道」的唯一例外，放宽范围如下：

自 2026-12-06 起，同一条链路也能下发本机 CLI（`claude`、`codex` 等）与本地推理服务（`ollama`、`vllm` 等），规则见下文「本机 CLI 与本地推理服务」。

- **Key 不以明文过隧道。** 控制面把该节点全部远程运行时整份打包（`common/remoteprovider.Bundle`），用 HPKE（DHKEM(P-256, HKDF-SHA256) + HKDF-SHA256 + AES-256-GCM）封装给节点证书公钥；`info` 绑定 node_id 与版本号。公钥由 Gateway 从 mTLS 对端证书取得，控制面只在它的指纹与 Registry 记录一致时才封装，因此 Gateway 报告的公钥不可伪造，Gateway 也读不到、改不了内容。
- **托管 API 不需要节点本地开关。** 商户节点与平台节点的 Agent 都直接接受托管 API 的下发（2026-11-02 起取消了 `remote_providers` 开关，旧配置里的这一项会被忽略）。能下发到哪台节点由控制面按 node_id 归属控制：商户只能写自己的 `tnode.` 节点，平台运维只能写平台节点。仍带开关的旧版 Agent 会回报 `disabled`，升级后即可接收。
- **与本地声明隔离。** 远程 ID 必须以 `remote-` 开头；与本地声明同 ID 时本地胜出，远程项回报 `conflict`。远程运行时同样受 `allowed_runtimes` 约束。端点必须是 https，且不能是回环、私网或链路本地地址字面量（解析到私网的主机名无法在这里拦截）。
- **整份、带版本。** 每次变更都发送整份列表，版本单调递增：同版本（多个副本各转发一份）不重复应用，更低版本回报 `stale`，空列表移除全部远程运行时。证书续期换了密钥后旧密文打不开，Agent 回报 `open_failed`，控制面对账时用新公钥重发。

### 本机 CLI 与本地推理服务

托管 API 之外，打包还可以携带两类运行时，校验同样在控制面与 Agent 两侧各做一次（`remoteprovider.ValidateProvider`）：

- **本机 CLI**（`runtime.Kind.IsLocalCLI`）：不带地址、Key 与模型，使用节点上已登录的账户；`claude`、`codex` 可带 `account_dir`（绝对路径或 `~/` 开头、已规范化、不含控制字符，Agent 展开 `~/` 后由 `runtime.Config.Validate` 再查一次）。
- **本地推理服务**（`runtime.Kind.IsLocalServer`：`vllm`、`sglang`、`ollama`、`comfyui`、`trtllm`、`tokenspeed`）：必须带 http 或 https 地址，允许 localhost、回环与私网地址，但拒绝链路本地、组播与未指定地址字面量（挡住 `169.254.169.254` 这类云厂商元数据服务）；Key 可选；不带模型，目录由服务自己列出。

这两类与托管 API 一样不需要节点本地开关：Console 能写哪台节点由控制面按 node_id 归属控制，Agent 收到即注册。

**旧版 Agent** 不认识这两类种类，会以 `invalid` 拒绝**整份**打包，同一节点上已下发的托管 API 也停在旧版本，直到 Agent 升级。先升级 Agent，再在 Console 添加本机 CLI 或本地推理服务。

Agent 把解开的打包保存为节点密钥目录下的 `remote-providers.json`（0600），重启后直接加载；解密时每次现读节点私钥。控制面侧接口、存储与配置见 [ControlPlane STATUS「托管供应商远程下发」](../../../service/aiServeWeaveControlPlane/STATUS.md#托管供应商远程下发)。

## 模型目录

模型目录由 `GET {base_url}/models` 读取。读取后：

- 保持供应商的顺序；
- 去掉重复项；
- 按 dbx 的规则去掉非聊天模型：
  - OpenAI：嵌入、图像、语音、审核、实时等，另外去掉只支持 Responses 接口的 `-pro`、`codex`、`deep-research` 模型；
  - Gemini：嵌入、图像、Live、TTS 等；
  - Qwen：语音、图像、OCR、重排等。

声明了 `models` 时，以声明为准。端点没有模型列表路由（404/405）时也接受声明，Probe 会以 `IdentityVerified=false` 标出这一点；没有声明时报上游错误，并提示声明 `models`。认证失败（401/403）从不被掩盖。

列表为空时，Discover 会给出警告，提示声明 `models`。

## 能力

发布的能力：

- `chat`
- `chat_stream`
- `tools`

视觉与结构化输出取决于具体模型，在通过 `capability_overrides` 声明之前保持未知。嵌入、转录、重排同样只在运维声明后放行。

## 验证

本仓库只用 httptest 模拟的端点验证过请求形状，尚未用真实 Key 实机验收。

启用后：

1. 确认 Gateway `/v1/models` 出现预期的模型；
2. 用 `/v1/chat/completions` 分别发送一条非流式消息和一条流式消息。
