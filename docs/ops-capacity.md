# P55 运维深化：容量与可观测性目标清单

- **任务**：`p55-ops-capacity`
- **基线**：`origin/main` @ `ca564da`
- **日期**：2026-12-14
- **原则**：只补可观测性，不改任务状态机、协议/看板 JSON、加密层与生产配置契约。

## 1. 盲区盘点

| 面 | 现状 | 盲区 / 影响 |
|---|---|---|
| health | `/readyz` 已做数据库、master key、token signing key 的依赖检查；HTTP 中间件记录请求量 | `certwarden_health_checks_total` 在指标目录里仍是“预留”，生产从未产生样本。ready/not-ready 抖动、探针频率、503 窗口都只能看 HTTP 计数器，无法直接按 readiness 聚合并告警 |
| telemetry / alerts | 告警生命周期已持久化（firing/acknowledged/resolved、silence、ack、resolve），CLI 可操作 | `/metrics` 没有任何告警状态。值班只能依赖 webhook 是否成功，无法回答“当前有多少 firing、ack 积压多少、有多少生效 silence”，也无法用 Prometheus 做容量/积压观察 |
| renewal | `certwarden_renewals_total{result}` 只有 succeeded/failed；`certwarden_scheduler_tick_seconds` 只测扫描耗时 | 单次续期耗时长、CA/HTTP 超时被折叠进 failed，无法区分“慢”和“真失败”。容量评估只能看扫描，看不到签发/落库阶段的尾延迟 |
| dashboard | `status.json` 有证书、agent、drift、续期摘要 | 页面没有告警区块。`protocol.Snapshot` 是对外契约，本次不扩展字段，避免 agent/页面/API 兼容性风险 |

## 2. 目标（本迭代实施）

1. **接通 readiness 指标**
   - `/readyz` 每次探针都产生 `certwarden_health_checks_total{status="ready|not_ready"}`。
   - 指标目录从“预留”改为“生产”，文档与契约测试同步。
   - 只增加观察，不改变 `/readyz` 的状态码、JSON 与超时行为。

2. **暴露告警生命周期与 silence 规模**
   - 新增 `certwarden_alerts_total{status="firing|acknowledged|resolved"}`，三种状态始终输出 0 值。
   - 新增 `certwarden_alert_silences_total`（当前生效 silence 数）。
   - 由 serve 的 inventory 刷新（`dashboard.refresh_interval`，默认 60s）从 SQLite 投影，和现有证书/agent gauge 同一节奏。
   - 只读投影，不改变告警状态机、ack/silence/resolve 语义或 webhook 行为。

3. **续期耗时与超时观测**
   - 新增 `certwarden_renewal_duration_seconds{result="succeeded|failed|timeout"}`（最近一次尝试的整段耗时）。
   - 失败结果中，可判定为超时（`context.DeadlineExceeded` 或 `net.Error.Timeout()`）的记为 `timeout`，其余仍为 `failed`。
   - 进程关闭导致的 `context.Canceled` 不计入成功/失败/超时，保持既有“关机不算证书失败”的语义。
   - 只增加观察；不新增每次续期的强制超时，不改变重试、退避和状态机。

## 3. 非目标

- 不修改 `pkg/protocol.Snapshot` / 看板 `status.json` 字段，不在页面新增告警区块。
- 不新增 `/readyz` 的检查项，不改变 readiness 的成功/失败判定。
- 不修改续期状态机、重试退避、并发度、ACME/DNS 客户端超时配置。
- 不修改加密层、master key、token 签名或分发协议。
- 不新增 server.yaml 配置项，不改变既有告警阈值或新增 Prometheus 告警规则。
- 不把预留指标（distribution/DNS）顺带接线；它们需要独立的调用点审计。

## 4. TDD 计划

先补会失败的测试，再实现：

| 层 | 测试 | 期望 |
|---|---|---|
| health | `Checker.SetObserver` 在 ready / not_ready 时回调；observer panic 不影响结果 | 先失败（API 不存在） |
| api | `/readyz` 200/503 后 `/metrics` 出现对应 `health_checks_total{status}` | 先失败（无样本） |
| telemetry | 新 gauge 的 HELP/TYPE/label 与稳定排序 | 先失败（方法/目录不存在） |
| inventory | fake source 返回 firing/ack/silence，断言 `alerts_total` 三态与 silence 数 | 先失败（接口/方法不存在） |
| renewal | fake issuer 返回 `net.Error` 超时，断言 `timeout` 计数与 duration 样本；普通错误仍为 `failed`；正常成功仍为 `succeeded` | 先失败（分类/接口不存在） |
| contract | p50 wiring 映射、TELEMETRY 文档、指标目录 `Wired=true` | 实现后转绿 |

## 5. 验收口径

- `gofmt -l .` 无输出，`go build ./...`、`go vet ./...` 干净。
- `go test ./... -count=1` 全绿（含 `internal/renewal`、`internal/inventory`、
  `internal/api`、`deploy/tests`、`deploy/prometheus`）。
- 新增指标在 `docs/TELEMETRY.md` 和 `docs/MONITORING.md` 有查询示例。
- 不改变任何既有对外 JSON、HTTP 状态码或告警状态机行为。
