# certwarden GA 发布说明

- **版本基线**：[`VERSION`](../VERSION) → `v1.0.0`（GA）；逐条用户可见变更见
  [`CHANGELOG.md`](../CHANGELOG.md)
- **覆盖范围**：GA 基线能力 + p29–p46 收尾迭代，并追加 p47 的契约快照与演练常态化。除
  p29–p38 的告警生命周期、契约门禁、审计、基准、post-GA 加固与 ops e2e 外，现包含
  p40–p41 的告警升级文档、演练幂等性、生命周期定时演练与到期看板接线；p42 的
  inventory / telemetry 对账；p43–p44 的备份损坏演练、发布审计与 OpenAPI 运行时抽查；
  p45 的轮换冷却与失败告警安全加固；p46 的合并后整合回归；p47 的 OpenAPI 全量契约
  快照与备份损坏演练 cron 包装；p48-next 的 agent 生命周期遥测接线：
  `certwarden_agents_total` 与生产 `certwarden_agent_last_seen_seconds`；p49 的指标
  catalog、[`TELEMETRY.md`](TELEMETRY.md) / [`DASHBOARD.md`](DASHBOARD.md) 运维文档与
  agent 生命周期基准；p50 的可执行接线契约与看板发布结果值域修正；p51 的发布回归与
  最近迭代 CHANGELOG 核对；p52 的 OpenAPI 契约快照复核与 `make ops-regression` 入口；
  p53 的签发/批量续期基准复跑；p54 的告警生命周期跨进程回归与可选月度 ops-drill
  定时器；p55 的 readiness、告警生命周期与续期耗时/超时遥测；p56 的 distribution/DNS-01
  预留指标接线与三平台矩阵补齐；p57 的 RFC 2136 DNS-01 provider 与审计四动作专项发射
  测试；p58 的管理审计 JSONL 归档导出与 dry-run 保留清理，以及发布/运维文档状态对账与
  发布说明补齐；p59 的管理面控制平面四端点（providers/domains/backup/verify）与
  admin socket 审计。
  `CHANGELOG.md` 的 `[Unreleased]` 是逐条事实来源，正式
  tag 时由发布负责人按 [`docs/RELEASE.md`](RELEASE.md) 提取 GitHub Release notes；
  本文是面向升级与值班的合并说明。
- **发布定位**：服务端分发、真实 ACME 调度、三级告警、告警生命周期、静态到期看板及其
  `/metrics` 对账、备份损坏演练与发布门禁均已接通。真实公网 ACME/DNS staging 验收与
  平台设备验收仍按第 5 节单独跟踪。
- **验收记录**：GA 候选的自动化门禁与证据见
  [`acceptance/p33-ga-rc.md`](acceptance/p33-ga-rc.md)，post-GA 加固见
  [`acceptance/p36-post-ga-hardening.md`](acceptance/p36-post-ga-hardening.md)，最终回归与
  OpenAPI 契约修正见 [`acceptance/p37-ga-polish.md`](acceptance/p37-ga-polish.md)，告警场景矩阵见
  [`acceptance/p38-ga-ops-e2e.md`](acceptance/p38-ga-ops-e2e.md)，p40–p47 的运维、看板、
  灾备、安全、合并后回归与契约快照依次见
  [`acceptance/p40-ops-iter.md`](acceptance/p40-ops-iter.md)、
  [`acceptance/p41-ops-dashboard.md`](acceptance/p41-ops-dashboard.md)、
  [`acceptance/p42-ops-iter.md`](acceptance/p42-ops-iter.md)、
  [`acceptance/p43-release-audit.md`](acceptance/p43-release-audit.md)、
  [`acceptance/p44-ops-iteration.md`](acceptance/p44-ops-iteration.md)、
  [`acceptance/p45-security-hardening.md`](acceptance/p45-security-hardening.md)、
  [`acceptance/p46-post-merge-regression.md`](acceptance/p46-post-merge-regression.md)、
  [`acceptance/p47-contract-snapshot.md`](acceptance/p47-contract-snapshot.md)、
  [`acceptance/p48-next-agent-telemetry.md`](acceptance/p48-next-agent-telemetry.md)、
  [`acceptance/p49-telemetry-docs.md`](acceptance/p49-telemetry-docs.md)、
  [`acceptance/p50-telemetry-wiring.md`](acceptance/p50-telemetry-wiring.md)、
  [`acceptance/p51-release-iter.md`](acceptance/p51-release-iter.md)、
  [`acceptance/p52-contract.md`](acceptance/p52-contract.md)、
  [`acceptance/p52-ops-iter.md`](acceptance/p52-ops-iter.md)、
  [`acceptance/p53-bench-iter.md`](acceptance/p53-bench-iter.md)、
  [`acceptance/p54-ops-iter.md`](acceptance/p54-ops-iter.md)、
  [`acceptance/p55-ops-capacity.md`](acceptance/p55-ops-capacity.md)、
  [`acceptance/p56-reserved-metrics.md`](acceptance/p56-reserved-metrics.md)、
  [`acceptance/p56-xplat-matrix.md`](acceptance/p56-xplat-matrix.md)、
  [`acceptance/p57-rfc2136-dns.md`](acceptance/p57-rfc2136-dns.md)、
  [`acceptance/p57-par-audit-emit.md`](acceptance/p57-par-audit-emit.md)、
  [`acceptance/cw-next-sec.md`](acceptance/cw-next-sec.md)、
  [`acceptance/p58-audit-retention.md`](acceptance/p58-audit-retention.md)、
  [`acceptance/p58-par-release-status.md`](acceptance/p58-par-release-status.md)、
  [`acceptance/p59-admin-control-plane.md`](acceptance/p59-admin-control-plane.md)；
  逐项签字见 [`RELEASE-CHECKLIST.md`](../RELEASE-CHECKLIST.md)。

本文是面向升级与值班的发布说明。命令、配置和 API 的完整定义仍以
[`docs/CLI.md`](CLI.md)、[`docs/alerting.md`](alerting.md) 与
[`docs/openapi.yaml`](openapi.yaml) 为准。

## 1. 发布亮点

| 领域 | GA 能力 |
|---|---|
| 证书分发 | `serve` 提供 agent 注册、令牌刷新、按域名授权、密封 bundle 拉取与安装报告；`warden-agent` 的 `enroll`/`run`/`once`/`sync`/`status`/`doctor` 全部接通真实分发链路 |
| ACME 与续期 | 配置 `acme.cas` 后注册账户并运行订单 worker 与续期调度；支持多 CA 故障回退、DNS-01（含 RFC 2136 动态更新）/HTTP-01、版本化入库、失败重试与告警 |
| 告警闭环 | 三级到期/续期/可用性告警；新增 **ack / silence / recovery** 生命周期，状态落在 SQLite，重启与升级不丢值班状态 |
| 运维看板 | `serve` 按刷新周期从 SQLite 构建并原子发布静态看板；`warden-server dashboard` 与 admin publish 可立即重建；页面 summary 与 `/metrics` 共用同一 `dashboard.Evaluate`，可直接对账 |
| 安全加固 | agent 的 `days_left` 只作提示，冷却与严重度一律按服务端证书行计算；证书行不可读或失败终态写库失败时，`renewal.failed` 仍写指标、trace 与告警 |
| 灾备与审计 | 备份损坏演练覆盖截断、位翻转与解压超限归档，完好备份仍可恢复；同一演练可用 `make backup-corruption-drill-cron` 或安装后的 cron 包装脚本定期运行；管理审计支持 `audit export --out FILE` 导出 JSON Lines 归档（0600、原子替换、SHA-256 回执）与 `audit prune --older-than` 干跑保留清理（仅 `--apply` 删除）；管理面控制平面支持通过 admin socket 持久化 DNS provider/域名、在线备份与数据校验，provider 凭据以 AES-GCM 入库；OpenAPI 端点做运行时契约抽查与全量快照防漂移 |
| 发布门禁 | `make ga-acceptance` 串联告警生命周期 e2e、OpenAPI/文档一致性、轮换演练、监控接入与部署验证；p46 另提供 `make post-merge-regression`，p47 增加 `make backup-corruption-drill-cron`，p52 增加 `make ops-regression`，p54 增加可选的月度 ops-drill timer |
| 契约与可观测 | OpenAPI 3.1 契约与路由/响应码由测试锁定，完整文档另由 `TestOpenAPIContractSnapshot` 快照锁定；Prometheus 指标、规则与 Alertmanager 路由可直接启动；p48-next 把 agent 生命周期真正接入 `/metrics`：`certwarden_agents_total{status}` 与 `certwarden_agent_last_seen_seconds{agent}` 由 `serve` 按看板刷新周期从 SQLite 投影，已吊销 agent 不进入失联序列；p49 把这些 family 收进 `internal/telemetry/catalog.go`，并提供 `TELEMETRY.md` / `DASHBOARD.md` 与 agent 生命周期基准；p50 把 `Wired` 标记与生产调用点、看板发布结果值域变成可执行契约；p55 接通 readiness、告警生命周期与续期耗时/超时指标；p56 接通最后的 distribution/DNS-01 预留 family，catalog 不再有预留指标；tracekit 事件作为第三条告警通道 |
| 运维入口 | `check` 只读巡检、`audit` 管理审计（含 `audit export` 归档导出与 `audit prune` 保留清理）、`admin` 控制平面（providers/domains/backup/verify）、`alerts` 生命周期命令、容量/轮换/告警风暴基准与 RUNBOOK 演练 |

## 2. 升级须知

1. **先备份再升级**：`serve` 启动时执行幂等 `migrate`。当前 GA 分支（含 p29–p58）使用
   **schema v2**，新增 `alert_state` 与 `alert_silences`；旧库会自动升级，旧表与数据保留。
   升级前仍应完成一次可恢复备份，并按 `make backup-corruption-drill` 的隔离流程验证备份可用；
   生产环境可再按 [`docs/drill.md` §10.1](drill.md#101-备份损坏演练常态化cron) 配置 cron
   定期复跑。
2. **升级顺序**：`server → canary agent → 全量 agent`。服务端分发 API 保持向后兼容，
   旧 agent 仍可拉取；如后续版本标注破坏性变更，先升级 canary 并保留旧 agent 二进制。
3. **配置兼容**：新增字段都有默认值，旧 `server.yaml` 无需改写。注意
   `alerts.webhook_url` 与 `alerts.webhooks[]` **互斥**，不要同时配置；启用
   `dashboard.enabled: true` 时必须配置 `dashboard.publish.dir`，并保证 `serve` 对该目录可写。
4. **数据库回滚**：回滚二进制不会回退 schema。若必须回到 v1 库，按
   [`docs/RELEASE.md`](RELEASE.md) §6.2 恢复升级前备份，不要手工降级表结构。
5. **验收命令**：升级后至少执行

   ```bash
   warden-server doctor
   warden-server check --json
   warden-server alerts list --status firing
   warden-server dashboard --out /tmp/certwarden-dashboard --json
   warden-server audit export --out /tmp/certwarden-audit.jsonl --json
   warden-server audit prune --older-than 90d --json
   warden-server admin ... # providers/domains/backup/verify 通过 admin socket
   ```

   并按 §6 跑一遍发布门禁。
6. **构建工具链**：源码构建与发布要求 Go 1.26+（`go.mod` 使用 `go 1.26.0` /
   `toolchain go1.26.12`）。发布门禁包含 `make lint` 与 `make security-scan`；
   `gosec` / `govulncheck` 必须零告警，已知依赖漏洞已随 Go 1.26 与
   `x/net`/`x/crypto`/`go-jose` 升级清除。post-GA 收尾记录见
   [`acceptance/p36-post-ga-hardening.md`](acceptance/p36-post-ga-hardening.md)，最终 GA
   回归与 OpenAPI 契约修正见
   [`acceptance/p37-ga-polish.md`](acceptance/p37-ga-polish.md)，p46 合并后回归见
   [`acceptance/p46-post-merge-regression.md`](acceptance/p46-post-merge-regression.md)。

## 3. 告警生命周期：ack / silence / recovery

`serve` 在真实 Webhook/SMTP 渠道外包装 `alerts.Lifecycle`。所有状态写入 SQLite，
`warden-server alerts` 与运行中的 `serve` 共享同一份数据；命令不需要 master key，
也不要求 `serve` 正在运行。

### 3.1 配置

```yaml
alerts:
  webhooks:
    - name: slack-oncall
      url: "https://hooks.slack.com/services/T000/B000/XXXX"
      format: slack
      events: ["certificate.expiring", "renewal.failed", "certificate.recovered", "renewal.recovered"]
    - name: pagerduty
      url: "https://events.pagerduty.com/v2/enqueue"
      format: pagerduty

  min_interval: "1h"          # 同一告警记录的最小通知间隔；0s 关闭
  repeat_interval: "4h"       # 未确认/未静默的 firing 告警重复提醒；0s 关闭
  throttle_interval: "1m"     # 通知预算窗口
  max_per_interval: 30        # 每窗口最多通知数；0 关闭预算
  retention: "168h"           # resolved 记录保留时长；0 永久保留
  title_template: "[{{.Severity}}] {{.Title}}"
  message_template: "{{.Message}}\nrule={{.Rule}} domain={{.PrimaryDomain}} days_left={{.DaysLeft}}"
```

`events` 为空表示接收全部事件；`pagerduty` 会把 firing 映射为 `trigger`、恢复映射为
`resolve`，`dedup_key` 按证书聚合。模板在配置加载时编译，语法错误会阻止启动。

### 3.2 值班确认（ack）

```bash
# 确认某张证书的告警，并留下工单号
warden-server alerts ack --certificate cert_... --by alice --note 'OPS-42'

# 只确认某一档到期规则
warden-server alerts ack --type certificate.expiring --rule expiring-30d --by alice

# 查看确认后的队列
warden-server alerts list --status acknowledged --json
```

行为：

- `ack` 后同一级别的后续事件不再通知；severity 升级（例如 30d → 7d → 3d）会
  **清除确认并重新通知**，避免旧确认掩盖升级。
- 去重仍由 `min_interval` 控制同类通知的最小间隔；确认本身不会删除告警记录。
- 确认不会阻止恢复通知；恢复事件始终投递。

### 3.3 维护窗口静默（silence）

```bash
# DNS 维护：静默 example.com 相关告警 2 小时
warden-server alerts silence --domain example.com --for 2h \
  --by alice --note 'DNS maintenance'

# 静默到指定时间（RFC3339）
warden-server alerts silence --certificate cert_... --until 2026-12-13T18:00:00Z

# 查看当前静默与到期时间
warden-server alerts silences --json

# 提前解除
warden-server alerts unsilence --id sil_...
```

行为：

- 过滤器支持 `--type`、`--certificate`、`--rule`、`--domain`、`--severity`，至少传一个，
  避免误静默全部告警。
- 静默抑制新的 firing 通知；到期自动失效，无需手工清理。
- 静默不抑制恢复通知：方便值班确认“问题已修复”，随后记录进入 `resolved`。

### 3.4 自动恢复（recovery）

恢复由 `serve` 的调度 tick 驱动，不需要手工触发：

| 场景 | 事件 | 说明 |
|---|---|---|
| 证书离开最宽到期窗口 | `certificate.recovered` | 例如续期成功或替换证书后剩余天数回到安全区 |
| 续期从失败转为成功 | `renewal.recovered` | 与 `renewal.failed` 成对出现 |
| 跨档位升级 | 旧档位静默关闭 | 关闭原因记录为 `superseded by rule <name>`；**不**额外发送恢复，避免重复告警 |
| 人工关闭已知恢复的告警 | 无恢复通知 | 使用 `alerts resolve` 只改状态 |

恢复通知不受 ack/silence 影响，并且会在投递后把记录标记为 `resolved`。`retention`
到期后由调度 tick 清理 resolved 记录。

### 3.5 人工关闭与机器读取

```bash
# 已知恢复但不想再发恢复通知时，按证书关闭
warden-server alerts resolve --certificate cert_... --reason renewed

# 按完整告警 key 关闭（type \x00 certificate \x00 rule）
# 用文本 `alerts list` 打印的转义 key 加单引号；不要用 $'...'，shell 会在 NUL 处截断
warden-server alerts resolve \
  --key 'certificate.expiring\x00cert_...\x00expiring-30d' --reason renewed

# 机器可读的 firing 队列，供看板/工单同步
warden-server alerts list --status firing --json
```

完整语义、模板字段和端到端回归范围见 [`docs/alerting.md`](alerting.md) §4.4；
`make alert-lifecycle-e2e` 会用真实 SQLite、模板与 HTTP webhook 验证基线链路和 4 个独立场景
（ack+重启、silence+recovery、renewal recovery、跨档位静默关闭），并断言恢复事件不受
ack/silence 影响。值班处置与升级步骤见
[`docs/runbook-alert-escalation.md`](runbook-alert-escalation.md)。

### 3.6 一次完整的值班流程

```bash
# 1) 收到到期告警，先看 firing 队列
warden-server alerts list --status firing

# 2) 确认并记录工单；同级告警不再重复通知
warden-server alerts ack --certificate cert_... --by alice --note 'OPS-42'

# 3) 需要改 DNS 时，为域名开一个维护窗口
warden-server alerts silence --domain example.com --for 2h \
  --by alice --note 'DNS maintenance'

# 4) 续期成功后 serve 自动发送 certificate.recovered / renewal.recovered；
#    恢复事件不受 ack/silence 影响，记录随后变为 resolved
warden-server alerts list --status resolved --limit 20

# 5) 维护结束后确认静默已到期；未到期可手工解除
warden-server alerts silences --json
warden-server alerts unsilence --id sil_...
```

## 4. 变更摘要（p29–p37 及后续至 p58）

| 迭代 | 用户可见变化 |
|---|---|
| p29 | OpenAPI 响应码与 handler 对齐；`make ops-drill` 文档补齐告警阈值/L1–L3 升级路径；新增 100/500/1000 张三档多证书轮换基准 |
| p30 | 发布产物携带 `docs/openapi.yaml`，`verify-release.sh`/`pre-release-check.sh` 校验 `info.version` 与 `VERSION` 一致；恢复被覆盖的 CHANGELOG 条目 |
| p31 | 回收 p30 合入时漏带的契约与监控改动；对齐 `MONITORING.md`/`alerting.md` 的告警场景与 `--list-scenarios` 入口 |
| p32 | 告警生命周期 ack/silence/recovery 与 SQLite schema v2；多 Webhook 格式与按事件过滤；收敛 OpenAPI 响应码并修正告警场景文档 |
| p33 | GA 候选门禁：告警生命周期 e2e、`docs-consistency`、验收报告；新增告警生命周期 API 50/500 并发基准 |
| p34 | 管理审计验收报告；`audit --json` 与 `GET /v1/admin/audit` 空结果返回 `[]` |
| p35 | GA 发布说明：升级/回滚注意事项、p29–p34 变更索引、ack/silence/recovery 值班示例 |
| p36 | post-GA 加固：`make lint`、`make security-scan` 接入 GA 门禁与 CI；Go 1.26 基线；TLS pin 会话恢复与依赖漏洞修复；p37 合入后复检并补齐 tag 清单 |
| p37 | GA 回归：复跑告警生命周期链路；OpenAPI 声明 `X-CW-Agent`、审计日期格式与空数组契约；补充 reload 状态枚举 |
| p38 | 告警生命周期场景矩阵：`make alert-lifecycle-e2e` 增加 ack+重启、silence+recovery、renewal recovery、跨档位静默关闭 4 个独立场景；on-call 升级决策树落地为 `docs/runbook-alert-escalation.md` |
| p39 | 新增 `BenchmarkAlertReconcileExpiry` 与 `docs/benchmarks.md` §P39，量化到期告警从分组到批量写回的对账路径 |
| p40 | 告警升级文档拆分 webhook / Prometheus 阈值，修正 7 天边界的向上取整；四个演练脚本的 UTC 目录追加 PID，消除同秒碰撞 |
| p41 | `internal/dashboard` 接线：SQLite → `Snapshot`、静态页原子发布、`serve` 周期刷新、admin publish；新增每周生命周期演练 timer 与到期边界用例 |
| p42 | 新增 `internal/inventory`，`serve` 逐证书刷新到期指标并新增 dashboard state/drift gauge；看板与 `/metrics` 共用 `dashboard.Evaluate`，删除证书整族替换；RUNBOOK 补周期演练与对账章节 |
| p43 | 发布审计与 `scripts/drill-backup-corruption.sh`（`make backup-corruption-drill`）：截断、位翻转、解压超限归档被拒绝，现有数据库校验和不变，完好备份可恢复 |
| p44 | 备份损坏演练输出退出码/`report.json` 并强制校验 `ok: true`；`TestOpenAPISpotCheckP44` 对 5 个端点做运行时契约抽查 |
| p45 | 轮换/失败告警安全加固：`days_left` 仅作提示，健康证书 24h 冷却、≤7d 才绕过；证书不可读或终态写库失败仍发 `renewal.failed`，并在错误中保留 `persist failure` |
| p46 | post-merge 整合回归：新增 `make post-merge-regression`，用真实 SQLite + HTTP webhook 覆盖看板/telemetry/告警生命周期对账、伪造 `days_left` 与真实续期失败告警；刷新本 GA 发布说明 |
| p47 | OpenAPI 全量契约快照：`TestOpenAPIContractSnapshot` 将 `docs/openapi.yaml` 规范化为带 SHA-256 的 JSON 快照，任何未声明的契约改动都会失败，`make openapi-snapshot-update` 是显式更新入口；备份损坏演练新增 cron 包装脚本 `certwarden-backup-corruption-drill.sh`，带锁、超时、`ok: true` 判据、报告保留与失败留证 |
| p48-next | agent 生命周期遥测真正接线：`certwarden_agents_total{status}` 与 `certwarden_agent_last_seen_seconds{agent}` 由 `serve` 按看板刷新周期投影，已吊销 agent 不进入失联序列 |
| p49 | `internal/telemetry/catalog.go` 成为指标事实来源；新增 `TELEMETRY.md`、`DASHBOARD.md` 与 agent 生命周期基准 |
| p50 | `Wired` 标记与生产调用点、看板发布结果值域变成可执行契约；修复看板发布告警永不命中的 `failed` 值域 |
| p51 | 发布回归与最近迭代 CHANGELOG 核对；p51-security-audit 落地证书签发/校验边界输入校验 |
| cw-next-sec | 复核 p51 安全审计 11 项边界，补齐 7 组分支测试并修复文档中不存在的测试引用 |
| p52 | 复核 OpenAPI 快照，响应枚举改为从 Go 常量派生并补 `reload_status` 枚举；新增 `make ops-regression` 入口并修复 p51 合并损坏（p52-ops-iter） |
| p53 | 同口径复跑签发与批量续期基准，相对 P25/P26 无回归 |
| p54 | 告警生命周期 CLI 跨进程回归；新增可选月度 `certwarden-ops-drill.timer` 并默认不安装 |
| p55 | `/readyz`、告警生命周期与续期耗时/超时指标接线；`timeout` 从 `failed` 中独立 |
| p56 | 分发 API 与 DNS-01 的最后三个预留指标接线；三平台共享逻辑可测，`fallback_url` 仅用于 GET/HEAD |
| p57 | RFC 2136 DNS-01 provider（TSIG 动态更新）落地；管理员审计四类动作补齐专项发射测试 |
| p58 | 管理审计 `audit export` JSONL 归档与 `audit prune` 干跑保留清理（仅 `--apply` 删除，校验非法截止时间）；发布/运维文档状态对账：移除 dashboard/遥测“待接线”残留，发布说明与 CHANGELOG 补齐 p52–p57 |
| p59 | 管理面控制平面四个预留端点落地：DNS provider/域名持久化（AES-GCM）、在线备份与数据校验，`backup_dir` 默认 `<data_dir>/backups`；新增 provider/domain/backup/verify 审计动作与 OpenAPI/契约 |

逐条变更与文档链接见 [`CHANGELOG.md`](../CHANGELOG.md) 的 `[Unreleased]` 段。

## 5. 已知限制

- **dashboard 发布**：静态页由 `serve` 周期刷新并原子发布，admin publish 可立即重建；页面与
  `/metrics` 共用同一状态投影，删除/吊销证书会同时移出到期序列。需要外部访问时自行配置
  反向代理与鉴权，服务本身不内置看板登录。
- **真实公网 ACME/DNS**：需按 [`docs/REAL-ACME-SMOKE.md`](REAL-ACME-SMOKE.md) 在
  staging 用真实域名与凭据验收；本地 CA `drill`/Pebble 不能替代公网签发证据。
- **平台边界与真机验收**：`warden-server` 只交付 Linux；agent 支持 Linux、Windows 原生服务与
  Android/Termux。CI 覆盖 Windows/Android 交叉构建与测试编译；Windows 原生服务 / Termux
  真机运行与断开重连仍按 [`docs/PLATFORMS.md`](PLATFORMS.md) 与
  [`acceptance/p56-xplat-matrix.md`](acceptance/p56-xplat-matrix.md) §3 人工验收。
- **告警通道**：服务端 webhook 没有 `tier` 标签，按剩余天数映射 L2/L3；需要完整
  L1–L3 路由时使用 Prometheus/Alertmanager 通道。
- **制品签名**：发布包提供 SHA-256 校验；对外分发建议再叠加 cosign/minisign 签名。
- **审计归档**：`audit export` 输出未加密、未签名的 JSON Lines 明文，需按敏感备份保护并
  核对 SHA-256 回执；`audit prune` 默认干跑、不会自动执行，必须由运维先导出再显式
  `--apply`，且清理不会删除或轮转已导出的归档文件。
- **管理面控制平面**：四个端点仅通过本地 admin Unix socket 访问，不暴露公网 listener；`backup` 不做异地加密/轮转，`verify` 只报告不修复；provider 凭据按 name/kind 绑定 AES-GCM，master key 不匹配时启动失败。
- **定时演练**：生命周期与备份损坏演练默认只使用本地 CA 和隔离目录；cron 包装脚本要求
  已安装 `warden-server`、`flock`、`timeout`，并需要 cron/systemd 调度器实际运行。它证明
  坏归档会被拒绝，不替代真实 staging 备份恢复或公网 ACME/DNS 验收。

## 6. 验证与验收

```bash
deploy/pre-release-check.sh
make check cli-ux-smoke
make alert-lifecycle-e2e docs-consistency
make post-merge-regression backup-corruption-drill backup-corruption-drill-cron
make rotation-drill monitoring-integration verify-deployment
make p8-acceptance e2e-acceptance post-install-acceptance
make prometheus-verify clean-install-smoke
make ga-acceptance
```

GA 候选的通过记录、门禁输出与已知限制见
[`acceptance/p33-ga-rc.md`](acceptance/p33-ga-rc.md)，post-GA 加固与最终回归记录见
[`acceptance/p36-post-ga-hardening.md`](acceptance/p36-post-ga-hardening.md) 和
[`acceptance/p37-ga-polish.md`](acceptance/p37-ga-polish.md)，告警场景矩阵与 on-call 决策树见
[`acceptance/p38-ga-ops-e2e.md`](acceptance/p38-ga-ops-e2e.md)，p40–p47 的运维、看板、灾备、
安全、合并后回归与契约快照记录见
[`acceptance/p46-post-merge-regression.md`](acceptance/p46-post-merge-regression.md)、
[`acceptance/p47-contract-snapshot.md`](acceptance/p47-contract-snapshot.md)
及其引用的 p40–p45 报告；p48–p59 的遥测、容量、跨平台、RFC 2136 DNS-01、审计归档保留、
发布文档对账与管理面控制平面记录见
[`acceptance/p58-audit-retention.md`](acceptance/p58-audit-retention.md)、
[`acceptance/p58-par-release-status.md`](acceptance/p58-par-release-status.md) 与
[`acceptance/p59-admin-control-plane.md`](acceptance/p59-admin-control-plane.md)
及其引用的各迭代验收报告。发布包的校验方式：

```bash
make release
make release-verify
(cd dist && sha256sum -c SHA256SUMS)
```

## 7. 回滚

- 保留上一版本二进制、发布包、旧 agent 二进制和升级前备份。
- 服务端回滚：`deploy/install.sh rollback`；agent 回滚用旧二进制重装。
- schema 已升级到 v2 时，回滚二进制不会降级数据库；必须按
  [`docs/RELEASE.md`](RELEASE.md) §6.2 恢复升级前备份。
- 回滚后确认 `/healthz`、`/readyz`、`/metrics`、`alerts list` 与首轮续期恢复正常。

## 8. 支持与反馈

- 值班速查：[`docs/RUNBOOK.md`](RUNBOOK.md)
- 部署与排障：[`docs/DEPLOY.md`](DEPLOY.md) / [`docs/FAQ.md`](FAQ.md)
- CLI 与告警命令：[`docs/CLI.md`](CLI.md) / [`docs/alerting.md`](alerting.md)
- 发布流程与检查单：[`docs/RELEASE.md`](RELEASE.md) /
  [`RELEASE-CHECKLIST.md`](../RELEASE-CHECKLIST.md)
