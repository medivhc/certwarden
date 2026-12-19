# P59 验收：审计归档发布索引与文档对账

- **验收对象**：p58-audit-retention 合并后丢失的 CHANGELOG 条目，以及 GA 发布说明、发布清单、部署/运维文档对 p58 审计归档导出与保留清理的索引缺口。
- **分支**：`p59-par-release-audit`（从 `origin/main` @ `3944855` 新建）。
- **基线**：`origin/main` @ `3944855`（已合并 p58-audit-retention `e450f5e` 与 p58-par-release-status）。
- **验收日期**：2026-12-19。
- **结论**：**通过**。恢复被 p58-par-release-status 合并覆盖的 p58-audit-retention CHANGELOG 条目，使发布门禁重新全绿；把 p58 审计归档/清理补入 GA 发布说明、发布清单与部署文档，并修正清单中残留的 dashboard 发布已知限制口径；新增契约测试要求全部验收报告均被 CHANGELOG 索引。不改生产行为。

## 1. 发现

1. **发布门禁在 `origin/main` 上为红。** `e450f5e`（p58-audit-retention）在 `CHANGELOG.md` 的 `Added` 顶部新增了归档导出/保留清理条目；随后 `3944855`（p58-par-release-status）基于更早的 CHANGELOG 快照 squash 合并，覆盖掉了该条目。`docs/acceptance/p58-audit-retention.md` 仍在、CLI/存储实现仍在，但 `deploy/tests.TestP58AuditRetentionContract` 在基线上直接失败：
   - `CHANGELOG.md does not mention p58-audit-retention`
   - `CHANGELOG.md does not link docs/acceptance/p58-audit-retention.md`
2. **GA 发布说明缺少 p58 审计能力。** `docs/RELEASE-NOTES-GA.md` 的覆盖范围、验收链接、发布亮点、p58 变更摘要行、已知限制和验证叙述都只提到 p58 发布状态对账，未提 `audit export` / `audit prune`，也未链接 `p58-audit-retention.md`。
3. **发布清单缺少 p58 审计项且仍有旧口径。** `RELEASE-CHECKLIST.md` §6 无 `p58-audit-retention.md` 条目；文件头与 §0 仍把 “dashboard 发布” 列为已知限制，和 dashboard 发布已接通的现状不一致。
4. **运维文档缺少归档/清理操作入口。** `docs/DEPLOY.md` §6.4 只列了审计事件与日志脱敏，没有 `audit export` / `audit prune` 的权限、原子替换、明文保护和 dry-run 说明；`README.md` 运维示例也没有这两个命令。

## 2. 变更

| 文件 | 变更 |
|---|---|
| `CHANGELOG.md` | 恢复 p58-audit-retention 的 `Added` 条目（JSONL 导出、0600 原子替换、SHA-256 回执、dry-run、`--apply` 与边界校验）；新增 p59 文档对账 `Changed` 条目 |
| `docs/RELEASE-NOTES-GA.md` | 覆盖范围、验收链接、发布亮点、升级验收命令、p58 变更摘要、已知限制（明文归档/不自动清理）与验证段落补齐 p58 审计归档 |
| `RELEASE-CHECKLIST.md` | §6 新增 p58 审计验收项；文件头与 §0 改为 dashboard/ACME/遥测已接线，已知限制聚焦公网 ACME/DNS、平台真机与审计归档明文保护；§7 新增审计导出归档保护检查 |
| `docs/DEPLOY.md` | §6.4 新增 `audit export` / `audit prune` 操作说明、退出码边界与明文归档保护要求 |
| `README.md` | 运维命令示例补充审计归档导出与 prune 干跑 |
| `deploy/tests/p59_release_audit_index_contract_test.go` | 新增 2 个契约测试：全量验收报告 CHANGELOG 索引，以及 p58 审计在发布说明/清单/部署/README 中的可发现性与旧口径禁止 |
| `docs/acceptance/p59-par-release-audit.md` | 本验收记录 |

## 3. 新增契约测试

- `tests.TestP59EveryAcceptanceReportIndexedInChangelog`
  - 枚举 `docs/acceptance/*.md`（至少 32 份），要求每个文件名都出现在 `CHANGELOG.md`，防止再次因合并覆盖丢失验收索引。
  - 显式锁定恢复的 p58-audit-retention 事实（`audit export --out FILE`、`audit prune --older-than`、`dry-run`、`--apply`、`SHA-256`）与 p59 条目链接。
- `tests.TestP59ReleaseDocsCoverAuditRetention`
  - 校验 GA 发布说明链接 `p58-audit-retention.md`，并覆盖归档导出、清理 dry-run/`--apply`、p58 摘要行、明文归档已知限制与 p48–p58 验证段落。
  - 校验发布清单含 p58 审计项与归档保护检查，且不再出现“dashboard 发布”作为已知限制的旧表述。
  - 校验 `docs/DEPLOY.md` §6.4 与 `README.md` 的归档/清理命令和安全边界。

## 4. 验证结果

```text
gofmt -l .                          无输出
go build ./...                      PASS
go vet ./...                        PASS
go test ./... -count=1              PASS
make docs-consistency               PASS
deploy/pre-release-check.sh         PASS
```

关键定向验证：

- `go test ./deploy/tests -run 'TestP58AuditRetentionContract|TestP59' -count=1 -v`：全部通过（基线 `TestP58AuditRetentionContract` 为失败，本分支恢复后通过）。
- `go test ./deploy/tests ./internal/api ./deploy/prometheus -count=1`：通过。
- 既有 `TestP58ReleaseNotesAndChangelogCoverRecentIterations`、`TestP58ReleaseDocsReflectWiredSubsystems`、`TestP46PostMergeRegression` 保持通过。

## 5. 非目标

- 不改动 `cmd/warden-server/audit.go`、`internal/store/audit.go`、help、OpenAPI 或 `docs/CLI.md` 的 p58 审计实现与契约。
- 不改变发布流程、版本号、告警规则、遥测或数据库 schema。
- 不自动安排 `audit prune` 定时任务，也不把明文审计归档加入发布包或仓库。

## 6. 复现命令

```bash
# 基线失败点（修复前）
go test ./deploy/tests -run TestP58AuditRetentionContract -count=1

# 本分支验证
gofmt -l .
go build ./...
go vet ./...
go test ./... -count=1
make docs-consistency
go test ./deploy/tests -run 'TestP58AuditRetentionContract|TestP59' -count=1 -v
```

## 7. 变更文件

- `CHANGELOG.md`、`README.md`、`RELEASE-CHECKLIST.md`
- `docs/RELEASE-NOTES-GA.md`、`docs/DEPLOY.md`
- `deploy/tests/p59_release_audit_index_contract_test.go`
- `docs/acceptance/p59-par-release-audit.md`
