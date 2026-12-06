# 05 AI 操作编辑器

Status: needs-triage
Blocked by: 04

## 内容

- 命令白名单：从 `commands` 注册表挑常用、`Instant`、参数可校验的命令，生成工具 schema（随固定版本生成并提交）。
- 编辑页 AI 面板：用户描述 → LLM 工具调用 → 经桥 dispatch → 结果与 `snapshot` 回传模型 → 继续或收尾。每步在编辑器历史中可撤销。

## 待定

- LLM 调用入口：Studio 对话（`/studio/v1/conversations`）不支持客户端工具。候选：Gateway 新增 Studio 会话可用的带工具对话接口；或 Studio BFF 以会话身份调用 `/v1/chat/completions`（需确认会话鉴权与计费）。实施前核对 Gateway 现状再定。
- 模型是否需要多模态（看 snapshot）；不支持时只回传 `state`。

## Comments
