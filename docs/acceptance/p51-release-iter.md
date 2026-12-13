# P51 验收：发布回归与最近迭代记录核对

- **验收对象**：p50 遥测接线（catalog `Wired` 契约、看板发布结果值域）的发布回归，以及
  `CHANGELOG.md` 中 p48-next 至 p50 三个迭代条目的完整性。
- **分支**：`p51-release-iter`。
- **基线**：`origin/main` @ `663e117`（已合并 `p50-telemetry-wiring` 与 `p50-bench-iter`）。
- **验收日期**：2026-12-14。
- **结论**：**通过**。全量门禁绿；看板发布结果枚举与实现一致；补齐 1 条 `Fixed` 与
  1 条 `Changed` 记录。本项不改生产行为。

## 1. 范围

本次覆盖：

- 在最新 `origin/main` 上复跑 `gofmt -l .`、`go build ./...`、`go vet ./...`、
  `go test ./... -count=1` 与 `make docs-consistency`。
- 复核 p50 遥测接线契约：`productionWiring` 与 catalog `Wired` 标记是否一致。
- 复核看板发布结果枚举：`internal/dashboard/runner.go` 实际发出的值是否等于规则与运维
  文档选择的值。
- 核对 `[Unreleased]` 中 p48-next、p49-telemetry-docs、p50-telemetry-wiring 的条目与
  验收链接，补齐缺失的 `### Fixed` / `### Changed` 记录。

不覆盖：新增生产指标、调整告警阈值、重新采集基准数据、真实 Prometheus 部署。

## 2. 回归结果

### 2.1 门禁

```text
gofmt -l .                无输出
go build ./...            PASS
go vet ./...              PASS
go test ./... -count=1    PASS
make docs-consistency     PASS
```

### 2.2 看板发布结果枚举

| 来源 | 值 |
| --- | --- |
| `internal/dashboard/runner.go` 实际调用 | `observe("error")` ×3、`observe("ok")` ×1 |
| `deploy/prometheus/certwarden.rules.yaml` | `increase(certwarden_dashboard_publish_total{result="error"}[1h]) > 0` |
| `docs/MONITORING.md` 场景表 | `certwarden_dashboard_publish_total{result="error"}` |
| `docs/TELEMETRY.md` 告警映射 | `certwarden_dashboard_publish_total{result="error"}` |

一致性由 `TestDashboardPublishResultValuesMatchEmitter` 从 `runner.go` 的真实调用点推导
允许值、`TestTelemetryMatchesRuleSchema` 校验 family/标签契约保证，二者本次均通过。
P49 曾使用的 `result=~"error|failed"` 已移除；`failed` 不是生产值，不会再出现。

### 2.3 接线契约

`TestP50TelemetryWiringMatchesCatalog` 通过：18 个 catalog family 全部登记在
`productionWiring`，已接线 family 在生产代码中存在调用点，预留的
`distribution_requests_total`、`dns_present_total`、`dns_present_seconds`、
`health_checks_total` 未被误标。

## 3. CHANGELOG 补齐

`[Unreleased]` 原有 p48-next、p49-telemetry-docs、p50-telemetry-wiring 三条 `Added`
与 p50-bench-iter 的基准复跑条目。本次补齐：

- `### Fixed`：看板发布告警选择永不命中的 `failed` 结果（p50-telemetry-wiring），
  规则与文档收敛为 `result="error"`，并链接本次回归报告。
- `### Changed`：发布回归与迭代记录核对（p51-release-iter），记录门禁结果与核对范围。
- 收窄 p50-telemetry-wiring 的 `Added` 条目，避免把 `Fixed` 内容重复计入新增。

`deploy/tests/p51_release_iter_contract_test.go` 锁定：每个迭代在正确小节有带
`（分支名）` 的条目、包含关键事实、链接到存在的验收文件；`[Unreleased]` 含
p51-release-iter 的回归条目；本报告包含基线与门禁证据。

## 4. 残留风险

- 回归只证明构建期与测试期一致；线上告警是否命中仍取决于抓取与规则加载，需 Prometheus
  侧 `promtool test rules` 或真实环境验证。
- CHANGELOG 契约按字符串匹配，条目措辞调整时需同步测试；只覆盖最近三个迭代，更早条目
  由既有测试覆盖。
- p50-bench-iter 的基准数据来自共享磁盘主机，绝对值有波动；本次未重跑基准。
