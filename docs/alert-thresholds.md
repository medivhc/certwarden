# 告警阈值速查（webhook / check / Prometheus）

> 本文是到期、续期失败与服务健康三组告警阈值的**单页对账表**，用于发布前检查、
> on-call 交接和阈值演练。权威定义分散在以下文件，修改任一侧阈值时必须同步本文与
> [`alerting.md`](alerting.md) §2.5：
>
> - webhook/SMTP 到期分级：`internal/alerts/rules.go`、`deploy/examples/alert-rules.yaml`
> - `check` 巡检默认值：`cmd/warden-server/check.go`
> - Prometheus 规则：`deploy/prometheus/certwarden.rules.yaml`
> - Alertmanager 路由与抑制：`deploy/monitoring/alertmanager.yml`
>
> 若本文与实现冲突，以代码和规则文件为准，并立即修复文档与契约测试。

## 1. 通道、等级与时钟

| 通道 | 分级字段 | 等级来源 | 自动抑制 |
|---|---|---|---|
| 服务端 webhook / SMTP | `severity`：`info` / `warning` / `error` / `critical` | 规则阶梯 `days_before`；`renewal.failed` 按剩余天数 | 无；用 `ack`/`silence` 与 `min_interval` 去重 |
| `warden-server check` | `pass` / `warn` / `fail` | 显式 `--warn-days`/`--critical-days`，或 `--rules-file` 推导 | 无 |
| Prometheus / Alertmanager | `tier`：`L1` / `L2` / `L3`，并带 `severity` | 规则表达式直接写天数/比例 | 有；同一 `scenario` 高等级抑制低等级 |

- `days_left` 按剩余时长**向上取整**：7d12h 计为 8 天（webhook `renewal.failed` 仍为
  L2 `error`），6d23h 计为 7 天（变为 L3 `critical`）；已过期计为 0 天。
- webhook 与 Prometheus 是**独立通道**，同一张证书可能两侧等级不同；值班以实际收到的
  `severity`/`tier` 为准，不要用一侧覆盖另一侧。
- Prometheus 的 L3 规则需要先抓到样本才触发；`CertwardenRenewalStalled` 用
  `absent(...)`/24h 无尝试专门兜底“调度停摆”。

## 2. 证书到期阈值

### 2.1 服务端规则阶梯（webhook / SMTP）

默认内建规则与 `deploy/examples/alert-rules.yaml` 相同。`alerts.rules_file` 与内联
`alerts.rules` 互斥；未配置时使用默认阶梯。

| 规则 | `days_before` | `severity` | 命中剩余时间 | webhook 等级 |
|---|---:|---|---|---|
| `expiring-30d` | 30 | `info` | `>14d` 且 `<=30d` | L1 `info` |
| `expiring-14d` | 14 | `warning` | `>7d` 且 `<=14d` | L2 `warning` |
| `expiring-7d` | 7 | `critical` | `>1d` 且 `<=7d` | L3 `critical` |
| `expiring-1d` | 1 | `critical` | `<=1d`（含已过期，`days_left=0`） | L3 `critical` |

- 同一证书同一规则只发一次；跨到更紧急规则时再次发送。
- 证书剩余 8–14d 时 webhook 为 L2 `warning`；剩余 ≤7d 时 webhook 为 L3 `critical`。

### 2.2 `check` 巡检阈值

| 调用方式 | WARN 边界 | FAIL 边界 | 说明 |
|---|---:|---:|---|
| 默认（不带 `--rules-file`） | 14 天 | 3 天 | 与 Prometheus 到期档位一致 |
| `--rules-file` 默认阶梯（30/14/7/1） | 30 天 | 7 天 | 最宽非 critical 档作 WARN；最宽 critical 档作 FAIL |
| `--rules-file` 仅含 critical 档 | critical 档 | critical 档 | WARN/FAIL 退化到同一窗口 |
| 显式 `--warn-days` / `--critical-days` | 显式值 | 显式值 | 逐字段覆盖 `--rules-file` 推导值 |

边界语义：证书 `NotAfter` 严格早于边界才命中（等于边界不命中），已过期 `<=now`
计入 `overdue` 并直接 FAIL。`--critical-days` 不得大于 `--warn-days`，二者均须为正数。

### 2.3 Prometheus 到期阈值

| 告警 | 等级 | `severity` | 触发条件 | `for` |
|---|---|---|---|---|
| `CertwardenCertificateExpiringInfo` | L1 | `info` | 剩余 `>=14d` 且 `<30d` | 1h |
| `CertwardenCertificateExpiringSoon` | L2 | `warning` | 剩余 `>=3d` 且 `<14d` | 1h |
| `CertwardenCertificateExpiryCritical` | L3 | `critical` | 剩余 `<3d` | 15m |

### 2.4 两侧边界差异（必须知道）

| 剩余时间 | webhook `certificate.expiring` | Prometheus 到期规则 | `check --rules-file`（默认阶梯） |
|---|---|---|---|
| 30d 整 | L1 `info` / `expiring-30d` | 无（`<30d` 不成立） | pass（等于 WARN 边界） |
| 29d | L1 `info` / `expiring-30d` | L1 `info` | WARN |
| 15d | L1 `info` / `expiring-30d` | L1 `info` | WARN |
| 14d 整 | L2 `warning` / `expiring-14d` | L1 `info`（`<14d` 不成立） | WARN |
| 13d | L2 `warning` / `expiring-14d` | L2 `warning` | WARN |
| 8d | L2 `warning` / `expiring-14d` | L2 `warning` | WARN |
| 7d 整 | L3 `critical` / `expiring-7d` | L2 `warning`（`>=3d`） | WARN（等于 FAIL 边界） |
| 6d | L3 `critical` / `expiring-7d` | L2 `warning`（`>=3d`） | FAIL |
| 3d 整 | L3 `critical` / `expiring-7d` | L2 `warning`（`>=3d`） | FAIL |
| 2d | L3 `critical` / `expiring-7d` | L3 `critical`（`<3d`） | FAIL |

> 取值以 `alerts.EvaluateExpiry` 和 `summarizeCertificates` 的实际比较为准；上表用于
> 解释“为什么同一张证书两侧等级不同”，不替代 `make alert-threshold-drill`。

## 3. 续期失败与异常阈值

| 通道/告警 | 等级 | `severity` | 触发条件 | 值班含义 |
|---|---|---|---|---|
| webhook `renewal.failed` | L2 | `error` | 续期失败且剩余 `>7d` | 4h 内定位 `renewal_id`、CA/DNS/网络 |
| webhook `renewal.failed` | L3 | `critical` | 续期失败且剩余 `<=7d` | 立即处置，准备手工重签 |
| `CertwardenRenewalFailureRecent` | L1 | `info` | 6h 内有失败，且 1h 内无新增 | 确认已恢复，观察下一窗口 |
| `CertwardenRenewalFailure` | L2 | `warning` | 1h 内至少 1 次失败，且 6h 内 `<3` 次 | 开始排查，暂不需呼叫 |
| `CertwardenRenewalFailureRepeated` | L3 | `critical` | 6h 内失败次数 `>=3` | 立即呼叫 on-call |
| `CertwardenRenewalStalled` | L3 | `critical` | 有证书剩余 `<7d`，且 24h 内无任何续期尝试 | 调度停摆/队列卡住 |
| `CertwardenRenewalStorm` | L2 | `warning` | 10m 内尝试 `>20` 次，且超过活跃证书数的 10% | 防重试/重复调度放大限流 |

- 单次续期失败在 webhook 是 L2 `error`；同一次失败在 Prometheus 若 1h 内无新增则是
  L1 `info`，持续 1h 内出现且 6h `<3` 次为 L2 `warning`。
- `RenewalStorm` 的 10% 比例守卫让 21 次尝试在小规模部署可见、在 50k 证书规模不误报；
  仍受“10m 内 `>20` 次”前置条件约束。

## 4. 服务健康、分发与容量阈值

| 告警 | 等级 | `severity` | 触发条件 | `for` |
|---|---|---|---|---|
| `CertwardenServiceDegraded` | L1 | `info` | 5xx 比例 `>1%` 且 `<=5%` | 15m |
| `CertwardenHTTP5xxRatio` | L2 | `warning` | 5xx 比例 `>5%` | 10m |
| `CertwardenMetricsAbsent` | L2 | `warning` | `absent(up{job="certwarden"})` | 10m |
| `CertwardenServerDown` | L3 | `critical` | `up{job="certwarden"} == 0` | 5m |
| `CertwardenReadinessFailing` | L3 | `critical` | blackbox `/readyz` `probe_success == 0` | 5m |
| `CertwardenDistributionErrors` | L3 | `critical` | 10m 内分发 5xx 增加 | 5m |
| `CertwardenOrderFailures` | L2 | `warning` | 1h 内有失败/无效订单增加 | 5m |
| `CertwardenACMFallback` | L2 | `warning` | 15m 内发生 CA 切换 | 5m |
| `CertwardenACMECircuitOpen` | L2 | `warning` | 15m 内出现 `circuit_open` 尝试 | 5m |
| `CertwardenDNSFailures` | L2 | `warning` | 15m 内 DNS-01 present 失败增加 | 5m |
| `CertwardenAgentStale` | L2 | `warning` | `time() - last_seen > 900s`（15m） | 15m |
| `CertwardenDashboardPublishFailed` | L2 | `warning` | 1h 内看板发布失败 | 10m |
| `CertwardenCertificateInventoryLarge` | L1 | `info` | 活跃证书 `>=50,000` 持续 1h | 1h |
| `CertwardenCertificateInventoryShard` | L2 | `warning` | 活跃证书 `>=100,000` 持续 1h | 1h |
| `CertwardenSchedulerTickSlow` | L2 | `warning` | 续期扫描耗时 `>30s` 持续 10m | 10m |

## 5. Alertmanager 路由、重复与抑制

`deploy/monitoring/alertmanager.yml` 的示例路由：

| 匹配条件 | receiver | `repeat_interval` | 值班时限 |
|---|---|---:|---|
| `service="certwarden"`, `tier="L3"` | `certwarden-oncall` | 1h | 立即响应；1h 未恢复升级事故指挥官并冻结相关发布 |
| `service="certwarden"`, `tier="L2"` | `certwarden-chat` | 4h | 4h 内处置；未缓解升 L3 |
| `service="certwarden"`, `tier="L1"` | `certwarden-chat` | 12h | 当班 24h 内确认 |

- 抑制：同 `scenario` + `service` 下 `tier="L3"` 抑制 `L1`/`L2`；`tier="L2"` 抑制 `L1`。
- webhook/SMTP 无自动抑制：同 `type + certificate_id` 由 `min_interval` 去重；值班仍需
  用 `ack`/`silence` 处理重复和恢复通知。
- 告警只是入口：`ack`/`silence`/`recovery` 操作顺序见
  [`runbook-alert-escalation.md`](runbook-alert-escalation.md) 与
  [`RUNBOOK.md` §5.1](RUNBOOK.md#51-告警处置与升级决策树ack--silence--recovery)。

## 6. 可运行阈值演练

```bash
# 完整阈值演练：边界证书 check 分桶 + 规则文件推导/覆盖 + 非法阈值拒绝 + 文档契约
make alert-threshold-drill

# 等价单步
go test ./cmd/warden-server -run '^TestP61AlertThresholdDrill$' -count=1 -v
go test ./deploy/prometheus -run 'TestAlertTierMatrix|TestAlertRulesReferenceKnownMetricsAndLabels' -count=1
go test ./deploy/tests -run '^TestP61AlertThresholdsContract$' -count=1 -v

# 既有告警通道自检
make alert-scenarios      # alert-test 全部场景、并发风暴、不可达 webhook
make alert-selftest       # 规则契约 + payload + 本地 webhook 投递
make alert-escalation-drill # 真实 alerts CLI 的 ack/静默/转义 key resolve/护栏演练
```

`deploy/tests/alert-thresholds.sh` 会：

1. 构建临时 `warden-server`，`migrate` 临时数据目录后用
   `check --rules-file deploy/examples/alert-rules.yaml --json` 验证空库报告；
2. 验证非法规则文件与 `--warn-days > --critical-days` 被非零拒绝；
3. 运行 `TestP61AlertThresholdDrill`：预置 30/14/7/3/1 天边界证书，核对默认
   14/3、规则文件推导 30/7 与显式覆盖三种 `check` 分桶，并核对
   `alerts.EvaluateExpiry` 的向上取整与等级映射；
4. 运行 Prometheus 规则契约与本文档的 `TestP61AlertThresholdsContract`，防止
   规则文件、Alertmanager 路由、`check` 默认值与文档漂移。

## 7. 修改阈值时的同步清单

- 修改默认到期阶梯：`internal/alerts/rules.go`、`deploy/examples/alert-rules.yaml`、
  `internal/alerts/rules_test.go`、本文 §2.1、[`alerting.md`](alerting.md) §2.1/§2.5、
  [`runbook-alert-escalation.md`](runbook-alert-escalation.md) §2、`docs/RUNBOOK.md` §5.1。
- 修改 `check` 默认/推导：`cmd/warden-server/check.go`、`cmd/warden-server/check_test.go`、
  本文 §2.2、[`CLI.md`](CLI.md) §`check`、`docs/RUNBOOK.md` §3/§7。
- 修改 Prometheus 规则：`deploy/prometheus/certwarden.rules.yaml`、
  `deploy/prometheus/README.md` §3、[`MONITORING.md`](MONITORING.md) §1、
  [`alerting.md`](alerting.md) §2.5、本文 §2.3/§3/§4。
- 修改 Alertmanager 路由/抑制：`deploy/monitoring/alertmanager.yml`、
  `deploy/monitoring/README.md`、本文 §5、[`MONITORING.md`](MONITORING.md) §1.1。
- 修改后运行：`make alert-threshold-drill`、`make alert-selftest`、
  `make docs-consistency`、`go test ./... -count=1`。

> 未找到单独的 `docs/ROADMAP.md`；本迭代依据 `docs/coordinator/00-overview.md` 的阶段目标
> 与现行发布文档补齐运维阈值入口，并在 `docs/acceptance/p61-par-ops.md` 记录验收。
