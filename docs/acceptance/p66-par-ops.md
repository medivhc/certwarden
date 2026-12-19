# P66 验收：审计归档/保留 CLI 演练与基准刷新

- **验收对象**：在 `origin/main` @ `daadceb`（p65-par-ops 已合入）上补齐可运行的审计归档/保留
  CLI 演练，接入运维/发布文档与发布检查清单，并刷新本地控制面基准。
- **分支**：`p66-par-ops`（从 `origin/main` @ `daadceb` 新建）。
- **验收日期**：2026-12-19。
- **结论**：**通过**。新增 `deploy/tests/audit-drill.sh` 与 `make audit-drill`，在隔离 SQLite
  数据目录中使用真实 `warden-server audit` 验证默认/相对/全量过滤、动作/actor/target 过滤、
  包含/排除时间边界、`--limit`、长详情截断、JSONL 归档导出的权限/顺序/校验和/原子替换、
  `prune` 干跑与 `--apply` 的排他截止边界及幂等、以及全部非法参数护栏，输出 JSON/Markdown
  报告；新增 `TestP66AuditDrillContract` / `TestP66AuditDrillRuns`；同步 `docs/CLI.md`、
  `docs/DEPLOY.md`、`docs/RUNBOOK.md`、`docs/RELEASE.md`、`README.md`、`deploy/README.md`
  与 `RELEASE-CHECKLIST.md`，恢复 `docs/acceptance/p65-next.md` 的 CHANGELOG/清单索引，并刷新
  2026-12-19 基于 `daadceb` 的基准数据到 `docs/benchmarks.md`。不修改生产代码、审计写入路径、
  告警规则、安装器或发布流程。

## 1. 发现

1. `docs/CLI.md` §10 与 `docs/DEPLOY.md` §6.4 已定义 `audit export --out` 的 JSONL 归档
   （`0600`、原子替换、`bytes`/`sha256` 回执）与 `audit prune --older-than` 的默认干跑、
   `--apply` 排他截止边界，但缺少可反复运行、留 JSON/Markdown 证据的真实 CLI 演练。
2. p58 的单元测试覆盖了存储层与命令分支；跨 CLI 的默认窗口、过滤组合、文本截断、导出
   归档权限与重新导出原子替换、干跑/执行/幂等、缺失数据库与非法截止时间失败闭合仍缺少
   二进制级回归。
3. `RELEASE-CHECKLIST.md` 功能门禁尚无 `make audit-drill`，文档分散在 CLI/DEPLOY/RUNBOOK；
   值班和发布前无法用一条命令复核归档/保留策略。
4. `daadceb` 合并 `p65-par-ops` 时覆盖了 `p65-next` 的 CHANGELOG 条目与发布清单索引，
   `go test ./...` / `make release-preflight` 的 acceptance-index 因此失败；本轮一并恢复
   `docs/acceptance/p65-next.md` 的索引。

## 2. 交付

| 文件 | 变更 |
| --- | --- |
| `deploy/tests/audit-drill.sh` | 新增可执行审计归档/保留演练；9 步：`build-binary`、`seed-audit`、`query-filters`、`query-bounds`、`export-archive`、`prune-dryrun`、`prune-apply`、`guardrails`、`final-state`；支持 `--report-dir DIR`、`--json`，未知参数退出 2 |
| `deploy/tests/p66_audit_drill_contract_test.go` | 锁定脚本/Makefile/文档/检查单/CHANGELOG/验收契约，并实际执行演练断言 JSON/Markdown 报告与退出码 |
| `Makefile` | 新增 `audit-drill` 目标与 `.PHONY`，支持 `AUDIT_DRILL_REPORT_DIR` / `AUDIT_DRILL_FLAGS` |
| `docs/CLI.md` | §10.3 记录 `make audit-drill` 隔离演练与报告路径 |
| `docs/DEPLOY.md` | §6.4 日志与审计补充隔离演练入口 |
| `docs/RUNBOOK.md` | §2 日常巡检与 §3 之间接入审计归档/保留演练 |
| `README.md`、`deploy/README.md`、`docs/RELEASE.md` | 构建/发布命令与说明接入 `make audit-drill` |
| `RELEASE-CHECKLIST.md` | 功能门禁加入 `make audit-drill` 及可勾选项；验收索引补 `docs/acceptance/p65-next.md` 与 `docs/acceptance/p66-par-ops.md` |
| `CHANGELOG.md` | `[Unreleased]` 记录 p66-par-ops 演练、文档接线与基准刷新；恢复 `p65-next` 条目 |
| `docs/benchmarks.md` | 新增 P66 基准复跑章节与 fsync/负载环境说明 |

## 3. 演练覆盖

1. `build-binary`：Go 1.26 构建隔离的 `warden-server` 并验证 `version`。
2. `seed-audit`：`migrate` 后向隔离 SQLite 预置 6 条跨 90 天保留边界的 `audit_log`
   （早于截止时间、恰等于截止时间、5 天前、2 天前、2 小时前、5 分钟前），覆盖
   `agent.create`/`certificate.revoke`/`order.create`/`agent.revoke`/`provider.upsert`、
   两个 actor、空 `request_id` 与 300+ 字符 `detail_json`。
3. `query-filters`：真实 `warden-server audit --json` 断言默认 24h（2 条）、`--since 7d`
   （4 条）、`--since all`（6 条）、`--action`/`--actor`/`--target`、组合过滤、`--limit 2`、
   空结果 `entries: []`，以及长 `detail_json` 与空 `request_id` 字段语义。
4. `query-bounds`：`--since` 包含边界（5 条）、`--until` 排除边界（1 条）与 `cutoff+1s`
   （2 条）；文本模式断言条目数、数据库路径、长详情截断到 240 字符加 `...` 且不泄漏完整
   详情，空匹配打印明确提示。
5. `export-archive`：真实 `audit export --out` 断言全部导出 6 条按时间正序、目录 `0700`/
   文件 `0600`、`bytes`/`sha256` 回执与字段一致；按 actor+since 过滤导出 3 条；再次按
   action 导出原子替换为 2 条且无临时文件残留。
6. `prune-dryrun`：`audit prune --older-than <cutoff> --json` 断言 `dry_run=true`、
   `before`/`older_than`/`matched=1`/`deleted=0`，且不修改 6 条记录。
7. `prune-apply`：加 `--apply` 后仅删除早于截止时间的 1 条，恰等于截止时间的记录保留；
   再次 `--apply` 为 `matched=0`/`deleted=0` 幂等；删除后导出 5 条且权限保持 `0600`。
8. `guardrails`：非法 `--since`、`--limit 0/1001`、空时间范围、缺失数据库、未知子命令、
   查询/清理多余参数、导出缺 `--out`/带 `--limit`/坏范围/缺失库、清理缺 `--older-than`/
   `0s`/负值/`all`/未来时间共 17 项全部非零拒绝并输出预期提示。
9. `final-state`：审计表保留 5 条（边界记录仍在），归档目录保持 `all.jsonl`/`alice.jsonl`/
   `post-prune.jsonl`，失败的护栏导出未覆盖既有 `alice.jsonl`，所有归档文件非空且 `0600`。

## 4. 验证

```bash
export PATH=/usr/local/go/bin:$PATH
go version                                      # go1.26.12 linux/amd64
gofmt -l .
go build ./...
go vet ./...
go test ./... -count=1
make audit-drill
make dashboard-drill
make alert-escalation-drill
make alert-threshold-drill
make release-preflight
make docs-consistency
```

- `TestP66AuditDrillContract` / `TestP66AuditDrillRuns` 通过。
- `make audit-drill`：9 steps, 0 failed。
- `make audit-drill` 报告示例：`dist/audit-drill-<UTC>/audit-drill.{json,md}`。
- 基准复跑数据与宿主机负载/fsync 说明见 [`docs/benchmarks.md`](../benchmarks.md) 的
  “P66 审计归档/保留 CLI 演练与基准复跑（2026-12-19）”章节。

## 5. 风险与后续

- 演练在 `mktemp -d` 隔离目录中运行并在退出时清理，不读取生产库；预置时间相对当前 UTC
  生成，避免跨日或固定日期抖动。
- 归档为未加密、未签名明文，本演练只验证权限/原子替换/校验和，不替代生产备份保护与
  交接流程。
- 演练不启动 `serve` 或 admin socket；审计写入与 `GET /v1/admin/audit` 的契约继续由
  `internal/api`、`internal/store` 与 `cmd/warden-server` 测试锁定。
