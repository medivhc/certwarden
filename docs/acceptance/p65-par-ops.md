# P65 验收：看板发布 CLI 演练与基准刷新

- **验收对象**：在 `origin/main` @ `ede1552`（p64-par-ops 已合入）上补齐可运行的看板发布/对账
  CLI 演练，接入运维/发布文档与发布检查清单，并刷新本地控制面基准。
- **分支**：`p65-par-ops`（从 `origin/main` @ `ede1552` 新建）。
- **验收日期**：2026-12-19。
- **结论**：**通过**。新增 `deploy/tests/dashboard-drill.sh` 与 `make dashboard-drill`，
  在隔离 SQLite 数据目录中使用真实 `warden-server dashboard` 验证五种派生状态、状态优先级、
  到期排序、`days_left` 取整、续期记录、逐证书漂移去重、4 文件原子发布与 `status.json` 对账、
  `336h/72h` 阈值重分类及护栏拒绝，输出 JSON/Markdown 报告；新增
  `TestP65DashboardDrillContract` / `TestP65DashboardDrillRuns`；同步
  `docs/DASHBOARD.md`、`docs/RUNBOOK.md`、`docs/RELEASE.md`、`README.md`、`deploy/README.md`
  与 `RELEASE-CHECKLIST.md`，并补记 `docs/acceptance/p64-next.md` 的发布清单索引；在
  `docs/benchmarks.md` 记录 2026-12-19 基于 `ede1552` 的基准复跑。不修改生产代码、告警规则、
  安装器或发布流程。

## 1. 发现

1. `docs/DASHBOARD.md` §3.1 给出了 `warden-server dashboard --out` 与 `--json` 的值班用法，
   §4 与 §5 定义了五种派生状态、优先级、`days_left` 取整、续期/漂移字段和 `/metrics` 对账口径；
   单元测试与 inventory 对账测试覆盖内部代码路径，但没有一个可反复运行、留 JSON/Markdown
   证据的真实 CLI 发布演练。
2. 看板发布最容易出错的环节——`--out` 四文件原子替换、`status.json` 与 `--json` 一致、
   `revoked > expired > critical > warning > ok` 优先级、`days_left` 向上取整、多个漂移 agent
   只计一次、`--warning`/`--critical` 重分类以及非法参数失败闭合——缺少跨 CLI、渲染与目录
   发布的二进制级回归。
3. `RELEASE-CHECKLIST.md` 功能门禁尚无 `make dashboard-drill`，发布前只能用临时数据库手工
   验证 `dashboard` 输出。
4. 运行 `make docs-consistency` 时发现 `docs/acceptance/p64-next.md` 只被 CHANGELOG 引用、
   未进入发布清单，导致 `make release-preflight` 的 acceptance-index 失败；本轮一并补齐。

## 2. 交付

| 文件 | 变更 |
| --- | --- |
| `deploy/tests/dashboard-drill.sh` | 新增可执行看板发布/对账演练；7 步：`build-binary`、`seed-dashboard`、`snapshot-json`、`publish-directory`、`custom-thresholds`、`guardrails`、`final-state`；支持 `--report-dir DIR`、`--json`，未知参数退出 2 |
| `deploy/tests/p65_dashboard_drill_contract_test.go` | 锁定脚本/文档/MAKE/检查单/CHANGELOG/验收契约，并实际执行演练断言 JSON/Markdown 报告与退出码 |
| `Makefile` | 新增 `dashboard-drill` 目标与 `.PHONY`，支持 `DASHBOARD_DRILL_REPORT_DIR` / `DASHBOARD_DRILL_FLAGS` |
| `docs/DASHBOARD.md` | §3.1 记录 `make dashboard-drill`，§8 测试表加入 CLI 演练 |
| `docs/RUNBOOK.md` | §4.1 看板对账前增加隔离演练入口 |
| `README.md`、`deploy/README.md`、`docs/RELEASE.md` | 构建/发布命令与说明接入 `make dashboard-drill` |
| `RELEASE-CHECKLIST.md` | 功能门禁加入 `make dashboard-drill` 及可勾选项；验收索引补 `docs/acceptance/p64-next.md` 与 `docs/acceptance/p65-par-ops.md` |
| `CHANGELOG.md` | `[Unreleased]` 记录 p65-par-ops 演练、文档接线与基准刷新 |
| `docs/benchmarks.md` | 新增 P65 基准复跑章节与 fsync/负载环境说明 |

## 3. 演练覆盖

1. `build-binary`：Go 1.26 构建隔离的 `warden-server` 并验证 `version`。
2. `seed-dashboard`：`migrate` 后向隔离 SQLite 预置 6 张证书（覆盖 `ok`/`warning`/`critical`/
   `expired`/`revoked`，含“存储 expired 但 NotAfter 未到”“revoked 且已过期”的优先级样本）、
   多 SAN、3 个 agent（含 revoked）、5 条安装报告与 3 条续期记录。
3. `snapshot-json`：真实 `warden-server dashboard --json` 断言 summary（total/ok/warning/critical/
   expired/revoked/drift）、到期排序、每种派生状态、`days_left = ceil(seconds/86400)`、SAN 回退、
   最新续期选择、逐 agent 漂移与排序、同一证书多 agent 漂移只计一次。
4. `publish-directory`：真实 `warden-server dashboard --out` 断言恰好 4 个非空文件、
   `status.json` 权限 `0644`、无临时文件残留、`index.html` 引用 `styles.css`/`app.js`/
   `status.json`，并与 `--json` 快照的 summary/证书状态/agents 一致。
5. `custom-thresholds`：`--warning 336h --critical 72h` 将 20 天证书从 `warning` 重分类为
   `ok`，同时保持 3 天证书 `critical`、存储 expired/revoked 优先级不变。
6. `guardrails`：无 `--out/--json`、`--warning 0s`、`critical > warning`、缺失数据库、多余参数、
   非法 duration 全部非零拒绝并输出预期提示。
7. `final-state`：再次发布覆盖既有目录，断言仍只有 4 个文件、无临时文件、`status.json` 与新的
   `--json` 快照一致且 `generated_at` 单调不倒退。

## 4. 验证

```bash
export PATH=/usr/local/go/bin:$PATH
go version                                      # go1.26.12 linux/amd64
gofmt -l .
go build ./...
go vet ./...
go test ./... -count=1
make alert-escalation-drill
make dashboard-drill
make alert-threshold-drill
make release-preflight
make docs-consistency
```

- `TestP65DashboardDrillContract` / `TestP65DashboardDrillRuns` 通过。
- `make dashboard-drill`：7 steps, 0 failed。
- `make dashboard-drill` 报告示例：`dist/dashboard-drill-<UTC>/dashboard-drill.{json,md}`。
- 基准复跑数据与宿主机负载/fsync 说明见 [`docs/benchmarks.md`](../benchmarks.md) 的
  “P65 看板发布 CLI 演练与基准复跑（2026-12-19）”章节。

## 5. 风险与后续

- 演练使用相对当前时间生成的到期窗口与宽松边界（20d/3d/90d），避免跨日抖动；`days_left`
  以输出 `generated_at` 精确计算，不做固定天数硬编码。
- 本演练不启动 `serve` 或 HTTP `/metrics`；看板 summary 与 inventory gauge 的同源代码路径
  继续由 `internal/inventory` 与 `internal/integration` 测试锁定。
