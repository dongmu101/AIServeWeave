# 多 Agent 协作（协作房间）

Studio 用户建立一个协作房间，为 2 到 8 名成员填写名字、角色说明和模型，再写下目标。成员由平台节点上的 Claude Code 扮演，共用一块任务板，互相发消息、传文件、交接任务。成员可以分布在不同节点、使用不同模型，彼此没有上下级。

功能默认关闭。规则与设计见[规格](../.scratch/agent-collab/spec.md)，接口见 [Gateway OpenAPI](../service/aiServeWeaveGateway/openapi.yaml) 的 `/studio/v1/collab/*`。

## 前提

- 至少一个节点运行 `kind: claude_code_agent`，且为 [Docker 模式](../service/aiServeWeaveAgent/cliagent/CLAUDE_AGENT.md#docker-模式默认)。宿主机模式和订阅账号不参与协作。
- 用户所在租户能访问该节点，见 [Agent 共享设置](agent-sharing.md)。
- Gateway 已开启 `-studio` 并配置控制面。
- 传文件和跨成员传代码需要[对象存储](../deploy/README.md)（部署存储或租户自有存储）。没有存储时房间仍可运行，但上传返回 503，成员附带的文件会被记为未送达。

## 升级与开启

按此顺序升级，最后才打开开关：

1. **控制面**：启动时执行迁移 `studio/0014`–`0018`，新增五张表 `collab_rooms`、`collab_members`、`collab_tasks`、`collab_events`、`collab_turns`。只新增，不改已有表。
2. **Gateway**：全部副本。
3. **Agent 与镜像**：镜像需要新增的 `/workspace` 目录。默认镜像 `dongmu101/aisw-claude-code:latest` 须先由发布者[重新发布](../RELEASING.md)，或在节点上自行构建：

   ```bash
   docker build -t aisw-claude-code:local deploy/agent/claude-code
   ```

   每日自动更新只叠加新版 Claude Code，不会加上这个目录。镜像没有它时，节点不上报协作能力，其他功能不受影响。
4. **Studio**。
5. 在节点的 YAML 中开启，然后重启 Agent：

   ```yaml
   runtimes:
     - id: deepseek-agent
       kind: claude_code_agent
       # 其余字段保持不变
       agent_collab: true
       agent_max_workspaces: 20
       agent_workspace_mb: 2048
   ```

6. 开启 Gateway 的 `-studio-collab`。Compose 部署在 `deploy/.env` 中设置后重建 Gateway 容器：

   ```bash
   # deploy/.env
   AISW_STUDIO_COLLAB=true
   ```

   ```bash
   cd deploy && docker compose up -d gateway
   ```

刷新 Studio，侧栏出现「协作」，点「新建房间」开始。派任务、插话、暂停、重试和收文件都在房间页面里。

看不到入口或不能建房间时：

| 现象 | 原因 |
| --- | --- |
| 侧栏没有「协作」 | Gateway 或 Studio 早于 v5.5.1，或没有开启 `-studio-collab` |
| 新建房间时没有可选模型 | 还没有当前租户可访问的节点上报协作能力：检查节点的 `agent_collab`、镜像是否含 `/workspace`，以及 [Agent 共享设置](agent-sharing.md) |
| 上传文件返回 503 | 没有配置对象存储 |

关闭时先关掉 `-studio-collab`，进行中的回合会记为中断。节点侧关闭 `agent_collab` 后，已有工作区仍能被清理。

## 配置

| 位置 | 配置 | 默认 | 说明 |
| --- | --- | --- | --- |
| Agent | `agent_collab` | `false` | 允许本节点承载协作成员，仅 Docker 模式 |
| Agent | `agent_max_workspaces` | `20` | 本机最多保留的工作区（Docker 卷）数，1–1000。达到后，新成员改派其他节点或等待 |
| Agent | `agent_workspace_mb` | `2048` | 单个工作区大小上限，64–1048576。运行中每 15 秒检查一次，超过则该回合失败 |
| Gateway | `-studio-collab`（Compose：`AISW_STUDIO_COLLAB`） | `false` | 提供接口并执行回合，须同时开启 `-studio` |
| 控制面 | `StudioCollabRetention` | `720h` | 房间闲置多久后整间清理 |

Agent 的三项不在本地设置页中，从设置页保存时保留 YAML 中的值。

大小上限靠定期检查实现，不是磁盘配额，短时间内可能超出。请按 `agent_max_workspaces × agent_workspace_mb` 预留磁盘。

每个用户最多 100 个房间，最多同时运行约 8 个回合，每个租户约 20 个；每个 Gateway 副本最多 16 个。回合同时受租户并发、节点权限、配额和余额约束。

部署存储中的房间文件按 `-studio-artifact-retention` 计算保留期，从写入时算起。房间保留得更久时，较早的文件可能先被清理。

## 使用

新建房间时可从「开发、测试、评审」模板开始，角色说明都能修改。初始代码以 git bundle 上传：

```bash
git bundle create project.bundle --all
```

其他文件（包括压缩包）放进成员的 `inbox/`。工作区不能联网，请一并提供所需依赖。

成员每个成功的回合结束后，有变化的代码会自动保存为快照，其他成员下次醒来时得到 `<成员>/<分支>` 远端分支，自行合并。尚未提交的修改放在快照的 `uncommitted` 分支中。快照超过 64 MiB 时先舍去该分支，仍超过则不保存，因此不要把构建产物留在仓库里。平台不连接远程仓库，完成后从房间时间线下载代码，再取回本地：

```bash
git fetch developer-code.bundle 'refs/heads/*:refs/remotes/developer/*'
```

房间的状态：

| 状态 | 含义 | 如何继续 |
| --- | --- | --- |
| 进行中 | 有成员在工作或排队 | — |
| 等你处理 | 成员在提问、任务受阻或没有可做的事 | 回复、新增任务或重试 |
| 已暂停 | 你点了暂停，或触及用量上限、连续 60 个回合没有你的发言、余额耗尽、账号失去权限 | 处理原因后点「继续」 |
| 已完成 | 全部任务完成并经另一名成员复核 | 发消息或新增任务可再次开始 |

默认用量上限为 500 万 token。上限在回合之间检查，正在运行的回合不会因此中断，所以实际用量可能超出一个或几个回合。

## 中断与恢复

- 已经开始的回合在 Gateway 重启、节点断线或超时后**不会自动重跑**，避免重复扣费和重复修改。成员显示为停止，由用户点重试。
- 尚未开始的回合由其他 Gateway 副本接手。
- 节点长期离线时，可将成员移到另一个节点。新工作区只恢复最后保存的代码快照和收到过的文件，未提交的修改在 `uncommitted` 分支里，其他内容会丢失。
- 失败、取消或中断的回合，其消息、任务变化和附件一律不生效，但已产生的用量照常计费。

## 安全边界

- 每个成员在单独的容器中运行：断网、非 root、只读镜像，只挂载自己的卷。成员看不到彼此的工作区和宿主机文件。
- 上游请求由 Agent 中继，Key 不进入容器。
- 动作由 Agent 与控制面各校验一次。其他成员的消息和文件只当作数据，不带权限。
- 房间只属于创建者，同租户的其他用户无法读取。
- 对话内容和文件会发送给所选模型的上游，运行节点的运维能接触到工作区。**不要放入不应交给该节点或上游的内容。**

## 观察

- Gateway 指标 `gateway_studio_collab_turns_total{status}`：`succeeded`、`failed`、`canceled`、`interrupted`、`released`（未开始即交回）、`lost`（租约已被他人接手）。
- 用量记录的端点为 `studio_collab`。
- 成员正在输出的文字只在页面连接的 Gateway 副本恰好运行该回合时实时显示。其他情况下回合结束后才出现，任务、消息和状态不受影响。

## 验收状态

代码已交付，未部署。以下为 2026-12-29 在开发机上的结果。

已通过：

| 范围 | 内容 |
| --- | --- |
| 默认测试 | 全仓 `go test ./...`；Studio 的 lint、类型检查、182 项测试和构建 |
| 竞态检查 | 协作规则、隧道编解码、调度、隧道两端、协作接口与端到端用例 |
| 数据库 | 临时 MySQL 8.4 与 PostgreSQL 18 上的迁移、并发认领和读写 |
| 容器 | 真实 Docker 与 Claude CLI，模拟上游：工作区跨回合保留、成员互不可见、断网、取消后容器退出、只清理本房间的卷 |
| 端到端 | 真实 Gateway、mTLS 隧道和两个 Agent，模拟上游：代码与附件跨节点交接、退回修复、复核完成。Gateway 重启用例确认排队回合继续、已开始的回合不重跑 |
| 浏览器 | 无头 Chrome 走完建房、观察、回答、停止、重试、改派、下载和删除，含手机宽度 |

未验收：

- **真实模型上游。** 成员能否稳定分工、交接和收敛，以及每个房间的实际用量，都还没有数据。
- 重新发布后的默认镜像。容器测试使用本地构建的镜像。
- 部署环境中的多副本、多台主机、长时间运行，以及真实 S3 或 WebDAV 存储。

容器测试可重复运行，不产生上游费用：

```bash
docker build -t aisw-claude-code:collab-test deploy/agent/claude-code
export AISW_CLAUDE_COLLAB_TEST=1 AISW_CLAUDE_COLLAB_IMAGE=aisw-claude-code:collab-test
go test ./service/aiServeWeaveAgent/cliagent -run 'Collab|Workspace'
go test ./service/aiServeWeaveControlPlane/e2e -run TestLiveCollabContainers
```
