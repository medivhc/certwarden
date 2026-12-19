# P60 验收：巡检备份新鲜度（check --backup-dir）

- **分支**：`p60-par-ops-w05`（从 `origin/main` @ `b3d4fa6` 新建）。
- **验收日期**：2026-12-19。
- **结论**：**通过**。为日常 on-call 巡检 `warden-server check` 增加可选的备份归档新鲜度检查，
  让每日第一屏同时覆盖数据库、证书、续期、agent、磁盘与备份；不改变默认行为与退出码语义。

## 1. 背景与目标

`doctor` 已检查备份目录最新归档年龄（48h 提醒），但 `check` 作为无需 master key 的只读
on-call 第一屏一直没有备份新鲜度信号，文档中也明确写着“不读取备份目录”。本工作包把备份
检查做成 `check` 的显式可选能力：

- 默认不访问备份目录，保持无凭据、无配置即可运行的巡检入口；
- 传 `--backup-dir` 后扫描 `.tar.gz` / `.tar.gz.age` 归档（与 `doctor` 口径一致），
  最新归档早于 `--backup-max-age`（默认 `48h`）时给出 `[WARN] backups`；
- 目录不可读、没有归档同样只 WARN，不使 `check` 退出码非零；数据库缺失/打开失败时也会
  继续输出 backups 行，便于排障；
- JSON 报告新增可选 `summary.backup`（仅在传 `--backup-dir` 时出现），包含目录、归档数、
  最新文件名/时间、年龄秒数、阈值与 `fresh`，可直接交给监控 sidecar 对账。

## 2. 变更

| 文件 | 变更 |
|---|---|
| `cmd/warden-server/check.go` | 新增 `--backup-dir`/`--backup-max-age`、`checkBackupSummary`、`checkBackupHealth`；校验 `--backup-max-age > 0`；所有数据库早退路径与正常路径都会执行可选备份检查 |
| `cmd/warden-server/help.go` | `help check` 更新 usage、描述、示例与备份检查 notes |
| `cmd/warden-server/check_test.go` | 新增 4 个测试覆盖新鲜归档、过期/空/缺失目录 WARN、默认关闭与数据库缺失共存、命令 flags/JSON/参数校验 |
| `docs/CLI.md` | 命令状态表、路径约定、§11 flags/检查项/示例/JSON 示例同步 |
| `docs/RUNBOOK.md` | §2 日常巡检增加可选备份新鲜度命令 |
| `CHANGELOG.md` | `Unreleased/Added` 记录本工作包并链接本报告 |
| `deploy/tests/p60_par_ops_w05_contract_test.go` | 契约测试锁定实现、文档、CHANGELOG 与验收引用 |

## 3. 测试证据

定向测试：

- `TestCheckBackupFreshArchivePasses`
- `TestCheckBackupStaleAndMissingWarn`
- `TestCheckBackupDisabledByDefaultAndRunsWithoutDatabase`
- `TestCheckCommandBackupFlagsJSONAndValidation`
- 既有回归：`TestCheckHealthyReportPasses`、`TestCheckFlagsExpiryRenewalAndAgentAnomalies`、
  `TestCheckCommandJSONAndFailureExit`、`TestCheckCommandMissingDatabaseIsFailure`、
  `TestCheckCommandValidation`
- 契约测试：`TestP60ParOpsW05Contract`、`TestP59EveryAcceptanceReportIndexedInChangelog`
- 文档一致性：`TestQuickstartCommandsAndFlagsExist`（若引入文档命令）、`make docs-consistency`

完整门禁（Go 1.26.12）：

```text
gofmt -l .
go build ./...
go vet ./...
go test ./... -count=1
make docs-consistency
```

结果：全部通过（`gofmt -l .` 无输出）。

## 4. 边界与兼容性

- 默认不传 `--backup-dir` 时报告结构与之前完全一致（`summary.backup` 省略、无 `backups` 行）。
- 备份相关问题只产生 WARN，不改变 `check` 的退出码；需要将缺失/过期备份升级为硬失败时由
  systemd timer 或外部监控基于 `summary.backup.fresh` / `latest_at` 告警。
- 与 `doctor` 使用相同的归档后缀与 48h 默认提醒阈值；`--backup-max-age` 可独立收紧或放宽。
- 只读取备份目录元数据（`ReadDir` + 文件信息），不解压或修改归档，也不读取 master key。
