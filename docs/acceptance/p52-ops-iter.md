# P52 验收：GA 后运维回归入口与合并修复

- **验收对象**：GA 后运维迭代的组合回归入口（告警生命周期、telemetry/文档契约、
  alert/rotation drill），以及 p51 security-audit 合并损坏的修复。
- **分支**：`p52-ops-iter`。
- **基线**：`origin/main` @ `01381a9`（已合并 `p51-security-audit-agent`）。
- **验收日期**：2026-12-14。
- **结论**：**通过**。新增 `make ops-regression` 一条命令覆盖三类运维面并产出
  JSON/Markdown 报告；基线 `origin/main` 的 `certutil` 重复声明与调用点/测试冲突已修复，
  全量门禁与回归命令均通过。本项不改变对外生产行为。

## 1. 范围

本次覆盖：

- 新增 `deploy/tests/post-ga-ops-regression.sh` 与 `make ops-regression`：
  - `alert-lifecycle`：真实 SQLite + HTTP webhook 的 ack/silence/escalation/recovery/
    repeat/prune；
  - `telemetry-contract`：catalog、Prometheus 规则、p49/p50 文档与接线契约；
  - `drill-automation`：`deploy/ops-drill.sh` 的告警/轮换链与轮换风暴，可选基准 smoke。
- 报告：`ops-regression.json` / `ops-regression.md`，记录每步命令、耗时、退出码、
  detail 与日志路径；任一步失败整体非零退出，`--skip-drill` 记为 `skipped` 而非失败。
- 文档：`docs/RUNBOOK.md` §3.2（频率、与 `ga-acceptance` 的分工、失败处置）、
  `docs/TELEMETRY.md` §7.1（回归中的 telemetry 检查）。
- 修复基线 `origin/main` 上 p51 security-audit 合并造成的构建/测试损坏。

不覆盖：新增生产指标、调整告警阈值、真实 Prometheus/Alertmanager 部署、真实
ACME/DNS staging 验收。

## 2. 基线合并修复

`origin/main` @ `01381a9` 由多个并行 security-audit 分支合并而成，coordinator 仅验证了
`internal/telemetry` 与 `internal/tracing`，导致以下损坏：

| 文件 | 问题 | 修复 |
| --- | --- | --- |
| `internal/certutil/certutil.go` | 两套 `const` 块、重复 `ValidateLeaf`、悬空 `rest`/小写常量 | 收敛为单一常量集与 `ValidateLeaf(leaf, now, skew)`，保留 `ValidateLeafProfile`/`ValidateValidity` |
| `internal/acme/validate.go` | 同时调用 `ValidateLeaf(leaf)` 与三参数版本 | 保留三参数校验，并在入口补充 `ValidateLeafProfile` |
| `internal/certrepo/certrepo.go` | 重复 `ValidateLeaf` 调用、fullchain 错误未归类 | 去重；fullchain/CA/EKU/有效期错误统一包裹 `certutil.ErrInvalid` |
| `internal/agent/installer.go` | 重复 `ValidateLeafProfile` | 去重，保留一次 profile 校验与一次三参数校验 |
| `internal/certutil/*_test.go`、`internal/acme/*_test.go`、`internal/certrepo/*_test.go` | 合并后重复 `Test...` 函数名 | 重命名审计来源副本，保持覆盖 |
| `internal/orders/orders.go` | 非法名称错误用 `%v` 断开错误链 | 改为 `%w`，`errors.Is(err, certutil.ErrInvalid)` 恢复可用 |

语义选择：`ParseLeaf` 保持“单证书严格解析”，fullchain 由调用方拆分；`MatchNames`
使用逐元素比较并拒绝非 DNS SAN；`ValidateLeaf` 不强制 `digitalSignature`（由
`ValidateLeafProfile` 在安装/落库入口强制），以同时满足签发校验与合成证书测试。

## 3. 门禁结果

```text
gofmt -l .                无输出
go build ./...            PASS
go vet ./...              PASS
go test ./... -count=1    PASS
make docs-consistency     PASS
```

## 4. 运维回归结果

```bash
# 快速检查（告警 + telemetry，跳过 drill）
make ops-regression OPS_REGRESSION_FLAGS=--skip-drill

# 完整 quick profile（含 alert/rotation drill，默认跳过基准 smoke）
make ops-regression

# 追加 BenchmarkRotationStorm smoke
make ops-regression OPS_REGRESSION_FLAGS=--bench
```

本次 `quick` profile 实测：

```text
alert-lifecycle       passed   ~0.7–1.5 s
telemetry-contract    passed   ~1.0–1.3 s
drill-automation      passed   ~2.4 s
verdict               PASS
report                ops-regression.json / ops-regression.md
```

`drill-automation` 的 `ops-drill.json` 断言 `ok == true`，并对失败报告、不可达 webhook
与规则值域做既有回归；任何一步失败都会在对应 `logs/*.log` 留下完整输出。

## 5. 变更文件

- `deploy/tests/post-ga-ops-regression.sh`（新增）
- `deploy/tests/p52_ops_regression_contract_test.go`（新增，锁定脚本/Makefile/文档契约）
- `Makefile`（`ops-regression` 目标与 `OPS_REGRESSION_*` 变量）
- `docs/RUNBOOK.md` §3.2、`docs/TELEMETRY.md` §7.1
- 上述基线合并修复涉及的 `internal/certutil`、`internal/acme`、`internal/certrepo`、
  `internal/agent`、`internal/orders`

## 6. 结论

- `make ops-regression` 可在值班窗口以一条命令复核告警生命周期、telemetry 契约与 drill，
  不读取生产数据、不需要 root。
- 基线 `origin/main` 的 p51 security-audit 合并损坏已修复，仓库恢复可构建、可测试。
- 发布前仍以 `make ga-acceptance` 为准；本入口用于 GA 后的月度/变更后快速复核。
