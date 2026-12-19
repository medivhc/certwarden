# P64 验收：告警升级 CLI 演练与基准刷新

- **验收对象**：在 `origin/main` @ `87d9592`（p63-par-ops 已合入）上补齐可运行的 on-call
  告警升级 CLI 演练，把演练接入发布检查清单与告警/运维文档，并刷新本地控制面基准。
- **分支**：`p64-par-ops`（从 `origin/main` @ `87d9592` 新建）。
- **验收日期**：2026-12-19。
- **结论**：**通过**。新增 `deploy/tests/alert-escalation-drill.sh` 与
  `make alert-escalation-drill`，在隔离 SQLite 数据目录中使用真实 `warden-server alerts`
  验证 `list` 转义 key、`alerts ack`、`silence`/`silences`/`unsilence`、按 escaped key 精确
  `resolve` 及护栏拒绝，输出 JSON/Markdown 报告；新增
  `TestP64AlertEscalationDrillContract` / `TestP64AlertEscalationDrillRuns`；同步
  README、RELEASE、RUNBOOK、告警升级 runbook、MONITORING、阈值对账表与发布清单，并修正
  `docs/MONITORING.md` 中过期的 Go PATH 示例；补齐 `docs/acceptance/p63-next.md` 的发布清单
  索引；在 `docs/benchmarks.md` 记录 2026-12-19 基于 `87d9592` 的基准复跑。不修改生产代码、
  告警规则、安装器或发布流程。

## 1. 发现

1. 现有 `make alert-selftest` 覆盖规则契约与 webhook payload，`make alert-lifecycle-e2e`
   覆盖内部生命周期与 HTTP 投递，`make alert-threshold-drill` 覆盖阈值分桶；但
   [`runbook-alert-escalation.md`](../runbook-alert-escalation.md) 面向值班人员的真实
   CLI 操作链——`alerts list` 转义 key 输出、按证书 `alerts ack`、静默/解除静默、按
   escaped key 精确 `resolve`、空过滤器/缺失记录/非法状态的失败闭合——没有独立可运行、
   可留档的演练。
2. 值班最易出错的 `--key 'type\x00certificate_id\x00rule'` 约定缺少真实二进制级回归；
   纯单元测试不经过 CLI 文本输出、argv 解析和 SQLite 持久化重启路径。
3. `RELEASE-CHECKLIST.md` 功能门禁尚未包含 on-call CLI 演练；`docs/MONITORING.md` §6
   仍硬编码 `/home/appen/go1.25.5/go/bin`，与本环境 Go 1.26 工具链不一致。
4. 运行 `make docs-consistency` 时发现 `docs/acceptance/p63-next.md` 只被 CHANGELOG 引用、
   未进入发布清单，导致 `make release-preflight` 的 acceptance-index 失败；本轮一并补齐。
5. 需要一次无需 root、systemd、网络或生产数据的演练，可在 CI/PR/发布前反复执行并留下
   JSON/Markdown 证据。

## 2. 变更

| 文件 | 变更 |
|---|---|
| `deploy/tests/alert-escalation-drill.sh` | 新增可执行演练：`build-binary`、`seed-alerts`、`list-firing`、`ack-alert`、`silence-window`、`resolve-by-key`、`guardrails`、`final-state` 八步；支持 `--report-dir`/`--json`，未知参数退出 2，失败保留日志并返回非零 |
| `Makefile` | 新增 `alert-escalation-drill` 目标（`ALERT_ESCALATION_REPORT_DIR`/`ALERT_ESCALATION_FLAGS`）并加入 `.PHONY` |
| `deploy/tests/p64_alert_escalation_drill_contract_test.go` | 新增契约测试锁定脚本/Makefile/文档/清单/CHANGELOG/验收索引接线，并实际运行演练校验 JSON/Markdown 报告、步骤日志与未知参数退出码 |
| `RELEASE-CHECKLIST.md` | 功能门禁新增 `make alert-escalation-drill` 与覆盖说明；验收索引补 `docs/acceptance/p63-next.md`、`docs/acceptance/p64-par-ops.md` |
| `README.md`、`docs/RELEASE.md`、`deploy/README.md` | 增加 `make alert-escalation-drill` 命令、报告目录与演练边界说明 |
| `docs/RUNBOOK.md`、`docs/runbook-alert-escalation.md` | 在告警决策树/转义 key 脚本约定处链接可运行演练与报告产物 |
| `docs/MONITORING.md`、`docs/alert-thresholds.md` | §6 自测清单补充升级演练；修正过期 Go PATH 示例为 `/usr/local/go/bin` |
| `docs/benchmarks.md` | 记录 2026-12-19 基于 `87d9592` 的 p64 基准复跑与负载/fsync 探针 |
| `CHANGELOG.md` | 记录 p64-par-ops 告警升级 CLI 演练、文档接线与基准刷新 |

## 3. 演练覆盖

`make alert-escalation-drill` 默认输出到 `dist/alert-escalation-drill-<UTC>/`：

1. `build-binary`：用 `CGO_ENABLED=0` 构建临时 `warden-server`，并检查 `version`。
2. `seed-alerts`：对隔离数据目录执行 `migrate`，写入 3 条 firing 告警
   （`cert_ops64` 的 14d/7d 两档与 `cert_renew` 的 `renewal.failed`）。
3. `list-firing`：`alerts list --status firing --json` 断言 3 条记录的字段集合；文本输出
   打印 `\x00` 转义 key 供复制，并断言输出中不含原始 NUL 字节。
4. `ack-alert`：按证书 `alerts ack --certificate cert_ops64 --by oncall --note ...` 确认
   两条记录，断言 ack 元数据落库且仅剩 `cert_renew` firing。
5. `silence-window`：`alerts silence --certificate cert_ops64 --for 2h`，断言返回 `sil_` id
   与匹配器/创建人/时间，再经 `silences`、`unsilence` 验证创建、列出与删除。
6. `resolve-by-key`：用 `--key 'certificate.expiring\x00cert_ops64\x00expiring-7d'`
   仅关闭 7d 档，断言 `resolve_reason`/`resolved_at` 落库且 14d acknowledged 档保留。
7. `guardrails`：空过滤器 `ack`/`silence`、缺失证书 `resolve`、缺失静默 id `unsilence`、
   非法 `--status` 全部非零拒绝并给出 stderr，且不产生残留静默。
8. `final-state`：重启 CLI 进程后按状态查询，断言持久化为 1 firing、1 acknowledged、
   1 resolved 共 3 条。

任一断言失败即停止后续步骤并在报告中把剩余步骤标为 skip，脚本返回非零。演练不替代
`make alert-lifecycle-e2e`、完整 build/vet/test 门禁或 `deploy/pre-release-check.sh`。

## 4. 验证结果

在 `p64-par-ops` 上使用 Go 1.26.12 执行：

```text
gofmt -l .                            无输出
go build ./...                        PASS
go vet ./...                          PASS
go test ./... -count=1                PASS
make alert-escalation-drill           PASS
make alert-threshold-drill            PASS
make release-preflight                PASS
make docs-consistency                 PASS
```

定向复现：

```bash
# 使用 Go 1.26.12 工具链
make alert-escalation-drill
ALERT_ESCALATION_REPORT_DIR=/tmp/certwarden-alert-escalation make alert-escalation-drill
bash deploy/tests/alert-escalation-drill.sh --json
go test ./deploy/tests -run '^TestP64AlertEscalationDrill' -count=1 -v
```

## 5. 基准刷新

2026-12-19（UTC 13:16 起）在 `origin/main` @ `87d9592` 上使用 Go 1.26.12 复跑
`make bench-issue BENCH_ISSUE_COUNT=5`、`make bench-agent-lifecycle`、
`make bench-reconcile` 与 `make bench-alerts`，并对全组复跑一轮以隔离共享盘停顿。
同期共享机 load average 约 11.7–17.5，4 KiB `fsync` 探针中位 **151.52 ms**、P95
**1,859.38 ms**、最大 **2,804.06 ms**，明显高于 p63 的 7.10 ms 中位；首轮增量结果与
复跑对比见 `docs/benchmarks.md` 的 P64 段落。本轮无生产代码变化，容量建议不变；共享盘
严重抖动下只能判读算法/分配稳定性，不能按绝对墙钟承诺吞吐。

## 6. 非目标

- 不修改 `internal/*`、`cmd/*`、告警规则、版本号、发布流程或任何生产行为。
- 不连生产数据库、不投递真实 webhook、不验证真实 ACME/DNS 或 systemd。
- 不把基准纳入 CI；绝对耗时仍依赖宿主磁盘与并发负载。

## 7. 变更文件

- `deploy/tests/alert-escalation-drill.sh`、`deploy/tests/p64_alert_escalation_drill_contract_test.go`
- `Makefile`、`RELEASE-CHECKLIST.md`、`CHANGELOG.md`
- `README.md`、`docs/RELEASE.md`、`deploy/README.md`、`docs/RUNBOOK.md`
- `docs/runbook-alert-escalation.md`、`docs/MONITORING.md`、`docs/alert-thresholds.md`
- `docs/benchmarks.md`、`docs/acceptance/p64-par-ops.md`
