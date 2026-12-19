# P60 验收：管理命令行与只读 admin API

- **分支**：`p60-admin-cli`
- **基线**：`origin/main` @ `b3d4fa6`（p60-par-release-index）
- **结论**：实现此前预留的七个 `warden-server` 管理命令，并补齐其依赖的四个只读 admin
  端点、Unix socket 客户端、OpenAPI 契约、文档与测试；不改动 `main`。

## 1. 交付范围

### 1.1 管理 CLI

- `warden-server keys list` / `keys rotate-token`：直接读取 `<data_dir>/token-signing/`，
  校验并列出签名密钥；轮换时原子写入新的 `0600` key，保留旧 key 供 token 验签，并提示
  需要重启 `serve` 才用于签发；不输出私钥。
- `warden-server dns list|add`、`domain list|add`、`agent list|create|grants|revoke`、
  `issue`、`order show|continue`、`cert list|renew|revoke`：通过新增的
  `internal/adminclient` 调用本地 admin Unix socket。
- 所有 socket 命令统一支持 `--socket PATH`（默认 `$CERTWARDEN_ADMIN_SOCKET` 或
  `/var/lib/certwarden/admin.sock`）、`--actor NAME`（写入 `X-Admin-Actor`）与 `--json`
  （stdout 仅输出一个 JSON 文档）；错误附带 `hint:` 并返回正确退出码。
- `help` 与根帮助新增 Management 分组；删除 `reservedServerCommands` 与
  `reserved command (not implemented)` 帮助文案。

### 1.2 只读 admin API 与 OpenAPI

在 `internal/api/admin.go`、`internal/api/routes.go` 新增并在 `docs/openapi.yaml` 发布：

- `GET /v1/admin/providers`（`DNSProviderList`）：需要 master key 解密配置但仅返回
  name/kind/zone/timeout/时间戳，不泄露凭据；空数组不序列化为 `null`。
- `GET /v1/admin/domains`（`DomainList`）：name/zone/dns_provider/notes/created_at。
- `GET /v1/admin/orders/{id}`（`AdminOrder`）：状态、错误、尝试次数、trigger、names；
  不存在返回 404。
- `GET /v1/admin/certificates`（`AdminCertificateList`）：只返回证书元数据，不含 PEM/私钥；
  `?expiring=30d|720h` 接受 Go duration 或 `Nd`，只返回未吊销且到期时间不晚于窗口截止点的
  证书；非法/非正窗口返回 400。

新增 Go wire 类型与 schema 映射/required/enum 断言，并更新 `testdata/openapi.snapshot.json`。

### 1.3 文档

- `docs/contract-audit.md`：同步 26 条路径 / 29 个操作 / 47 个 schema 与新增只读端点。
- `docs/CLI.md`：命令状态表、环境变量、§10.4 端点表与新增 §10.5 管理 CLI。
- `docs/DESIGN.md`：admin API 表与附录 A 命令草案对齐实际参数。
- `docs/DEPLOY.md`：移除“管理命令尚未实现”的过期说明。
- `CHANGELOG.md`：记录本分支条目并链接本验收报告。

## 2. 验证与测试证据

定向测试：

- CLI 与 help：`TestAdminCLIDNSAndDomainCommands`、`TestAdminCLIAgentCommands`、
  `TestAdminCLIIssueOrderAndCertCommands`、`TestAdminCLIValidationAndErrors`、
  `TestAdminCLIHumanOutput`、`TestKeysCommandsListAndRotate`、
  `TestManagementCommandHelpIsImplemented`。
- admin client：`TestClientGetPostAndActorHeader`、`TestClientDecodesAPIError`、
  `TestClientNoContentAndBadJSON`、`TestClientDefaultsAndMissingSocket`。
- 密钥环：`TestListSigningKeysMissingDirectoryIsEmpty`、`TestListSigningKeysRequiresDir`、
  `TestRotateSigningKeyKeepsOldKeysAndActivatesNew`、
  `TestRotateSigningKeyAvoidsSameTimestampTie`。
- admin API：`TestAdminListProvidersAndDomains`、
  `TestAdminListProvidersAndDomainsEmptyArrays`、`TestAdminGetOrder`、
  `TestAdminListCertificatesExpiringFilter`。
- OpenAPI/契约：`TestOpenAPIComponentSchemasMatchGoTypes`、`TestOpenAPIRouteContract`、
  `TestOpenAPIResponseContract`、`TestOpenAPIParameterContract`、
  `TestOpenAPIContractSnapshot`、`TestP60AdminCLIContract`、
  `TestP59AdminControlPlaneContract`、`TestQuickstartCommandsAndFlagsExist`。

完整门禁（Go 1.26.12）：

```text
gofmt -l .
go build ./...
go vet ./...
go test ./... -count=1
make docs-consistency
```

结果：上述命令均通过（`gofmt -l .` 无输出）。

## 3. 残留风险与边界

- `keys rotate-token` 只轮换 token 签名密钥，不重新加密证书私钥；新 key 在 `serve` 重启
  后才用于签发，旧 key 继续保留验签。
- `GET /v1/admin/providers` 需要服务端 master key 才能验证存储配置；未配置时返回 503。
- `GET /v1/admin/certificates?expiring=` 包含已过期但未吊销的证书，便于巡检发现漏续期。
- 手动 DNS 暂停/继续流程沿用既有 `awaiting_dns` 订单状态；CLI 只调用
  `/v1/admin/orders/{id}/continue` 或 `--cancel`，不新增后台状态机。
- 远程管理仍需通过 SSH 隧道访问本地 Unix socket，不开放公网 admin 端口。
