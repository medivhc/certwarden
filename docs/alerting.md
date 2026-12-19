# 告警与通知

本文说明 certwarden 服务端的到期分级告警规则、通知渠道抽象、tracekit 事件和运维自检方法。
Prometheus/Alertmanager 侧的指标告警见 [`MONITORING.md`](MONITORING.md)，三者是独立通道，生产环境建议同时启用。

## 1. 组成

```
server.yaml
  └─ alerts
       ├─ rules_file / rules   → 到期前 N 天分级规则（落盘 YAML）
       ├─ webhooks[] / webhook_url → Webhook 渠道（json/slack/discord/teams/ntfy/pagerduty）
       ├─ smtp                 → SMTP 渠道（纯文本邮件）
       ├─ title_template / message_template → 通知模板
       └─ repeat_interval / throttle_interval / max_per_interval → 重复与节流

SQLite alert_state / alert_silences
  → 告警生命周期（firing / acknowledged / resolved、静默、恢复记录）

rules / renewal / drill
  └─ tracekit NDJSON          → 结构化事件（alert.certificate.expiring / alert.certificate.recovered /
                                alert.renewal.failed / alert.renewal.recovered / drill.result）
```

一次事件会扇出到所有已启用渠道。任一渠道失败只记录日志并继续投递其他渠道，不会阻塞续期、ACME 或 HTTP 请求。tracekit 事件与通知渠道相互独立，见 §5。
通知渠道外层由生命周期管理器（§4.4）统一做确认、静默、去重、重复与恢复通知；状态持久化在
SQLite 的 `alert_state` / `alert_silences` 表，`serve` 与 `warden-server alerts` CLI 共享同一份状态。

## 2. 到期分级规则

### 2.1 默认规则

未配置 `rules_file` 或 `rules` 时使用内置阶梯：

| 规则 | `days_before` | `severity` |
|---|---|---|
| `expiring-30d` | 30 | `info` |
| `expiring-14d` | 14 | `warning` |
| `expiring-7d` | 7 | `critical` |
| `expiring-1d` | 1 | `critical` |

### 2.2 规则文件格式

推荐把规则作为受版本管理的 YAML 落盘，并在 `server.yaml` 中引用：

```yaml
# /etc/certwarden/alert-rules.yaml
rules:
  - name: expiring-30d
    days_before: 30
    severity: info
  - name: expiring-14d
    days_before: 14
    severity: warning
  - name: expiring-7d
    days_before: 7
    severity: critical
  - name: expiring-1d
    days_before: 1
    severity: critical
```

```yaml
# /etc/certwarden/server.yaml
alerts:
  rules_file: /etc/certwarden/alert-rules.yaml
```

约束：

- `name` 必填且全局唯一；
- `days_before` 必须是非负整数，且同一阶梯内不能重复；
- `severity` 只能是 `info`、`warning`、`critical`；
- `rules_file` 与内联 `rules` 互斥，避免文件被旧的内联值静默覆盖；
- 空规则列表无效；需要关闭到期告警时不要配置任何通知渠道，或保留默认规则但不配置渠道。

仓库内示例：[`deploy/examples/alert-rules.yaml`](../deploy/examples/alert-rules.yaml)。

### 2.3 匹配语义

调度器每轮扫描 `max(days_before)` 天内的活跃证书，按剩余时间向上取整计算 `days_left`，然后选择**最紧急**的匹配规则（即 `days_before` 最小的规则）：

| 剩余时间 | 命中规则 | 事件严重度 |
|---|---|---|
| `<= 30d` 且 `> 14d` | `expiring-30d` | `info` |
| `<= 14d` 且 `> 7d` | `expiring-14d` | `warning` |
| `<= 7d` 且 `> 1d` | `expiring-7d` | `critical` |
| `<= 1d` | `expiring-1d` | `critical` |

同一证书只在**首次命中某条规则**时发送一次；跨到更紧急的规则会再次发送，实现升级提醒。
调度器内的 `expirySent` 仍记录本轮已投递的档位，避免每轮扫描重复触发；真正的去重、重复
和恢复语义由 SQLite 中的告警生命周期记录承担：

- 服务重启后调度器会重新触发一次当前档位，生命周期按 `min_interval` 去重，不会重复轰炸；
- 跨档位时旧档位的记录静默标记 `resolved`（原因 `superseded by rule <name>`），新档位单独建记录；
- 证书续期成功或移出最宽窗口后，生命周期发送 `certificate.recovered` 并把记录标记 `resolved`；
- 确认（ack）和静默（silence）写入数据库，重启后仍然有效，`warden-server alerts` 可以在线修改。

事件类型固定为 `certificate.expiring`，payload 中的 `rule` 字段给出命中的规则名。

### 2.4 与 check 巡检共用阈值

`warden-server check` 默认使用 Prometheus 的 14 天/3 天两档；传入 `--rules-file` 时会读取与
`alerts.rules_file` 相同的 YAML：最宽的非 `critical` 档作为 WARN 边界，最宽的 `critical`
档作为 FAIL 边界。默认阶梯（30/14/7/1）因此推导为 WARN 30 天、FAIL 7 天。显式
`--warn-days`/`--critical-days` 仍可覆盖推导值。

```bash
# webhook 到期告警与 on-call 巡检使用同一份规则
sudo warden-server check --data-dir /var/lib/certwarden \
  --rules-file /etc/certwarden/alert-rules.yaml
```

Prometheus 规则是独立通道，阈值直接写在
[`deploy/prometheus/certwarden.rules.yaml`](../deploy/prometheus/certwarden.rules.yaml)；修改
规则文件时同步检查 `check` 的默认值与文档，避免两条通道的到期窗口漂移。

### 2.5 阈值与升级路径

单页阈值对账表（webhook / `check` / Prometheus / Alertmanager）见
[`alert-thresholds.md`](alert-thresholds.md)，可用 `make alert-threshold-drill` 跑边界日
演练与规则契约；本节说明通道差异与升级时限。

服务端 webhook/SMTP 与 Prometheus 是独立通道，阈值和升级语义不同；值班时应以**事件的实际
severity/tier 和下方阈值**为准，不要把“已收到通知”当成“已处置”。服务端 payload 本身没有
`tier` 标签，续期失败按剩余天数（向上取整）映射到 L2/L3；webhook 的到期 L3 边界是 ≤7d，
Prometheus 的到期 L3 边界是 <3d，3–7d 区间两侧等级可能不同：

| 通道/事件 | 级别 | 触发阈值 | 建议通知 | 首响与升级 |
|---|---|---|---|---|
| Webhook `certificate.expiring` | L1 `info` | 剩余 `≤30d` 且 `>14d`（`expiring-30d`） | chat/邮件 | 当班确认续期计划；24h 内无需呼叫 |
| Webhook `certificate.expiring` | L2 `warning` | 剩余 `≤14d` 且 `>7d`（`expiring-14d`） | chat/值班 | 4h 内确认续期任务、ACME/DNS 凭据；未缓解升级 L3 |
| Webhook `certificate.expiring` | L3 `critical` | 剩余 `≤7d`（`expiring-7d`/`expiring-1d`） | on-call | 立即处置并准备手工重签；1h 未恢复升级事故 |
| Webhook `renewal.failed` | L2 `error` | 续期失败且剩余 `>7d` | chat/值班 | 4h 内定位 `renewal_id`、CA/DNS/网络 |
| Webhook `renewal.failed` | L3 `critical` | 续期失败且剩余 `≤7d` | on-call | 立即按 [`RUNBOOK.md` §6.1](RUNBOOK.md#61-ca-断连) / [§6.4](RUNBOOK.md#64-并发续期风暴) 处置 |
| Prometheus `tier=L1` | `info` | 到期 `14–30d`；5xx `1%–5%`；6h 内有失败但 1h 无新增；容量 ≥50k | chat | 记录并观察，12h 重复 |
| Prometheus `tier=L2` | `warning` | 到期 `3–14d`；5xx `>5%`；1h 内单次续期失败；10m 续期尝试异常放大；其它 warning | chat/值班 + 工单 | 4h 内处理；未缓解升级 L3 |
| Prometheus `tier=L3` | `critical` | 到期 `<3d`；服务宕机/readiness 失败；6h 内 ≥3 次续期失败；临期但 24h 无尝试；分发 5xx | on-call 呼叫 | 立即处理，1h 重复直到恢复 |

> **同一证书可能两侧等级不同。** 例如剩余 5 天时，webhook 已按 `expiring-7d` 发 L3
> `critical`，而 Prometheus 仍在 `3–14d` 的 L2 `warning`；单次续期失败在 webhook 是 L2
> `error`，在 Prometheus 若 1h 内无新增则是 L1 `info`。按收到的实际 `severity`/`tier`
> 执行对应时限，不要用一侧覆盖另一侧。

**升级路径**（与 [`deploy/monitoring/alertmanager.yml`](../deploy/monitoring/alertmanager.yml) 的
`tier` 路由和 inhibit 规则一致）：

1. **L1 → 值班 chat**：不呼叫，当班在 24h 内确认并记录；重复间隔 12h。
2. **L2 → 值班 chat + 工单**：4h 内给出处置或缓解结论；未缓解升级 L3，重复间隔 4h。
3. **L3 → on-call 呼叫**：立即响应；1h 内未恢复升级到事故指挥官/发布负责人，并冻结相关发布，
   重复间隔 1h。
4. 同一 `scenario` 的 L3 抑制 L1/L2（Alertmanager inhibit），避免一次事故多次呼叫；
   webhook/SMTP 没有自动抑制，按 `type + certificate_id` 和 `min_interval` 去重。
5. 升级时附证据：最近一条 `drill.result`、`warden-server check --json`、`/metrics` 关键序列
   和 webhook/trace 片段；不要只贴退出码。

收到告警后的 ack/silence/recovery 操作顺序、恢复验证和常见误操作见
[`runbook-alert-escalation.md`](runbook-alert-escalation.md)（
[`RUNBOOK.md` §5.1](RUNBOOK.md#51-告警处置与升级决策树ack--silence--recovery) 的独立可打印版）；
本节只定义等级和时限。

Prometheus 的完整阈值、`scenario`/`tier` 矩阵和 Alertmanager 路由示例见
[`MONITORING.md` §1.1](MONITORING.md#11-三级告警升级)、
[`deploy/prometheus/README.md` §3](../deploy/prometheus/README.md#3-告警规则说明) 和规则文件本身。
修改任一侧阈值时，必须同步另一侧文档和 `check` 的默认/`--rules-file` 推导值。

## 3. 配置参考

```yaml
alerts:
  # Webhook 渠道。推荐用 webhooks[] 配多个接收端；webhook_url 保留兼容。
  # webhook_url 与 webhooks 互斥，不要同时配置。
  webhooks:
    - name: slack-oncall
      url: "https://hooks.slack.com/services/T000/B000/XXXX"
      format: slack
      events: ["certificate.expiring", "renewal.failed", "certificate.recovered", "renewal.recovered"]
    - name: ntfy-chat
      url: "https://ntfy.example.com/certwarden"
      format: ntfy
      headers:
        Authorization: "Bearer <topic-token>"
    - name: generic-json
      url: "https://events.example.com/certwarden"
      format: json

  # 兼容旧配置：单 webhook，JSON payload。
  # webhook_url: "https://ntfy.example.com/certwarden"
  # headers:
  #   Authorization: "Bearer <topic-token>"

  # 规则来源：二选一。都留空则使用内置默认阶梯。
  rules_file: /etc/certwarden/alert-rules.yaml
  rules: []

  # 去重、重复、节流、保留与投递参数。
  min_interval: "1h"          # 同一告警记录的最小通知间隔；0s 关闭
  repeat_interval: "0s"       # 未确认的 firing 告警重复提醒；0s 关闭
  throttle_interval: "1m"     # 通知预算窗口
  max_per_interval: 30        # 每个窗口最多通知数；0 关闭预算
  retention: "168h"           # resolved 记录保留时长；0 永久保留
  timeout: "10s"
  max_retries: 3
  queue_size: 128

  # 可选通知模板。数据源见 §4.4；模板在配置加载时编译，语法错误会阻止启动。
  title_template: "[{{.Severity}}] {{.Title}}"
  message_template: "{{.Message}}\nrule={{.Rule}} domain={{.PrimaryDomain}} days_left={{.DaysLeft}}"

  # SMTP 渠道；enabled 为 true 时必须提供 host/from/to。
  smtp:
    enabled: true
    host: "smtp.example.com"
    port: 587
    username: "certwarden"
    password_file: /run/secrets/smtp-password
    # password_env: CERTWARDEN_SMTP_PASSWORD
    from: "certwarden@example.com"
    to:
      - "oncall@example.com"
    tls: "starttls"          # starttls | implicit | none
    subject_prefix: "[certwarden] "
    timeout: "10s"
    queue_size: 128
```

| 字段 | 默认 | 说明 |
|---|---|---|
| `webhook_url` | 空 | 兼容旧配置的单 Webhook；与 `webhooks` 互斥 |
| `webhooks[]` | 空 | 多 Webhook 列表：`name`、`url`、`format`、`headers`、`events` |
| `webhooks[].format` | `json` | `json`、`slack`、`discord`、`teams`、`ntfy`、`pagerduty` |
| `webhooks[].events` | 空 | 只投递列出的事件类型；空表示全部 |
| `rules_file` | 空 | 规则 YAML 路径；与 `rules` 互斥 |
| `rules` | 空 | 内联规则，适合测试；生产建议用文件 |
| `min_interval` | `1h` | 生命周期去重与 trace 冷却窗口（`type + certificate_id`）；`0s` 关闭 |
| `repeat_interval` | `0s` | 未确认、未静默的 firing 告警重复提醒间隔；`0s` 关闭 |
| `throttle_interval` | `1m` | 通知预算窗口；`max_per_interval > 0` 时生效 |
| `max_per_interval` | `0` | 每个窗口的最大通知数；`0` 关闭预算 |
| `retention` | `168h` | resolved 告警记录保留时长；`0s` 永久保留 |
| `title_template` / `message_template` | 空 | 通知标题/正文模板，见 §4.4 |
| `timeout` | `10s` | Webhook 单次 HTTP 或 SMTP 单次投递超时 |
| `max_retries` | `3` | Webhook 首次失败后的额外重试次数，指数退避，单次上限 30s |
| `queue_size` | `128` | Webhook 内存队列上限 |
| `headers` | 空 | 兼容旧配置的 Webhook 静态请求头 |
| `smtp.enabled` | `false` | 必须显式为 `true` 才启用 SMTP |
| `smtp.port` | 按 TLS 推导 | `starttls`→587，`implicit`→465，`none`→25 |
| `smtp.password_file` / `smtp.password_env` | 空 | 密码来源，二者互斥；禁止在 YAML 内写明文密码 |
| `smtp.tls` | `starttls` | `starttls`、`implicit`（SMTPS）、`none`（仅限本机测试） |
| `smtp.queue_size` | `128` | SMTP 异步队列上限 |

`server.yaml` 中的 `password_file`、`password_env` 和 `webhook_url` 在 `MarshalServer`/诊断输出中会被脱敏。

## 4. 渠道行为

### 4.1 Webhook

- 异步、非阻塞：续期路径只入队；
- 队列满返回 `ErrQueueFull`，记录 warning，不阻塞调用方；
- 2xx 视为成功，其他状态码触发重试；
- 渠道内仍按 `type + certificate_id` 在 `min_interval` 内去重，生命周期层再按告警记录去重；
- `format: json` 请求体是单个 JSON 对象，`Content-Type: application/json`；
- `slack`/`discord` 使用 `{"text": ...}` / `{"content": ...}`；`teams` 使用 MessageCard；
- `ntfy` 以纯文本正文发送，并把标题和优先级放入 `Title`/`Priority` 头；
- `pagerduty` 使用 Events API：firing 为 `trigger`，恢复事件为 `resolve`，`dedup_key` 按证书聚合。

### 4.2 SMTP

- 同步实现 + 异步队列包装，网络抖动不会卡住续期；
- 支持 STARTTLS（默认）、隐式 TLS 和明文（仅本机测试）；
- 纯文本 UTF-8 邮件，主题为 `subject_prefix + title`；
- 使用 `smtp.PlainAuth`，仅在提供 `username` 时启用；
- 密码只从文件或环境变量读取，并在读取后去掉行尾换行。

### 4.3 Fan-out

同时配置多个 Webhook 和 SMTP 时，每个渠道各自拥有独立队列。某个渠道失败不会影响其他渠道；`Fanout.Notify` 会聚合错误供日志记录，但不会把错误传播回续期主流程。

### 4.4 告警生命周期（ack / silence / recovery）

`serve` 在真实渠道外包装 `alerts.Lifecycle`；所有状态写入 SQLite，CLI 与运行中的服务共享：

| 能力 | 行为 |
|---|---|
| 去重 | 同一告警记录在 `min_interval` 内只通知一次；严重度升级立即放行 |
| 重复 | `repeat_interval > 0` 时，`firing` 且未确认/未静默的告警按间隔重发 |
| 节流 | `max_per_interval` 限制 `throttle_interval` 窗口内的通知总数，超限返回 `ErrThrottled` 并在下轮重试 |
| 确认 | `ack` 后同级别事件不再通知；升级到更高 severity 会清除确认并重新通知 |
| 静默 | 按 `type`/`certificate_id`/`rule`/`primary_domain`/`severity` 任意组合匹配，到期自动失效 |
| 恢复 | 证书离开最宽到期窗口或续期成功时发送 `certificate.recovered` / `renewal.recovered`；跨档位只静默关闭旧档位（`superseded by rule <name>`），不额外发恢复。恢复通知不受确认/静默影响 |
| 保留 | resolved 记录超过 `retention` 后由调度 tick 清理 |

模板数据（`text/template`，缺失字段按零值）：

```text
{{.Type}} {{.Severity}} {{.CertificateID}} {{.PrimaryDomain}} {{.Rule}}
{{.DaysLeft}} {{.NotAfter}} {{.RenewalID}} {{.Trigger}} {{.Error}}
{{.Title}} {{.Message}} {{.SentAt}} {{.Event}}
```

`NotAfter` 和 `SentAt` 已格式化为 RFC3339，`DaysLeft` 是按剩余时长向上取整的整数（与到期
规则同一口径）；`.Event` 保留原始结构体。

运维命令（无需重启 `serve`）：

```bash
# 当前 firing / acknowledged / resolved；--json 给脚本或工单系统
warden-server alerts list --status firing
warden-server alerts list --certificate cert_... --json

# 确认并写入备注（只影响未 resolved 的记录）
warden-server alerts ack --certificate cert_... --by oncall --note 'OPS-42'

# 静默 2 小时，或到指定时间
warden-server alerts silence --domain example.com --for 2h --by oncall --note 'DNS maintenance'
warden-server alerts silences
warden-server alerts unsilence --id sil_...

# 人工关闭一条已知已恢复的告警（不发恢复通知）
# 文本 list 输出的 key 已经是可复制的转义形式，用单引号传入；
# 不要用 $'...\x00...'，shell 会在第一个 NUL 处截断 argv。
warden-server alerts resolve --key 'certificate.expiring\x00cert_...\x0030d' --reason renewed
```

确认只抑制同级重复；severity 升级会清除确认并重新通知。静默到期后自动失效，恢复事件仍会投递
（便于确认修复），随后记录状态变为 `resolved`。`alerts` 命令直接读写数据库，不需要 master key，
也不要求 `serve` 在运行；但恢复/重复/节流逻辑由 `serve` 的调度 tick 驱动。

值班走查补充：

- **`--key` 的分隔符。** 告警 key 由 `type \x00 certificate_id \x00 rule` 组成，而进程参数不能
  携带原始 NUL。CLI 在读取 `--key` 时会把字面量 `\x00` / `\u0000` 还原为 NUL，文本
  `alerts list` 也以同样的转义形式打印 key，便于复制。不要用 `$(... | jq -r .key)`：shell
  命令替换会丢弃 NUL，最终只得到截断的 key。能用 `--type/--certificate/--rule/--domain/--severity`
  精确定位时优先用过滤器。
- **已 resolved 的记录。** `ack`/`resolve` 只处理 firing/acknowledged 记录；对已 resolved 的
  记录再执行会以 `alerts: alert not found` 退出 1，这不是数据库损坏。`ack` 会确认所有命中且
  未 resolved 的记录。
- **不要用 resolve 代替恢复验证。** CLI `resolve` 只改状态、不发通知；恢复通知必须由 `serve`
  的调度 tick 观察到证书离开到期窗口或续期成功后发出。若条件再次出现，`Notify` 会把 resolved
  记录重新打开为 firing 并重新通知。
- **静默是匹配器，不要求当前有命中。** 为未来的续期窗口预建静默是合法的；删除不存在的
  silence id 会以 `alerts: silence "..." not found` 退出 1。
- **JSON 输出与日志分流。** `alerts ... --json` 的 JSON 只写 stdout；`alerts silence` 仍会在
  stderr 打一行 `INFO alerts: silenced ...`，脚本应只解析 stdout（或重定向 stderr）。

完整值班决策树和升级时限见
[`runbook-alert-escalation.md`](runbook-alert-escalation.md) 与
[`RUNBOOK.md` §5.1](RUNBOOK.md#51-告警处置与升级决策树ack--silence--recovery)。

生命周期端到端回归由 `make alert-lifecycle-e2e` 覆盖：真实 SQLite、模板渲染、HTTP webhook，
包含基线链路与 ≥3 个独立场景（ack+重启、silence+recovery、renewal recovery、跨档位静默关闭），
并断言恢复事件不受确认/静默影响。GA 候选的完整门禁与证据记录见
[`acceptance/p33-ga-rc.md`](acceptance/p33-ga-rc.md)，p38 场景矩阵见
[`acceptance/p38-ga-ops-e2e.md`](acceptance/p38-ga-ops-e2e.md)。

## 5. tracekit 事件（结构化证据）

除 webhook/SMTP 外，告警规则还会把关键事件写入 tracekit NDJSON。该通道**不依赖任何
通知渠道**：即使 `webhook_url` 和 `smtp.enabled` 都为空，`rules_file` 命中的到期档位和
续期失败仍会产生事件，方便日志平台、看板和事故复盘使用同一份结构化证据。

默认写入 `./out/trace.ndjson`（tracekit 会按段轮转为 `out/tracekit-*.ndjson`），可用
`CERTWARDEN_TRACE_DIR`、`CERTWARDEN_TRACE_PATH`、`CERTWARDEN_TRACE_LEVEL` 控制；
`CERTWARDEN_TRACE=off` 可完全关闭。生产建议把目录放到持久化磁盘并配置轮转。

| 事件名 | 触发点 | 关键字段 | trace level |
|---|---|---|---|
| `alert.certificate.expiring` | 证书进入或升级到更紧急的到期档位 | `alert_type`、`severity`、`certificate_id`、`primary_domain`、`rule`、`days_left`、`not_after` | 按 severity：`info`/`warn`/`error` |
| `alert.renewal.failed` | 续期被标记 `failed`，无论是否配置通知渠道 | `alert_type`、`severity`、`certificate_id`、`renewal_id`、`trigger`、`error`；证书行可读时追加 `days_left`、`not_after` | `error`（剩余 ≤7 天时 payload severity 为 `critical`） |
| `drill.result` | 每次 `warden-server drill` 结束，成功或失败都发 | `ok`、`certificate_id`、`initial_version`、`renewed_version`、`renewals`、`initial_not_after`、`renewed_not_after`、`simulated_at`、`duration_ms` | `info`（成功）/`error`（失败） |

约定：

- `alert_type` 保留 webhook payload 的原始 `type`，便于告警和 trace 对账；
- 到期事件只在**档位变化**时写入，与服务端通知的去重语义一致；webhook 投递失败会在下轮
  重试同一档位。trace 记录的是**投递尝试**：投递失败也写 trace，只有成功后才记录
  `expirySent`，避免把未送达的档位误记为已处理；
- `alert.renewal.failed` 的 trace 与 webhook 共用 `alerts.min_interval` 的
  `type + certificate_id` 冷却窗口，续期重试风暴不会按重试次数放大 trace 流量；
- 续期失败告警不依赖数据库写成功：证书行无法读取时仍按 `renewal.certificate_id` 发送
  `alert.renewal.failed`，省略 `days_left`/`not_after` 且 severity 固定为 `error`；终态
  `failed` 行持久化失败时也会发送一条告警，`error` 字段带 `persist failure` 原因；
- 生命周期在发送恢复事件时额外写入 `alert.certificate.recovered` / `alert.renewal.recovered`，
  字段与对应的 firing 事件一致（`certificate_id`、`primary_domain`、`rule`、`renewal_id`）；
  `min_interval: 0s` 同时关闭两边的去重；
- `drill.result` 由 drill 的 `defer` 终态写入，`master-key` 等早期步骤失败也会留下事件；域名、
  步骤和错误详情仍以 drill 的 JSON/Markdown 报告为准；
- tracekit 单事件 KV 上限为 256 字节：证书 ID、级别、规则名、`days_left`、`not_after` 优先写入，
  `error` 等自由文本最后写入；超限时事件带 `trunc_kv: true` 并丢弃后续字段；
- 事件只包含证书元数据、版本号和截断错误，不包含私钥、token 或 DNS 凭据。

查询示例（NDJSON 每行一个 JSON 对象；字段为 `event` 和 `kv`）：

```bash
# 最近一次 drill 结果
jq -c 'select(.event == "drill.result")' out/*.ndjson | tail -1

# 7 天内到期的告警事件
jq -c 'select(.event == "alert.certificate.expiring" and (.kv.days_left // 999) <= 7)' out/*.ndjson

# 续期失败及错误摘要
jq -c 'select(.event == "alert.renewal.failed") | {ts, level, kv}' out/*.ndjson

# 按证书聚合最近事件
jq -r 'select(.event | startswith("alert.")) | [.kv.certificate_id, .event] | @tsv' out/*.ndjson | sort | uniq -c
```

告警规则、trace 事件和 `alert-test` 的契约由 `go test ./internal/alerts ./internal/renewal
./internal/drill` 覆盖；修改事件名、字段或触发点时必须同步更新本文档和相关测试。
告警与轮换链路的失效/恢复演练（含 `drill.result` 失败路径与 webhook 断连）见
[`RUNBOOK.md` §6.5](RUNBOOK.md#65-告警轮换链路失效)。

## 6. Payload

Webhook JSON 与邮件正文共享同一事件模型：

```json
{
  "schema": "certwarden.alert/v1",
  "type": "certificate.expiring",
  "severity": "warning",
  "title": "certificate expiring in 14 days: example.com",
  "message": "certificate example.com (cert_...) has 14 day(s) left and matched rule expiring-14d",
  "sent_at": "2026-12-12T01:02:03Z",
  "certificate_id": "cert_0123456789abcdefghij",
  "primary_domain": "example.com",
  "rule": "expiring-14d",
  "not_after": "2026-12-26T00:00:00Z",
  "days_left": 14
}
```

续期失败事件（`renewal.failed`）额外包含 `renewal_id`、`trigger` 和截断后的 `error`。payload 只包含证书元数据和错误摘要，不包含私钥、token 或 DNS 凭据。

## 7. 自检

```bash
# 只打印到期告警 payload，不发请求
warden-server alert-test --dry-run --scenario expiry --domain drill.example

# 查看全部场景
warden-server alert-test --list-scenarios

# 验证 Webhook 连通性
warden-server alert-test --url https://ntfy.example.com/certwarden \
  --header 'Authorization: Bearer tk_...' --scenario expiry

# 验证续期失败场景
warden-server alert-test --url https://ntfy.example.com/certwarden \
  --scenario ca-disconnect --days-left 5
```

`alert-test` 同步投递，失败会返回非零，适合上线前和修改接收端后验证。它只验证接收端，
不写入生命周期状态；确认/静默/恢复请用 `warden-server alerts`。规则解析、匹配、模板、格式和渠道扇出由单元测试覆盖：

```bash
go test ./internal/alerts ./internal/config ./internal/renewal
```

### 7.1 Prometheus 续期异常与巡检联动

服务端 webhook/SMTP 只在“已经到期”或“续期失败”时推送；如果调度器完全不尝试续期，或重试
循环把尝试量放大，这两类异常不会产生续期失败事件。Prometheus 规则补充了对应信号，详见
[`MONITORING.md`](MONITORING.md) §1 与 [`deploy/prometheus/README.md`](../deploy/prometheus/README.md)：

| 告警 | 信号 | 处置 |
|---|---|---|
| `CertwardenRenewalStalled` | 有证书剩余 < 7 天，但 24h 内 `certwarden_renewals_total` 没有任何增量 | 检查 `serve` 是否停摆、续期任务是否卡住、扫描窗口是否触发 |
| `CertwardenRenewalStorm` | 10m 内续期尝试 > 20 次且超过活跃证书数的 10% | 检查失败重试、重复调度和 CA rate limit，避免放大限流 |

上线或故障恢复后，用只读巡检命令对齐服务端数据与告警结论：

```bash
# 数据库、到期分级、续期异常、agent 失联、磁盘
sudo warden-server check --data-dir /var/lib/certwarden

# 与 Prometheus 相同的 14d/3d 窗口；发布冻结前可收紧
sudo warden-server check --warn-days 30 --critical-days 7 --json
```

`check` 不需要 master key 或运行中的 `serve`，[FAIL] 退出非零、[WARN] 仅提示；完整 flag、
JSON 字段和阈值见 [`CLI.md`](CLI.md) §11。它不替代 Prometheus：`check` 是某个时间点的本地
快照，Prometheus 负责持续计算和路由告警。

## 8. 排查

| 现象 | 检查 |
|---|---|
| 完全收不到 | 是否配置了任一渠道；`rules_file` 是否可读；启动日志是否报配置错误；`warden-server alerts list` 是否已有记录 |
| 只收到一次到期告警 | 这是预期行为；同一规则只发一次，跨到更紧急规则才会再发；需要重复提醒时设置 `repeat_interval` |
| 服务重启后重复收到 | 生命周期按 `min_interval` 去重；若仍重复，检查 `min_interval: 0s` 或数据库是否可写 |
| 确认后仍收到通知 | 只有 severity 升级会绕过确认；检查 payload 的 `severity` 是否变化 |
| 恢复通知未发出 | `serve` 是否在运行并执行续期 tick；检查 `warden-server alerts list --status resolved` 与日志 |
| Webhook 401/403 | `headers` 中的 token 和接收端权限 |
| Webhook 429/5xx | 接收端限流；检查 `max_retries`、`timeout` 和队列日志 |
| SMTP 认证失败 | `username`、密码文件/环境变量、TLS 模式与服务端端口是否匹配 |
| SMTP `STARTTLS` 报错 | 服务端未广告 STARTTLS；改用 `implicit` 或修正端口 |
| 告警风暴 | 调大 `min_interval`，检查规则阶梯是否过密 |
| 队列满 | 优先修复接收端；日志包含 `alerts: channel delivery failed` |

## 9. 安全注意

- 不要把 SMTP 密码写进 `server.yaml`；使用 `password_file`（建议 `0600`）或 `password_env`；
- `password_file` 应与服务运行用户可读、其他用户不可读；
- Webhook 接收端应使用 HTTPS 和独立 token；
- `smtp.tls: none` 只用于本机或隔离测试网络；
- 告警内容不包含私钥和凭据，但仍可能包含域名和内部错误信息，接收端权限需按最小化原则配置。
