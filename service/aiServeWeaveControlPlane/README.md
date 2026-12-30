# aiServeWeaveControlPlane

用量库迁移 0009–0011 支持独立采购价、缓存净节省、普通输入成本及运维前缀诊断，租户扣费不变。见[配置和升级说明](../../docs/claude-agent-usage.md)。

[控制面配置索引](../../docs/configuration.md#控制面) · [本机开发](etc/controlplane.yaml) · [Compose 部署](../../deploy/controlplane.example.yaml)

## Claude CLI 重试历史

启用 `MetricsHistory` 并将 `GatewayAddrs` 指向 Gateway 的指标监听地址。`GET /operator/v1/metrics/history` 会返回 [Claude CLI 两项重试计数器](../aiServeWeaveGateway/README.md#claude-cli-重试指标)，采集时去掉节点和副本标签并全局求和。沿用原采集周期与保留期，无需迁移。旧版 Gateway 未提供时返回的历史不含这两组序列。

## 租户默认配额

新建与自助注册的租户默认每分钟 1200 次请求、每分钟 1 亿 Token、并发 16。同一租户的 Key 共享这些配额。升级不会改写已有租户的限额。所有者和管理员可通过 `PUT /admin/v1/tenants/limits` 调整。并发达到上限后，Gateway 默认允许短暂等待，详见[并发与排队](../aiServeWeaveGateway/README.md#并发与排队)。

## 注册邮箱验证码与平台邮件发送

发信设置不在 `controlplane.yaml` 中，由平台运维在 Console `/operator/email` 配置，经 `GET/PUT/DELETE /operator/v1/email` 与 `POST /operator/v1/email/test` 读写，存于 `email_settings` 表（base `0028`）。

**发送方式**有两种：

- **Brevo**：事务邮件 API，需要 API Key 和在 Brevo 中验证过的发件人。
- **SMTP**：需要主机、端口和连接加密方式，可选 `starttls`、`tls`（直连）或 `none`。登录名可选；填写登录名时，连接不能选 `none`。

**启用后的注册流程**：先调用 `POST /admin/v1/auth/signup/code` 收取 6 位验证码，再在 `POST /admin/v1/auth/signup` 中带上 `verification_code`。公开的 `GET /admin/v1/auth/signup/options` 返回 `{"email_verification": bool}`，Console 据此决定是否显示发码步骤。未保存或未启用时，注册行为与以前相同。

**密钥**以 `Auth.AccessSecret` 经 HKDF 派生的密钥加密，任何接口都不会返回。轮换 `AccessSecret` 后须重新填写。

上限、状态码与取舍见 [STATUS「租户自助注册」](STATUS.md#租户自助注册)。

## Gemini Nano Banana 3

仅平台运维可为平台节点写入 APIMart 配置。个人工程使用 studio/0013 迁移，素材按工程登记，删除工程后进入待清理状态。 [配置与验收说明](../../docs/studio-nano-banana-3.md)。

## 多 Agent 协作

保存[协作房间](../../docs/agent-collaboration.md)的成员、任务、时间线和回合。升级时执行 `studio/0014`–`0018` 迁移。`StudioCollabRetention` 设置闲置房间的保留时长，默认 30 天。
