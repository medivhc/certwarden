# P30 ops drill 桌面走查执行记录

- **分支**：`p30-drill-automation`
- **提交**：`9181e2dafdbac35949f05442ce3db63b2d45f9cc`
- **版本**：`v1.0.0`
- **开始**：`2026-12-13T09:00:24Z`
- **结束**：`2026-12-13T09:00:32Z`
- **环境**：`Linux 5.15.0-139-generic x86_64`；`go version go1.26.12 linux/amd64`
- **结论**：**PASS**

本记录由 `scripts/ops-drill-walkthrough.sh` 生成，覆盖 [`RUNBOOK.md` §6.7](../RUNBOOK.md#67-演练-sop一键) 的桌面走查矩阵。

> 本次使用缩小参数：`workers=2 renewals=1 ca_pool=2 fail_ca_round=1 bench_certs=200 bench_workers=16`。
> `alert-chain` 由 `deploy/ops-drill.sh` 固定为 3 CA x 2 轮；缩小参数只作用于
> rotation-storm 与 bench-smoke，因此本记录只验证流程与报告契约，不作为容量结论。

## 1. 走查步骤

| 步骤 | 结果 | 证据 |
|---|---|---|
| `docs-and-cli` | **PASS** | RUNBOOK §6.5–§6.7, drill/deploy/README, Makefile and --help |
| `quick` | **PASS** | profile=quick ok=true duration=3704ms steps=[alert-chain:ok, rotation-storm:ok, bench-smoke:ok] |
| `quick-artifacts` | **PASS** | --keep retained work dir; JSON/MD/alert/rotation/bench artifacts present |
| `skip-bench` | **PASS** | profile=quick ok=true duration=1754ms steps=[alert-chain:ok, rotation-storm:ok, bench-smoke:skipped] |
| `skip-bench-cleanup` | **PASS** | skipped bench-smoke did not fail the run; auto work dir cleaned |
| `bench-only` | **PASS** | profile=quick ok=true duration=2195ms steps=[alert-chain:skipped, rotation-storm:skipped, bench-smoke:ok] |
| `failure-path` | **PASS** | non-zero exit, report ok=false, build failed, work dir retained |

## 2. ops-drill 报告摘要

| 模式 | profile / ok / 耗时 | 步骤状态 |
|---|---|---|
| quick | quick / true / 3704ms | alert-chain=ok, rotation-storm=ok, bench-smoke=ok |
| skip-bench | quick / true / 1754ms | alert-chain=ok, rotation-storm=ok, bench-smoke=skipped |
| bench-only | quick / true / 2195ms | alert-chain=skipped, rotation-storm=skipped, bench-smoke=ok |
| failure | quick / false / 1ms | build=failed |

## 3. 文档与 CLI 契约

- RUNBOOK §6.5/§6.6/§6.7、`docs/drill.md`、`deploy/README.md`、`Makefile`、`README.md` 均存在 ops drill 入口。
- `deploy/ops-drill.sh --help` 暴露 `--skip-alert`/`--skip-rotation`/`--skip-bench`/`--report-dir`/`--keep`。

## 4. 发现与说明

- 未发现阻塞问题；显式 `--skip-*` 的步骤在报告中为 `skipped`，不计为失败。
- 成功时自动 work dir 会清理；`--keep` 或失败时会保留现场，符合 RUNBOOK §6.7。
- **已记录边界**：bench-smoke 的 cert/worker 组合必须匹配 `BenchmarkRotationStorm` 的
  200/16、500/32、500/64、1000/64；其他组合会报 `produced no metrics`，不是数据面回归。
- 本走查不修改生产数据、不需要 root、systemd、DNS 或公网 ACME。

## 5. 复现

```bash
export PATH=/usr/local/go/bin:$PATH GOTOOLCHAIN=go1.26.12
scripts/ops-drill-walkthrough.sh
# 保留临时报告：
scripts/ops-drill-walkthrough.sh --keep --out /tmp/p30-ops-drill-walkthrough.md
```
