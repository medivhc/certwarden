# P50 验收：告警生命周期 API 基准复跑（50/500）

- **验收对象**：`BenchmarkAlertLifecycleSQLite` 的 50/500 并发复跑，以及与 P38 基线的对比。
- **分支**：`p50-bench-iter`。
- **基线**：`origin/main` @ `a405527`（已合并 `p49-telemetry-docs` 与
  `p50-telemetry-wiring`）。
- **验收日期**：2026-12-14。
- **结论**：**通过**。被测基准文件与 P33/P36/P38 逐字节一致；50 并发与 P38 持平或
  更好，500 并发没有可复现的代码退化，尾部停顿仍来自共享盘 I/O 争用。本项不改生产
  行为。

## 1. 范围

本次覆盖：

- 按 P33/P36/P38 相同口径复跑 `make bench-alerts BENCH_ALERT_COUNT=5`，覆盖
  create/ack/silence/resolve × 50/500 并发。
- 对 5 轮混跑中偏离基线最大的 500 并发 create/ack 做 7 轮定向复跑，区分宿主停顿与
  真实回归。
- 记录同期宿主条件（load average、根分区余量、4 KiB `fsync` 中位/P95），并把结果与
  判读写入 [`docs/benchmarks.md`](../benchmarks.md) 的《P50 告警生命周期 API 复跑
  （50/500）》。

不覆盖：修改告警生命周期生产代码、改变基准负载模型、真实 Prometheus/Alertmanager
实机抓取、真实公网 ACME/DNS。

## 2. 代码一致性与环境

`internal/store/alert_lifecycle_benchmark_test.go` 的 sha256 为
`2cd7a80139253b501a92ba57ce2ad6de6ad177eb7db635638b530ceae36aa413`，与 P36/P38
记录一致。P38 之后 `internal/alerts` / `internal/store` 只有报名 token 的 agent 名校验、
`ListCertificateExpiry` 只读投影、`EvaluateExpiry` 剩余天数下限和到期对账基准，
均不经过 `Notify`/`Acknowledge`/`Silence`/`Resolve` 热路径。

环境：12th Gen Intel Core i7-12700（20 逻辑线程）、Linux、Go 1.26.12、共享主机；
根分区使用率 99%、可用约 4.0 GiB。采样窗口 UTC 2026-12-13 19:49–19:52，load average
约 3.7–9.5；同期 4 KiB `fsync` 中位 **7.55 ms**、P95 **7.80 ms**（P38 为
13.85/28.10 ms）。宿主上有其他租户的基准进程并行运行。

## 3. 命令

```bash
make bench-alerts BENCH_ALERT_COUNT=5
go test ./internal/store -run '^$' \
  -bench 'BenchmarkAlertLifecycleSQLite/(ack|create)/c500$' \
  -benchtime=1x -count=7
```

## 4. 结果

5 轮中位（完整表格与 p95 最大/吞吐区间见 `docs/benchmarks.md`）：

| 操作 | 并发 | p50 中位 | 吞吐中位 | 与 P38 Δ p50 | 与 P38 Δ 吞吐 |
|---|---:|---:|---:|---:|---:|
| create | 50 | 4.83 ms | 3,236/s | -3.5% | +0.3% |
| ack | 50 | 4.08 ms | 2,118/s | -25.0% | +9.8% |
| silence | 50 | 0.72 ms | 8,056/s | -15.8% | +87.3% |
| resolve | 50 | 4.24 ms | 1,940/s | -3.4% | -4.8% |
| create | 500 | 160.54 ms | 2,405/s | +2.9% | -1.9% |
| ack | 500 | 192.80 ms | 1,765/s | +12.7% | -12.6% |
| silence | 500 | 58.59 ms | 4,797/s | -0.0% | -0.7% |
| resolve | 500 | 186.49 ms | 1,831/s | -3.4% | +3.7% |

500 并发 create/ack 定向 7 轮中位：

| 操作 | p50 中位 | p95 中位 | 吞吐中位 | 与 P38 Δ p50 | 与 P38 Δ 吞吐 |
|---|---:|---:|---:|---:|---:|
| create | 171.4 ms | 398 ms | 2,379/s | +9.9% | -2.9% |
| ack | 153.1 ms | 481 ms | 2,192/s | -10.5% | +8.5% |

判读：

- 50 并发全部持平或更好；silence 的 P38 中位被一轮 1.22 s 停顿压低，本轮无同级停顿。
- 500 并发 create/silence/resolve 在 ±4% 内；ack 的 5 轮中位偏高由两轮约 2.0 s 的
  p95 停顿造成，7 轮定向复跑回落到 153.1 ms / 2,192 ops/s，低于 P38，不构成回归。
- 本轮 fsync 明显好于 P38，但 500 并发 p50 仍在 150–190 ms，说明该档 p50 由单写者
  排队决定；fsync 改善体现在 50 并发和低分位吞吐。
- 尾部（500 并发 p95 中位 0.26–0.61 s、单轮 1.6–2.1 s 停顿）仍由共享盘争用主导。

## 5. 门禁

- `gofmt -l .`：无输出。
- `go build ./...`、`go vet ./...`：通过。
- `go test ./... -count=1`：通过。
- `make docs-consistency`：通过。
- `deploy/pre-release-check.sh --allow-dirty`：通过。

## 6. 残留风险

- 基准仍是共享开发机的一次测量，绝对值受宿主 I/O 争用影响；500 并发 p50 在 ±15%
  内波动时不能单独作为回归判据，需结合定向复跑与代码差异。
- 本轮只覆盖告警生命周期 API，不代表真实 Prometheus 抓取、Alertmanager 路由或公网
  ACME/DNS 路径；这些仍按 `docs/MONITORING.md`、`docs/DEPLOY.md` 与
  `docs/REAL-ACME-SMOKE.md` 执行。
