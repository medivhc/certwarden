# P46 合并后整合回归：告警生命周期 / 运维看板 / 安全加固

- **分支**：`p46-post-merge-regression`
- **基线**：`origin/main` @ `a11a397`（p42–p45 合入后的 merge commit）
- **验收日期**：2026-12-13
- **环境**：Linux 5.15 x86_64；`go1.26.12 linux/amd64`
- **结论**：**通过**。新增 3 条真实 SQLite + HTTP webhook 的整合场景，覆盖 p42 看板 /
  telemetry 对账、p43–p44 的备份与发布门禁周边、p45 轮换冷却与失败告警安全语义；
  GA 发布说明刷新到 p46，`go build` / `go vet` / `go test ./...` 与文档契约全绿。

本报告不替代 p40–p45 各自的专项验收，也不覆盖真实公网 ACME/DNS、systemd 实机 timer 或
Prometheus/Alertmanager 实机路由；这些仍按 `REAL-ACME-SMOKE.md`、`DEPLOY.md` 与对应报告执行。

## 1. 回归范围

| 迭代 | 合入能力 | P46 断言点 |
| --- | --- | --- |
| p42 | `internal/inventory` 由 `serve` 投影到期指标；看板与 `/metrics` 共用 `dashboard.Evaluate`；吊销证书不进入 expiry 序列；删除证书整族替换 | 同一 SQLite 上 dashboard summary、inventory states 与 `/metrics` gauge 一致；证书吊销后 critical → revoked、expiry 序列消失；同库中的告警 ack 记录在两次刷新后仍为 acknowledged |
| p45 | agent `days_left` 仅作提示；健康证书 24h 冷却，服务端确认 ≤7d 才绕过；`renewal.failed` 在证书不可读/终态写库失败时仍投递 | 伪造 `days_left=1` 只能触发一次续期，第二次经服务与 HTTP 均返回限流；看板与 expiry gauge 保持服务端 20 天剩余；失败告警投递后 ack 在 inventory 刷新后仍在 |
| p44/p45 | OpenAPI 运行时抽查、失败告警链路与指标 | 真实 scheduler → lifecycle → webhook 的 `renewal.failed` 携带 CA 原因，`certwarden_renewals_total{result="failed"}` 为 1，看板仍显示 warning 而非 critical |

## 2. 新增场景

文件：`internal/integration/post_merge_regression_test.go`；入口：`make post-merge-regression`。

| # | 用例 | 覆盖 | 关键断言 |
| --- | --- | --- | --- |
| 1 | `TestPostMergeDashboardTelemetryLifecycleReconcile` | p42 看板/telemetry + 告警生命周期 | 5 张证书的 summary 为 ok/warning/critical/expired/revoked 各 1；inventory 与 5 个 `certwarden_dashboard_certificates_total{state}` 对账；critical 剩余约 6 天；吊销证书不出现在 expiry 序列；告警 ack 在吊销与两次刷新后仍为 `acknowledged` |
| 2 | `TestPostMergeForgedAgentHintKeepsDashboardOnServerExpiry` | p45 轮换冷却 + p42 看板 | 首次 `RequestRenewal(days_left=1)` 成功，第二次服务层返回 `ErrRateLimited`、HTTP 返回 429；看板行与 expiry gauge 使用服务端 20 天剩余；`renewal.failed` 告警可投递并 ack，inventory 刷新后状态保持 |
| 3 | `TestPostMergeRenewalFailureAlertReachesDashboard` | p45 失败告警 + p41/p42 看板 | 真实 scheduler + CA 失败产生 `renewal.failed`，错误含 `CA unavailable`；失败指标为 1；看板与 inventory 为 warning=1、critical=0；expiry gauge 约 10 天；ack 在刷新后仍为 acknowledged |

三条用例共用 `newFixture` 的真实 SQLite、`alerts.NewLifecycle`、`alerts.NewWebhook` 与
`httptest` HTTP 接收端；只有 CA 使用确定性的 fake issuer 返回固定错误。场景不修改生产代码，
也不依赖时间睡眠推进状态。

## 3. 发布说明刷新

`docs/RELEASE-NOTES-GA.md`：

- 覆盖范围由 p29–p38 刷新到 p29–p46，验收记录补 p40–p46 链接。
- 发布亮点新增运维看板、安全加固、灾备与审计，发布门禁补 `make post-merge-regression`。
- 升级步骤新增 `dashboard --out` 验收命令、`dashboard.enabled/publish.dir` 配置提示与
  升级前备份损坏演练。
- 已知限制移除“dashboard 发布仍待接线”，改为说明静态页发布、反向代理与鉴权边界。
- 验证清单加入 `make post-merge-regression backup-corruption-drill`。

`CHANGELOG.md` 的 `[Unreleased]/Added` 增加 p46 条目并链接本报告。

## 4. 回归门禁

| 门禁 | 命令 | 结果 |
| --- | --- | --- |
| 格式 | `gofmt -l .` | 无输出 |
| 构建 | `go build ./...` | PASS |
| 静态检查 | `go vet ./...` | PASS |
| 单元/契约测试 | `go test ./... -count=1` | PASS |
| P46 场景 | `make post-merge-regression` | PASS（3/3） |
| 文档契约 | `make docs-consistency` | PASS |

## 5. 复现

```bash
export PATH=/usr/local/go/bin:$PATH GOTOOLCHAIN=go1.26.12
cd /home/appen/repos/certwarden   # 或你的仓库检出目录

gofmt -l .
go build ./... && go vet ./... && go test ./... -count=1
make post-merge-regression
make docs-consistency
```

## 6. 遗留风险

- 真实 CA 的限流/退避与本地 fake issuer 仍有差异；上线前按 `REAL-ACME-SMOKE.md` 在
  staging 验证。
- 场景只覆盖单进程内 lifecycle 与 webhook；多副本同时 ack/silence 的竞争仍依赖 SQLite
  写事务，生产多副本部署前应确认共享存储语义。
- 备份损坏演练与 Prometheus 路由为独立门禁，本报告只验证其文档与入口未被本次刷新破坏。
