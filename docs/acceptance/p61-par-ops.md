# P61 验收：运维/告警阈值文档与基准刷新

- **验收对象**：在 `origin/main` @ `b3d4fa6`（p60-par-release-index 已合入）上补齐并行
  运维线的告警阈值单页对账与可运行演练，并刷新本地控制面基准。
- **分支**：`p61-par-ops`（从 `origin/main` @ `b3d4fa6` 新建）。
- **验收日期**：2026-12-19。
- **结论**：**通过**。新增 [`docs/alert-thresholds.md`](../alert-thresholds.md)，以单页矩阵
  对账 webhook/SMTP、`check --rules-file`、Prometheus 规则与 Alertmanager 路由的阈值、
  等级、抑制与升级时限；新增 `deploy/tests/alert-thresholds.sh` 与
  `make alert-threshold-drill`，可用临时数据目录离线演练 30/14/7/3/1d 边界；新增契约与
  边界测试锁定文档和规则文件；在 [`docs/benchmarks.md`](../benchmarks.md) 记录 2026-12-19
  的 p61 基准复跑。不改生产代码或告警行为。

## 1. 范围与背景

仓库没有单独的 `docs/ROADMAP.md`；本项依据 [`docs/coordinator/00-overview.md`](../coordinator/00-overview.md)
的阶段目标与现有运维文档，补齐值班最常用的阈值对账入口：

1. 到期、续期失败与服务健康阈值分散在 `internal/alerts/rules.go`、
   `deploy/examples/alert-rules.yaml`、`cmd/warden-server/check.go`、
   `deploy/prometheus/certwarden.rules.yaml` 与 `deploy/monitoring/alertmanager.yml`，
   webhook 与 Prometheus 的到期边界不同（webhook ≤7d 升 L3，Prometheus <3d 升 L3），
   `check` 默认 14/3d 而在带 `--rules-file` 时推导为 30/7d。
2. 既有 `make alert-scenarios` / `make alert-selftest` 覆盖投递与规则契约，但缺少
   “边界日证书入库后 `check` 分桶是否正确、规则文件推导与显式覆盖是否按文档生效、
   非法阈值是否拒绝”的可重复演练。
3. 基准文档已有 p20–p53 测量，但当前基线（p60 之后的 Go 1.26.12）需要一次带日期与
   commit 的复跑记录，供容量评审引用。

## 2. 变更

| 文件 | 变更 |
|---|---|
| `docs/alert-thresholds.md` | 新增单页阈值速查：通道/等级/时钟、到期阶梯、`check` 默认与推导/覆盖、Prometheus 到期与续期/服务阈值、Alertmanager 路由与抑制、同步清单与演练命令 |
| `deploy/tests/alert-thresholds.sh` | 新增可执行演练脚本：构建或复用 `warden-server`，验证规则文件检查、空库 `check --rules-file`、非法规则/阈值顺序拒绝、`alert-test --dry-run` payload，并运行边界与契约测试 |
| `cmd/warden-server/check_threshold_drill_test.go` | 新增 `TestP61AlertThresholdDrill`：预置 30/14/7/3/1d 边界证书，核对默认 14/3、规则推导 30/7、显式覆盖，以及 `alerts.EvaluateExpiry` 向上取整与等级映射 |
| `deploy/tests/p61_alert_thresholds_contract_test.go` | 新增 `TestP61AlertThresholdsContract`：锁定规则阶梯、Prometheus 阈值表达式、`check` 默认值、Alertmanager 路由、文档链接、脚本可执行位、Makefile 入口与 CHANGELOG 索引 |
| `Makefile` | 新增 `alert-threshold-drill` 目标并加入 `.PHONY` |
| `README.md`、`docs/alerting.md`、`docs/MONITORING.md`、`docs/RUNBOOK.md`、`docs/runbook-alert-escalation.md`、`docs/drill.md` | 链接阈值速查与 `make alert-threshold-drill`；`alerting.md` §2.5、`MONITORING.md` §1.1、`RUNBOOK.md` §5.1 指向单页矩阵 |
| `docs/benchmarks.md` | 记录 2026-12-19（UTC）基于 `b3d4fa6` 的 p61 基准复跑：控制面、签发/批量续期、告警生命周期、到期对账与 agent 生命周期 |
| `CHANGELOG.md` | 记录 p61-par-ops 运维阈值文档/演练与基准刷新 |

## 3. 演练覆盖

`make alert-threshold-drill` 依次验证：

1. `TestP61AlertThresholdDrill`：默认 14/3、与 `deploy/examples/alert-rules.yaml` 一致的
   推导 30/7、`--warn-days 10 --critical-days 5` 显式覆盖、`--warn-days 3 --critical-days 7`
   被拒绝；`alerts.EvaluateExpiry` 在 30/14/7/1d 边界与 7d12h/6d23h 向上取整、过期钳制
   到 0。
2. Prometheus 规则等级矩阵/指标引用/元数据测试与 `TestP61AlertThresholdsContract`。
3. 临时数据目录 `migrate` 后，`check --rules-file deploy/examples/alert-rules.yaml --json`
   对空库返回 `ok=true` 且 `database` 通过。
4. 非法 `severity` 规则文件与 `--critical-days > --warn-days` 均返回非零，并给出可操作错误。
5. `alert-test --dry-run --scenario expiry` 的 payload 保持 `schema=certwarden.alert/v1`、
   `type=certificate.expiring`、`severity=warning`、`rule=expiring-14d`、`days_left=14`，
   不泄露私钥。

## 4. 验证结果

在 `p61-par-ops` 上使用 Go 1.26.12 执行：

```text
gofmt -l .                                  无输出
go build ./...                              PASS
go vet ./...                                PASS
go test ./... -count=1                      PASS
make alert-threshold-drill                  PASS
make docs-consistency                       PASS
```

定向复现：

```bash
# 使用 Go 1.26.12 工具链
make alert-threshold-drill
go test ./cmd/warden-server -run '^TestP61AlertThresholdDrill$' -count=1 -v
go test ./deploy/tests -run '^TestP61AlertThresholdsContract$' -count=1 -v
go test ./deploy/prometheus -count=1
make docs-consistency
```

## 5. 基准刷新

2026-12-19（UTC 08:46–09:00）在 `origin/main` @ `b3d4fa6` 上使用 Go 1.26.12
复跑 `make bench-issue BENCH_ISSUE_COUNT=5`、`make bench-alerts`、
`make bench-reconcile`、`make bench-agent-lifecycle` 与 `make bench`。共享盘仍有
fsync 抖动（4 KiB fsync 中位 14.56 ms、P95 25.12 ms），[`docs/benchmarks.md`](../benchmarks.md)
的 P61 段落记录中位数、区间和离群值；结论是本地控制面无算法回归，容量建议不变。

## 6. 非目标

- 不改变 `internal/alerts`、`cmd/warden-server/check.go`、Prometheus 规则、Alertmanager
  路由或任何生产行为。
- 不改动版本号、发布流程、数据库 schema、遥测指标或既有告警场景。
- 不将基准纳入 CI；绝对耗时仍依赖宿主磁盘。

## 7. 变更文件

- `docs/alert-thresholds.md`、`docs/benchmarks.md`
- `deploy/tests/alert-thresholds.sh`、`deploy/tests/p61_alert_thresholds_contract_test.go`
- `cmd/warden-server/check_threshold_drill_test.go`
- `Makefile`、`README.md`、`docs/alerting.md`、`docs/MONITORING.md`、`docs/RUNBOOK.md`、
  `docs/runbook-alert-escalation.md`、`docs/drill.md`
- `CHANGELOG.md`、`docs/acceptance/p61-par-ops.md`
