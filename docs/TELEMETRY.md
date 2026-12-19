# certwarden telemetry 指标清单

本文是 `/metrics` 的运维参考：每个 Prometheus family 的类型、标签、生产者、更新时机与
接线状态，以及生命周期投影、告警映射、基数评估和新增指标检查单。

指标的代码事实来源是
[`internal/telemetry/catalog.go`](../internal/telemetry/catalog.go) 的 `Catalog()`。
`deploy/prometheus` 的契约测试会逐个核对 catalog 与实际 `/metrics` 的 HELP/TYPE/标签，
`deploy/tests` 会核对本页是否覆盖全部 family；新增指标时不要只改一处。

相关文档：

- 告警阈值、路由与 on-call 决策：[`MONITORING.md`](MONITORING.md)
- 看板字段与对账：[`DASHBOARD.md`](DASHBOARD.md)
- 日常巡检与故障处置：[`RUNBOOK.md`](RUNBOOK.md)
- 容量与基准数据：[`benchmarks.md`](benchmarks.md)

## 1. 暴露方式

| 项目 | 说明 |
| --- | --- |
| 路径 | `GET /metrics`（`HEAD` 同路径支持） |
| 格式 | Prometheus text exposition `text/plain; version=0.0.4; charset=utf-8` |
| 缓存 | `Cache-Control: no-store`，每次请求重新渲染 |
| 方法 | 非 `GET`/`HEAD` 返回 `405` 并带 `Allow` |
| 端口 | 与 `serve` 的 HTTPS 监听相同；通常由反向代理或内网抓取 |
| 生命周期 | counter 从进程启动累计；gauge 保留最后一次写入或最近一次整族投影 |
| 顺序 | family 与 label 均排序，输出确定，便于测试与对账 |

`/metrics` 不包含私钥、token 或证书正文；按域名和 agent 名称暴露拓扑信息，生产环境应像
保护其他运维接口一样限制抓取来源。

指标 registry 是仓库内的小型实现（`internal/telemetry`），不依赖 client_golang；新增
指标应继续使用 `Observe*`/`Set*` 方法，避免在业务代码里直接拼 exposition 文本。

## 2. 指标清单

“接线”一列表示当前生产 `serve` 路径是否实际产生样本。p56 起 catalog 中的全部 family
均已接线，不再有预留指标；若将来新增预留 family，它可以安全地出现在规则和看板查询里，
但在对应子系统接线前不会触发告警。

| 指标 | 类型 | 标签 | 生产者 | 更新时机 | 接线 |
| --- | --- | --- | --- | --- | --- |
| `certwarden_acme_attempts_total` | counter | `ca`、`result` | ACME issuer | 每次签发尝试 | ✅ 生产 |
| `certwarden_acme_fallbacks_total` | counter | `from`、`to` | ACME issuer | 每次 CA 回退 | ✅ 生产 |
| `certwarden_agent_last_seen_seconds` | gauge | `agent` | serve inventory | `dashboard.refresh_interval` | ✅ 生产 |
| `certwarden_agents_total` | gauge | `status` | serve inventory | `dashboard.refresh_interval` | ✅ 生产 |
| `certwarden_alert_silences_total` | gauge | — | serve inventory | `dashboard.refresh_interval` | ✅ 生产 |
| `certwarden_alerts_total` | gauge | `status` | serve inventory | `dashboard.refresh_interval` | ✅ 生产 |
| `certwarden_certificate_expiry_seconds` | gauge | `domain` | serve inventory | `dashboard.refresh_interval` | ✅ 生产 |
| `certwarden_certificates_total` | gauge | `status` | serve inventory | `dashboard.refresh_interval` | ✅ 生产 |
| `certwarden_dashboard_certificates_total` | gauge | `state` | serve inventory | `dashboard.refresh_interval` | ✅ 生产 |
| `certwarden_dashboard_drift_total` | gauge | — | serve inventory | `dashboard.refresh_interval` | ✅ 生产 |
| `certwarden_dashboard_publish_total` | counter | `result` | dashboard publisher | 每次发布 | ✅ 生产 |
| `certwarden_distribution_requests_total` | counter | `code` | distribution API | 每次 agent API 请求 | ✅ 生产 |
| `certwarden_dns_present_seconds` | gauge | `provider`、`result` | DNS-01 solver | 每次 challenge | ✅ 生产 |
| `certwarden_dns_present_total` | counter | `provider`、`result` | DNS-01 solver | 每次 challenge | ✅ 生产 |
| `certwarden_health_checks_total` | counter | `status` | readiness endpoint | 每次探针 | ✅ 生产 |
| `certwarden_http_request_duration_seconds` | gauge | `code`、`method` | HTTP middleware | 每次请求 | ✅ 生产 |
| `certwarden_http_requests_total` | counter | `code`、`method` | HTTP middleware | 每次请求 | ✅ 生产 |
| `certwarden_orders_total` | counter | `challenge`、`status` | ACME order worker | 每次订单状态变化 | ✅ 生产 |
| `certwarden_renewal_duration_seconds` | gauge | `result` | renewal scheduler | 每次续期尝试 | ✅ 生产 |
| `certwarden_renewals_total` | counter | `result` | renewal scheduler | 每次续期尝试 | ✅ 生产 |
| `certwarden_scheduler_tick_seconds` | gauge | — | renewal scheduler | 每次调度扫描 | ✅ 生产 |

### 2.1 标签取值

| 指标 | 常见标签值 |
| --- | --- |
| `certwarden_renewals_total` | `succeeded`、`failed`、`timeout` |
| `certwarden_renewal_duration_seconds` | `succeeded`、`failed`、`timeout` |
| `certwarden_alerts_total` | `firing`、`acknowledged`、`resolved` |
| `certwarden_certificates_total` | `active`、`expired`、`revoked` |
| `certwarden_agents_total` | `active`、`revoked` |
| `certwarden_dashboard_certificates_total` | `ok`、`warning`、`critical`、`expired`、`revoked` |
| `certwarden_dashboard_publish_total` | `ok`、`error` |
| `certwarden_acme_attempts_total` | `success`、`retryable_error`、`permanent_error`、`circuit_open` |
| `certwarden_distribution_requests_total` | 三位 HTTP `code`（仅 `/v1/agent/` 分发路由） |
| `certwarden_dns_present_total` / `_seconds` | `result`：`success`、`error`；`provider` 为配置的 DNS provider 名称 |
| `certwarden_http_requests_total` / `_duration_seconds` | HTTP `method` 与三位 `code` |

标签集合是契约的一部分；新增或重命名标签必须同步 catalog、告警规则和本页。

## 3. 生命周期投影

### 3.1 证书

`serve` 按 `dashboard.refresh_interval`（默认 60s）从 SQLite 读取证书，并使用与看板相同的
`dashboard.Evaluate` 生成：

- `certwarden_certificate_expiry_seconds{domain}`：主域名距 `NotAfter` 的秒数。已过期时为
  负值；已吊销证书不产生序列；重复主域名取最早到期的一张。
- `certwarden_certificates_total{status}`：按存储状态统计的逻辑证书数。
- `certwarden_dashboard_certificates_total{state}`：按派生状态统计，状态优先级为
  `revoked > expired > critical > warning > ok`。
- `certwarden_dashboard_drift_total`：至少一个 agent 报告了不同版本或指纹的证书数。

证书到期序列使用整族替换：删除证书或吊销状态变化后，旧 `domain` 标签会在下一次刷新
消失，不会留下永久 firing 的序列。`certwarden_certificates_total` 与
`certwarden_dashboard_certificates_total` 每次刷新都会覆盖全部已知
`status`/`state`（包括零值），因此正常状态迁移也不会留下旧标签。agent last-seen
序列同样使用整族替换。

### 3.2 agent

agent 生命周期与证书在同一次 inventory 刷新中投影：

- `certwarden_agents_total{status}`：`active` 与 `revoked` 两个状态始终输出，空库时为 0。
- `certwarden_agent_last_seen_seconds{agent}`：最后活动时间的 Unix 秒，取以下最大值：
  - agent 行的 `last_seen_at`；
  - 最近一次 `agent_cert_reports` 的 `last_seen_at`（缺失时用 `installed_at`）；
  - agent 注册时间（从未上报时的回退）。

已吊销 agent 只进入 `status="revoked"` 计数，不进入 last-seen 序列；删除或吊销后的标签
随整族替换消失。因此 `time() - certwarden_agent_last_seen_seconds` 只衡量仍在服役的
节点，`CertwardenAgentStale` 不会对主动下线的 agent 持续告警。

`agent` 标签使用 agent 名称；名称为空时回退到 agent ID。名称重复时取更晚的上报时间。

### 3.3 告警生命周期

告警持久化状态与证书/agent 在同一次 inventory 刷新中投影：

- `certwarden_alerts_total{status}`：`firing`、`acknowledged`、`resolved` 三种状态始终输出，
  空库时为 0。ack/silence/resolve 通过 CLI 写入 SQLite 后，下一次刷新即可在 `/metrics`
  看到变化。
- `certwarden_alert_silences_total`：当前生效的 silence 数（`until > now`）。过期的 silence
  不计入。

这些是**告警记录状态**，不是 webhook 投递结果；投递失败仍以 serve 日志和
`tracekit` 事件为准。常用查询：

```promql
sum by (status) (certwarden_alerts_total)
certwarden_alerts_total{status="firing"}
certwarden_alert_silences_total
```

### 3.4 续期耗时与超时

`certwarden_renewal_duration_seconds{result}` 记录最近一次续期尝试的整段墙钟耗时（签发 +
落库 + 失败记账），与 `certwarden_renewals_total{result}` 使用同一组 `result`：

- `succeeded`：成功；
- `failed`：普通失败；
- `timeout`：可判定为超时，即错误链包含 `context.DeadlineExceeded`，或实现
  `net.Error.Timeout()`。客户端/CA 超时不再混入 `failed`，便于单独观察慢签发。

进程关闭（父 context 已取消或已过 deadline）不计入任何结果，保持既有“关机不算证书失败”
语义。该指标只用于观测，调度器不会因为耗时阈值主动取消续期。常用查询：

```promql
max by (result) (certwarden_renewal_duration_seconds)
sum by (result) (increase(certwarden_renewals_total[1h]))
sum(increase(certwarden_renewals_total{result="timeout"}[1h]))
```

### 3.5 看板对账

| 看板字段 | 对应指标 |
| --- | --- |
| `summary.total` | `sum(certwarden_certificates_total)` 或 `sum(certwarden_dashboard_certificates_total)` |
| `summary.ok/warning/critical/expired/revoked` | `certwarden_dashboard_certificates_total{state}` |
| `summary.drift` | `certwarden_dashboard_drift_total` |
| `certificates[].days_left` | `ceil(certwarden_certificate_expiry_seconds/86400)` |
| `agents[]` 的 active/revoked 数 | `certwarden_agents_total{status}` |
| `agents[].last_seen` | `certwarden_agent_last_seen_seconds{agent}` |

两次采集可能跨一个刷新周期，比较时允许一个 `dashboard.refresh_interval` 的误差。完整字段
与发布流程见 [`DASHBOARD.md`](DASHBOARD.md)。

## 4. 告警规则映射

| 场景 | 主要指标 | 规则 |
| --- | --- | --- |
| 证书临期 | `certwarden_certificate_expiry_seconds` | `CertwardenCertificateExpiringInfo` / `Soon` / `ExpiryCritical` |
| 续期失败 | `certwarden_renewals_total{result="failed"}` | `CertwardenRenewalFailureRecent` / `Failure` / `FailureRepeated` |
| 续期停摆 | `certwarden_certificate_expiry_seconds`、`certwarden_renewals_total` | `CertwardenRenewalStalled` |
| 续期风暴 | `certwarden_renewals_total`、`certwarden_certificates_total` | `CertwardenRenewalStorm` |
| agent 失联 | `certwarden_agent_last_seen_seconds` | `CertwardenAgentStale` |
| 订单失败 | `certwarden_orders_total{status=~"invalid\|failed\|error"}` | `CertwardenOrderFailures` |
| CA 回退/熔断 | `certwarden_acme_fallbacks_total`、`certwarden_acme_attempts_total` | `CertwardenACMFallback` / `CircuitOpen` |
| 服务可用性 | `certwarden_http_requests_total`、`up`、`probe_success` | `CertwardenServiceDegraded` / `HTTP5xxRatio` / `ServerDown` |
| 看板发布 | `certwarden_dashboard_publish_total{result="error"}` | `CertwardenDashboardPublishFailed` |
| 容量 | `certwarden_certificates_total{status="active"}`、`certwarden_scheduler_tick_seconds` | `CertwardenCertificateInventoryLarge` / `SchedulerTickSlow` |

规则的完整表达式、tier 与 runbook 链接见
[`deploy/prometheus/certwarden.rules.yaml`](../deploy/prometheus/certwarden.rules.yaml) 与
[`MONITORING.md`](MONITORING.md)。

## 5. 常用查询

```promql
# 证书到期 Top 10（天）
topk(10, certwarden_certificate_expiry_seconds / 86400)

# 派生状态与看板 summary 对账
sum by (state) (certwarden_dashboard_certificates_total)
certwarden_dashboard_drift_total

# 证书与 agent 生命周期分布
sum by (status) (certwarden_certificates_total)
sum by (status) (certwarden_agents_total)

# 最久未上报的 active agent
topk(10, time() - certwarden_agent_last_seen_seconds)

# 近 1 小时续期结果
sum by (result) (increase(certwarden_renewals_total[1h]))

# 调度扫描耗时
max_over_time(certwarden_scheduler_tick_seconds[10m])
```

## 6. 基数与性能

每个 `domain` 和每个 active `agent` 都是一个时间序列。`certwarden_http_requests_total` 按
method × code 组合增长，通常只有十几到几十条；`dashboard_certificates_total` 固定 5 个
状态。真正随规模增长的是证书到期序列与 agent last-seen 序列。

agent 生命周期投影的基准入口：

```bash
make bench-agent-lifecycle
# 等价
go test ./internal/inventory -run '^$' -bench 'BenchmarkAgentLifecycleProjection' \
  -benchtime=50x -count=3 -benchmem
go test ./internal/telemetry -run '^$' -bench 'BenchmarkAgentLifecycleExposition' \
  -benchtime=50x -count=3 -benchmem
```

P49 在 12th Gen Intel i7-12700、共享 Linux 主机上的中位数（`-count=3`）：

| agent 数 | inventory 刷新 | 刷新分配 | 一次 scrape（替换 + Render） | scrape 分配 |
| ---: | ---: | ---: | ---: | ---: |
| 100 | 35.9 µs | 25.9 KB / 344 allocs | 82.8 µs | 50.4 KB / 729 allocs |
| 1,000 | 324.5 µs | 401 KB / 3,060 allocs | 542 µs | 476 KB / 7,038 allocs |
| 10,000 | 3.76 ms | 3.35 MB / 30.2 k allocs | 7.03 ms | 5.93 MB / 70.1 k allocs |

判读：

- 投影大致线性，约 0.38 µs/agent；10k agent 每 60 秒刷新一次，占用远低于 0.01% 的
  CPU 时间。
- scrape 成本约 0.70 µs/序列；10k agent 约 7 ms，仍远低于默认 10s scrape timeout。
- 若序列继续增长到数十万，应优先降低标签基数（例如按域名分片）或延长刷新周期，而不是
  缩短 scrape timeout；容量复测方法见 [`benchmarks.md`](benchmarks.md)。
- 基准是内存 CPU 工作，绝对值受共享主机影响，但相对趋势与 allocs/op 可复用。

## 7. 接线状态与检查单

p56 起 catalog 中不再有预留 family，最后三个占位指标已接入真实生产路径：

- `certwarden_distribution_requests_total`：`AgentAPI` 的 `/v1/agent/` 路由经
  `Metrics.DistributionMiddleware` 记录最终响应 `code`（含认证失败的 401/503 与
  handler 的 5xx）；`/healthz`、`/readyz`、`/metrics` 不进入该 family。
  `CertwardenDistributionErrors` 因此可以真正触发。
- `certwarden_dns_present_total` / `certwarden_dns_present_seconds`：DNS-01
  `legoDNSProvider.Present` 在 `provider.Present` 返回后按配置的 `provider` 名称记录
  `result="success|error"` 与耗时；`*telemetry.Metrics` 通过可选接口
  `dnsPresentMetrics` 注入，ACME-only 的测试 hook 无需实现 DNS 方法。
  `CertwardenDNSFailures` 因此可以真正触发。

catalog 的 `Wired` 标记由 `deploy/tests/p50_telemetry_impl_contract_test.go` 校验：每个
标记为已接线的 family 必须在 `internal/` 或 `cmd/` 的非测试代码里存在对应调用点；若
将来新增预留 family（`Wired=false`），则不得出现生产调用点。这不能证明调用频率，但能
防止“文档/规则已上线、生产从未写入”的漂移。接线时必须同时：

1. 在真实生产路径调用对应 `Observe*` 方法，而不是只在测试或 CLI 中调用；
2. 保留 catalog 中的名称、类型、HELP 与标签；
3. 更新本页“接线”列与取值表；
4. 运行 `go test ./deploy/prometheus ./deploy/tests`，确保规则 schema、接线状态与文档契约通过；
5. 如果位于热路径，补充基准或说明为何不需要。

新增指标的完整顺序：

1. 在 `internal/telemetry` 增加 `Observe*`/`Set*` 方法，并更新 `catalog.go`；
2. 在 `deploy/prometheus/rules_contract_test.go` 的渲染清单里调用新方法；
3. 在 `deploy/tests/p50_telemetry_impl_contract_test.go` 的 `productionWiring` 表里登记
   生产调用点（预留指标也要登记，测试会验证 `Wired` 与实际调用一致）；
4. 在本页表格与标签取值中登记；
5. 若用于告警，更新 `certwarden.rules.yaml`、`MONITORING.md` 和 runbook 链接；
6. 运行 `make docs-consistency` 与 `go test ./... -count=1`。

### 7.1 每月回归中的 telemetry 检查

[`RUNBOOK.md` §3.2](RUNBOOK.md#32-每月-post-ga-运维回归make-ops-regression) 的
`make ops-regression` 会执行 `telemetry-contract` 步骤：

```bash
go test -count=1 ./internal/telemetry ./deploy/prometheus ./deploy/tests
```

它覆盖 catalog 与实际 exposition 的 HELP/TYPE/标签、`Wired` 与生产调用点、规则选择器
值域、`docs/TELEMETRY.md` 对本页 family 的覆盖，以及 `docs/DASHBOARD.md` 的字段契约。
任一步失败都会写入 `dist/ops-regression-<UTC>-<pid>/logs/telemetry-contract.log` 并以
非零退出；日常抓取仍以 `/metrics` 和告警规则为准，回归只证明代码、规则与文档没有漂移。
