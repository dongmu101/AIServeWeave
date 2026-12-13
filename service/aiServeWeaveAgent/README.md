

# install.sh 安装目录

| 系统 | 程序入口 | 主配置 |
| --- | --- | --- |
| macOS | `~/Library/Application Support/7x-agent/bin/7x-agent` | `~/Library/Application Support/7x-agent/state/agent.yaml` |
| Ubuntu | `/usr/local/bin/7x-agent` | `/var/lib/7x-agent/agent.yaml` |
| Windows（install.ps1） | `%LOCALAPPDATA%\7x-agent\bin\7x-agent.exe` | `%LOCALAPPDATA%\7x-agent\state\agent.yaml` |

节点证书和私钥保存在主配置同级的 `identity/` 目录。环境变量、日志和旧版迁移步骤见 [Agent 部署指南](../../deploy/agent/README.md)。

## 卸载 7x-agent

在安装 Agent 的机器上执行，使用自建平台时将域名换成安装时的域名。

```bash
# macOS，使用安装时的用户
curl -fsSL --proto '=https' https://www.open7x.com/agent/uninstall.sh | bash

# Ubuntu
curl -fsSL --proto '=https' https://www.open7x.com/agent/uninstall.sh | sudo bash
```

从仓库根目录离线卸载可执行 `bash deploy/agent/agent.sh uninstall`，Ubuntu 在命令前加 `sudo`。macOS 自定义安装目录在线卸载时，将管道右侧改成 `bash -s -- --root "/原安装目录"`。离线卸载时追加相同的 `--root` 参数。

卸载会停止服务、取消自启动并删除程序入口，保留配置、证书、日志、历史版本和 CLI 登录。平台上的节点记录也会保留。
