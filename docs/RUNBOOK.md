# certwarden 运维 RUNBOOK

> 一页式 on-call 速查。命令以当前仓库 CLI 为准；部署细节见 [`DEPLOY.md`](DEPLOY.md)，发布包与升级回滚见 [`RELEASE.md`](RELEASE.md)，完整 flag 见 [`CLI.md`](CLI.md)。

## 0. 先确认版本与状态

```bash
command -v warden-server && warden-server version
command -v warden-agent  && warden-agent version
systemctl status certwarden-server --no-pager
journalctl -u certwarden-server -n 200 --no-pager
```

`serve`、`warden-agent run/once/enroll/doctor/status/sync` 仍是骨架，返回 `not implemented`；`version`、`help` 可用。不要把它们当成已上线的业务能力。

## 1. 发布、安装、升级、回滚

```bash
# 生成版本化产物（源码仓库内）
make release VERSION=v1.2.3

# 校验产物
cd dist && sha256sum -c SHA256SUMS && cat MANIFEST.json

# 全新安装
tar -xzf certwarden-v1.2.3-linux-amd64.tar.gz
cd certwarden-v1.2.3-linux-amd64
sudo deploy/install.sh install --domain warden.example.com \
  --binary bin/warden-server --agent-binary bin/warden-agent
sudo deploy/install.sh doctor

# 升级（自动预备份 + verify 门禁 + 失败回滚）
sudo deploy/install.sh upgrade --binary bin/warden-server \
  --health-url https://warden.example.com/healthz

# 同步 unit/配置/脚本（幂等，不覆盖 master key 和已有配置）
sudo deploy/install.sh install --domain warden.example.com \
  --binary bin/warden-server --agent-binary bin/warden-agent

# 回滚二进制
sudo deploy/install.sh rollback
sudo deploy/install.sh rollback --to v1.2.2-<sha256前12位>
```

回滚不会回退数据库 schema；不兼容迁移后用升级前备份执行 `warden-server restore --force`，见 [`RELEASE.md`](RELEASE.md) §6。

## 2. 日常巡检

```bash
# 安装资产 + 数据层
sudo deploy/install.sh doctor

# 数据库/证书/私钥/链/有效期
sudo warden-server verify \
  --data-dir /var/lib/certwarden \
  --master-key /etc/certwarden/master.key

# 备份目录与最新归档
ls -lh /var/backups/certwarden | tail
```

建议频率：

- 每日：备份 timer 成功、`doctor` 无 FAIL、磁盘余量；
- 每周：`verify`、`/metrics` 关键序列、续期失败/到期告警；
- 每季度：真实备份的 `restore-drill`、发布包升级/回滚演练。

## 3. 备份与恢复演练

```bash
# 立即备份（生产脚本默认要求 age 加密）
sudo /usr/local/sbin/certwarden-backup.sh

# 从最新生产备份自动演练（systemd timer 也会跑）
sudo /usr/local/sbin/certwarden-restore-drill.sh

# 一条命令从零重演 p3-recovery-drill：种子数据 -> 备份 -> 恢复 -> 校验
deploy/recovery-drill.sh --json
deploy/recovery-drill.sh --work-dir /var/tmp/cw-recovery --keep

# 使用已安装二进制
WARDEN_SERVER_BIN=/usr/local/bin/warden-server deploy/recovery-drill.sh
```

`recovery-drill.sh` 使用本地 CA 和隔离目录，不需要 root/ACME/DNS；它验证真实 `backup`、`restore-drill`、`recovery.Verify` 代码路径。生产备份的定时演练仍使用 `certwarden-restore-drill.sh` 与 `drills/*.json` 报告。

真实灾难恢复：

```bash
sudo systemctl stop certwarden-server
sudo mv /var/lib/certwarden /var/lib/certwarden.before-restore-$(date -u +%Y%m%dT%H%M%SZ)
sudo install -d -m 0750 -o certwarden -g certwarden /var/lib/certwarden
sudo warden-server restore \
  --backup /var/backups/certwarden/certwarden-<UTC>.tar.gz \
  --data-dir /var/lib/certwarden \
  --master-key /etc/certwarden/master.key
sudo chown -R certwarden:certwarden /var/lib/certwarden
sudo systemctl start certwarden-server
```

## 4. 证书、续期与监控

```bash
# 隔离全链路演练：签发 -> 续期 -> 备份 -> 恢复 -> 校验
warden-server drill

# 一键部署 + 演练
deploy/drill.sh --stage /var/tmp/cw-drill --json

# 续期失败告警自检
warden-server alert-test --dry-run
warden-server alert-test --url https://ntfy.example.com/certwarden \
  --header 'Authorization: Bearer tk_...' --days-left 5

# Prometheus 规则
promtool check rules deploy/prometheus/certwarden.rules.yaml

# 三级告警矩阵 + payload + 本地投递自测（无需 root）
make alert-selftest
```

`/metrics` 抓取与告警规则见 [`../deploy/prometheus/README.md`](../deploy/prometheus/README.md)。`serve` 接线前，订单/DNS/分发/看板指标可能尚未产生；续期调度器的 `certwarden_renewals_total` 和 drill 的到期序列已验证。

## 5. 故障速查

| 现象 | 先看 | 处理 |
|---|---|---|
| 服务无法启动 | `systemctl status`、`journalctl -u certwarden-server` | 端口、配置、master key 权限、DB 锁 |
| `verify` 失败 | `warden-server verify --json` | 按证书/私钥/链错误定位；必要时恢复备份 |
| 恢复失败 | `restore-drill --json` 报告 | 校验和、master key、磁盘空间；不要覆盖现场 |
| 证书即将到期 | 到期指标、续期日志 | 检查 ACME/DNS 凭据、出站网络、rate limit |
| agent 失联 | agent 日志、token、网络 | 节点出站 HTTPS、token 轮换、`/readyz` |
| 磁盘不足 | `doctor` 磁盘检查、`df -h` | 清理旧备份/日志；先扩容再迁移 |
| `doctor` FAIL | `[FAIL]` 行 | 逐项修复权限、配置、备份时效或磁盘 |

## 6. 危险操作

- **不要重新生成 master key**：已有数据将无法解密；只从离线备份恢复。
- **不要直接删除 `/var/lib/certwarden`**：先停止服务、整体移走并保留现场。
- **不要在未备份时升级**：`install.sh upgrade` 会自动预备份，手工升级也必须先备份。
- **不要把 drill 证书导入生产信任链**：drill 使用本地临时 CA，只验证产品链路。
- **不要依赖 `serve`/agent 业务命令**：当前仍是骨架，生产入口以 release notes 为准。
