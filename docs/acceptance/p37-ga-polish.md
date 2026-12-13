# p37 GA polish 验收报告

- **分支**：`p37-ga-polish`
- **验收基线**：`origin/main` @ `c5196a9`（p36 post-GA 加固合入后）
- **验收日期**：2026-12-13
- **验收范围**：p32–p36 告警生命周期回归、OpenAPI 与实现一致性修正、CHANGELOG 与 GA 说明更新
- **结论**：构建、静态检查、全量测试与告警生命周期 e2e 全部通过；修正 4 类 OpenAPI
  契约偏差，剩余限制见第 6 节。

## 1. 本次改动

| 领域 | 改动 |
|---|---|
| 告警生命周期回归 | 复跑 `go build ./...`、`go vet ./...`、`go test ./... -count=1` 与 `make alert-lifecycle-e2e`；覆盖 firing → 去重 → ack → 升级 → silence → recovery → renewal recovery → repeat/prune |
| Agent 鉴权契约 | OpenAPI 新增 `agentHeader`（`X-CW-Agent`，`apiKey` in header）安全方案；5 个受保护 agent 端点同时声明 `agentBearer` 与 `agentHeader`，公开端点保持 `security: []` |
| 审计时间参数 | `GET /v1/admin/audit` 的 `since`/`until` 去掉错误的 `format: date-time`，改为记录 RFC3339 与 `YYYY-MM-DD` 两种可接受形式，与 handler 的 `parseAuditQueryTime` 一致 |
| 空数组形状 | agent `grants`、order `names`、certificate/bundle `names` 在空结果时返回 `[]` 而非 `null`，与 OpenAPI `type: array` 一致 |
| 报告枚举 | `AgentReport.reload_status` 补充 `ok/failed/skipped/pending` 枚举，与 `RecordReport` 校验一致 |
| 契约保护 | `internal/api` 新增 `X-CW-Agent`、审计日期、空数组回归测试；`deploy/tests/ga_polish_contract_test.go` 锁定门禁接线、文档与报告 |
| 文档 | `CHANGELOG.md`、`docs/RELEASE-NOTES-GA.md`、`docs/GA-ITERATION.md`、`docs/RELEASE.md`、`docs/E2E-ACCEPTANCE.md`、`RELEASE-CHECKLIST.md` 同步 p37 结论 |

## 2. 自动化门禁结果

| 门禁 | 命令 | 结果 |
|---|---|---|
| 格式 | `gofmt -l .` | 通过（无输出） |
| 静态检查 | `go vet ./...` | 通过 |
| 构建 | `CGO_ENABLED=0 go build ./...` | 通过 |
| 单元/集成测试 | `go test ./... -count=1` | 通过 |
| lint | `make lint` | 通过（staticcheck 零告警） |
| 安全扫描 | `make security-scan` | 通过（gosec 零告警；govulncheck 0 个可达漏洞） |
| 告警生命周期 e2e | `make alert-lifecycle-e2e` | 通过（`TestLifecycleEndToEnd`） |
| OpenAPI/文档一致性 | `make docs-consistency` | 通过 |
| race（告警相关包） | `go test -race ./internal/alerts ./internal/store ./internal/renewal` | 通过 |
| GA 门禁 | `make ga-acceptance` | 通过（lint + security + 生命周期 + 文档 + rotation + monitoring + deployment） |

`make ga-acceptance` 在隔离本地环境通过：4 worker × 3 轮轮换（含 CA 故障回退）、
Prometheus/Alertmanager 契约与三档真实投递、安装 → serve → 指标/admin → agent →
告警 → 优雅退出。报告写入 `dist/rotation-<UTC>/` 与 `dist/deploy-<UTC>/`，不进入仓库。

## 3. 告警生命周期回归

`make alert-lifecycle-e2e` 使用生产路径而非内存假实现：

1. `alerts.Webhook` 通过 `httptest.NewServer` 真实投递 `certwarden.alert/v1` JSON；
2. SQLite `alert_state` 持久化 firing / acknowledged / resolved 记录；
3. `min_interval` 去重，ack 后同级不再通知，severity 升级清除确认并重新通知；
4. silence 抑制新 firing，恢复事件仍投递并写入 `certificate.recovered`；
5. 跨档位只静默关闭旧档位，不重复发送恢复；
6. 续期失败 → `ResolveRenewal` → `renewal.recovered`；
7. `Tick` 重发未确认 firing、清理过期静默与超过 `retention` 的 resolved 记录。

本次只做回归，不修改告警状态机；`go test ./internal/alerts` 与 race 检查均通过。

## 4. OpenAPI 与实现一致性

| 偏差 | 修正前 | 修正后 |
|---|---|---|
| Agent 鉴权头缺失 | 文档只在描述里提到 `X-CW-Agent`，受保护操作只声明 `agentBearer` | 新增 `agentHeader` security scheme，5 个受保护操作同时声明 bearer 与 header |
| 审计日期格式 | `since`/`until` 声明 `format: date-time`，但 handler 接受 `YYYY-MM-DD` | 去掉 `format`，参数描述与示例列出 RFC3339 和 `YYYY-MM-DD` |
| 空数组为 null | 无 grant 的 agent、清空 grant、空 names 可能序列化为 `null` | API/序列化边界统一返回 `[]`，并新增回归测试 |
| reload 状态枚举 | `reload_status` 仅 `type: string`，实现只接受四个值 | schema 增加 `ok/failed/skipped/pending` 枚举 |

路由与响应码仍由 `TestOpenAPIRouteContract` / `TestOpenAPIResponseContract` 双向锁定；
`info.version` 继续与 `VERSION`（`v1.0.0`）一致。

## 5. 发布清单与文档核对

- [x] `VERSION` 保持 `v1.0.0`；本分支不创建 tag，不直接修改 `main`。
- [x] `CHANGELOG.md` 的 `[Unreleased]` 已记录 p37 回归与契约修正。
- [x] `docs/RELEASE-NOTES-GA.md` 的覆盖范围、变更摘要与验收记录更新到 p37。
- [x] `docs/GA-ITERATION.md`、`docs/RELEASE.md`、`docs/E2E-ACCEPTANCE.md` 与
      `RELEASE-CHECKLIST.md` 增加 p37 报告入口。
- [x] `deploy/tests/ga_polish_contract_test.go` 锁定 `agentHeader`、审计日期、
      空数组测试、门禁接线与报告要素。
- [ ] 发布负责人在目标 commit 上重跑全部门禁并签署 tag 发布记录。

## 6. 已知限制

- 本分支不创建 `v1.0.0` tag，也不改变版本号；tag 仍由发布负责人按
  [`RELEASE-CHECKLIST.md`](../../RELEASE-CHECKLIST.md) 执行。
- 真实公网 ACME/DNS staging 不在本报告范围内，仍需按
  [`REAL-ACME-SMOKE.md`](../REAL-ACME-SMOKE.md) 使用真实域名与凭据验收。
- admin API 仅绑定本地 Unix socket；`X-CW-Agent` 的契约修正不改变 socket 访问控制模型。
- 审计 `since`/`until` 仍属于宽松输入：API 接受 RFC3339 与 `YYYY-MM-DD`，CLI 额外接受
  相对时长与 `all`；两者文档已分别说明。

## 7. 复现命令

```bash
go build ./...
go vet ./...
go test ./... -count=1
make alert-lifecycle-e2e
make docs-consistency
go test -race ./internal/alerts ./internal/store ./internal/renewal
go test ./internal/api -run 'OpenAPI|AdminResponsesUseEmptyArrays' -count=1
go test ./deploy/tests -run 'GAPolish' -count=1
```

## 8. 签字

| 角色 | 姓名 | 日期 | 结论 |
|---|---|---|---|
| 验收执行 | ________________ | __________ | __________ |
| 复核 | ________________ | __________ | __________ |
| 发布负责人 | ________________ | __________ | __________ |
