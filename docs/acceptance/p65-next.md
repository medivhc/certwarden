# P65 验收：API 兜底错误与请求体上限契约闭环

- **分支**：`p65-next`（从 `origin/main` @ `ede1552` 新建，独立 worktree `/tmp/wt-w05`）。
- **验收日期**：2026-12-19。
- **结论**：**通过**。关闭 `docs/contract-audit.md` §6 R1 与 R3：路由器的 404/405 兜底
  改为统一 JSON `ErrorEnvelope`，请求体 1 MiB 上限在 OpenAPI 中显式声明并在读取前按
  `Content-Length` 提前拒绝。

## 1. 功能缺口

1. **R1 自动 405/404 未入契约**：`http.ServeMux` 对未知路径与错误方法返回
   `text/plain` 的 `404 page not found` / `Method Not Allowed`，与“所有错误响应使用
   `ErrorEnvelope`”的公开契约不一致；客户端按 JSON 解析会失败。
2. **R3 请求体大小未入契约**：`decodeJSON` 已有 1 MiB 上限，但 OpenAPI 未表达该约束，
   且请求声明了超限 `Content-Length` 时仍会先读取最多 1 MiB+1 字节才发现超限。

## 2. 实现

### 2.1 JSON 404/405 兜底

- `internal/api/routes.go`：`newMux` 返回 `jsonErrorMux`，用 `ServeMux.Handler` 判断
  匹配结果；匹配到路由的请求仍调用 `ServeMux.ServeHTTP`，保留 `r.PathValue` 与既有鉴权/
  指标/追踪包装。
- 未匹配时探测标准库兜底处理器（保留其 `Allow` 计算，包括 GET 对 HEAD 的语义）：
  - 405 → `writeError` 输出 405 `method_not_allowed`，message `method not allowed`，
    并回写 `Allow` 头；
  - 否则 404 `not_found`，message `not found`。
  - 两者均保持 `application/json; charset=utf-8`、`X-Content-Type-Options: nosniff` 与
    请求 `X-Request-ID` 回显。
- `pkg/protocol` 新增稳定错误码 `CodeMethodNotAllowed = "method_not_allowed"`；同步
  OpenAPI `APIError.code` 枚举、`protocolErrorCodes()`、协议错误码覆盖测试与
  `docs/DESIGN.md` 错误表/代码块。

### 2.2 请求体上限契约

- `internal/api/agent.go`：`decodeJSON` 在 Content-Type 校验前检查
  `r.ContentLength > maxJSONBody`，声明超限时直接返回 `request body is too large`，
  不读取请求体；未知长度/分块请求继续走 1 MiB+1 有界读取，超限同样拒绝（400
  `bad_request`，不新增 OpenAPI 未声明的状态码）。
- `docs/openapi.yaml`：全部 12 个带 `requestBody` 的操作声明
  `x-max-body-bytes: 1048576`，`info.description` 说明 404/405 JSON 兜底与 1 MiB 限制；
  无请求体操作不声明该扩展。OpenAPI 快照已按 `-update` 重新生成并复核。

## 3. 测试

新增测试：

- `TestRouterFallbackErrorsUseErrorEnvelope`（`internal/api/router_errors_test.go`）：
  admin/agent 未知路径返回 404 `not_found`，错误方法返回 405 `method_not_allowed` 且
  `Allow` 含正确方法；未鉴权 agent 端点先得到 405；断言 JSON 头、nosniff 与请求 ID 回显。
- `TestDecodeJSONEnforcesBodySizeLimit`（`internal/api/body_limit_test.go`）：恰好 1 MiB
  通过；超 1 字节与分块未知长度走有界读取拒绝；声明超限 `Content-Length` 时用会 panic
  的 Body 证明未发生读取。
- `TestOpenAPIBodyLimitContract`（`internal/api/openapi_body_limit_test.go`）：所有带
  `requestBody` 的操作 `x-max-body-bytes` 等于 `maxJSONBody`，无请求体操作不得声明。
- `TestP65NextContract`（`deploy/tests/p65_next_contract_test.go`）：锁定路由器兜底、
  错误码、OpenAPI 扩展、测试名、契约审计 R1/R3 口径与 CHANGELOG/清单/验收索引。

既有契约测试继续通过：`TestErrorCodeCoverage`、`TestOpenAPIComponentSchemasMatchGoTypes`、
`TestOpenAPIResponseContract`、`TestOpenAPIRouteContract` 与
`TestOpenAPIContractSnapshot`（快照已更新）。

## 4. 附带索引修复

`ede1552` 合并 `p64-par-ops` 时覆盖了 `RELEASE-CHECKLIST.md` 中刚加入的
`docs/acceptance/p64-next.md` 索引；本次恢复该条目并新增 `p65-next` 条目，确保
`make release-preflight` 的 acceptance-index 检查保持通过。

## 5. 边界与兼容性

- 已注册路由的请求路径不变；只是未知路径/错误方法的响应从纯文本变为 JSON
  `ErrorEnvelope`，状态码与 `Allow` 语义不变。
- 新增错误码为向后兼容的加法变更；`APIError.code` 枚举与协议唯一词表同步。
- 请求体超限仍返回 400 `bad_request`（保持既有行为与 OpenAPI 已声明响应码），只是
  增加了契约声明和声明长度时的提前拒绝。
- `docs/contract-audit.md` R6（无真实公网 ACME/DNS 契约测试）保持未变。

完整门禁（Go 1.26.12）：

```text
gofmt -l .
go build ./...
go vet ./...
go test ./... -count=1
make docs-consistency
```

结果：全部通过（`gofmt -l .` 无输出）。
