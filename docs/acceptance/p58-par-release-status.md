# P58 验收：发布与运维文档状态对账

- **验收对象**：p41 看板接线与 p56 遥测接线完成后，发布/运维文档中残留的“待接线”口径，以及 GA 发布说明、发布清单与 CHANGELOG 对 p52–p57 的覆盖缺口。
- **分支**：`p58-par-release-status`（从 `origin/main` @ `42bcaf3` 新建）。
- **基线**：`origin/main` @ `42bcaf3`（已合并 p57-par-audit-emit、p57-rfc2136-dns 与 p56-ops-iter）。
- **验收日期**：2026-12-19。
- **结论**：**通过**。纠正 4 处过期的“dashboard/订单/DNS 指标待接线”说明；`docs/RELEASE-NOTES-GA.md` 补齐 p52–p57 与现代码/验收链接；`RELEASE-CHECKLIST.md` 补齐 p52–p58 报告项；补记 3 条在合并中丢失的 CHANGELOG 条目；新增契约测试锁定文档状态与发布索引。不改生产行为。

## 1. 发现与修正

| 文件 | 过期/缺失内容 | 修正 |
|---|---|---|
| `README.md` | 可观测条目仍称“静态页发布到 nexus 锚点的能力待接线”，与同页实现状态和 `docs/DASHBOARD.md` 矛盾 | 改为 `dashboard` 静态页生成/周期发布已接通（`dir` / `nexus-page-dir`），`/metrics` + Prometheus/Alertmanager 负责主动告警 |
| `docs/DEPLOY.md` | 实现状态仍称“dashboard 发布等其余子系统仍按各自状态标记”；§6.3 仍称 dashboard 发布等业务指标随子系统接线生效 | 明确 dashboard 发布、告警生命周期与 telemetry 投影均已接线；p56 起 catalog 全部 family 已接线，订单/ACME/DNS 样本依赖 `acme.cas` 与实际订单 |
| `docs/MONITORING.md` | §7 已知限制仍称“订单、DNS 等指标尚未全部由生产调度器产生” | 改为全部 telemetry family 已接线，并指向 `TELEMETRY.md` §2/§7 的接线状态 |
| `docs/RELEASE.md` | 发布检查单仍要求记录“dashboard 发布与真实公网 DNS 验收待完成” | 改为真实公网 ACME/DNS 与平台真机验收项；dashboard 发布、ACME 调度与全部遥测 family 均已接线 |
| `docs/RELEASE-NOTES-GA.md` | 覆盖范围、验收链接与变更摘要只到 p51，缺少 p52–p57（含 cw-next-sec） | 覆盖范围、验收记录、升级说明、亮点、变更摘要（新增 p48–p58 行）和已知限制同步到 p58 |
| `RELEASE-CHECKLIST.md` | §6 验收报告项只到 p51 | 补充 p52–p58 各验收报告与判据 |
| `CHANGELOG.md` | 缺少 p52-contract、p56-ops-iter、p57-rfc2136-dns 条目（对应验收报告均声明改了 CHANGELOG，但合并后丢失） | 分别补记到 `Fixed`/`Added`，并新增 p58 文档对账条目 |
| `deploy/tests/p58_release_status_contract_test.go` | 无回归保护 | 新增 2 个契约测试，锁定无过期口径、生产调用点存在、验收链接可解析与近期迭代覆盖 |

## 2. 新增契约测试

- `tests.TestP58ReleaseDocsReflectWiredSubsystems`
  - 禁止 README / DEPLOY / MONITORING / RELEASE 再出现 4 组过期状态原文。
  - 要求修正后的状态说明存在，并核对 `telemetry.Catalog()` 无 `Wired=false`。
  - 校验生产调用点 `ObserveDashboardPublish(`、`ObserveOrder(`、`ObserveDNS(`、`DistributionMiddleware(` 仍在源码中，避免文档再次领先实现。
- `tests.TestP58ReleaseNotesAndChangelogCoverRecentIterations`
  - 校验 p52–p57、cw-next-sec 与 p58 的验收报告存在，且在 GA 发布说明、发布检查单与 CHANGELOG `[Unreleased]` 中可发现。
  - 解析 GA 发布说明中的全部 `acceptance/*.md` 链接并确认磁盘存在；要求变更摘要包含 p52–p58 行。

## 3. 验证结果

```text
gofmt -l .                          无输出
go build ./...                      PASS
go vet ./...                        PASS
go test ./... -count=1              PASS
make docs-consistency               PASS
deploy/pre-release-check.sh         PASS
```

关键测试：

- `tests.TestP58ReleaseDocsReflectWiredSubsystems`
- `tests.TestP58ReleaseNotesAndChangelogCoverRecentIterations`
- 既有 `tests.TestP56ReservedMetricsFullyWired`、`tests.TestP46PostMergeRegression`、`tests.TestP51RecentIterationChangelogCoverage` 继续通过。

## 4. 非目标

- 不改动任何生产代码、配置、OpenAPI、告警规则或数据库 schema。
- 不把历史验收报告（如 `p33-ga-rc.md` 中当时真实的“待接线”记录）改写成现状；历史报告保留时间点证据。
- 不新增真实公网 ACME/DNS 或 Windows/Termux 真机验收结果。

## 5. 变更文件

- `README.md`、`docs/DEPLOY.md`、`docs/MONITORING.md`、`docs/RELEASE.md`
- `docs/RELEASE-NOTES-GA.md`、`RELEASE-CHECKLIST.md`、`CHANGELOG.md`
- `deploy/tests/p58_release_status_contract_test.go`
- `docs/acceptance/p58-par-release-status.md`
