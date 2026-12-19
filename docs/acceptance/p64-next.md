# P64 验收：JSON 请求 Content-Type 契约强制

- **分支**：`p64-next`（从 `origin/main` @ `87d9592` 新建）。
- **验收日期**：2026-12-19。
- **结论**：**通过**。关闭 `docs/contract-audit.md` §6 R4：所有携带 JSON 请求体的 API
  端点现在强制 `Content-Type: application/json`，缺失或错误的媒体类型不再被宽松解码。

## 1. 功能缺口

`contract-audit.md` R4 记录：OpenAPI 为请求体声明了 `application/json`，但 API 的
`decodeJSON` 只按 JSON 解码，完全不检查 `Content-Type`。因此 `text/plain`、表单类型、
甚至缺失头的请求都能写入管理面/分发面状态；跨站表单类请求也缺少内容类型边界。

## 2. 实现

`internal/api/agent.go` 的 `decodeJSON` 在读取请求体前校验头：

- 使用 `mime.ParseMediaType` 解析 `Content-Type`，要求媒体类型等于 `application/json`；
  `application/json; charset=utf-8` 与媒体类型大小写差异被接受。
- 缺失 `Content-Type`、`text/plain`、`application/x-www-form-urlencoded`、
  `application/jsonx` 或畸形参数均返回错误 `Content-Type must be application/json`；
  各处理器沿用既有映射返回 `400 bad_request`（属于 OpenAPI 已声明响应码，不新增 415）。
- 校验发生在读取/解码请求体之前，所有需要 JSON 的 admin/agent 端点统一生效；被拒请求
  不会写入业务状态，失败的 enroll 请求也不会消费一次性 enroll token。
- 无请求体的可选空体 POST（订单继续/取消、证书吊销、`verify`、agent 续期请求）仍按
  `ContentLength == 0` 跳过解码，保持原行为。
- 官方客户端 `internal/agent/client.go` 与 `internal/adminclient/client.go` 本来就在有
  请求体时发送 `Content-Type: application/json`，无需改动。

## 3. 测试

新增测试：

- `TestDecodeJSONRequiresJSONContentType`（`internal/api/content_type_test.go`）：
  `application/json`、带 `charset` 与大小写差异被接受；缺失、`text/plain`、表单类型、
  相似类型与畸形头被拒绝并返回稳定错误信息。
- `TestJSONEndpointsRejectNonJSONContentType`（`internal/api/content_type_test.go`）：
  经真实 admin 路由验证创建订单遇到缺失/非 JSON 头返回 400 `bad_request` 且不触达
  order manager；带请求体的 continue、verify 同样拒绝；可选空体 continue 仍返回 204；
  `application/json; charset=utf-8` 正常返回 202。
- `TestAgentEnrollRejectsNonJSONContentType`（`internal/integration/content_type_test.go`）：
  真实 HTTP 服务上缺失/`text/plain`/表单类型的 enroll 请求均返回 400 且不消耗 enroll
  token，随后以 `application/json; charset=utf-8` 注册成功（201）。
- `TestP64NextContract`（`deploy/tests/p64_next_contract_test.go`）：锁定 `decodeJSON`
  的媒体类型校验、测试名存在、R4 已修复口径、`docs/DESIGN.md` 与 CHANGELOG/验收索引。

既有 API 测试中直接构造 JSON 请求但未设置 `Content-Type` 的调用已补齐头，覆盖管理订单、
审计发射、body 限制与 enroll 指标等用例。

完整门禁（Go 1.26.12）：

```text
gofmt -l .
go build ./...
go vet ./...
go test ./... -count=1
make docs-consistency
```

结果：全部通过（`gofmt -l .` 无输出）。

## 4. 附带索引修复

`87d9592` 合并时为清单写入了 `p63-par-ops` 条目，意外覆盖了 `9d2419b` 刚加入的
`p63-next` 验收索引，会让 `make release-preflight` 的 `acceptance-index` 检查失败。
本次在 `RELEASE-CHECKLIST.md` 恢复 `docs/acceptance/p63-next.md` 条目，并同时加入
`docs/acceptance/p64-next.md` 条目。

## 5. 边界与兼容性

- 官方 server CLI、agent 与既有测试请求都发送 `application/json`，不受破坏性影响。
- 仍接受 `application/json; charset=utf-8` 等参数形式；不接受 `application/*+json`，
  因为 OpenAPI 对各请求体只声明了 `application/json`。
- 空体可选 POST 不要求头；一旦携带请求体就必须是合法 JSON 内容类型。
- `docs/contract-audit.md` R3（请求体大小未入 OpenAPI 普通 object schema）与 R6（无真实
  ACME/DNS 契约测试）保持未变。
