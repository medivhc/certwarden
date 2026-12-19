# P59 验收：管理面控制平面（providers / domains / backup / verify）

- **验收对象**：`POST /v1/admin/providers`、`POST /v1/admin/domains`、
  `POST /v1/admin/backup`、`POST /v1/admin/verify`，以及 `store.Store`/`SQLiteStore` 的
  provider/domain 持久化、`MasterKey` 配置加解密与 `serve` 启动注册。
- **对应工作包**：W-12 / W-42 管理面控制平面；补齐 `docs/openapi.yaml` 中四个曾返回
  `501` 的预留端点。
- **分支**：`p59-admin-control-plane`（从 `origin/main` @ `3944855` 新建）。
- **验收日期**：2026-12-19。
- **结论**：**通过**。四个预留管理端点均升级为真实实现；OpenAPI、契约测试、CLI 文档、
  设计文档与验收审计同步。全量 `gofmt` / `go build` / `go vet` / `go test` 与
  `make docs-consistency` 通过。

## 1. 目标与实现

| 端点 | 实现 |
|---|---|
| `POST /v1/admin/providers` | `AddDNSProvider` 严格解码 `CreateDNSProviderRequest`（与 `dns.ManagedConfig` 同字段），规范化 provider `name`/`kind`，构造 provider 验证必需凭据与选项；`MasterKey.EncryptConfig(name, kind, plaintext)` 使用 AES-GCM，格式 `CC1.<key_id>.<nonce>.<ciphertext>`，AAD 为 `certwarden:v1:dns-provider:<name>:<kind>:config`；`UpsertDNSProvider` 保留原 `created_at` 并更新 `updated_at`；若已接线 `DNSFactory` 则立即 `Register` 刷新 live provider；响应只含 `name/kind/zone/timeout/created_at/updated_at`，不回显任何凭据；写入审计 `provider.upsert` |
| `POST /v1/admin/domains` | `AddDomain` 用 `certutil.NormalizeNames` 规范化域名与 zone（空 zone 默认为域名本身），拒绝通配符 zone 与不在 zone 内的名称；要求 `dns_provider` 已在库中存在；`UpsertDomain` 保留 `created_at` 并更新 provider/zone/notes；响应 `DomainResponse`；写入审计 `domain.upsert` |
| `POST /v1/admin/backup` | `Backup` 无请求体；依赖 `DataDir` 与 `backup.Snapshotter`（缺失返回 `503`），写入 `backup_dir`（默认 `<data_dir>/backups`）；复用 `backup.Create` 生成一致性快照与 `certs` 等数据，不包含 `master.key` 与 live `certwarden.db`；同一秒内重复调用以 `-1` 后缀避免覆盖；返回 `BackupResponse`；写入审计 `backup.create` |
| `POST /v1/admin/verify` | `Verify` 可选请求体 `VerifyRequest`（`dir` 默认 `data_dir`、`allow_expired`、`allow_missing_master_key`）；复用 `recovery.Verify` 并注入服务端 `MasterKey`；即使 `ok=false` 也返回 `200` 结构化 `VerifyReport`，`certificates` 规范化为 `[]` 而非 `null`；写入审计 `verify.run` |

配套改动：

- `config.ServerConfig` 新增 `backup_dir`（YAML `backup_dir`），`LoadServer` 默认设为
  `<data_dir>/backups`，`Validate` 拒绝缺失或相对路径；`deploy/examples/server.yaml`
  显式示例。
- `cmd/warden-server` 把 `DataDir`、`BackupDir`、`MasterKey`、`DNSFactory` 注入
  `AdminAPI`；新增 `registerStoredDNSProviders`，在 `serve` 配置 ACME runtime 时解密并
  注册数据库已保存的 provider，master key 不匹配或配置损坏会启动失败。
- `internal/dns` 新增 `ManagedConfig`/`ManagedProviderConfig` 与 `ProviderKinds`；各
  provider 支持内存态内联凭据（不写临时凭据文件）；`internal/store` 新增 provider 与
  domain 的 upsert/get/list 接口及 SQLite 实现。
- 审计写入保持 best-effort，不改变既有 `audit_log` schema 或管理端错误包络。

## 2. 非目标

- Admin API 仍仅监听本地 Unix socket，不暴露到公网 listener。
- `backup` 不负责异地加密/轮转；归档内容与 `warden-server backup` 遵循同一格式，
  用户仍需按 `docs/DEPLOY.md` 保护备份目录。
- `verify` 不自动修复数据目录，只返回检查报告。
- 不新增 provider/domain 的查询/删除管理端点；本轮仅落地四个预留写端点。

## 3. TDD 过程与测试

1. `internal/cryptox/config_test.go`
   - `TestEncryptDecryptConfigRoundTripAndAAD`：envelope 前缀/key id、随机 nonce、往返解密，
     并拒绝错误 name/kind AAD 与篡改密文。
2. `internal/store/dns_test.go`
   - `TestDNSProviderAndDomainUpsertLifecycle`：provider/domain 插入、更新保留
     `created_at`、Get/List、缺失返回 `ErrNotFound`、domain 引用不存在 provider 被
     SQLite 外键拒绝。
3. `internal/dns/managed_test.go`
   - `TestManagedProviderConfigUsesInlineCredentials`：由 `ManagedConfig` 构造的 provider
     使用内联凭据，`ProviderKinds` 与实现一致。
4. `internal/api/admin_control_plane_test.go`
   - `TestAdminProviderUpsertEncryptsConfigAndAudits`：响应不泄露 token、库中为 `CC1`
     密文、解密恢复配置、factory 即时注册、更新保留 `created_at`、两条审计记录含
     actor/request id。
   - `TestAdminProviderUpsertValidation`：未知字段、非法 kind/name、缺失必需凭据与负
     timeout 返回 `400`；缺少 master key 返回 `503`。
   - `TestAdminDomainUpsertValidationAndAudit`：未知 provider、zone 外域名、通配符
     zone、未知字段均 `400`；名称规范化、更新保留 `created_at`、审计记录。
   - `TestAdminBackupCreatesArchiveAndAudits`：归档写入 `backup_dir`，包含
     `snapshot.db`/`manifest.json`/`certs/...`，排除 `master.key` 与 `certwarden.db`，
     响应元数据正确，同时间戳第二次调用不覆盖，未配置返回 `503`，审计记录。
   - `TestAdminVerifyReportsAndAudits`：空目录返回 200 且 `ok=true`、`certificates: []`，
     缺失数据库返回 200 且 `ok=false` 并带错误；无 master key 时报错、
     `allow_missing_master_key=true` 可部分校验；未知字段 `400`，未配置 `503`；审计记录。
5. `internal/config/backup_dir_test.go`
   - `TestLoadServerDefaultsBackupDirUnderDataDir`、
     `TestLoadServerAcceptsExplicitBackupDir`、`TestLoadServerRejectsRelativeBackupDir`。
6. `cmd/warden-server/acme_dns_test.go`
   - `TestRegisterStoredDNSProvidersRegistersDecryptedConfig` 与
     `TestRegisterStoredDNSProvidersRejectsWrongMasterKey`。
7. OpenAPI 契约（`internal/api`）
   - `TestOpenAPIRouteContract`、`TestOpenAPIResponseContract`、
     `TestOpenAPIComponentSchemasMatchGoTypes`、`TestOpenAPIResponseEnumCoverage` 与
     `TestOpenAPIContractSnapshot` 覆盖新路径、请求/响应 schema、枚举与快照。
8. `deploy/tests/p59_admin_control_plane_contract_test.go`
   - `TestP59AdminControlPlaneContract`：锁定实现标记、OpenAPI 路径/响应、CLI/DESIGN
     文档、CHANGELOG 与验收文档引用的 `Test...` 均可解析。

## 4. 验证结果

```text
gofmt -l .                无输出
go build ./...            PASS
go vet ./...              PASS
go test ./... -count=1    PASS
make docs-consistency     PASS
```

关键定向命令：

```bash
go test ./internal/cryptox ./internal/store ./internal/dns -count=1
go test ./internal/api -run 'AdminProviderUpsert|AdminDomainUpsert|AdminBackupCreates|AdminVerifyReports' -count=1
go test ./internal/config ./cmd/warden-server -run 'BackupDir|RegisterStoredDNSProviders' -count=1
go test ./internal/api -run 'OpenAPI' -count=1
go test ./deploy/tests -run 'P59AdminControlPlaneContract|ContractAudit|Audit' -count=1
```

## 5. 变更文件

- `internal/cryptox/cryptox.go`、`internal/cryptox/config_test.go`
- `internal/store/dns.go`、`internal/store/dns_test.go`、`internal/store/store.go`
- `internal/dns/dns.go`、`credentials.go`、`cloudflare.go`、`rfc2136.go`、
  `acmedns.go`、`exec.go`、`managed_test.go`
- `internal/api/admin.go`、`admin_control_plane_test.go`、`openapi_test.go`、
  `openapi_schema_test.go`、`testdata/openapi.snapshot.json`
- `internal/config/config.go`、`load.go`、`backup_dir_test.go`
- `cmd/warden-server/serve.go`、`acme.go`、`acme_dns_test.go`
- `deploy/examples/server.yaml`、`deploy/tests/p59_admin_control_plane_contract_test.go`
- `docs/openapi.yaml`、`docs/DESIGN.md`、`docs/contract-audit.md`、`docs/CLI.md`、
  `docs/ACCEPTANCE-AUDIT.md`、`docs/acceptance/p59-admin-control-plane.md`、
  `CHANGELOG.md`

## 6. 运维价值

- 运维可通过本机 admin socket 持久化 DNS provider 与域名绑定，避免每次重启手工编辑
  凭据文件；provider 凭据以绑定名称/类型的 AES-GCM 密文入库，响应不回显，更新立即
  刷新 live DNS factory。
- 在线触发一致性备份并默认落在 `<data_dir>/backups`，不需要停机执行外部命令；归档
  明确排除 master key 与 live 数据库。
- 在线校验数据目录并拿到逐证书结构化报告，即使校验失败也可读取具体错误/警告，便于
  恢复演练与自动化脚本。
