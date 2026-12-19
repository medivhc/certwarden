# certwarden 运维 RUNBOOK

> 一页式 on-call 速查与可复现故障演练。命令以当前仓库 CLI 为准；部署细节见 [`DEPLOY.md`](DEPLOY.md)，发布包与升级回滚见 [`RELEASE.md`](RELEASE.md)，完整 flag 见 [`CLI.md`](CLI.md)，监控信号见 [`MONITORING.md`](MONITORING.md)。
>
> `serve` 已实现 agent 注册/分发 API 与本地 admin socket；配置 `acme.cas` 后会注册 ACME 账户并运行订单/续期 worker。生产入口相关章节仍带 **staging/接线后** 标记。`drill`、`dashboard`、`alert-test`、`verify`、`restore-drill`、`make pebble-integration` 和本文的测试命令现在就可以离线或在本机执行；`dashboard` 与 `/metrics` 的对账见 §4.1，每周生命周期演练见 §3.1。

## 0. 先确认版本与状态

```bash
command -v warden-server && warden-server version
command -v warden-agent  && warden-agent version
systemctl status certwarden-server --no-pager
journalctl -u certwarden-server -n 200 --no-pager
```

`warden-agent run/once/enroll/doctor/status/sync` 已接通注册/分发链路；`serve` 已提供注册、令牌、分发与 admin socket，并在配置 `acme.cas` 后运行 ACME 订单与续期调度。生产上线仍以 release notes 与 staging 验收为准。

## 1. 发布、安装、升级、回滚

```bash
# 发布前自检（源码仓库内；无 root、无公网 ACME）
deploy/pre-release-check.sh

# 生成版本化产物并校验
make release VERSION=v1.2.3
make release-verify VERSION=v1.2.3

# 查看构建元数据
cd dist && cat MANIFEST.json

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

升级顺序是 **server → canary agent → 全量 agent**；`install.sh rollback` 只覆盖服务端，agent 用旧二进制
重装回滚。回滚不会回退数据库 schema；不兼容迁移后用升级前备份执行 `warden-server restore --force`。
完整检查单、分批升级与回滚决策见 [`RELEASE.md`](RELEASE.md) §5/§6。

## 2. 日常巡检

```bash
# 安装资产 + 数据层
sudo deploy/install.sh doctor

# 巡检第一屏：数据库、到期分级、续期异常、agent 失联、磁盘
sudo warden-server check --data-dir /var/lib/certwarden

# 数据库/证书/私钥/链/有效期
sudo warden-server verify \
  --data-dir /var/lib/certwarden \
  --master-key /etc/certwarden/master.key

# 备份目录与最新归档
ls -lh /var/backups/certwarden | tail
```

`check` 是只读的 on-call 巡检：不要求 master key 或运行中的 `serve`，[FAIL] 退出非零，
[WARN] 仅提示。默认使用与 Prometheus 规则一致的 14 天/3 天到期窗口和 15 分钟 agent 失联窗口；
需要机器可读输出时加 `--json`。如果服务端已经用 `alerts.rules_file` 配置了告警分级，可让巡检
复用同一套阈值（默认阶梯会推导为 30 天 WARN / 7 天 FAIL）：

```bash
sudo warden-server check --data-dir /var/lib/certwarden \
  --rules-file /etc/certwarden/alert-rules.yaml
# 仍可按单次演练覆盖某个档位
sudo warden-server check --warn-days 30 --critical-days 7
```

完整 flag 与 JSON 结构见 [`CLI.md`](CLI.md) §11。

建议频率：

- 每日：备份 timer 成功、`check` 无 FAIL、`doctor` 无 FAIL、磁盘余量；看板 `generated_at` 在 2×refresh_interval 内，summary 与 `certwarden_dashboard_certificates_total` 抽检一致；
- 每周：`verify`、`/metrics` 关键序列、续期失败/到期告警、活跃证书规模与扫描耗时（§7）；`certwarden-drill.timer` 最近一次报告 `"ok": true`（§3.1）；
- 每月：`make ops-regression`，复核告警生命周期、telemetry 契约与告警/轮换演练（§3.2）；
- 每季度：真实备份的 `restore-drill`、发布包升级/回滚演练、容量基准复测（§7）。

审计归档与保留策略可用 `make audit-drill` 在隔离数据目录中复跑：真实 `warden-server audit`
的过滤/边界、JSONL 导出校验和与原子替换、`prune` 干跑/`--apply` 删除范围、非法参数护栏，
不接触生产数据库；报告写入 `dist/audit-drill-<UTC>/audit-drill.{json,md}`（见
[`CLI.md` §10](CLI.md#10-审计日志audit)）。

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

### 3.1 每周生命周期演练（`certwarden-drill.timer`）

`install.sh install` 会安装 `certwarden-drill.service` / `certwarden-drill.timer`，默认每周日
05:37 UTC 用已安装二进制跑一次离线 `issue → renew → backup → restore → verify`。它使用
临时本地 CA 和隔离目录，**不读取生产数据目录、不访问公网 ACME/DNS**，与 §3 的
`restore-drill`（验证真实生产备份）互补。

```bash
systemctl list-timers certwarden-drill.timer
systemctl status certwarden-drill.service --no-pager
journalctl -u certwarden-drill.service -n 100 --no-pager

# 最近一次报告（失败时保留现场，不回滚已生成的报告）
ls -1t /var/lib/certwarden-drill/reports/drill-*.json | head -1 | xargs -r jq '{ok,domain,steps}'
# 手工补跑（与 timer 使用同一脚本和 env）
sudo systemctl start certwarden-drill.service
```

- env 文件为 `/etc/certwarden/drill.env`（模板 `deploy/examples/drill.env.example`）；
  `DRILL_ROOT`、`REPORT_DIR`、`RETENTION_RUNS`（默认 8）、`WARDEN_SERVER_BIN`、`DRILL_DOMAIN`。
- 成功条件：退出码 0 且报告 `"ok": true`；失败保留运行目录并以非零退出，可接 systemd
  `OnFailure=` 或监控最新报告的 mtime/`ok`。
- 只证明本机二进制和代码路径可用；真实 ACME/DNS staging 验收仍按
  [`DEPLOY.md` §7](DEPLOY.md) 单独执行。产物说明见 [`drill.md` §10](drill.md)。

### 3.2 每月 post-GA 运维回归（`make ops-regression`）

GA 后除每周生命周期演练外，每月（或告警、轮换、telemetry 变更合入后）跑一次组合回归。
一条命令覆盖三个运维面：

| 步骤 | 覆盖 | 关键证据 |
| --- | --- | --- |
| `alert-lifecycle` | 真实 SQLite + HTTP webhook 的 ack/silence/escalation/recovery/repeat/prune | `internal/alerts` 的 `TestLifecycle*` |
| `telemetry-contract` | catalog、Prometheus 规则、p49/p50 文档与接线契约 | `go test ./internal/telemetry ./deploy/prometheus ./deploy/tests` |
| `drill-automation` | 告警/轮换链与轮换风暴；`--bench` 追加基准 smoke | `deploy/ops-drill.sh` 的 `ops-drill.json` |

```bash
# 默认 quick，跳过基准 smoke；报告写入 dist/ops-regression-<UTC>-<pid>/
make ops-regression

# 包含 BenchmarkRotationStorm smoke，或只跑告警 + telemetry
make ops-regression OPS_REGRESSION_FLAGS=--bench
make ops-regression OPS_REGRESSION_FLAGS=--skip-drill
```

产物 `ops-regression.json` / `ops-regression.md` 记录每步命令、耗时、退出码与日志路径；
任一步失败整体非零退出。失败时先看对应 `logs/*.log`，再按 §6 或
[`TELEMETRY.md` §7](TELEMETRY.md) 处理。该命令不读生产数据、不需要 root；真实安装环境的
serve/agent/指标验证仍用 `make verify-deployment`。

- 频率：每月一次；`internal/alerts/*`、`deploy/prometheus/*`、`deploy/ops-drill.sh` 或
  telemetry catalog 变更后追加一次。
- 与 `make ga-acceptance` 的区别：不含 lint/security-scan/安装验证和并行
  `rotation-drill`，适合值班窗口快速复核；发布前仍以 `ga-acceptance` 为准。

### 3.3 每月告警/轮换演练（`certwarden-ops-drill.timer`）

`make ops-regression` 适合值班窗口手工跑；如果希望无人值守地留证据，可让安装器
额外安装一个**可选**的每月定时器（默认不安装）：

```bash
# 需要机器上有源码 checkout（默认 /opt/certwarden），因为要调用 deploy/ops-drill.sh
sudo deploy/install.sh install --domain warden.example.com --with-ops-drill-timer
```

安装内容：

- `certwarden-ops-drill.service` / `certwarden-ops-drill.timer`：每月 1 日
  04:17 UTC（随机延迟 ≤15 分钟）运行一次；
- `/usr/local/sbin/certwarden-ops-drill.sh`：`deploy/ops-drill.sh` 的包装脚本；
- `/etc/certwarden/ops-drill.env`：模板 `deploy/examples/ops-drill.env.example`；
- 报告根目录 `/var/lib/certwarden-ops-drill/reports`。

```bash
systemctl list-timers certwarden-ops-drill.timer
systemctl status certwarden-ops-drill.service --no-pager
journalctl -u certwarden-ops-drill.service -n 100 --no-pager

# 最近一次成功运行（latest 只在报告 ok=true 时更新）
readlink -f /var/lib/certwarden-ops-drill/reports/latest
jq '{ok,profile,steps}' "$(readlink -f /var/lib/certwarden-ops-drill/reports/latest)/ops-drill.json"

# 手工补跑（与 timer 使用同一脚本和 env）
sudo systemctl start certwarden-ops-drill.service
```

包装脚本的行为与 `certwarden-drill.sh` 对齐：`flock` 防重入；每次运行写入独立的
`run-<UTC>-<pid>/`，报告为 `ops-drill.json`；只有 `"ok": true` 且退出码为 0 才更新
`$REPORT_DIR/latest` 并按 `RETENTION_RUNS`（默认 8）清理旧目录，失败保留现场并非零退出。

| 变量 | 默认 | 说明 |
|---|---|---|
| `REPO_DIR` | 安装时的源码路径 | 必须是含 `deploy/ops-drill.sh` 的 checkout |
| `REPORT_DIR` | `/var/lib/certwarden-ops-drill/reports` | 每次运行的报告根目录 |
| `RETENTION_RUNS` | `8` | 保留的运行目录份数 |
| `PROFILE` | `quick` | `quick` 或 `full`；`full` 更慢、覆盖更大 |
| `SKIP_BENCH` | `1` | 默认跳过 `BenchmarkRotationStorm` smoke |
| `WARDEN_SERVER_BIN` | `/usr/local/bin/warden-server` | 已安装二进制；设置后不再现场编译 |
| `GO` | `go` | 需要现场编译或跑基准时使用的工具链 |
| `LOCK_FILE` | `/run/lock/certwarden-ops-drill.lock` | 互斥锁 |

默认组合（已安装二进制 + `SKIP_BENCH=1`）不调用 `go`，因此定时器在
`ProtectHome=true` 的 unit 里也能运行。若把 `SKIP_BENCH` 改为 `0` 或清空
`WARDEN_SERVER_BIN`，服务会现场编译/跑基准，需要保证 `GO` 可用，并把
`GOCACHE` / `GOMODCACHE` 指到服务可读写的目录（unit 的 `ProtectHome=true` 会隐藏
`/root`；可在 `Environment=` 或 env 文件里覆盖）。

- 该定时器只证明“本机二进制 + 告警/轮换链”可用，不替代 §3.2 的人工回归，也不替代
  真实 staging ACME/DNS 验收。
- 失败处置：先看 `run.log` 与 `ops-drill.json` 中的失败步骤；恢复后手工
  `systemctl start` 补跑一次，确认 `latest` 已指向新的成功运行。

## 4. 证书、续期与监控

```bash
# 隔离全链路演练：签发 -> 续期 -> 备份 -> 恢复 -> 校验
warden-server drill

# 一键部署 + 演练
deploy/drill.sh --stage /var/tmp/cw-drill --json

# 续期失败告警自检（--scenario 见 §6）
warden-server alert-test --dry-run
warden-server alert-test --list-scenarios
warden-server alert-test --url https://ntfy.example.com/certwarden \
  --header 'Authorization: Bearer tk_...' --scenario clock-skew
warden-server alert-test --url https://ntfy.example.com/certwarden \
  --scenario renewal-storm --repeat 20 --concurrency 4

# Prometheus 规则
promtool check rules deploy/prometheus/certwarden.rules.yaml

# 三级告警矩阵 + payload + 本地投递自测（无需 root）
make alert-selftest
```

`/metrics` 抓取与告警规则见 [`../deploy/prometheus/README.md`](../deploy/prometheus/README.md)。配置 `acme.cas` 后，订单/ACME/DNS/续期指标由真实 worker 产生；未配置时只有分发/健康指标。`serve` 按 `dashboard.refresh_interval` 从 SQLite 刷新 `certwarden_certificates_total{status}`、`certwarden_certificate_expiry_seconds`、`certwarden_dashboard_certificates_total{state}`、`certwarden_dashboard_drift_total`、`certwarden_alerts_total{status}` 和 `certwarden_alert_silences_total`；续期调度器每次扫描后更新 `certwarden_scheduler_tick_seconds`，每次续期后更新 `certwarden_renewals_total{result}` 与 `certwarden_renewal_duration_seconds{result}`（`result` 含 `timeout`）。每次 `/readyz` 探针计入 `certwarden_health_checks_total{status}`。配置 `dashboard.enabled` 后由 serve 周期性发布看板，`certwarden_dashboard_publish_total{result}` 记录成功/失败。续期调度器的 `certwarden_renewals_total` 和 drill 的到期序列已验证。容量信号与阈值见 §7。

### 4.1 到期看板与 telemetry 对账

`make dashboard-drill` 可在隔离 SQLite 数据目录中复跑看板 `--json`/`--out` 发布、
`status.json` 对账、阈值重分类与护栏失败闭合，不接触生产目录；演练细节见
[`DASHBOARD.md`](DASHBOARD.md) §3.1。

看板 `status.json` 与 `/metrics` 必须讲同一件事：两者都使用 `dashboard.Evaluate` 和同一组
`dashboard.thresholds`（默认 30d/7d），并在同一 `dashboard.refresh_interval` 内刷新。
页面状态优先级为 `revoked > expired > critical > warning > ok`；`days_left` 向上取整，
过期归零；已吊销证书不进入 `/metrics` 的到期序列。

```bash
DASHBOARD_DIR=${DASHBOARD_DIR:-/var/lib/certwarden/dashboard}

# 页面 summary
jq '.summary' "$DASHBOARD_DIR/status.json"

# telemetry 同一时刻的派生状态与漂移
curl -fsS http://127.0.0.1:8443/metrics \
  | grep -E 'certwarden_dashboard_(certificates|drift)_total'

# 逐证书：页面 days_left vs 指标秒数/86400（注意 day 向上取整）
jq -r '.certificates[] | "\(.primary_domain)\t\(.state)\t\(.days_left)"' \
  "$DASHBOARD_DIR/status.json"
curl -fsS http://127.0.0.1:8443/metrics \
  | awk '/^certwarden_certificate_expiry_seconds/ {
      d=$0; sub(/^.*domain="/,"",d); sub(/".*$/,"",d);
      printf "%s\t%.1f\n", d, $NF/86400
    }'

# agent 生命周期：状态计数与最久未上报（revoked 不计入 last-seen）
curl -fsS http://127.0.0.1:8443/metrics \
  | grep -E 'certwarden_agents_total|certwarden_agent_last_seen_seconds'
```

判读：

- `sum by (state) (certwarden_dashboard_certificates_total)` 应等于页面 summary 的
  ok/warning/critical/expired/revoked；注意两次采集可能跨一个 refresh 周期。
- 页面 `days_left = ceil(expiry_seconds/86400)`；小于 1 天的差异来自取整，不是漂移。
- 已吊销证书只出现在页面的 revoked 计数中，不应出现在 `certwarden_certificate_expiry_seconds`。
- 页面 `summary.drift` 应等于 `certwarden_dashboard_drift_total`；逐 agent 明细看
  `certificates[].agents[].drift`。
- `certwarden_agents_total{status}` 应与看板 `agents` 列表中的 active/revoked 数一致；
  `time() - certwarden_agent_last_seen_seconds` 是失联时长，已吊销 agent 只出现在
  `status="revoked"` 计数中，不应触发 `CertwardenAgentStale`。
- 多 SAN 证书的到期序列只覆盖主域名，其余域名以页面 `names` 为准。
- 持续不一致时先确认 `dashboard.enabled`、`dashboard.thresholds` 与两次采集时间；
  代码路径由 `internal/inventory` 的对账测试锁定。

发布面排查：

```bash
# 立即重建并返回本次 Snapshot
curl --unix-socket /run/certwarden/admin.sock -sS -X POST \
  http://localhost/v1/admin/dashboard/publish | jq '.summary'

journalctl -u certwarden-server -n 100 --no-pager | grep -i dashboard
```

`certwarden_dashboard_publish_total{result="error"}` 增长或 `status.json` 的 `generated_at`
超过 2×`refresh_interval` 时，检查发布目录权限/磁盘、`nexus-page-dir` 的 `anchor` 与
`commit_command` 超时；发布失败不影响发证。页面包含域名和 agent 名称（不含私钥），
发布目录按 [`DEPLOY.md` §6.3](DEPLOY.md) 限制访问权限。

## 5. 故障速查

| 现象 | 先看 | 处理 |
|---|---|---|
| 服务无法启动 | `systemctl status`、`journalctl -u certwarden-server` | 端口、配置、master key 权限、DB 锁 |
| `verify` 失败 | `warden-server verify --json` | 按证书/私钥/链错误定位；必要时恢复备份 |
| 恢复失败 | `restore-drill --json` 报告 | 校验和、master key、磁盘空间；不要覆盖现场 |
| 证书即将到期 | 到期指标、续期日志 | 检查 ACME/DNS 凭据、出站网络、rate limit |
| CA 断连/超时 | `renewal.failed`、`issue: ... dial/timeout` | 出站 443、DNS、代理、CA 状态页；见 §6.1 |
| 磁盘满 | `doctor` 磁盘检查、`df -h`、`no space left on device` | 清理旧备份/日志；先扩容再迁移；见 §6.2 |
| 时钟偏移 | `badNonce`、`JWS`、证书 NotBefore/NotAfter、`timedatectl` | 恢复 NTP，重试续期；见 §6.3 |
| 续期风暴/CA 429 | `CertwardenRenewalFailureRepeated`、429、到期队列 | 停止手工重排，检查 jitter/backoff/限流；见 §6.4 |
| agent 失联 | agent 日志、token、网络 | 节点出站 HTTPS、token 轮换、`/readyz` |
| 看板未更新/发布失败 | `certwarden_dashboard_publish_total{result="error"}`、`status.json` mtime、serve 日志 | 检查发布目录权限/磁盘、`nexus-page-dir` anchor 与 `commit_command` 超时；见 §4.1 |
| 看板与 `/metrics` 计数不一致 | 页面 `summary`、`certwarden_dashboard_certificates_total`、`certwarden_dashboard_drift_total` | 先跨一个 refresh_interval 复核；持续不一致时核对 `dashboard.thresholds` 与采集时间；见 §4.1 |
| 到期指标缺失 | `certwarden_certificate_expiry_seconds` 序列、`dashboard.enabled` | 确认 serve 正常、证书非 revoked；多 SAN 只暴露主域名 |
| 证书规模接近上限/扫描变慢 | `certwarden_certificates_total`、`certwarden_scheduler_tick_seconds` | 按 §7 复测扫描/磁盘；达到 100k 前分片 |
| `doctor` FAIL | `[FAIL]` 行 | 逐项修复权限、配置、备份时效或磁盘 |
| 收到到期/续期/服务告警 | 告警类型、severity/tier、证书或 `renewal_id` | 按 §5.1 决策树 ack/silence/升级/恢复 |

### 5.1 告警处置与升级决策树（ack / silence / recovery）

> 可打印的独立版本见 [`runbook-alert-escalation.md`](runbook-alert-escalation.md)；本节是速查版，
> 两者必须同步修改。

本节是值班第一屏：收到 `certificate.expiring`、`renewal.failed`、Prometheus/Alertmanager
告警或 `on-call` 呼叫后，按下面的顺序判断。阈值矩阵见
[`alerting.md` §2.5](alerting.md#25-阈值与升级路径)（单页对账表见
[`alert-thresholds.md`](alert-thresholds.md)，可用 `make alert-threshold-drill` 验证；
`alerts ack`/`silence`/转义 key `resolve` 的命令契约可用 `make alert-escalation-drill`
在隔离数据目录演练），具体故障步骤见 §6；这里只回答“先做什么、什么时候升级、什么时候不要动”。

```text
收到告警
  │
  ├─ 1. 确认通道与等级（不要只看标题）
  │     webhook: type + severity（info/warning/critical）
  │     Prometheus: tier=L1/L2/L3，并检查同一 scenario 是否已有 L3
  │     L1 → chat，当班 24h 内确认，12h 重复
  │     L2 → chat + 工单，4h 内处置，未缓解升 L3，4h 重复
  │     L3 → on-call 立即；1h 未恢复升事故指挥官/发布负责人并冻结相关发布，1h 重复
  │
  ├─ 2. 是否已知维护窗口或明确误报？
  │     是 → 精确静默（必须带至少一个过滤条件，禁止静默全部）
  │          warden-server alerts silence --certificate cert_... \
  │            --for 2h --by "$USER" --note 'OPS-42 maintenance'
  │          记录工单和到期时间；静默到期自动失效，恢复通知仍会发
  │     否 → 继续
  │
  ├─ 3. 是否已有人处理同一条记录？
  │     是 → ack 并写备注，避免同级别重复打扰；severity 升级会自动清除 ack
  │          warden-server alerts ack --certificate cert_... \
  │            --by "$USER" --note 'OPS-42 investigating'
  │     否 → ack + 开工单，或直接开始处置
  │
  ├─ 4. 按告警类型进入处置
  │     certificate.expiring → 核对续期计划、ACME/DNS 凭据、出站网络；
  │                             webhook ≤7d / Prometheus <3d，或续期失败按 §6.1/§6.3 处理
  │     renewal.failed       → 用 renewal_id 查日志/CA/DNS/代理；风暴见 §6.4
  │     Prometheus 服务类    → /readyz、5xx、SQLite 锁、磁盘；见 §5/§6
  │
  ├─ 5. 条件消失后验证恢复（不要先 resolve）
  │     serve 的调度 tick 观察到证书离开到期窗口或续期成功，
  │     自动发 certificate.recovered / renewal.recovered 并把状态转为 resolved；
  │     恢复通知不受 ack/silence 影响，用来确认修复真的生效
  │
  └─ 6. 只在确需人工关闭时 resolve
        已知恢复但等不到 tick、演练或重复记录：
        warden-server alerts resolve \
          --key 'certificate.expiring\x00cert_...\x0030d' --reason 'renewed'
        resolve 只改状态、不发恢复通知；条件再次出现会自动 reopen 为 firing
```

**升级判据（与 [`alerting.md` §2.5](alerting.md#25-阈值与升级路径) 一致）**

webhook 与 Prometheus 的阈值**不是同一套**。同一张证书可能 webhook 已升 L3，而 Prometheus
仍在 L2；值班以实际 payload 的 `severity`/`tier` 为准，不要用一侧的等级覆盖另一侧。

| 等级 | Webhook `certificate.expiring` | Webhook `renewal.failed` | Prometheus `tier` | 时限/重复 |
|---|---|---|---|---|
| L1 `info` | 剩余 15–30d（`expiring-30d`） | —（最低为 `error`） | 到期 14–30d；5xx 1%–5%；6h 内有失败但 1h 无新增；容量 ≥50k | 当班 24h 内确认，12h 重复 |
| L2 `warning` | 剩余 8–14d（`expiring-14d`） | 剩余 >7d（`error`） | 到期 3–14d；5xx >5%；1h 内失败且 6h <3 次；10m 尝试量异常放大 | 4h 内处置，4h 重复 |
| L3 `critical` | 剩余 ≤7d（`expiring-7d`/`expiring-1d`） | 剩余 ≤7d（`critical`） | 到期 <3d；服务宕机/readiness 失败；6h 内 ≥3 次失败；临期 24h 无尝试；分发 5xx | on-call 立即，1h 重复 |

特别地：**单次续期失败**在 webhook 通道是 L2 `error`，但在 Prometheus 通道若 1h 内无新增则是
L1 `info`；**到期边界**在 webhook 是 ≤7d 升 L3，在 Prometheus 是 <3d 才升 L3。
`days_left` 按剩余时长向上取整，7d12h 仍算 8 天（webhook `error`），6d23h 才算 7 天
（`critical`）。agent 的 `renew-request` 携带的 `days_left` 只是提示，服务端按证书行重新计算：
健康证书 24h 内只能催一次，只有服务端确认剩余 ≤7d 才允许立即重试。若 `renewal.failed`
payload 缺少 `days_left`/`not_after`，说明证书行本身读取失败；按 `certificate_id` 和
`renewal_id` 排查存储，不要把它当成“无到期风险”。

同一 `scenario` 的 L3 会抑制 L1/L2；webhook 通道没有自动抑制，用 `ack`/`silence` 做人工去重。
Prometheus 与 webhook 是独立通道，同一事故可能两边都响，不要重复开工单。

**走查中确认的步骤偏差（按此修正）**

- `--key` 里的 NUL 分隔符不能靠 `$'...\x00...'` 或 `jq -r .key` 传递：shell 会在第一个 NUL
  处截断，命令最终报 `alerts: alert not found`。用文本 `alerts list` 打印的转义 key
  （`type\x00cert_id\x00rule`）加单引号，或改用 `--certificate/--rule/--type` 过滤器。
- `ack`/`resolve` 只处理未 resolved 记录；对已 resolved 记录重复执行会退出 1，不是状态丢失。
  `ack` 会确认所有命中且未 resolved 的记录。
- `resolve` 不发恢复通知，也不能替代恢复验证；恢复通知只由 `serve` 的 tick 在检测到真实恢复时发。
- `alerts silence` 的 `INFO` 日志在 stderr，`--json` 的 JSON 只在 stdout；解析时只读 stdout。
- 静默是匹配器，可以为未来窗口预建，不要求当前有命中；`unsilence` 未知 id 会退出 1。

## 6. 故障演练手册（可复现）

本节覆盖四类真实故障（**CA 断连、磁盘满、时钟偏移、并发续期风暴**）、告警/轮换链路
失效，以及备份归档损坏（§6.8）。
每个演练都给出：

1. **触发/信号**：生产上如何识别；
2. **可复现步骤**：优先使用离线、隔离目录、本地临时文件系统或 fake CA；
3. **预期输出**：日志、JSON 字段、退出码；
4. **恢复与验证**：如何回到已知良好状态。

约定：

- 所有命令在仓库根目录执行；生产路径用 `/var/lib/certwarden`、`/etc/certwarden`。
- 不要把演练数据写进生产目录；`drill`/`alert-test` 默认不碰生产。
- 每个演练把 stdout/stderr 存到 `drills/fault-<UTC>/`，保留命令、退出码和关键日志。
- 演练脚本可重复执行：`deploy/drill.sh`、`deploy/rotation-drill.sh`、`deploy/recovery-drill.sh`
  每次在 `--stage`/`--work-dir` 下新建 `run-<UTC>-<pid>`/`seed-<UTC>-<pid>` 子目录，不复用
  上一次的 data/worker 状态；目录名带 PID，同一秒内的并发或重试也不会碰撞，适合 CI/cron 重试。
- 真实公网故障（CA 断连、DNS provider 故障）建议先在隔离 VM/容器中排练；离线步骤和本地 Pebble 可随时执行。
- 告警场景与本文一一对应，可先跑 `warden-server alert-test --list-scenarios`。

```text
SCENARIO         TYPE             SEVERITY  DAYS  DESCRIPTION
renewal          renewal.failed   error     5     generic renewal failure for connectivity checks
expiry           certificate.expiring warning   14    tiered expiry warning produced by the alert rule ladder
ca-disconnect    renewal.failed   critical  5     ACME directory/account unreachable; renewal blocked
disk-full        renewal.failed   critical  2     data directory full; issued version cannot be persisted
clock-skew       renewal.failed   error     12    system clock outside the ACME nonce/validity window
renewal-storm    renewal.failed   error     20    many due renewals at once; sequential worker + CA rate limit
```

该表与 `warden-server alert-test --list-scenarios` 的实际输出一致；`make alert-scenarios`
会逐条校验 preset、dry-run payload、12 条并发风暴和不可达 webhook 的失败路径。

所有场景共用 `certwarden.alert/v1` 契约，且 payload 只含证书元数据与截断错误，不含私钥、token 或 DNS 凭据。完整矩阵可用 `make alert-scenarios` 一次验证。

### 6.1 CA 断连

**触发/信号**

- 续期日志出现 `renewal failed`，错误链含 `issue:` 与 `dial tcp`、`connection refused`、`timeout`、`tls` 或 CA 5xx；
- `/metrics` 的 `certwarden_renewals_total{result="failed"}` 增长，随后可能触发 `CertwardenRenewalFailureRepeated`；
- 服务端 webhook 收到 `renewal.failed`；剩余天数 `<= 7d` 时严重度为 `critical`；
- 常见原因：出站 443 被防火墙/代理阻断、CA 维护、DNS 解析失败、系统 CA 证书过期、EAB/账户材料错误。

**A. 离线告警演练（现在可跑）**

```bash
warden-server alert-test --dry-run --scenario ca-disconnect --domain drill.example
```

预期：退出码 `0`，stdout 是单个 JSON（节选）：

```json
{
  "schema": "certwarden.alert/v1",
  "type": "renewal.failed",
  "severity": "critical",
  "title": "CA unreachable: certificate renewal blocked",
  "error": "acme: fetch directory: dial tcp 203.0.113.10:443: connect: connection timed out",
  "days_left": 5
}
```

**B. 真实 issuer 断连（现在可跑）**

```bash
go test ./internal/acme -run TestLegoIssuerFailsWhenCAUnavailable -count=1 -v
```

该测试用 fake ACME 完成账户注册，然后关闭 CA 监听，再发起签发；预期：

```text
=== RUN   TestLegoIssuerFailsWhenCAUnavailable
--- PASS: TestLegoIssuerFailsWhenCAUnavailable
PASS
ok   github.com/medivhc/certwarden/internal/acme
```

失败是**预期行为**：issuer 必须返回错误，续期调度器才能记录 failed、发送 webhook 并安排退避，而不是挂住进程。

**C. Staging 端到端（`serve` 接线后）**

在一次性 staging VM/容器中：

```bash
# 1) 基线：先证明演练前链路正常
deploy/drill.sh --stage /var/tmp/cw-ca-drill --keep

# 2) 把 staging 的 CA 指向一个必然失败的地址
sed -i 's|https://acme-v02.api.letsencrypt.org/directory|https://127.0.0.1:9/directory|' \
  /var/tmp/cw-ca-drill/etc/certwarden/server.yaml

# 3) 重启 staging 服务并触发一次到期续期
sudo systemctl restart certwarden-server   # 或在 staging 前台运行
journalctl -u certwarden-server -f -g 'renewal failed|issue:|alerts: webhook'
```

预期日志（字段顺序可能不同）：

```text
level=WARN msg="renewal failed" cert_id=cert_... renewal_id=ren_... error="issue: acme: fetch directory: ... connection refused"
```

预期调度行为：失败记录写入数据库、webhook 收到 `renewal.failed`、按 `renewal.retry_backoff`
（默认 `15m → 1h → 6h → 24h`）安排下一次重试；**不要手工反复重排**，否则会放大限流和告警风暴。

更接近真实断连的做法（仅限一次性 VM）：

```bash
ca_ip=$(getent ahostsv4 acme-v02.api.letsencrypt.org | awk 'NR==1{print $1}')
sudo nft add table inet cwdrill
sudo nft 'add chain inet cwdrill output { type filter hook output priority 0; }'
sudo nft add rule inet cwdrill output ip daddr "$ca_ip" tcp dport 443 reject with tcp reset
# 触发续期、观察失败与退避；结束后删除整张表
sudo nft delete table inet cwdrill
```

**恢复与验证**

1. 把 `directory_url` 改回原值（或删除 nft 规则）；
2. 重启 staging，等待下一轮续期或按调度器允许的方式触发一次；
3. `warden-server verify --data-dir ... --master-key ...` 退出码 `0`；
4. `/metrics` 的 `certwarden_renewals_total{result="succeeded"}` 增长；
5. 用真实 receiver 再跑一次：

```bash
warden-server alert-test --url https://alerts.example/certwarden \
  --scenario ca-disconnect --header 'Authorization: Bearer <token>'
# 预期：alert-test: webhook delivered
```

若证书已临近过期，先按 [`DEPLOY.md`](DEPLOY.md) §6.2 恢复签发能力，再考虑手工重签；不要把
drill 的本地 CA 证书导入生产信任链。

### 6.2 磁盘满

**触发/信号**

- `warden-server doctor` 磁盘检查 FAIL（可用空间 `< 512 MiB`）或 WARN（`< 2 GiB`）；
  阈值可用 `--disk-min-free`/`--disk-warn-free` 调整，演练时不要改生产默认值；
- 日志含 `no space left on device`、`database or disk is full`、备份/恢复写入失败；
- 续期在 `save version`、备份归档、restore staging 或 SQLite 写入阶段失败；
- `df -h`、`df -i`（inode 耗尽也会表现为“满”）。

**A. 离线告警演练（现在可跑）**

```bash
warden-server alert-test --dry-run --scenario disk-full --domain drill.example
```

预期 JSON 关键字段：

```json
{
  "severity": "critical",
  "title": "storage full: renewal cannot write certificate version",
  "error": "save version: write privkey.pem.enc: no space left on device",
  "days_left": 2
}
```

**B. 真实磁盘满（隔离 tmpfs，无需 root 文件系统）**

```bash
work=$(mktemp -d /var/tmp/cw-disk-drill.XXXXXX)
go build -o "$work/warden-server" ./cmd/warden-server

unshare -rm bash -c '
  root=$1
  mkdir -p "$root/tinyfs"
  mount -t tmpfs -o size=4m tmpfs "$root/tinyfs"
  dd if=/dev/zero of="$root/tinyfs/fill" bs=1M count=4 status=none
  "$root/warden-server" drill --work-dir "$root/tinyfs/work" --keep
  echo "drill exit=$?"
' _ "$work"
```

预期：`drill` 在写入 master key 时失败，命令整体返回非零（进度行走 stderr，报告行走 stdout）：

```text
==> drill: starting offline certificate lifecycle
==> drill: using work directory .../tinyfs/work
  [fail] master-key         0ms
certwarden drill: FAILED
  work dir:   .../tinyfs/work
  data dir:   .../tinyfs/work/data
  ...
  error: master-key: write master key: write .../master.key: no space left on device
error: drill: master-key: write master key: write .../master.key: no space left on device
hint: rerun with --work-dir DIR --keep to inspect the failed step's artifacts
drill exit=1
```

如果内核禁用了非特权 user namespace，改用一次性 VM 中的小 loop 设备：

```bash
sudo truncate -s 64M /var/tmp/cw-small.img
sudo mkfs.ext4 -q /var/tmp/cw-small.img
sudo mkdir -p /mnt/cw-small
sudo mount -o loop /var/tmp/cw-small.img /mnt/cw-small
sudo dd if=/dev/zero of=/mnt/cw-small/fill bs=1M count=64 || true
sudo warden-server drill --work-dir /mnt/cw-small/work --keep   # 预期非零
sudo umount /mnt/cw-small
```

**恢复与验证**

1. 删除演练用的 tmpfs/loop 文件；生产上先扩容或清理**旧备份/轮转日志**，不要删除当前数据目录；
2. 若 SQLite 写入中断，先停服务、保留现场，再用最近一次可验证备份恢复（[`DEPLOY.md`](DEPLOY.md) §4）；
3. 重新执行：

```bash
warden-server doctor --data-dir /var/lib/certwarden \
  --master-key /etc/certwarden/master.key --backup-dir /var/backups/certwarden
deploy/drill.sh
```

预期：`doctor` 无 `[FAIL]`，磁盘项恢复 PASS；`deploy/drill.sh` 输出 `certwarden drill: OK`，步骤包含
`issue`、`renew`、`backup`、`restore`、`verify`、`metrics`。

### 6.3 时钟偏移

**触发/信号**

- ACME 返回 `badNonce`、`JWS`、`unauthorized` 或证书 `NotBefore` 在未来 / `NotAfter` 已过；
- `timedatectl` 显示 `System clock synchronized: no`，或 `chronyc tracking` 的 offset 很大；
- agent 与服务端同时出现 TLS/证书时间错误；备份文件名时间与事件时间不一致；
- 大范围时钟回拨会让已签发证书看起来“尚未生效”，前跳会让证书提前过期。

**A. 离线告警演练（现在可跑）**

```bash
warden-server alert-test --dry-run --scenario clock-skew --domain drill.example
```

预期 JSON 关键字段：

```json
{
  "severity": "error",
  "title": "clock skew rejected by ACME",
  "error": "acme: badNonce: JWS anti-replay nonce is stale (check system clock)",
  "days_left": 12
}
```

**B. Staging 真实时钟偏移（仅限一次性 VM）**

```bash
# 记录基线
timedatectl
chronyc tracking || true

# 停用时间同步并前跳 2 小时（不要在生产宿主机执行）
sudo systemctl stop chronyd systemd-timesyncd 2>/dev/null || true
sudo date -s '+2 hours'
timedatectl show -p NTPSynchronized --value      # 预期：no

# 触发一次续期，观察 ACME nonce/validity 错误与 renewal.failed + 退避
journalctl -u certwarden-server -f -g 'badNonce|JWS|renewal failed|clock'

# 恢复 NTP
sudo timedatectl set-ntp true
sudo chronyc makestep || true
timedatectl show -p NTPSynchronized --value      # 预期：yes
```

预期：续期失败而不是静默成功；日志含 `badNonce`/`JWS`/时间相关错误；webhook 收到
`renewal.failed`；恢复 NTP 后下一次续期成功。

注意：

- 不要在容器里用 `date -s` 试图影响宿主机；容器时间通常是共享的，必须在隔离 VM 或带独立时间命名空间的环境演练。
- 大幅回拨后先恢复时间，再重启服务，避免调度器把大量证书判为“已到期”。
- 服务端和所有 agent 都要检查；只修服务端会留下节点 TLS 失败。

**恢复与验证**

```bash
date -u
timedatectl
warden-server verify --data-dir /var/lib/certwarden \
  --master-key /etc/certwarden/master.key     # 预期退出码 0
```

再触发一次续期，确认 `/metrics` 的 `certwarden_renewals_total{result="succeeded"}` 增长；
用真实 receiver 跑 `alert-test --scenario clock-skew` 确认告警通道仍可用。

### 6.4 并发续期风暴

**触发/信号**

- 大量证书同时进入续期窗口，`CertwardenRenewalFailureRepeated` 或 `CertwardenRenewalFailure` 连续触发；
- 日志出现大量 `renewal failed ... 429`、`rate limited`、CA 超时；
- `ProcessDue` 每次最多取 100 条到期记录，默认按 `renewal.concurrency: 8` 并发执行；
  仍积压时优先查 CA 限流、DNS 传播和磁盘 fsync p99，而不是无限调高并发；
- webhook 队列可能满（`alerts: webhook queue is full`），或接收端被瞬时流量打爆。

**A. 告警风暴演练（现在可跑）**

先起一个本地接收端（或复用 [`DEPLOY.md`](DEPLOY.md) §5.4 的 Python 服务），然后：

```bash
warden-server alert-test --url http://127.0.0.1:18080/hook \
  --scenario renewal-storm --repeat 50 --concurrency 8 \
  --max-retries 0 --timeout 2s --domain drill.example
```

预期 stdout：

```text
alert-test: delivered 50 alerts (scenario=renewal-storm, concurrency=8)
```

接收端应收到 50 条 JSON，`certificate_id` 形如 `cert_alerttest-001` … `cert_alerttest-050`，互不重复；
命令退出码 `0`。`--repeat` 上限 10000；`--concurrency` 大于 `--repeat` 时会收敛到 `--repeat`；
`--dry-run` 只打印一条，不能与批量参数同用。

失败路径（确认不会挂住、错误会传播）：

```bash
warden-server alert-test --url http://127.0.0.1:9/hook \
  --scenario renewal-storm --repeat 5 --concurrency 2 \
  --max-retries 0 --timeout 1s
# 预期：非零退出，stderr 含 alert-test: ... connection refused
```

一次跑完所有 preset 与 12 条并发风暴（CI 同款）：

```bash
make alert-scenarios
# 预期最后一行：alert-scenarios: all alert-test scenarios passed
```

**B. 调度与去重契约（现在可跑）**

```bash
go test ./internal/renewal \
  -run 'TestFailedRenewalSchedulesBackoffRetry|TestFailedRenewalSendsWebhookAlert' -count=1 -v
go test ./internal/alerts \
  -run 'TestConcurrentNotifyDeliversDuplicateOnce|TestQueueFullDoesNotPoisonDedupeWindow|TestMinIntervalBoundaries' -count=1 -v
```

预期全部 `PASS`。这些测试锁定：失败后续期按退避重排、失败会发 webhook、并发重复事件只投递一次、
队列满不会污染去重窗口。

**C. Staging 风暴排练（`serve` 接线后）**

1. 在 staging 造出多张同时到期的证书（缩短有效期或调整 `renewal.before`），不要在生产做；
2. 观察 `certwarden_renewals_total{result="failed"}`、CA 429、日志中的 `renewal_id` 与 `cert_id`；
3. 确认调度器按 `retry_backoff` 退避，而不是所有证书立即重试；
4. 确认 webhook 去重键为 `type + certificate_id`，`min_interval` 内同一证书只告警一次；
5. 不要手工批量重排所有续期；先恢复 CA/网络，再让调度器按 backoff 自然收敛。

**恢复与验证**

- `/metrics` 中成功续期开始增长，失败曲线回落；
- `warden-server verify` 退出码 `0`；
- webhook 接收端无重复告警、队列排空；日志不再出现 `queue is full`；
- 若 CA 已限流，按 CA 文档等待窗口，必要时降低并发/延长 `check_interval`，不要绕过限流。

### 6.5 告警/轮换链路失效

**目标**：分别验证轮换结果的结构化证据（tracekit `drill.result`）和 webhook 告警通道
在故障时不会被静默吞掉，并能按同一份报告恢复。

**触发/信号**

- `warden-server drill` 非零退出，JSON 报告 `ok: false`，某个 `steps[].status` 为 `failed`；
- tracekit 出现 `drill.result`，`level=error`、`kv.ok=false`；成功轮换则为 `level=info`、`kv.ok=true`；
- `alert-test` 非零退出，stderr 含 `connection refused`/`timeout`，而续期、巡检和 drill 不应被阻塞；
- 生产侧对应信号：webhook/Alertmanager 没收到告警，但 trace 文件仍有
  `alert.renewal.failed`/`alert.certificate.expiring`（trace 是独立通道）；或
  `drill.result ok=false` 没有任何通知；
- 如果 stderr 先出现 `tracing: initialize tracekit: mkdir ... permission denied`，
  说明 trace 目录不可写，CLI 会 fail-fast；先修目录权限/磁盘，再重跑。

**A. 轮换终态证据（离线，可随时跑）**

```bash
WORK=$(mktemp -d /tmp/cw-alert-rotation.XXXXXX)
mkdir -p "$WORK/broken" "$WORK/trace-fail" "$WORK/trace-ok"
: > "$WORK/broken/data"          # 用文件占住 data 目录，强制 migrate 失败

CERTWARDEN_TRACE_DIR="$WORK/trace-fail" \
  warden-server drill --work-dir "$WORK/broken" --json \
  > "$WORK/fail.json" 2> "$WORK/fail.err"
# 预期：退出码 1；fail.err 含 migrate: ... not a directory
```

预期证据：

```bash
jq -e '.ok == false' "$WORK/fail.json"
jq -r '.steps[] | select(.status == "failed") | .name' "$WORK/fail.json"   # migrate

jq -c 'select(.event == "drill.result")' "$WORK"/trace-fail/*.ndjson
# {"level":"error",...,"event":"drill.result","kv":{"ok":false,...}}
```

再跑一次完整的 CA 池轮换与降级路径：

```bash
CERTWARDEN_TRACE_DIR="$WORK/trace-ok" \
  warden-server drill --work-dir "$WORK/ok" \
  --renewals 2 --ca-pool 3 --fail-ca-round 2 --json \
  > "$WORK/ok.json" 2> "$WORK/ok.err"
# 预期：退出码 0

jq -e '.ok == true and .renewals == 2 and .ca_pool_size == 3
       and .ca_rotations >= 1 and .ca_fallbacks == 1' "$WORK/ok.json"

# 到期模拟顺序：initial_not_after < simulated_at < renewed_not_after
jq -e '(.initial_not_after | sub("\\.[0-9]+Z$"; "Z") | fromdateiso8601)
       < (.simulated_at | sub("\\.[0-9]+Z$"; "Z") | fromdateiso8601)
   and (.simulated_at | sub("\\.[0-9]+Z$"; "Z") | fromdateiso8601)
       < (.renewed_not_after | sub("\\.[0-9]+Z$"; "Z") | fromdateiso8601)' \
  "$WORK/ok.json"

jq -c 'select(.event == "drill.result")' "$WORK"/trace-ok/*.ndjson
# level=info、kv.ok=true；事件可能带 trunc_kv:true（256 字节 KV 上限），
# CA 池与完整步骤以 ok.json 为准
```

**B. Webhook 通道故障与恢复**

本地接收端（与 [`DEPLOY.md`](DEPLOY.md) §5.4 相同）：

```bash
python3 - <<'PY' &
from http.server import BaseHTTPRequestHandler, HTTPServer
class H(BaseHTTPRequestHandler):
    def do_POST(self):
        n = int(self.headers.get('Content-Length', 0))
        print("Authorization:", self.headers.get('Authorization'), flush=True)
        print(self.rfile.read(n).decode(), flush=True)
        self.send_response(204); self.end_headers()
    def log_message(self, *args):
        pass
HTTPServer(('127.0.0.1', 18080), H).serve_forever()
PY
receiver=$!
sleep 1

warden-server alert-test --url http://127.0.0.1:18080/hook \
  --scenario ca-disconnect --header 'Authorization: Bearer drill' \
  --max-retries 0 --timeout 1s
# 预期：exit 0，alert-test: webhook delivered；接收端打印 JSON 和 Authorization

kill "$receiver"
sleep 1

warden-server alert-test --url http://127.0.0.1:18080/hook \
  --scenario ca-disconnect --max-retries 0 --timeout 1s
# 预期：exit 1，stderr 含 alert-test: ... connection refused
```

注意：`alert-test` 只验证 webhook 通道，本身不写 tracekit；trace 侧的
`alert.renewal.failed` 由真实续期失败产生。两者的独立契约由
`go test ./internal/alerts ./internal/renewal ./internal/drill -count=1` 覆盖。

**恢复与验证**

```bash
# 1. 清掉故障 work dir，换一个目录重跑成功路径，确认 ok=true 且 trace 为 info
rm -rf "$WORK/broken" && mkdir -p "$WORK/broken" "$WORK/trace-recovered"
CERTWARDEN_TRACE_DIR="$WORK/trace-recovered" \
  warden-server drill --work-dir "$WORK/recovered" --renewals 2 --json \
  > "$WORK/recovered.json" 2> "$WORK/recovered.err"
jq -e '.ok == true and .renewed_version == 3' "$WORK/recovered.json"

# 2. 重启/修复接收端后，重发告警并跑完整 scenario 矩阵
#    （接收端脚本同上，端口 18080）
warden-server alert-test --url http://127.0.0.1:18080/hook \
  --scenario renewal --max-retries 0 --timeout 1s
make alert-scenarios

# 3. 生产只读复核：巡检 + 到期/失败事件 + 最近 drill 结果
#    trace 目录以实际 CERTWARDEN_TRACE_DIR 为准，下例假设 /var/lib/certwarden/out
warden-server check --data-dir /var/lib/certwarden
jq -c 'select(.event == "drill.result")' /var/lib/certwarden/out/*.ndjson | tail -1
jq -c 'select(.event == "alert.renewal.failed") | {ts, level, kv}' \
  /var/lib/certwarden/out/*.ndjson | tail -5
```

判据：

- `drill` 成功路径 `exit 0`、`ok=true`、版本从 1 递增到 3、`ca_fallbacks=1`，
  且 trace 最近一条 `drill.result` 为 `info`；
- webhook 恢复后 `alert-test` 回到 `exit 0` / `webhook delivered`，
  `make alert-scenarios` 最后一行含 `all alert-test scenarios passed`；
- 生产 trace 仍有到期/续期失败事件，接收端无重复告警；`check` 无新增 FAIL。

**升级**

- 失败路径在干净 work dir、未修改构建上仍复现：按发布阻断处理；附 `fail.json`、
  `fail.err`、trace 片段和 `go test ./internal/drill -run TestRunEmitsDrillResultTrace -v`
  结果开 issue，不要只贴退出码。
- 只有 webhook 不可达：先修接收端/URL/鉴权/网络；同时保留 tracekit 作为证据通道，
  必要时临时启用 SMTP 或 Prometheus/Alertmanager。**不要**设置 `CERTWARDEN_TRACE=off`
  或把告警 URL 留空来“消除”告警。
- `drill.result` 缺失但 drill 已运行：检查 `CERTWARDEN_TRACE` 是否为 `off`、
  `CERTWARDEN_TRACE_DIR`/`CERTWARDEN_TRACE_PATH` 是否可写、`CERTWARDEN_TRACE_LEVEL`
  是否高于 `error`；trace 目录不可写时 CLI 会直接失败，按 §0 先修权限/磁盘。
- 若 `alert.renewal.failed` 不出现但续期确实失败：检查 `alerts.min_interval` 的
  `type + certificate_id` 冷却窗口和事件级别；冷却不是丢事件，窗口结束后真实失败会再次产生。

### 6.6 演练记录模板

每次演练至少记录：

```text
日期/UTC：
环境（隔离 VM / staging / 生产只读观察）：
演练项：CA 断连 | 磁盘满 | 时钟偏移 | 续期/轮换风暴 | 告警/轮换链路 | 备份归档损坏
触发命令与退出码：
关键日志（renewal_id / cert_id / error）：
告警通道与 payload（scenario / severity / days_left）：
恢复动作与验证命令：
遗留问题/后续工单：
```

### 6.7 演练 SOP（一键）

日常巡检和发布前用一条命令串起告警链路、轮换链路与 p26 轮换风暴，避免每次手工
复制 §6.5 的命令：

```bash
# quick：16 worker x 2 轮轮换风暴 + 200 张 / 16 worker 基准 smoke；
#        热构建约 10–30 秒，冷构建或共享盘可能 30–60 秒以上
make ops-drill

# full：32 worker x 3 轮 + 500 张 / 32 worker 基准 smoke
make ops-drill OPS_DRILL_PROFILE=full

# 只跑其中一段、保留/指定报告目录、机器可读输出
deploy/ops-drill.sh --skip-bench --report-dir /tmp/cw-ops
deploy/ops-drill.sh --skip-alert --skip-rotation --json

# 桌面走查矩阵：quick / --skip-bench / bench-only / 失败路径 + 文档契约，
# 结果写入 docs/acceptance/p30-ops-drill-walkthrough.md
scripts/ops-drill-walkthrough.sh
```

`scripts/ops-drill-walkthrough.sh` 把本节原先需要人工复跑的检查固定成可重复脚本：
默认使用缩小参数（2 worker、1 轮、200 张/16 worker bench smoke）验证报告语义、
`--skip-*` 的 `skipped` 状态、成功/失败现场的保留规则，并校验 §6.5–§6.7、
`drill.md`、`deploy/README.md`、Makefile 与 `--help` 的入口是否仍一致。
它不替代 `make ops-drill` 的正式 quick/full 演练，也不用于容量结论。

`deploy/ops-drill.sh` 只使用隔离临时目录和本地 CA，不需要 root、systemd、DNS、公网
ACME 或网络访问；不会读写生产数据目录。默认三个步骤：

1. **alert-chain**：先制造 `migrate` 失败，断言 `drill` 非零退出、JSON `ok=false`、
   trace 的 `drill.result` 为 `error`/`kv.ok=false`；再跑 3-CA、2 轮、第 2 轮主 CA
   故障的成功路径，断言 `ok=true`、版本 `1 → 3`、`ca_rotations >= 1`、
   `ca_fallbacks == 1`、`initial_not_after < simulated_at < renewed_not_after`，
   且 trace 为 `info`。最后复用同一二进制执行 `deploy/tests/alert-scenarios.sh`：
   所有 `alert-test` preset、12 条并发风暴和不可达 webhook 失败路径。
2. **rotation-storm**：调用 `deploy/rotation-drill.sh`，按 quick/full 配置并行轮换
   （默认 16/32 worker、2/3 轮、3 个 CA、第 2 轮模拟主 CA 故障），断言每个 worker
   版本递增、到期模拟、CA 轮换/降级和报告 `ok=true`。
3. **bench-smoke**：以 `-benchtime=1x -count=1` 跑一次
   `BenchmarkRotationStorm/certs=200/workers=16`（full 为 500/32），确保 p26 风暴基准
   仍可运行；小规模 smoke 不用于容量结论。

> `--workers`/`--renewals`/`--ca-pool`/`--fail-ca-round` 只作用于 rotation-storm；
> `--bench-certs`/`--bench-workers` 只作用于 bench-smoke。alert-chain 固定使用 3 CA、
> 2 轮、第 2 轮主 CA 故障，便于跨环境对比失败/成功证据。bench-smoke 的
> `--bench-certs/--bench-workers` 必须匹配 `BenchmarkRotationStorm` 的四个子用例
> （200/16、500/32、500/64、1000/64）；其他组合会以 `produced no metrics` 失败，
> 这不是数据面回归。

产物默认写入 `dist/ops-drill-<UTC>-<pid>/`：

```text
ops-drill.json / ops-drill.md        # 汇总、逐步状态、配置与耗时
alert/                               # drill 失败/成功 JSON、err、trace、work dir、alert 矩阵日志
rotation/rotation-report.json/.md    # 轮换风暴逐 worker 报告及 stdout/日志
bench-storm.log                      # BenchmarkRotationStorm smoke 输出
```

判据与处置：

- 命令退出码 `0`，`ops-drill.json` 的 `ok=true`；未跳过的步骤均为 `ok`，显式
  `--skip-alert`/`--skip-rotation`/`--skip-bench` 的步骤为 `skipped`（不计为失败）；
- 任一步失败时报告仍会落盘并自动保留 work dir，先看 `ops-drill.md` 的失败步骤和对应
  日志，不要在未清理的目录上反复重跑；成功时如仍需保留现场，加 `--keep` 或用
  `--work-dir` 指定固定目录；
- `alert-chain` 失败优先按 §6.5 的“升级”段处理；`rotation-storm` 失败按
  [`drill.md` §8](drill.md#8-排障) 的 worker 明细定位；`bench-smoke` 失败通常说明
  基准代码/编译回归，不是容量问题；
- 建议在发布前、告警规则或续期/落盘路径变更后、以及每季度各跑一次 quick；
  需要容量对比时再单独跑 `make bench-storm` 并记录磁盘 fsync p99。

**告警阈值与升级路径（演练后对照）**

`ops-drill` 只产生隔离证据，不会触发生产告警；但值班应熟悉真实阈值，演练失败或演练期间
观察到真实告警越线时按同一升级路径处理：

| 主线 | L1 / 早期 | L2 / 降级 | L3 / 立即处置 |
|---|---|---|---|
| 证书到期（webhook） | 剩余 15–30 天，`info`，chat，24h | 剩余 8–14 天，`warning`，值班 4h | 剩余 ≤7 天，`critical`，on-call 立即 |
| 证书到期（Prometheus） | 剩余 14–30 天 | 剩余 3–14 天 | 剩余 <3 天/已过期 |
| 续期失败 | 6h 内有失败但 1h 无新增 | 1h 内单次失败/10m 尝试量异常放大 | 6h 内 ≥3 次/临期但 24h 无尝试 |
| 服务不可用 | 5xx 1%–5% 持续 15m | 5xx >5% 持续 10m/抓取目标消失 | 服务宕机/readiness 失败 5m |

- L1 → 值班 chat，不呼叫，24h 内确认，12h 重复；
- L2 → 值班 chat + 工单，4h 内处理，未缓解升级 L3，4h 重复；
- L3 → on-call 呼叫，立即响应；1h 未恢复升级事故指挥官/发布负责人并冻结发布，1h 重复；
- 同一 `scenario` 的 L3 抑制 L1/L2；webhook 通道没有自动抑制，按
  `type + certificate_id` 和 `min_interval` 去重，不要手工重复告警；
- 升级时附：`ops-drill.json`/最近一条 `drill.result`、`warden-server check --json`、
  `/metrics` 关键序列和 webhook/trace 片段，不要只贴退出码。

完整阈值、告警名和 Alertmanager 路由见 [`alerting.md` §2.5](alerting.md#25-阈值与升级路径)
与 [`MONITORING.md` §1.1](MONITORING.md#11-三级告警升级)。

> benchmark smoke 只验证“能跑”，数字仍受共享盘抖动影响；容量结论以
> [`benchmarks.md`](benchmarks.md) 的中位数和区间为准。

### 6.8 备份归档损坏

**目标**：证明截断、位翻转或解压超限的备份会被拒绝，且坏归档不能覆盖现有数据库；
随后用完好备份恢复并验证。完整步骤、场景矩阵与证据模板见
[`runbook-backup-corruption.md`](runbook-backup-corruption.md)。

**触发/信号**

- `restore`/`restore-drill` 非零退出，错误含 `recovery: read gzip`、
  `manifest checksum`、`unexpected manifest format`、`archive expands beyond`；
- 定时恢复演练 `ok: false`、备份文件大小异常或 `gzip -t` 失败；
- `restore --force` 后旧库没有 `.pre-restore-*`，或恢复目标出现半成品文件但没有
  可用 `certwarden.db`。

**一键离线演练**

```bash
# 本地 CA 种子 + 6 个场景：完好/截断/位翻转/超限/坏归档覆盖/完好归档覆盖
make backup-corruption-drill

# 保留现场与机器可读报告
scripts/drill-backup-corruption.sh --work-dir /var/tmp/cw-backup-corruption --keep --json
```

**判据**

- 退出码 `0`，`report.json` 的 `ok=true`、`scenarios[]` 全部 `pass`；
- 截断/位翻转/超限场景均为非零退出，失败目标目录无 `certwarden.db`；
- 坏归档 `restore --force` 前后现有 `certwarden.db` 的 sha256 不变，且没有
  `.pre-restore-*`；
- 完好归档 `restore --force` 成功，旧库保留为 `certwarden.db.pre-restore-<UTC>`。

**恢复与验证**

1. 先修原因（磁盘满、传输截断、备份任务被 kill、存储损坏），再重新生成备份；
2. 用最近一份通过恢复演练的备份恢复，跑 `warden-server verify` 与 `check --json`；
3. 重跑本演练和定时恢复演练，确认新备份可恢复、坏副本仍被拒绝。

本演练只使用隔离目录与一次性归档，不读写生产数据目录，不需要 root、systemd、
DNS 或公网 ACME。

## 7. 容量与规模

容量基线来自 p20 基准（[`benchmarks.md`](benchmarks.md)）：90 天证书、30 天续期窗口下，
稳态每日续期量约为 `活跃证书数 / 90`。监控告警定义见
[`MONITORING.md`](MONITORING.md) §1.2，规则在 `scenario=capacity` 下独立路由，不参与
证书到期/续期失败/服务不可用三条主线的升级与抑制。

| 活跃证书 | 每日续期量 | 平均续期速率 | 建议 |
|---:|---:|---:|---|
| 10,000 | ~111 | 0.0013/s | 单实例，默认配置足够 |
| 50,000 | ~556 | 0.0064/s | 单实例；进入容量观察，季度复测扫描/内存/fsync |
| 100,000 | ~1,111 | 0.0129/s | 按证书 ID/租户分片为 2+ 实例，或先优化扫描 |
| > 100,000 | > 1,111 | — | 必须分片；SQLite 单写连接是硬瓶颈 |

关键约束：

- **扫描**：50k 证书一次 Tick 扫描分配约 61 MB。默认扫描周期 5 分钟，单次超过
  30 秒（周期 10%）即触发 `CertwardenSchedulerTickSlow`，应先查 SQLite/WAL 与磁盘延迟，
  再考虑分批游标或分片。
- **磁盘**：续期落盘是 fsync 密集型。使用 fsync p99 低的本地 SSD；网络盘或高延迟云盘会把
  单次续期从几十毫秒推到数百毫秒。每证书保留 3 个版本（`GC keep=3`）、每版本 5 个文件，
  50k 证书约 0.75–1.2 GB 证书数据，另加 SQLite、WAL 和备份保留。
- **备份**：按“数据目录 × 2 + 30 天增量”预留；恢复演练需要额外临时空间。
- **突发**：`ProcessDue` 每轮最多 100 条，默认 `renewal.concurrency: 8`，p23 实测
  约 0.9 秒处理完；稳态瓶颈通常是 CA 限流与 DNS 传播，不要为了追吞吐盲目放大
  单库并发（建议不超过 16）。

### 7.1 巡检与告警对照

```bash
# 本地巡检快照（到期分级、续期失败、agent 失联、磁盘）
sudo warden-server check --data-dir /var/lib/certwarden
# 与服务端告警分级共用阈值
sudo warden-server check --data-dir /var/lib/certwarden \
  --rules-file /etc/certwarden/alert-rules.yaml

# 当前活跃证书规模（>=50k 触发 L1，>=100k 触发 L2）
curl -fsS http://127.0.0.1:8443/metrics | grep 'certwarden_certificates_total'

# 最近一次续期扫描耗时（秒）；>30s 持续 10m 触发 L2
curl -fsS http://127.0.0.1:8443/metrics | grep 'certwarden_scheduler_tick_seconds'

# 容量基准复测（在空闲机器上跑，比较中位数而不是单次）
make bench BENCH_COUNT=3
make bench-issue
make bench-rotation
make bench-multica
make bench-storm

# 规则与指标契约
make prometheus-verify
promtool check rules deploy/prometheus/certwarden.rules.yaml
```

`make bench` 覆盖 SQLite、证书校验/加密落盘、并发续期和调度扫描；`make bench-issue`
测量 100 并发签发与 100 张批量续期；`make bench-rotation` 是 fsync 密集的多 CA 轮换基准，
`make bench-multica` 覆盖 1/3/5/8 个 CA 与 250/1000/2000、100/500/1000 张证书的并发轮换，
`make bench-storm` 覆盖 `renewal.concurrency` 8–64、500/1000 张续期风暴与 3-CA 轮换风暴。
后四者默认不在 `make bench` 内。绝对耗时依赖宿主磁盘，复测时记录
机型、文件系统、磁盘利用率与 `fsync` p99，并与 [`benchmarks.md`](benchmarks.md) 的区间对照。
p25 已在 `origin/main` @ `0ff028d` 上复跑并确认 p23 后的量级，见
[`benchmarks.md` §P25](benchmarks.md#p25-规模基准复跑低延迟盘对照)。

### 7.2 升级/扩容前检查单

- [ ] `certwarden_certificates_total{status="active"}` 已确认；接近 50k 时安排季度复测，
      达到 100k 前完成分片设计。
- [ ] `certwarden_scheduler_tick_seconds` 基线 < 30 秒；升级后对比同规模下的峰值。
- [ ] 已确认 `renewal.concurrency`（默认 8，范围 1–64）：CA 限流或磁盘抖动时降到 4/1，
      升级/扩容后再按 `bench-storm` 与生产 tick 逐步恢复。
- [ ] 数据盘为本地 SSD，`df -h` 与 inode 余量满足“证书数据 + SQLite/WAL + 备份 ×2”。
- [ ] 备份 timer 与最新 `restore-drill` 成功，恢复临时空间充足。
- [ ] `doctor`、`check`、`verify` 无 FAIL；Prometheus 已抓取 `certwarden_certificates_total` 与
      `certwarden_scheduler_tick_seconds`，容量告警能实际触发。
- [ ] 扩容或分片在 staging 用接近生产的证书规模验证过扫描耗时与续期吞吐。

### 7.3 分片与优化路径

超过 100k 证书时，优先按 `cert_` 前缀或租户哈希把证书分到多个独立实例（各自 SQLite），
agent 指向所属分片；不要通过提高单库并发来扩容。暂时不能分片时，先降低扫描成本
（把 `ListExpiring` 改为分批游标，需改代码）并把续期突发控制在 CA 限流以内，同时持续观察
`certwarden_scheduler_tick_seconds` 与磁盘 fsync p99。

## 8. 危险操作

- **不要重新生成 master key**：已有数据将无法解密；只从离线备份恢复。
- **不要直接删除 `/var/lib/certwarden`**：先停止服务、整体移走并保留现场。
- **不要在未备份时升级**：`install.sh upgrade` 会自动预备份，手工升级也必须先备份。
- **不要把 drill 证书导入生产信任链**：drill 使用本地临时 CA，只验证产品链路。
- **不要把 `drill`/本地 CA 当作生产签发**：真实 ACME/DNS staging 验收完成前，生产入口以 release notes 为准。
