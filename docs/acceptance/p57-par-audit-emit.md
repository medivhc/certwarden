# P57 验收：管理员审计四类动作专项发射测试

- **验收对象**：`docs/ACCEPTANCE-AUDIT.md` R5 记录的四个“待补专项发射测试”动作。
- **分支**：`p57-par-audit-emit`（从 `origin/main` @ `5048c2d` 新建）。
- **基线**：`origin/main` @ `5048c2d`（已合并 `p56-xplat-matrix` 与 `p56-ops-iter`）。
- **验收日期**：2026-12-19。
- **结论**：**通过**。为 `agent.create`、`order.continue`、`order.cancel`、
  `certificate.revoke` 补齐真实 HTTP 路由 → SQLite `audit_log` 的专项发射测试，
  并将验收文档中的占位说明替换为可解析的真实测试名。生产代码行为未变，全量门禁通过。

## 1. 目标与实现

| action | 触发路由 | 专项测试 | 断言 |
|---|---|---|---|
| `agent.create` | `POST /v1/admin/agents` | `TestAdminCreateAgentWritesAuditEntry` | 201 后恰好 1 条审计；target 为新 agent ID；actor/request id 来自请求头；detail 含归一化 name/grants |
| `order.continue` | `POST /v1/admin/orders/{id}/continue` | `TestAdminContinueAndCancelOrderWriteDistinctAuditEntries` | 204 后调用 `ContinueManual`；同 target 写入 `order.continue` |
| `order.cancel` | 同上 + `{"cancel":true}` | 同上 | 204 后调用 `Cancel`；同 target 写入 `order.cancel`，与 continue 为两条独立记录 |
| `certificate.revoke` | `POST /v1/admin/certificates/{id}/revoke` | `TestAdminRevokeCertificateWritesAuditEntry` | 204 后证书状态为 revoked 且带时间戳；audit target/actor/request id 与 detail `reason` 正确 |

文档与契约同步：

- `docs/ACCEPTANCE-AUDIT.md` §4 动作表逐项填入上述测试名；§7 R5 标记为 p57 已修复。
- `deploy/tests/audit_acceptance_contract_test.go` 新增
  `TestAuditAcceptanceEvidenceReferencesRealTests`：禁止再次出现“待补专项发射测试”，
  并要求文档引用的每个 `Test...` 名称都能在仓库 `*_test.go` 中解析到。
- `CHANGELOG.md` Unreleased 记录本轮补强。

## 2. 非目标（保持不变）

- 不改变审计写入的 best-effort 语义、`audit_log` schema、OpenAPI 或 CLI。
- 不处理既有残留风险 R1（非事务性）、R2（无防篡改哈希链）、R3（无归档）、
  R4（actor 自报）；这些仍需独立设计与工作包。
- 不修改 `internal/api/admin.go` 的生产逻辑。

## 3. 验证结果

```text
gofmt -l .                          无输出
go build ./...                      PASS
go vet ./...                        PASS
go test ./... -count=1              PASS
make docs-consistency               PASS
deploy/pre-release-check.sh         PASS
```

新增关键测试：

- `api.TestAdminCreateAgentWritesAuditEntry`
- `api.TestAdminContinueAndCancelOrderWriteDistinctAuditEntries`
- `api.TestAdminRevokeCertificateWritesAuditEntry`
- `tests.TestAuditAcceptanceEvidenceReferencesRealTests`

## 4. 变更文件

- `internal/api/admin_audit_test.go`（新增 3 个专项发射测试与证书/revoker test helper）
- `deploy/tests/audit_acceptance_contract_test.go`（新增文档引用解析与占位禁止测试）
- `docs/ACCEPTANCE-AUDIT.md`、`docs/acceptance/p57-par-audit-emit.md`、`CHANGELOG.md`
