# P45 证书轮换与失败告警安全加固

- **分支**：`p45-security-hardening`
- **基线**：`origin/main` @ `20f65ef`（已包含 p40–p44）
- **验收日期**：2026-12-13
- **环境**：Linux x86_64；`go1.26.12 linux/amd64`
- **结论**：**通过**。修复 4 项证书轮换/失败告警的安全与可靠性缺陷；
  `go build ./...`、`go vet ./...`、`go test ./... -count=1`、`make docs-consistency` 全绿。

本报告不覆盖真实公网 ACME/DNS、真实 CA 429 压测、systemd 实机 timer 与
Prometheus/Alertmanager 路由；这些仍按 `REAL-ACME-SMOKE.md`、`DEPLOY.md` §7 与
`PLATFORMS.md` 执行。

## 1. 审计范围与方法

审计对象：

- `internal/renewal`：调度扫描、到期重试、`RequestFromAgent`、`Execute`/`fail` 告警路径；
- `internal/distribution`：agent 侧 `renew-request` 的授权、限流与续期行创建；
- `internal/api/agent.go` 与 `pkg/protocol`：请求体字段与状态码映射；
- `internal/alerts`：`renewal.failed` 事件、去重与生命周期语义；
- `docs/DESIGN.md`、`docs/openapi.yaml`、`docs/MONITORING.md`、`docs/RUNBOOK.md`、
  `docs/alerting.md`：契约与值班文档。

方法：逐条对照“不受信任输入 → 决策 → 外部副作用（ACME 订单/告警）”，并用真实 SQLite store、
真实证书仓库和真实 HTTP 路由补回归测试；只替换 ACME issuer 与告警接收端。

## 2. 发现与修复

| # | 级别 | 发现 | 修复 |
| --- | --- | --- | --- |
| F1 | 高 | `renewal.Scheduler.RequestFromAgent` 信任 agent 传入的 `days_left`：健康证书只要声称 `days_left=1` 就绕过 24h 冷却。失败重试后可被反复触发，形成 ACME 订单风暴并消耗 CA 配额。 | 完全忽略客户端 `days_left`，始终按 `cert.NotAfter` 计算；日志也使用服务端值。 |
| F2 | 高 | `distribution.Service.RequestRenewal` 同样忽略服务端剩余时间判定，并对剩余 30 天内的证书无条件跳过冷却；该区间正好覆盖默认续期窗口，等于对大多数待续期证书关闭限流。 | 服务端按证书行计算剩余天数；健康证书继续 24h 限一次，只有服务端确认剩余 ≤7d 的 critical 证书才绕过冷却（与失败告警严重度边界一致）。 |
| F3 | 中 | `renewal.fail` 先读取证书行，读取失败时直接跳过 `notifyFailure`。数据库损坏/部分恢复时续期失败完全静默，只剩一条日志。 | 证书行不可读时仍发送 `renewal.failed`：保留 `certificate_id`、`renewal_id`、`error`，省略 `days_left`/`not_after`，severity 固定 `error`。 |
| F4 | 中 | 终态 `failed` 行写库失败时 `fail` 立即返回，跳过指标、trace 与告警；磁盘满等故障会把“续期失败”变成无告警。 | 先记录 `persistErr`，仍写指标、trace 和告警，并把 `persist failure: ...` 并入告警 `error`；返回值仍保留原始失败与持久化错误。 |

同时更新契约说明：`RenewRequest.days_left` 在 `pkg/protocol`、`docs/openapi.yaml` 和
`docs/DESIGN.md` 中明确为“advisory hint”，不得用于限流或严重度判定。

## 3. 回归测试

| 测试 | 位置 | 覆盖 |
| --- | --- | --- |
| `TestRequestFromAgentRateLimitAndCriticalBypass` | `internal/renewal/renewal_test.go` | 100d 健康证书声称 `days_left=1` 仍被限流；5d critical 证书声称 60d 仍可绕过冷却 |
| `TestRequestFromAgentSevenDayCriticalBoundary` | `internal/renewal/renewal_test.go` | 8d/7d 边界：声称 7d 不能改变 8d 的限流；服务端 7d 才绕过 |
| `TestFailureAlertSurvivesCertificateLookupError` | `internal/renewal/hardening_test.go` | 证书行不可读时仍发 `renewal.failed`，到期字段缺省，失败指标计数为 1 |
| `TestFailureAlertLookupErrorWithFailingChannelDoesNotPanic` | `internal/renewal/hardening_test.go` | 证书不可读且通知渠道失败时不会因 nil 证书 panic |
| `TestFailureAlertSurvivesPersistError` | `internal/renewal/hardening_test.go` | `failed` 行写库失败时仍发告警/指标，错误含 `persist failure` 与底层原因 |
| `TestAgentRenewalCooldownUsesServerDerivedExpiry` | `internal/integration/renewal_request_security_test.go` | 真实 SQLite + HTTP 路由：20d 证书声称 `days_left=1` 第二次返回 `429` |
| `TestAgentRenewalCriticalBypassUsesServerDerivedExpiry` | `internal/integration/renewal_request_security_test.go` | 5d 证书声称 90d 仍保留 critical 绕过 |

测试命令：

```bash
export PATH=/usr/local/go/bin:$PATH GOTOOLCHAIN=go1.26.12
go test ./internal/renewal -run 'RequestFromAgent|FailureAlertSurvives' -count=1 -v
go test ./internal/integration -run 'AgentRenewal' -count=1 -v
```

## 4. 回归门禁

| 门禁 | 命令 | 结果 |
| --- | --- | --- |
| 格式 | `gofmt -l .` | 无输出 |
| 构建 | `go build ./...` | PASS |
| 静态检查 | `go vet ./...` | PASS |
| 单元/契约测试 | `go test ./... -count=1` | PASS |
| 文档契约 | `make docs-consistency` | PASS |
| 预发布元数据 | `deploy/pre-release-check.sh --allow-dirty` | PASS（12 checks，0 failed，1 warned：脏树） |

新增 `deploy/tests/p45_security_contract_test.go` 锁定：客户端 `days_left` 不得成为可信输入、
失败告警必须覆盖“证书不可读/写库失败”两条路径，以及 CHANGELOG、验收文档和操作说明保持链接。

## 5. 复现

```bash
export PATH=/usr/local/go/bin:$PATH GOTOOLCHAIN=go1.26.12
cd /home/appen/repos/certwarden   # 或你的仓库检出目录

gofmt -l .
go build ./... && go vet ./... && go test ./... -count=1
make docs-consistency
deploy/pre-release-check.sh --allow-dirty
```

## 6. 遗留风险

- 真实 CA 的 429/5xx 行为仍可能与本地 fake issuer 不同；上线前应按
  `REAL-ACME-SMOKE.md` 在 staging 验证限流与退避。
- 证书行损坏时能发出 `renewal.failed`，但不会自动修复数据库；仍需按
  `RUNBOOK.md` 的备份恢复流程处理。
- 告警仍可能包含 ACME/CA 返回的错误文本；已截断至 1000 字节且不包含私钥/token/DNS 凭据，
  但自定义接收端仍应按不可信文本处理。
