

# install.sh 安装目录

| 系统 | 程序入口 | 主配置 |
| --- | --- | --- |
| macOS | `~/Library/Application Support/7x-agent/bin/7x-agent` | `~/Library/Application Support/7x-agent/state/agent.yaml` |
| Ubuntu | `/usr/local/bin/7x-agent` | `/var/lib/7x-agent/agent.yaml` |
| Windows（install.ps1） | `%LOCALAPPDATA%\7x-agent\bin\7x-agent.exe` | `%LOCALAPPDATA%\7x-agent\state\agent.yaml` |

节点证书和私钥保存在主配置同级的 `identity/` 目录。环境变量、日志和旧版迁移步骤见 [Agent 部署指南](../../deploy/agent/README.md)。
