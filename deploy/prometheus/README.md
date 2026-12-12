# Prometheus 监控与告警样例

本目录提供 certwarden 的抓取示例和告警规则：

- `certwarden.rules.yaml`：可直接加载的 Prometheus 告警规则；
- [`../../docs/MONITORING.md`](../../docs/MONITORING.md)：按故障场景组织的指标、查询、处置与测试矩阵；
- 指标定义见 `internal/telemetry/telemetry.go`，HTTP 端点见 `internal/api`。

> **当前状态**：`serve` 仍为骨架，`/metrics` 已由 API 路由和 drill 验证，但生产进程尚未把所有业务指标接到调度器。规则可以安全加载，尚未接线的序列会在对应子系统上线后自动生效。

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
| `certwarden_certificate_expiry_seconds` | gauge | `domain` | 当前证书剩余秒数 | 待 `serve` 刷新 |
| `certwarden_renewals_total` | counter | `result` | 续期尝试次数（`succeeded` / `failed`） | 是（续期调度器） |
| `certwarden_orders_total` | counter | `status`、`challenge` | ACME 订单状态 | 待订单 worker 接线 |
| `certwarden_distribution_requests_total` | counter | `code` | agent 分发 API 响应码 | 待分发 API 接线 |
| `certwarden_dns_present_total` | counter | `provider`、`result` | DNS-01 present 结果 | 待 DNS 接线 |
| `certwarden_dns_present_seconds` | gauge | `provider`、`result` | 最近一次 DNS-01 耗时 | 待 DNS 接线 |
| `certwarden_dashboard_publish_total` | counter | `result` | 看板发布结果 | 待看板接线 |
| `certwarden_certificates_total` | gauge | `status` | 按生命周期统计的证书数 | 待 `serve` 刷新 |
| `certwarden_agent_last_seen_seconds` | gauge | `agent` | agent 最后上报 Unix 时间 | 待分发 API 接线 |
| `certwarden_health_checks_total` | counter | `status` | `/readyz` 聚合结果 | 待 `serve` 接线 |
| `certwarden_http_requests_total` | counter | `method`、`code` | HTTP 请求数 | 是（API 中间件） |
| `certwarden_http_request_duration_seconds` | gauge | `method`、`code` | 最近一次请求耗时 | 是（API 中间件） |

`warden-server drill` 会实际渲染 `/metrics` 文本并校验续期与到期序列存在，可作为监控接线的冒烟检查：

```bash
warden-server drill --json | grep -E '"metrics"|"status"'
```

## 3. 告警规则说明

| 告警 | 严重级别 | 触发条件 | 处置入口 |
|---|---|---|---|
| `CertwardenServerDown` | critical | `up{job="certwarden"} == 0` 持续 5m | 进程/unit/端口 |
| `CertwardenMetricsAbsent` | warning | 抓取目标消失 10m | 服务发现/scrape 配置 |
| `CertwardenReadinessFailing` | critical | blackbox `/readyz` 失败 5m | SQLite、master key、依赖 |
| `CertwardenHTTP5xxRatio` | warning | 5xx 比例 > 5% 持续 10m | API 日志 |
| `CertwardenCertificateExpiringSoon` | warning | 剩余 3–14 天 | 续期队列/凭据 |
| `CertwardenCertificateExpiryCritical` | critical | 剩余 < 3 天 | 立即排障/手工重签 |
| `CertwardenRenewalFailure` | warning | 1h 内至少 1 次续期失败 | `docs/DEPLOY.md` §5.5 |
| `CertwardenRenewalFailureRepeated` | critical | 6h 内至少 3 次续期失败 | ACME/DNS/网络 |
| `CertwardenOrderFailures` | warning | 1h 内失败订单 | ACME 订单日志 |
| `CertwardenDNSFailures` | warning | 15m 内 DNS-01 失败 | provider token/zone |
| `CertwardenDistributionErrors` | critical | 10m 内分发 5xx | 数据库/密钥/磁盘 |
| `CertwardenAgentStale` | warning | agent 15m 未上报 | 节点网络/token |
| `CertwardenDashboardPublishFailed` | warning | 1h 内发布失败 | 看板目标路径/权限 |

告警只负责发现问题；证书到期、续期失败和恢复演练的处置步骤见 [`../../docs/DEPLOY.md`](../../docs/DEPLOY.md)。

## 4. Alertmanager 路由示例

```yaml
route:
  receiver: certwarden-default
  routes:
    - matchers: [service="certwarden", severity="critical"]
      receiver: certwarden-oncall
      repeat_interval: 1h
    - matchers: [service="certwarden", severity="warning"]
      receiver: certwarden-chat
      repeat_interval: 4h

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
