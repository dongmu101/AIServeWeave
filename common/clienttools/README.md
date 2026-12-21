# 客户端工具兼容层

客户端负责声明工具、审批操作、执行调用和回传结果。Gateway 和 Agent 共用 `common/clienttools`，根据请求里的声明做转换。判断依据是工具名、参数结构和客户端声明的能力，客户端品牌和版本不参与选路。

## 工具注册和身份

`Registry` 按请求建立双向索引。客户端工具的身份包含类型、命名空间和原名。普通函数使用首个声明的位置，比较参数时忽略 JSON 对象的键顺序，保留数组顺序和整数精度。相同声明只注册一次。不同身份展平到同名，或同一身份的说明、参数、严格模式或格式冲突时，Responses 返回 400。

后端命名限制产生的冲突可以消除。Codex 先保留可直接使用的名称，再按原名排序给其余工具分配别名，必要时加 `_1` 等后缀。注册、提示、历史回放、回调和会话复用都使用最终的映射。仅在历史中出现的名称不能授予调用权限。

`ForBackend` 描述适配器支持的工具选择、快捷入口、名称和数量上限以及参数转换。模型能否使用工具仍由调度器检查。原生协议透传沿用各自校验。

## 客户端工具搜索

Gateway 按 [OpenAI Tool Search](https://developers.openai.com/api/docs/guides/tools-tool-search/) 的客户端模式处理三轮调用。

1. 请求声明 `{"type":"tool_search","execution":"client"}`。Gateway 将搜索封装成普通函数，默认接收字符串 `query`，也接受调用方提供的对象参数定义。为避免覆盖用户函数，搜索别名避开当前声明与历史中的普通工具名。
2. 模型请求搜索时，客户端收到 `tool_search_call`。其 `arguments` 是对象。客户端完成搜索后，在下一次输入中返回 `tool_search_output`，使用相同的 `call_id`、`execution: "client"` 和 `tools` 数组。没有匹配项时返回空数组。
3. Gateway 合并已加载的函数、自定义工具和命名空间成员。客户端按正常工具协议执行调用并回传结果。普通函数的返回文本无法注册工具。

声明客户端搜索时，标记 `defer_loading: true` 的工具或命名空间成员等搜索结果中出现后才提供给模型。未声明搜索时，保留原来的立即注册行为。搜索结果可以提供新工具，客户端应只返回自己信任的定义。搜索服务端托管工具、混用其他类型的结果、重复或缺失搜索 ID 都会被拒绝。

无状态请求保留完整搜索历史。启用持久化时，Gateway 从租户的 `previous_response_id` 恢复历史并重新建立索引，搜索结果随对应轮次保存。工具集合变化会使 Codex 重建线程并回放历史。工作区的 `ALL_TOOLS` 查询只列出工具名称，不能代替返回完整定义的搜索协议。

## 一次调用如何往返

以 Responses 里的 `namespace=functions`、`name=exec`、`type=custom` 为例。

1. Gateway 合并 `tools` 和 `additional_tools`。声明、历史和指定工具都用 `QualifiedName` 得到 `functions__exec`。自定义工具的自由文本由 `WrapInput` 放进只有一个 `input` 字符串的参数对象。
2. Agent 对规范化的 `runtime.ChatRequest` 调用 `Analyze`。当工具说明明确声明了 `exec_command`，且没有直接命令工具或名称冲突时，Codex 或 Antigravity 可以把 `client_exec_command` 提供给模型。
3. 后端先校验调用名和参数，再用本次请求的 `Workspace.Restore` 还原客户端调用。命令参数作为 JSON 数据传递。生成的快捷入口不进入客户端历史。客户端直接声明的同名函数保留原始参数。
4. Gateway 用原始声明恢复 `namespace`、`name` 和 `custom_tool_call`，用 `UnwrapInput` 取回自由文本。客户端返回带原 `call_id` 的 `custom_tool_call_output`。普通响应和流式响应共用这套映射。

如果客户端直接声明了顶层 `exec` 或 `functions.exec`，回调会逐字保留该名称。已有的双下划线不作为反向拆分名称的依据。MCP 命名空间末尾已有分隔符时只保留一处分隔符。

## 后端边界

| 接入点 | 共享规则 | 适配器负责 |
|---|---|---|
| [Gateway](../../service/aiServeWeaveGateway/httpapi/responses_tools.go) | 函数去重、命名空间、自由文本参数、指定工具和[客户端搜索](../../service/aiServeWeaveGateway/httpapi/responses_discovery.go) | 各前门的输入格式、工具类型、调用 ID 及 JSON / SSE 事件 |
| [Codex](../../service/aiServeWeaveAgent/codexcli/README.md#工作区工具选择) | 发现客户端能力、生成快捷入口、还原回调 | app-server 名称限制、动态工具注册、宿主隔离和会话续接 |
| [Antigravity](../../service/aiServeWeaveAgent/cliagent/README.md#antigravity-结构化输出与工具调用) | 同一套入口识别与回调还原 | 输出 Schema、工具数量和字节限制、原生工具事件拦截 |
| Claude CLI 订阅模式 | 会话内工具集合固定 | 原生 Messages 候选包含这种后端时，Responses 在首轮拒绝动态工具搜索 |
| [Claude Code Agent](../../service/aiServeWeaveAgent/cliagent/CLAUDE_AGENT.md) 和 Anthropic 转换 | 解析指定函数选择 | 调用方工具直连、原生 Messages 和各自的权限检查 |

Chat Completions 直接使用标准函数声明。Gemini API 的函数参数、Anthropic Messages 的输入结构由各前门先转换为标准函数。原生透传请求、其他推理后端及仅支持生图的 Gemini CLI 不自动获得终端快捷入口。

## 新增客户端时的验收矩阵

| 输入 | 应验证的结果 |
|---|---|
| `exec`、`functions.exec`、`functions__exec` | 同一终端操作返回对应的原名。仅有调用示例不能启用终端 |
| 入口参数只有一个必填的字符串 `input` | 根类型须允许对象。缺省、`null` 或包含 `object` 的类型列表可用，仅允许数组的声明不生成快捷入口 |
| 多个入口同时出现，交换声明顺序 | 优先选择正式声明终端的入口，其次是支持 `ALL_TOOLS` 的目录，最后是仅声明标准输入的入口。同级按命名空间、点号、裸名排序 |
| 直接命令、客户端已占用的快捷入口、历史同名调用 | 保留客户端工具。历史不会启用当前请求未声明的工具 |
| 没有工具、参数结构不匹配、禁用工具、强制或指定调用 | 不添加快捷入口，后端原有支持范围不变 |
| 相同声明同时出现在 `tools` 和 `additional_tools` | 只注册一次。说明、参数或类型冲突时拒绝 |
| MCP、超长名称或终端别名被占用 | 客户端原名保留，生成的别名唯一且不超过后端限制。交换声明顺序不改变映射 |
| 搜索、结果、调用和回传经过不同实例 | 搜索结果中的工具在后续回合可用。错误或重复 ID 不会加载工具 |
| 搜索参数分片、晚到的 ID 和交错的普通函数 | 每个调用只有一个完整输出项。损坏的搜索调用不写入历史 |
| 顶层名称与命名空间展平结果冲突，或不同工具类型同名 | Responses 返回 HTTP 400，避免将调用还原成错误的类型或命名空间 |
| 自定义工具、MCP、带引号或换行的参数 | JSON 和 SSE 中保留调用标识和输入。结果可经另一个 Gateway 实例回传 |
| Antigravity 增加快捷入口后超出 64 个工具或超出 Schema 大小限制 | 只使用原始声明，客户端自身超限仍按原规则拒绝 |

复验工作区读取时，在客户端临时项目放一个随机内容的文件，提示中只提供文件名。检查首次调用的名称和参数、客户端实际执行位置、回传的调用 ID，以及最终回复是否包含随机内容。仅凭工具总数或模型自述不能确认文件读取成功。
