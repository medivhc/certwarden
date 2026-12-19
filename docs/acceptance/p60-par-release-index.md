# P60 验收：管理面控制平面发布索引对账

- **验收对象**：p59-admin-control-plane 已合并进 main（`1efd8b9`），但 `CHANGELOG.md`、
  `docs/RELEASE-NOTES-GA.md` 与 `RELEASE-CHECKLIST.md` 未补齐 p59 admin 控制平面的索引与
  验收项，导致 `TestP59AdminControlPlaneContract` 与 `TestP59EveryAcceptanceReportIndexedInChangelog`
  在 `origin/main` @ `cd62c74` 上失败。
- **分支**：`p60-par-release-index`（从 `origin/main` @ `cd62c74` 新建）。
- **基线**：`origin/main` @ `cd62c74`（已合并 p59-admin-control-plane 与 p59-par-release-audit）。
- **验收日期**：2026-12-19。
- **结论**：**通过**。恢复/补齐 p59 admin 控制平面在 `CHANGELOG.md` 的条目，将 p59 管理面
  控制平面补入 GA 发布说明的覆盖范围、验收链接、发布亮点、变更摘要、已知限制与验证段落，
  并在发布清单补齐验收项。新增契约测试锁定发布索引一致性。不改生产行为。

## 1. 发现

1. **发布门禁在 `origin/main` 上为红。** `1efd8b9`（p59-admin-control-plane）把四个预留端点
   升级为真实实现，但其 CHANGELOG 条目被随后的 `cd62c74`（p59-par-release-audit）合并覆盖，
   且 GA 发布说明/清单从未提到 p59 admin 控制平面。直接失败：
   - `TestP59AdminControlPlaneContract`：`CHANGELOG.md is missing "p59-admin-control-plane"` 与
     `"docs/acceptance/p59-admin-control-plane.md"`
   - `TestP59EveryAcceptanceReportIndexedInChangelog`：`CHANGELOG.md does not reference
     acceptance report p59-admin-control-plane.md`
2. **GA 发布说明缺少 p59 admin 能力。** 覆盖范围、验收链接、发布亮点、p58 变更摘要行、已知限制
   与验证叙述只到 p58，未提 providers/domains/backup/verify，也未链接
   `p59-admin-control-plane.md`。
3. **发布清单缺少 p59 admin 项。** §6 无 `p59-admin-control-plane.md` 条目。

## 2. 变更

| 文件 | 变更 |
|---|---|
| `CHANGELOG.md` | 恢复 p59-admin-control-plane 的 `Added` 条目（provider/domain upsert、AES-GCM、backup/verify、审计动作、OpenAPI/CLI/设计文档同步） |
| `docs/RELEASE-NOTES-GA.md` | 覆盖范围、验收链接、发布亮点、变更摘要（新增 p59 行）、已知限制（管理面控制平面边界）与验证段落补齐 p59 admin 控制平面 |
| `RELEASE-CHECKLIST.md` | §6 新增 p59-admin-control-plane 验收项 |
| `deploy/tests/p60_release_index_contract_test.go` | 新增契约测试：发布索引与 p59 admin 可发现性 |
| `docs/acceptance/p60-par-release-index.md` | 本验收记录 |

## 3. 新增契约测试

- `tests.TestP60ReleaseDocsIndexAdminControlPlane`
  - 校验 GA 发布说明链接 `p59-admin-control-plane.md`，并覆盖 p59 管理面控制平面的摘要、已知限制与 p48–p59 验证段落。
  - 校验发布清单含 p59 admin 验收项。
  - 校验 `CHANGELOG.md` 含 p59 admin 条目与四个审计动作。
  - 校验本验收报告存在且包含要求的门禁字符串。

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

- `go test ./deploy/tests -run 'TestP59AdminControlPlaneContract|TestP59EveryAcceptanceReportIndexedInChangelog|TestP60' -count=1 -v`：全部通过（基线相关测试为失败，本分支恢复后通过）。
- 既有 `TestP58ReleaseNotesAndChangelogCoverRecentIterations`、`TestP59ReleaseDocsCoverAuditRetention` 保持通过。

## 5. 非目标

- 不改动 `internal/api/admin.go`、`internal/store/dns.go`、`internal/cryptox`、OpenAPI 或 CLI 的 p59 admin 实现与契约。
- 不改变发布流程、版本号、告警规则、遥测或数据库 schema。
- 不新增 provider/domain 的查询/删除管理端点。

## 6. 复现命令

```bash
# 基线失败点（修复前）
go test ./deploy/tests -run 'TestP59AdminControlPlaneContract|TestP59EveryAcceptanceReportIndexedInChangelog' -count=1

# 本分支验证
gofmt -l .
go build ./...
go vet ./...
go test ./... -count=1
make docs-consistency
go test ./deploy/tests -run 'TestP59AdminControlPlaneContract|TestP59EveryAcceptanceReportIndexedInChangelog|TestP60' -count=1 -v
```

## 7. 变更文件

- `CHANGELOG.md`、`RELEASE-CHECKLIST.md`
- `docs/RELEASE-NOTES-GA.md`
- `deploy/tests/p60_release_index_contract_test.go`
- `docs/acceptance/p60-par-release-index.md`
