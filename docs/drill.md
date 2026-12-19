# 证书演练与轮换验证

本文说明 certwarden 的两层离线演练：

- `warden-server drill`：单证书完整生命周期（签发 → 续期/轮换 → 备份 → 恢复 → 校验）；
- `deploy/rotation-drill.sh`：多 worker 并行轮换演练，模拟证书进入续期窗口后由真实
  renewal scheduler 自动轮换，并产出 JSON/Markdown 报告。

两者都使用进程内临时 CA 和隔离目录，**不需要 root、systemd、DNS、公网 ACME 或网络访问**。
生产环境的真实 ACME/DNS 验收仍需按 [`DEPLOY.md`](DEPLOY.md) §7 在 staging 完成。

## 1. 快速开始

```bash
# 单证书：签发 -> 3 轮续期 -> 备份 -> 恢复 -> 校验
./bin/warden-server drill --renewals 3 --work-dir /var/tmp/cw-drill --keep

# 并行轮换演练：默认 4 worker x 3 轮，报告写入 dist/rotation-<UTC>-<pid>/
make rotation-drill

# 小规模快速验证
deploy/rotation-drill.sh --workers 2 --renewals 2 --report-dir /tmp/cw-rotation

# 全流程 dry-run：真实跑完整 pipeline，但产物写入一次性目录并删除
deploy/rotation-drill.sh --dry-run

# 告警链路 + 轮换风暴 + BenchmarkRotationStorm smoke 的一键演练
make ops-drill

# 告警阈值边界/规则推导/文档对账演练（临时数据目录，无需联网）
make alert-threshold-drill

# 可重复的桌面走查矩阵（quick / --skip-bench / bench-only / 失败路径）
scripts/ops-drill-walkthrough.sh

# 备份归档损坏：截断/位翻转/解压超限被拒绝，坏归档不破坏现有库
make backup-corruption-drill
```

`make ops-drill` 的退出码/报告判据、`--skip-*` 语义、告警阈值与升级路径见
[`RUNBOOK.md` §6.7](RUNBOOK.md#67-演练-sop一键)。`scripts/ops-drill-walkthrough.sh`
将原先人工复跑的矩阵固定下来，执行记录写入
[`acceptance/p30-ops-drill-walkthrough.md`](acceptance/p30-ops-drill-walkthrough.md)。

首次运行会按 `VERSION` 构建 `warden-server`，之后复用同一构建方式。脚本退出码为 `0`
表示全部 worker 和断言通过。

演练脚本是幂等的：`deploy/drill.sh --stage DIR` 每次写入
`DIR/var/lib/certwarden-drill/run-<UTC>-<pid>`，`rotation-drill.sh --work-dir DIR` 每次写入
`DIR/run-<UTC>-<pid>`，`recovery-drill.sh --work-dir DIR` 每次写入
`seed-<UTC>-<pid>`/`restored-<UTC>-<pid>`。目录名带 PID，即使两次运行落在同一 UTC 秒
（CI 重试、cron 补偿、shell 循环）也不会共享目录。用同一目录重跑不会复用上一次的 data、
worker 或半成品证书状态，适合 CI/cron 重试；旧目录保留便于对比失败现场。

## 2. 到期模拟机制

`drill` 不等待真实时间，而是推进 renewal scheduler 的模拟时钟：

1. 初始证书有效期 5 天，续期窗口 `renew_before` 为 30 天，因此签发后立即处于“应续期”状态；
2. 每轮把调度器时钟向前推进 61 天，并先断言当前证书在模拟时间点确实已进入/越过续期窗口；
3. 只有 `scheduler.Tick` + `ProcessDue` 判定到期后才会签发新版本；
4. 新证书的 `NotAfter` 以模拟时间为基准延长 90 天，避免“轮换出一个在模拟时间点已过期”的证书；
5. 每轮断言版本号恰好 +1，并检查续期历史为 `succeeded`。

因此报告中的 `simulated_at` 是最后一轮的模拟时间，`renewed_not_after` 是新证书到期时间，
正常情况下应满足：

```text
initial_not_after < simulated_at < renewed_not_after
```

这同时证明“证书确实到期/进入窗口”和“轮换后的证书在模拟时间点仍然有效”。

## 3. 单证书 drill

```bash
./bin/warden-server drill [--work-dir DIR] [--domain NAME] [--renewals N] \
  [--ca-pool N] [--fail-ca-round N] [--keep] [--json]
```

`--ca-pool N`（默认 1）让每轮续期轮换到下一个本地 CA，用于验证多 CA 轮换路径；
`--fail-ca-round N`（1-based，需 `--ca-pool >= 2`）让该轮的主 CA 模拟一次故障，
断言续期 scheduler 能降级到备用 CA 且仍写入新版本。

步骤固定为：

| 步骤 | 验证内容 |
|---|---|
| `master-key` | 生成或复用 master key |
| `migrate` | 打开 SQLite 并迁移 schema |
| `issue` | 本地 CA 签发初始证书并写入 certrepo |
| `renew` | 通过真实 renewal scheduler 执行 N 轮到期续期 |
| `metrics` | 续期计数与到期时间序列可渲染 |
| `backup` | 一致性备份 DB + 证书 + 加密私钥 |
| `restore` | 恢复到独立目录 |
| `verify` | 校验恢复后的证书、私钥和链 |

`--json` 输出完整报告；不加时按步骤打印进度和最终摘要。失败时命令返回非零，并提示用
`--work-dir DIR --keep` 保留现场。

## 4. 并行轮换演练

```bash
deploy/rotation-drill.sh [--workers N] [--renewals N] [--ca-pool N] \
  [--fail-ca-round N] [--domain-prefix NAME] \
  [--work-dir DIR] [--report-dir DIR] [--keep] [--json] [--dry-run]
```

- 每个 worker 独立执行一次 `warden-server drill --renewals N --ca-pool N`，互不共享数据目录；
- worker 并行运行，任一失败则整体失败；
- 默认 `--ca-pool 2`，并默认在 `min(2, --renewals)` 轮模拟主 CA 故障，覆盖多 CA
  轮换与降级；单 CA 场景可显式传 `--ca-pool 1 --fail-ca-round 0`；
- 默认报告目录为 `dist/rotation-<UTC>-<pid>/`，包含 `rotation-report.json` 与
  `rotation-report.md`；
- `--work-dir DIR` 下每次运行新建 `run-<UTC>-<pid>/`，复跑不会把上一次的 worker 数据/证书版本带进来；
- `--json` 把汇总 JSON 打到 stdout，适合 CI 或后续处理；
- `--keep` 保留自动创建的临时工作目录，便于检查证书版本与私钥加密状态；
- `--dry-run` 仍执行构建、全部 worker、断言和报告生成，但强制使用一次性工作/报告目录，
  结束后删除全部产物；不会写入 `--work-dir`、`--report-dir` 或仓库 `dist/`。

每个 worker 的断言：

| 断言 | 失败示例 |
|---|---|
| drill 报告 `ok: true` | worker 退出非零 |
| 轮换次数等于 `--renewals` | `renewals=1, want 3` |
| 版本号从 `vN` 递增到 `vN+renewals` | `version 1 -> 2, want 4` |
| `NotAfter` 向前移动 | `NotAfter did not move forward` |
| 模拟时间点新证书仍有效 | `simulated clock is not before renewed NotAfter` |
| CA pool 大小与配置一致 | `CA pool=1, want 2` |
| 多 CA 时至少发生一次轮换或降级 | `no CA rotation or fallback recorded across 2 authorities` |
| 指定故障轮的 fallback 次数正确 | `CA fallbacks=0, want 1` |
| 每轮都写入 `privkey.pem.enc` | `encrypted private keys=1, want at least 2` |
| 不出现明文 `privkey.pem` | `plaintext privkey.pem written` |

## 5. 报告字段

汇总 JSON（`rotation-report.json`）主要字段：

| 字段 | 含义 |
|---|---|
| `version` | 被测 `warden-server` 版本 |
| `workers` / `renewals_per_worker` | 并发 worker 数与每 worker 轮换轮数 |
| `ca_pool` / `fail_ca_round` | 每 worker 的 CA 池大小与模拟故障轮 |
| `dry_run` | 是否为一次性全流程演练 |
| `total_rotations` | 所有 worker 实际完成的轮换次数 |
| `expiry_simulated` | 是否所有 worker 都通过到期模拟断言 |
| `ok` | 整体结果 |
| `results[]` | 每个 worker 的版本、CA、时间、状态和失败详情 |
| `results[].ca_pool_size` / `ca_rotations` / `ca_fallbacks` | CA 池、实际轮换次数与降级次数 |
| `results[].simulated_at` | 最后一轮的模拟调度时间 |
| `results[].initial_not_after` / `renewed_not_after` | 初始/最终证书到期时间 |
| `results[].renew_before_hours` | 续期窗口（默认 720h） |
| `results[].detail` | 人类可读摘要或失败原因 |

Markdown 报告（`rotation-report.md`）包含同样的汇总、逐 worker 表格和产物路径，适合贴到
发布记录或 CI artifact。

## 6. 产物与检查

保留工作目录后可直接检查：

```bash
# 每个版本一个目录，私钥必须是加密文件
find "$WORK/data/certs" -maxdepth 3 -type f | sort

# 不应存在明文私钥
find "$WORK" -name privkey.pem

# 查看某证书的版本历史
sqlite3 "$WORK/data/certwarden.db" \
  'select id, current_version, not_after from certificates;'
```

一次成功的轮换应同时满足：

- `certificates.current_version` 等于初始版本 + 轮换轮数；
- 每个版本目录都有 `privkey.pem.enc`，没有 `privkey.pem`；
- `renewals` 表存在对应数量的 `succeeded` 记录；
- 多 CA 场景下 `ca_rotations >= 1`，指定故障轮时 `ca_fallbacks == 1`；
- 汇总报告 `ok: true` 且 `expiry_simulated: true`。

## 7. CI 与发布门禁

CI 在 GA 阶段执行：

```bash
make rotation-drill
make monitoring-integration
make verify-deployment
```

`make ga-acceptance` 会串联上述门禁。轮换报告默认写入 `dist/rotation-*/`，CI 会作为
artifact 上传；本地复跑时建议显式传 `--report-dir`，避免混入旧报告。

## 8. 排障

| 现象 | 先查 | 处理 |
|---|---|---|
| `rotation-drill: FAILED` | `rotation-report.md` 的 worker 行 | 按 `detail` 定位；加 `--keep` 保留产物 |
| `build warden-server` 失败 | Go 版本、`VERSION` | 使用 Go 1.26.x；确认仓库根目录 `VERSION` 可读 |
| `renewals=0, want N` | worker 的 `report.err` | 确认 `--renewals` 传给了 drill，且未被环境变量覆盖 |
| `NotAfter did not move forward` | 本地 CA/时钟 | 检查系统时间；不要手工修改证书文件 |
| `plaintext privkey.pem written` | certrepo 写入路径 | 立即停止发布，按安全问题处理；这是代码回归 |
| `simulated clock ... not before` | drill 内到期模拟逻辑 | 复跑 `go test ./internal/drill -count=1`；附报告提 issue |

演练失败时**不要**用生产数据目录重跑，也不要把本地 CA 签发的证书部署到生产。

## 9. 与其他演练的关系

| 演练 | 入口 | 重点 |
|---|---|---|
| 生命周期 drill | `warden-server drill` | 签发、续期、备份、恢复、校验 |
| 轮换压力 drill | `deploy/rotation-drill.sh` / `make rotation-drill` | 多 worker、多轮版本递增、到期模拟 |
| 恢复演练 | `deploy/recovery-drill.sh` | 备份 → 恢复 → 独立校验 |
| 告警/轮换链路失效 | `RUNBOOK.md` §6.5 | `drill.result` 失败证据、webhook 断连与恢复 |
| 备份归档损坏 | `scripts/drill-backup-corruption.sh` / `make backup-corruption-drill` | 截断/位翻转/超限归档被拒绝、现有 DB 不被破坏（`RUNBOOK.md` §6.8） |
| 告警+轮换风暴一键演练 | `deploy/ops-drill.sh` / `make ops-drill` | 告警链路证据、并行轮换风暴、p26 基准 smoke |
| 告警+轮换月度定时演练 | `certwarden-ops-drill.timer`（`--with-ops-drill-timer`） | 无人值守留证据、失败保留现场（`RUNBOOK.md` §3.3） |
| 部署验证 | `deploy/verify-deployment.sh` | 安装、serve、指标、agent、告警 |
| 真实 ACME | `make pebble-integration` | 本地 Pebble 真实 HTTP-01 签发 |

生产上线前仍需完成 [`DEPLOY.md`](DEPLOY.md) §7 的真实 staging ACME/DNS 验收。

## 10. 定期演练（systemd timer）

`deploy/install.sh install` 会安装 `certwarden-drill.service` / `certwarden-drill.timer`，
默认每周日 05:37 UTC 运行一次已安装二进制的离线生命周期 drill。定时任务只使用
`warden-server drill` 的临时本地 CA 和隔离工作目录，不读取生产数据目录，也不访问公网。

```bash
systemctl list-timers certwarden-drill.timer
systemctl status certwarden-drill.service
journalctl -u certwarden-drill.service -n 100 --no-pager
```

脚本 `deploy/scripts/certwarden-drill.sh`：

- 用 `flock` 防止定时任务与手工演练重叠；
- 每次运行写入 `DRILL_ROOT/run-<UTC>-<pid>/`，报告原子写入 `REPORT_DIR/drill-<UTC>-<pid>.json`；
- 报告 `"ok": true` 且退出码为 0 才算成功，失败时保留现场并以非零退出；
- 成功运行后按 `RETENTION_RUNS`（默认 8）保留最近的报告和运行目录；失败不会清理证据。

环境变量模板见 [`../deploy/examples/drill.env.example`](../deploy/examples/drill.env.example)，
安装后位于 `/etc/certwarden/drill.env`。可调整：

| 变量 | 默认 | 说明 |
|---|---|---|
| `DRILL_ROOT` | `/var/lib/certwarden-drill` | 每次运行的隔离工作目录根路径 |
| `REPORT_DIR` | `$DRILL_ROOT/reports` | JSON 报告目录 |
| `RETENTION_RUNS` | `8` | 保留的成功运行份数 |
| `WARDEN_SERVER_BIN` | `/usr/local/bin/warden-server` | 已安装二进制 |
| `DRILL_DOMAIN` | `drill.certwarden.internal` | 演练域名，绝不能使用生产域名 |
| `LOCK_FILE` | `/run/lock/certwarden-drill.lock` | 互斥锁 |

把 systemd `OnFailure=` 接到告警通道，或让监控检查最新 `drill-*.json` 的修改时间和
`ok` 字段。定时 drill 只证明本机代码路径可用；真实 staging ACME/DNS 验收仍需按
[`DEPLOY.md`](DEPLOY.md) §7 单独执行。

### 10.1 备份损坏演练常态化（cron）

`deploy/scripts/certwarden-backup-corruption-drill.sh` 把发布前的
[`drill-backup-corruption.sh`](../scripts/drill-backup-corruption.sh) 包装成可长期由
cron 驱动的任务。安装器会把底层脚本装到
`/usr/local/sbin/certwarden-backup-corruption.sh`，包装脚本装到
`/usr/local/sbin/certwarden-backup-corruption-drill.sh`，并生成
`/etc/certwarden/backup-corruption.env`。

cron 示例（也可直接使用 [`examples/cron.d/certwarden-backup-corruption`](../deploy/examples/cron.d/certwarden-backup-corruption)）：

```cron
# /etc/cron.d/certwarden-backup-corruption
SHELL=/bin/sh
PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
MAILTO=root

17 4 1 * * root . /etc/certwarden/backup-corruption.env; \
  /usr/local/sbin/certwarden-backup-corruption-drill.sh \
  >>/var/log/certwarden-backup-corruption.log 2>&1 || \
  echo "certwarden-backup-corruption-drill failed; see /var/log/certwarden-backup-corruption.log" >&2
```

包装脚本提供：

- `flock` 防重入，避免 cron 与手工演练重叠；
- `DRILL_TIMEOUT`（默认 1800 秒）硬超时，超时按失败处理；
- 报告原子写入 `REPORT_DIR/backup-corruption-<UTC>-<pid>.json`，stdout 只输出一行
  成功/失败摘要，stderr 保留失败原因与 drill 日志末尾；
- 只有报告含 `"ok": true` 且退出码为 0 才成功；失败保留 `DRILL_ROOT/run-*` 现场并
  以非零退出，便于 cron 的 `MAILTO` 或监控告警接住；
- 成功运行后按 `RETENTION_RUNS`（默认 8）清理旧报告与运行目录。

环境变量模板见
[`../deploy/examples/backup-corruption.env.example`](../deploy/examples/backup-corruption.env.example)。
与生命周期 drill 一样，它只使用本地 CA、隔离目录和一次性归档，不读取生产数据目录，
也不访问公网 ACME。`make backup-corruption-drill-cron` 会在仓库内用临时目录跑一次包装
脚本，验证锁、超时、报告判据与清理逻辑。

### 10.2 每月告警/轮换演练（`certwarden-ops-drill.timer`）

`deploy/install.sh install --with-ops-drill-timer` 会额外安装
`certwarden-ops-drill.service` / `certwarden-ops-drill.timer`，每月 1 日 04:17 UTC
跑一次告警/轮换链 + 轮换风暴（默认 `PROFILE=quick`、`SKIP_BENCH=1`）。该定时器默认
不安装，因为包装脚本 `deploy/scripts/certwarden-ops-drill.sh` 需要一个源码 checkout
来调用 `deploy/ops-drill.sh`。

```bash
systemctl list-timers certwarden-ops-drill.timer
journalctl -u certwarden-ops-drill.service -n 100 --no-pager
jq '{ok,profile,steps}' /var/lib/certwarden-ops-drill/reports/latest/ops-drill.json
```

包装脚本提供：

- `flock` 防重入；
- 每次运行一个 `run-<UTC>-<pid>/` 目录，报告为 `ops-drill.json`；
- 仅当报告 `"ok": true` 且退出码为 0 时更新 `REPORT_DIR/latest` 并按
  `RETENTION_RUNS`（默认 8）清理旧目录；失败保留现场并非零退出；
- `PROFILE` / `SKIP_BENCH` / `WARDEN_SERVER_BIN` / `GO` 均可通过
  `/etc/certwarden/ops-drill.env` 覆盖。

默认使用已安装二进制并跳过基准 smoke，因此不需要 `go` 工具链；启用基准或清空
`WARDEN_SERVER_BIN` 时要保证 `GOCACHE` / `GOMODCACHE` 对服务可写。完整变量说明与
失败处置见 [`RUNBOOK.md` §3.3](RUNBOOK.md)。

---

相关文档：

- [`DEPLOY.md`](DEPLOY.md)：部署、备份恢复、监控告警与上线验收；
- [`E2E-ACCEPTANCE.md`](E2E-ACCEPTANCE.md)：一键端到端验收；
- [`RUNBOOK.md`](RUNBOOK.md)：on-call 巡检与故障演练；
- [`CLI.md`](CLI.md)：`drill` 命令、flag 与 JSON 输出；
- [`GA-ITERATION.md`](GA-ITERATION.md)：GA 门禁与报告。
