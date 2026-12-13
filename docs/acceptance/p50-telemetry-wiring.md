# P50 验收：telemetry 接线契约与看板告警修正

- **验收对象**：catalog `Wired` 标记的可执行校验、看板发布结果值域，以及 P49 文档中的
  inventory 覆盖语义。
- **分支**：`p50-telemetry-wiring`。
- **基线**：`origin/main` @ `7079045`（已合并 `p49-telemetry-docs`）。
- **验收日期**：2026-12-14。
- **结论**：**通过**。发现并修复 1 个告警值域缺陷（`failed` 永不命中）和 1 处文档表述
  不准确；新增契约测试防止回归。本项不改变生产行为。

## 1. 范围

本次选择“契约测试”迭代，覆盖：

- 把 `internal/telemetry/catalog.go` 的 `Wired` 标记与实际生产调用点绑定。
- 校验 `CertwardenDashboardPublishFailed` 及运维文档使用的看板发布结果值域。
- 澄清 `certwarden_certificates_total{status}` 与
  `certwarden_dashboard_certificates_total{state}` 的零值覆盖行为。
- 同步 `CHANGELOG.md`、`RELEASE-CHECKLIST.md`、GA 发布说明与 `docs/TELEMETRY.md`。

不覆盖：新增生产指标、改变告警阈值、基准复跑、真实 Prometheus 部署。

## 2. 发现与修复

### 2.1 `failed` 值域永不命中

`internal/dashboard/runner.go` 的刷新器只调用 `observe("ok")` 与 `observe("error")`；
但 P49 的规则与文档写成：

```promql
increase(certwarden_dashboard_publish_total{result=~"error|failed"}[1h]) > 0
```

`failed` 不是生产值，表达式虽能匹配 `error`，却掩盖了“文档声称存在第三种结果”的错误。
本次把规则、`MONITORING.md`、`TELEMETRY.md` 统一为 `result="error"`，并新增测试从
`runner.go` 的真实调用点推导允许值，再检查规则选择器中的每个字面量。

### 2.2 `Wired` 标记缺少执行证据

P49 验收报告已把“接线状态目前靠人工维护”列为残留风险。本次新增
`deploy/tests/p50_telemetry_impl_contract_test.go`：

- `productionWiring` 为每个 family 指定一个生产调用点（如 `SetAgentTotal(`、
  `metrics.Middleware(`）。
- 测试拼接 `internal/` 与 `cmd/` 的非测试 Go 源码，**排除 `internal/telemetry` 自身**，
  避免把 setter 定义误当成 serve 调用。
- 对每个 catalog family 断言 `strings.Contains(source, call) == family.Wired`，并检查
  `productionWiring` 没有未知或遗漏的 family。

因此预留的 `distribution_requests_total`、`dns_present_*`、`health_checks_total` 一旦
被生产路径调用，测试会失败并要求同步 `Wired`、文档与规则；反之，已接线指标删除唯一写入
点也会失败。

### 2.3 文档覆盖语义

`certwarden_certificate_expiry_seconds` 与 agent last-seen 使用整族替换；证书状态计数
不是替换，但 `CertificateStatusCounts` 会预置 `active`/`revoked`/`expired` 三个零值，
`dashboard.States` 也会覆盖全部五种状态。`TELEMETRY.md` 现已明确区分“整族替换”和
“每次覆盖全部已知标签值”，避免把两者混为一谈。

## 3. 交付物

| 文件 | 作用 |
| --- | --- |
| `deploy/tests/p50_telemetry_impl_contract_test.go` | `Wired` 标记 ↔ 生产调用点契约 |
| `deploy/prometheus/rules_contract_test.go` | `TestDashboardPublishResultValuesMatchEmitter`：规则值域 ↔ 真实 emitter |
| `deploy/prometheus/certwarden.rules.yaml` | 看板告警改为 `result="error"` |
| `docs/TELEMETRY.md` | 接线检查单加入可执行契约；澄清状态计数覆盖语义 |
| `docs/MONITORING.md` | 场景表同步 `result="error"` |
| `CHANGELOG.md` / `RELEASE-CHECKLIST.md` / `docs/RELEASE-NOTES-GA.md` | 发布记录与验收链接 |

## 4. 门禁证据

```text
gofmt -l .                无输出
go build ./...            PASS
go vet ./...              PASS
go test ./... -count=1    PASS
make docs-consistency     PASS
```

定向测试：

```bash
go test ./deploy/tests -run 'TestP50TelemetryWiringMatchesCatalog' -count=1
go test ./deploy/prometheus -run 'TestDashboardPublishResultValuesMatchEmitter' -count=1
```

## 5. 残留风险

- `Wired` 契约基于源码字符串匹配，只能证明“存在调用点”，不能证明调用频率或运行时是否
  到达；热路径仍需基准与生产采样。
- 值域契约目前只覆盖看板发布结果。`renewals_total`、`orders_total`、`acme_attempts_total`
  等枚举尚未逐个绑定真实 emitter；后续可按同一模式扩展。
- 文档测试仍依赖人工维护表格；新增指标时须同时更新 catalog、`productionWiring`、本页与
  规则，任一遗漏都会在 `go test ./deploy/...` 失败。
