# AIServeWeave Console

运维用量页展示缓存命中率、前缀诊断、预估净节省、普通输入采购成本和毛利。点击分组命中率可展开诊断。见[配置和升级说明](../../docs/claude-agent-usage.md)。

## 更新与卸载 Agent

租户所有者和管理员在「我的节点」(`/console/nodes`)、运维人员在「Agent 接入」(`/operator/agent-enrollment`) 可点击页首的「更新与卸载 Agent」。选择 Ubuntu 或 macOS，核对平台地址后复制命令，在节点主机执行。地址默认取当前 HTTPS 站点。若安装脚本由其他域名提供，请填写对应的 HTTPS 站点根地址。

更新使用 `install.sh --upgrade`，卸载使用 `uninstall.sh`。复制命令不签发凭据，也不会操作节点。卸载保留本地配置、身份和平台节点记录。自定义安装目录的参数见 [Agent 部署指南](../../deploy/agent/README.md#在线卸载)。

## Claude CLI 重试图表

运维「指标」页 `/operator/metrics` 显示每个采样窗口内的 Claude CLI 重试次数与计划重试等待秒数。图表取连续累计值之差，首次需要两个采样点。未采集时隐藏对应图表。CLI 静默重试、未送达的回合计时和 Gateway 换节点不计入。启用方法见[控制面](../aiServeWeaveControlPlane/README.md#claude-cli-重试历史)。

## Claude Code 账号停用

节点和机群的 CLI 额度区域收到 `restricted` 时显示账号受限提示与官方复核链接。请由账号持有人登录 Claude 复核。服务商解除限制后按 [Agent 恢复步骤](../aiServeWeaveAgent/README.md#claude-账号保护与恢复) 操作。

## Gemini Nano Banana 3

平台运维可在 /operator/node-providers 配置 APIMart 密钥，模型和地址固定，租户表单不显示此选项。 [配置与验收说明](../../docs/studio-nano-banana-3.md)。

AIServeWeave 的 Web 管理控制台，提供租户管理、只读机群与模型目录、工作流目录和 Job 页面。整体架构见 [架构设计](../../docs/architecture.md)。

**当前已完成 M1–M3、M4 的 C21–C24、M5 的 C25/C26，以及 P05 用户与会话生命周期。** 包括 Redis 可吊销登录、用户与平台运维管理、账户安全、API Key、审计、配额、工作流、Job 与产物。指标、检索和告警仍待开发；Console 尚无 Job SSE 订阅。详细边界与验收记录见 [STATUS.md](STATUS.md)。

## 技术栈

| 用途 | 选择 |
| --- | --- |
| 框架 | Next.js 16 App Router + React 19 |
| 样式与组件 | Tailwind CSS 4 + shadcn/ui，组件源码在 `components/ui/` |
| 表格 | TanStack Table + TanStack Virtual |
| 图表 | ECharts + `echarts-for-react` |
| 包管理 | pnpm，版本以 `package.json` 的 `packageManager` 为准（当前为 12.31.0） |
| 类型检查 | TypeScript 6 / 7 并存，分别服务 ESLint/构建与日常类型检查 |
| 测试 | 单元测试用 Node 26 内置 `node:test`；Q03 浏览器验收另用 Playwright 开发依赖 |

TanStack Table 用于三张列表，TanStack Virtual 用于审计长列表；ECharts 已安装但尚无指标接口可画。版本与脚本以 [package.json](package.json) 为准。

## 本地开发

按功能查看[本地环境变量](.env.example)。使用 Docker Compose 时请看[部署配置索引](../../docs/configuration.md#docker-compose-部署)。

准备兼容当前 Next.js 与 pnpm 版本的 Node.js 环境，并使用项目指定的 pnpm 版本。在仓库根目录执行：

```bash
cd service/aiServeWeaveConsole
pnpm install
pnpm dev
```

打开 [http://localhost:3000](http://localhost:3000)，会跳转到登录页。**登录需要一个可用的控制面**：按 [.env.example](.env.example) 复制出 `.env.local` 并设置 `AISW_CONSOLE_CONTROL_PLANE_URL`，再按下文准备后端。不设置时默认连 `http://127.0.0.1:8090`。

开发环境未设置 `AISW_CONSOLE_SESSION_SECRET` 时会生成进程级临时密钥并打印告警，重启开发服务器后已登录会话失效；生产必须显式配置。启动 Console 本身不需要数据库或 GPU。

当前布局通过 `next/font/google` 加载 Geist 字体；首次开发编译或构建需要能够获取字体资源。遇到字体下载失败时，应检查构建环境的网络条件。

## 与 AIServeWeave 的对接

### 调用边界

Console 的业务后端是 ControlPlane Admin API，调用链如下：

```text
浏览器 → /api/session 或 /api/admin/*（Console 的 Next.js 服务端） → ControlPlane Admin API
```

Next.js 服务端负责会话 Cookie 与受限的接口转发，控制面负责身份验证、租户隔离和业务授权。运维操作另走 `/api/operator/*` 与独立平台会话。Job 取消与产物访问是唯一的数据面例外：浏览器调用 `/api/gateway/*`，Console 服务端使用会话 Cookie 中加密保存的租户 Gateway Key 转发；Key 不返回浏览器 JavaScript，权限未收窄，详见 [AGENTS.md](AGENTS.md#与后端的边界)。Console 不直连 Registry、Agent、推理后端或数据库。

这一层的三条性质是刻意的，不是实现细节：

- **浏览器不持有控制面令牌。** 令牌只在 `/api/session` 取得，用 AES-256-GCM 密封进 HttpOnly Cookie（生产为 Secure、SameSite=Lax，有效期跟随控制面签发的令牌），由服务端在转发时附加。前端代码里没有控制面地址。
- **`/api/admin/*` 不是通用代理。** 可转发的方法、路径与查询参数由一张白名单决定（`lib/console/upstream-routes.ts`），表外的请求返回 `404`；`POST /admin/v1/auth/login`、租户引导与 Gateway 的 `/internal/v1/apikeys/verify` 都不在表内。
- **写操作校验来源。** CSRF 防护是 SameSite=Lax Cookie 加 `Origin`/`Sec-Fetch-Site` 同源检查；反向代理必须原样透传 `Host`，否则所有写操作会被判为跨源。

控制面本地默认地址是 `http://127.0.0.1:8090`，Admin API 前缀为 `/admin/v1`。服务端配置项见 [.env.example](.env.example)，全部不带 `NEXT_PUBLIC_` 前缀。

### 已有后端能力

| 功能 | 接口 | Console 页面 | 当前边界 |
| --- | --- | --- | --- |
| 登录与账户安全 | `POST /admin/v1/auth/login`、`DELETE /admin/v1/auth/session`、`POST /admin/v1/auth/{password,sessions/revoke}` | `/login`、`/console/account` | 退出会先撤销服务端会话；改密与撤销全部会话后重新登录。`AISW_CONSOLE_CAPTCHA_ENABLED=true` 时需先通过人机验证，见[人机验证](#人机验证) |
| 租户自助注册 | `POST /admin/v1/auth/signup`，随后 `POST /admin/v1/auth/login` | `/signup` | 控制面注册接口始终开放，需开启 Console `AISW_CONSOLE_SIGNUP_ENABLED`；未开启时页面与 `/api/signup` 均为 404。经 Console 自己的 `/api/signup` 路由，不在转发白名单内；成功后自动以新 owner 登录；人机验证开启时同样需先通过。运维在 `/operator/email` 启用邮件发送后，须先经 `/api/signup/code`（`POST /admin/v1/auth/signup/code`）收取邮箱验证码，此时人机验证在发码时进行；是否需要由 Console 每次向控制面 `GET /admin/v1/auth/signup/options` 查询，无需环境变量 |
| 用户 | `GET/POST /admin/v1/users`、`PUT/POST /admin/v1/users/:id/*` | `/console/users` | owner 可重置密码、改角色、禁用/启用和撤销会话；禁用永久吊销该用户创建的 Key |
| 平台运维账户 | `/operator/v1/operators*`、`/operator/v1/auth/*` | `/operator/operators`、`/operator/account` | 平台会话独立；不能禁用自己或最后一名有效运维 |
| 平台邮件发送 | `GET/PUT/DELETE /operator/v1/email`、`POST /operator/v1/email/test` | `/operator/email` | Brevo 或 SMTP；启用后注册须先收邮箱验证码。密钥（Brevo Key / SMTP 密码）只写不读、每次尝试后清空；留空只在服务商（SMTP 还有主机与登录名）不变时保留，规则镜像在 `lib/console/email-settings.ts`。保存被拒时只转交 `code` 与出错字段；测试发送服务端超时 30 秒；写操作不重试 |
| API Key | `GET/POST /admin/v1/apikeys`、`DELETE /admin/v1/apikeys/:id` | `/console/keys` | 列表支持 `status`、`q` 筛选；owner/admin 可创建、吊销；member 只能吊销自己创建的 Key。吊销不幂等：重复吊销返回 `404` |
| 配额 | `GET /admin/v1/tenants/current`、`PUT /admin/v1/tenants/limits` | `/console/quota` | 任何登录角色可读租户资料与配额；仅 owner/admin 可整组写入。零表示不限制 |
| Claude 提示词缓存 | `GET /admin/v1/tenants/current`、`PUT /admin/v1/tenants/claude-prompt-cache` | `/console/quota` | 所有登录角色可查看。owner/admin 可单独保存 5 分钟（默认）或 1 小时，适用于不带 `safeguards` 的原生 Claude Messages。1 小时缓存写入按普通输入单价的 2 倍计费 |
| 模型授权 | `GET /operator/v1/tenants`、`GET/PUT /operator/v1/model-access/:scope` | `/operator/model-access` | **平台运维接口**：编辑全平台与按商户的模型别名白名单。平台列表是上限、商户列表只能收窄，空列表不限制；写请求体上限与路由发布相同（1 MiB + 64 KiB），不自动重试 |
| Agent 共享设置 | `GET /operator/v1/nodes`、`GET /operator/v1/tenants`、`GET /operator/v1/node-access`、`PUT /operator/v1/node-access/:node_id` | `/operator/node-access` | **平台运维接口**：查看当前访问方式，按节点配置不共享、共享、共享（排除指定商户）或指定租户；机群页「合租设置」按用户名、邮箱或租户 ID 选择多个租户，授权其全部有效 API Key。每个节点的「访问设置」以 `?node=` 预选节点。写入显式发送模式及完整商户列表，失败时可保留草稿，不自动重试。商户自有节点（`tnode.` 开头）只读显示。操作见 [Agent 共享设置](../../docs/agent-sharing.md) |
| 我的节点 | `GET/POST /admin/v1/nodes`、`DELETE /admin/v1/nodes/:node_id` | `/console/nodes` | 商户自带机器，只供本商户使用。控制面 `TenantNodes` 默认开启，配齐对外地址与 Registry 后生效，每商户最多同时 10 台；未生效时 `404`，页面显示「未开启」。任何角色可看列表与在线状态（全部/在线/离线页签；有副本报告时显示硬件、实时负载、运行时与模型、CLI 订阅额度）；owner/admin 可生成接入包（ZIP 只返回一次，不自动重试）和删除节点（Registry 停用并断开连接）。跑在自有节点上的请求不扣美元 |
| 用量 | `GET /admin/v1/usage/summary`、`GET /admin/v1/usage/records` | `/console/usage` | 按模型 / 用户 / Key 汇总 token、缓存读写与消耗美元（计费开启时），以及逐笔明细（各计量项的数量、单价与费用）。明细的时间参数是 `since` / `until`，与汇总一致 |
| 预充值计费 | `GET /admin/v1/billing`、`POST /admin/v1/billing/{checkout,portal}`、`GET /admin/v1/billing/{ledger,orders,prices}` | `/console/billing` | 仅在控制面 `Billing.Enabled` 时存在，否则全部 `404`，页面显示「计费未开启」。任何角色可看余额、账目与订单；仅 owner/admin 可购买与打开客户门户。结账与门户链接由控制面向 Dodo Payments 申请，Console 只校验其为 https 后跳转 |
| 计费管理 | `/operator/v1/billing/{packages,pricing,plans,catalog,effective-prices,tenants,orders,ledger,settings}` | `/operator/billing` | **平台运维接口**：充值包新建/编辑（无删除，下架即 `active:false`）、模型定价（参照模型、覆盖价、模型倍率、默认价）、价目表审核、价格方案、租户计费模式、方案与余额调整（可选购买或赠送美元，默认赠送）、跨租户订单与账目、「设置」中的注册赠送美元。规则见[按 token 计价](../../docs/billing-token-pricing.md) |
| 审计 | `GET /admin/v1/audit` | `/console/audit` | 支持 `action`、`actor_id`、`since`、`until` 筛选与游标分页 |
| 机群清单 | `GET /operator/v1/nodes`、`GET /operator/v1/models` | `/operator/fleet`、`/operator/models` | **不是租户接口**：节点由平台运维管理，调用权限按节点访问策略判定，由平台会话守卫；清单依赖控制面 Fleet 配置，节点写操作依赖 Registry 配置 |
| 工作流菜单 | `GET /admin/v1/workflows` | `/console/workflows` | 租户接口，返回模板与输入声明；**不含工作流的图**。控制面在返回前清空副本 id 与内部 endpoint |
| 当前运行 | `GET /admin/v1/jobs` | `/console/jobs` | 租户接口，**实时视图不是历史**：网关的 Job 表在内存、有上限、每副本各自持有。不含运行位置，产物只给 id |
| Job 历史 | `GET /admin/v1/jobs/history`、`GET /admin/v1/jobs/history/:id` | `/console/jobs/history` | MySQL 持久化快照；不依赖 Fleet；数据面下载仍受 Gateway 内存映射与原节点可达性限制 |
| 取消与产物 | `POST /v1/jobs/{id}/cancel`、`GET /v1/jobs/{id}/artifacts`、`GET /v1/artifacts/{id}` | 实时 Job 与历史详情 | Console 服务端使用租户 Key 直连 Gateway，需在 `/console/settings` 配置 |
| 发布状态 | `GET /operator/v1/workflows` | `/operator/workflows` | 同一份目录，保留「哪些副本注册了它、是否一致」 |

三个列表端点返回 `{ "items": [...], "next_cursor": "..." }` 信封而不是裸数组：`next_cursor` 缺席表示末页，**接口不提供总数**。分页是基于 `(created_at, id)` 倒序的 keyset 游标，`limit` 默认 50、上限 200。契约细节见 [控制面 STATUS](../aiServeWeaveControlPlane/STATUS.md#列表分页)。

API 的字段与状态码以控制面的 [请求响应结构](../aiServeWeaveControlPlane/internal/types/types.go)、[路由](../aiServeWeaveControlPlane/internal/handler/routes.go) 和业务逻辑为准。用户、Key 与审计列表均返回上述分页信封，吊销成功返回 `204`，错误体为 `{ "error": "..." }`。

节点和模型只读目录、工作流与 Job 页面、模板发布（含只读节点图预览与基于官方 ComfyUI 前端的可视化编辑）与指标/告警页面均已接入管理 API。Gateway 已有推理和 Job API，并不代表这些功能已经具备 Console 管理入口；具体依赖见 [STATUS.md](STATUS.md)。

### 控制台与管理后台布局

登录后的租户控制台（`/console`）和平台运维后台（`/operator`）共用全宽布局。顶部导航固定为 56px 高，与正文左右各留 16px。正文占用剩余高度并独立滚动。宽屏显示单行导航，空间不足时收起为下拉菜单，窄屏的语言选择器只显示图标。

两端的审计、请求检索和运维告警列表随窗口高度伸缩。筛选项可以换行，宽表格在自身区域横向滚动，纵向滚动时表头保持可见。窗口较矮时可滚动正文到达分页按钮。

租户导航中的「用户」紧跟在「我的节点」之后。账户名称、租户和角色位于右侧头像菜单内，账户安全、设置、平台运维和退出也可从这里进入。API 文档的正文与请求、响应示例共用正文滚动区域，代码只在横向溢出时内部滚动，避免滚轮在示例与页面之间切换。

### 准备后端联调环境

1. 按 [ControlPlane STATUS](../aiServeWeaveControlPlane/STATUS.md) 启动数据库、启用 AOF 持久化的 Redis 与控制面，或按 [部署说明](../../deploy/README.md) 启动完整后端编排。
2. 由运维按部署说明创建第一个租户及 owner。租户引导使用 BootstrapToken，常规 Console 会话不持有它。若 Console 设置了 `AISW_CONSOLE_SIGNUP_ENABLED=true`，也可以直接在 `/signup` 自助注册。
3. 以该 owner 登录 Console，走完「创建用户 → 创建 Key → 关闭一次性明文 → 吊销 → 查询审计 → 退出」。

一次可复制的本地联调必须包含 Redis；P05 后控制面不会退回只验 JWT：

```bash
docker run -d --name aisw-pg -p 5432:5432 \
  -e POSTGRES_USER=aisw -e POSTGRES_PASSWORD=aisw -e POSTGRES_DB=aiserveweave postgres:17-alpine
docker run -d --name aisw-redis -p 6379:6379 redis:8-alpine \
  redis-server --appendonly yes --appendfsync always

# 仓库根目录：使用 etc/controlplane.yaml 中的 Redis 地址启动
AISW_ACCESS_SECRET=$(openssl rand -base64 32) \
AISW_INTERNAL_TOKEN=$(openssl rand -base64 32) \
AISW_BOOTSTRAP_TOKEN=$(openssl rand -base64 32) \
  go run ./service/aiServeWeaveControlPlane -f <改过的配置>

curl -XPOST http://127.0.0.1:8090/admin/v1/tenants \
  -H "Authorization: Bearer $AISW_BOOTSTRAP_TOKEN" \
  -d '{"name":"Acme","owner_email":"owner@acme.test","owner_password":"correct-horse-battery"}'

# Console 目录
AISW_CONSOLE_CONTROL_PLANE_URL=http://127.0.0.1:8090 \
AISW_CONSOLE_SESSION_SECRET=$(openssl rand -base64 32) \
AISW_CONSOLE_COOKIE_SECURE=false pnpm dev
```

`AISW_CONSOLE_COOKIE_SECURE=false` 只用于本地明文 HTTP；生产不要设置它。

`AISW_ACCESS_SECRET`、`AISW_INTERNAL_TOKEN`、`AISW_BOOTSTRAP_TOKEN` 属于控制面部署配置，不是浏览器配置，不能通过 `NEXT_PUBLIC_*` 暴露。Gateway 校验用的 `/internal/v1/apikeys/verify` 不属于 Console 可调用接口。

## 目录

```text
app/login/           登录页与登录表单
app/console/         受保护的管理布局、外壳与概览页
app/console/users/   用户列表、创建与生命周期管理
app/console/account/ 租户账户改密与会话撤销
app/console/profile/ 个人中心：登录邮箱、姓名、角色、租户/用户 ID 与会话到期（账户下拉菜单进入）
app/console/keys/    API Key 列表、创建（一次性明文）与吊销
app/console/audit/   请求检索与管理审计（请求检索在左，`?tab=requests`；默认选中审计；TanStack Table + Virtual 虚拟滚动）
app/console/quota/   租户资料与配额读写
app/console/billing/ 预充值余额、充值包购买、账目与订单（租户）
app/operator/login/ 平台运维登录（独立 Cookie）
app/operator/(protected)/ 平台会话布局、机群/发布/运维账户/账户安全页面
app/console/fleet/   旧节点入口，跳转到 /operator/fleet
app/console/models/  租户 AI 服务与模型：连接到 Gateway 的 Agent 上报目录
app/console/workflows/ 工作流菜单（租户）
app/console/jobs/    当前运行（租户，实时视图）
app/console/jobs/history/ 持久化历史与详情、图片/视频产物预览
app/console/settings/ 租户 Gateway Key 设置与对象存储（S3 / WebDAV，`/admin/v1/storage`）
app/api/gateway-key/ Gateway Key 的会话内加密保存与清除
app/api/gateway/     Job 取消、产物列举与流式下载
app/api/session/     登录与退出：唯一取得控制面令牌的地方
app/api/admin/       受白名单限制的 Admin API 转发入口（租户会话）
app/api/operator/    受白名单限制的运维读写入口（平台会话）
app/api/operator-session/ 平台登录与独立退出
proxy.ts             未登录访问控制台页面时的乐观跳转（非授权检查）
lib/console/         浏览器与服务端共用的纯逻辑：契约校验、会话密封格式、
                     转发白名单、来源校验、请求客户端、错误分类、角色矩阵、
                     展示与校验规则、游标分页逻辑（含 *.test.ts）
lib/server/          仅服务端：配置、会话 Cookie 读写、控制面调用、响应封装
components/console/  共享交互：加载/空/失败状态、确认框、提交按钮、表格外壳、
                     翻页控件，以及读取、分页、URL 筛选同步三个 hook
                     billing-tables.tsx 是租户与运维共用的账目/订单表
components/ui/       已引入的 shadcn/ui 组件源码
lib/utils.ts         共享 cn 工具导出
public/              静态资源
next.config.ts       Next.js 配置
.env.example         服务端环境变量示例（不含密钥）
package.json         依赖与开发脚本
AGENTS.md            前端开发约定、请求链路约束与 TypeScript 双版本说明
STATUS.md            当前状态、分阶段任务与验收标准
```

## 检查与构建

在 Console 目录执行以下全部命令：

```bash
pnpm lint
pnpm typecheck
pnpm test
pnpm build
```

容器镜像不在 Docker 里编译：仓库根目录的 `scripts/build-web.sh` 在宿主机执行 `pnpm build`，[Dockerfile](Dockerfile) 只拷贝 `.next/standalone`、`.next/static` 与 `public`（`make images` / `make publish` 会自动先执行它）。为让同一份产物适用于所有镜像平台，[next.config.ts](next.config.ts) 关闭了图片优化并把 sharp 排除在 standalone 之外；使用 `next/image` 前须先解决这一点。

`pnpm typecheck` 使用 TS 7；ESLint 与 Next.js 构建内部使用 TS 6。因此类型检查通过不等于构建通过，不能删掉其中一道门禁。双版本的原因和维护方式见 [AGENTS.md](AGENTS.md)。

`pnpm test` 走 Node 26 内置的 `node:test`，不引入单元测试框架依赖，覆盖契约解析、会话密封、转发白名单、来源校验与请求层的重试与错误分类；不依赖真实控制面、网络或时钟。组件与页面另走下方 P10/Q03 浏览器验收。`pnpm typecheck` 依赖 `.next/types`，新增路由后先跑一次 `pnpm build`。

构建成功后，可在同一目录启动生产模式服务：

```bash
pnpm start
```

这只启动 Console。使用 Docker 时，[deploy](../../deploy/README.md) 已包含 `console` 服务，
会通过容器网络连接控制面；从仓库根目录也可单独构建镜像：

```bash
docker build -t aisw-console ./service/aiServeWeaveConsole
```

镜像使用 Node.js 26、项目指定的 pnpm 与冻结锁文件构建，启用 `output: "standalone"`，
以非 root 用户执行 `node server.js`。静态资源随镜像发布，`.env*`、本地依赖和构建产物
由 `.dockerignore` 排除；会话密钥和上游地址在运行时注入。

生产部署需要：

- 设置 `AISW_CONSOLE_SESSION_SECRET`（至少 32 字符，未设置时首次需要配置的请求会失败；Compose 会在启动前检查是否为空）与 `AISW_CONSOLE_CONTROL_PLANE_URL`。
- 在 HTTPS 之后运行并启用 Secure Cookie；Compose 为本地回环 HTTP 默认设置 `AISW_CONSOLE_COOKIE_SECURE=false`，对外 HTTPS 部署需改为 `true`。
- 反向代理原样透传 `Host`，否则写操作的同源检查会全部拒绝。

初始密码不限制长度或字符，可以留空；创建用户和登录时都按原值提交。此规则只适用于用户密码，部署会话密钥仍按独立配置要求设置。

## 开发约定

- 修改前阅读 [Console AGENTS.md](AGENTS.md) 和 [仓库 AGENTS.md](../../AGENTS.md)；编写 Next.js 代码前查阅本地 `node_modules/next/dist/docs/` 中对应版本的说明。
- API Key 列表使用后端返回的 `display`，不自行拼接。明文仅在创建成功当次展示，关闭后丢弃；密码、令牌、鉴权头、完整 Prompt 与工作流 JSON 不进入日志或错误提示。
- 页面按钮权限用于交互提示，实际授权始终由后端执行；不根据资源 `404` 推断其他租户的数据是否存在。
- 大列表使用虚拟滚动并限制加载量；事件逐条消费、离开页面取消订阅，产物采用流式传输，避免无界缓冲。
- 新增一个 Admin API 调用，必须同时往 `lib/console/upstream-routes.ts` 的白名单加一行并补测试；不加则请求返回 `404`。控制面改动响应字段时同步改 `lib/console/contract.ts` 的校验。
- 读请求可重试，写请求绝不自动重试：重发一次创建 Key 会铸出第二个凭据。结果未知时改为重新读取列表。
- 列表的筛选与翻页都在控制面执行。新增筛选参数要同时加进 `lib/console/upstream-routes.ts` 的白名单，否则会被静默丢弃。
- 游标只存在于组件状态，不写进 URL：它指向一份特定筛选下的列表，跨筛选变更就失效了。URL 里只放筛选条件，且不放能标识个人身份的输入。
- 接口不返回总数，界面只显示页码，不显示总页数，也不用已加载条数去推算。
- 读取失败不得画成「零条记录」，两者用 `components/console/states.tsx` 中不同的状态组件表达。
- 业务实现、接口变化和验收结果同步更新本 README 与 [STATUS.md](STATUS.md)，区分已完成能力和规划任务。

## 界面验收（P10 / Q03）

`pnpm test:e2e` 独立运行浏览器验收。先执行生产构建，再运行 `pnpm exec playwright install chromium` 准备浏览器；已有 Chrome 时使用 `AISW_BROWSER_CHANNEL=chrome pnpm test:e2e`。测试启动独立回环端口 3100，以合成会话和有上限的数据覆盖窄屏、长文本、键盘、焦点、错误恢复与万条记录分页；不依赖真实 ControlPlane。`pnpm test` 的纯逻辑边界不变。

Playwright 结果、失败截图与 trace 位于 `test-results/`，指定窄屏页面还保存成功截图。覆盖范围、内存测量方法与归档要求见 [P10 验收手册](../../deploy/p10-acceptance.md)，本轮结果见 [验收记录](../../docs/acceptance/p10-2026-09-12/README.md)。

## 平台运维（P01 / C22）

机群页面 `/operator/fleet` 的导航与内容区随视口展开，两侧保留页面边距。

访问 `/operator/login`，使用部署管理员通过控制面的 `POST /admin/v1/platform/operators` 引导创建的平台账户；租户 owner/admin 不自动获得平台权限。旧 `AISW_CONSOLE_OPERATOR_TOKEN` / `AISW_CONSOLE_OPERATOR_EMAILS` 已移除，不再读取。

平台 Cookie `aisw_operator_session` 与租户 `aisw_console_session` 可同时存在，均为 HttpOnly、SameSite=Lax，并使用不同加密用途。退出运维先撤销上游 Redis 会话，只清理平台 Cookie，不退出租户会话。

`/operator/fleet` 按节点合并展示 Registry 账本（含待审批、离线节点）、Gateway 合并观测与共享策略：每台节点一张卡片，期望与观测各占自己的字段，任一来源读取失败时单独提示而不当作空。页面顶部的状态卡片（全部/待审批/在线/离线/维护中/已禁用）兼作筛选，搜索覆盖节点 ID、版本、标签与运行时。支持审批、禁用/启用、进入/退出维护、合租设置、开启/停止共享与删除，禁用与删除收在卡片的「节点操作」菜单；写操作确认后执行一次，成功会刷新三份状态，失败不自动重试。`/operator/operators` 管理平台运维账户，`/operator/account` 管理自己的密码与会话。退出运维先撤销服务端 JWT，只清理平台 Cookie，不影响租户会话。

机群默认打开「全部」。设为共享的平台节点显示在「在线AI」，商户自有节点和指定租户的平台节点显示在「独享AI」，未共享且未指定租户的平台节点仅显示在「全部」。状态计数和搜索范围随当前标签切换。

`/operator/audit` 经 `GET /operator/v1/audit` 查询平台范围，支持动作、操作者、时间与游标分页，不依赖 Fleet/Registry 配置。审计沿用控制面现有的尽力写入语义，不是完整事务账本。

`/operator/requests` 的列表铺满正文可用宽度和剩余高度。窄屏下筛选项会换行，表格可横向滚动。「请求模型」列显示调用方指定的模型名或路由别名。输入完整模型名或别名并点击「搜索」或按 Enter，可与现有筛选条件一起查询匹配记录。没有记录模型的旧请求，以及列举模型等无指定模型的请求，显示「—」。较长的模型名可悬停查看已记录的完整值。

`/operator/usage` 经 `GET /operator/v1/usage/summary` 每个时间窗口读取一次跨租户汇总（不带 `tenant_id`），在页面内按租户与按模型折叠：顶部为总 token、输入（含缓存读写）、输出、请求数与开启计费时的消耗美元，下方「按用户 / 按模型」两张表带占比条与合计行。时间窗口提供全部、近 7 天、近 30 天与自定义；点击租户名称或用租户选择器收窄到单个租户，切换时间窗口时保留所选租户。「按用户」列表的「用户」列依次分行显示租户名称、租户 ID、所有者用户名、邮箱和模型数量。页面通过 `GET /operator/v1/tenants` 按租户 ID 分批查询（`ids` 每批最多 64 个，`contact=1`）。缺少用户名或邮箱时省略对应行，查不到租户时仍显示 ID 和模型数量。

## 模型与路由管理（C24 / P02）

`/operator/models` 直接展示当前 Gateway 上报的本地 AI 模型与后端连接，使用 `GET /operator/v1/nodes?gateway=default`，对应控制面 `Fleet.Gateways` 中第一个 Gateway（默认 Compose 中只有一个 Gateway）。“Gateway 本机 AI 服务”区域显示各副本 `local_runtimes` 中的 Ollama/vLLM 服务，即使未连接 Agent 也可见；本机服务支持搜索，与 Agent 清单单独展示。本机发现仅提供清单，通过 Gateway API 推理仍需接入 Agent；容器回环地址指容器自身，Compose 显式配置宿主机发现端点，可通过 `GATEWAY_LOCAL_OLLAMA_URL` / `GATEWAY_LOCAL_VLLM_URL` 覆盖。页面显示 Gateway 标识与地址、节点在线状态、Agent 版本和心跳，以及后端类型、服务地址、健康状态、版本、检查延迟、发现时间、模型 ID 和上报能力。支持搜索、在线节点筛选、手动刷新和每 15 秒自动刷新，后台标签页暂停刷新。仅查询此 Gateway 的观测，不混入其他副本的节点、模型或健康状态；该 Gateway 不可读时显示错误并移除旧数据，不将失败显示为零连接。平台页沿用现有“模型”导航与平台会话；租户另有独立的裁剪目录入口。后端健康与模型存在不代表已配置路由或可调度；调用名称与范围仍以模型路由为准。

`/operator/routes` 提供平台路由编辑。运行时模型可从节点上报的模型下拉选择，预配时可手填。编辑别名、目标模型、节点选择器、优先级和权重，或导入原有 JSON 数组文件（每个及合并后不超过 1 MiB）；导入按流计数，失败保留原草稿。草稿只保存在当前页面，离开会丢失。服务端验证通过后才能确认发布；发布带当前版本条件，冲突不会覆盖他人版本或丢弃本地草稿。

历史版本按页读取，可并排比较选中历史与草稿/当前发布；回滚复制历史内容为新版本，本地草稿保留。重新读取当前版本也保留草稿，只有明确选择“用当前版本替换草稿”并确认才丢弃修改。异步读取有世代检查，慢初始响应或发布前的旧状态响应不会覆盖新草稿/观测。

下方状态展示期望版本和每个配置 Gateway 的实际版本、摘要、时间与读取结果。文件模式、缺失副本和任何失败都不算全部完成；成功发布本身也不代表已在所有副本生效。此处的模型是逻辑别名，不是后端部署生命周期管理，也不新增租户节点池权限。

所有路由调用仍走平台会话与显式白名单。仅路由验证/发布请求放宽至 1 MiB + 64 KiB，其他管理请求维持 64 KiB；这些路由响应也有独立大小限制。发布/回滚不自动重试，故障结果不明时先刷新核对。

租户导航的“AI 服务与模型”（`/console/models`）使用租户会话调用 `GET /admin/v1/models`，无需平台运维登录。所有已登录租户角色均可查看连接到默认 Gateway 的 Agent 所上报的服务类型、健康状态、版本、模型 ID 与能力，并区分 Agent 在线与离线；离线数据明确标示为最近一次上报，不混入 Gateway 本机发现结果；控制面按字段允许列表返回，明确返回 `agent_id` 与 `service_id` 以区分不同 Agent 的服务，不携带 Gateway 标识、内部地址、凭据或自由诊断文本。页面支持搜索、手动刷新与每 15 秒自动刷新；失败时显示错误，不将失败当作空目录。这份目录是共享服务发现信息，并非某租户的可调用模型授权清单，推理仍取决于 Agent 与路由配置。平台模型页保留原有详细运维视图。

租户模型目录以 TanStack Table 列表展示，每个 Agent 只占一条主记录：Agent 列显示标识与连接状态，AI 服务列内使用子表列出该 Agent 的服务 ID、类型、健康、版本与模型数量；列表不展示模型 ID，需点“查看模型”在弹窗中查看。同一 Agent 的多个服务不会重复主记录。Agent 主表、服务子表和模型详情分别在当前已采集快照内每页显示 25 条，限制 DOM 行数。搜索覆盖当前快照的全部 Agent/服务/模型，不限于当前页，支持只看在线 Agent。完整模型 ID 与能力通过“查看模型”弹窗按需展示，详情打开时暂停自动刷新。计数与页数仅描述这次已采集快照，不是跨时间的机群总量。

「查看模型」弹窗打开时读取本租户的模型价格（`GET /admin/v1/billing/prices`）。模型 ID 与有权使用的 API 模型别名完全一致时，显示当前价格方案下的基础档输入、输出、缓存读取、5 分钟缓存写入和 1 小时缓存写入售价，单位为点 / 百万 token。服务内有报价时使用统一的模型单价表，未匹配的模型仍显示能力，价格列显示「—」。搜索和系列筛选都在分页前执行。没有报价或未开启计费时保留模型与能力列表。

## 人机验证

租户登录页 `/login` 与注册页 `/signup` 可启用 [ALTCHA](https://altcha.org)（MIT，npm `altcha`，版本锁定）人机验证：浏览器组件求解 Console 签发的工作量证明挑战，不调用任何第三方服务。默认关闭，设置 `AISW_CONSOLE_CAPTCHA_ENABLED=true` 开启（Compose 读取 `deploy/.env` 中的同名变量）。

- `GET /api/captcha` 签发挑战（PBKDF2/SHA-256，5 分钟有效，`no-store`）；开关关闭时返回 404。签名密钥由 `AISW_CONSOLE_SESSION_SECRET` 按独立用途派生，无需另配。
- `/api/session` 与 `/api/signup` 在请求控制面**之前**校验请求体中的 `captcha`。缺少或不通过时返回 `428 captcha_failed`，页面显示固定文案。注册的校验发生在控制面每小时注册上限（`signupgate.MaxPerHour`）计数之前，失败的尝试不占用配额。注册成功后的自动登录在服务端完成，不再校验。
- 一个解只能用一次：校验通过的挑战签名记在进程内直到过期，重放返回 428。记录是**单实例**的，多副本部署时同一个解最多在每个副本各用一次。
- 表单在验证通过前禁用提交，每次提交后（无论成败）重置组件。组件在挂载后动态加载，隐藏 ALTCHA 署名页脚与图标，以与输入框同高（40px）的单行呈现，颜色、边框、圆角与焦点环跟随 Console 主题与 Input 组件，语言随界面切换（八种语言）。表单任一字段获得焦点即开始后台求解，通常用户填完密码时已自动勾选。
- 平台运维登录 `/operator/login`、Studio 登录与控制面 API 不受影响。
- 实现：`lib/server/captcha.ts`（签发、校验、防重放）、`app/api/captcha/route.ts`、`components/console/captcha-field.tsx`。

## 公开首页与法律条款

支付机构（例如 Antom 的 MOR 审核）要求网站公开展示产品、价格、服务条款、隐私政策与退款政策，因此以下页面不需要登录，也不经 `proxy.ts`：

| 路径 | 内容 |
| --- | --- |
| `/` | 未登录时显示产品介绍首页（API、预付美元、独享包月）、「数据安全」区块、公开模型单价表、价格入口与条款链接；已登录成员照旧跳转到概览页 |
| `/pricing` | 公开价格目录（读取控制面 `GET /billing/v1/catalog`），各分区附说明，并注明购买须遵守服务条款与退款政策 |
| `GET /api/pricing` | 公开 JSON：Folkbench 价格格式（schema 1.1），每个价格方案一个分组（读取控制面 `GET /billing/v1/plan-prices`），供比价站点同步；无需会话 |
| `/terms`、`/privacy`、`/refund` | 服务条款、隐私政策、退款政策 |
| `/trust` | 数据安全说明：请求经过的环节、哪些内容不保存、记录哪些信息、默认保留期、安全措施与服务提供方；章节锚点如 `#data-handling`、`#retention`。具有约束力的仍是隐私政策 |

公开首页的页头、正文与页脚随窗口宽度铺满，左右各留 32px，窄屏下各留 16px。

公开页头可进入 API 文档。首页、`/pricing#models`、租户概览 `/console`、租户计费页 `/console/billing?tab=prices`、「查看模型」弹窗和运维「模型定价」共用[模型单价表](components/pricing/model-price-table.tsx)，显示基础档的输入、输出、缓存读取、5 分钟缓存写入和 1 小时缓存写入售价。

两个公开页面使用默认方案的价格，共用 30 秒目录缓存。租户页面从 `GET /admin/v1/billing/prices` 读取当前方案下有权使用的模型和售价，在概览和计费页点击带箭头的模型名即可查看倍率和全部档位。

单价表默认按系列展示全部模型。桌面端用左侧菜单切换系列，窄屏时菜单移到表格上方，可横向滑动。菜单按当前列表显示系列和模型数。Codex 与 GPT 分开显示，未识别的别名归入「其他模型」。筛选在浏览器内完成，不影响计费。

登录后概览提供创建 Key、配置客户端、复制首次请求示例和用量入口。从价格页购买会在注册或登录后回到对应计费标签。

首页、价格、条款、登录与注册页底部都有统一页脚（价格、三份条款与数据安全页的链接、Folkbench 收录徽章、GitHub 开源仓库链接、营运方名称与联系邮箱）；注册页注明「创建账号即表示同意服务条款与隐私政策」，Console 计费页注明购买须遵守服务条款与退款政策。这些页面允许搜索引擎索引，其余页面仍为 `noindex`。

- **正文**写在 `lib/legal/content/`，有英文、简体中文、繁体中文三个版本，以英文为准；其他界面语言显示英文正文并附提示。修改正文时同步三个版本并更新 `lib/legal/types.ts` 的 `LEGAL_UPDATED`；`lib/legal/legal.test.ts` 会检查三个版本的章节结构一致。
- **数据安全页正文**写在 `lib/trust/content/`，同样是英文、简体、繁体三个版本，其他语言显示英文并提示；`lib/trust/trust.test.ts` 检查结构一致。页面上每条陈述都对应当前代码行为（请求日志字段、`store: true` 才保存的续接轮次、各项默认保留期、Agent 关闭 CLI 会话持久化、第三方凭据加密），依据列在 `lib/trust/types.ts` 的 `TRUST_UPDATED` 注释里。这些行为或控制面 / Gateway 的默认保留期变化时，同步修改三个版本与 `TRUST_UPDATED`；部署改了保留期配置时，页面上的「默认」值也要相应调整。
- **营运方资讯**从环境变量读取（见 [.env.example](.env.example)）：`AISW_CONSOLE_LEGAL_SERVICE_NAME`（默认 7x-AI）、`_COMPANY`、`_ADDRESS`、`_EMAIL`、`_JURISDICTION`、`_REFUND_WINDOW_DAYS`。未设置或格式不对时显示方括号占位符，服务端首次渲染时打印警告，**上线前必须填写**。
- **退款期限** `AISW_CONSOLE_LEGAL_REFUND_WINDOW_DAYS` 必须与控制面 `Billing.RefundWindowDays` 一致（默认 30；0 时退款政策改为「美元一经入账不予退款」）。Console 不读取控制面配置，两边不一致时页面陈述会与实际规则不符。
- 退款政策与当前实现一致：美元退款只退未用部分，目前通过邮件申请（Console 尚无租户自助申请界面），由运维在 `/operator/billing` 处理；已开通的账号包月不退；预售未交付可全额退款；支付宝额度支付的订单系统内不可撤销。业务规则变更时须同步修改条款正文。
- `/pricing` 的商品来自控制面目录，计费未开启、目录为空与读取失败分别显示不同提示，提交支付审核前须先上架商品。

## 预充值计费（Dodo Payments）

计费的业务与支付全部在控制面：美元余额、账目、订单、计价（价目表、定价配置、价格方案）与 Dodo Payments 的 API Key、Webhook 密钥都只在控制面。**Console 不持有任何 Dodo 凭据，不引入 Dodo SDK，也不直连 Dodo**；页面只经 `/api/admin/*`、`/api/operator/*` 白名单调用控制面，Dodo 的 Webhook 直接打到控制面 `POST /billing/v1/dodo/webhook`，不经过 Console、也不在白名单里。

- 单位：美元在线上是 micro 点整数（1 点 = 1,000,000 micro），按点输入，最多 6 位小数。支付金额是货币最小单位整数，按货币的小数位数（Intl 解析，JPY 为 0、USD 为 2）展示与输入。换算与校验集中在 `lib/console/billing.ts`，有单元测试。
- 租户概览 `/console` 与购买页 `/console/billing` 的总余额用 `$` 显示，支持千分位和最多 6 位小数，例如 `$99,804.115004`。
- 购买页的支付宝充值卡片用 `$` 显示可入账的美元，例如 `$10`、`$50`。实际支付金额按套餐的币种显示。
- 租户 `/console/billing`：余额卡片（总余额及其「可抵 US$N 模型用量」（1 点 = 1 美元，说的是用量而不是现金价值；余额不为正时不显示，概览页余额卡片同样显示）、购买美元、赠送美元；有赠送美元时提示用量先扣赠送；预充值且 `blocked` 时醒目提示 API 将返回 HTTP 402；免计费租户不显示计费模式与免计费说明）、充值包（固定包显示美元与价格，自定义包按 `credits_per_minor_unit_micro` 实时换算并校验上下限）、「管理付款与收据」（`has_customer` 且 owner/admin 时显示，首次购买前门户 `404` 显示固定文案）、「模型价格」分区（本租户方案下的各计量项售价，长上下文档位与服务等级可展开）、账目与订单两张游标分页表。账目带「美元类型」列（购买、赠送，或用量跨过赠送美元时两者分列）。账目最上面显示尚未封账的「进行中」一行（预计封账时间）；用量账目显示时间段与请求数，并链接到用量页「明细」的对应时间范围（往前多取 10 分钟以补偿推送延迟）。结账与门户都是只发一次的写请求；`503` 显示「支付服务暂时不可用」，上游错误原文不渲染。
- 「模型价格」列表依次展示基础档的输入、输出、缓存读取、5 分钟缓存写入和 1 小时缓存写入售价，并包含已单独定价、当前在服且商户有权使用的同名直连模型。表下说明启用 1 小时缓存后，符合条件的原生 Claude Messages 写入按同档输入售价的 2 倍计费。模型按系列分组（Claude、Codex、GPT、Gemini、DeepSeek、Qwen 等），筛选菜单显示系列图标与模型数，组内按模型名自然序排列，匹配不上的归入「其他模型」放最后；系列只由别名推断（`lib/console/model-family.ts`），仅用于展示，不影响计费。价格列表下方显示与首页相同的「数据安全」区块（`components/site/trust-summary.tsx`，首页与控制台共用），链接到 `/trust`。
- 支付回跳：Dodo 回跳 `return_url` 时附带 `status`、`payment_id`。页面**只把它们当作「开始等待」的提示**，从不据此判定到账；随后每 3 秒读取一次余额与最近一笔订单，最多 10 次，订单不再是 `pending` 即停止，到账一律以服务端记录为准。
- 运维「购买」页 `/operator/billing` 默认打开最左侧的「商户」标签页，后面是充值包、模型定价、价目表审核、价格方案、订单、账目等标签页。
  - **模型定价**主表按别名显示默认方案的基础档售价。点击模型名可查看价格来源、参照条目、模型倍率以及各档的基础价和售价。点击铅笔图标可编辑定价。默认价在主表下方单列，使用相同的价格列，不计入模型数量。添加定价时可下拉选择已发布的别名或节点上报的模型，手填预配置入口默认折叠。弹窗先选计价方式：「使用价目表」或「自定义单价」（即覆盖价）。参照模型从价目表下拉选择，搜索框只筛选选项，已批准删除的条目不提供；可以「从官方价复制」成自定义单价。平台节点上的图像、视频模型默认选「自定义单价」，只显示该模型计费所用的每张或每秒单价，且每项必填，填 0 表示免费；其他模型显示 token 单价，`input` 与 `output` 必填，每张、每秒单价可以另外展开。已有的单价始终显示。未定价提示中的模型名可以点击，直接打开该弹窗。表单只编辑基础档、默认变体的单价，表里已有的长上下文档位、变体与其他计量项原样保留。所有修改带 `base_revision`，`409` 时重新读取并提示「配置已被他人修改」，对话框保留。
  - **价目表审核**列出新旧单价对照与变动幅度，可逐条批准或拒绝。「全部批准」在确认后一次批准整个待审核队列，包含超过列表显示上限的条目。有待审核项时标签显示角标（超过 200 显示「200+」）。同步失败只显示时间，不渲染上游错误原文。
  - **价格方案**可增删改（默认方案不可删），显示使用租户数。添加模型条款时可从已知模型中选择。**商户**列表新增「价格方案」（选默认方案时发送 `plan_id: null`）与「未封账用量」。
  - 有别名以 0 价计费时，页面顶部显示未定价提示。
  - 单价输入单位为「点 / 百万 token」（1 点 = 1 美元），倍率以「×」显示；别名可能含 `/`，因此写在请求体、删除时放查询参数；余额调整以点为单位、可为负，原因必填（≤128 字符），只发送一次。
- 控制面未开启计费时上述端点全部 `404`，两侧页面都渲染为「计费未开启」空状态而不是错误。

### 易支付（EZFP）

易支付（彩虹易支付 V2）与 Dodo 并存，作为第二个法币服务商：只收人民币（`CNY`），租户在支付宝（`alipay`）、微信（`wxpay`）与 USDT（`usdt`，仍按人民币标价下单）中选择，运维配置开启哪些类型。同样**由控制面持有商户号与密钥，Console 不持有任何易支付凭据**，不引入 SDK、不直连易支付，也不接收它的异步通知（直接打到控制面 `POST /billing/v1/ezfp/notify`，不在任何白名单里）。

- 购买：充值包、账号现货与预售卡片按控制面报告的 `payment_methods`（`dodo`、`ezfp`、`ezfp_types`）与商品的 `dodo_available`、`ezfp_available` 决定选项（`lib/console/payment-choice.ts`）。只有 Dodo 可选时与以前一致（单个「购买」按钮）；有多种方式时显示「银行卡 / Dodo」「支付宝」「微信支付」。**只有选易支付时**才在结账请求体里加 `provider: "ezfp"` 与 `pay_type`，Dodo 不发这两个字段。预售的「用支付宝额度购买」是一人付额度兑换，与易支付的「支付宝」是两件事，按钮单独保留。结账返回的仍是控制面申请好的 https 链接，Console 校验后跳转。
- 回跳：易支付把浏览器送回 `/console/billing` 并附带 `out_trade_no`（即订单 id）、`trade_no`、`trade_status`、`sign` 等自己的参数。这些参数**只是提示**：页面立即把地址栏与历史记录改成 `/console/billing?tab=orders`（不留 `sign`、`buyer`、`money`），请控制面向易支付复核该订单一次（`POST /admin/v1/billing/orders/:id/refresh`，答复忽略），再按 Dodo 回跳同样的有界轮询等待服务端确认。`trade_status` 从不被当作付款证明。
- 订单：订单表新增「支付方式」列；租户面上待支付的易支付订单有「再次确认」按钮，每次点击发送一次 refresh，控制面按订单限速、过早的请求只返回当前状态。
- 运维：币种为 `CNY` 的充值包、账号与预售可以不填 Dodo 产品 ID（仅能经易支付购买）；非 CNY 仍必填。


### 商户订单删除

计费页「订单」中，owner/admin 可以确认删除任意状态的订单。删除从本商户列表移除订单并持久保存，不取消付款或改变美元与账号权益；后台保留交易记录供到账、发货、退款和运维查询。失败时保留确认框，不自动重试。须配合控制面与 `billing/0010_order_deletion.sql` 一起升级，详见[商户订单删除](../../docs/billing-orders.md)。
