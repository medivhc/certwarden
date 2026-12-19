# 告警处置与升级决策树（on-call）

> 本文是 [`RUNBOOK.md`](RUNBOOK.md) §5.1 的独立可打印版本，面向收到
> `certificate.expiring`、`renewal.failed`、Prometheus/Alertmanager 告警或 on-call 呼叫后的
> 第一屏操作。阈值矩阵的权威定义见 [`alerting.md` §2.5](alerting.md#25-阈值与升级路径)，
> 具体故障演练见 [`RUNBOOK.md` §6](RUNBOOK.md#6-故障演练手册可复现)，命令细节见
> [`CLI.md` §10.1](CLI.md#101-告警生命周期alerts)。
>
> 适用版本：`v1.0.0`。本文与 `RUNBOOK.md` §5.1、`alerting.md` §2.5 必须同步修改。

## 1. 收到告警后的 60 秒

1. **确认通道与等级**：先看事件 `type` + `severity`，Prometheus 告警再看 `tier`。不要只看标题。
2. **查重**：`warden-server alerts list --status firing`，确认是否已有同证书/同规则的记录或工单。
3. **保护现场**：保存 webhook/trace payload、`journalctl -u certwarden-server` 最近日志、
   `/metrics` 关键序列和发生时间；不要先重启服务。
4. **决定动作**：已知维护窗口或明确误报 → 精确 `silence`；已有人处理 → `ack` 并写备注；
   真实故障 → 立即按第 5 节进入处置，必要时升级。
5. **不要用 `resolve` 代替修复或恢复验证**。`resolve` 只改状态，不发恢复通知。

## 2. 等级、时限与通知通道

webhook 与 Prometheus 的阈值**不是同一套**；同一张证书可能 webhook 已升 L3，而 Prometheus
仍在 L2。值班以实际 payload 的 `severity`/`tier` 为准，不要用一侧的等级覆盖另一侧。

| 等级 | Webhook `certificate.expiring` | Webhook `renewal.failed` | Prometheus `tier` | 首响/重复 |
|---|---|---|---|---|
| L1 `info` | 剩余 15–30d | —（最低为 `error`） | 到期 14–30d；5xx 1%–5%；6h 内有失败但 1h 无新增；容量 ≥50k | 24h 确认，12h 重复 |
| L2 `warning` | 剩余 8–14d | 剩余 >7d（`error`） | 到期 3–14d；5xx >5%；1h 内失败且 6h <3 次；10m 尝试量异常放大 | 4h 处置，4h 重复 |
| L3 `critical` | 剩余 ≤7d | 剩余 ≤7d（`critical`） | 到期 <3d；服务宕机/readiness；6h 内 ≥3 次失败；临期 24h 无尝试；分发 5xx | 立即，1h 重复 |

因此：

- **单次续期失败**在 webhook 是 L2 `error`，在 Prometheus 若 1h 内无新增则是 L1 `info`；
- **到期边界**webhook 在 ≤7d 升 L3，Prometheus 在 <3d 才升 L3；
- `days_left` 按剩余时长向上取整：7d12h 仍算 8 天（`error`），6d23h 才算 7 天（`critical`）。

通道差异：

- **Webhook/SMTP**：payload 有 `type` + `severity`，没有 `tier`；L1/L2/L3 由本文映射。
  webhook 通道没有自动抑制，用 `ack`/`silence` 做人工去重。
- **Prometheus/Alertmanager**：告警带 `tier=L1/L2/L3`；同一 `scenario` 的 L3 会在
  Alertmanager 侧抑制 L1/L2（见 [`deploy/monitoring/alertmanager.yml`](../deploy/monitoring/alertmanager.yml)）。
- **两个通道相互独立**：同一事故可能 webhook 与 Prometheus 同时响，不要重复开工单；
  以实际 `severity`/`tier` 和本表时限为准。

## 3. 决策树

```text
收到告警
  │
  ├─ 1. 确认通道与等级
  │     webhook: type + severity（info/warning/critical）
  │     Prometheus: tier=L1/L2/L3，并检查同一 scenario 是否已有 L3
  │     L1 → chat，当班 24h 内确认，12h 重复
  │     L2 → chat + 工单，4h 内处置，未缓解升 L3，4h 重复
  │     L3 → on-call 立即；1h 未恢复升事故指挥官/发布负责人并冻结相关发布，1h 重复
  │
  ├─ 2. 是否已知维护窗口或明确误报？
  │     是 → 精确静默（必须带至少一个过滤条件，禁止静默全部）
  │          warden-server alerts silence --certificate cert_... \
  │            --for 2h --by "$USER" --note 'OPS-42 maintenance'
  │          记录工单和到期时间；静默到期自动失效，恢复通知仍会发
  │     否 → 继续
  │
  ├─ 3. 是否已有人处理同一条记录？
  │     是 → ack 并写备注，避免同级别重复打扰；severity 升级会自动清除 ack
  │          warden-server alerts ack --certificate cert_... \
  │            --by "$USER" --note 'OPS-42 investigating'
  │     否 → ack + 开工单，或直接开始处置
  │
  ├─ 4. 按告警类型进入处置
  │     certificate.expiring → 核对续期计划、ACME/DNS 凭据、出站网络；
  │                             webhook ≤7d / Prometheus <3d，或续期失败按 RUNBOOK §6.1/§6.3 处理
  │     renewal.failed       → 用 renewal_id 查日志/CA/DNS/代理；风暴见 RUNBOOK §6.4
  │     Prometheus 服务类    → /readyz、5xx、SQLite 锁、磁盘；见 RUNBOOK §5/§6
  │
  ├─ 5. 条件消失后验证恢复（不要先 resolve）
  │     serve 的调度 tick 观察到证书离开到期窗口或续期成功，
  │     自动发 certificate.recovered / renewal.recovered 并把状态转为 resolved；
  │     恢复通知不受 ack/silence 影响，用来确认修复真的生效
  │
  └─ 6. 只在确需人工关闭时 resolve
        已知恢复但等不到 tick、演练或重复记录：
        warden-server alerts resolve \
          --key 'certificate.expiring\x00cert_...\x0030d' --reason 'renewed'
        resolve 只改状态、不发恢复通知；条件再次出现会自动 reopen 为 firing
```

## 4. 操作手册

### 4.1 ack（确认，不修复）

```bash
# 收到告警后先看 firing 队列
warden-server alerts list --status firing

# 按证书确认，写值班人和工单号
warden-server alerts ack --certificate cert_... --by "$USER" --note 'OPS-42 investigating'

# 按完整 key 确认（key 用单引号传入转义形式）
warden-server alerts ack \
  --key 'certificate.expiring\x00cert_...\x00expiring-30d' \
  --by "$USER" --note 'OPS-42 investigating'
```

- `ack` 会确认所有命中且未 resolved 的记录，并抑制**同级别或更低级别**的重复通知。
- severity 升级（例如 info → critical）会创建新档位并自动清除 ack，重新通知。
- ack 持久化在 SQLite，`serve` 重启后仍然有效；它不是修复，条件仍在时不要停止处置。
- 对已 resolved 记录重复 ack 会退出 1（`alerts: alert not found`），不是状态丢失。

### 4.2 silence（维护窗口，精确匹配）

```bash
# 为单个证书开 2 小时维护窗口
warden-server alerts silence --certificate cert_... \
  --for 2h --by "$USER" --note 'OPS-42 maintenance'

# 为域名开窗口，或用 --until 指定绝对时间
warden-server alerts silence --domain example.com \
  --until 2026-12-13T16:00:00Z --by "$USER" --note 'DNS maintenance'

# 查看/解除静默
warden-server alerts silences --json
warden-server alerts unsilence --id sil_...
```

- 静默是**匹配器**：`--type/--certificate/--rule/--domain/--severity` 至少传一个，禁止静默全部。
- 静默只抑制新的 firing 通知；**恢复通知不受静默影响**，仍会投递。
- 静默到期自动失效；可以为未来窗口预建，不要求当前有命中。
- `alerts silence` 的 `INFO` 日志在 stderr，`--json` 的 JSON 只在 stdout；脚本只解析 stdout。
- `unsilence` 未知或已过期 id 会退出 1。

### 4.3 recovery（恢复验证）

```bash
# serve 运行时由调度 tick 自动完成；值班侧只需核对
warden-server alerts list --status resolved

# 机器可读的 firing 队列与状态
warden-server alerts list --json
```

- `serve` 的调度 tick 观察到证书离开到期窗口或续期成功后，会发送
  `certificate.recovered` / `renewal.recovered`，并把对应记录标记 `resolved`。
- 恢复事件会携带原 `certificate_id`、`rule`/`renewal_id` 和原因，用来确认修复真的生效。
- **不要用 `resolve` 代替恢复验证**：`resolve` 不发恢复通知，也无法证明 ACME/DNS/续期已恢复。
- 条件再次出现时，`Notify` 会把 resolved 记录重新打开为 firing 并重新通知。

### 4.4 resolve（人工关闭，仅限确需）

```bash
# 已知恢复但等不到 tick、演练或重复记录时，按证书关闭
warden-server alerts resolve --certificate cert_... --reason 'renewed'

# 按完整 key 关闭（type \x00 certificate \x00 rule）
warden-server alerts resolve \
  --key 'certificate.expiring\x00cert_...\x00expiring-30d' --reason 'renewed'
```

- `resolve` 只改状态、不发送恢复通知；它不是恢复验证的替代品。
- 只处理未 resolved 记录；重复 resolve 会退出 1。
- 条件再次出现会自动 reopen 为 firing，旧 ack 不会保留。

### 4.5 list / silences 的脚本约定

```bash
# 只读 stdout，stderr 可能包含 INFO 日志
warden-server alerts list --status firing --json 2>/dev/null
warden-server alerts silences --json 2>/dev/null
```

- `--key` 含 NUL 分隔符：argv 不能携带原始 NUL。用文本 `alerts list` 打印的转义 key
  （`type\x00certificate_id\x00rule`）加单引号，或改用过滤器。
- 不要用 `$'...\x00...'` 或 `jq -r .key` 再拼进 argv：shell 会在第一个 NUL 处截断，
  最终报 `alerts: alert not found`。
- 可运行 `make alert-escalation-drill` 在隔离 SQLite 数据目录中验证 `list` 的转义 key 输出、
  `alerts ack`、`silence`/`unsilence`、按 escaped key 精确 `resolve` 与护栏拒绝；报告写入
  `dist/alert-escalation-drill-<UTC>/alert-escalation-drill.json` 与 `.md`。

## 5. 场景速查

| 场景 | 先看 | 处置与升级 |
|---|---|---|
| `certificate.expiring`（L1/L2） | 续期计划、ACME/DNS 凭据、出站网络 | 确认续期任务；webhook ≤7d / Prometheus <3d 直接按 L3 处理；见 [`RUNBOOK.md` §6.1](RUNBOOK.md#61-ca-断连) |
| `certificate.expiring`（L3） | 剩余天数、最近续期结果、CA/ DNS 日志 | on-call 立即处置并准备手工重签；1h 未恢复升级事故指挥官 |
| `renewal.failed`（L2/L3） | `renewal_id`、CA 状态、DNS/代理、429 | 按 [`RUNBOOK.md` §6.1/§6.4](RUNBOOK.md#64-并发续期风暴) 处理；≤7d 按 L3 |
| Prometheus 服务类（L2/L3） | `/readyz`、5xx、SQLite 锁、磁盘、`check --json` | 先止血再定位；1h 未恢复升级事故指挥官并冻结发布 |
| agent 失联 | agent 日志、token、网络 | 节点出站 HTTPS、token 轮换、`/readyz`；必要时 canary 重装 |

## 6. 升级时必须附带的证据

升级到事故指挥官/发布负责人时，至少附带：

1. 告警 payload 或 Prometheus 告警（含 `type`/`tier`/`severity`/`scenario`）；
2. `warden-server check --data-dir /var/lib/certwarden --json`；
3. `/metrics` 关键序列（到期、续期失败、scheduler tick、5xx）；
4. `journalctl -u certwarden-server` 最近相关日志和 `renewal_id`；
5. webhook/tracekit 片段与时间线（首次出现、ack/silence、恢复尝试）；
6. 已执行的命令、工单号、当前影响范围和回滚/缓解方案。

不要只贴退出码或一句“已处理”。

## 7. 常见误操作

- **静默全部告警**：`silence` 必须至少一个过滤条件；静默全部会掩盖新事故。
- **用 resolve 代替修复**：resolve 不发恢复通知，条件仍在时会 reopen，等于自欺欺人。
- **ack 后停止处置**：ack 只抑制重复通知，不改变证书/续期/服务状态。
- **忽略恢复通知**：`certificate.recovered` / `renewal.recovered` 是修复生效的证据，
  不要因为已 ack 或已静默就忽略。
- **重复开工单**：webhook 与 Prometheus 是独立通道，同一事故只保留一个主工单。
- **在 shell 里直接传 NUL key**：使用转义 key 或过滤器，见 §4.5。
- **恢复前重启服务**：先保存日志、payload 和 `/metrics`，避免丢失现场。

## 8. 相关文档

- [`RUNBOOK.md` §5.1](RUNBOOK.md#51-告警处置与升级决策树ack--silence--recovery)：速查版决策树。
- [`alerting.md` §2.5](alerting.md#25-阈值与升级路径)：通道、阈值与升级路径矩阵。
- [`alert-thresholds.md`](alert-thresholds.md)：webhook / `check` / Prometheus / Alertmanager
  单页阈值对账表与 `make alert-threshold-drill` 演练。
- [`alerting.md` §4.4](alerting.md#44-告警生命周期ack--silence--recovery)：生命周期语义。
- [`CLI.md` §10.1](CLI.md#101-告警生命周期alerts)：`alerts` 命令、flag 与输出约定。
- [`MONITORING.md` §1.1](MONITORING.md#11-三级告警升级)：Prometheus `tier`/`scenario` 与
  Alertmanager 路由。
- [`RUNBOOK.md` §6](RUNBOOK.md#6-故障演练手册可复现)：CA 断连、磁盘满、时钟偏移、续期风暴。
- [`RELEASE-NOTES-GA.md`](RELEASE-NOTES-GA.md)：GA 升级/回滚与 ack/silence/recovery 示例。
