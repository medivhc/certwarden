# P44 运维迭代：备份损坏演练闭环与 OpenAPI 抽查

- **分支**：`p44-ops-iteration`
- **基线**：`origin/main` @ `e5b8971`（已包含 p40/p41/p42/p43）
- **验收日期**：2026-12-13
- **环境**：Linux x86_64；`go1.26.12 linux/amd64`；隔离目录 `/tmp/opencode/p44b`
- **结论**：**通过**。备份损坏演练 8/8 检查通过；修复 4 项演练/发布闭环缺陷；
  OpenAPI 抽查 5 个端点与实现一致。

本报告不覆盖真实公网 ACME/DNS、systemd 实机 timer、Prometheus/Alertmanager 实机路由
和 Windows/Android agent；这些仍按 `REAL-ACME-SMOKE.md`、`DEPLOY.md` §7 与
`PLATFORMS.md` 执行。

## 1. 备份损坏演练执行结果

命令：

```bash
export PATH=/usr/local/go/bin:$PATH GOTOOLCHAIN=go1.26.12
make backup-corruption-drill \
  BACKUP_CORRUPTION_FLAGS="--work-dir /tmp/opencode/p44b --keep --json"
```

实际输出（2026-12-13，`ok: true`，`failures: 0`）：

```text
[pass] intact-restore: restore-drill report ok
[pass] truncated: rejected with exit 1
[pass] bitflip: rejected with exit 1
[pass] max-bytes: rejected with exit 1
[pass] force-corrupt: rejected with exit 1
[pass] force-corrupt-preserved: live database checksum unchanged (2c83ca…8e15)
[pass] force-intact: restore --force report ok
[pass] force-intact-backup: old database kept as .pre-restore-*
```

现场保留在 `/tmp/opencode/p44b/run-*/`：每个场景都有 `*.out`/`*.err`/`*.exit`，
场景 1/6 还保留 `restore-ok.json`、`restore-force-ok.json` 供复核。

## 2. 发现与修复（发布审计闭环）

| # | 级别 | 发现 | 修复 |
| --- | --- | --- | --- |
| F1 | 中 | 场景 1 的 `restore-drill` 未捕获退出码；在 `set -e` 下失败会直接终止脚本，不写 `report.json`，也不留 `restore-ok.exit/*.err`，与 P43「失败保留现场、看对应场景的 exit/err」不一致。 | 显式捕获退出码，写 `restore-ok.exit`/`restore-ok.err`，失败仍 `record` 并生成报告。 |
| F2 | 中 | 场景 6 只看 `restore --force` 退出码，未断言 JSON `verify.ok`；恢复命令退出 0 但校验失败时会误判通过。 | 解析并检查 `restore-force-ok.json` 的 `ok: true`，同时写 `.exit`/`.err`。 |
| F3 | 低 | 拒绝路径接受任意非零退出码；CLI 用法错误（2）或崩溃/信号（128+）也会被当成“安全拒绝”。 | 拒绝场景必须退出 1；2/128+ 记录为失败并保留输出。 |
| F4 | 中 | P43 新增了 `make backup-corruption-drill`，但发布清单与 `docs/RELEASE.md` 的发布前门禁仍只列 `recovery-drill`/`rotation-drill`，新演练没有进入发布流程。 | 在 `RELEASE-CHECKLIST.md`、`docs/RELEASE.md` §1.1/命令清单/勾选清单中加入 `make backup-corruption-drill`，并补证据栏。 |

OpenAPI 抽查未发现契约偏差。P43 验收文档作为历史记录保留，本迭代以本节和
`docs/acceptance/p44-ops-iteration.md` 记录闭环。

## 3. OpenAPI 契约抽查（5 个端点）

抽查方法：静态契约测试（`TestOpenAPIRouteContract`、`TestOpenAPIResponseContract`、
`TestOpenAPIParameterContract`、`TestOpenAPIComponentSchemasMatchGoTypes`）之外，新增
`TestOpenAPISpotCheckP44` 通过真实路由表发请求，核对状态码、响应字段和错误模型。

| # | 端点 | 核对点 | 结果 |
| --- | --- | --- | --- |
| 1 | `GET /v1/admin/status` | 200；`AdminStatus` 必填字段 `version/time/uptime_seconds/agents/certificates`，无额外顶层字段；500 走 `ErrorEnvelope`。 | 一致 |
| 2 | `GET /v1/admin/audit` | 200 返回 `entries`/`count` 且空结果为 `[]`；`limit` 1–1000，`limit=0` 返回 400 `ErrorEnvelope`；`since/until` 同时接受 RFC3339 与 `YYYY-MM-DD`。 | 一致 |
| 3 | `POST /v1/admin/orders` | 202 `OrderAccepted`；`challenge` 仅 `dns-01/http-01`，`trigger` 仅 `manual/scheduler/agent/ari`；非法值 400，冲突 409，未配置 503。 | 一致 |
| 4 | `POST /v1/admin/orders/{id}/continue` | 请求体可选；成功 204 且无响应体；取消/继续失败 409；未配置 503。 | 一致 |
| 5 | `POST /v1/admin/dashboard/publish` | 成功 200 `Snapshot`；未配置 dashboard 返回 503 `ErrorEnvelope`（`internal_error`）；发布失败 500。 | 一致 |

补充静态核对：`GET /v1/agent/certificates/{certID}/bundle` 的 200 头
`ETag`/`X-CW-Fingerprint`、304 头 `ETag` 与 `If-None-Match` 参数，以及
`POST /v1/agent/reports` 的 204 无响应体，均与 `docs/openapi.yaml` 一致；这两条由既有
契约测试锁定。

## 4. 回归门禁

| 门禁 | 命令 | 结果 |
| --- | --- | --- |
| 格式 | `gofmt -l .` | 无输出 |
| 构建 | `go build ./...` | PASS |
| 静态检查 | `go vet ./...` | PASS |
| 单元/契约测试 | `go test ./... -count=1` | PASS |
| 文档契约 | `make docs-consistency` | PASS |
| 预发布元数据 | `deploy/pre-release-check.sh --allow-dirty` | PASS（12 checks，仅脏树 1 warn） |
| 备份损坏演练 | `make backup-corruption-drill` | PASS（8/8 检查） |
| OpenAPI 抽查 | `go test ./internal/api -run TestOpenAPISpotCheckP44 -count=1` | PASS（5/5） |

## 5. 复现

```bash
export PATH=/usr/local/go/bin:$PATH GOTOOLCHAIN=go1.26.12
cd /home/appen/repos/certwarden   # 或你的仓库检出目录

go build ./... && go vet ./... && go test ./... -count=1
make docs-consistency
deploy/pre-release-check.sh --allow-dirty
make backup-corruption-drill
go test ./internal/api -run TestOpenAPISpotCheckP44 -count=1 -v
```

## 6. 遗留风险

- 备份损坏演练只覆盖归档层，无法发现「manifest/校验和均通过但证书内容错误」的静默
  存储损坏；仍需保留异地备份并定期跑 `verify`；
- `make backup-corruption-drill` 已进入发布清单，但不会自动进入 `make ga-acceptance`；
  发布负责人需按清单执行并归档 `report.json`；
- 真实公网 ACME/DNS、systemd timer 与告警路由仍需 staging 验收。
