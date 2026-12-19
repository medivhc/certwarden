# P62 验收：发布预检演练与基准刷新

- **验收对象**：在 `origin/main` @ `2ce96c0`（p61-par-ops 已合入）上补齐一次可运行的发布
  预检演练，关闭发布清单中 p60/p61 与历史验收报告索引缺口，并刷新本地控制面基准。
- **分支**：`p62-par-ops`（从 `origin/main` @ `2ce96c0` 新建）。
- **验收日期**：2026-12-19。
- **结论**：**通过**。新增 `deploy/tests/release-preflight.sh` 与 `make release-preflight`，
  可离线校验发布元数据、全部 acceptance 报告索引、必需发布资产、`pre-release-check` 元数据、
  告警阈值演练与文档契约，并生成 JSON/Markdown 报告；补齐 `RELEASE-CHECKLIST.md` 的
  `make alert-threshold-drill`、`make release-preflight` 与 p60/p61/历史验收索引；新增
  `TestP62ReleasePreflightContract` / `TestP62ReleasePreflightRuns` 执行测试；在
  `docs/benchmarks.md` 记录 2026-12-19 的 p62 基准复跑。不改生产代码或告警行为。

## 1. 发现

1. `p61-par-ops` 新增了 `make alert-threshold-drill`、`docs/alert-thresholds.md` 与
   `docs/acceptance/p61-par-ops.md`，但 `RELEASE-CHECKLIST.md` 未把阈值演练纳入功能门禁，
   也未索引 p60-admin-cli、p60-par-release-index、p61-par-ops 及部分历史验收报告。
2. `deploy/pre-release-check.sh` 覆盖版本/资产/脚本/构建/测试，但不检查 acceptance 报告是否
   同时出现在 CHANGELOG 与发布清单，也不串联运维阈值演练与文档契约。
3. 需要一个不依赖 root、网络、systemd 或公网 ACME 的**快速发布预检演练**，在完整构建/测试
   之前尽早发现发布元数据与索引漂移，并留下可归档的 JSON/Markdown 报告。

## 2. 变更

| 文件 | 变更 |
|---|---|
| `deploy/tests/release-preflight.sh` | 新增可执行发布预检脚本：`metadata`、`acceptance-index`、`release-assets`、`pre-release-metadata`、`alert-threshold-drill`、`docs-consistency` 六步；支持 `--report-dir`、`--skip-gates`、`--json`，失败保留日志并返回非零 |
| `Makefile` | 新增 `release-preflight` 目标（`RELEASE_PREFLIGHT_REPORT_DIR`/`RELEASE_PREFLIGHT_FLAGS`）并加入 `.PHONY` |
| `deploy/tests/p62_release_preflight_contract_test.go` | 新增契约测试锁定脚本/文档/Makefile/清单/CHANGELOG 接线，并实际运行 `--skip-gates` 校验 JSON/Markdown 报告与未知参数退出码 2 |
| `RELEASE-CHECKLIST.md` | 功能门禁新增 `make alert-threshold-drill`、`make release-preflight`；补齐 p60-admin-cli、p60-par-release-index、p61-par-ops、p62-par-ops 与历史验收归档索引 |
| `README.md`、`docs/RELEASE.md`、`deploy/README.md` | 增加 `make release-preflight` 命令与报告/边界说明 |
| `docs/benchmarks.md` | 记录 2026-12-19 基于 `2ce96c0` 的 p62 基准复跑 |
| `CHANGELOG.md` | 记录 p62-par-ops 发布预检演练、索引补齐与基准刷新 |

## 3. 演练覆盖

`make release-preflight` 默认输出到 `dist/release-preflight-<UTC>/`：

1. `metadata`：`VERSION` semver、`CHANGELOG.md` 版本段、`docs/openapi.yaml` `info.version`
   与 `docs/RELEASE-NOTES-GA.md` 版本提及一致。
2. `acceptance-index`：遍历 `docs/acceptance/*.md`，要求每个报告文件名同时被
   `CHANGELOG.md` 与 `RELEASE-CHECKLIST.md` 引用。
3. `release-assets`：必需发布文档/脚本存在，发布与演练脚本保持可执行位。
4. `pre-release-metadata`：运行
   `deploy/pre-release-check.sh --skip-tests --allow-dirty --json`，断言 `ok=true` 且包含
   `VERSION`/`CHANGELOG`/`openapi-version`/`assets`/`scripts-executable`/`scripts-syntax`/
   `tracked-secrets` 检查。
5. `alert-threshold-drill`：运行 `make alert-threshold-drill`，复用 p61 边界证书与阈值契约。
6. `docs-consistency`：运行 `make docs-consistency`，锁定 OpenAPI/CLI/发布清单/告警文档。

`--skip-gates` 跳过第 5/6 步用于元数据快速检查（契约测试也走该路径验证报告字段）；
任一失败步骤写入日志、报告 `ok=false` 并返回非零。脚本不替代完整 build/vet/test 门禁。

## 4. 验证结果

在 `p62-par-ops` 上使用 Go 1.26.12 执行：

```text
gofmt -l .                      无输出
go build ./...                  PASS
go vet ./...                    PASS
go test ./... -count=1          PASS
make release-preflight          PASS
make alert-threshold-drill      PASS
make docs-consistency           PASS
```

定向复现：

```bash
# 使用 Go 1.26.12 工具链
make release-preflight
RELEASE_PREFLIGHT_REPORT_DIR=/tmp/certwarden-preflight make release-preflight
bash deploy/tests/release-preflight.sh --skip-gates --json
go test ./deploy/tests -run '^TestP62ReleasePreflight' -count=1 -v
```

## 5. 基准刷新

2026-12-19（UTC 09:55:09–09:57:14）在 `origin/main` @ `2ce96c0` 上使用 Go 1.26.12 复跑
`make bench-issue BENCH_ISSUE_COUNT=5`、`make bench-agent-lifecycle`、`make bench-reconcile`
与 `make bench-alerts`，结果见 `docs/benchmarks.md` 的 P62 段落：批量续期中位
776.2 ms / 128.8 renewals/s，告警对账 steady 1.03/5.01/9.34 ms，agent 遥测 10k 为
3.44 ms/6.62 ms；同期负载约 7.4，签发与告警各有一轮约 2 s 的共享盘停顿，已单独记录。
本轮无生产代码变化，容量建议不变。

## 6. 非目标

- 不修改 `internal/alerts`、`cmd/warden-server/check.go`、Prometheus 规则、Alertmanager
  路由或任何生产行为。
- 不改变 `deploy/pre-release-check.sh` 的既有检查/参数语义、版本号、发布流程、schema 或遥测。
- 不把基准纳入 CI；绝对耗时仍依赖宿主磁盘。

## 7. 变更文件

- `deploy/tests/release-preflight.sh`、`deploy/tests/p62_release_preflight_contract_test.go`
- `Makefile`、`RELEASE-CHECKLIST.md`、`CHANGELOG.md`
- `README.md`、`docs/RELEASE.md`、`docs/benchmarks.md`、`deploy/README.md`
- `docs/acceptance/p62-par-ops.md`
