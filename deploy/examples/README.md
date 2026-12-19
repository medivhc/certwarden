> 本目录存放服务端/agent 示例配置，不包含任何真实密钥或凭据。
>
> 生产使用前请复制到 `/etc/certwarden/` 并修改域名、路径、DNS provider 和告警地址。

# certwarden 示例配置

- `server.yaml`：服务端目标配置（真实 ACME、HTTP-01/DNS-01、续期失败 webhook 字段）
- `dns-hook.json`：`exec` DNS provider 的 present/cleanup 命令示例
- `rfc2136.json`：`rfc2136` DNS provider 的 TSIG 动态更新凭据示例（占位 secret，使用前替换）
- `agent.yaml`：agent 目标配置（Linux；Windows/Termux 见 `deploy/windows`、`deploy/termux` 与 `docs/PLATFORMS.md`）
- `backup.env.example`：备份 systemd 服务环境变量
- `restore-drill.env.example`：恢复演练 systemd 服务环境变量
