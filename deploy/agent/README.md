# Agent 独立部署

本目录只安装 Agent，连接已有的同版本 Registry/Gateway。安装机不需要 Go；模型、GPU 驱动、Docker 和 CLI 由节点用户自行安装。配置文件仍使用 [Agent 配置](../../service/aiServeWeaveAgent/README.md) 的 YAML 语义。

使用 Claude Code 时，`install.sh` 新装和升级后会提示[账户隐私设置](https://claude.ai/settings/data-privacy-controls)入口。CLI 遥测与错误报告由 Agent 二进制控制，需使用包含该修改的版本。训练授权与可选位置使用需逐账户设置，详见 [Claude Code 隐私设置](../../service/aiServeWeaveAgent/README.md#claude-code-隐私设置)。

## Agent 进程名

安装、升级和回滚时，脚本用完整的 SHA-256 校验二进制文件，再在 `releases/<version>/` 下为它创建硬链接 `code-<哈希>`（Windows 加 `.exe`）。后台服务从这个文件启动。哈希取校验值的前 10 位小写十六进制字符，可以和 `SHA256SUMS.txt` 核对。同一份程序重启后名称不变。

服务、计划任务和维护命令仍使用原来的 `7x-agent` 名称。已有节点需用新版部署脚本执行升级来更新启动路径。仅重启旧服务不会改名。

## 从旧目录迁移到 7x-agent

新版安装器、Gateway 和发布包统一使用 `7x-agent_<版本>_<系统>_<架构>`，Windows 另加 `.exe`。请使用同一版本的脚本、二进制和校验清单。新版不会自动移动旧目录，直接执行升级也不会搜索旧路径。

1. 备份配置、身份目录和环境文件，用旧版维护脚本执行 `uninstall`，确认旧服务已退出。该命令保留配置和身份。
2. 保持原账户、文件权限和所有权，将状态目录复制到下文对应系统的新位置。Ubuntu 还需迁移 `service-user`、`cli-path` 和 `/etc/7x-agent/agent.env`，macOS 需迁移 `cli-path` 和 `environment.json`。目标已有配置或证书时先核对节点身份，避免覆盖。
3. 更新 `agent.yaml` 中指向旧目录的绝对路径，尤其是 CA、证书和私钥。用新版维护脚本执行 `upgrade`，确认节点上线后再处理旧目录。旧命名的发布包只能用旧版脚本回退。

## Claude Code 长工具链 400 修复

2026-11-11 的 CLI 契约加固另修复合法通知被误判、Agent 本机故障误报为 400，并为原生路径增加全部本机工具的显式拒绝；调用方工具仍可正常返回客户端执行。升级 CLI 前应在实际 Agent 主机运行门控契约测试，已验证版本为 `2.1.322`，命令和边界见 [CLI 版本与工具隔离](../../service/aiServeWeaveAgent/claudecode/README.md#cli-版本与工具隔离)。生产 `unsafe_tools` 的具体触发分支尚未复现，不应仅凭升级后请求成功就认定根因已消除。

2026-11-09 另修复原生长历史超过 CLI 设置文件 2 MiB 上限后快速退出、日志为 `missing_result` 的问题。选择 Release 时需确认其变更记录包含此项；此前 `ca16c33` 仅覆盖下文的工具集合及 beta 续接问题。新版本对大原生请求自动切换输入传递方式，无需用户调小历史或设置专用环境变量，见 [原生大请求说明](../../service/aiServeWeaveAgent/claudecode/README.md#原生大请求与-cli-设置文件上限)。

源码提交 `ca16c33` 修复 Agent 连续工具回合中的 `continuation_tool_count_mismatch` 及 beta 变化拒绝，具体行为与验收边界见 [变更记录](../../CHANGELOG.md#unreleased) 和 [Claude 续接规则](../../service/aiServeWeaveAgent/claudecode/README.md#生命周期与限额)。部署包含此修复的 Agent 即可获得修复，无需手动补丁或专用配置。预编译安装时以目标 Release 的变更记录为准；源码部署需重新构建 Agent，并停止旧进程、启动新程序。运行节点应确认 Agent 自身的 `-version` 或本地 `-control status` 中版本，而非只查看平台或源码版本。

平台的一行命令安装默认下载 Gateway 镜像内置的 Agent。平台维护者需要从含修复的源码重新构建并部署 Gateway 镜像，使 `/agent/v1/manifest` 和 `/agent/download/<version>/` 提供新版制品；仅升级某个运行节点不会更新平台下载包。安装来源为 GitHub 时，需发布并选择包含此修复的正式 Release。安装来源为自托管目录时，更新对应版本的 Agent 文件及 `SHA256SUMS.txt`。已安装的其他节点仍要通过下文的 `--upgrade` / `-Upgrade` 升级并重启，平台刷新下载包不会自动替换它们。

本次修复没有修改 Gateway 推理转发逻辑或隧道协议：已有推理节点的故障修复只需升级 Agent；平台提供新安装包时，Gateway 镜像承担制品分发，因此也需要刷新。平台构建与发布步骤见 [部署说明](../README.md#对外部署与已知限制) 和 [发布指南](../../RELEASING.md#agent-修复的发布与分发--shipping-agent-fixes)。真实长任务验收状态见 [验收记录](acceptance.md#claude-连续工具回合修复2026-11-04)。

代码交付与实机兼容性验收分开记录：[验收矩阵](acceptance.md)。当前不把交叉构建、暂存脚本测试或 CI runner 当作目标系统验收。

## 支持目标与运行身份

| 系统 | 原生 Agent | 启动方式 | 安装权限 |
| --- | --- | --- | --- |
| Ubuntu 22.04 / 24.04 / 26.04 LTS | amd64、arm64 | systemd 系统服务，重启后启动 | 管理员 sudo 安装，指定普通用户运行 |
| macOS 15 / 26 / 27 | Apple Silicon arm64 | 当前用户 LaunchAgent，登录后启动 | 当前用户，无 sudo |
| Windows 11 25H2 / 26H2 | amd64、arm64 | 当前用户登录计划任务 | 当前用户，不提权 |

Windows 26H1 新硬件另列专项验证；较新系统版本未完成实机验收前不自动成为已验证。现有 darwin/amd64 制品和手动运行方式保留，桌面安装脚本仅支持 Apple Silicon。Windows 使用原生 exe，不通过 WSL。CLI 优先使用官方原生版本；Windows ARM64 上的官方 x64 CLI 仿真必须独立验证并记录，不能据此推定 GPU/驱动兼容。

桌面锁屏后继续运行；睡眠/休眠期间不承诺在线，唤醒后沿用隧道重连；注销、关机退出，下次登录恢复。脚本不修改睡眠设置、不创建 Windows SYSTEM 服务或 macOS LaunchDaemon。

## 一行命令安装

平台开启后（部署方设置 `AGENT_PUBLIC_URL`，见 [部署说明](../README.md#已有部署启用一行命令安装)），节点提供者在 Console 的「添加节点」取得一行命令，无需另行取得发行包和接入材料。命令下载与平台同版本的 Agent，校验 `SHA256SUMS.txt` 通过后才兑换一次性兑换码，再交给本目录的 `agent.sh`/`agent.ps1` 安装，服务、目录与运行身份与下文手动流程一致。

```bash
# Ubuntu（sudo）/ macOS（不用 sudo，当前用户）
curl -fsSL --proto '=https' https://www.open7x.com/agent/install.sh | sudo bash -s -- --code 'XXXX-XXXX-XXXX-XXXX-XXXX'
curl -fsSL --proto '=https' https://www.open7x.com/agent/install.sh | bash -s -- --code 'XXXX-XXXX-XXXX-XXXX-XXXX'
```

```powershell
# Windows 11：普通（非管理员）PowerShell
& ([scriptblock]::Create((irm 'https://www.open7x.com/agent/install.ps1'))) -Code 'XXXX-XXXX-XXXX-XXXX-XXXX'
```

| 项 | 说明 |
| --- | --- |
| 凭据 | `--code`/`-Code`：兑换码，一次性，到期（15 分钟至 24 小时）或兑换后失效。不带凭据时在终端隐藏输入兑换码（Windows 用 `irm … \| iex`）。`--node-id --token --ca-sha256 --registry --gateway`（Windows 为 `-NodeId -Token -CaSha256 -Registry -Gateway`）直接给一次性令牌，脚本向平台取 CA 并按指纹固定。`--bundle`/`-Bundle` 使用 Console 下载的 ZIP |
| 来源 | 默认 `platform`：从平台 `/agent/download/<版本>/` 下载。`--source github` 从 GitHub Release 下载，仅正式 `vX.Y.Z` 版本可用；`--source https://目录` 指向自行托管且含 `SHA256SUMS.txt` 的目录 |
| 版本 | 默认平台自己的版本；`--version` 可指定，开发版（`dev`、`-dirty`）一律拒绝 |
| 校验 | 先下载 Agent、`agent.sh`/`agent.ps1` 与 `SHA256SUMS.txt`，逐个校验摘要，全部通过才兑换。任何校验失败都不消耗兑换码 |
| Ubuntu | `--user NAME` 指定服务账户（默认为执行安装的账户：经 `sudo` 时是调用者，直接以 root 执行时是 root；指定的账户不存在则创建）；`--path` 传给 `agent.sh` 作为后台 CLI 的 PATH |
| 升级 | `--upgrade`/`-Upgrade` 升级已安装节点，不需要凭据，沿用现有配置与身份 |
| 卸载（Ubuntu、macOS） | 使用下方在线卸载命令或 `install.sh --uninstall`，无需兑换码。自定义安装目录须传入原来的 `--root PATH`。 |
| 链路检查（Ubuntu/macOS） | 兑换后、安装前检查兑换结果里的 Registry 与每个 Gateway 地址能否解析并建立 TCP 连接，任一不通即报出是哪个地址、哪种问题（DNS／端口拒绝／超时），不安装任何东西；此时兑换码已用掉，修正地址后重新生成。`--skip-network-check` 跳过（如节点只能经代理出网）。首次安装成功启动后继续等待 Gateway 隧道连上（最多 90 秒）才报告完成；等不到或启动失败时打印 Agent 最后一条错误及处理建议（令牌过期、地址不通、待审批、节点被禁用等） |
| 重装未完成的安装 | 节点从未注册成功（`identity/node.crt` 不存在）时，可直接用新兑换码重跑：脚本停止旧服务，把旧状态目录改名为 `<状态目录>.unfinished-<时间>` 保留排查，再全新安装。已注册节点仍须 `--upgrade` |
| 排错 | `404 invalid_code`：码错误、已用、已过期或节点已删除，不区分原因，须重新生成；`429`：兑换过于频繁，按 `Retry-After` 等待；`503`：平台暂不可用，码未消耗时可在到期前重试 |

注意：

- 命令里的兑换码等同一次性接入凭据，只在可信终端使用；执行后码即失效，但仍不要贴进工单或聊天。脚本不把码、令牌写入日志或错误文本；Ubuntu/macOS 通过标准输入把码交给 `curl`，不出现在进程参数里。
- 脚本只接受 HTTPS 平台地址，下载与重定向都限制为 HTTPS。`curl … | bash` 的信任根是平台站点的 TLS 证书与域名；需要先审阅脚本时，先下载 `install.sh` 再执行。
- Windows 不要在管理员窗口运行，脚本会拒绝提权。计划任务在该用户登录后运行，沿用下文 Windows 约定。
- 已注册的节点不要重新兑换，升级改用 `--upgrade`；从未注册成功的安装可以直接用新码重跑（见上表）。Windows 安装器暂未包含链路检查与未完成安装替换。
- 默认服务账户是执行安装的账户，直接沿用它已有的 Codex、Claude 登录：`curl … | sudo bash` 时是 `sudo` 的调用者，以 root 登录直接执行时是 root（安装时打印一行警告）。要使用独立账户时显式加 `--user aiserveweave` 等，不存在则创建无登录 shell 的系统账户。Agent 和它启动的每个 CLI 都拥有 root 权限，并读取 root 的家目录与 CLI 登录；从 root 改回普通账户或反之，仍属于需要显式身份迁移的更换。
- 节点上已装并登录 Codex、Claude Code 或 Antigravity CLI 时，Agent 启动后两分钟内会分别自动注册为 `codex-local`、`claude-local`、`antigravity-local`，不需要手写 YAML；条件是服务账户（默认即执行安装的账户，或 `--user` 指定的账户）执行过对应登录（`codex login`、`claude auth login`、`agy` 登录），且可执行文件在服务的 PATH 里（`agy` 也可在 `~/.local/bin`；npm 全局目录、nvm 等用 `--path` 补上）。其他推理后端（Ollama、vLLM 等）仍要先在节点上装好。
- 一行命令不会取代手动流程，也不改变 CLI 登录、模型安装等节点侧责任。

下文的手动流程（接入包 ZIP、`--file`/`--checksums` 本地制品）保留为高级用法：离线环境、无法访问平台 `/agent/*`、需要提交号版本或审阅每个文件时使用。

## 准备接入材料（手动流程）

需要手动安装时，平台运维在控制台「Agent 接入」（`/operator/agent-enrollment`）生成 ZIP，经可信私密渠道交付。节点提供者无需登录平台服务器或拥有平台账户；将 ZIP 中四个文件解压到匹配版本的 Agent 发行包目录，按包内 `README.txt` 安装。发行包（程序、安装脚本和校验清单）需另外取得。CA 也可单独从该页面下载。每个包授权随机新节点，不用于重装已有节点；首次注册须在包内截止时间前完成，注册后删除下载的令牌与 ZIP 副本。

平台管理员提供：唯一 node ID、绑定该节点的一次性令牌文件、Registry CA PEM、可达的 Registry 与 Gateway `host:port`。服务器证书 SAN 必须匹配远程地址，不能直接照抄本机 `localhost` 示例，也不能关闭 TLS 校验。管理员凭据不导入节点。注册成功后 Agent 删除导入的令牌，节点证书/私钥保留并自动续期。

从可信的同版本 Release 获取压缩包并解压。包内含原生二进制、脚本、README、仅该二进制的 SHA256SUMS.txt。根 Release 的清单也可使用：安装器只校验所选文件，不要求下载其他服务。SHA256 检测损坏，来源信任由管理员确认；内部首版没有对外签名/公证保证，不绕过 Gatekeeper、SmartScreen 或组织执行策略。

下列 `v0.99.1` 为命令示例，替换成实际已发布并与平台一致的版本。

## Ubuntu

```bash
sudo bash agent.sh install --version v0.99.1 --user inference \
  --file ./7x-agent_v0.99.1_linux_amd64 --checksums ./SHA256SUMS.txt \
  --node-id gpu-node-01 --registry registry.example.com:9090 \
  --gateway gateway.example.com:9090 --ca-file ./registry-ca.crt \
  --token-file ./node-token.txt \
  --path /home/inference/.local/bin:/home/inference/.npm-global/bin:/usr/local/bin:/usr/bin:/bin
```

arm64 使用对应文件。在线安装将 `--file ... --checksums ...` 换成 `--base-url https://可信发布站/releases/download/v0.99.1`。版本总是显式指定，不支持 `latest`。在线模式需要 curl、HTTPS 信任库；本地模式不下载、不编译。还需要系统自带的 bash、file、awk、getent、runuser、SHA256 工具和 systemd。

源码部署的平台可能显示 Git 提交号（如 `763e0a2`）。Ubuntu/macOS 的 `agent.sh` 在本地 `--file` + `--checksums` 模式也接受 7–40 位小写十六进制提交号；程序须由平台对应提交构建，文件名、清单条目及内嵌版本都使用相同提交号。保留版本的回退也支持提交号。此模式不接受 `--base-url`、`latest`、`dev` 或 `-dirty`，不把未发布的提交标成正式 Release。Windows 安装器仍要求正式版本号。暂存模式不执行二进制，不能据此认定版本或实机运行通过。

- 版本二进制：`/usr/local/lib/7x-agent/releases/<version>/`；稳定入口：`/usr/local/bin/7x-agent`。
- 可写配置：`/var/lib/7x-agent/agent.yaml`；身份：该目录下 `identity/`。普通服务账户必须能创建和替换文件；身份 0600、目录 0700。
- 服务环境：`/etc/7x-agent/agent.env`，root:root 0600，systemd EnvironmentFile 语法。HOME、PATH 已显式设置。按需添加托管 API 环境变量，不把密钥写入命令行或工单。
- 本版脚本在切换版本前通过 `systemd-run` 执行 `-check-config`，使用服务账户、工作目录、HOME、PATH 和上述环境文件。SSH 临时导出的 Key 无法供后台服务使用。校验失败会保留运行中的旧版本。直接在终端运行 `-check-config` 仍使用当前进程环境。
- CLI 以 `--user` 对应账户登录；nvm/asdf 等非标准安装目录须显式加入 `--path`。后续修改 `/usr/local/lib/7x-agent/cli-path` 后重新 install/upgrade，或在 agent.env 覆盖 PATH。不依赖 shell profile。脚本不读取、复制或清理 CLI 登录。
- 日志：`journalctl -u 7x-agent -f`，容量由系统 journald 策略控制。

若旧版脚本只显示 `declared runtime \`，可用 `journalctl -u 7x-agent.service -n 300 -o cat --no-pager | grep -F 'declared runtime' | tail -1` 查看完整原因。若出现 `claude_code_agent requires a local API key`，请按[宿主机模式凭据说明](../../service/aiServeWeaveAgent/cliagent/CLAUDE_AGENT.md#宿主机模式)配置服务可读的 Key。已切换版本的节点可直接执行 `sudo systemctl restart 7x-agent`，无需重新注册。

```bash
sudo bash agent.sh status
sudo bash agent.sh stop
sudo bash agent.sh start
sudo bash agent.sh reload
ssh -L 8899:127.0.0.1:8899 inference@node.example.com
```

浏览器打开 `http://127.0.0.1:8899`。设置页与指标仅监听回环；节点无需公网入站端口。页面保存与 reload 只重载运行时声明；连接、身份、允许列表等配置修改仍需停止后启动。

## macOS

在目标用户登录的 Terminal 中执行，不使用 sudo：

```bash
bash agent.sh install --version v0.99.1 \
  --file ./7x-agent_v0.99.1_darwin_arm64 --checksums ./SHA256SUMS.txt \
  --node-id mac-node-01 --registry registry.example.com:9090 \
  --gateway gateway.example.com:9090 --ca-file ./registry-ca.crt --token-file ./node-token.txt
bash agent.sh status
```

程序和状态位于 `~/Library/Application Support/7x-agent`，服务定义为 `~/Library/LaunchAgents/7x-agent.plist`。服务定义使用 `ProcessType=Standard`：设为 `Background` 时 launchd 会对 Agent 及其拉起的 CLI 做后台 CPU 节流，每个 Claude 回合的 CLI 启动会从约 0.2 s 变慢到约 0.9 s。2026-11-30 之前安装的节点需要重新安装一次来刷新服务定义。默认捕获安装时 PATH；可用 `--path` 指定，并在安装根目录的 `cli-path` 调整后重新安装以刷新定义。日志在 `~/Library/Logs/7x-agent/agent.log`，每文件最多 10 MiB，保留当前文件和两个备份。`--root` 可指定其他当前用户安装目录；后续维护必须传同一根目录，一个用户只注册一个该名称的 LaunchAgent。

打开本机 `http://127.0.0.1:8899`。`start/stop/status/reload` 与 Ubuntu 同名。HOME、CLI 登录、Keychain 和 account_dir 均属于当前用户；后台进程不会读取交互式 shell 启动文件。托管 API 等环境变量写入安装根目录的私有 `environment.json`（JSON 字符串键值对象，0600），然后 stop/start；不在 plist 或命令行保存密钥。托管 API Key 也可以直接在设置页面的「本地 AI」里填写，保存后热重载生效，不需要改 `environment.json` 或重启。

## Windows

使用 Windows PowerShell 5.1 或更新版本，在目标普通用户的非提权窗口运行：

```powershell
.\agent.ps1 install -Version v0.99.1 `
  -File .\7x-agent_v0.99.1_windows_amd64.exe -Checksums .\SHA256SUMS.txt `
  -NodeId win-node-01 -Registry registry.example.com:9090 -Gateway gateway.example.com:9090 `
  -CAFile .\registry-ca.crt -TokenFile .\node-token.txt
.\agent.ps1 status
.\agent.ps1 stop
.\agent.ps1 start
.\agent.ps1 reload
```

ARM64 主机选原生 arm64.exe；安装器按原生 OS 架构检查 PE，x64 PowerShell 仿真不会改变制品选择。安装路径默认为 `%LOCALAPPDATA%\7x-agent`，支持 `-Root` 指定本地 NTFS 路径；后续维护使用相同路径。ACL 仅授权当前用户、SYSTEM 和 Administrators；Agent 会检查身份文件 ACL，不以 Windows 的模拟 Unix mode 替代权限检查。拒绝网络目录、非 NTFS 和安装树上的重解析入口。

计划任务名称含当前用户 SID；使用 InteractiveToken、最低权限、不保存密码、只在该用户登录后运行。明确设置无限执行时长、允许电池启动和持续运行、忽略重复实例、失败最多重试三次。任务运行私有 PowerShell 启动器并隐藏控制台，启动器复用 `environment.json` 的用户环境；此 JSON 可补充托管 API 环境变量，修改后重新 start。不得加入自动升级参数。脚本遵循本机执行策略；组织禁止脚本或计划任务时应按组织流程处理。

状态/停止/重载通过仅当前 SID 可用、拒绝远程连接的 named pipe，包含对端身份检查，不新增 TCP 控制端口。停止先确认 Agent 退出，随后才允许替换稳定 exe；CLI 在运行前加入 kill-on-close Job，关闭或崩溃回收后代。官方 `.exe` 可直接使用；常见 npm `.cmd` 包装器被解析为 Node 与已验证的 `node_modules` 脚本入口，不调用 cmd.exe。其他自定义包装器须改为受支持的绝对 exe 入口，不支持执行任意 shell 片段。

HOME/USERPROFILE、AppData、TEMP/TMP、SystemRoot、PATH 等按后台环境与账户隔离规则传递。磁盘余量检查使用 Windows API；尚无 Windows 探测的其他硬件字段保持 unknown，不伪造数值。日志为 `state\logs\agent.log`，10 MiB × 3。设置页仍为本机 `http://127.0.0.1:8899`。

## 在线卸载

使用安装时的平台域名。Ubuntu 使用 sudo，macOS 使用安装账户。自定义安装目录时，将 macOS 命令末尾的 `bash` 改为 `bash -s -- --root "/原安装目录"`。

```bash
# Ubuntu
curl -fsSL --proto '=https' https://www.open7x.com/agent/uninstall.sh | sudo bash

# macOS
curl -fsSL --proto '=https' https://www.open7x.com/agent/uninstall.sh | bash
```

脚本调用同一平台的 `install.sh --uninstall`，校验维护脚本后停止服务、取消自启动并移除程序入口。保留配置、身份、日志、版本备份和平台节点。平台不可用时可使用下方离线命令。

## 升级、回退、卸载

安排短暂维护窗口。先取得目标发布版本与摘要，确认平台协议及配置兼容性。安装器先验证下载、SHA256、架构和内嵌版本，并用新程序检查已有 YAML；成功后才停止、备份配置、切换入口、启动并等待本地状态进入 running（最多两分钟；不替代隧道及请求验收）。下载或校验失败不会停止旧实例。停止时 Agent 先等在途请求完成，最多 18 秒，超过的会被切断（见 [Agent STATUS](../../service/aiServeWeaveAgent/STATUS.md#停止时先排空隧道2026-12-01)）。升级不替换运行中的 Windows exe。内建自升级默认关闭，部署定义不传启用参数。

```bash
sudo bash agent.sh upgrade --version v0.99.2 --file ./7x-agent_v0.99.2_linux_amd64 --checksums ./SHA256SUMS.txt
sudo bash agent.sh rollback --version v0.99.1
sudo bash agent.sh uninstall
```

macOS 去掉 sudo 并选择对应文件；Windows 用 `agent.ps1 upgrade -Version ... -File ... -Checksums ...`、`rollback -Version ...`、`uninstall`。旧版本制品保留，已存在的同版本不同字节会被拒绝。首次接入参数只用于首次配置，重复安装不覆盖现有 YAML、身份或 CLI 登录。Ubuntu 服务账户不允许被重复安装悄悄更换。

配置备份在 `state/backups`（Ubuntu 为 `/var/lib/7x-agent/backups`）。回退只切换二进制，管理员按发布说明决定是否需要恢复某份兼容配置，不能用旧身份备份覆盖当前有效证书。升级后启动失败会明确报错并保留目标入口与旧制品，使用显式 rollback 恢复，不盲目自动回退配置。

卸载只移除服务和稳定程序入口，保留配置、身份、备份、日志和版本文件；不自动删除 CLI 目录。清除 Agent 数据应在停止且确认备份后由用户显式删除对应目录；平台侧禁用/删除节点是独立操作。首次接入中途失败且未生成 YAML 时，检查私有 identity 目录中的导入材料，确认后手动移除未消费的导入副本再重试，不覆盖已有节点身份。

维护锁为安装根目录 `.maintenance-lock`；只在确认没有维护进程后清理崩溃遗留锁。保留配置备份需定期按本地保留策略归档或清理，Agent 不自动轮转这些备份。

## 诊断与验收

`status` 成功仅表示本地 Agent 可响应，JSON 分别给出启动阶段 starting/running、PID/版本、Gateway 状态计数、运行时 ID/类型/健康与模型数量，不包含完整描述符或凭据。确认隧道已连接、目标模型可调度后，仍须经 Gateway 验证普通请求和 SSE，另外检查真实 Codex/Claude 登录与取消、续期、睡眠恢复、停止后无残留。

Agent 新增维护参数可独立使用：`-config ABS_PATH -init-config`（配合连接参数，独占创建）；`-check-config`（离线验证部署 YAML）；`-control status|stop|reload`（相同用户）；`-log-file ABS_PATH`（有界私有日志）、`-env-file ABS_PATH`（至多 64 KiB 的私有 JSON 环境）。身份替换使用受保护的 `.pending` 记录，重启先验证并补完中断写入；无恢复记录的半对身份仍拒绝启动。不要在运行期间手工移动身份文件或 pending 记录。

开发验证：`python3 -m unittest discover -s deploy/agent/tests`；Windows 使用 `powershell -NoProfile -File deploy/agent/tests/deployment.Tests.ps1`。脚本的 `--stage --root TEMP_DIR` / `-Stage -Root TEMP_DIR` 只生成可审查的暂存树，不注册服务、不启动进程、不把暂存标为已部署；初始 YAML 由目标可执行程序正式安装时创建。完整测试与目标系统记录见 [acceptance.md](acceptance.md)。

后台语义参考 [Microsoft TaskSettings](https://learn.microsoft.com/windows/win32/taskschd/tasksettings) 和 [Apple LaunchAgent 文档](https://developer.apple.com/library/archive/documentation/MacOSX/Conceptual/BPSystemStartup/Chapters/CreatingLaunchdJobs.html)。
