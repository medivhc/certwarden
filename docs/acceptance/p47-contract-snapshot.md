# P47 OpenAPI 契约快照与备份损坏演练常态化

- **分支**：`p47-contract-snapshot`
- **基线**：`origin/main` @ `bd1bc15`（p46 post-merge regression 合入后的 merge commit）
- **验收日期**：2026-12-13
- **环境**：Linux 5.15 x86_64；`go1.26.12 linux/amd64`
- **结论**：**通过**。`docs/openapi.yaml` 现在由全量 JSON 快照 + SHA-256 锁定；备份损坏
  演练新增 cron 可跑的包装脚本、安装器接线、环境模板与示例；GA 发布说明刷新到 p47。
  快照测试、cron 包装烟雾测试、`go build` / `go vet` / `go test ./...` 与文档契约均通过。

本报告不替代 p43–p44 的备份损坏专项验收，也不覆盖真实 cron/systemd 实机调度、生产
备份目录或真实公网 ACME/DNS；这些仍按 `docs/drill.md`、`docs/runbook-backup-corruption.md`
与 `docs/REAL-ACME-SMOKE.md` 执行。

## 1. OpenAPI 全量契约快照

| 项目 | 内容 |
| --- | --- |
| 测试 | `internal/api/openapi_snapshot_test.go` 的 `TestOpenAPIContractSnapshot` |
| 快照 | `internal/api/testdata/openapi.snapshot.json` |
| 基线摘要 | `sha256:7bca769a939c41646dd511e0f4e08ade96cea63ef990a31715542924b9a0959b` |
| 更新入口 | `make openapi-snapshot-update`（等价于 `go test ./internal/api -run '^TestOpenAPIContractSnapshot$' -update`） |
| 失败门禁 | `go test ./internal/api`、`make docs-consistency`、`go test ./...` |

实现要点：

- 测试把 `docs/openapi.yaml` 解析为通用 Go 值，递归规范化 YAML 映射/序列/时间值，再用
  `encoding/json` 的稳定键排序输出为缩进 JSON，避免 YAML 文本换行、引用风格或映射顺序
  造成假漂移。
- 快照同时保存 `comment`、`sha256` 和完整 `document`。任何路径、方法、operationId、
  schema、required、enum、描述或示例的改动都会改变 `document` 与指纹，测试立即失败。
- 失败信息给出快照指纹、当前指纹和第一条差异行，并打印显式更新命令；更新必须先 review
  OpenAPI diff，不能用测试自动覆盖生产文档。
- 该测试与既有 `TestOpenAPIRouteContract`、`TestOpenAPIComponentSchemasMatchGoTypes`、
  `TestOpenAPISpotCheckP44` 互补：前者锁定路由/响应与 Go 类型，快照锁定文档全文。

复现：

```bash
export PATH=/usr/local/go/bin:$PATH GOTOOLCHAIN=go1.26.12
go test ./internal/api -run '^TestOpenAPIContractSnapshot$' -count=1 -v
make openapi-snapshot-update   # 仅在确认契约变更后使用
```

## 2. 备份损坏演练 cron 常态化

| 项目 | 内容 |
| --- | --- |
| 包装脚本 | `deploy/scripts/certwarden-backup-corruption-drill.sh` |
| 底层演练 | `scripts/drill-backup-corruption.sh`（安装为 `/usr/local/sbin/certwarden-backup-corruption.sh`） |
| 环境模板 | `deploy/examples/backup-corruption.env.example`（安装为 `/etc/certwarden/backup-corruption.env`） |
| cron 模板 | `deploy/examples/cron.d/certwarden-backup-corruption` |
| 烟雾测试 | `make backup-corruption-drill-cron` |
| 文档 | `docs/drill.md` §10.1、`docs/runbook-backup-corruption.md` §3.3 |

包装脚本面向 cron 增加了以下边界：

- `flock -n` 防重入，cron 与手工演练不会并行写同一个工作目录。
- `DRILL_TIMEOUT`（默认 1800 秒）通过 `timeout --signal=TERM --kill-after=30` 硬超时；
  超时按失败处理。
- 底层脚本以 `--json --work-dir ... --binary ... --domain ...` 运行；stdout 报告原子写入
  `REPORT_DIR/backup-corruption-<UTC>-<pid>.json`，stderr 保存在
  `DRILL_ROOT/run-*/drill.err`。
- 成功判据是**退出码 0 且报告含 `"ok": true`**；报告缺失、截断、超时或任一场景失败都
  非零退出，并保留 `run-*` 现场。
- 仅在成功后按 `RETENTION_RUNS`（默认 8）清理旧报告与运行目录；失败不删除证据。
- 安装器新增两个脚本和 `/etc/certwarden/backup-corruption.env`，`install.sh verify` 会检查
  两个脚本可执行。

本次烟雾测试使用仓库内 `bin/warden-server` 与临时 `DRILL_ROOT`，报告 8 个检查全部
`pass`、`failures: 0`：

```json
{
  "ok": true,
  "max_bytes": 1024,
  "scenarios": [
    {"name": "intact-restore", "status": "pass"},
    {"name": "truncated", "status": "pass"},
    {"name": "bitflip", "status": "pass"},
    {"name": "max-bytes", "status": "pass"},
    {"name": "force-corrupt", "status": "pass"},
    {"name": "force-corrupt-preserved", "status": "pass"},
    {"name": "force-intact", "status": "pass"},
    {"name": "force-intact-backup", "status": "pass"}
  ],
  "failures": 0
}
```

复现：

```bash
export PATH=/usr/local/go/bin:$PATH GOTOOLCHAIN=go1.26.12
make backup-corruption-drill-cron

# 生产 cron 形态（安装后）
. /etc/certwarden/backup-corruption.env
/usr/local/sbin/certwarden-backup-corruption-drill.sh
```

## 3. GA 发布说明刷新

`docs/RELEASE-NOTES-GA.md`：

- 覆盖范围从 p29–p46 追加 p47：OpenAPI 全量契约快照、备份损坏演练 cron 包装。
- 验收记录补 `acceptance/p47-contract-snapshot.md` 链接，变更摘要新增 p47 行。
- 发布亮点补充全量快照与 `make backup-corruption-drill-cron`；灾备行说明同一演练可定期运行。
- 升级须知指向 `docs/drill.md` §10.1 的 cron 配置；验证清单加入
  `backup-corruption-drill-cron`。
- 已知限制补充 cron 依赖已安装二进制、`flock`、`timeout` 与调度器，并声明其不替代真实
  staging 恢复或公网 ACME/DNS 验收。

`CHANGELOG.md` 的 `[Unreleased]/Added` 增加 p47 条目并链接本报告；
`RELEASE-CHECKLIST.md` 增加本报告与安装后 cron 演练的验收项。

## 4. 门禁结果

| 门禁 | 命令 | 结果 |
| --- | --- | --- |
| 格式 | `gofmt -l .` | 无输出 |
| 构建 | `go build ./...` | PASS |
| 静态检查 | `go vet ./...` | PASS |
| 单元/契约测试 | `go test ./... -count=1` | PASS |
| 文档契约 | `make docs-consistency` | PASS |
| 快照测试 | `go test ./internal/api -run '^TestOpenAPIContractSnapshot$'` | PASS |
| cron 包装烟雾 | `make backup-corruption-drill-cron` | PASS（8/8，failures=0） |
| 发布检查 | `deploy/pre-release-check.sh --allow-dirty` | PASS |

## 5. 复现

```bash
export PATH=/usr/local/go/bin:$PATH GOTOOLCHAIN=go1.26.12
cd /home/appen/repos/certwarden   # 或你的仓库检出目录

gofmt -l .
go build ./... && go vet ./... && go test ./... -count=1
make docs-consistency
make backup-corruption-drill-cron
deploy/pre-release-check.sh --allow-dirty
```

## 6. 遗留风险

- 快照锁定文档全文，修改 OpenAPI 描述也会要求更新快照；这是有意的 review 门禁，但合并
  冲突时应先确认契约语义，再运行 `make openapi-snapshot-update`。
- cron 包装只验证坏归档不会破坏现有库；真实备份是否可恢复仍由
  `certwarden-restore-drill.timer` 与 staging 恢复演练负责。
- 本次烟雾测试在本机临时目录执行，未在真实 cron/systemd 调度器下验证 `MAILTO`、日志轮转
  或 `/run/lock` 权限；上线前按 §2 模板在目标主机跑一次并记录退出码。
- 快照测试不替代运行时抽查：`TestOpenAPISpotCheckP44` 仍负责验证真实 handler 的响应
  形状与错误模型。
