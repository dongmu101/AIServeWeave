# Registry

通过 `aiserveweave-registry -h` 查看完整参数。部署端口和服务密钥见[配置索引](../../docs/configuration.md)，证书与令牌存放位置见 [STATUS](STATUS.md)。

| 分组 | 常用参数 |
| --- | --- |
| 服务与监控 | `-addr`、`-data-dir`、`-metrics-addr`、`-log-level`、`-version` |
| 证书与签发 | `-tls-host`、`-tls-cert`、`-tls-key`、`-issue-server-cert`、`-out-dir` |
| 服务凭据 | `-admin-token-file`、`-gateway-token-file` |
| 节点接入与管理 | `-registry-addr`、`-mint-token`、`-ttl`、`-bind-node-id`、`-revoke-token`、`-disable-node`、`-enable-node` |
