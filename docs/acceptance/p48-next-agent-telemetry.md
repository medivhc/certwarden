# P48-Next agent 生命周期遥测接线

- **分支**：`p48-next`
- **基线**：`origin/main` @ `ba4fb06`（p47 OpenAPI 契约快照与演练常态化合入后的 merge commit）
- **验收日期**：2026-12-14
- **环境**：Linux x86_64；`go1.26.12 linux/amd64`
- **结论**：**通过**。`serve` 的 inventory 刷新现在把 agent 生命周期一并投影到
  `/metrics`，补齐了此前只在文档和告警规则中出现、生产路径未发出的
  `certwarden_agent_last_seen_seconds`，并新增 `certwarden_agents_total{status}`。
  真实 SQLite 集成测试覆盖注册、安装报告、从未上报、主动吊销与整族替换；
  `gofmt` / `go build` / `go vet` / `go test ./...` 与文档契约均通过。

本报告只覆盖离线 SQLite → `/metrics` 投影，不替代真实 Prometheus/Alertmanager 实机抓取，
也不覆盖真实公网 ACME/DNS；这些仍按 `docs/MONITORING.md`、`docs/DEPLOY.md` 与
`docs/REAL-ACME-SMOKE.md` 执行。

## 1. 缺口与修复

| 项目 | 修复前 | 修复后 |
| --- | --- | --- |
| agent 最后上报 | 规则、文档和 `telemetry.SetAgentLastSeen` 都已存在，但生产 `serve` 从未调用，`CertwardenAgentStale` 永远没有数据 | `inventory.Refresh` 每次刷新都从 SQLite 读取 agent 与安装报告，写入 `certwarden_agent_last_seen_seconds{agent}` |
| agent 规模 | 只能看证书/看板漂移，没有 fleet 生命周期计数 | 新增 `certwarden_agents_total{status="active"|"revoked"}` |
| 吊销节点 | 若按 agent 逐条 set，吊销后标签不会消失，会持续触发失联告警 | last-seen 改为整族替换；已吊销 agent 只进入 `status="revoked"` 计数，不进入 last-seen 序列 |
| 从未上报 | 无时间戳可表达 | 取最近一次安装报告时间；没有报告时回退到 agent 注册时间；两者都为空则跳过 |
| 文档状态 | `deploy/prometheus/README.md` 标记“待分发 API 接线” | 标记为 `serve` 按 `dashboard.refresh_interval` 刷新，并说明吊销/删除的序列行为 |

## 2. 实现要点

- `internal/telemetry/telemetry.go`
  - 新增 `SetAgentTotal(status, total)`：`certwarden_agents_total{status}` gauge。
  - 新增 `SetAgentLastSeenSeries(map[string]time.Time)`：使用 `replace` 整族替换
    `certwarden_agent_last_seen_seconds`，零时间跳过，标签转义沿用 `labelKey`。
  - 保留 `SetAgentLastSeen` 供单点写入与既有契约测试使用。
- `internal/inventory/inventory.go`
  - `Source` 增加 `ListAgents`，`Metrics` 增加 `SetAgentTotal` 与
    `SetAgentLastSeenSeries`；`serve` 传入的 `*store.SQLiteStore` 已实现。
  - 状态计数始终输出 `active` 与 `revoked` 两个零值起点，避免空库时 gauge 缺失。
  - 最后上报时间取 `agent.last_seen_at`、最近一次 `agent_cert_reports.last_seen_at`
    （缺失时 `installed_at`）与注册时间的最大值；重复名称取更晚的时间。
  - 已吊销 agent 从 last-seen 序列排除，但保留在状态计数中。
- `cmd/warden-server/serve.go`
  - 刷新日志增加 active/revoked agent 数与 last-seen 序列数，便于排障时确认投影规模。
- `deploy/prometheus/rules_contract_test.go`
  - 指标/标签契约加入 `certwarden_agents_total{status}`，并渲染新 setter，防止
    `/metrics` 与规则 schema 漂移。

## 3. 测试与断言

| 测试 | 层次 | 关键断言 |
| --- | --- | --- |
| `TestRefreshProjectsDashboardStateAndExpiry` | `internal/inventory` | active=4 / revoked=1；last-seen 4 条；报告时间优先于注册时间；已吊销 agent 不出现 |
| `TestRefreshReplacesStaleSeries` | `internal/inventory` | 空库刷新后 last-seen 清空、agent 计数归零 |
| `TestAgentLifecycleMetricsReplaceSeries` | `internal/telemetry` | 标签转义、整族替换、吊销标签消失、状态计数不受 last-seen 替换影响 |
| `TestAgentTelemetryFollowsRevocation` | `internal/integration`（真实 SQLite） | 注册 → 报告 → 首次刷新 active=4/revoked=1；吊销一个 active agent 后 active=3/revoked=2，且该 agent 的 last-seen 序列消失，存活 agent 保留 |
| `TestTelemetryMatchesRuleSchema` | `deploy/prometheus` | 暴露的指标名/标签与告警规则契约一致 |

复现：

```bash
export PATH=/usr/local/go/bin:$PATH GOTOOLCHAIN=go1.26.12
go test ./internal/inventory ./internal/telemetry ./deploy/prometheus -count=1
go test ./internal/integration -run '^TestAgentTelemetryFollowsRevocation$' -count=1 -v
```

## 4. 运维验证

```bash
# 状态计数
curl -fsS http://127.0.0.1:8443/metrics | grep '^certwarden_agents_total'

# 最久未上报的 active agent（revoked 不出现）
curl -fsS http://127.0.0.1:8443/metrics \
  | grep '^certwarden_agent_last_seen_seconds' \
  | sed -E 's/.*agent="([^"]+)".*/\1/' | head
```

判读：

- `certwarden_agents_total{status}` 应与看板 `agents` 列表的 active/revoked 数一致。
- 吊销一个 agent 后，下一次 `dashboard.refresh_interval` 内 active 减一、revoked 加一，
  该 agent 的 `certwarden_agent_last_seen_seconds` 序列消失。
- `CertwardenAgentStale` 只应针对仍为 active 且超过 15 分钟未上报的 agent。

## 5. 门禁

| 门禁 | 命令 | 结果 |
| --- | --- | --- |
| 格式 | `gofmt -l .` | 无输出 |
| 构建 | `go build ./...` | PASS |
| 静态检查 | `go vet ./...` | PASS |
| 单元/契约/集成测试 | `go test ./... -count=1` | PASS |
| 文档契约 | `make docs-consistency` | PASS |

## 6. 遗留风险

- 本次投影周期跟随 `dashboard.refresh_interval`（默认 60s）；agent 上报后最多约一个周期
  才反映到 `/metrics`。`CertwardenAgentStale` 的 15 分钟窗口足以吸收该延迟。
- 名称重复的 agent 共用 `agent` 标签时取更晚的上报时间；如需逐个区分应以 agent ID 作为
  标签，这会改变现有告警文案与看板约定，留待后续显式设计。
- 真实 Prometheus 抓取、Alertmanager 路由与多副本并发刷新未在本报告范围内验证。
