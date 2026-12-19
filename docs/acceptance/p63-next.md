# P63 验收：agent 上报契约服务端校验

- **分支**：`p63-next`（从 `origin/main` @ `5c91cfb` 新建）。
- **验收日期**：2026-12-19。
- **结论**：**通过**。关闭 `docs/contract-audit.md` §6 R5：`POST /v1/agent/reports`
  现在真正执行 OpenAPI `AgentReport` 的必填与一致性校验，非法上报不会静默落库。

## 1. 功能缺口

`contract-audit.md` R5 记录：schema 要求 `fingerprint_sha256` 与 `installed_at`，但
`distribution.RecordReport` 对缺失 `installed_at` 默认填入当前时间，也不校验
`fingerprint_sha256` 非空。更严重的是，服务端此前对 `version`/指纹完全信任：agent 可以
上报任意非空指纹或根本不存在的版本号，报告表会照单全收，仪表盘与审计随后把伪造的安装
结果当成事实。契约测试只验证了 schema 与 Go 字段对齐，没有验证运行期拒绝路径。

## 2. 实现

`internal/distribution/service.go` 的 `RecordReport`：

- 必填与枚举校验全部在授权/写入前完成：
  - `certificate_id` 非空；
  - `reload_status ∈ {ok, failed, skipped, pending}`；
  - `version > 0`（错误信息沿用既有 `version must be positive`）；
  - `fingerprint_sha256` 去除首尾空白后非空，否则 `400 bad_request:
    fingerprint_sha256 is required`；
  - `installed_at` 非零，否则 `400 bad_request: installed_at is required`（移除原先的
    “缺失即当前时间”宽容逻辑）。
- 授权检查通过后，通过 `store.ListVersions` 查找上报的 `version`：
  - 找不到该版本 → `400 bad_request: certificate version N is unknown`；
  - 找到但规范化（trim + 小写）后的指纹与该版本 `FingerprintSHA256` 不一致 →
    `400 bad_request: fingerprint_sha256 does not match certificate version N`；
  - 大小写差异或首尾空白被规范化接受，落库统一为小写指纹。
- 所有校验失败都发生在 `store.RecordReport` / `store.TouchAgent` 之前，因此不会产生
  报告记录，也不会推进 agent 的 `last_seen_at`。
- `POST /v1/agent/reports` 的 HTTP 映射沿用 `writeServiceError` 的 `ErrBadRequest` →
  `400 bad_request`，成功仍返回 `204`；agent 客户端（`runner.go`）本来就会发送
  bundle 的 version/fingerprint 与 `installed_at`，无需变更。

## 3. 测试

新增测试：

- `TestAgentReportRequiresContractFieldsAndVersionFingerprintMatch`
  （`internal/integration/agent_report_validation_test.go`）：
  - 服务层与 HTTP 层（经真实 agent 客户端签名请求）同时拒绝空白指纹、缺失
    `installed_at`、未知版本、指纹不匹配、非正版本、非法 `reload_status`，HTTP 均为
    `400 bad_request`；
  - 所有被拒请求后 `ListReports` 为空，确认没有落库；
  - 携带首尾空白指纹的合法上报成功（`204`），存储的指纹被规范化为小写、`installed_at`
    与请求完全一致。
- 既有 `TestDistributionEnrollListFetchReportAndRevoke` 与
  `TestAgentRunnerInstallsAndReports` 更新为按契约发送 `installed_at`，继续覆盖端到端
  上报与安装路径。
- `TestP63NextContract`（`deploy/tests/p63_next_contract_test.go`）锁定校验代码、
  `docs/contract-audit.md` R5 已修复口径、`docs/DESIGN.md` 说明、`CHANGELOG.md` 索引
  以及验收报告中引用的测试名均真实存在。

既有回归：`TestOpenAPIResponseContract`、`TestQuickstartCommandsAndFlagsExist`、
`TestP59EveryAcceptanceReportIndexedInChangelog`。

完整门禁（Go 1.26.12）：

```text
gofmt -l .
go build ./...
go vet ./...
go test ./... -count=1
make docs-consistency
```

结果：全部通过（`gofmt -l .` 无输出）。

## 4. 附带门禁修复

全量 `go test ./... -count=1` 暴露两处合并后遗留的测试/索引问题，均已修复：

- `TestP61AlertThresholdDrill` 在规则文件子测试里通过 `runCheckUI` 调用真实
  `time.Now()`，却用固定日期 `2026-12-19 12:00 UTC` 播种边界证书；只要运行时间晚于
  该时刻一分钟，30d/7d 边界证书就会落入相邻档，测试必然失败。为 `runCheckUI` 增加
  可选时钟入口 `runCheckUIAt`（生产路径仍传 `nil` 使用 `time.Now`），演练子测试注入
  固定时钟，边界断言全天确定。
- `RELEASE-CHECKLIST.md` 补上已合并的 `docs/acceptance/p61-next.md` 与本次
  `docs/acceptance/p63-next.md` 条目，修复 `make release-preflight` 的
  acceptance-index 全量索引检查（`TestP62ReleasePreflightRuns`）。

## 5. 边界与兼容性

- 现有官方 agent（`internal/agent/runner.go`）始终发送 `certificate_id`、正数 `version`、
  bundle 指纹与 `installed_at`，因此不受破坏性影响；仅第三方或手工构造的缺字段/伪造
  上报会被拒绝。
- 若证书版本被运维手工清理，旧版本上报将返回 400 并提示未知版本，agent 下一次拉取会
  按当前版本重新安装并上报；不会产生错误的安装记录。
- 旧 `installed_at`（历史时间）仍被接受，只要求非零；时间未来偏移校验不在本工作包范围。
- `docs/contract-audit.md` R4（Content-Type 未强制）与 R6（无真实 ACME/DNS 契约测试）
  保持未变。
