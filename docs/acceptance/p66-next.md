# P66 验收：看板域名哈希脱敏（dashboard.redact_domains / --redact-domains）

- **分支**：`p66-next`（从 `origin/main` @ `daadceb` 新建，独立 worktree `/tmp/wt-w05`）。
- **验收日期**：2026-12-19。
- **结论**：**通过**。实现 `docs/DESIGN.md` §8.5 预留的 `dashboard.redact_domains` 选项与
  CLI `--redact-domains`，在快照构建阶段将域名替换为稳定哈希，默认关闭，不改变现有输出。

## 1. 功能缺口

`docs/DESIGN.md` §8.5 明确记录：`status.json` 可公开给监控，如需隐藏域名应提供
`dashboard.redact_domains`（仅显示哈希）选项，但此前配置结构、看板构建器、CLI 与文档均未
落地。共享看板或把 `status.json` 暴露给上游监控时，`primary_domain` 与 `names` 会直接
泄露全部证书域名。

## 2. 实现

### 2.1 配置与开关

- `internal/config/config.go`：`DashboardConfig` 新增 `RedactDomains bool`（`yaml:
  "redact_domains"`，零值 false 保持兼容）；`LoadServer` 继续使用严格 YAML 解码，未知字段
  仍拒绝。
- `internal/dashboard/dashboard.go`：`Service.SetRedactDomains(bool)` 控制脱敏；
  `RedactDomain` 对输入 `TrimSpace` + `ToLower` 后取 SHA-256 前 16 个十六进制字符并加
  `sha256:` 前缀；空/空白输入返回空字符串。`Build` 在生成 `CertRow` 后原地替换
  `PrimaryDomain` 与 `Names`，因此 `Render`（`status.json`）、`--json`、serve 周期发布与
  admin `POST /v1/admin/dashboard/publish` 共用同一脱敏快照。
- `cmd/warden-server/serve.go`：将 `cfg.Dashboard.RedactDomains` 传入 `dashboard.Service`，
  启动日志记录 `redact_domains`。
- `cmd/warden-server/dashboard.go`：新增 `--redact-domains` 布尔 flag；`cmd/warden-server/help.go`
  同步 usage、示例与说明。

### 2.2 语义与边界

- 默认 `false`：未启用时域名、SAN 与既有测试输出完全不变（`TestBuildRedactionIsOptIn`）。
- 启用后同一规范化域名在多次刷新间哈希稳定，可跨快照对账；哈希不加盐，可被字典穷举，
  只用于避免共享页面直接暴露明文，不等同匿名化。
- 仅覆盖 `primary_domain` 与 `names`；`issuer`、证书 ID、agent 名称、续期错误文本以及
  `/metrics` 计数标签不受影响。
- 未修改 `protocol.Snapshot` 字段或 OpenAPI schema，避免不必要的契约/快照变更。

## 3. 文档与示例

- `deploy/examples/server.yaml`：`dashboard.redact_domains: false` 示例与注释。
- `docs/DASHBOARD.md`：配置示例、§2 语义（哈希格式、范围、不可逆性边界）与 CLI 示例。
- `docs/CLI.md`：dashboard 示例与发布说明补充 `--redact-domains`。
- `docs/DESIGN.md` §8.5：把“（后续）”更新为已落地语义。
- 恢复发布索引：补回被合并覆盖的 `docs/acceptance/p65-next.md` 在 `CHANGELOG.md` 与
  `RELEASE-CHECKLIST.md` 中的条目，删除清单里重复的 `p64-next` 条目，并新增 `p66-next`。

## 4. 测试

- `TestBuildRedactsDomainsWhenEnabled`（`internal/dashboard/dashboard_test.go`）：锁定
  `primary_domain`/`names` 哈希值、fallback 域名、空输入、大小写/空白规范化、跨次构建稳定，
  并断言 `status.json` 不包含任何明文域名。
- `TestBuildRedactionIsOptIn`：默认构建不脱敏。
- `TestLoadServerDashboardRedactDomains`（`internal/config/load_test.go`）：`redact_domains`
  默认 false、显式 true 生效。
- `TestDashboardCLIRedactDomainsFlag`（`cmd/warden-server/dashboard_test.go`）：真实 SQLite
  数据经 `runDashboardUI --json --redact-domains` 输出哈希且不泄露明文；不带 flag 仍输出明文。
- `TestP66NextContract`（`deploy/tests/p66_next_contract_test.go`）：锁定配置字段、serve/CLI
  接线、帮助文本、示例配置、文档口径、CHANGELOG/清单索引及验收报告中的测试名可解析。

完整门禁（Go 1.26.12）：

```text
gofmt -l .
go build ./...
go vet ./...
go test ./... -count=1
```

结果：全部通过（`gofmt -l .` 无输出）。
