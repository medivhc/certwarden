# Certwarden OpenAPI 契约审计（W-42）

- **审计对象**：`docs/openapi.yaml`、`internal/api/routes.go`、`internal/api/{admin,agent,respond}.go`、`pkg/protocol`。
- **基线**：`origin/main` @ `ce53917`。
- **分支**：`w42-contract-audit`。
- **日期**：2026-12-13。
- **结论**：**通过**。26 条路径 / 29 个操作 / 47 个 component schema 全部有逐端点与逐
  字段契约断言；发现并修复 8 项文档或实现偏差，未发现需要修改路由面的缺口。p59 将四个
  预留 501 的管理端点（providers/domains/backup/verify）升级为真实契约；p60 新增四个
  只读管理端点（GET providers/domains/orders/{id}/certificates）并同步到本清单；
  p64 在解码层强制 `Content-Type: application/json`；p65 把路由器 404/405 兜底改为
  JSON `ErrorEnvelope` 并用 `x-max-body-bytes` 声明 1 MiB 请求体上限。残留风险见 §6。

## 1. 范围与方法

本次审计复用 p28 建立的双向路由契约，并在其上补充“逐端点响应/请求/媒体类型”
与“组件 schema ↔ Go 线上类型”两层断言，避免只核对路径而漏掉字段改名、必填项、
枚举、状态码或响应头漂移。

三层断言：

1. **路由契约**：`internal/api/openapi_test.go::TestOpenAPIRouteContract`
   - 路由表与 OpenAPI 双向一致：多写、少写、重复注册都会失败。
   - agent 鉴权端点必须同时声明 `agentBearer` 与 `agentHeader`；公开端点不得声明。
   - 路径参数必须声明且不得多余；`operationId` 唯一、summary 非空。
2. **操作契约**：`internal/api/openapi_test.go::TestOpenAPIResponseContract`
   - `openAPIContracts` 为每个操作锁定响应码集合、请求体 schema/是否必填/
     `application/json`、成功响应 code + media type + schema、响应头。
   - 所有非 2xx/3xx 响应必须是 `ErrorEnvelope`；唯一例外是 `/readyz` 503
     （返回 `Readiness`，便于探针读取每项检查）。
3. **组件 schema 契约**：`internal/api/openapi_schema_test.go`
   - 47 个 component schema 与 Go 类型一一映射；按 JSON tag 反射比对属性名、
     类型（string/boolean/integer/int64/array/object/date-time）、必填数组与枚举。
   - 请求 schema 必须声明 `additionalProperties: false`，与 `decodeJSON` 的
     `DisallowUnknownFields` 一致。
   - `APIError.code` 枚举直接由 `pkg/protocol` 常量生成断言，错误码词表只有一个来源。
4. **参数契约**：`internal/api/openapi_test.go::TestOpenAPIParameterContract`
   - 锁定 audit 的 `since/until/actor/action/target/limit`（含 1–1000/default 100）、
     证书列表的 `domain`、admin 证书列表的 `expiring`、bundle 的 `If-None-Match`。
   - bearer 端点要求 `agentBearer` 与 `agentHeader` 出现在同一个 security
     requirement 中（OpenAPI 的多个 requirement 是 OR，不能拆开写）。

复现：

```bash
go test ./internal/api -run 'OpenAPI' -count=1
go test ./pkg/protocol -count=1
go build ./... && go vet ./... && go test ./...
```

## 2. 端点清单

`Auth` 列：`socket` = 仅本地 admin Unix socket；`bearer` = access token +
`X-CW-Agent` + CW1 请求签名；`public` = 无需 token。

### 2.1 Admin API（仅本地 socket）

| Method | Path | Auth | 请求 schema | 成功 | 状态码 |
|---|---|---|---|---|---|
| GET | `/v1/admin/status` | socket | — | 200 `AdminStatus` | 200, 500 |
| GET | `/v1/admin/agents` | socket | — | 200 `AgentList` | 200, 500 |
| POST | `/v1/admin/agents` | socket | `CreateAgentRequest` | 201 `CreateAgentResponse` | 201, 400, 409, 500, 503 |
| GET | `/v1/admin/audit` | socket | — | 200 `AuditList` | 200, 400, 500, 503 |
| GET | `/v1/admin/providers` | socket | — | 200 `DNSProviderList` | 200, 500, 503 |
| POST | `/v1/admin/providers` | socket | `CreateDNSProviderRequest` | 200 `DNSProviderResponse` | 200, 400, 500, 503 |
| GET | `/v1/admin/domains` | socket | — | 200 `DomainList` | 200, 500, 503 |
| POST | `/v1/admin/domains` | socket | `CreateDomainRequest` | 200 `DomainResponse` | 200, 400, 500, 503 |
| POST | `/v1/admin/agents/{id}/grants` | socket | `GrantsRequest` | 200 `GrantsResponse` | 200, 400, 404, 500 |
| POST | `/v1/admin/agents/{id}/revoke` | socket | — | 204 | 204, 404, 500 |
| POST | `/v1/admin/orders` | socket | `CreateOrderRequest` | 202 `OrderAccepted` | 202, 400, 409, 503 |
| GET | `/v1/admin/orders/{id}` | socket | — | 200 `AdminOrder` | 200, 404, 500, 503 |
| POST | `/v1/admin/orders/{id}/continue` | socket | `ContinueOrderRequest`（可选） | 204 | 204, 400, 409, 503 |
| GET | `/v1/admin/certificates` | socket | — | 200 `AdminCertificateList` | 200, 400, 500, 503 |
| POST | `/v1/admin/certificates/{id}/renew` | socket | — | 202 `RenewAccepted` | 202, 404, 409, 503 |
| POST | `/v1/admin/certificates/{id}/revoke` | socket | `RevokeCertificateRequest`（可选） | 204 | 204, 400, 404, 500, 502, 503 |
| POST | `/v1/admin/dashboard/publish` | socket | — | 200 `Snapshot` | 200, 500, 503 |
| POST | `/v1/admin/backup` | socket | — | 200 `BackupResponse` | 200, 500, 503 |
| POST | `/v1/admin/verify` | socket | `VerifyRequest`（可选） | 200 `VerifyReport` | 200, 400, 503 |

### 2.2 Agent API（网络监听）

| Method | Path | Auth | 请求 schema | 成功 | 状态码 |
|---|---|---|---|---|---|
| POST | `/v1/agent/enroll` | public | `EnrollRequest` | 201 `EnrollResponse` | 201, 400, 401, 500, 503 |
| POST | `/v1/agent/token/refresh` | public | `RefreshRequest` | 200 `RefreshResponse` | 200, 400, 401, 500, 503 |
| GET | `/v1/agent/certificates` | bearer | — | 200 `CertificateList` | 200, 400, 401, 403, 500, 503 |
| GET | `/v1/agent/certificates/{certID}` | bearer | — | 200 `CertificateMeta` | 200, 400, 401, 403, 404, 500, 503 |
| GET | `/v1/agent/certificates/{certID}/bundle` | bearer | — | 200 `Bundle`（`ETag`/`X-CW-Fingerprint`；304 带 `ETag`） | 200, 304, 400, 401, 403, 404, 410, 500, 503 |
| POST | `/v1/agent/reports` | bearer | `AgentReport` | 204 | 204, 400, 401, 403, 404, 410, 500, 503 |
| POST | `/v1/agent/certificates/{certID}/renew-request` | bearer | `RenewRequest`（可选） | 202 `RenewalResponse` | 202, 400, 401, 403, 404, 410, 429, 500, 503 |

### 2.3 系统端点

| Method | Path | Auth | 成功 | 状态码 |
|---|---|---|---|---|
| GET | `/healthz` | public | 200 `text/plain`（`ok\n`） | 200 |
| GET | `/readyz` | public | 200 `Readiness` | 200, 503 |
| GET | `/metrics` | public | 200 `text/plain` Prometheus exposition | 200 |

## 3. 组件 schema 断言

47 个 schema 全部映射到实际序列化它们的 Go 类型：

- 错误：`ErrorEnvelope` → `errorEnvelope`，`APIError` → `protocol.APIError`。
- Admin：`AdminStatus`、`AgentList`/`AdminAgent`、`AuditList`/`AuditEntry`、
  `CreateAgentRequest`/`CreateAgentResponse`、`GrantsRequest`/`GrantsResponse`、
  `CreateDNSProviderRequest`/`DNSProviderResponse`/`DNSProviderList`、
  `CreateDomainRequest`/`DomainResponse`/`DomainList`、
  `BackupResponse`、`VerifyRequest`/`VerifyReport`/`CertificateResult`、
  `CreateOrderRequest`/`OrderAccepted`、`AdminOrder`、`ContinueOrderRequest`、
  `AdminCertificate`/`AdminCertificateList`、`RenewAccepted`、`RevokeCertificateRequest`。
- Agent：`EnrollRequest`/`EnrollResponse`、`RefreshRequest`/`RefreshResponse`、
  `CertificateMeta`/`CertificateList`、`Bundle`、`AgentReport`、`RenewRequest`/
  `RenewalResponse`。
- Dashboard：`Snapshot`/`Summary`、`CertRow`/`AgentCertStatus`/`AgentRow`、`Renewal`。
- 系统：`Readiness`、`HealthCheckResult`。

断言内容：

- 属性集合与 Go JSON tag 集合完全相等（多写/少写都失败）。
- 类型一致；`time.Time` 必须是 `string` + `format: date-time`；`int64` 必须是
  `format: int64`；数组元素递归核对。
- `required` 数组逐 schema 显式锁定；请求 schema 可比 Go 类型更宽松（零值可省略）。
- 封闭枚举逐项锁定；响应/请求枚举从 `model`、`protocol`、`dashboard`、`health` 的 Go
  常量派生，新增状态必须同步契约与测试。
- 所有响应（成功与错误、直接与嵌套）遍历校验：文档枚举必须能追溯到代码常量，响应里
  新增未登记的枚举会失败。
- 请求 schema `additionalProperties: false`。

## 4. 发现与修复

### D1（已修复）鉴权 GET 端点漏记 400

`AgentAPI.authenticate` 对所有 bearer 端点读取并缓存请求体：读取失败或超过
1 MiB 时返回 400。此前三个 GET 端点（证书列表、证书详情、bundle）只声明了
401/403，客户端按契约生成代码时不会处理 400。

修复：`docs/openapi.yaml` 为三个端点补 `400 BadRequest`，并同步
`openAPIContracts`。

### D2（已修复）`/healthz` 声明的 `text/plain` 实际未发送

处理器先 `WriteHeader` 后 `Write`，Go 的 `net/http` 只在首次写响应时自动嗅探
Content-Type；显式 `WriteHeader` 会跳过嗅探，实测响应没有 `Content-Type`。
契约却声明 `text/plain`。

修复：`Healthz` 显式设置 `Content-Type: text/plain; charset=utf-8` 与
`X-Content-Type-Options: nosniff`；新增
`TestHealthzContentTypeMatchesContract` 回归测试。

### D3（已修复）bundle 304 未声明 `ETag`

`GetBundle` 在 `distribution.ErrNotModified` 分支返回 304 并设置 `ETag`，
OpenAPI 的 304 响应没有任何 header 声明。

修复：304 增加 `ETag` header；操作契约按响应码锁定 header 集合。

### D4（已修复）500 响应使用 `bad_request` 错误码

`writeServiceError` 的默认分支返回 500，但错误码是 `bad_request`，会让客户端
误以为是请求体问题。协议词表原本没有内部错误码。

修复：

- `pkg/protocol` 新增 `CodeInternal = "internal_error"`。
- `writeServiceError` 默认分支改用 `internal_error`。
- OpenAPI `APIError.code` 枚举、`pkg/protocol` 错误码覆盖测试、
  `docs/DESIGN.md` 同步。
- 新增 `TestWriteServiceErrorInternalUsesInternalCode`。

### D5（已修复）请求体拒绝未知字段但契约未声明

`decodeJSON` 使用 `DisallowUnknownFields`，所有 JSON 请求体都会拒绝未声明字段；
OpenAPI 默认 `additionalProperties: true`，契约比实现宽松。

修复：12 个请求 schema（`CreateAgentRequest`、`GrantsRequest`、
`CreateDNSProviderRequest`、`CreateDomainRequest`、`CreateOrderRequest`、
`ContinueOrderRequest`、`RevokeCertificateRequest`、`VerifyRequest`、`EnrollRequest`、
`RefreshRequest`、`AgentReport`、`RenewRequest`）补
`additionalProperties: false`，并由 schema 测试强制。

### D6（已修复）`docs/DESIGN.md` 错误表与实现漂移

设计文档仍列出未使用的 `invalid_token_format`、`already_current`，把
`certificate_invalid` 标成 422（实现/契约是 410），且没有 500 行。

修复：错误表按 `writeServiceError` 与 OpenAPI 实际映射重写；明确
`ca_unavailable`/`dns_unavailable` 为预留 code。

### D7（已修复）三个响应状态字段缺少枚举

`OrderAccepted.status`、`RenewAccepted.status`、`RenewalResponse.status` 在模型
中是封闭状态机，但 OpenAPI 只写 `type: string`。

修复：补充 order/renewal 状态枚举；同时为 `OrderAccepted.challenge_type` 与
`trigger` 补上与请求一致、且与处理器分支一致的枚举。

### D8（已修复）`/readyz` 503 易被误读为 `ErrorEnvelope`

503 响应体实际是 `Readiness`，与 `ErrorEnvelope` 不同。契约测试已把它列为唯一
非 envelope 的非 2xx 响应，但描述没有提醒客户端。

修复：OpenAPI 503 描述明确“body is a `Readiness` document, not an
`ErrorEnvelope`”。

### D9（已修复）看板响应的 reload 状态缺少枚举

`AgentCertStatus.reload_status` 是 `Snapshot` 响应的一部分，取值只可能是
`ok` / `failed` / `skipped` / `pending`（由 `distribution.RecordReport` 校验），但
OpenAPI 只写 `type: string`。`AgentRow.last_reload_status` 在 agent 首次上报前为空，
因此保留自由字符串，并在描述中说明空值语义。

修复：补充 `AgentCertStatus.reload_status` 枚举；枚举期望改为从
`model` / `protocol` / `dashboard` / `health` 的 Go 常量派生，并新增
`TestOpenAPIResponseEnumCoverage` 遍历所有响应（成功与错误、直接与嵌套），要求每个
响应枚举都有代码来源。新增状态常量或修改文档枚举都会让测试失败。

## 5. 负向验证

为确认断言不是“永远通过”，临时制造漂移后运行测试，均按预期失败并恢复：

| 临时改动 | 失败断言 |
|---|---|
| bundle 删除 400 | `TestOpenAPIResponseContract` 报响应集合不一致 |
| `Bundle.digest_sha256` 改名为 `digest` | schema 测试报多字段/少字段/required 缺属性 |
| 删除 `Healthz` 的 Content-Type | `TestHealthzContentTypeMatchesContract` 报 `Content-Type = ""` |
| 请求 schema 增加未映射属性 | schema 测试报 documented property has no Go field |

## 6. 残留风险

- **R1（p65 已修复）自动 405/404 未入契约**：`newMux` 现在用 `jsonErrorMux` 包装
  `http.ServeMux`；未匹配路径与错误方法不再回退到标准库纯文本，而是返回统一
  `ErrorEnvelope`：404 `not_found: not found`、405 `method_not_allowed: method not
  allowed`，并保留标准库计算的 `Allow` 头与请求 `X-Request-ID` 回显。匹配到路由的请求
  仍走 `ServeMux.ServeHTTP`，路径参数与鉴权行为不变。OpenAPI `info.description` 与
  `APIError.code` 枚举补充 `method_not_allowed`，`TestRouterFallbackErrorsUseErrorEnvelope`
  覆盖 admin/agent 两侧未知路径与错误方法（含未鉴权 agent 端点先得 405）。
- **R2（p61 已修复）预留错误码未发射**：`ca_unavailable`/`dns_unavailable` 现在由
  `writeServiceError` 映射 `acme.ErrCAUnavailable` 与 `dns.ErrProviderNotFound`（支持
  `errors.Is` 包装链），并由 admin 订单创建/继续、续期、吊销处理器在返回 503 时复用；
  `TestWriteServiceErrorMapsUpstreamAvailability` 与
  `TestAdminCreateAndContinueOrderMapUpstreamErrors` / `TestAdminRenewAndRevokeMapUpstreamErrors`
  锁定状态码与 code。503 仍同时用于未配置子系统。
- **R3（p65 已修复）请求体大小未入契约**：OpenAPI 所有带 `requestBody` 的 12 个操作
  现在显式声明 `x-max-body-bytes: 1048576`，与 `internal/api.maxJSONBody` 一致；
  `decodeJSON` 在读取前先按 `Content-Length` 拒绝超限请求，未知长度/分块请求仍走
  1 MiB+1 有界读取，超限返回 400 `bad_request: request body is too large` 且不读入内存。
  `TestOpenAPIBodyLimitContract` 锁定扩展值与无请求体操作不得声明该扩展；
  `TestDecodeJSONEnforcesBodySizeLimit` 覆盖恰好 1 MiB、超 1 字节、分块与声明
  Content-Length 提前拒绝。
- **R4（p64 已修复）请求 Content-Type 强制**：`decodeJSON` 在读取/解码请求体前用
  `mime.ParseMediaType` 校验 `Content-Type`，要求媒体类型为 `application/json`（允许
  `charset` 等参数，媒体类型大小写不敏感）；缺失、`text/plain`、
  `application/x-www-form-urlencoded` 或畸形头均返回 400 `bad_request:
  Content-Type must be application/json`，且不消费业务状态。无请求体的可选空体 POST
  （订单继续/取消、证书吊销、verify、agent 续期请求）保持可用。`TestDecodeJSONRequiresJSONContentType`、
  `TestJSONEndpointsRejectNonJSONContentType` 与 `TestAgentEnrollRejectsNonJSONContentType`
  锁定通过路径、拒绝路径与 enroll token 不被失败请求消耗。
- **R5（p63 已修复）`AgentReport` 服务端校验缺失**：schema 要求的字段现在由
  `distribution.RecordReport` 强制校验——空/空白 `fingerprint_sha256` 与非零
  `installed_at` 缺失返回 400 `bad_request`（不再默认当前时间）；`version` 必须命中
  该证书已存版本，且规范化（trim + 小写）后的指纹必须与该版本指纹一致，否则 400 且
  不写入报告/不更新 agent last_seen。`TestAgentReportRequiresContractFieldsAndVersionFingerprintMatch`
  覆盖字段缺失、未知版本、指纹不匹配、非法版本/状态与合法上报落库。
- **R6 无真实 ACME/DNS 契约测试**：本次为静态契约 + 单元/集成测试审计，未启动
  真实 CA 验证所有 4xx/5xx 上游路径。

## 7. 结论

OpenAPI 的 26 条路径、29 个操作、47 个 schema 均已建立逐端点与逐字段断言；
本次修复的 8 项偏差都带有回归测试或负向验证。`go build ./...`、`go vet ./...`、
`go test ./...` 全绿，可作为 W-42 的契约基线。
