# P63 验收：升级回滚演练与基准刷新

- **验收对象**：在 `origin/main` @ `5c91cfb`（p62-par-ops 已合入）上补一次可运行的升级/回滚
  演练，将回滚门禁纳入发布检查清单，并刷新本地控制面基准。
- **分支**：`p63-par-ops`（从 `origin/main` @ `5c91cfb` 新建）。
- **验收日期**：2026-12-19。
- **结论**：**通过**。新增 `deploy/tests/rollback-drill.sh` 与 `make rollback-drill`，在不需
  root、systemd、网络或生产数据的隔离 `CERTWARDEN_ROOT` 中完整演练 v1 安装 → v2 升级与
  pre-upgrade 备份 → 回滚 v1 → 坏二进制升级自动回滚 → `rollback --to v2` → 回滚后
  `doctor`/`verify`/master key 不变，输出 JSON/Markdown 报告；新增
  `TestP63RollbackDrillContract` / `TestP63RollbackDrillRuns`；补齐发布清单、README、
  RELEASE 文档与基准记录。另补齐 `docs/acceptance/p61-next.md` 的发布清单索引，并修复
  `TestP61AlertThresholdDrill` 依赖真实时钟的跨整点脆弱性（仅增加测试时钟注入，默认行为不
  变）。不改变安装器逻辑、告警行为或任何生产默认行为。

## 1. 发现

1. `install-smoke` 已覆盖安装/升级/回滚的基础路径，但发布检查清单没有把可独立运行、
   可留档的**升级/回滚演练**列为功能门禁；docs/RELEASE.md 的升级/回滚章节只有人工步骤。
2. 回滚链路中最关键的几个契约——升级前 `pre-upgrade-*.tar.gz` 备份、`*.current` /
   `*.previous` 指针往返、坏二进制 upgrade 失败后自动回滚、`rollback --to` 显式目标、
   回滚后 master key 不变与数据目录 `verify`——缺少一个带结构化报告的一键演练。
3. 需要一个无需 root、systemd、Caddy、网络或公网 ACME 的演练，可在 CI/PR/发布前反复执行。
4. 合并 `p61-next` 后的首次全量测试还暴露两个既有门禁漂移：`docs/acceptance/p61-next.md`
   未列入 `RELEASE-CHECKLIST.md`（`make release-preflight` 的 acceptance-index 失败）；
   `TestP61AlertThresholdDrill` 用固定时刻造数据但 `runCheckUI` 默认读取真实 `time.Now`，
   在整点后跑会跨过 30/14/7/5 天严格边界造成桶漂移（12:05 UTC 实测失败）。二者均在本轮
   一并修复。

## 2. 变更

| 文件 | 变更 |
|---|---|
| `deploy/tests/rollback-drill.sh` | 新增可执行演练：`build-binaries`、`install-v1`、`upgrade-v2`、`rollback-v1`、`failed-upgrade-auto-rollback`、`rollback-to-v2`、`post-checks` 七步；支持 `--report-dir`、`--json`，失败保留日志并返回非零 |
| `Makefile` | 新增 `rollback-drill` 目标（`ROLLBACK_DRILL_REPORT_DIR`/`ROLLBACK_DRILL_FLAGS`）并加入 `.PHONY` |
| `deploy/tests/p63_rollback_drill_contract_test.go` | 新增契约测试锁定脚本/文档/Makefile/清单/CHANGELOG 接线，并实际运行演练校验 JSON/Markdown 报告与未知参数退出码 2 |
| `RELEASE-CHECKLIST.md` | 功能门禁新增 `make rollback-drill`；验收索引补 p63-par-ops |
| `README.md`、`docs/RELEASE.md`、`deploy/README.md` | 增加 `make rollback-drill` 命令、报告目录与演练边界说明 |
| `docs/benchmarks.md` | 记录 2026-12-19 基于 `5c91cfb` 的 p63 基准复跑 |
| `CHANGELOG.md` | 记录 p63-par-ops 升级回滚演练与基准刷新 |
| `cmd/warden-server/check.go`、`cmd/warden-server/check_threshold_drill_test.go` | 将 `check` 默认时钟提为包变量 `checkNow = time.Now` 并在阈值演练中固定为 `2026-12-19T12:00:00Z`，消除跨整点边界桶漂移；生产默认行为不变 |

## 3. 演练覆盖

`make rollback-drill` 默认输出到 `dist/rollback-drill-<UTC>/`：

1. `build-binaries`：用 `CGO_ENABLED=0` 构建 `v1` / `v2` 两个 `warden-server`，并准备
   `verify` 失败的模拟坏二进制。
2. `install-v1`：在临时 `CERTWARDEN_ROOT` 中安装 v1，断言版本、master key、SQLite 数据
   目录与 `warden-server.current` 指针，记录 master key 哈希。
3. `upgrade-v2`：升级 v2，断言版本切换、`current=v2`/`previous=v1`、生成非空的
   `pre-upgrade-*.tar.gz` 且 tar 可读，`install.sh doctor` 通过。
4. `rollback-v1`：执行 `rollback`，断言版本回退 v1、指针互换为 `current=v1`/`previous=v2`。
5. `failed-upgrade-auto-rollback`：用坏二进制执行 `upgrade`，断言命令非零退出且版本/指针
   仍为 v1（自动回滚）。
6. `rollback-to-v2`：执行 `rollback --to v2`，断言切到 v2、`current=v2` 且 `doctor` 通过。
7. `post-checks`：`doctor` 包含 rollback version PASS、master key 哈希与安装时一致、
   数据目录存在且 `warden-server verify` 通过。

任一断言失败即停止后续步骤并在报告中把剩余步骤标为 skip，脚本返回非零。演练不替代
完整 build/vet/test 门禁或 `deploy/pre-release-check.sh`。

## 4. 验证结果

在 `p63-par-ops` 上使用 Go 1.26.12 执行：

```text
gofmt -l .                      无输出
go build ./...                  PASS
go vet ./...                    PASS
go test ./... -count=1          PASS
make rollback-drill             PASS
make alert-threshold-drill      PASS
make release-preflight          PASS
make docs-consistency           PASS
```

定向复现：

```bash
# 使用 Go 1.26.12 工具链
make rollback-drill
ROLLBACK_DRILL_REPORT_DIR=/tmp/certwarden-rollback make rollback-drill
bash deploy/tests/rollback-drill.sh --json
go test ./deploy/tests -run '^TestP63RollbackDrill' -count=1 -v
```

## 5. 基准刷新

2026-12-19（UTC 11:58 起）在 `origin/main` @ `5c91cfb` 上使用 Go 1.26.12 复跑
`make bench-issue BENCH_ISSUE_COUNT=5`、`make bench-agent-lifecycle`、`make bench-reconcile`
与 `make bench-alerts`，并对 reconcile/issue 复跑一轮以隔离共享盘停顿，结果见
`docs/benchmarks.md` 的 P63 段落：复跑续期中位 804.3 ms / 124.3 renewals/s，告警对账
steady 0.97/5.00/9.49 ms，agent 10k 遥测 4.45 ms/8.11 ms；首轮续期出现一次 13.4 s
共享盘停顿、对账与告警各有秒级离群，已单独记录。本轮无生产代码变化，容量建议不变。

## 6. 非目标

- 不修改 `deploy/install.sh`、`internal/*`、告警规则、版本号、发布流程或任何生产行为。
- 不覆盖真实 systemd/Caddy 启停与真实生产数据恢复；这些仍按 `docs/RELEASE.md` 人工检查单
  在 staging/生产环境执行。
- 不把基准纳入 CI；绝对耗时仍依赖宿主磁盘。

## 7. 变更文件

- `deploy/tests/rollback-drill.sh`、`deploy/tests/p63_rollback_drill_contract_test.go`
- `Makefile`、`RELEASE-CHECKLIST.md`、`CHANGELOG.md`
- `cmd/warden-server/check.go`、`cmd/warden-server/check_threshold_drill_test.go`
- `README.md`、`docs/RELEASE.md`、`docs/benchmarks.md`、`deploy/README.md`
- `docs/acceptance/p63-par-ops.md`
