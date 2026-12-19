# Prometheus 监控与告警样例

本目录提供 certwarden 的抓取示例和告警规则：

- `certwarden.rules.yaml`：可直接加载的 Prometheus 告警规则；
- [`../../docs/MONITORING.md`](../../docs/MONITORING.md)：按故障场景组织的指标、查询、处置与测试矩阵；
- 指标定义见 `internal/telemetry/telemetry.go`，HTTP 端点见 `internal/api`。

> **当前状态**：`/metrics` 由 `serve` 的 API 和后台 ACME 订单/续期 worker 共同更新；证书总数与调度扫描耗时由 `serve` 直接刷新，未配置 `acme.cas` 时也能产生。未配置 `acme.cas` 时只有分发/健康/容量指标，规则仍可安全加载。抓取地址需从容器可达（不要只绑定 `127.0.0.1`）。

## 1. 抓取 `/metrics`

`/metrics` 是 Prometheus 文本格式，默认监听在 `serve` 配置的 `127.0.0.1:8443`。生产环境应由内网 Prometheus 经 Nexus/私网访问，或由 Caddy 只暴露给受控来源。

```yaml
# prometheus.yml
scrape_configs:
  - job_name: certwarden
    metrics_path: /metrics
    scheme: http
    static_configs:
      - targets: ["127.0.0.1:8443"]
        labels:
          service: certwarden
          env: production

  # 可选：用 blackbox exporter 探测 /readyz 和 /healthz
  - job_name: certwarden-readyz
    metrics_path: /probe
    params:
      module: [http_2xx]
    static_configs:
      - targets: ["http://127.0.0.1:8443/readyz"]
    relabel_configs:
      - source_labels: [__address__]
        target_label: __param_target
      - source_labels: [__param_target]
        target_label: instance
      - target_label: __address__
        replacement: 127.0.0.1:9115
```

加载规则：

```yaml
# prometheus.yml
rule_files:
  - /etc/prometheus/rules/certwarden.rules.yaml
```

校验：

```bash
make prometheus-verify      # 指标/规则契约测试必跑；有 promtool 时追加语法校验
promtool check rules deploy/prometheus/certwarden.rules.yaml
curl -fsS http://127.0.0.1:8443/metrics | head
```

## 2. 指标清单

| 指标 | 类型 | 标签 | 含义 | 当前是否自动产生 |
|---|---|---|---|---|
| `certwarden_certificate_expiry_seconds` | gauge | `domain` | 当前证书剩余秒数 | 是（`serve` 按 `dashboard.refresh_interval` 刷新；已吊销证书不产生序列） |
| `certwarden_renewals_total` | counter | `result` | 续期尝试次数（`succeeded` / `failed`） | 是（续期调度器） |
| `certwarden_scheduler_tick_seconds` | gauge | — | 最近一次续期扫描耗时（秒） | 是（续期调度器） |
| `certwarden_orders_total` | counter | `status`、`challenge` | ACME 订单状态 | 是（ACME 订单 worker） |
| `certwarden_acme_attempts_total` | counter | `ca`、`result` | 每次 CA 签发尝试（含重试/熔断） | 是（ACME 签发器） |
| `certwarden_acme_fallbacks_total` | counter | `from`、`to` | 主 CA 到备用 CA 的切换 | 是（ACME 签发器） |
| `certwarden_distribution_requests_total` | counter | `code` | agent 分发 API 响应码 | 是（`/v1/agent/` 路由，含认证失败） |
| `certwarden_dns_present_total` | counter | `provider`、`result` | DNS-01 present 结果 | 是（ACME DNS-01 solver） |
| `certwarden_dns_present_seconds` | gauge | `provider`、`result` | 最近一次 DNS-01 耗时 | 是（ACME DNS-01 solver） |
| `certwarden_dashboard_publish_total` | counter | `result` | 看板发布结果 | 是（dashboard 发布器） |
| `certwarden_dashboard_certificates_total` | gauge | `state` | 看板派生状态计数（`ok`/`warning`/`critical`/`expired`/`revoked`） | 是（`serve` 按 refresh_interval 刷新） |
| `certwarden_dashboard_drift_total` | gauge | — | 至少一个 agent 版本/指纹漂移的证书数 | 是（`serve` 按 refresh_interval 刷新） |
| `certwarden_certificates_total` | gauge | `status` | 按生命周期统计的证书数 | 是（`serve` 按 refresh_interval 统计） |
| `certwarden_agents_total` | gauge | `status` | 按生命周期统计的 agent 数（`active` / `revoked`） | 是（`serve` 按 refresh_interval 从 SQLite 统计） |
| `certwarden_agent_last_seen_seconds` | gauge | `agent` | agent 最后上报 Unix 时间（取最近一次 sync/report，缺失时回退到注册时间） | 是（`serve` 按 refresh_interval 刷新；已吊销/删除 agent 不产生序列） |
| `certwarden_health_checks_total` | counter | `status` | `/readyz` 聚合结果 | 是（每次 readiness 探针） |
| `certwarden_alerts_total` | gauge | `status` | 告警生命周期状态计数（`firing` / `acknowledged` / `resolved`） | 是（`serve` 按 refresh_interval 从 SQLite 投影） |
| `certwarden_alert_silences_total` | gauge | — | 当前生效的告警 silence 数 | 是（`serve` 按 refresh_interval 从 SQLite 投影） |
| `certwarden_renewal_duration_seconds` | gauge | `result` | 最近一次续期尝试耗时（秒，`result` 含 `timeout`） | 是（续期调度器） |
| `certwarden_http_requests_total` | counter | `method`、`code` | HTTP 请求数 | 是（API 中间件） |
| `certwarden_http_request_duration_seconds` | gauge | `method`、`code` | 最近一次请求耗时 | 是（API 中间件） |

`certwarden_dashboard_certificates_total` 与看板 `status.json` 的 `summary` 使用同一套
`dashboard.Evaluate`（同一组 `dashboard.thresholds`、同一时钟），因此可以直接对账：
`sum by (state) (certwarden_dashboard_certificates_total)` 应等于页面上的
ok/warning/critical/expired/revoked 计数。`certwarden_certificate_expiry_seconds`
按主域名暴露，已吊销证书不产生序列，避免已吊销证书继续触发到期告警；重复主域名取
最早到期的一张。刷新周期统一为 `dashboard.refresh_interval`（默认 60s），删除的证书
会随整族替换从 `/metrics` 消失。

`certwarden_agents_total{status}` 与 `certwarden_agent_last_seen_seconds{agent}` 来自同一
次 SQLite 投影。最后上报时间取 agent 自身的 `last_seen_at` 与最近一次安装报告时间的较大
值，两者都为空时回退到注册时间；已吊销 agent 计入 `status="revoked"` 但不进入 last-seen
序列，删除或吊销后的标签会随整族替换消失，避免 `CertwardenAgentStale` 对主动下线的节点
持续告警。

`warden-server drill` 会实际渲染 `/metrics` 文本并校验续期与到期序列存在，可作为监控接线的冒烟检查：

```bash
warden-server drill --json | grep -E '"metrics"|"status"'
```

## 3. 告警规则说明

三条运维主线（证书到期、续期失败、服务不可用）都使用 **L1 → L2 → L3** 三级升级：

| 等级 | `severity` | 含义 | 建议路由 |
|---|---|---|---|
| L1 | `info` | 早期信号，记录/聊天通知，不呼叫 | chat，`repeat_interval: 12h` |
| L2 | `warning` | 服务降级或单次失败，数小时内处理 | chat/值班，`repeat_interval: 4h` |
| L3 | `critical` | 不可用、即将过期或连续失败，立即处理 | on-call，`repeat_interval: 1h` |

同一信号的低等级会被高等级抑制：严重事件触发时不会重复发送低级告警。`scenario` 标签标识主线，
`tier` 标签用于 Alertmanager 路由和自测脚本，两个标签都由
`deploy/prometheus/rules_contract_test.go` 锁定。

| 告警 | 等级 | 严重级别 | `scenario` | 触发条件 | 处置入口 |
|---|---|---|---|---|---|
| `CertwardenServiceDegraded` | L1 | info | service-unavailable | 5xx 比例 1%–5% 持续 15m | API 日志/依赖延迟 |
| `CertwardenHTTP5xxRatio` | L2 | warning | service-unavailable | 5xx 比例 > 5% 持续 10m | API 日志 |
| `CertwardenMetricsAbsent` | L2 | warning | service-unavailable | 抓取目标消失 10m | 服务发现/scrape 配置 |
| `CertwardenServerDown` | L3 | critical | service-unavailable | `up{job="certwarden"} == 0` 持续 5m | 进程/unit/端口 |
| `CertwardenReadinessFailing` | L3 | critical | service-unavailable | blackbox `/readyz` 失败 5m | SQLite、master key、依赖 |
| `CertwardenCertificateExpiringInfo` | L1 | info | certificate-expiry | 剩余 14–30 天 | 确认续期计划 |
| `CertwardenCertificateExpiringSoon` | L2 | warning | certificate-expiry | 剩余 3–14 天 | 续期队列/凭据 |
| `CertwardenCertificateExpiryCritical` | L3 | critical | certificate-expiry | 剩余 < 3 天 | 立即排障/手工重签 |
| `CertwardenRenewalFailureRecent` | L1 | info | renewal-failure | 6h 内失败过，但 1h 内无新增 | 确认已恢复/观察下个窗口 |
| `CertwardenRenewalFailure` | L2 | warning | renewal-failure | 1h 内至少 1 次失败，且 6h 内 < 3 次 | `docs/DEPLOY.md` §5.5 |
| `CertwardenRenewalFailureRepeated` | L3 | critical | renewal-failure | 6h 内至少 3 次续期失败 | ACME/DNS/网络 |
| `CertwardenRenewalStalled` | L3 | critical | renewal-failure | 有证书剩余 < 7 天，但 24h 内没有任何续期尝试 | [`RUNBOOK.md` §4](../../docs/RUNBOOK.md#4-证书续期与监控) |
| `CertwardenRenewalStorm` | L2 | warning | renewal-failure | 10m 内尝试 > 20 次且超过活跃证书数的 10% | [`RUNBOOK.md` §6.4](../../docs/RUNBOOK.md#64-并发续期风暴) |
| `CertwardenOrderFailures` | L2 | warning | acme-orders | 1h 内失败订单 | ACME 订单日志 |
| `CertwardenACMFallback` | L2 | warning | acme-fallback | 15m 内发生 CA 切换 | 主 CA 状态/网络/rate limit |
| `CertwardenACMECircuitOpen` | L2 | warning | acme-degraded | 15m 内有 CA 被熔断跳过 | 主 CA 恢复/`acme.failover` 配置 |
| `CertwardenDNSFailures` | L2 | warning | dns-01 | 15m 内 DNS-01 失败 | provider token/zone |
| `CertwardenDistributionErrors` | L3 | critical | distribution | 10m 内分发 5xx | 数据库/密钥/磁盘 |
| `CertwardenAgentStale` | L2 | warning | agent | agent 15m 未上报 | 节点网络/token |
| `CertwardenDashboardPublishFailed` | L2 | warning | dashboard | 1h 内发布失败 | 看板目标路径/权限 |
| `CertwardenCertificateInventoryLarge` | L1 | info | capacity | 活跃证书 >= 50000 持续 1h | [`RUNBOOK.md` §7](../../docs/RUNBOOK.md#7-容量与规模) |
| `CertwardenCertificateInventoryShard` | L2 | warning | capacity | 活跃证书 >= 100000 持续 1h | [`RUNBOOK.md` §7](../../docs/RUNBOOK.md#7-容量与规模) |
| `CertwardenSchedulerTickSlow` | L2 | warning | capacity | 扫描耗时 > 30s 持续 10m | [`RUNBOOK.md` §7](../../docs/RUNBOOK.md#7-容量与规模) |

`scenario=capacity` 的三条容量告警独立于三级主线：它们只在规模或扫描耗时越线时提示，
不参与证书到期/续期失败/服务不可用的抑制链，阈值来自 p20 容量基准，
处置与复测命令见 [`../../docs/RUNBOOK.md` §7](../../docs/RUNBOOK.md#7-容量与规模)。

`CertwardenRenewalStalled` 与 `CertwardenRenewalStorm` 是续期**异常**信号，补充只看失败次数的
盲区：前者发现“有临期证书但调度器完全没尝试续期”，后者发现重试/重复调度导致的尝试量放大。
两者仍归入 `scenario=renewal-failure`，与失败告警共享 L1/L2/L3 升级与抑制链。

告警只负责发现问题；证书到期、续期失败和恢复演练的处置步骤见 [`../../docs/DEPLOY.md`](../../docs/DEPLOY.md)。

### 3.1 告警规则自测

```bash
# Go 契约测试：指标/标签、三级矩阵、文档覆盖、runbook 链接
go test ./deploy/prometheus -v

# 一键自测：Go 契约测试 + promtool（已安装时）+ alert-test payload
make alert-selftest

# 只做 Prometheus 官方校验（需要 promtool）
promtool check rules deploy/prometheus/certwarden.rules.yaml
```

`deploy/tests/alert-selftest.sh` 会验证三条主线各自具备 L1/L2/L3、`tier` 与
`severity` 一致、每个 `runbook_url` 可访问，并调用 `warden-server alert-test --dry-run`
检查 info/warning/critical 三种严重度的 webhook payload。未安装 `promtool` 时脚本会
明确跳过官方校验而不是静默通过；设置 `ALERT_SELFTEST_STRICT=1` 可把跳过当作失败。

## 4. Alertmanager 路由示例

```yaml
route:
  receiver: certwarden-default
  routes:
    - matchers: [service="certwarden", tier="L3"]
      receiver: certwarden-oncall
      repeat_interval: 1h
    - matchers: [service="certwarden", tier="L2"]
      receiver: certwarden-chat
      repeat_interval: 4h
    - matchers: [service="certwarden", tier="L1"]
      receiver: certwarden-chat
      repeat_interval: 12h

receivers:
  - name: certwarden-default
    webhook_configs:
      - url: https://alerts.example.com/certwarden
  - name: certwarden-oncall
    webhook_configs:
      - url: https://oncall.example.com/certwarden
  - name: certwarden-chat
    webhook_configs:
      - url: https://chat.example.com/hooks/certwarden
```

certwarden 自身的续期失败 webhook（`server.yaml` 的 `alerts` 段）与 Prometheus/Alertmanager 是两条独立通道：前者由服务端直接推送，后者依赖指标抓取。生产建议同时启用。

可直接启动的 Prometheus + Alertmanager + receiver 参考栈见
[`../monitoring/README.md`](../monitoring/README.md)；`make monitoring-integration` 会校验路由、
三种严重度投递和 Alertmanager v4 payload。
