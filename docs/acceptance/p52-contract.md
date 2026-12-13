# P52 验收：OpenAPI 契约快照复核与响应枚举校验

- **验收对象**：`docs/openapi.yaml` 全量快照、响应枚举与 Go 常量的一致性，以及看板响应
  `reload_status` 的枚举缺口。
- **分支**：`p52-contract`。
- **基线**：`origin/main` @ `5bb04c9`（最近可编译提交；`origin/main` 最新 `01381a9`
  当前无法构建，见 §2）。
- **验收日期**：2026-12-14。
- **结论**：**通过（附基线阻塞说明）**。快照与文档一致；所有响应枚举都从 Go 常量派生并
  被遍历校验；生产代码只有行为等价重构。`origin/main` 的 p51 安全合并残留需要协调者
  先修复，本分支才能直接合入。

## 1. 范围

本次覆盖：

- 复核 `internal/api/testdata/openapi.snapshot.json` 与 `docs/openapi.yaml` 的全量
  指纹，确认快照仍由 `TestOpenAPIContractSnapshot` 锁定。
- 把 `openAPIEnums` 从手写字面量改为从 Go 常量派生：
  `model.OrderStatuses` / `OrderTriggers` / `RenewalStatuses` / `RenewalTriggers` /
  `AgentStatuses`，`protocol.ReloadStatuses`，`dashboard.States`，
  `health.Statuses` / `ResultStatuses`，以及 `internal/api` 的 `challengeTypes`。
- 新增 `TestOpenAPIResponseEnumCoverage`：遍历 `paths.*.*.responses` 的每个响应体
  （成功与错误、直接与嵌套 `$ref`），要求每个 enum 属性在 `openAPIEnums` 里有代码来源；
  没有枚举期望的响应枚举、或文档值与代码值不一致都会失败。
- 修复 D9：`AgentCertStatus.reload_status` 补 `ok|failed|skipped|pending` 枚举；
  `AgentRow.last_reload_status` 在首次上报前为空，保留自由字符串并在描述中说明。
- 行为等价重构：`parseChallengeType` / `parseOrderTrigger` 复用枚举表，
  `protocol.ValidReloadStatus` 替换 `distribution` 的字符串 switch，
  health 结果状态改为常量。

不覆盖：修改响应字段集合、改变错误码、真实 Prometheus/Alertmanager、真实公网
ACME/DNS。

## 2. 基线阻塞（需协调者处理）

`origin/main` 最新 `01381a9`（merge p51-security-audit-agent）无法编译：

```text
internal/certutil/certutil.go:319:25: undefined: rest
internal/certutil/certutil.go:435:6: ValidateLeaf redeclared in this block
internal/certutil/certutil.go:512:6: other declaration of ValidateLeaf
```

首个不可编译的 main 提交是 `b05c022`（merge p51-sec-audit-echo）；之后 p51
security-audit / w01b / agent 的合并继续叠加。根因是两个 p51 安全分支对 `certutil`
的 API 设计不同：main 的 `internal/agent/installer.go`、`internal/acme/validate.go`
调用 3 参数 `ValidateLeaf` 与 `MaxNames` / `ValidateLeafProfile`，而
`p51-security-audit-agent` tip `c87c82e` 的 `certutil.go` 只提供 1 参数版本；把单文件
恢复回去仍会在 `internal/agent` / `internal/acme` 报未定义符号。这需要协调者按集成设计
合并，不属于契约线可安全代修的范围。

本分支因此基于 **`5bb04c9`**（p51-release-iter 合入后的提交，`go build ./...` 与
`go vet ./...` 均通过），相对 `origin/main` 落后 5 个提交，满足“behind <= 5”。契约文件
（`docs/openapi.yaml`、`internal/api`）在 `5bb04c9` 与 `01381a9` 之间没有差异，因此本
分支的结论可直接适用于修复后的 main。

## 3. 快照复核

| 项目 | 内容 |
| --- | --- |
| 测试 | `internal/api/openapi_snapshot_test.go` 的 `TestOpenAPIContractSnapshot` |
| 复核前指纹 | `sha256:7bca769a939c41646dd511e0f4e08ade96cea63ef990a31715542924b9a0959b` |
| 复核后指纹 | `sha256:ba41065c0823401b4ae6f30d014be9b2bfb4f02f1c446134218b67e7d473f911` |
| 更新入口 | `make openapi-snapshot-update` |

复核前快照与文档一致（P47 基线指纹未漂移）；本轮因补充 `AgentCertStatus.reload_status`
枚举和 `AgentRow.last_reload_status` 描述，按显式 review 后重新生成快照。差异仅包含上述
两个字段。

## 4. 响应枚举校验

| schema | 字段 | 代码来源 |
| --- | --- | --- |
| `APIError` | `code` | `protocol.Code*`（既有） |
| `AdminAgent` | `status` | `model.AgentStatuses` |
| `OrderAccepted` | `status` / `challenge_type` / `trigger` | `model.OrderStatuses` / `challengeTypes` / `model.OrderTriggers` |
| `CreateOrderRequest` | `challenge` / `trigger` | `challengeTypes` / `model.OrderTriggers` |
| `RenewAccepted` / `RenewalResponse` | `status` | `model.RenewalStatuses` |
| `Renewal` | `trigger` / `status` | `model.RenewalTriggers` / `model.RenewalStatuses` |
| `AgentReport` / `AgentCertStatus` | `reload_status` | `protocol.ReloadStatuses` |
| `Readiness` | `status` | `health.Statuses` |
| `HealthCheckResult` | `status` | `health.ResultStatuses` |
| `CertRow` | `state` | `dashboard.States` |

`AgentRow.last_reload_status` 是唯一豁免：agent 首次上报前为空，不是封闭集合；测试要求
它保持无枚举，若以后加了枚举会提示删除豁免。

`challengeTypes` 只含 `dns-01` / `http-01`，与 admin handler 接受的值一致；
`protocol.ChallengeTLSALPN01` 仍保留给 agent 协议，但不由该 API 创建。

## 5. 门禁

- `gofmt -l .`：无输出。
- `go build ./...`、`go vet ./...`：通过（基于 §2 的绿色基线）。
- `go test ./... -count=1`：通过。
- `make docs-consistency`：通过。
- `deploy/pre-release-check.sh --allow-dirty`：通过。

## 6. 残留风险

- 本分支不能修复 `origin/main` 的 certutil 合并冲突；合入前需协调者先恢复可编译的
  main，再 rebase 本分支（契约文件无冲突）。
- 枚举派生依赖 `model` / `protocol` / `dashboard` / `health` 的导出常量表；新增状态时
  必须同时加入对应切片，否则测试不会自动发现（但加入切片后文档不同步会立即失败）。
- `AgentRow.last_reload_status` 的空值语义只在描述中说明，没有 JSON Schema 的
  `oneOf`/nullable 表达；客户端仍需容忍空字符串。
