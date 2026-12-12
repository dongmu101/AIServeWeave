# aiServeWeaveControlPlane

[控制面配置索引](../../docs/configuration.md#控制面) · [本机开发](etc/controlplane.yaml) · [Compose 部署](../../deploy/controlplane.example.yaml)

## 租户默认配额

新建与自助注册的租户默认每分钟 1200 次请求、每分钟 1 亿 Token、并发 16。同一租户的 Key 共享这些配额。升级不会改写已有租户的限额。所有者和管理员可通过 `PUT /admin/v1/tenants/limits` 调整。并发达到上限后，Gateway 默认允许短暂等待，详见[并发与排队](../aiServeWeaveGateway/README.md#并发与排队)。

## Gemini Nano Banana 3

仅平台运维可为平台节点写入 APIMart 配置。个人工程使用 studio/0013 迁移，素材按工程登记，删除工程后进入待清理状态。 [配置与验收说明](../../docs/studio-nano-banana-3.md)。
