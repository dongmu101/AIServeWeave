# DeepSeek 与 Claude Code Agent

`claude_code_agent` 供文本客户端使用。Gateway 把请求交给 Agent，本机一次性容器中的 Claude Code 选择和执行工具，再把执行结果发给 DeepSeek。调用方收到最终答复。直接调用 DeepSeek API 可继续用 `deepseek`，现有 Claude 订阅和调用方工具流程继续用 `claude`。

## 启用

1. 在部署 Agent 的主机上准备可运行 Linux 容器的 Docker，确保 **Agent 服务账户**能访问本机 Docker 引擎。Docker 管理权限很高，建议用专用节点或独立的 rootless 引擎。运行时不自动安装 Docker 或拉取镜像。
2. 在仓库根目录构建[示例镜像](../../../deploy/agent/claude-code/Dockerfile)。镜像基于 Node.js 24，固定 Claude Code 2.1.346。

```sh
docker build -t aisw-claude-code:local deploy/agent/claude-code
```

3. 在本地设置页选择 **DeepSeek + Claude Code Agent (Docker)**，输入模型名和 Key。也可在 Agent 的 YAML 中合并如下声明，并为服务进程设置 `AISW_DEEPSEEK_KEY`。可改用权限为 0600 的 `api_key_file`，文件优先。环境变量变化需要重启服务。使用运行时白名单时把 `deepseek-agent` 加入现有的 `gateway.allowed_runtimes`。

```yaml
runtimes:
  - id: deepseek-agent
    kind: claude_code_agent
    models: [deepseek-flash]
    model_aliases:
      deepseek-flash: 7x-ops-Flash
    api_key_env: AISW_DEEPSEEK_KEY
    base_url: https://api.deepseek.com/anthropic
    agent_image: aisw-claude-code:local
    agent_max_turns: 12
```

最后三项是默认值，镜像名和回合数通过 YAML 调整。运行时只接受本地声明。自定义上游需支持 HTTPS、Bearer 认证、Anthropic Messages 的工具调用和用量字段。Agent 在根地址后追加 `/v1/messages`，不跟随重定向。探测只验证本机镜像、CLI 与配置，不验证 Key 余额或模型可用性。

4. 用控制面签发的 Gateway 调用凭据测试。未启用 Gateway 路由表时，上例在 `/v1/models` 中显示 `7x-ops-Flash`，请求和回复也使用这个名称。

```sh
curl "$GATEWAY_URL/v1/chat/completions" \
  -H "Authorization: Bearer $GATEWAY_KEY" -H 'Content-Type: application/json' \
  -d '{"model":"7x-ops-Flash","messages":[{"role":"user","content":"调用 workspace-check 技能检查示例工作区。"}]}'
```

## 模型别名

`model_aliases` 是仅适用于 `claude_code_agent` 的可选 YAML 映射。左侧填 `models` 中的上游模型 ID，右侧填要发布的完整名称。Agent 保留别名的大小写，调用 Claude Code 和上游时使用左侧的真实 ID。未指定别名的模型沿用 `<上游 ID>-agent`。每个模型只发布一个名称。设置页保存时保留仍在列表中的模型别名。

- 别名需与同一运行时的其他公开名称（含默认名称）互不重复。未知上游、空名称、含空格或保留名 `default` 会导致配置校验失败。YAML 映射键忽略大小写，不能用别名区分仅大小写不同的上游 ID。
- 如已启用 Gateway 路由表，在 Console 的「模型路由」把「运行时模型」更新为 `7x-ops-Flash`。要保留同名对外 ID，「模型别名」也填 `7x-ops-Flash`。按最终对外名称检查授权和价格。未启用路由表时无需新增路由。

## 工具、技能和记忆

示例镜像的内容位于 [deploy/agent/claude-code](../../../deploy/agent/claude-code)。按需调整并重新构建镜像。所有能调用该运行时的用户均可能读到镜像内的文件，模型上下文会发送至上游。**不要复制个人配置目录、登录、私钥、生产代码或其他用户的记忆。**

| 镜像构建目录 | 用途 |
| --- | --- |
| `project/` | 每次复制到临时工作区，含项目说明 `CLAUDE.md`。需要的编译器和依赖可预装在镜像内 |
| `profile/skills/<名称>/SKILL.md` | Claude Code 的用户级技能，示例为 `workspace-check` |
| `profile/settings.json` | 管理员提供的可信 Hooks，示例为 SessionStart |
| `profile/memory/MEMORY.md` | 预置 Memory。CLI 开启自动记忆，运行中的写入只在本次容器内有效 |

- 允许 `Read`、`Glob`、`Grep`、`Edit`、`Write`、`Bash`、`Skill`。不接收调用方工具，不启用外部 MCP。容器内允许执行命令。每请求创建新的工作区，结束后清理，不修改宿主机项目、不跨请求共享写入。需要保留改动时，请让模型在最终答复中给出补丁。
- 容器使用非 root 用户、只读根文件系统、512 MiB 临时目录、2 CPU、1536 MiB 内存、128 个进程上限。没有宿主机挂载、Docker 套接字或外部网络。容器内 HTTP 请求通过标准输入输出中继，只有 Agent 负责添加真实 Key、固定目标模型和访问上游。
- 默认每个运行时并发 1，另受整机 CLI 准入控制。每次请求默认 5 分钟，空闲 60 秒。回合数可设 1–64，Agent 对额外上游调用再留 4 次余量。文本上限及采样参数限制沿用[其他 CLI 的 Chat 输入](README.md)。`max_tokens` 不强制执行。SSE 在任务完成后发送最终答复及结束事件，不转发中间工具记录或逐词增量。
- 成功请求汇总多次上游 Messages 响应的用量，包含上游报告的缓存明细。失败或取消前的请求仍可能产生上游费用。请为本运行时单独设定供应商预算。

## 验证

构建示例镜像后，在仓库根目录执行以下测试。第一条使用模拟上游，不消耗真实额度。第二条在 macOS 或 Linux 使用临时 `AISW_DEEPSEEK_KEY` 访问真实 DeepSeek，产生费用。测试启动本地 Gateway 和 mTLS 隧道，核对 Bash 生成的随机 UUID 与最后答复。

```sh
AISW_CLAUDE_AGENT_TEST=1 go test -count=1 ./service/aiServeWeaveAgent/cliagent ./service/aiServeWeaveGateway/e2e -run 'TestAgent|TestClaudeAgentAliasThroughTunnel'
AISW_DEEPSEEK_LIVE=1 go test -count=1 ./service/aiServeWeaveGateway/e2e -run TestLiveClaudeCodeAgentThroughTunnel -v
```
