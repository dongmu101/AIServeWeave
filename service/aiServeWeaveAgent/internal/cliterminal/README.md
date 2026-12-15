# cliterminal

[本机命令用法](../../README.md#本机交互终端) · [依赖边界](../../../../docs/agents/dependencies.md#agent-本机交互终端)

仅供 Agent 本机操作和终端测试。调用方负责创建与结束会话，不提供网络入口、全局会话表或转录持久化。CLI 可以按照当前系统用户的权限读写文件、执行工具和保存历史。屏幕可能包含敏感内容，不应写入日志或发送给租户。

## 两种使用方式

- `Attach(ctx, kind, in, out)` 要求本机输入和输出均为终端。它把宿主端切换为原始模式，转发键盘与输出字节，每 200 毫秒检查窗口大小。真实终端负责应答查询，VT 同步维护画面并丢弃自身应答，避免重复输入。正常结束、取消和 `Ctrl+]` 退出都会恢复终端。
- `Start(ctx, kind, columns, rows)` 为本地 Go 调用创建独立会话。没有外部终端时，VT 直接将终端查询应答写回子进程。两种入口仅接受 `claude`、`codex` 和 `antigravity`，通过 PATH 查找固定命令，不拼接 shell 或透传额外参数。

| 方法 | 行为 |
| --- | --- |
| `Write` | 写入原始字节，回车可用 `\r`。只有 Attach 会解释退出快捷键 |
| `Resize` | 更新 PTY 与 VT 尺寸。宽高须为正，最多 1024 列、512 行、总计 131072 格 |
| `Changed` | 合并连续的屏幕刷新通知，收到后读取快照。退出信号由 `Done` 提供 |
| `Snapshot` | 返回去除末尾空行的可见文本、尺寸、从零开始的光标位置、光标隐藏和备用屏幕状态 |
| `Done` / `Wait` | 等待进程与输出处理结束，退出后仍可读取最终快照。非零退出保留 `exec.ExitError` |
| `Close` | 取消并等待清理，可重复调用。Unix 回收进程组，Windows 回收 Job |

建议为 `Start` 传入带期限的上下文，成功后立即 `defer session.Close()`。屏幕可随时重绘，不能把可见文字当作推理回复或审批依据。实际会话继承当前工作目录。Codex 和 Antigravity 沿用当前环境。`claude` 仅继承运行路径、账户登录、终端、代理和证书等必要配置，忽略传入的 `TZ`、SSH 连接信息和自定义请求头，使用宿主机系统时区。它还会应用 [Agent 隐私设置](../../README.md#claude-code-隐私设置)和 `--settings '{"spinnerTipsEnabled":false}'`，隐藏加载提示。

## 验证

在仓库根目录执行以下命令。macOS 和 Linux 测试使用临时可执行文件和实际 PTY，不调用模型。Windows 交叉构建只能检查编译，仍需在 Windows Terminal 验证 ConPTY、键盘输入、缩放与退出恢复。

```bash
go test -race ./service/aiServeWeaveAgent/internal/cliterminal
go test ./service/aiServeWeaveAgent/internal/cliprocess ./service/aiServeWeaveAgent
```
