# P61 验收：上游 CA/DNS 可用性错误码闭环

- **分支**：`p61-next`（从 `origin/main` @ `2ce96c0` 新建）。
- **验收日期**：2026-12-19。
- **结论**：**通过**。补齐 `docs/contract-audit.md` R2：API 现在会真实发射
  `ca_unavailable` / `dns_unavailable` 两个 503 错误码，而不是只把它们留在词表中。

## 1. 功能缺口

`contract-audit.md` §6 R2 记录：`ca_unavailable`/`dns_unavailable` 已在协议词表和 OpenAPI
schema 中，但 `writeServiceError` 没有映射任何 ACME/DNS 上游错误，503 实际上只用于“子系统未
配置”。因此管理 CLI/API 调用方在 CA 熔断或 DNS provider 缺失时只能收到笼统的 500/409/502，
无法按契约区分“稍后重试上游”和“请求本身有误”。

## 2. 实现

- `internal/api/respond.go`
  - `writeServiceError` 新增（使用 `errors.Is`，支持包装链）：
    - `acme.ErrCAUnavailable` → `503` + `ca_unavailable`，消息
      `certificate authority is temporarily unavailable`；
    - `dns.ErrProviderNotFound` → `503` + `dns_unavailable`，消息
      `DNS provider is not configured`。
  - 新增 `isUpstreamUnavailable` 供处理器在通用 500/409/502 兜底前分流，且不把内部错误
    文本暴露给客户端。
- `internal/api/admin.go`
  - `POST /v1/admin/orders`：订单管理器返回上游可用性错误时返回 503 对应 code；
  - `POST /v1/admin/orders/{id}/continue`：同上，而不是 500；
  - `POST /v1/admin/certificates/{id}/renew`：调度返回上游错误时返回 503，而不是 409；
  - `POST /v1/admin/certificates/{id}/revoke`：CA 暂时不可用时返回 503 `ca_unavailable`，
    其他 CA 拒绝仍保持 502。
- 其他调用 `writeServiceError` 的入口（包括 agent API）自动获得同一映射。

## 3. 测试

新增测试：

- `TestWriteServiceErrorMapsUpstreamAvailability`：包装后的 CA/DNS 错误分别得到 503 与
  对应 code；普通错误仍为 500 `internal_error`。
- `TestAdminCreateAndContinueOrderMapUpstreamErrors`：订单创建与继续对 CA/DNS 上游错误
  返回 503 + 对应 code。
- `TestAdminRenewAndRevokeMapUpstreamErrors`：续期调度对 DNS 错误返回 503 `dns_unavailable`；
  吊销对 CA 熔断返回 503 `ca_unavailable`。
- `TestP61NextContract`：锁定映射代码、文档口径与验收引用。

既有回归：`TestWriteServiceErrorInternalUsesInternalCode`、
`TestAdminRevokeCertificateWritesAuditEntry`、`TestOpenAPIResponseContract`、
`TestQuickstartCommandsAndFlagsExist`。

完整门禁（Go 1.26.12）：

```text
gofmt -l .
go build ./...
go vet ./...
go test ./... -count=1
make docs-consistency
```

结果：全部通过（`gofmt -l .` 无输出）。

## 4. 兼容性

- 仅改变错误路径的状态码/code：之前返回 500/409/502 的上游可用性错误现在按 OpenAPI 已有
  503 `ServiceUnavailable` 响应返回对应 code；成功路径、请求 schema、审计动作不变。
- `dns_unavailable` 目前覆盖“DNS provider 未配置/不可解析”；具体 Cloudflare/RFC2136 网络
  超时仍由工单的通用错误路径与日志记录，后续如有需要可继续扩充 sentinel 映射。
