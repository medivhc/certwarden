# P58 验收：管理审计归档导出与保留清理

- **验收对象**：`warden-server audit export` / `warden-server audit prune` 与
  `store.ExportAudit` / `CountAuditBefore` / `PruneAudit`。
- **对应工作包**：W-12（分发 API 与管理面审计；契约衔接 W-42）。
- **关闭风险**：`docs/ACCEPTANCE-AUDIT.md` §7 R3（无保留/归档策略）。
- **分支**：`p58-audit-retention`（从 `origin/main` @ `42bcaf3` 新建）。
- **基线**：`origin/main` @ `42bcaf3`（已合并 `p57-rfc2136-dns` 与 `p57-par-audit-emit`）。
- **验收日期**：2026-12-19。
- **结论**：**通过**。补齐审计日志的 JSON Lines 归档导出与按时间保留清理，默认干跑并
  显式 `--apply` 才删除；不改变 `audit_log` schema、写入 best-effort 语义、OpenAPI 或
  admin API。全量 build / vet / test 与 `make docs-consistency` 通过。

## 1. 目标与实现

`docs/ACCEPTANCE-AUDIT.md` R3 指出 `audit_log` 会持续增长且没有清理或导出命令。本轮实现：

| 能力 | 实现 |
|---|---|
| 存储导出 | `SQLiteStore.ExportAudit(ctx, filter, fn)` 复用与 `ListAudit` 相同的 Since/Until/Actor/Action/Target 过滤，忽略 `Limit`，按 `at ASC, id ASC` 流式回调；回调返回错误立即停止并原样返回 |
| 存储计数/清理 | `CountAuditBefore(ctx, cutoff)` 与 `PruneAudit(ctx, cutoff)` 使用排他边界 `at < ?`，等于 cutoff 的记录保留；零值 cutoff 返回 `store.ErrInvalid` |
| CLI 导出 | `audit export --out FILE` 默认导出全部（等价 `--since all`），支持与查询相同的过滤；JSON Lines 每行一个审计条目，自动创建父目录（0700），同目录临时文件→`Sync`→`chmod 0600`→原子 rename，失败清理临时文件且不覆盖旧归档 |
| 导出回执 | `--json` 输出 `database/out/format=jsonl/count/bytes/sha256` 及可选 `since/until`；文本模式打印条目数、字节数与 SHA-256 |
| CLI 清理 | `audit prune --older-than DURATION|TIME [--apply]`，默认干跑不执行 `DELETE`；`--apply` 才调用 `PruneAudit` |
| 清理校验 | `--older-than` 必填，接受正时长（支持 `d` 后缀）或过去 RFC3339 时间戳；拒绝 `0s`/`0d`、负数、`all`、未来时间戳与无法解析值，均返回用法错误（退出码 2）且不改库 |
| 清理回执 | `--json` 输出 `database/dry_run/before/older_than/matched/deleted`；干跑 `deleted=0`；文本模式明确 `dry-run`、`would remove N` 与 `--apply` 提示 |
| 帮助与文档 | `help audit` 列出 export/prune 用法、`--apply`、`--older-than` 与 JSON Lines；`docs/CLI.md` 新增 §10.2/§10.3；`docs/ACCEPTANCE-AUDIT.md` R3 标记 p58 已修复 |

不改变：`audit_log` 表结构与 `RecordAudit`、admin 写路径 best-effort 语义、
`GET /v1/admin/audit`、OpenAPI schema/路径、既有 `audit` 查询默认行为。

## 2. 非目标（保持不变）

- R1 非事务性、R2 无防篡改哈希链/WORM、R4 actor 自报仍未解决，需独立设计。
- 归档文件本身不加密、不签名；异地加密与轮转仍由运维按 `docs/DEPLOY.md` 的备份流程负责。
- 不内置自动定时清理；由 cron/systemd timer 或人工执行 `audit prune --apply`。
- 不新增 admin HTTP 导出/清理端点；审计归档/清理仅通过本机 CLI 对 SQLite 操作。

## 3. TDD 过程

先写失败测试，再实现 store 与 CLI：

1. `internal/store/audit_test.go`
   - `TestAuditExportStreamsMatchingEntriesChronologically`：过滤窗口/actor、忽略 `Limit`、
     正序输出，回调错误立即停止并透传。
   - `TestAuditPruneRemovesOnlyEntriesOlderThanCutoff`：`CountAuditBefore`/`PruneAudit`
     只删除严格早于 cutoff 的记录，等于与晚于 cutoff 的记录保留，二次清理为 0。
   - `TestAuditPruneRejectsZeroCutoff`：零值 cutoff 返回 `ErrInvalid`。
2. `cmd/warden-server/audit_test.go`
   - `TestAuditExportWritesJSONLReportAndChecksum`：嵌套目录创建、0600、JSONL 行数/正序、
     `count/bytes/sha256/out/format` 回执、过滤导出。
   - `TestAuditExportValidation`：缺失 `--out`、非法 `--since`、不支持的 `--limit` 均返回
     带 hint 的用法错误。
   - `TestAuditPruneDryRunAndApply`：干跑 `dry_run=true`/`matched=2`/`deleted=0` 且不改库；
     `--apply` 后 `deleted=2` 仅剩新记录；再次执行匹配/删除为 0。
   - `TestAuditPruneTextDryRunAndValidation`：文本干跑提示；缺失/零/负数/`all`/非法/未来
     时间戳全部返回用法错误且不改库；未知子命令 `retain` 返回用法错误。
   - `TestAuditHelpDocumentsRetentionCommands`：`help audit` 输出包含导出/清理用法与
     JSON Lines 说明。
3. `deploy/tests/p58_audit_retention_contract_test.go`
   - `TestP58AuditRetentionContract`：锁定 CLI/help/实现标记与验收文档引用均可解析。

## 4. 验证结果

```text
gofmt -l .                无输出
go build ./...            PASS
go vet ./...              PASS
go test ./... -count=1    PASS
make docs-consistency     PASS
```

新增/更新的关键测试：

- `store.TestAuditExportStreamsMatchingEntriesChronologically`
- `store.TestAuditPruneRemovesOnlyEntriesOlderThanCutoff`
- `store.TestAuditPruneRejectsZeroCutoff`
- `main.TestAuditExportWritesJSONLReportAndChecksum`
- `main.TestAuditExportValidation`
- `main.TestAuditPruneDryRunAndApply`
- `main.TestAuditPruneTextDryRunAndValidation`
- `main.TestAuditHelpDocumentsRetentionCommands`
- `tests.TestP58AuditRetentionContract`

## 5. 复现命令

```bash
go build -o /tmp/p58-accept/warden-server ./cmd/warden-server
/tmp/p58-accept/warden-server migrate --data-dir /tmp/p58-accept/data
/tmp/p58-accept/warden-server audit export --data-dir /tmp/p58-accept/data \
  --out /tmp/p58-accept/audit.jsonl --json
/tmp/p58-accept/warden-server audit prune --data-dir /tmp/p58-accept/data \
  --older-than 30d --json
/tmp/p58-accept/warden-server audit prune --data-dir /tmp/p58-accept/data \
  --older-than 30d --apply --json
go test ./internal/store -run 'Audit' -count=1
go test ./cmd/warden-server -run 'Audit' -count=1
go test ./deploy/tests -run 'P58AuditRetentionContract|Audit' -count=1
```

## 6. 变更文件

- `internal/store/audit.go`、`internal/store/audit_test.go`、`internal/store/store.go`
- `cmd/warden-server/audit.go`、`cmd/warden-server/audit_test.go`、`cmd/warden-server/help.go`
- `deploy/tests/p58_audit_retention_contract_test.go`
- `docs/CLI.md`、`docs/ACCEPTANCE-AUDIT.md`、
  `docs/acceptance/p58-audit-retention.md`、`CHANGELOG.md`

## 7. 运维价值

- 停机排障或恢复主机上可离线导出完整审计归档并核对 SHA-256，满足留存与交接证据需求。
- 清理默认干跑且拒绝危险窗口，避免误删近期审计；需要真正删除时必须显式 `--apply`，
  并建议先 `audit export` 再清理。
