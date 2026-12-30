# 服务器安装与更新

参见[配置索引](../docs/configuration.md)。[部署变量](.env.example)按安装、日常调整和主机资源分组，[控制面配置](controlplane.example.yaml)按服务功能分组。已有部署只补需要的字段，保留原有密钥。

## 初次安装

```bash
deploy/install.sh \
  --owner-email owner@example.com \
  --operator-email operator@example.com \
  --https \
  --advertise-addr agent.open7x.com:443 \
  --agent-public-url https://www.open7x.com
```

`--advertise-addr` 的 443 指宿主机 Nginx 的 SNI 入口，安装后按下文「公网 443 入口」配置 Nginx。

需要在 Console 显示注册入口时增加 `--signup`。可用 `deploy/install.sh --help` 查看安装参数。

## 发布镜像

以下为独立的发布示例。使用 `PREBUILT=dist` 时，目录中的构建产物须与指定版本一致，省略该参数会在本机编译。

```bash
make release VERSION=v3.0.0
make publish VERSION=v3.1.1 PREBUILT=dist PUBLISH_TAGS="v3.1.1 latest" FORCE=1
```

## 更新

```bash
deploy/upgrade.sh
```

升级收尾时，脚本默认在 Linux 宿主机执行 `sync`，再向 `/proc/sys/vm/drop_caches` 写入 `1`，释放整台宿主机可丢弃的文件页缓存。权限不足、接口受限或刷盘失败时会告警，升级仍会完成。清理后首次读取文件可能增加磁盘 I/O。

升级会重建 Gateway。Compose 给 Gateway 的 `stop_grace_period` 为 75 秒：Gateway 收到 SIGTERM 后先等进行中的请求结束，再关闭 Agent 隧道，每段最多 30 秒，空闲时立即退出。新容器开始监听并等 Agent 重新连上之前，单副本部署的新请求会短暂收到 502 或 503，客户端重试即可。

## 公网 443 入口

网站、Agent 隧道和 Registry 共用宿主机的 443。Nginx 的 stream 层读取 TLS ClientHello 里的 SNI 后分流，不解密：

| SNI | 去向 | TLS 由谁终结 |
| --- | --- | --- |
| `agent.open7x.com` | Gateway 隧道 `127.0.0.1:8443` | Gateway（mTLS） |
| `registry.open7x.com` | Registry `127.0.0.1:9443` | Registry（mTLS） |
| 其他（www、api、studio） | Nginx http 层 `127.0.0.1:4443` | Nginx |

隧道和 Registry 用 Registry 签发的证书做双向认证，Gateway 从 Agent 的客户端证书读出节点身份，Agent 只信任 Registry 的 CA。所以这两个域名不能像 `api` 那样在 Nginx 终结 TLS，只能透传；DNS 必须是仅 DNS（Cloudflare 灰色云）。只开放 443 还能避开部分线路或防火墙对非常用端口的拦截。

配置步骤：

1. 确认 Nginx 带 stream 模块：`nginx -V 2>&1 | grep -oE 'with-stream(_ssl_preread_module)?' | sort -u` 应输出两行。Debian/Ubuntu 发行版的包需要 `apt install libnginx-mod-stream`。
2. 备份 `/etc/nginx`。把 [nginx.stream.example.conf](nginx.stream.example.conf) 放到 `/etc/nginx/aisw-stream.conf`，在 `/etc/nginx/nginx.conf` 的最外层（`http {}` 之外）加 `include /etc/nginx/aisw-stream.conf;`。
3. 按 [nginx.example.conf](nginx.example.conf) 更新 `/etc/nginx/conf.d/aiserveweave.conf`：HTTPS 站点改为 `listen 127.0.0.1:4443 ssl proxy_protocol`，真实 IP 改由 PROXY 协议头还原，转发头和日志使用 `$client_ip`。
4. `nginx -t && systemctl restart nginx`。443 从 http 层移到 stream 层，必须 restart，网站中断约 1 秒。之后只改 http 层内容时用 reload 即可。
5. 自检：

```bash
curl -s -o /dev/null -w '%{http_code}\n' https://api.open7x.com/v1/models          # 401 或 200
openssl s_client -connect 127.0.0.1:443 -servername agent.open7x.com </dev/null 2>/dev/null | grep -m1 subject
openssl s_client -connect 127.0.0.1:443 -servername registry.open7x.com </dev/null 2>/dev/null | grep -m1 subject
tail -n 3 /var/log/nginx/access.log      # 第一列是客户端 IP，不是 127.0.0.1
tail -f /var/log/nginx/stream.log        # sni=... upstream=...（连接关闭时才写入）
ss -Htn state established '( sport = :443 )' | awk '{print $4}' | sort | uniq -c   # 当前连在 443 上的对端
```

Registry 签发的服务端证书 CN 都是 `aiserveweave-registry`，Gateway 隧道证书也一样，校验看 SAN 里的域名。

### 从 8443 / 9443 迁移

已有部署的 `deploy/.env` 保留旧端口，升级不会自动切换。按以下顺序迁移，每一步都可单独回退：

1. 按上面的步骤配置 Nginx。此时 8443 与 9443 仍对外开放，现有节点不受影响。
2. 在 `deploy/.env` 设置 `GATEWAY_ADVERTISE_ADDR=agent.open7x.com:443`、`REGISTRY_ADVERTISE_ADDR=registry.open7x.com:443`，然后执行 `docker compose up -d gateway controlplane`。Gateway 经名册把新地址推给所有已连接的 Agent，新签发的接入包与安装命令也使用 443。Agent 收到名册后会关闭 8443 上的种子连接、改拨 443，因此切换前先确认每个节点都能访问 `agent.open7x.com:443`，否则该节点会离线。
3. 在 Gateway 主机用 `ss -Htn state established '( sport = :443 )'` 确认各节点的公网 IP 已连在 443 上，节点日志出现 `tunnel connected`。`stream.log` 只在连接关闭时写入，长连的隧道不会立刻出现在里面。
4. Agent 重启时先拨本地 `agent.yaml` 的 `gateway.endpoints`，再由名册接管。把各节点的 `endpoints` 与 `registry` 改为 `:443`；未改的节点在 8443 关闭后重启会连不上。
5. 所有节点都已改完后，在 `deploy/.env` 设置 `GATEWAY_TUNNEL_BIND=127.0.0.1`、`REGISTRY_BIND=127.0.0.1`，执行 `docker compose up -d gateway registry` 关闭公网直连端口，并在安全组中关掉 8443 与 9443。也可以保留它们作为备用入口。

运维注意：

- restart Nginx 会断开所有隧道，Agent 会在几秒内重连。只改站点内容时用 reload。
- Gateway 看到的隧道对端都是 `127.0.0.1`，节点的公网 IP 只记录在 `stream.log`（连接关闭时写入），在线连接用 `ss` 查看。
- stream 层的 `proxy_timeout` 是两次读写之间的最长间隔，不能短于 api 站点的 `proxy_read_timeout`（3600 秒），否则长时间没有输出的 SSE 会被切断。

## 对话等待队列

Compose 默认启用租户入口等待和 Redis 对话队列。下列参数可在 `deploy/.env` 修改，重建 Gateway 后生效。升级时请检查已有配置，显式设置的旧值（如 `600s`）仍然优先。

| 环境变量 | 默认值 | 作用 |
| --- | --- | --- |
| `GATEWAY_TENANT_QUEUE_MAX_WAIT` | `10s` | 租户并发满时入口等待上限，0 关闭 |
| `GATEWAY_TENANT_QUEUE_MAX_WAITERS` | `8` | 每个副本每租户的入口等待上限，所有租户合计最多 128 个 |
| `GATEWAY_CHAT_QUEUE_MAX_WAIT` | `180s` | 候选全部繁忙时新对话等待上限，0 关闭 |
| `GATEWAY_CHAT_QUEUE_MAX_WAITERS` | `128` | 全集群共享的对话等待上限 |

多副本应统一升级，并使用相同的 `-chat-queue-name`。Agent 本地 `admission.queue_max_wait` 默认 `30s`，显式配置优先。已有租户的并发上限不会随新租户默认值变化。详见 [Gateway 并发与排队](../service/aiServeWeaveGateway/README.md#并发与排队)。

## 跨地域隧道网络调优

Agent 与 Gateway 分处不同地域时，隧道 RTT 常在 100–300ms，跨境链路还伴随丢包。请求体（Claude Code 一轮可达数 MB）由 Gateway 发往 Agent，Gateway 是发送方，以下调优以 Gateway 宿主机为主。

**1. 拥塞控制改为 BBR（宿主机）。** CUBIC 遇丢包即窗口减半，长距离有损链路上吞吐会塌陷。新建的网络命名空间继承宿主机的拥塞控制算法，因此只需在宿主机设置，Gateway 容器随之生效：

```bash
sudo modprobe tcp_bbr
echo tcp_bbr | sudo tee /etc/modules-load.d/bbr.conf
sudo tee /etc/sysctl.d/90-aisw-tunnel.conf <<'EOF'
net.core.default_qdisc = fq
net.ipv4.tcp_congestion_control = bbr
net.ipv4.tcp_slow_start_after_idle = 0
EOF
sudo sysctl --system
sysctl net.ipv4.tcp_congestion_control   # 应输出 bbr
```

**2. 关闭空闲后慢启动。** 隧道在请求之间空闲，Linux 默认空闲后重置拥塞窗口，每个大请求都重新慢启动。该参数不继承宿主机，[docker-compose.yaml](docker-compose.yaml) 已在 Gateway 容器上设置 `net.ipv4.tcp_slow_start_after_idle=0`；上面的宿主机配置覆盖经 docker-proxy 在宿主机终结的连接。

**3. 缓冲区。** 内核默认 `tcp_wmem`/`tcp_rmem` 上限为 4–6 MiB，足够覆盖 100 Mbps × 300ms 的 BDP。更高带宽时按 `带宽 × RTT` 调大 `net.ipv4.tcp_wmem`、`net.ipv4.tcp_rmem` 的第三个值以及 `net.core.wmem_max`、`net.core.rmem_max`。

**4. Gateway 放置。** 链路为 用户 → Gateway → Agent →（CLI 运行时的上游 API）。Gateway 应放在质量最差那一段的近端：用户或 Agent 在中国大陆而上游在海外时，带优质回程线路的香港、日本节点通常优于美国节点。

**5. 隧道自身已做的优化。** 大于 16 KiB 的请求 payload 由 Gateway 以 zstd 压缩后经隧道发送，对话的后续轮次只发送与上一轮的差异（Agent 在 `Ready` 中声明支持，旧版 Agent 收到原文）；流式响应不压缩，避免攒帧拖慢首字。调度器在同等条件下优先选择隧道 RTT 更低的节点。BULK 槽（产物上传下载）使用独立 TCP 连接，丢包重传不阻塞推理流。

### 测量基线

改动前后用同一组数字对比，不要只看 loopback 实测：

- `tunnel_control_heartbeat_rtt_seconds`（Agent 指标）与 `tunnel_server_node_rtt_seconds`（Gateway 指标）：隧道 RTT。
- `tunnel_server_stream_first_event_seconds` 与 Agent 侧 `tunnel_stream_first_event_seconds` 的差：隧道对首字的贡献。
- `tunnel_server_frame_bytes{direction="outbound"}`：压缩后实际发出的请求帧大小。
- `tunnel_reconnects_total`：链路是否频繁断开。

没有真实跨地域环境时，在一台 **非生产** Linux 机器上用 netem 给隧道端口注入延迟与丢包，再让 Agent 连接它：

```bash
IFACE=eth0   # Agent 连接进来的网卡
sudo tc qdisc add dev "$IFACE" root handle 1: prio
sudo tc qdisc add dev "$IFACE" parent 1:3 handle 30: netem delay 100ms 20ms loss 1%
sudo tc filter add dev "$IFACE" parent 1: protocol ip u32 match ip sport 8443 0xffff flowid 1:3
# 测完删除
sudo tc qdisc del dev "$IFACE" root
```

过滤器只作用于隧道端口（默认 8443）发出的包，测试时让 Agent 直连该端口，不要经 Nginx 443 入口。单向 100ms 加上回程即约 200ms RTT。切勿在承载线上流量的网卡上执行。

## 服务日志文件

Compose 自动为 Gateway、Registry、ControlPlane、Console 和 Studio 创建 `deploy/logs/<服务>/`。在 `/opt/AIServeWeave` 部署时，文件路径为 `/opt/AIServeWeave/deploy/logs/<服务>/<服务>.log`，例如 `logs/controlplane/controlplane.log`。

各服务的标准输出和标准错误会追加到对应文件，并继续出现在 `docker compose logs`。文件按 10 MiB 轮转，保留 `.log.1` 和 `.log.2` 两份归档。文件留在宿主机，容器重建后继续追加。多个副本须分别挂载独立目录。

数据库迁移等通过 `docker compose run` 覆盖命令的一次性操作直接输出到终端。若用 `docker-compose.override.yaml` 覆盖常驻服务的 `command`，首个参数须保留 `--aisw-capture-logs` 才会启用文件日志。

在部署目录下查看或检索日志：

```bash
tail -F logs/gateway/gateway.log
grep -F '<请求 ID>' logs/gateway/*.log*
```

同步 `docker-compose.yaml` 和 `service-logs.sh` 后，在部署目录运行 `docker compose up -d --no-build --pull never`，用现有镜像按配置重建容器。部署目录里的文件从启用后开始记录。旧容器现存日志可在重建前用 `docker compose logs` 导出。

### 关联 Nginx API 入口和 Gateway 日志

`api.open7x.com` 的 Nginx 示例为每笔请求生成 `edge_request_id`，并通过 `X-Edge-Request-Id` 转发给 Gateway，覆盖客户端传入的同名请求头。Gateway 在同一条 JSON 日志里记录 `edge_request_id` 和自身的 `request_id`。Nginx 收到 Gateway 的响应头时，访问日志也会记录 `gateway_request_id`。

拿到 API 返回的 `X-Request-Id` 时，按它查 Gateway 日志并取出 `edge_request_id`。客户端提前断开时，可先按路径和时间定位 Nginx 的访问日志，然后用其中的 `edge_request_id` 在部署目录下查询两边已记录的请求。

```bash
grep -F 'edge_request_id=<入口请求 ID> ' /var/log/nginx/access.log
grep -F '"edge_request_id":"<入口请求 ID>"' logs/gateway/gateway.log*
```

入口日志另含 `request_length`、收到的 `Content-Length`、`Content-Encoding`、`Transfer-Encoding`、`request_completion` 和 `upstream_status`。`request_length` 包含请求行和请求头。排查上传时，使用入口记录的 `content_length` 对照 Gateway 的 `body_bytes`，结合完成状态和上游状态判断故障阶段。

已有部署需升级 Gateway，并同步 [Nginx 示例](nginx.example.conf) 中的 `aisw_api` 日志格式、API 的 `access_log` 和 `X-Edge-Request-Id` 转发配置。运行 `nginx -t` 校验配置后重载 Nginx。

经「公网 443 入口」接入后，访问日志第一列是 `$client_ip`：直连时为 PROXY 协议头里的真实对端，经 Cloudflare 时为 `CF-Connecting-IP`。

## 对象存储

文件有两类去处：

- **部署存储**：在 `deploy/.env` 里由 `AISW_ARTIFACT_STORAGE` 开启，留空即关闭，取 `s3` 或 `webdav`。存放 job 产物，以及未配置自有存储的租户的 Studio 文件。不开启时产物只能从节点实时拉取，Studio 也无法为这些租户保存推理生图与上传的文件。
- **租户自有存储**：始终开启，无需配置，租户的 owner/admin 可以在 Console 为本租户填写自己的 S3 或 WebDAV。租户凭据用主密钥加密保存：`AISW_TENANT_STORAGE_MASTER_KEY` 留空时从控制面的 `Auth.AccessSecret` 派生，此时更换 `AccessSecret` 会让租户需要重新填写；要开放内网端点，把 `controlplane.example.yaml` 的 `TenantStorage` 块加进 `controlplane.yaml` 并设置 `AllowPrivateEndpoints`。租户的 Access Key 在 Console 里填写，不写进 `.env`。

以 Cloudflare R2 作为部署存储为例：

```bash
AISW_ARTIFACT_STORAGE=s3
AISW_ARTIFACT_STORAGE_S3_ENDPOINT=https://<账户 ID>.r2.cloudflarestorage.com
AISW_ARTIFACT_STORAGE_S3_REGION=auto
AISW_ARTIFACT_STORAGE_S3_BUCKET=<bucket>
AISW_ARTIFACT_STORAGE_S3_PREFIX=platform
AISW_ARTIFACT_STORAGE_S3_PATH_STYLE=true
AISW_ARTIFACT_STORAGE_S3_ACCESS_KEY_ID=<R2 访问密钥 ID>
AISW_ARTIFACT_STORAGE_S3_SECRET_ACCESS_KEY=<R2 机密访问密钥>
```

- 修改后执行 `docker compose up -d gateway`。
- 凭据只经环境变量传给 Gateway，不出现在进程参数里。`deploy/.env` 请设为 `chmod 600`。
- 保留期用 Gateway 的 `-artifact-retention`、`-artifact-preview-retention` 与 `-studio-artifact-retention` 调整，默认值见 `gateway -h`。
- 部署存储与租户存储可以用同一个 bucket 下的不同 prefix，但建议分开 bucket 与 token。

## 火山方舟视频生成

Studio 编排的「视频生成」节点调用火山方舟的视频生成接口。始终开启，无需配置。已保存的 Key 用主密钥加密：`AISW_ARK_MASTER_KEY` 留空时从控制面的 `Auth.AccessSecret` 派生，此时更换 `AccessSecret` 会让已保存的 Key 需要重新填写。

- 运维在运维平台的「火山方舟」页填写平台 Key 和开放给租户的模型。平台 Key 对所有没有自己 Key 的租户可用，只能使用列出的模型，按控制面的模型定价扣费。
- 租户 owner/admin 可以在 Console 设置里填写本租户自己的 Key。有自己的 Key 时优先使用，可以填写任意模型，用量照常记录但不扣费。

Key 都在界面里填写，不写进 `.env`。视频结果会转存到对象存储，因此还需要开启部署存储或租户自有存储。

## 公开站点与计费检查

- 7x 的公开 Console 入口为 `https://www.open7x.com`。从公网检查 `/`、`/signup`、`/console/docs/clients` 和 `/pricing`，再对照源站 Console 与 HTTPS 反向代理的响应。源站返回 200 无法证明公网 DNS 与 TLS 正常。
- `/billing/v1/catalog` 返回实际目录。四张列表为空时，检查定价、商品发布和支付配置。准备接收真实付款后，在所用渠道验收通知、到账、逐笔用量和退款。Dodo 的通知 URL 为 `https://www.open7x.com/billing/v1/dodo/webhook`，易支付为 `https://www.open7x.com/billing/v1/ezfp/notify`。使用 [Nginx 配置示例](nginx.example.conf) 对应的精确路径。
- Compose 已启用 Redis AOF。当 Gateway 配置了控制面和 Redis 时，待上报用量跨 Gateway 重启保留。监控部署将 [用量账本告警](usage-ledger-alerts.yml) 加入 Prometheus 的 `rule_files`，抓取各 Gateway 的内部 `/metrics` 并连接告警通知。先检查 Redis 和控制面故障，隔离记录由运维核对后处理。
