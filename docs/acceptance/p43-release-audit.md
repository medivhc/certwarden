# P43 发布审计与备份损坏演练

- **分支**：`p43-release-audit-iter`
- **基线**：`origin/main` @ `5b48a84`（已包含 p40/p41/p42）
- **审计日期**：2026-12-13
- **环境**：Linux x86_64；`go1.26.12 linux/amd64`；隔离目录 `/tmp/cw-p43-drill`
- **结论**：**通过**。p40–p42 的用户可见变更均有 CHANGELOG 记录；发现并修复
  p41/p42 验收报告链接缺失、`scripts/*.sh` 未纳入预发布脚本检查两处漂移；
  新增备份归档损坏演练（文档 + 脚本 + 契约测试）。

本审计不覆盖真实公网 ACME/DNS、systemd 实机 timer、Prometheus/Alertmanager 实机路由
和 Windows/Android agent；这些仍按 `REAL-ACME-SMOKE.md`、`DEPLOY.md` §7 与
`PLATFORMS.md` 执行。

## 1. 审计范围

| 工作包 | 非合并提交 | 合入 main | 主要面 |
| --- | --- | --- | --- |
| p40 | `327ee66` split alert thresholds and harden drill idempotency | `f3615fc` | 告警阈值拆分、演练目录幂等、文档走查 |
| p41 | `011098d` wire dashboard publishing and regularize lifecycle drills | `f41a788` | 到期看板、OpenAPI、定时生命周期演练 |
| p42 | `7e9f363` reconcile dashboard telemetry and fill RUNBOOK gaps | `5b48a84` | inventory 投影、telemetry 对账、RUNBOOK |

检查项：

1. 每个工作包的用户可见变更是否进入 `CHANGELOG.md` 的 `[Unreleased]`；
2. CHANGELOG 声称的文档章节/指标/命令是否真实存在且指向正确；
3. 发布元数据（`VERSION`、OpenAPI、验收报告、脚本可执行性）是否一致；
4. 既有契约测试是否仍覆盖 p40–p42 的关键口径；
5. 运维手册是否缺失败路径演练。

## 2. CHANGELOG 一致性

| 工作包 | CHANGELOG 条目 | 验收报告链接 | 结论 |
| --- | --- | --- | --- |
| p42 | 「看板与 telemetry 对账（p42）」 | 审计前缺失 → 已补 `docs/acceptance/p42-ops-iter.md` | 修复 |
| p41 | 「到期看板接线」「证书生命周期边界用例」「生命周期演练常态化」 | 审计前缺失 → 已补 `docs/acceptance/p41-ops-dashboard.md` | 修复 |
| p40 | `### Fixed` 下 3 条（告警升级走查、7 天边界、演练幂等） | 已链接 `docs/acceptance/p40-ops-iter.md` | 通过 |

核对依据：`git show --stat 327ee66/011098d/7e9f363` 的文件面与条目的
`internal/renewal`、`internal/dashboard`、`internal/inventory`、`deploy/scripts`、
`docs/RUNBOOK.md` 描述逐项对应；`[Unreleased]` 仍位于 `[v1.0.0]` 之前，`VERSION`
保持 `v1.0.0`，本迭代没有改版本号。

## 3. 文档漂移检查

| 检查 | 方法 | 结果 |
| --- | --- | --- |
| 版本/CHANGELOG/OpenAPI | `deploy/pre-release-check.sh --allow-dirty --skip-tests` | PASS（VERSION `v1.0.0`，OpenAPI `v1.0.0`） |
| API + 运维文档契约 | `make docs-consistency` | PASS |
| RUNBOOK §3.1/§4.1 | `deploy/tests/p42_ops_contract_test.go` | PASS，章节与指标名存在 |
| DEPLOY §3.4/§6.3 | grep + `p41_ops_contract_test.go` | PASS，章节存在 |
| 指标名 | `MONITORING.md`、`deploy/prometheus/README.md`、`CLI.md` | 一致：`certwarden_certificate_expiry_seconds`、`certwarden_dashboard_certificates_total`、`certwarden_dashboard_drift_total` |
| 过期口径 | 三处文档 + `dashboard.Evaluate` | 一致，无「待接线/未接线」残留 |
| 验收报告可达 | CHANGELOG 链接 | p40 通过；p41/p42 已补齐 |

发现并处理：

- **F1（中）p41/p42 验收报告未被 CHANGELOG 链接**：读者只能从
  `docs/acceptance/` 目录猜文件名。已在对应条目末尾补链接；新增
  `TestP43ReleaseAudit` 防止再次漂移。
- **F2（低）预发布检查只覆盖 `deploy/**/*.sh`**：`scripts/ops-drill-walkthrough.sh`
  与本次新增的演练脚本不在 `scripts-executable`/`scripts-syntax` 范围内。已把
  `scripts/*.sh` 纳入 `deploy/pre-release-check.sh` 的两项检查，并在契约测试中固定。
- **F3（低）RUNBOOK 演练入口未覆盖备份损坏**：§6 只列四类故障与告警链路。已新增
  §6.8，并在 `docs/drill.md` §9 的演练关系表登记；详见第 5 节。

## 4. 回归门禁

| 门禁 | 命令 | 结果 |
| --- | --- | --- |
| 格式 | `gofmt -l .` | 无输出 |
| 构建 | `go build ./...` | PASS |
| 静态检查 | `go vet ./...` | PASS |
| 单元/契约测试 | `go test ./... -count=1` | PASS |
| 文档契约 | `make docs-consistency` | PASS |
| 预发布元数据 | `deploy/pre-release-check.sh --allow-dirty --skip-tests` | PASS（12 checks，仅脏树 1 warn） |
| 新演练 | `make backup-corruption-drill` | PASS（6/6 场景） |

## 5. 新增：备份归档损坏演练

**问题**：定时 `certwarden-restore-drill.timer` 只证明「最新备份能恢复」，没有证明
「坏备份不会破坏现有库」。恢复逻辑先解包、校验 manifest/checksum，再激活 DB；
如果这条顺序被回归，坏归档可能在维护窗口覆盖最后一份可用备份。

**交付**：

- `scripts/drill-backup-corruption.sh`（`make backup-corruption-drill`）：
  本地 CA 生成种子数据和真实备份，在隔离目录跑 6 个场景：
  1. 完好备份 `restore-drill` 成功；
  2. 截断归档被拒绝，目标无 `certwarden.db`；
  3. 位翻转归档被拒绝；
  4. `--max-bytes` 解压上限生效（`archive expands beyond`）；
  5. 坏归档 `restore --force` 后现有 DB sha256 不变、无 `.pre-restore-*`；
  6. 完好归档 `restore --force` 成功，旧库保留为 `certwarden.db.pre-restore-<UTC>`。
- `docs/runbook-backup-corruption.md`：触发信号、场景矩阵、手工复现、判读与恢复步骤；
- `docs/RUNBOOK.md` §6.8、`docs/drill.md` 快速开始与 §9 入口；
- `deploy/tests/p43_audit_contract_test.go`：固定 CHANGELOG 链接、文档/脚本/Makefile/
  RUNBOOK 入口与 `scripts/*.sh` 预发布检查。

**实测输出**（2026-12-13）：

```text
[pass] intact-restore: restore-drill report ok
[pass] truncated: rejected with exit 1
[pass] bitflip: rejected with exit 1
[pass] max-bytes: rejected with exit 1
[pass] force-corrupt: rejected with exit 1
[pass] force-corrupt-preserved: live database checksum unchanged
[pass] force-intact: restore --force report ok
[pass] force-intact-backup: old database kept as .pre-restore-*
backup corruption drill: OK
```

脚本不读写生产目录，不需要 root、systemd、DNS 或公网 ACME；失败时保留
`run-<UTC>-<pid>/` 现场并以非零退出。

## 6. 复现

```bash
export PATH=/usr/local/go/bin:$PATH GOTOOLCHAIN=go1.26.12
cd /home/appen/repos/certwarden-p43-release-audit-iter

go build ./... && go vet ./... && go test ./... -count=1
make docs-consistency
deploy/pre-release-check.sh --allow-dirty --skip-tests
make backup-corruption-drill
```

## 7. 遗留风险

- 真实公网 ACME、DNS 提供商、systemd timer 与 Prometheus/Alertmanager 实机路由仍需
  staging 验收，本审计只覆盖离线/本地 CA 路径；
- `v1.0.0` 已发布，本迭代的 CHANGELOG 条目停留在 `[Unreleased]`，下一个补丁版本
  发布时需按 `RELEASE.md` 收口并同步 `VERSION`/OpenAPI；
- 备份文件系统静默损坏（如 bit rot 导致 manifest 校验通过但证书内容错误）仍依赖
  `restore-drill` 的私钥/证书校验；建议保留异地备份并定期跑 `verify`。
