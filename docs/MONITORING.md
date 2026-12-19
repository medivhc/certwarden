# 监控与告警场景手册

本文按“**发生了什么 → 看哪个信号 → 触发哪条告警 → 先查什么**”组织 certwarden
的监控与告警场景。规则文件、抓取示例见
[`deploy/prometheus/README.md`](../deploy/prometheus/README.md)，指标清单（类型、标签、
生产者、接线状态与基数）见 [`TELEMETRY.md`](TELEMETRY.md)，看板字段对账见
[`DASHBOARD.md`](DASHBOARD.md)，服务端 webhook
告警配置见 [`DEPLOY.md`](DEPLOY.md#5-续期失败告警)。

certwarden 有三条**互相独立**的告警通道，生产建议同时启用：

| 通道 | 触发方式 | 优点 | 局限 |
|---|---|---|---|
| 服务端 webhook / SMTP | 到期规则或续期失败时 `renewal.Scheduler` 直接推送 | 秒级、带证书/续期/剩余天数上下文 | 接收端故障需自行发现 |
| tracekit NDJSON | 到期规则、续期失败、drill 结果直接写结构化事件 | 无外部依赖、可查询、含档位/版本/模拟时间上下文 | 需要日志采集和查询；不是实时通知 |
| Prometheus + Alertmanager | 抓取 `/metrics` 后按规则计算 | 覆盖可用性、证书、ACME、DNS、分发、看板 | 依赖抓取；DNS/ACME 指标需配置 `acme.cas` 后由 worker 产生 |

tracekit 事件（`alert.certificate.expiring`、`alert.renewal.failed`、`drill.result`）在
未配置任何通知渠道时仍会产生，事件名、字段和查询示例见
[`alerting.md` §5](alerting.md#5-tracekit-事件结构化证据)。

## 1. 场景 → 信号 → 告警

| 场景 | 关键指标 | 告警 | 先查什么 |
|---|---|---|---|
| 进程挂掉/端口不通 | `up{job="certwarden"}` | `CertwardenServerDown` | systemd unit、进程日志、`:8443` 监听 |
| 抓取目标消失 | `absent(up{job="certwarden"})` | `CertwardenMetricsAbsent` | Prometheus 服务发现、scrape 配置 |
| `/readyz` 失败 | `probe_success{job="certwarden-readyz"}`、`certwarden_health_checks_total{status="not_ready"}` | `CertwardenReadinessFailing` | SQLite、master key、上游依赖（`DEPLOY.md` §6.1） |
| API 轻微 5xx | `certwarden_http_requests_total{code=~"5.."}` | `CertwardenServiceDegraded` | API 日志、依赖延迟 |
| API 大量 5xx | `certwarden_http_requests_total{code=~"5.."}` | `CertwardenHTTP5xxRatio` | API 日志、数据库、磁盘 |
| 证书 14–30 天内到期 | `certwarden_certificate_expiry_seconds` | `CertwardenCertificateExpiringInfo` | 续期计划、下个窗口 |
| 证书 3–14 天内到期 | `certwarden_certificate_expiry_seconds` | `CertwardenCertificateExpiringSoon` | 续期队列、ACME/DNS 凭据 |
| 证书 <3 天内到期/已过期 | `certwarden_certificate_expiry_seconds` | `CertwardenCertificateExpiryCritical` | 立即排障，准备手工重签（`DEPLOY.md` §6.2） |
| 近期失败但当前无新增 | `certwarden_renewals_total{result="failed"}` | `CertwardenRenewalFailureRecent` | 确认恢复状态、观察下个窗口 |
| 单次续期失败 | `certwarden_renewals_total{result="failed"}` | `CertwardenRenewalFailure` | 服务日志 `renewal_id`、webhook payload |
| 6 小时内多次失败 | 同上 | `CertwardenRenewalFailureRepeated` | ACME 账户、DNS provider、出站网络、rate limit |
| 有临期证书但 24h 无续期尝试 | `certwarden_certificate_expiry_seconds`、`certwarden_renewals_total` | `CertwardenRenewalStalled` | 调度器是否停摆、续期任务是否卡住（`RUNBOOK.md` §4） |
| 续期尝试异常放大 | `certwarden_renewals_total`、`certwarden_certificates_total{status="active"}` | `CertwardenRenewalStorm` | 重试风暴、重复调度、CA rate limit（`RUNBOOK.md` §6.4） |
| ACME 订单失败 | `certwarden_orders_total{status=~"invalid\|failed\|error"}` | `CertwardenOrderFailures` | 订单状态、CA 响应、challenge 类型 |
| 正在使用备用 CA | `certwarden_acme_fallbacks_total{from,to}` | `CertwardenACMFallback` | 主 CA 状态、出站网络、rate limit |
| CA 被熔断跳过 | `certwarden_acme_attempts_total{result="circuit_open"}` | `CertwardenACMECircuitOpen` | 主 CA 恢复情况、`acme.failover` 阈值/冷却 |
| DNS-01 失败 | `certwarden_dns_present_total{result=~"error\|failed"}` | `CertwardenDNSFailures` | provider token、zone 权限、传播延迟 |
| agent 分发 5xx | `certwarden_distribution_requests_total{code=~"5.."}` | `CertwardenDistributionErrors` | 数据库、master key、磁盘 |
| agent 失联 | `certwarden_agent_last_seen_seconds` | `CertwardenAgentStale` | 节点网络、token 轮换、agent 日志 |
| 看板发布失败 | `certwarden_dashboard_publish_total{result="error"}` | `CertwardenDashboardPublishFailed` | 目标路径、权限、模板 |
| 证书规模达到 5 万 | `certwarden_certificates_total{status="active"}` | `CertwardenCertificateInventoryLarge` | 按 RUNBOOK §7 复测扫描/磁盘并规划分片 |
| 证书规模达到 10 万 | 同上 | `CertwardenCertificateInventoryShard` | 必须按证书 ID/租户分片到 2+ 实例 |
| 续期扫描变慢 | `certwarden_scheduler_tick_seconds` | `CertwardenSchedulerTickSlow` | 证书规模、SQLite/WAL、磁盘 fsync 延迟 |

### 1.1 三级告警升级

阈值的一页对账表与可运行演练见 [`alert-thresholds.md`](alert-thresholds.md)
（`make alert-threshold-drill`）。

证书到期、续期失败、服务不可用三条主线各自由 L1/L2/L3 组成，`tier` 与 `severity`
一一对应，`scenario` 标签用于按主线聚合。同一信号的低等级会被高等级抑制，避免一次
事件重复发送多条告警：

| 主线 (`scenario`) | L1 / info | L2 / warning | L3 / critical |
|---|---|---|---|
| `certificate-expiry` | `CertwardenCertificateExpiringInfo`（14–30 天） | `CertwardenCertificateExpiringSoon`（3–14 天） | `CertwardenCertificateExpiryCritical`（< 3 天/已过期） |
| `renewal-failure` | `CertwardenRenewalFailureRecent`（6h 内失败、1h 内无新增） | `CertwardenRenewalFailure`（1h 内失败且 6h 内 < 3 次）/`CertwardenRenewalStorm`（10m 内尝试量异常放大） | `CertwardenRenewalFailureRepeated`（6h 内 ≥ 3 次）/`CertwardenRenewalStalled`（临期证书但 24h 无尝试） |
| `service-unavailable` | `CertwardenServiceDegraded`（5xx 1%–5%） | `CertwardenHTTP5xxRatio`（5xx > 5%）/`CertwardenMetricsAbsent` | `CertwardenServerDown`/`CertwardenReadinessFailing` |

**升级路径**：L1 → 值班 chat（不呼叫，24h 内确认，12h 重复）；L2 → 值班 chat + 工单
（4h 内处理，未缓解升级 L3，4h 重复）；L3 → on-call 呼叫（立即响应，1h 未恢复升级事故
指挥官/发布负责人并冻结发布，1h 重复）。同一 `scenario` 的 L3 会抑制 L1/L2；路由与抑制
规则见 [`deploy/monitoring/alertmanager.yml`](../deploy/monitoring/alertmanager.yml) 和
[`deploy/prometheus/README.md` §4](../deploy/prometheus/README.md#4-alertmanager-路由示例)。
服务端 webhook 没有 `tier` 标签，按 [`alerting.md` §2.5](alerting.md#25-阈值与升级路径)
的剩余天数映射到 L2/L3，并按 `type + certificate_id` 去重。

> **两侧边界不同。** Prometheus 的到期 L3 是 `<3d`，webhook 阶梯在 `≤7d` 就已升 L3；
> 剩余 3–7 天时同一证书可能 webhook 已 `critical`、Prometheus 仍 `warning`。单次续期失败
> 在 webhook 是 L2 `error`，在 Prometheus 若 1h 内无新增则是 L1 `info`。按实际
> `severity`/`tier` 执行对应时限，不要用一侧覆盖另一侧。

`warden-server check` 默认沿用上表的 14 天/3 天到期窗口；如果服务端用 `alerts.rules_file`
自定义了 webhook 到期分级，可用 `check --rules-file` 复用同一份规则（默认阶梯推导为
30 天 WARN / 7 天 FAIL），避免巡检与通知阈值漂移。

`CertwardenRenewalStalled` 与 `CertwardenRenewalStorm` 覆盖“续期没有失败、但行为异常”的情况：
前者看调度器是否完全不尝试续期，后者看重试/重复调度是否放大尝试量。它们仍归属
`scenario=renewal-failure`，与失败计数共享升级和抑制链，因此一次续期事故不会同时产生
失败告警和异常告警两条独立的主线。

`TestAlertTierMatrix` 会强制每条规则都有合法的 `tier`、`tier` 与 `severity` 匹配，
并强制三条主线都具备 L1/L2/L3。修改阈值或标签时同步更新本文档和
`deploy/prometheus/README.md`。

### 1.2 容量告警

容量告警使用独立的 `scenario=capacity`，不参与上面三条主线的升级/抑制关系：

| 告警 | 条件 | 含义与动作 |
|---|---|---|
| `CertwardenCertificateInventoryLarge` | `certwarden_certificates_total{status="active"} >= 50000` 持续 1h | 进入容量观察：季度复测 Tick/内存/fsync，准备 100k 前分片 |
| `CertwardenCertificateInventoryShard` | 同上 `>= 100000` 持续 1h | p20 基准建议必须按证书 ID/租户分片到 2+ 实例 |
| `CertwardenSchedulerTickSlow` | `max_over_time(certwarden_scheduler_tick_seconds[10m]) > 30` 持续 10m | 扫描超过默认 5m 周期的 10%；查 SQLite/WAL、磁盘延迟与证书规模 |

阈值来自 p20 基准的容量建议：50k 以内单实例、100k 建议分片、Tick 超过扫描周期
10%（默认 30s）需要优化。完整的复测命令、磁盘估算和分片处置见
[`RUNBOOK.md`](RUNBOOK.md) §7。`certwarden_scheduler_tick_seconds` 由 `serve`
的续期调度器在每次扫描后更新；`certwarden_certificates_total`、
`certwarden_certificate_expiry_seconds`、`certwarden_dashboard_certificates_total`、
`certwarden_dashboard_drift_total`、`certwarden_agents_total` 和
`certwarden_agent_last_seen_seconds` 由 `serve` 按 `dashboard.refresh_interval`
（默认 60s）从 SQLite 刷新。看板 `status.json` 与这些 gauge 使用同一个
`dashboard.Evaluate`，可直接对账；已吊销证书不进入到期序列。agent 的最后上报时间取
`last_seen_at` 与最近安装报告的较大值，缺失时回退到注册时间；已吊销 agent 计入
`certwarden_agents_total{status="revoked"}`，但不进入 `certwarden_agent_last_seen_seconds`，
因此 `CertwardenAgentStale` 不会对主动下线的节点误报。删除或吊销后的 agent 标签会随整族
替换从 `/metrics` 消失。

告警记录与续期耗时也用于容量/值班观察：`certwarden_alerts_total{status}` 与
`certwarden_alert_silences_total` 由同一次 inventory 刷新从 SQLite 投影；
`certwarden_renewal_duration_seconds{result}` 与 `certwarden_renewals_total{result="timeout"}`
用于定位慢签发和客户端超时。它们目前不单独设告警规则，避免与续期失败/停摆主线重复升级。

指标与告警的字段契约由测试锁定：

- `TestTelemetryMatchesRuleSchema`：`/metrics` 实际暴露的指标名、标签必须与规则契约一致；
- `TestAlertRulesReferenceKnownMetricsAndLabels`：规则不能引用不存在的指标或标签；
- `TestAlertRuleMetadataAndRunbooks`：告警名/组名唯一，`runbook_url` 指向的文档与标题必须真实存在；
- `TestREADMEScenarioDocCoversEveryRule`：`deploy/prometheus/README.md` 与本文档必须覆盖每条规则。

## 2. 常用排查查询

```promql
# 剩余天数最少的 10 张证书
topk(10, certwarden_certificate_expiry_seconds / 86400)

# 最近 1 小时续期结果
sum by (result) (increase(certwarden_renewals_total[1h]))

# 续期耗时（最近一次，按结果）
max by (result) (certwarden_renewal_duration_seconds)

# 续期超时是否出现
sum(increase(certwarden_renewals_total{result="timeout"}[1h]))

# 告警状态与生效 silence
sum by (status) (certwarden_alerts_total)
certwarden_alert_silences_total

# 续期是否停摆：临期证书数 + 24h 内续期尝试数
count(certwarden_certificate_expiry_seconds < 7 * 24 * 3600)
sum(increase(certwarden_renewals_total[24h]))

# 续期尝试是否异常放大（10m 尝试数 / 活跃证书数）
sum(increase(certwarden_renewals_total[10m]))
  / clamp_min(sum(certwarden_certificates_total{status="active"}), 1)

# 最近 1 小时失败订单（按 challenge 分）
sum by (status, challenge) (increase(certwarden_orders_total{status=~"invalid|failed|error"}[1h]))

# DNS-01 失败（按 provider）
sum by (provider) (increase(certwarden_dns_present_total{result=~"error|failed"}[15m]))

# 分发 API 5xx
sum by (code) (increase(certwarden_distribution_requests_total{code=~"5.."}[10m]))

# agent 生命周期分布（revoked 不进入 stale 告警）
sum by (status) (certwarden_agents_total)

# 最久未上报的 agent
topk(10, time() - certwarden_agent_last_seen_seconds)

# 最近 5 分钟 HTTP 5xx 比例
sum(rate(certwarden_http_requests_total{code=~"5.."}[5m]))
  / clamp_min(sum(rate(certwarden_http_requests_total[5m])), 0.001)

# readiness 结果变化
increase(certwarden_health_checks_total{status="not_ready"}[10m])

# 活跃证书规模与生命周期分布
sum by (status) (certwarden_certificates_total)

# 看板派生状态与页面 summary 对账
sum by (state) (certwarden_dashboard_certificates_total)
certwarden_dashboard_drift_total

# 续期扫描最近一次耗时与 1 小时峰值
certwarden_scheduler_tick_seconds
max_over_time(certwarden_scheduler_tick_seconds[1h])

# 扫描耗时是否超过默认 5 分钟周期的 10%（30 秒）
max_over_time(certwarden_scheduler_tick_seconds[10m]) > 30
```

注意：`certwarden_renewals_total` 只按 `result` 分标签，**不包含证书 ID**。
定位具体证书要看服务日志或服务端 webhook payload 中的 `certificate_id` /
`primary_domain` / `renewal_id`。若需要按证书聚合，应在后续版本增加
`certificate` 标签，而不是在 PromQL 里猜测。`result` 取值为 `succeeded`、`failed`、
`timeout`；`timeout` 来自 `context.DeadlineExceeded` 或 `net.Error.Timeout()`，
判定细节见 [`TELEMETRY.md` §3.4](TELEMETRY.md)。

## 3. 服务端 webhook 告警语义

配置项与接收端示例见 [`DEPLOY.md` §5](DEPLOY.md#5-续期失败告警)；到期规则、SMTP 渠道和完整参考见 [`alerting.md`](alerting.md)。关键行为：

| 行为 | 说明 | 覆盖测试 |
|---|---|---|
| 非阻塞投递 | 续期失败只入队；接收端卡住不阻塞续期 | `TestNotifyDoesNotBlockOnStalledReceiver` |
| 队列满 | 返回 `ErrQueueFull`，调用方记录 warning，事件被丢弃 | `TestQueueFullDoesNotPoisonDedupeWindow` |
| 去重 | 键为 `type + certificate_id`，窗口为 `min_interval`（默认 1h） | `TestMinIntervalBoundaries`、`TestConcurrentNotifyDeliversDuplicateOnce` |
| 被队列拒绝不占用去重窗口 | 修复接收端后可立即重试同一事件 | `TestQueueFullDoesNotPoisonDedupeWindow` |
| 重试 | `max_retries` 次额外尝试，指数退避 2s→4s→…，单次上限 30s | `TestRetryBackoffScheduleAndDefaults` |
| 关闭排空 | `Close` 先停止入队，再排空队列；超时返回 context 错误 | `TestCloseDrainsQueuedEvents`、`TestCloseHonoursContextAndCanBeRetried` |
| 上下文取消 | 排障用 `Send` 在重试等待中可被取消 | `TestSendStopsRetryingOnContextCancel` |
| Payload 隐私 | 仅证书元数据与截断错误，无密钥/token/密码；字段名固定 | `TestEventPayloadContract` |
| 严重度升级 | 剩余 `<=7d` 为 critical，其余 error | `TestFailedRenewalAlertSeverityFollowsRemainingDays` |
| 证书行不可读仍告警 | 证书查询失败时按 `certificate_id` 发送 error，省略到期字段 | `TestFailureAlertSurvivesCertificateLookupError` |
| 持久化失败仍告警 | `failed` 行写库失败时仍写指标、trace 与告警，并带 `persist failure` | `TestFailureAlertSurvivesPersistError` |
| 续期请求限流 | 剩余天数由服务端证书行计算，客户端 `days_left` 不能绕过 24h 冷却；≤7d 才可立即重试 | `TestRequestFromAgentRateLimitAndCriticalBypass`、`TestAgentRenewalCooldownUsesServerDerivedExpiry` |
| 到期分级 | 按落盘规则选最紧急档位，同档只发一次，跨档升级 | `TestExpiryTickSendsEachTierOnce`、`TestEvaluateExpiryPicksMostUrgentRule` |
| 告警故障隔离 | webhook 失败不影响续期失败记录、指标与重试 | `TestAlertDeliveryFailureDoesNotMaskRenewalFailure` |
| trace 事件 | 到期档位、续期失败、drill 终态写入 tracekit；无通知渠道时仍然产生 | `TestTraceRecordsExpiryAndRenewalEvents`、`TestRunEmitsDrillResultTrace` |
| trace 冷却 | `alert.renewal.failed` 复用 webhook 的 `min_interval`（`type + certificate_id`），重试风暴不放大 trace | `TestRenewalFailureTraceHonoursAlertMinInterval` |
| trace 投递失败 | 到期告警投递失败仍写 trace，但不记 `expirySent`，下轮重试 | `TestExpiryTickTracesFailedDeliveryAndRetriesSameTier` |
| trace 隐私 | 事件只含证书元数据/版本/截断错误，不含密钥或凭据 | `TestTraceRecordsExpiryAndRenewalEvents` |

`send` 与 `notify` 的区别：

- `Notify`：生产路径，异步入队 + 去重，适合续期失败；
- `Send`：同步投递、绕过去重和队列，`warden-server alert-test` 使用它做连通性验证。

webhook 自身故障不会产生 Prometheus 指标，推荐用以下方式发现：

```bash
# 上线/改接收端后验证
warden-server alert-test --url https://alerts.example/certwarden \
  --header 'Authorization: Bearer <token>' --severity critical --days-left 5

# 按故障场景验证接收端格式（与 RUNBOOK §6 对应）
warden-server alert-test --list-scenarios
warden-server alert-test --dry-run --scenario ca-disconnect
warden-server alert-test --url https://alerts.example/certwarden \
  --scenario renewal-storm --repeat 20 --concurrency 4

# 只检查 payload
warden-server alert-test --dry-run

# 日志关键字
journalctl -u certwarden -g 'alerts: webhook delivery failed|alert notification failed'
```

`--scenario` 只改变合成 payload 的标题/消息/错误/剩余天数；除 `expiry` 使用
`certificate.expiring`（`warning`、14 天、规则 `expiring-14d`）外，其余 preset 的 `type`
都是 `renewal.failed`。生产环境会同时发送到期告警（`certificate.expiring`）和续期失败告警
（`renewal.failed`），preset 不会引入新的告警类型；它用于验证 receiver 模板与 on-call 阅读体验。

| 场景 | severity | days_left | error 关键字 | 对应演练 |
|---|---|---|---|---|
| `renewal` | `error` | 5 | `synthetic test alert` | 通用连通性 |
| `expiry` | `warning` | 14 | —（到期告警，无 error） | 到期分级/告警规则（RUNBOOK §6） |
| `ca-disconnect` | `critical` | 5 | `connection timed out` | RUNBOOK §6.1 |
| `disk-full` | `critical` | 2 | `no space left on device` | RUNBOOK §6.2 |
| `clock-skew` | `error` | 12 | `badNonce` | RUNBOOK §6.3 |
| `renewal-storm` | `error` | 20 | `rate limited` | RUNBOOK §6.4 |

若长期收不到告警，先确认 `alerts.webhook_url` 非空，再检查服务启动日志中
notifier 是否构造成功，最后用 `alert-test` 绕过业务路径验证。

## 4. 场景演练剧本

> 可复现的命令、预期日志/退出码和恢复步骤见 [`RUNBOOK.md`](RUNBOOK.md) §6（CA 断连、磁盘满、时钟偏移、续期风暴）。本节保留“信号 → 处置”的监控视角。

### 4.1 ACME/CA 不可用

1. 观察 `certwarden_renewals_total{result="failed"}` 与 `CertwardenRenewalFailure`；
2. 从日志取 `renewal_id`，在 webhook payload 中确认 `primary_domain`、`days_left`；
3. 检查 CA directory、账户 KID、EAB、出站网络与 429/5xx；
4. 连续失败会触发重试退避（15m/1h/6h/24h）；不要手工反复重排，避免放大限流；
5. 剩余天数 `< 3d` 时告警升级为 critical，按 `DEPLOY.md` §6.2 准备手工重签。

### 4.2 DNS-01 失败

1. `CertwardenDNSFailures` 触发，确认 `provider` 标签；
2. 用 provider CLI 检查 token 权限、zone、CNAME/委派；
3. 查询 TXT 传播：`dig +short TXT _acme-challenge.<domain>`；
4. 修复后等待下一轮续期，或手工触发一次订单；
5. 若多个 provider 同时失败，优先检查出站 DNS 与网络。

### 4.3 证书临期

1. `topk` 查询剩余天数；
2. 看该域名是否有 active renewal（数据库/看板）以及最近失败记录；
3. 3 天内的证书按 critical 处理，先恢复续期能力，再考虑手工签发；
4. 恢复后确认 `certwarden_certificate_expiry_seconds` 回到 ~90 天，且 agent 已拉取新 bundle。

### 4.4 agent 失联

1. `CertwardenAgentStale` 触发，确认 `agent` 标签；
2. 检查节点到服务端的网络、时间同步、token 轮换；
3. 若同时有 `CertwardenDistributionErrors`，优先查服务端数据库/密钥/磁盘；
4. agent 恢复后 `certwarden_agent_last_seen_seconds` 会更新，告警自动恢复。

### 4.5 磁盘满、时钟偏移与续期风暴

这三类故障经常互相叠加，按以下顺序分离：

1. **磁盘满**：`doctor` 磁盘项、`df -h`/`df -i`、日志 `no space left on device`；先保护现场，再扩容/清理旧备份。演练见 RUNBOOK §6.2。
2. **时钟偏移**：`timedatectl`、`chronyc tracking`、ACME `badNonce`/`JWS`；服务端和 agent 都要检查，恢复 NTP 后再触发续期。演练见 RUNBOOK §6.3。
3. **续期风暴**：`CertwardenRenewalFailureRepeated`、CA 429、`ProcessDue` 每次最多 100 条
   且默认 8 并发（`renewal.concurrency`）；不要手工批量重排，先恢复 CA/网络，让
   `retry_backoff` 收敛。演练见 RUNBOOK §6.4。

告警通道自身也要演练：用 `alert-test --scenario renewal-storm --repeat N --concurrency M` 压接收端，
确认不会重复轰炸、不会阻塞续期，并检查 webhook 队列满时的日志。

## 5. 可启动的监控栈与接入验证

`deploy/monitoring/` 提供一套可直接启动的参考栈，避免手工拼 Prometheus/Alertmanager 配置：

| 文件 | 作用 |
|---|---|
| `prometheus.yml` | 抓取 `serve` 的 `/metrics`、加载 `certwarden.rules.yaml`、指向 Alertmanager |
| `alertmanager.yml` | 按 `tier=L1/L2/L3` 路由到 chat/on-call，并用 inhibit 规则抑制低级重复告警 |
| `compose.yaml` | Prometheus + Alertmanager + blackbox exporter + 参考 receiver |
| `receiver/` | 独立 webhook sink，接受 certwarden 告警和 Alertmanager webhook v4 |

```bash
# 配置契约 + 真实投递（默认无需容器）
make monitoring-integration

# 启动样例栈；receiver 会把路由后的通知写到 deploy/monitoring/received/
docker compose -f deploy/monitoring/compose.yaml up -d --build
curl -fsS http://127.0.0.1:9090/-/ready
curl -fsS http://127.0.0.1:9093/-/ready
curl -fsS http://127.0.0.1:19090/healthz
docker compose -f deploy/monitoring/compose.yaml down
```

`make monitoring-integration` 会先跑 `go test ./deploy/monitoring ./deploy/monitoring/receiver`，
校验抓取目标、规则文件、三级路由和 compose 服务；随后启动 receiver，用真实 `alert-test`
投递 info/warning/critical 三种严重度，再发送 Alertmanager webhook v4 payload 并检查落盘。
本机有 `amtool`、`promtool` 或 `docker compose` 时会追加对应校验，缺失时明确记录为可选步骤。
设置 `MONITORING_STACK=1` 可让脚本直接启动 compose 栈。

## 6. 规则校验与测试

```bash
export PATH=/usr/local/go/bin:$PATH

# 告警规则 + 指标契约测试（含三级矩阵）
go test ./deploy/prometheus -v

# 一键告警自测：契约测试 + promtool（如已安装）+ alert-test 三种严重度 payload
make alert-selftest
ALERT_SELFTEST_STRICT=1 make alert-selftest   # promtool 缺失也视为失败

# webhook 场景测试（建议加 -race）
go test -race ./internal/alerts -v

# alert-test 全部 preset + 并发风暴投递
make alert-scenarios

# 告警升级 CLI 演练：ack/静默/转义 key resolve/护栏 + JSON/Markdown 报告
make alert-escalation-drill

# 续期失败 → webhook 的集成路径
go test ./internal/renewal -run 'TestFailedRenewalSendsWebhookAlert|TestFailedRenewalAlertSeverityFollowsRemainingDays|TestAlertDeliveryFailureDoesNotMaskRenewalFailure' -v

# Prometheus 官方校验（如已安装 promtool）
promtool check rules deploy/prometheus/certwarden.rules.yaml
```

`deploy/prometheus/rules_test.go` 中的契约测试会直接渲染
`internal/telemetry.Metrics`，因此新增/重命名指标时如果忘记同步规则或本文档，
测试会失败，避免出现“规则永远不触发”的静默故障。`TestAlertTierMatrix` 另外锁定
L1/L2/L3 矩阵与 `tier`/`severity` 映射；`deploy/tests/alert-selftest.sh` 是可重复执行的
运维自测入口。

## 7. 已知限制

- `serve` 已提供注册/分发/健康、证书总数、逐证书到期秒数、看板派生状态/漂移与调度扫描
  耗时指标；p56 起 catalog 中全部 telemetry family 均已接线，订单、ACME、DNS 指标在配置
  `acme.cas` 并实际处理订单后产生样本。若将来新增预留 family，在对应生产路径接线前不会
  产生样本，状态见 [`TELEMETRY.md`](TELEMETRY.md) §2/§7。
- `certwarden_certificate_expiry_seconds` 由 `serve` 按 `dashboard.refresh_interval`
  从 SQLite 逐证书刷新，按主域名暴露；已吊销证书不产生序列，重复主域名取最早到期的一张。
  多 SAN 证书其余域名不在该序列中，单域名视图以看板 `names` 为准。
- `certwarden_http_request_duration_seconds` 是**最近一次**请求的 gauge，不是直方图；
  延迟分位数需要后续引入 histogram。
- 服务端 webhook 覆盖证书到期与续期失败；备份年龄、恢复演练结果等运维信号目前依赖
  `drill`/备份脚本退出码与外部监控，未纳入本规则文件。
- 本文档的锚点与指标名受测试保护；修改标题时同步更新 `runbook_url`。
