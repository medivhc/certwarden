# P40 运维迭代：告警升级文档与演练幂等性

- **分支**：`p40-ops-iter`
- **基线**：`origin/main` @ `5686a3d`（已包含 w43/p30）
- **验收日期**：2026-12-13
- **环境**：Linux 5.15 x86_64；`go1.26.12 linux/amd64`
- **结论**：**通过**。完成告警阈值/升级路径桌面走查、演练脚本幂等性补齐和契约测试补强。

## 1. 桌面走查范围

| 对象 | 检查点 | 结果 |
|---|---|---|
| `docs/alerting.md` §2.4/§2.5 | 默认阶梯、`check --rules-file` 推导、webhook/Prometheus 阈值 | 发现 F1、F2 |
| `docs/RUNBOOK.md` §5.1 | 决策树、L1/L2/L3 判据、升级时限 | 发现 F1 |
| `docs/runbook-alert-escalation.md` §2/§5 | 一页纸阈值表、场景速查 | 发现 F1 |
| `docs/MONITORING.md` §1.1 | Prometheus `tier`/`scenario` 矩阵与抑制 | 发现 F1（边界提示缺失） |
| `deploy/prometheus/certwarden.rules.yaml` | 到期/续期失败规则表达式 | 与 `MONITORING.md` 一致 |
| `internal/renewal/renewal.go` | 续期失败 severity 映射 | 发现 F2 |
| `deploy/drill.sh`、`rotation-drill.sh`、`recovery-drill.sh`、`ops-drill.sh` | 每次运行的目录隔离 | 发现 F3 |
| `deploy/tests/*_contract_test.go` | 上述文档与脚本的锁定 | 补 F1/F3 契约测试 |

## 2. 发现的缺口

### F1（中）升级表把 webhook 阶梯与 Prometheus tier 合并成一套阈值

`RUNBOOK.md` §5.1 和 `runbook-alert-escalation.md` §2 原先各有一张表：

- L2 写“剩余 8–14d；**单次续期失败**”；
- L3 写“剩余 **≤7d**”。

这会把两条通道的边界混在一起：

- webhook 的 `renewal.failed` 在剩余 >7d 时是 L2 `error`，≤7d 才是 L3 `critical`；
- Prometheus 的 `CertwardenRenewalFailureRecent`（6h 内有失败、1h 内无新增）是 **L1**，
  不是 L2；
- Prometheus 的到期 L3 是 **<3d**，而 webhook 阶梯在 **≤7d** 就已升 L3。剩余 3–7 天的
  同一张证书会出现 webhook 已 L3、Prometheus 仍 L2。

**修复**：两张表拆成 `Webhook certificate.expiring` / `Webhook renewal.failed` /
`Prometheus tier` 三列，并在 `alerting.md`、`MONITORING.md` 增加“同一证书两侧等级可能不同”
的提示；决策树中的 `≤7d` 改为 `webhook ≤7d / Prometheus <3d`。新增
`TestAlertEscalationDocsKeepChannelThresholdsSeparate` 防止合并表回归。

### F2（中）续期失败的 7 天边界用向下取整，提前升级为 critical

`notifyFailure` 用 `int(duration.Hours()/24)` 向下取整。剩余 7d12h 的证书得到 `daysLeft=7`，
被判定为 `critical`，而文档约定是“剩余 >7d 为 `error`，≤7d 为 `critical`”。到期规则
`alerts.EvaluateExpiry` 一直使用向上取整，两处口径也不一致。

**修复**：`notifyFailure` 与 `RequestFromAgent` 的剩余天数改为 `math.Ceil`，与到期规则一致；
7d12h → 8 天 `error`，6d23h → 7 天 `critical`。新增
`TestFailedRenewalSeverityRoundsUpPartialDays` 覆盖上下边界。

### F3（中）演练脚本的 UTC 秒级目录在同一秒内会碰撞

四个脚本原先用 `date -u +%Y%m%dT%H%M%SZ` 作为运行目录后缀：

- `drill.sh` → `run-<UTC>`
- `rotation-drill.sh` → `run-<UTC>`
- `recovery-drill.sh` → `seed-<UTC>`/`restored-<UTC>`
- `ops-drill.sh` → 默认 `dist/ops-drill-<UTC>`

CI 重试、cron 补偿或 shell 循环在同一秒启动两次时，会共享目录，违背“复跑不复用上一次
data/worker 状态”的幂等承诺。

**修复**：四个脚本的 `stamp` 追加 `-$$`（PID），目录变为 `run-<UTC>-<pid>` 等；同一秒内的
并发/重试也会得到不同目录。`docs/drill.md`、`RUNBOOK.md`、`deploy/README.md`、`docs/CLI.md`
与脚本 `--help` 同步。新增 `TestDrillScriptsUseCollisionProofRunIDs` 锁定该规则。

运行时验证：用会立即失败的 stub binary 在同一秒并发启动两次 `rotation-drill.sh`，得到两个
不同的 `run-<UTC>-<pid>` 目录（修复前只会有一个）：

```text
run-20261213T101709Z-3876820
run-20261213T101709Z-3876821
```

## 3. 回归测试

```bash
go test ./internal/renewal -run 'FailedRenewalSeverity' -count=1
go test ./deploy/tests -run 'DrillScriptsUseCollisionProofRunIDs|AlertEscalationDocsKeepChannelThresholdsSeparate' -count=1
```

全部 PASS。

## 4. 门禁

| 门禁 | 结果 |
|---|---|
| `gofmt -l .` | 无输出 |
| `go build ./...` | PASS |
| `go vet ./...` | PASS |
| `go test ./... -count=1` | PASS |
| `make docs-consistency` | PASS |
| `deploy/pre-release-check.sh --allow-dirty` | PASS（仅脏树告警） |

## 5. 复现

```bash
export PATH=/usr/local/go/bin:$PATH GOTOOLCHAIN=go1.26.12
cd /tmp/cw-p40

go test ./internal/renewal ./deploy/tests -count=1
make docs-consistency
deploy/pre-release-check.sh --allow-dirty
```

同秒幂等性可静态核对：

```bash
grep -n 'stamp="\$(date -u +%Y%m%dT%H%M%SZ)-\$\$"' \
  deploy/drill.sh deploy/rotation-drill.sh deploy/recovery-drill.sh deploy/ops-drill.sh
```
