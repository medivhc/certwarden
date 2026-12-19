# P56 验收：预留遥测指标接线（分发 API 与 DNS-01）

- **验收对象**：最后三个标记为“预留”的 telemetry family 的生产调用点接线。
- **对应工作包**：W-10（ACME 客户端 / DNS-01）、W-12（分发 API）。
- **分支**：`p56-ops-iter`（从 `origin/main` @ `23596e0` 创建/变基）。
- **基线**：`origin/main` @ `23596e0`（p55-ops-capacity 之后，含 p39 revert）。
- **验收日期**：2026-12-19。
- **结论**：**通过**。`certwarden_distribution_requests_total`、
  `certwarden_dns_present_total`、`certwarden_dns_present_seconds` 均已有真实生产调用点，
  catalog 中不再有 `Wired=false` 的 family；`CertwardenDNSFailures` 与
  `CertwardenDistributionErrors` 告警从此有样本可依。分发协议、告警阈值、DNS 行为、
  配置格式均未改变。全量 build / vet / test 与文档契约通过。

## 1. 目标与实现

| 指标 | 生产调用点 | 行为 |
|---|---|---|
| `certwarden_distribution_requests_total{code}` | `internal/telemetry.(*Metrics).DistributionMiddleware` 由 `internal/api.AgentAPI.wrapDistributionMetrics` 装配到 `/v1/agent/` 路由 | 记录最终响应码（含认证失败的 401/503 与 handler 5xx）；`/healthz`、`/readyz`、`/metrics` 等非分发端点不进入该 family；在认证包装之后套用，被拒绝的请求也计数 |
| `certwarden_dns_present_total{provider,result}` | `internal/acme.legoDNSProvider.Present`（由 `LegoIssuer.newDNS01Adapter` 注入） | 每次 DNS-01 present 记录 `result="success"` 或 `result="error"`，`provider` 为请求配置的 provider 名称 |
| `certwarden_dns_present_seconds{provider,result}` | 同上 | 记录同一次 present 调用耗时（秒），与计数使用相同标签 |

DNS 指标通过可选接口 `dnsPresentMetrics` 注入：`*telemetry.Metrics` 自动满足，
只实现 `ObserveACMEAttempt`/`ObserveACMFallback` 的既有 ACME-only 测试 hook 仍可构造
issuer，不会因接口扩展而破坏。

catalog 的 `Wired` 在 `internal/telemetry/catalog.go` 中翻为 `true`；
`deploy/tests/p50_telemetry_impl_contract_test.go` 的 `productionWiring` 将
`certwarden_distribution_requests_total` 的证明调用点登记为
`DistributionMiddleware(`（与 HTTP family 通过 `metrics.Middleware(` 证明的方式一致）。

## 2. 非目标（保持不变）

- 分发协议、token 鉴权逻辑、agent 拉取/上报行为。
- DNS provider 实现、challenge 流程、传播超时与清理行为。
- Prometheus 告警阈值与规则表达式（既有规则只是开始收到真实样本）。
- 配置 schema、`/metrics` 输出格式、catalog 中已有名称/类型/HELP/标签。
- 不新增指标；不将 `/healthz`、`/readyz`、`/metrics` 计入分发请求指标。

## 3. TDD 过程

先补测试，再实现：

1. `internal/telemetry/telemetry_test.go`：
   `TestDistributionMiddlewareRecordsResponseCode` 锁定响应码标签、隐式 200 以及
   nil registry 安全。
2. `internal/api/distribution_metrics_test.go`：
   `TestDistributionRoutesFeedDistributionMetrics` 验证 `/v1/agent/certificates` 与
   `/v1/agent/enroll` 计入 `code="503"`，而 `/healthz`、`/readyz`、`/metrics` 不泄漏到
   分发指标。
3. `internal/acme/challenge_test.go`：
   `TestLegoDNSProviderPresentRecordsMetrics` 验证成功/失败样本的 provider、result 与
   非负耗时；`TestNewDNS01AdapterAttachesMetricsHook` 验证 `Config.Metrics` 的 DNS 类型
   断言与 ACME-only hook 兼容。
4. `deploy/tests/p56_reserved_metrics_contract_test.go`：锁定 catalog 无预留 family、
   生产调用点存在、`docs/TELEMETRY.md` 无 `⏳ 预留`、`deploy/prometheus/README.md`
   不再标记待接线。

## 4. 验证结果

```text
gofmt -l .                无输出
go build ./...            PASS
go vet ./...              PASS
go test ./... -count=1    PASS
make docs-consistency     PASS
```

新增/更新的关键测试：

- `telemetry.TestDistributionMiddlewareRecordsResponseCode`
- `api.TestDistributionRoutesFeedDistributionMetrics`
- `acme.TestLegoDNSProviderPresentRecordsMetrics`
- `acme.TestNewDNS01AdapterAttachesMetricsHook`
- `tests.TestP56ReservedMetricsFullyWired`
- `deploy/prometheus.TestTelemetryMatchesRuleSchema`（既有，三个 family 的 schema 对账）
- `tests.TestP49TelemetryCatalogCoverage` / `TestP50TelemetryWiringMatchesCatalog`
  （既有，文档与生产调用点契约）

## 5. 变更文件

- `internal/telemetry/telemetry.go`、`internal/telemetry/telemetry_test.go`、
  `internal/telemetry/catalog.go`
- `internal/api/routes.go`、`internal/api/agent.go`、
  `internal/api/distribution_metrics_test.go`
- `internal/acme/challenge.go`、`internal/acme/lego.go`、
  `internal/acme/challenge_test.go`
- `deploy/tests/p50_telemetry_impl_contract_test.go`、
  `deploy/tests/p56_reserved_metrics_contract_test.go`
- `docs/TELEMETRY.md`、`docs/MONITORING.md`、`deploy/prometheus/README.md`、
  `CHANGELOG.md`

## 6. 运维价值

- DNS provider token/zone/传播延迟问题会通过 `CertwardenDNSFailures` 在 15m 窗口内
  暴露，并按 `provider` 标签直接定位到具体 provider。
- 分发 API 5xx 会通过 `CertwardenDistributionErrors` 触发，覆盖认证包装前后的真实响应
  码；同时 `certwarden_distribution_requests_total{code}` 可与 `certwarden_http_*`
  交叉核对分发流量占比。
- `docs/TELEMETRY.md` §7 的“接线检查单”从“预留指标尚未接线”改为“全部 family 已接线”，
  后续新增指标仍受同一 `Wired` 契约与文档测试约束。
