# P55 验收：运维容量与可观测性深化

- **验收对象**：dashboard / health / telemetry 的运维盲区补强。
- **分支**：`p55-ops-capacity`（从 `origin/main` @ `ca564da` 新建）。
- **基线**：`origin/main` @ `ca564da`（已合入 `p54-ops-iter`）。
- **验收日期**：2026-12-14。
- **结论**：**通过**。按 [`docs/ops-capacity.md`](../ops-capacity.md) 的目标清单接通
  readiness 指标、告警生命周期指标和续期耗时/超时观测；只增加观察，不改任务状态机、
  协议/看板 JSON、加密层与生产配置。全量测试与 vet 通过。

## 1. 目标与实现

| 目标 | 实现 | 对外影响 |
|---|---|---|
| readiness 指标接线 | `health.Checker.SetObserver` 在每次 `Check` 后回调聚合状态；`AgentAPI.SetMonitoring` 接到 `certwarden_health_checks_total{status}` | `/readyz` 状态码/JSON 不变，仅新增指标样本 |
| 告警生命周期指标 | inventory 刷新新增 `ListAlerts` / `ListSilences` 投影，输出 `certwarden_alerts_total{status="firing\|acknowledged\|resolved"}` 与 `certwarden_alert_silences_total` | 告警状态机、ack/silence/resolve、webhook 行为不变 |
| 续期耗时/超时 | `certwarden_renewal_duration_seconds{result}`；`renewals_total` 的失败中，`DeadlineExceeded` 或 `net.Error.Timeout()` 记为 `timeout` | 不新增强制超时，不改变重试/退避/状态机 |

配套文档：

- `docs/ops-capacity.md`：盲区盘点、目标、非目标、TDD 计划。
- `docs/TELEMETRY.md` §2/§2.1/§3.3/§3.4/§7：新指标、标签值、投影语义、预留清单。
- `docs/MONITORING.md` §2/§1.2：告警/续期查询与容量观察说明。
- `docs/DASHBOARD.md` §5：明确告警不进入 `status.json`，改用指标 + CLI。
- `docs/RUNBOOK.md` §4：补充刷新频率与 `timeout` 结果。

## 2. 非目标（保持不变）

- `pkg/protocol.Snapshot` / 看板 `status.json` 字段与页面布局。
- `/readyz` 的检查项、成功/失败判定与超时。
- 续期状态机、重试退避、并发度、ACME/DNS 客户端超时配置。
- 加密层、master key、token 签名、分发协议。
- 既有 Prometheus 告警阈值；本次不新增告警规则。
- distribution/DNS 预留指标的接线（需要独立调用点审计）。

## 3. TDD 过程

先补失败测试，再实现：

1. `internal/health/observer_test.go`：先因 `SetObserver` 不存在失败；实现后验证
   ready/not_ready 回调、observer panic 隔离。
2. `internal/api/health_metrics_test.go`：先因 `/readyz` 无 `health_checks_total` 样本失败；
   实现后验证 200/503 分别计数。
3. `internal/telemetry/ops_capacity_test.go`：先因新方法不存在失败；实现后锁定 HELP/TYPE、
   label 与 gauge 覆盖语义。
4. `internal/inventory/alert_metrics_test.go`：先因 `Summary.Alerts/Silences` 与接口方法缺失
   失败；实现后验证三态计数、silence 数与投影失败时 fail-closed。
5. `internal/renewal/timeout_metrics_test.go`：先因 `renewalOutcome` 与 duration 接口缺失
   失败；实现后验证 timeout/net.Error/普通失败/成功/关机分类。
6. `deploy/tests/p55_ops_capacity_contract_test.go`：锁定目标清单、文档表格、`Wired` 标记。

## 4. 验证结果

```text
gofmt -l .                无输出
go build ./...            PASS
go vet ./...              PASS
go test ./... -count=1    PASS
make docs-consistency     PASS
```

新增/更新的关键测试：

- `health.TestCheckerObserverReceivesAggregateStatus`
- `health.TestCheckerObserverPanicDoesNotBreakReadiness`
- `api.TestReadyzFeedsHealthMetrics`
- `telemetry.TestOpsCapacityMetrics`
- `inventory.TestRefreshProjectsAlertLifecycle`
- `inventory.TestRefreshFailsWhenAlertProjectionFails`
- `renewal.TestRenewalTimeoutIsClassifiedAndTimed`
- `renewal.TestRenewalDeadlineExceededIsTimeout`
- `renewal.TestRenewalSuccessRecordsDuration`
- `renewal.TestRenewalOutcomeIgnoresShutdown`
- `tests.TestP55OpsCapacityContract`
- `deploy/prometheus.TestTelemetryMatchesRuleSchema`（新增三个 family 的渲染与 schema 对账）

## 5. 变更文件

- `internal/health/health.go`、`internal/health/observer_test.go`
- `internal/api/agent.go`、`internal/api/health_metrics_test.go`
- `internal/telemetry/telemetry.go`、`internal/telemetry/catalog.go`、
  `internal/telemetry/ops_capacity_test.go`
- `internal/inventory/inventory.go`、`internal/inventory/inventory_test.go`、
  `internal/inventory/alert_metrics_test.go`
- `internal/renewal/renewal.go`、`internal/renewal/timeout_metrics_test.go`
- `cmd/warden-server/serve.go`（inventory 日志字段）
- `deploy/prometheus/rules_contract_test.go`、
  `deploy/tests/p50_telemetry_impl_contract_test.go`、
  `deploy/tests/p55_ops_capacity_contract_test.go`
- `docs/ops-capacity.md`、`docs/TELEMETRY.md`、`docs/MONITORING.md`、
  `docs/DASHBOARD.md`、`docs/RUNBOOK.md`、`CHANGELOG.md`

## 6. 运维价值

- 可以直接对 readiness 抖动告警，不再依赖 5xx 比例间接推断。
- 可以看到 firing/acknowledged/resolved 告警积压与生效 silence 数，值班交接有量化依据。
- 续期变慢和客户端超时从 `failed` 中分离，容量分析不再只看扫描耗时；超时样本会保留
  最近一次耗时，便于定位 CA/网络尾延迟。
- 看板协议保持稳定，新增观察全部走 `/metrics`，不影响 agent 与页面升级。
