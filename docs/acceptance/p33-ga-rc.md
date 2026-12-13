# p33 GA 候选验收报告

- **分支**：`p33-ga-rc`
- **验收基线**：`origin/main` @ `03cbf43`（p32-release-iter 合入后）
- **验收日期**：2026-12-13
- **验收范围**：GA 发布候选收尾——release checklist、告警生命周期 e2e、OpenAPI 与文档一致性复核
- **结论**：自动化门禁全部通过；未发现阻塞 GA 候选的缺陷，剩余限制见第 6 节。

## 1. 候选改动

| 领域 | 改动 |
|---|---|
| 告警生命周期 e2e | 新增 `internal/alerts/e2e_test.go`，用真实 SQLite、模板、HTTP webhook 覆盖 firing → 去重 → ack → 升级 → 静默 → 恢复 → 续期恢复 → 重复/清理 |
| 发布门禁 | 新增 `make alert-lifecycle-e2e`、`make docs-consistency`，并接入 `make ga-acceptance` 与 CI |
| 发布清单 | `RELEASE-CHECKLIST.md` 增加告警生命周期与 OpenAPI/文档一致性必选项及证据位 |
| 文档一致性 | 修正 schema v1→v2、跨档位恢复通知、`verify` 示例 schema 版本；补充验收报告链接 |
| 契约测试 | 新增 `deploy/tests/ga_rc_contract_test.go`，锁定门禁接线、e2e 覆盖、报告要素与 schema 文档 |

## 2. 自动化门禁结果

| 门禁 | 命令 | 结果 |
|---|---|---|
| 格式 | `gofmt -l .` | 通过（无输出） |
| 静态检查 | `go vet ./...` | 通过 |
| 构建 | `CGO_ENABLED=0 go build ./...` | 通过 |
| 单元/集成测试 | `go test ./... -count=1` | 通过 |
| 告警生命周期 e2e | `make alert-lifecycle-e2e` | 通过 |
| OpenAPI/文档一致性 | `make docs-consistency` | 通过 |
| GA 门禁 | `make ga-acceptance` | 通过（生命周期 + 文档 + rotation + monitoring + deployment） |
| race（改动相关包） | `go test -race ./internal/alerts ./internal/store ./internal/renewal` | 通过 |

`make ga-acceptance` 本次在隔离本地环境通过：4 worker × 3 轮轮换（含 CA 故障回退）、
Prometheus/Alertmanager 契约与三档真实投递、安装 → serve → 指标/admin → agent →
告警 → 优雅退出。报告分别写入 `dist/rotation-<UTC>/` 与 `dist/deploy-<UTC>/`，不进入仓库。

`make alert-lifecycle-e2e` 输出 `--- PASS: TestLifecycleEndToEnd`；`make docs-consistency`
同时运行 `./internal/api`（OpenAPI 路由/响应契约）与 `./deploy/tests`（CLI、发布清单、
告警场景与文档一致性契约）。

## 3. 告警生命周期 e2e 覆盖

`internal/alerts/e2e_test.go` 不使用内存假实现，验证的是生产路径：

1. `alerts.Webhook` 通过 `httptest.NewServer` 真实投递 `certwarden.alert/v1` JSON；
2. SQLite `alert_state` 持久化 firing/acknowledged/resolved 记录；
3. `min_interval` 去重，`ack` 后同级不再通知，severity 升级清除确认并重新通知；
4. `silence` 抑制新 firing，恢复事件仍投递并写入 `certificate.recovered`；
5. 跨档位只静默关闭旧档位（`superseded by rule <name>`），不会重复发送恢复；
6. 续期失败 → `ResolveRenewal` → `renewal.recovered`；
7. `Tick` 重发未确认 firing 告警、清理过期静默与超过 `retention` 的 resolved 记录。

## 4. OpenAPI 与文档一致性复核

| 检查项 | 结论 | 处理 |
|---|---|---|
| OpenAPI 路由与 handler 双向一致 | 通过 | `TestOpenAPIRouteContract` / `TestOpenAPIResponseContract` |
| `info.version` 与 `VERSION` 一致 | 通过 | `TestOpenAPIVersionMatchesProductVersion` |
| CLI 命令状态表包含 `alerts` | 通过 | `docs/CLI.md` 已列 `list/ack/silence/silences/unsilence/resolve` |
| 告警恢复语义与实现一致 | 修复 | `docs/alerting.md` 明确跨档位不发恢复，仅离开窗口/续期成功发恢复 |
| 数据库 schema 版本 | 修复 | `docs/RELEASE.md`、`docs/QUICKSTART.md` 更新为 schema v2；`schema.sql` 注释同步 |
| 发布清单覆盖新门禁 | 修复 | 增加 `make alert-lifecycle-e2e`、`make docs-consistency` 与报告链接 |

本次复核未发现 OpenAPI 契约缺口：`alerts` 是本地 CLI/SQLite 命令，不新增 HTTP 路由；
agent API 与 admin socket 路由仍由 `internal/api` 的显式注册表生成，并受契约测试保护。

## 5. 发布清单核对

- [x] `VERSION` 仍为 `v1.0.0`，候选分支未擅自提升版本；正式 tag 前按 `docs/RELEASE.md` 再确认。
- [x] `CHANGELOG.md` 的 `[Unreleased]` 已记录 p33 门禁与文档一致性修复。
- [x] `RELEASE-CHECKLIST.md` §3、§6 已加入本报告要求与证据位。
- [x] schema v2 迁移为 `IF NOT EXISTS` 幂等升级，升级前备份要求已在 `docs/RELEASE.md` 说明。
- [x] 告警确认/静默持久化在 SQLite，升级不会清空值班状态。
- [x] 发布包、`SHA256SUMS`、`MANIFEST.json`、e2e 报告归档步骤未变。

## 6. 已知限制

- 真实公网 ACME + DNS-01 仍需按 `docs/REAL-ACME-SMOKE.md` 在 staging 用真实域名/凭据验收；
  本报告只覆盖本地 CA 与仓库内代码路径。
- dashboard 发布仍待接线，候选验收以 Prometheus 告警与 tracekit 证据为准。
- `make rotation-drill`、`make monitoring-integration`、`make verify-deployment` 已在本地隔离
  环境通过（见 §2），生产机/CI 上的同一组门禁仍需由发布负责人在目标 commit 上重跑并归档。
- 本报告不替代发布负责人对生产备份、master key 托管和回滚演练的签字。

## 7. 签字

| 角色 | 姓名 | 结论 | 证据 |
|---|---|---|---|
| 验收执行 | cl-w05 | 通过 | 本文件 §2–§4 |
| 复核人 | | 待签 | |
| 发布负责人 | | 待签 | |

报告路径：`docs/acceptance/p33-ga-rc.md`。
