# certwarden 管理员审计产品验收（P34）

- **验收对象**：`warden-server audit`、`GET /v1/admin/audit`，以及两者共享的 SQLite
  `audit_log` 写路径。
- **基线**：`origin/main` @ `03cbf43`（已包含 `p31-contract-recovery` 与
  `p32-release-iter`）。
- **验收日期**：2026-12-13。
- **结论**：**通过**。发现并修复 1 个契约缺陷（空结果 `entries` 为 `null`），
  未发现阻塞上线的问题；残留风险见 §7。

## 1. 范围

本次验收覆盖：

- `serve` 的 admin 写操作是否向 `audit_log` 追加记录，以及 actor / action / target /
  detail / request id 字段。
- `warden-server audit` 的离线读取、时间窗口、动作/actor/target 过滤、`--limit`、
  `--json` 与错误路径。
- Admin socket 的 `GET /v1/admin/audit` 查询、参数校验与空结果形状。
- `docs/CLI.md`、`docs/openapi.yaml` 与实现是否一致。
- 附带抽查 `alert-test` 场景表与 `RUNBOOK.md` / `MONITORING.md` 的一致性。

不覆盖：真实 ACME 吊销、跨主机日志汇聚，以及 master key 轮换。审计保留/归档策略在
p58 补齐，见 §7 R3 与 [`acceptance/p58-audit-retention.md`](acceptance/p58-audit-retention.md)。

## 2. 验收环境

- Linux，Go 1.25.5，临时目录 `/tmp/p34-accept`。
- 构建并迁移：

```bash
go build -o /tmp/p34-accept/warden-server ./cmd/warden-server
/tmp/p34-accept/warden-server migrate --data-dir /tmp/p34-accept/data
```

- 用 4 条固定审计记录填充临时数据库（直接写 SQLite，仅用于读取侧验收；时间相对当前
  时间分别为 3h/2h/1h/0h 前），随后**不启动** `serve`，直接用 CLI 查询。
- 写路径与 admin API 由仓库内 Go 测试覆盖。

## 3. CLI 用例矩阵

| 用例 | 命令要点 | 期望 | 实测 |
|---|---|---|---|
| 全量读取 | `audit --since all --json` | 4 条，按时间倒序 | PASS，首条 `order.cancel`、末条 `agent.create` |
| JSON 字段 | 同上 | 每项含 `id/at/actor/action/target/detail_json/request_id` | PASS |
| 相对窗口 | `--since 2h` | 2 条（1h、0h 前） | PASS |
| 边界语义 | `--since all --until <1h 前精确时间>` | 排他边界，返回 2 条 | PASS，边界记录被排除 |
| 动作过滤 | `--action agent.create` | 1 条 | PASS |
| actor 过滤 | `--actor alice` | 2 条 | PASS |
| target 过滤 | `--target agt_1` | 2 条 | PASS |
| 条数上限 | `--limit 1` | 1 条，最新一条 | PASS |
| 空结果 | 空库或窗口无匹配 `--json` | `"entries": []` | 修复前 `null`，见 F1；修复后 PASS |
| 非法时间 | `--since yesterday` | 退出码 2 + 用法提示 | PASS |
| 非法 limit | `--limit 0` / `--limit 1001` | 退出码 2 | PASS |
| 数据库不存在 | `--db <missing>` | 非零退出 + 先 migrate 提示 | PASS（退出码 1） |
| 离线读取 | 不运行 `serve` | 仍可查询 | PASS |
| 归档导出 | `audit export --out FILE --json`（p58） | JSONL 正序、0600、SHA-256 回执 | PASS，`TestAuditExportWritesJSONLReportAndChecksum` |
| 导出过滤 | `export --action agent.create --json`（p58） | 只导出匹配项，忽略列表 limit | PASS，`TestAuditExportValidation` |
| 保留干跑 | `audit prune --older-than 30d --json`（p58） | `dry_run=true`、不删行 | PASS，`TestAuditPruneDryRunAndApply` |
| 保留执行 | 同上加 `--apply`（p58） | 仅删除早于截止时间的记录 | PASS，`TestAuditPruneRemovesOnlyEntriesOlderThanCutoff` |
| 保留校验 | 缺失/零/负/`all`/未来时间（p58） | 退出码 2 且不改库 | PASS，`TestAuditPruneTextDryRunAndValidation` |

`--json` 顶层字段为 `database/since/until/count/entries`；`--since` 为包含边界，
`--until` 为排除边界，与 `docs/CLI.md` 描述一致。

## 4. Admin API 与写路径

`GET /v1/admin/audit` 支持 `since/until/action/actor/target/limit`；`since` 包含、
`until` 排除，`limit` 取值 1–1000，非法参数返回 `400`。`X-Admin-Actor` 写入 actor
（默认 `admin`），`X-Request-ID` 随记录保存。以下测试通过：

```text
go test ./internal/api -run 'Audit' -count=1      PASS
go test ./internal/store -run 'Audit' -count=1    PASS
go test ./cmd/warden-server -run 'Audit' -count=1 PASS
```

动作覆盖：

| action | 触发入口 | 证据 |
|---|---|---|
| `agent.create` | `POST /v1/admin/agents` | `TestAdminCreateAgentWritesAuditEntry` |
| `agent.grants` | `POST /v1/admin/agents/{id}/grants` | `TestAdminMutationsWriteAuditEntries` |
| `agent.revoke` | `POST /v1/admin/agents/{id}/revoke` | `TestAdminMutationsWriteAuditEntries` |
| `order.create` | `POST /v1/admin/orders` | `TestAdminOrderAndRenewalAuditWithNilOptionalManagers` |
| `order.continue` | `POST /v1/admin/orders/{id}/continue` | `TestAdminContinueAndCancelOrderWriteDistinctAuditEntries` |
| `order.cancel` | `POST /v1/admin/orders/{id}/continue` + `{"cancel":true}` | `TestAdminContinueAndCancelOrderWriteDistinctAuditEntries` |
| `certificate.renew` | `POST /v1/admin/certificates/{id}/renew` | `TestAdminOrderAndRenewalAuditWithNilOptionalManagers` |
| `certificate.revoke` | `POST /v1/admin/certificates/{id}/revoke` | `TestAdminRevokeCertificateWritesAuditEntry` |
| `provider.upsert` | `POST /v1/admin/providers` | `TestAdminProviderUpsertEncryptsConfigAndAudits` |
| `domain.upsert` | `POST /v1/admin/domains` | `TestAdminDomainUpsertValidationAndAudit` |
| `backup.create` | `POST /v1/admin/backup` | `TestAdminBackupCreatesArchiveAndAudits` |
| `verify.run` | `POST /v1/admin/verify` | `TestAdminVerifyReportsAndAudits` |

p59 管理面控制平面（providers / domains / backup / verify）的四个动作同样走 best-effort
审计；记录 detail 不含 provider 凭据或备份内容。`provider.upsert`/`domain.upsert` 保留
created 标记与 target，`backup.create` 的 target 为归档输出路径，`verify.run` 的 target
为规范化后的数据目录，报告中的 `ok`/证书数/警告数/错误数写入 detail。相关审计测试同时
断言 SQLite `audit_log` 中的 actor 与 request id。p59 验收记录见
[`acceptance/p59-admin-control-plane.md`](acceptance/p59-admin-control-plane.md)。

审计写入是 best-effort：写失败只记录 warn，不回滚已完成的写操作。这与 `docs/CLI.md`
一致，但不等同于事务性合规审计。

## 5. OpenAPI 与文档一致性

- `/v1/admin/audit` 声明了全部 6 个查询参数、`200/400/500/503` 响应与 `AuditList`。
- `AuditList.required = [entries, count]`，`entries` 为数组；`AuditEntry` 必填
  `id/at/actor/action/target/detail_json`。
- 新增 `TestAuditDocsAndOpenAPIMatchImplementation`，从 `internal/api/admin.go` 提取
  实际写入的 action，校验 CLI 文档与本文档全部覆盖，并锁定 OpenAPI 参数和数组形状。
- `TestOpenAPIResponseContract`、`TestOpenAPIRouteContract` 通过。

## 6. 告警场景文档抽查

- `go test ./deploy/tests -run 'TestAlertScenarioTablesStayInSync'`：PASS。
- `warden-server alert-test --list-scenarios` 输出 6 个场景，与 `docs/RUNBOOK.md` §6
  和 `docs/MONITORING.md` 表格一致；`expiry` 为 `certificate.expiring` / `warning` /
  14 天，其余为 `renewal.failed`。
- `alert-test` 属于 CLI 诊断入口，不在 OpenAPI 路由面内，无需 API 契约项。

## 7. 发现与残留风险

### F1（已修复）空结果 `entries` 返回 `null`

修复前：

```text
$ warden-server audit --data-dir <empty> --since all --json
{ "count": 0, "entries": null }
```

`docs/openapi.yaml` 的 `AuditList.entries` 是 `type: array`，`null` 会让严格客户端
解析失败。现在 CLI 与 admin API 都在空结果时返回 `[]`，并新增
`TestAuditCommandJSONEmptyEntriesIsArray`、`TestAdminAuditEmptyResultReturnsArray`
回归测试。

### 残留风险

- **R1 非事务性**：审计写失败不回滚业务写操作，只记录日志；强合规场景需要 outbox
  或同事务写入。
- **R2 append-only 仅在应用层**：SQLite 文件可被有权限的用户直接修改；没有哈希链、
  WORM 或外部锚定，不能证明未被篡改。
- **R3（p58 已修复）保留/归档策略**：`warden-server audit export --out FILE` 按时间正序
  流式导出 JSON Lines 归档（0600、原子替换、SHA-256 回执）；`audit prune --older-than`
  默认 dry-run，只有显式 `--apply` 才删除早于截止时间（不含等于）的记录，拒绝
  0/负数/`all`/未来时间戳。存储层 `ExportAudit`/`CountAuditBefore`/`PruneAudit`
  与 CLI 均有测试覆盖，见 `TestAuditExportStreamsMatchingEntriesChronologically`、
  `TestAuditPruneRemovesOnlyEntriesOlderThanCutoff`、`TestAuditPruneRejectsZeroCutoff`、
  `TestAuditExportWritesJSONLReportAndChecksum`、`TestAuditExportValidation`、
  `TestAuditPruneDryRunAndApply`、`TestAuditPruneTextDryRunAndValidation`、
  `TestAuditHelpDocumentsRetentionCommands` 及 `TestP58AuditRetentionContract`。
  仍需注意：归档文件本身未加密/未签名，且清理不会自动触发，需要运维 cron 或人工执行。
- **R4 actor 由调用方声明**：`X-Admin-Actor` 只是本地 socket 调用方的自报字段，
  真正的身份边界是 Unix socket ACL。
- **R5（p57 已修复）发射测试缺口**：`agent.create`、`order.continue`、`order.cancel`、
  `certificate.revoke` 已由 §4 列出的专项发射测试覆盖（真实 HTTP 路由 + SQLite
  `audit_log` 断言 actor/request id/target/detail）。`TestAuditAcceptanceEvidenceReferencesRealTests`
  还会校验本文档引用的每个 `Test...` 名称都能在仓库 `*_test.go` 中解析到，且不得再出现
  未解析的发射测试占位说明。
- **R6（p37 已修复）时间格式描述**：CLI 还接受 `YYYY-MM-DD`，原 OpenAPI 仅声明
  `date-time`；p37 已去掉该 `format` 并在参数描述/示例中明确两种格式，见
  [`acceptance/p37-ga-polish.md`](acceptance/p37-ga-polish.md)。

## 8. 复现命令

```bash
go build -o /tmp/p34-accept/warden-server ./cmd/warden-server
/tmp/p34-accept/warden-server migrate --data-dir /tmp/p34-accept/data

# 填充/替换 4 条记录后：
/tmp/p34-accept/warden-server audit --data-dir /tmp/p34-accept/data --since all --json
/tmp/p34-accept/warden-server audit --data-dir /tmp/p34-accept/data --since 2h --action agent.create --json
/tmp/p34-accept/warden-server audit --data-dir /tmp/p34-accept/data --limit 1

go test ./cmd/warden-server -run 'Audit' -count=1
go test ./internal/api ./internal/store -run 'Audit' -count=1
go test ./deploy/tests -run 'AuditDocsAndOpenAPI|AlertScenarioTables' -count=1

# p58 归档与保留（先导出再清理）
/tmp/p34-accept/warden-server audit export --data-dir /tmp/p34-accept/data \
  --out /tmp/p34-accept/audit.jsonl --json
/tmp/p34-accept/warden-server audit prune --data-dir /tmp/p34-accept/data \
  --older-than 30d --json
/tmp/p34-accept/warden-server audit prune --data-dir /tmp/p34-accept/data \
  --older-than 30d --apply --json
go test ./internal/store -run 'Audit' -count=1
go test ./cmd/warden-server -run 'Audit' -count=1
go test ./deploy/tests -run 'P58AuditRetentionContract|AuditAcceptanceEvidenceReferencesRealTests' -count=1

# p59 管理面控制平面与对应审计（providers/domains/backup/verify）
go test ./internal/api -run 'AdminProviderUpsert|AdminDomainUpsert|AdminBackupCreates|AdminVerifyReports' -count=1
go test ./internal/cryptox ./internal/store ./internal/dns -count=1
go test ./deploy/tests -run 'P59AdminControlPlaneContract|ContractAudit' -count=1
```

## 9. 结论

管理员审计功能满足当前产品文档与 OpenAPI 契约，可接受。唯一发现的空结果 JSON
契约缺陷已修复并有回归覆盖；p58 已补齐 R3 的归档导出与保留清理。上线前如需满足
强合规审计，仍应优先处理 R1（非事务性）、R2（无防篡改哈希链）与 R4（actor 自报）。
