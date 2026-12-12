# aiServeWeaveGateway

## Claude Code 账号停用

收到 Agent 上报的 `cli_usage.status=restricted` 后，Gateway 按节点和运行时 ID 排除对应 Claude Code 登录，覆盖新请求、计数与已绑定的工具续接。该状态不按额度窗口过期，后续完整上报可替换它。详见 [Agent 恢复步骤](../aiServeWeaveAgent/README.md#claude-账号保护与恢复)。

## Gemini Nano Banana 3

图像 API 与编排支持基础生成和参考图。Studio 专用生成请求支持蒙版及多文件输出，并提供个人图片工程、版本与素材接口。详见 [OpenAPI](openapi.yaml)。 [配置与验收说明](../../docs/studio-nano-banana-3.md)。
