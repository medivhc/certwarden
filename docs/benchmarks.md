# Certwarden 压力与规模基准

本文记录证书续期、SQLite 存储与持久化写入路径的基准数据，并据此给出容量建议。
基准代码位于：

- `internal/store/benchmark_test.go`：大规模 store 扫描、到期续期查询、点查、版本写入
- `internal/store/alert_lifecycle_benchmark_test.go`：告警生命周期 API（create/ack/silence/resolve）
  在 50/500 并发下的 p50/p95 与吞吐（SQLite StateStore 生产路径）
- `internal/certrepo/benchmark_test.go`：单次续期落盘（校验 + 私钥封装 + fsync + SQLite）、
  100 并发签发吞吐（`BenchmarkConcurrentIssuance100`）
- `internal/certrepo/validation_benchmark_test.go`：100/500/1000 张签发结果的校验路径
  （PEM 解析、私钥匹配、SAN 匹配、有效期、链签名）
- `internal/renewal/benchmark_test.go`：多证书并发续期端到端吞吐、100 张批量续期
  （`BenchmarkBatchRenewal100`）、`ProcessDue` 并发规模扫描
  （`BenchmarkBatchRenewalScale`）、调度扫描
- `internal/renewal/storm_benchmark_test.go`：`ProcessDue` 8/16/32/64 并发扫描
  （`BenchmarkBatchRenewalHighConcurrency`）与 500/1000 张到期续期风暴
  （`BenchmarkRenewalStorm`）
- `internal/drill/benchmark_test.go`：100/500/1000 张证书的多 CA 轮换规模与时延
- `internal/drill/storm_benchmark_test.go`：200/500/1000 张证书、16/32/64 worker 的
  3-CA 轮换风暴（`BenchmarkRotationStorm`）
- `internal/drill/iter_benchmark_test.go`：1/3/5/8 个 CA 的并发轮换对比
  （`BenchmarkMultiCARotationConcurrent`）、250/1000/2000 张证书的并发轮换规模
  （`BenchmarkMultiCertRotationScale`），以及 100/500/1000 张常备三档
  （`BenchmarkMultiCertRotationTiers`）

> 适用版本：`v1.0.0`（以仓库根目录 [`VERSION`](../VERSION) 为准）。
> 最近复测：2026-12-13（UTC 2026-12-12 16:28 起）。多 CA 轮换/校验规模基准基于
> `origin/main` @ `9d3edd7`（已含 p19 轮换迭代）；v1.0.0 基线基于 `3b074e3`。
> p22 签发/批量续期复测：2026-12-13（UTC 2026-12-12 18:28 起），基于
> `origin/main` @ `d232006`。
> p25 规模基准复跑：2026-12-13（UTC 2026-12-12 20:13 起），基于
> `origin/main` @ `0ff028d`（p24 文档审计后），本轮 fsync 中位 **7.47 ms**、
> P95 **7.70 ms**，结果见《P25 规模基准复跑（低延迟盘对照）》。
> p25 并发/轮换规模迭代：2026-12-13（UTC 2026-12-12 20:38 起），基于
> `origin/main` @ `0ff028d`（p24 文档审计后）。本轮磁盘 fsync 中位 **14.68 ms**、
> P95 **521.85 ms**，明显差于历史基线；结果与 p20/p22/p23 无吞吐回归，离群值单独
> 记录在《p25 并发与轮换规模迭代》。
> p26 高并发/轮换风暴复测：2026-12-13（UTC 2026-12-12 21:05 起），基于
> `origin/main` @ `0ff028d`（p23/p24 已合入）；同期 fsync 中位 **7.28 ms**、
> P95 **7.81 ms**，结果见《p26 高并发与轮换风暴复测》。
> p26 多 CA/多证书并发轮换扩展：2026-12-13（UTC 2026-12-12 22:29 起），基于
> `origin/main` @ `9feaf62`（p25/p26 已合入）；共享盘多次出现约 2 s 的 fsync 停顿，
> 结论以 p50 和无停顿轮次为准，结果见《p26 多 CA / 多证书并发轮换规模迭代》。
> p29 多证书并发轮换三档：2026-12-13（UTC 2026-12-13 01:21 起），基于
> `origin/main` @ `57c48bc`（p28/p29 已合入）；共享盘 4 KiB fsync 中位 **10.09 ms**、
> P95 **474.17 ms**，load average 1.9–3.4；结果见
> 《p29 多证书并发轮换三档（100/500/1000）》。
> p33 告警生命周期 API 并发基准：2026-12-13（UTC 2026-12-13 04:00 起），基于
> `origin/main` @ `4d47ef9`；50/500 并发下的 create/ack/silence/resolve p50/p95
> 与吞吐见《P33 告警生命周期 API 并发基准（50/500）》。本轮为该 API 首次基线。
> p36 告警生命周期 API 复跑：2026-12-13（UTC 2026-12-13 05:00 起），基于
> `origin/main` @ `a3ce9f1`（p33-bench-iter/p34/p35 已合入）；同口径 50/500 并发
> 复跑结果及与 P33 的对比见《P36 告警生命周期 API 复跑（50/500）》，同期 load
> average 约 2.1–6.6。
> p38 告警生命周期 API 复跑：2026-12-13（UTC 2026-12-13 06:31 起），基于
> `origin/main` @ `2b44807`；同口径 50/500 并发、`-count=5` 的 p50/p95/吞吐及与
> P36 的对比见《P38 告警生命周期 API 复跑（50/500）》，同期 load average 约
> 4.6–6.7，4 KiB fsync 中位 **13.85 ms**、P95 **28.10 ms**。
> p50 告警生命周期 API 复跑：2026-12-13（UTC 2026-12-13 19:49 起），基于
> `origin/main` @ `a405527`（p49/p50-telemetry-wiring 已合入）；同口径 50/500 并发、
> `-count=5`，另对 500 并发 create/ack 做 7 轮复跑；同期 load average 约 3.7–9.5，
> 4 KiB fsync 中位 **7.55 ms**、P95 **7.80 ms**。结果见
> 《P50 告警生命周期 API 复跑（50/500）》。
> p53 签发与批量续期复跑：2026-12-13（UTC 2026-12-13 23:21 起），基于
> `origin/main` @ `13b7a4f`（p51 安全加固、p52-contract/p52-ops-iter、cw-next-sec
> 已合入）；同 P25 口径 `make bench-issue BENCH_ISSUE_COUNT=5`，同期 load average
> 约 1.6–2.7，4 KiB fsync 中位 **7.10 ms**、P95 **7.70 ms**。结果见
> 《P53 签发与批量续期复跑（100 并发 / 100 张）》。
> p61 运维阈值与基准复跑：2026-12-19（UTC 08:46 起），基于 `origin/main` @
> `b3d4fa6`（p60 已合入）、Go 1.26.12；复跑 `make bench`、`make bench-issue
> BENCH_ISSUE_COUNT=5`、`make bench-alerts`、`make bench-reconcile` 与
> `make bench-agent-lifecycle`。同期 load average 约 3.7–8.2，4 KiB fsync 中位
> **14.56 ms**、P95 **25.12 ms**，结果见《P61 运维阈值与基准复跑（2026-12-19）》。
> p62 发布预检与基准复跑：2026-12-19（UTC 09:55 起），基于 `origin/main` @
> `2ce96c0`（p61 已合入）、Go 1.26.12；复跑 `make bench-issue BENCH_ISSUE_COUNT=5`、
> `make bench-alerts`、`make bench-reconcile` 与 `make bench-agent-lifecycle`。同期
> load average 约 7.4，4 KiB fsync 中位 **7.15 ms**、P95 **13.77 ms**，但签发 5 轮中
> 仍出现两次约 1.96 s 的共享盘停顿；结果见《P62 发布预检与基准复跑（2026-12-19）》。
> p63 回滚演练与基准复跑：2026-12-19（UTC 11:58 起），基于 `origin/main` @
> `5c91cfb`（p62 已合入）、Go 1.26.12；复跑 `make bench-issue BENCH_ISSUE_COUNT=5`、
> `make bench-agent-lifecycle`、`make bench-reconcile` 与 `make bench-alerts`，并对
> reconcile/issue 复跑一轮以隔离共享盘停顿。同期 load average 约 8.6，4 KiB fsync 中位
> **7.10 ms**、P95 **8.48 ms**，但首轮续期 5 轮中仍出现一次 13.4 s 停顿；结果见
> 《P63 升级回滚与基准复跑（2026-12-19）》。
> p64 告警升级演练与基准复跑：2026-12-19（UTC 13:16 起），基于 `origin/main` @
> `87d9592`（p63 已合入）、Go 1.26.12；复跑 `make bench-issue BENCH_ISSUE_COUNT=5`、
> `make bench-agent-lifecycle`、`make bench-reconcile` 与 `make bench-alerts`，并对全组
> 复跑一轮以隔离共享盘停顿。同期 load average 约 11.7–17.5，4 KiB fsync 中位
> **151.52 ms**、P95 **1,859.38 ms**，首轮仍出现 2.37–19.1 s 落盘停顿；结果见
> 《P64 告警升级 CLI 演练与基准复跑（2026-12-19）》。
> p65 看板演练与基准复跑：2026-12-19（UTC 14:08 起），基于 `origin/main` @
> `ede1552`（p64 已合入）、Go 1.26.12；复跑 `make bench-issue BENCH_ISSUE_COUNT=5`、
> `make bench-agent-lifecycle`、`make bench-reconcile` 与 `make bench-alerts`。同期 load
> average 约 11.5–13.6，根分区使用率 92%，4 KiB fsync 中位 **7.44 ms**、P95 **22.50 ms**；
> 续期仍出现一次 9.99 s 离群，结果见《P65 看板发布 CLI 演练与基准复跑（2026-12-19）》。
> p66 审计归档/保留演练与基准复跑：2026-12-19（UTC 15:15 起），基于 `origin/main` @
> `daadceb`（p65 已合入）、Go 1.26.12；首轮（15:09–15:11）受共享盘停顿影响后复跑
> `make bench-issue BENCH_ISSUE_COUNT=5`、`make bench-agent-lifecycle`、`make bench-reconcile`
> 与 `make bench-alerts`。复跑同期 load average 约 3.0–4.8，根分区使用率 93%，4 KiB fsync
> 中位 **7.18 ms**、P95 **7.70 ms**；续期仍有两轮约 2.6 s 离群，结果见
> 《P66 审计归档/保留 CLI 演练与基准复跑（2026-12-19）》。
> 数据来自共享开发机的一次测量，用于判断量级和瓶颈，不作为 SLA 或采购承诺。
> ACME/CA/DNS 网络耗时被 in-process issuer 替代，因此结果代表**本地控制面**上限。

## v1.0.0 复测摘要

与 P5 基线相比，Store 扫描、单次落盘和调度扫描基本一致（差异在共享磁盘抖动范围内）；
到期查询和并发吞吐对 fsync 延迟更敏感。所有数据表已替换为 v1.0.0 复测值。

| 指标 | P5 基线 | v1.0.0 复测 | 说明 |
|---|---:|---:|---|
| 50k 证书续期扫描 | 263 ms | 265 ms | 线性扫描，基本不变 |
| 50k 到期任务查询（`LIMIT 100`） | 0.44 ms | 1.11 ms | 仍为毫秒级，受缓存/负载影响 |
| 单次落盘（2 SAN） | 46–57 ms | 48.0 ms | fsync 主导 |
| 16 并发续期吞吐 | 103.9/s | 89–91/s | `-count=2` 复测区间；先前单轮测量为 112/s |
| 5k 证书调度 Tick | 280 ms | 279 ms | 约 55.9 µs/证书 |

> 首次并发基准的 1 worker 出现 175 ms/op 的磁盘抖动离群值；`-count=2` 复测回到
> 53–60 ms/op，与单次落盘基准一致。下表采用复测区间，未计入该离群值。
> 需要更稳定的对比时使用 `make bench BENCH_COUNT=3`，并保持机器空闲。

## 测试环境

| 项目 | 值 |
|---|---|
| CPU | 12th Gen Intel(R) Core(TM) i7-12700（12 核 / 20 线程） |
| 内存 | 31 GiB，共享开发机，未隔离；v1.0.0 复测时 load average 约 1–3，p20 轮换基准期间同机有其他负载，峰值约 25；p22 批量基准时约 1.4；p25 复跑期间 1.6–4.7，峰值约 4.9；p26 高并发/风暴期间 1.2–1.4 |
| 磁盘 | ext4 + NVMe，共享 I/O；v1.0.0/p20 复测使用率 99%、可用约 3.3 GiB，p22 复测使用率 100%、可用约 1.1 GiB，p25 复跑使用率 98%、可用约 4.7 GiB，p26 复测使用率 99%、可用约 4.1 GiB |
| 内存 | 31 GiB，共享开发机，未隔离；v1.0.0 复测时 load average 约 1–3，p20 轮换基准期间同机有其他负载，峰值约 25；p22 批量基准时约 1.4；p25 两轮复跑期间 1.2–4.7，峰值约 4.9 |
| 磁盘 | ext4 + NVMe，共享 I/O；v1.0.0/p20 复测使用率 99%、可用约 3.3 GiB，p22 复测使用率 100%、可用约 1.1 GiB，p25 两轮复跑使用率 98%、可用约 4.7–5.7 GiB |
| OS | Linux amd64 |
| Go | go1.26.12（p61 起；v1.0.0 历史基线为 go1.25.5） |
| SQLite | `modernc.org/sqlite`，WAL，`synchronous=NORMAL`，`MaxOpenConns(1)` |
| 文件持久化 | 每个证书版本 5 个文件并行写入并逐文件 `fsync`；常规续期另加 2 次目录 `fsync`（首次创建证书目录再 +1），共 7 次 |

该机器单次 4 KiB 文件 `fsync` 实测（100 次）：中位数 **7.48 ms**，P95 **8.96 ms**，
均值 **7.79 ms**，明显高于空闲 NVMe。p26 复测时为中位 **7.28 ms**、P95 **7.81 ms**。
持久化密集型基准主要受此影响，绝对值会随磁盘/云盘 fsync 延迟大幅变化，但相对趋势可复用。
作为对照，`/dev/shm` 上同样操作的 `fsync` 约 0.3 µs，说明瓶颈在真实块设备而非系统调用本身。

p25 复跑前用同一方法复测，100 次 4 KiB `fsync` 为：中位 **14.68 ms**、P95
**521.85 ms**、均值 **82.73 ms**。尾部比历史基线差一个数量级，因此本轮出现
1.9 s 签发批次和 11.8 s 轮换批次离群值；这是磁盘队列抖动，不是代码回归。

## 复现命令

```bash
export PATH=/home/appen/go1.25.5/go/bin:$PATH

# 一次跑完四组基准（可用 BENCH_COUNT=3 增加采样轮数）
make bench

# 等价的手工命令
go test ./internal/store    -run '^$' -bench .                     -benchtime=20x -count=1
go test ./internal/certrepo -run '^$' -bench .                     -benchtime=20x -count=1
go test ./internal/renewal  -run '^$' -bench 'BenchmarkConcurrentRenewal' -benchtime=60x -count=1
go test ./internal/renewal  -run '^$' -bench 'BenchmarkSchedulerTick'     -benchtime=10x -count=1

# 多 CA 轮换规模基准：每批 100/500/1000 张，一批算一次迭代，默认 -count=3
make bench-rotation
# 等价（单批可能耗时数十秒，1x 是刻意的）
go test ./internal/drill -run '^$' -bench 'BenchmarkMultiCARotationScale' -benchtime=1x -count=3

# 100 并发签发 + 100 张批量续期；一批算一次迭代，默认 -count=3
make bench-issue
# 等价
go test ./internal/certrepo -run '^$' -bench 'BenchmarkConcurrentIssuance100' -benchtime=1x -count=3 -benchmem
go test ./internal/renewal  -run '^$' -bench 'BenchmarkBatchRenewal100'      -benchtime=1x -count=3 -benchmem

# 生产 ProcessDue 路径的并发规模扫描（1/4/8/16/32 路），一批算一次迭代
go test ./internal/renewal -run '^$' -bench 'BenchmarkBatchRenewalScale' -benchtime=1x -count=3

# p26 高并发 + 风暴：ProcessDue 8–64 并发、500/1000 张续期、3-CA 轮换风暴
make bench-storm
# 等价
go test ./internal/renewal -run '^$' -bench 'BenchmarkBatchRenewalHighConcurrency' -benchtime=1x -count=3
go test ./internal/renewal -run '^$' -bench 'BenchmarkRenewalStorm'                -benchtime=1x -count=3
go test ./internal/drill   -run '^$' -bench 'BenchmarkRotationStorm'               -benchtime=1x -count=3

# p26/p29 多 CA/多证书并发轮换：1/3/5/8 CA、250/1000/2000 张与 100/500/1000 三档
make bench-multica
# 等价
go test ./internal/drill -run '^$' -bench 'BenchmarkMultiCARotationConcurrent' -benchtime=1x -count=5
go test ./internal/drill -run '^$' -bench 'BenchmarkMultiCertRotationScale'    -benchtime=1x -count=5
go test ./internal/drill -run '^$' -bench 'BenchmarkMultiCertRotationTiers'    -benchtime=1x -count=5
```

> `make bench` 的 certrepo 部分会同时运行 `BenchmarkValidateIssuedScale`
> （100/500/1000 张的校验路径）；轮换基准单独放在 `make bench-rotation`，
> 避免每次发布检查都触发 1000 张证书的 fsync 密集写入。

> 日常只验证“能跑”用 `make ops-drill`（[`RUNBOOK.md` §6.7](RUNBOOK.md#67-演练-sop一键)）：
> 它跑小规模的 `BenchmarkRotationStorm` smoke，不用于容量结论；容量数字仍以本页的
> `make bench-storm` 中位数和区间为准。

> `-run '^$'` 跳过普通测试，只跑 benchmark。基准会创建临时 SQLite 库和证书文件，
> 建议在接近生产数据盘的本地 SSD 上执行，并避免与其他 I/O 密集任务并发。
> 这些基准不进入 CI（绝对耗时依赖宿主磁盘），只用于容量评估和发布前的人工检查。

## Store 规模基准

`BenchmarkStoreListExpiring` 模拟续期扫描：一次取回窗口内全部活跃证书。

| 证书数 | 耗时 | 内存分配 | allocs/op |
|---:|---:|---:|---:|
| 1,000 | 5.00 ms | 1.19 MB | 44 k |
| 10,000 | 54.3 ms | 12.1 MB | 440 k |
| 50,000 | 265 ms | 61.0 MB | 2.2 M |

`BenchmarkStoreListDueRenewals` 取到期续期任务（`LIMIT 100`，走索引）：

| renewal 行数 | 耗时 |
|---:|---:|
| 1,000 | 0.29 ms |
| 10,000 | 1.24 ms |
| 50,000 | 1.11 ms |

其余点操作（50,000 证书库，`BenchmarkStoreGetCertificate` 与
`BenchmarkStoreSaveCertificateVersion`）：

| 操作 | 耗时 | 内存分配 | allocs/op |
|---|---:|---:|---:|
| `GetCertificate` | 16.9 µs | 2.18 KB | 70 |
| `SaveCertificateVersion`（仅 DB 事务，不含文件） | 0.185 ms | 8.68 KB | 210 |

结论：

- 扫描成本**线性**于窗口内证书数，约 5.3 µs/证书；到 50k 仍是亚秒级。
- 到期任务查询与表规模基本无关（0.3–1.2 ms），瓶颈在索引与 `LIMIT`，不在数据量。
- 每次扫描会为全部命中证书分配内存（50k 约 61 MB），大库需关注 GC 峰值。

## 单次续期落盘基准

`BenchmarkSaveIssuedVersion` 走完整生产路径：证书/私钥校验、AES-256-GCM
私钥封装、5 个文件 `fsync`、3 次目录 `fsync`（v1.0.0 基线，共 8 次）、版本与
current 指针事务。`BenchmarkSaveIssuedVersionsSizes` 在同一路径上对比 1 个和 100 个 SAN。

| 场景 | 耗时 | 内存分配 |
|---|---:|---:|
| 2 个 SAN | 48.0 ms | 56 KB / 935 allocs |
| 1 个 SAN | 49.9 ms | 55 KB / 913 allocs |
| 100 个 SAN | 53.8 ms | 187 KB / 2.5 k allocs |

> 上表是 v1.0.0 基线（8 次同步）；p23 起 5 个文件并行 `fsync`，常规续期只同步
> staging 与版本父目录（7 次），批量数据见《p23 并发与落盘调优复测》。

结论：

- 时间由 **fsync 次数**主导，SAN 数量从 1 增到 100 对耗时没有显著影响（约 +8%）。
- 在文件 fsync 中位数 7.18 ms 的磁盘上，当时约 8 次同步写解释了几乎全部耗时；
  CPU/加密不是瓶颈。
- 若更换为低延迟本地 SSD，该路径可降到数毫秒量级（需以目标环境实测为准）。
- 生产使用网络盘/高延迟云盘时，应按 fsync p95 而非平均值规划续期窗口与并发。

## 多证书并发续期

`BenchmarkConcurrentRenewal` 使用真实 SQLite + `certrepo` 布局，每轮执行：
`Schedule` → `Execute`（签发、加密、落盘、更新 renewal 行）。证书池 256，
并发数小于池大小，避免同一证书并发续期触发唯一索引。

下表左半是 v1.0.0（p23 之前，串行落盘）基线，右半是 p25 在 `main` @ `0ff028d`
上的 `-benchtime=60x -count=3` 区间：

| workers | v1.0.0 单次 | v1.0.0 吞吐 | p25 单次 | p25 吞吐 |
|---:|---:|---:|---:|---:|
| 1 | 53–60 ms | 17–19 renewals/s | 26.9–30.1 ms | 33.2–37.1 renewals/s |
| 4 | 29–34 ms | 30–35 renewals/s | 13.2–14.0 ms | 71.5–75.6 renewals/s |
| 8 | 18–20 ms | 49–57 renewals/s | 9.5–10.1 ms | 99.4–105.6 renewals/s |
| 16 | 11.0–11.2 ms | 89–91 renewals/s | 6.9–7.0 ms | 142.2–145.2 renewals/s |

结论：

- p23 的并行文件 `fsync`、`mkdir` 快路径和 7 次同步把同一 worker 数下的吞吐抬高
  约 **1.9–2.1×**；单 worker 从约 55 ms 降到约 28 ms，与单次落盘基准一致，说明
  调度与状态更新仍不是瓶颈。
- 16 并发相对单并发约 **4×**，低于线性：SQLite 单写连接 + fsync 串行化。
  每轮分配约 1.25–1.30 k allocs，workers 从 1 增到 16 基本不变，未观察到按并发
  放大的泄漏。
- 本机 16 worker 已达 **142–145 renewals/s**；走真实 `ProcessDue` 路径时 16 路约
  146/s、32 路约 182/s（见下节）。继续加 worker 仍受目标盘 fsync P95 与 SQLite
  单写连接限制，生产默认 `renewal.concurrency: 8` 仍是保守起点，调高前先测目标
  盘的 p99 和 CA 配额。

## 签发吞吐与批量续期（p22 复测）

p22 新增两个面向发布和扩容检查的批量基准，均使用 `-benchtime=1x -count=3`，
一次迭代就是一批 100 张证书：

- `BenchmarkConcurrentIssuance100`：100 个 goroutine 同时签发新证书。每张执行
  in-process 密钥/证书生成 → 校验 → AES-GCM 私钥封装 → 5 个文件与目录 `fsync` →
  SQLite 插入证书/版本行。不含 ACME 网络、CA 等待和 DNS。
- `BenchmarkBatchRenewal100`：准备 100 张已到期证书，逐张 `Schedule` 后由生产
  `ProcessDue` 执行 100 条续期（p22 时为串行循环，p23 起为受控并发，见下一节），
  覆盖调度、签发、落盘、版本切换和 renewal 历史。

测试环境同上；共享磁盘在复测期间仍有抖动，以下优先看中位数和区间。

### 签发与批量续期耗时

| 场景 | 3 次批次耗时 | 中位数 | 单证书 | 吞吐 |
|---|---|---:|---:|---:|
| 100 并发签发 | 277.5 / 279.9 / 293.0 ms | 279.9 ms | 2.80 ms | 341–360 certs/s（中位 357.3/s） |
| 100 张批量续期（p22 基线，串行 `ProcessDue`） | 5.29 / 5.51 / 8.84 s | 5.51 s | 55.1 ms | 18.2 renewals/s（区间 11.3–18.9/s） |

结论：

- **并发签发能重叠 fsync 等待**。100 路并发达到约 **357 certs/s**（另一次单轮验证
  306.9 ms / 325.9 certs/s，量级一致），相比单次落盘约 48 ms（≈20/s）提升约 18 倍；
  但仍受 SQLite 单写连接和磁盘队列限制，不能线性外推。
  该数字只代表本地控制面，生产签发的上限仍是 ACME/CA 限流与 DNS 传播。
- **批量续期在 p22 的串行路径上约 5.3–5.5 秒/100 张**（≈18/s），与本仓库既有
  “16 并发续期 89–91/s”“单并发约 5 秒/100 张”一致。p23 已将 `ProcessDue` 改为
  默认 8 并发的受控 worker pool，并压缩落盘同步点，实测降到 0.86–0.93 s/100 张，见下节。
- 3 次批量采样中出现 8.84 s 离群值，另一次单轮验证为 7.41 s，均符合共享磁盘 fsync
  抖动的历史观察；容量评估应使用中位数并记录磁盘 p99，而不是单次均值。

### 内存占用

`-benchmem` 的 `B/op` 是一批 100 张的累计分配；峰值 RSS 用 `/usr/bin/time -v`
直接运行编译后的测试二进制测得，包含 Go runtime、SQLite 和测试夹具，不是长期常驻内存。

| 场景 | 每批累计分配 | 每证书累计分配 | allocs/批 | 峰值 RSS |
|---|---:|---:|---:|---:|
| 100 并发签发 | 5.74–6.42 MB | 57–64 KB | 89.7 k–90.7 k | 25.7 MB |
| 100 张批量续期 | 6.66–6.71 MB | 66.6–67.1 KB | 127 k | 24.5 MB |

两条批量路径的瞬时峰值都在 **25 MB 左右**，明显低于 50k 证书一次续期扫描的
约 61 MB 分配；批量续期的主要成本仍是逐张 fsync，而不是堆内存。

## p23 并发与落盘调优复测

p23 在不改变持久化语义的前提下做了三项调整：

1. `ProcessDue` 从逐条串行改为受控 worker pool，默认并发 8，可用
   `renewal.concurrency` 配置（1–64）。
2. `certrepo.writeVersion` 并行写入并 `fsync` 5 个版本文件，让同一批写入共享
   文件系统 journal commit。
3. 目录创建走单次 `mkdir` 快路径；`certs` 根目录只在首次创建证书目录时同步，
   常规续期少一次目录 `fsync`。

复测在同一台机器、同一磁盘状态下先跑改动前基线，再跑优化后代码，命令均为
`make bench-issue`（`-benchtime=1x -count=3`）。由于共享盘抖动，仍以中位数为主：

| 场景 | 基线 3 次 | 基线中位 | p23 后首轮 | p23 后复测 | 提升（中位） |
|---|---:|---:|---:|---:|---:|
| 100 并发签发 | 266 / 288 / 347 ms | 288 ms | 154 / 168 / 251 ms（中位 168） | 196 / 219 / 279 ms（中位 219） | 1.3–1.7×（346.7 → 457–596 certs/s） |
| 100 张批量续期 | 5.26 / 5.31 / 10.51 s | 5.31 s | 0.82 / 0.86 / 0.94 s（中位 0.86） | 0.92 / 0.93 / 0.96 s（中位 0.93） | 5.7–6.2×（18.8 → 106–117 renewals/s） |

- 批量续期单张从约 52.6 ms 降到 8.6–9.3 ms；签发单张从 2.88 ms 降到 1.7–2.2 ms。
- 批量续期的提升主要来自 8 路续期重叠 fsync 等待；签发基准没有 worker pool，
  1.3–1.7× 来自并行文件 `fsync`、去掉重复目录同步和 `mkdir` 快路径。
- `strace -c` 显示优化后一批续期的 fsync 累计等待仍在秒级，但 8 个 worker 让等待
  重叠，墙钟时间因此下降；CPU 和 SQLite 事务不是瓶颈。
- 并发不是越大越好。p23 复测时 16 worker 在当时的共享盘状态下会放大队列争用，
  默认 8 是本地基准与 CA 限流之间的折中；p25 在 fsync 尾部更差的磁盘上又测到
  16/32 路仍有收益（见《p25 并发与轮换规模迭代》），因此应以目标盘的实测 p99
  为准，不要照搬单次最好成绩。

调优建议：

- 生产保持默认 `renewal.concurrency: 8`；只有在确认 CA 配额、DNS 传播和磁盘
  fsync p99 都有余量时再调高。p25 的 16/32 路数据说明“不超过 16”不是硬上限，
  但默认值仍应保守。
- 若磁盘 fsync 很慢，优先换本地 SSD 或独占数据盘，而不是继续加并发。
- `renewal.concurrency: 1` 可恢复 p22 的逐条串行行为，便于对照排障。

> 这些数字是本地控制面基准，不含 ACME 网络、CA 等待和 DNS 传播；生产批量续期
> 的实际吞吐仍由 CA 限流决定。

## 调度扫描

`BenchmarkSchedulerTick` 在稳态下（每证书已有 active renewal，`Schedule`
幂等返回）测量一次完整扫描：

| 证书数 | 每次 Tick | 内存分配 | allocs/op |
|---:|---:|---:|---:|
| 1,000 | 55.9 ms | 7.05 MB | 235 k |
| 5,000 | 279 ms | 35.3 MB | 1.17 M |

约 **55.9 µs/证书**。按默认 5 分钟扫描周期：

| 证书数 | 预计 Tick | 每 5 分钟占用 |
|---:|---:|---:|
| 10,000 | ~0.56 s | 0.19% |
| 50,000 | ~2.8 s | 0.93% |
| 100,000 | ~5.6 s | 1.9% |

## 多 CA 轮换规模基准（p19 迭代）

`BenchmarkMultiCARotationScale` 复用 p19 的轮换语义：3 个本地 CA 按证书轮转，
每张证书执行 `Schedule` → `Execute`（本地 CA 签发 → `certrepo` 校验/私钥封装 →
5 个文件 + 2 次目录 `fsync`（首次创建证书目录再 +1，共 7 次）→ SQLite 版本/current
指针 → renewal 历史）。
调度、校验和落盘都走生产代码路径，只有 CA 签名是进程内本地 CA。
`BenchmarkValidateIssuedScale` 单独测量 `SaveIssued` 的校验段：
PEM 解析、私钥匹配、SAN 匹配、有效期和链签名。

> 本节是 p20 的历史基线；p23 落盘调优后的 p25 两轮复跑见下两节：轮换 26–37 ms/张，
> 校验在低延迟盘对照为 103–147 µs/张，另一时段为 79–80 µs/张。

```bash
make bench-rotation   # = go test ./internal/drill -run '^$' \
                      #   -bench BenchmarkMultiCARotationScale -benchtime=1x -count=3
```

### 轮换时延

一次迭代轮换整批证书；下表为 `-count=5` 的中位数：

| 证书数 | 整批耗时 | 单张轮换 | 吞吐 | 分配/张 |
|---:|---:|---:|---:|---:|
| 100 | 5.03 s | 50.3 ms | 19.9 rotations/s | 1421 allocs / 78.5 KB |
| 500 | 29.5 s | 58.9 ms | 17.0 rotations/s | 1421 allocs / 78.4 KB |
| 1,000 | 62.9 s | 62.9 ms | 15.9 rotations/s | 1421 allocs / 78.5 KB |

> 同批采样区间：100 张 50.0–102.6 ms，500 张 56.5–60.7 ms，1000 张 61.3–73.1 ms。
> 100 张批次更容易被短时磁盘抖动放大；500/1000 的中位数更稳定。
> 单张耗时随规模略升来自 WAL checkpoint 与页缓存压力，不是算法复杂度变化。

### 校验时延

`BenchmarkValidateIssuedScale`（`-count=5` 中位数）：

| 证书数 | 整批耗时 | 单张校验 | 吞吐 | 分配/张 |
|---:|---:|---:|---:|---:|
| 100 | 8.19 ms | 81.9 µs | 12.2 k certs/s | 212 allocs / 14.0 KB |
| 500 | 41.1 ms | 82.2 µs | 12.2 k certs/s | 212 allocs / 14.0 KB |
| 1,000 | 79.7 ms | 79.7 µs | 12.6 k certs/s | 212 allocs / 14.0 KB |

校验严格线性（约 80 µs/张），与批量大小无关；1000 张全量校验不到 0.1 s。

### 瓶颈与优化建议

**Top1 历史瓶颈：每个版本 8 次同步写。** p22 时 `certrepo.writeVersion` 对 5 个文件逐个
`fsync`，rename 后再同步版本目录、证书目录和 certs 根目录，共 8 次。本机文件
`fsync` 中位数 7.48 ms，5 个文件即约 37 ms；再加 3 次目录同步和 SQLite 写入，
单张轮换稳定在 50–63 ms。对照：校验仅约 80 µs/张（约 0.13%），SQLite 版本事务
约 0.19 ms，本地 CA 签发为亚毫秒级。轮换吞吐因此被单盘 fsync 串行化限制在
**16–20/s**。

**p23 已落地：重叠等待 + 减少同步点。** 版本落盘现在为 7 次 `fsync`（不含 SQLite
自身的 checkpoint）：5 个文件并行写入与同步（共享 journal commit）、staging 目录、
版本父目录；只有首次创建证书目录时才额外同步 `certs` 根目录。配合默认 8 路
worker pool，单张续期均摊从约 52.6 ms 降到 8.6 ms，100 张批次从 5.31 s 降到
0.86–0.93 s。持久化语义未变：每个文件仍单独 `fsync`，rename 后再同步目录，
最后才提交 SQLite 事务。

**下一步可选：按批合并持久化。** 若要把 `7 × N` 次同步进一步降为批级同步，
可在批次边界调用一次 `syncfs(2)`（或每批一次目录 `fsync`）统一提交。注意
`syncfs` 会刷写同一文件系统上的其他脏数据，生产应让证书目录独占数据盘，或提供
可配置的 batching/durability 策略；在未验证崩溃恢复语义前不要默认启用。

> 以上为本地控制面基准；p23 起生产 `ProcessDue` 默认 8 并发（`renewal.concurrency`），
> 100 张约 0.9 s。真实批量吞吐仍应结合《多证书并发续期》《p23 并发与落盘调优复测》
> 两节与磁盘 fsync p99、CA 限流一起评估。

## p25 并发与轮换规模迭代

p25 在 `origin/main` @ `0ff028d` 上复跑并发续期、生产 `ProcessDue` 并发扫描、
100 并发签发/批量续期、多 CA 轮换与校验路径。时间为 2026-12-13
（UTC 2026-12-12 20:38–20:52），环境同上；本轮 load average 1.6–4.7，
磁盘使用率 98%、可用约 4.7 GiB，4 KiB `fsync` 中位 14.68 ms、P95 521.85 ms。
命令：

```bash
go test ./internal/renewal -run '^$' -bench 'BenchmarkConcurrentRenewal' -benchtime=60x -count=3
go test ./internal/renewal -run '^$' -bench 'BenchmarkBatchRenewalScale'  -benchtime=1x  -count=3
BENCH_ISSUE_COUNT=5 make bench-issue
make bench-rotation
```

### 并发续期（Schedule/Execute 由外部 worker 驱动）

`-benchtime=60x -count=3` 的中位数：

| workers | 单次耗时 | 吞吐 | 分配/次 |
|---:|---:|---:|---:|
| 1 | 28.4 ms | 35.2 renewals/s | 1.25 k allocs |
| 4 | 13.8 ms | 72.4 renewals/s | 1.27–1.28 k allocs |
| 8 | 9.8 ms | 102.0 renewals/s | 1.28–1.29 k allocs |
| 16 | 7.0 ms | 142.4 renewals/s | 1.29 k allocs |

- 与 v1.0.0 表相比，同一 worker 数下吞吐提高 1.9–2.1×，来自 p23 的并行文件
  `fsync` 和更少的目录同步；单 worker 已从约 55 ms 降到约 28 ms。
- 每次续期分配基本不随 worker 数变化，说明这条路径没有按并发放大的内存泄漏。

### 生产 ProcessDue 并发扫描（新增基准）

`BenchmarkBatchRenewalScale` 用真实 `ProcessDue` 跑每批 100 张到期证书，覆盖
`renewal.concurrency` 的 1/4/8/16/32 路，`-benchtime=1x -count=3` 中位数：

| workers | 整批耗时 | 单张 | 吞吐 | 分配/批 |
|---:|---:|---:|---:|---:|
| 1 | 2.86 s | 28.6 ms | 35.0 renewals/s | 127.5 k allocs / 6.7 MB |
| 4 | 1.28 s | 12.8 ms | 77.9 renewals/s | 136.6 k allocs / 7.4 MB |
| 8 | 0.92 s | 9.2 ms | 109.1 renewals/s | 137.1 k allocs / 7.5 MB |
| 16 | 0.69 s | 6.9 ms | 145.7 renewals/s | 137.6 k allocs / 7.5 MB |
| 32 | 0.55 s | 5.5 ms | 182.0 renewals/s | 137.9 k allocs / 7.7 MB |

- 与外部 worker 驱动的并发基准一致：8/16 路约 109/146 renewals/s；32 路在本轮
  fsync 尾部很差的磁盘上仍有收益。32 路有一次 2.20 s 离群（约 45.6/s），
  符合 fsync P95 521 ms 的抖动特征。
- 并发路径的每批分配从串行的 127.5 k 升到约 137 k（+8% allocs，约 +0.8 MB /
  +12% 字节），4/8/16/32 路基本持平。这是 p23 并发执行带来的固定开销，不随
  worker 数增长；换取的是 5.2× 吞吐，未发现泄漏级回归。
- 因此默认 8 仍是保守起点；若目标盘 fsync P95 很高、CA 配额充足，可按上表实测
  16/32 路收益，而不是机械地限制在 16。

### 100 并发签发与 100 张批量续期（`BENCH_ISSUE_COUNT=5`）

| 场景 | 5 次批次耗时 | 中位 | 单张 | 吞吐 |
|---|---|---:|---:|---:|
| 100 并发签发 | 193.5 / 206.9 / 213.2 ms（另两次 1.92 / 1.99 s） | 206.9 ms | 2.07 ms | 483 certs/s |
| 100 张批量续期（默认 8 路） | 0.921 / 0.928 / 0.940 / 0.946 / 0.962 s | 0.940 s | 9.40 ms | 106.3 renewals/s |

- 批量续期与 p23 的 0.86–0.96 s 一致；签发中位 207 ms 落在 p23 的 168–219 ms
  区间内，相对 p22 的 280 ms 没有回退。
- 两次约 1.9 s 的签发批次是磁盘尾部抖动，不是并发路径退化；同一轮 `fsync`
  探针的 P95 已达 522 ms。容量评估应使用中位数并同时记录磁盘 p99。
- 每批分配：批量续期约 137 k allocs / 7.4–7.8 MB；并发签发约 89–92 k allocs /
  5.6–7.6 MB，与 p22/p23 同量级。

### 多 CA 轮换 100/500/1000 张（`-count=3`）

| 证书数 | 整批耗时（中位） | 单张轮换 | 吞吐 | 分配/张 |
|---:|---:|---:|---:|---:|
| 100 | 2.97 s | 29.7 ms | 33.7 rotations/s | ~1.43 k allocs / 78.4 KB |
| 500 | 18.36 s | 36.7 ms | 27.2 rotations/s | ~1.43 k allocs / 78.4 KB |
| 1,000 | 35.39 s | 35.4 ms | 28.3 rotations/s | ~1.43 k allocs / 78.4 KB |

- 与 p23 后的 26–35 ms/张一致；1000 张中位 35.4 ms，没有随规模出现算法级回退。
- 100 张的第 3 次采样子出现 11.78 s（117.8 ms/张）离群，同一轮磁盘 `fsync`
  P95 为 522 ms；500/1000 张批次更长，尾部抖动被摊薄，中位更稳定。

### 校验路径与 Store/调度抽查

校验 `BenchmarkValidateIssuedScale`（`-benchtime=1x -count=3`，GOMAXPROCS=20）：

| 证书数 | p20 单张 | p25 单张 | p25 整批中位 | 分配/张 |
|---:|---:|---:|---:|---:|
| 100 | 81.9 µs | 80.0 µs | 8.00 ms | 212 allocs / 14.0 KB |
| 500 | 82.2 µs | 79.0 µs | 39.48 ms | 212 allocs / 14.0 KB |
| 1,000 | 79.7 µs | 78.7 µs | 78.68 ms | 212 allocs / 14.0 KB |

GOMAXPROCS=4 对照为 82.6 / 75.4 / 76.6 µs，与 p20 同量级；分配数与 p20 完全相同，
未新增校验步骤。Store 与调度抽查也落在既有区间：50k 续期扫描中位 258.5 ms
（文档 265 ms）、10k 到期查询 0.28–0.87 ms、调度 Tick 1000 张 54.4 ms /
5000 张 279.9 ms（文档 55.9 / 279 ms）。单次落盘 2 SAN 中位 24.7 ms
（p23 后 7 次同步；v1.0.0 表为 8 次同步的 48.0 ms），1/100 SAN 分别约 33.7 /
26.8 ms，受 fsync 抖动影响较大。

### 结论

- 与 p20/p22/p23 基线相比，本轮所有吞吐指标都在记录区间内或更好，**未发现需要
  修改代码的性能回归**；1.9 s 签发批次和 11.8 s 轮换批次都能用 fsync P95 522 ms
  解释。
- 修复了一处**文档回归**：原《多证书并发续期》表仍是 v1.0.0（p23 之前）的数字，
  会低估当前吞吐约 2×；已替换为 p25 实测并保留历史列。
- 新增 `BenchmarkBatchRenewalScale`，让 `ProcessDue` 的 1/4/8/16/32 路并发
  可复现；后续若 worker pool 退化回串行，该基准的 `renewals/s` 会立即暴露。
- 验证：`go build ./...`、`go vet ./...`、`go test ./...`、
  `go test -race ./internal/renewal ./internal/certrepo` 均通过。

## p26 高并发与轮换风暴复测

p26 在 p23 的受控并发与既有规模扫描基础上，把压力推到配置上限
（`renewal.concurrency` 最大 64），并新增两个“全量风暴”场景。复测于
2026-12-13（UTC 2026-12-12 21:05 起）在 `origin/main` @ `0ff028d` 上进行；
磁盘可用约 4.1 GiB（99%）、load average 1.2–1.4，同期 4 KiB `fsync`
中位 **7.28 ms**、P95 **7.81 ms**，明显好于此前共享盘高延迟时段的复跑值（曾达 14.68 ms）。

### 基线与高并发批量续期

先用 `make bench-issue` 复跑 p22/p23 基线（`-count=7`，取中位数）：

| 场景 | 7 次中位 | 区间 | 吞吐 |
|---|---:|---:|---:|
| 100 并发签发（`BenchmarkConcurrentIssuance100`） | 158 ms | 151–164 ms（一次 1.85 s 离群） | ~633 certs/s |
| 100 张批量续期（默认 8 并发，`BenchmarkBatchRenewal100`） | 934 ms | 766–954 ms | ~107 renewals/s |

与 p23 记录的 168–219 ms / 0.86–0.93 s 一致，说明本轮磁盘状态下基线没有回归。

`BenchmarkBatchRenewalHighConcurrency` 每批固定 100 条（`ProcessDue` 单次上限），
只改变 `renewal.concurrency`，`-count=7`：

| workers | 批次中位 | 区间 | 吞吐中位 | 单张续期 |
|---:|---:|---:|---:|---:|
| 8（默认） | 941 ms | 924–1007 ms（一次 4.37 s 离群） | 106.3/s | 9.41 ms |
| 16 | 670 ms | 607–689 ms | 149.3/s | 6.70 ms |
| 32 | 535 ms | 479–546 ms（一次 929 ms 离群） | 186.8/s | 5.35 ms |
| 64 | 493 ms | 362–517 ms | 202.9/s | 4.93 ms |

每批累计分配约 7.5–7.7 MB（约 75 KB/张），与 p22 的 6.7 MB 同量级，
说明加并发没有带来明显的内存放大。

### 到期续期风暴

`BenchmarkRenewalStorm` 用外部 worker 池直接驱动 `Schedule` → `Execute`，
一次迭代处理完全部 500/1000 张到期证书，不受 `ProcessDue` 每轮 100 条的限制；
除 in-process issuer 外，签发、私钥封装、落盘、版本切换和 renewal 历史都走生产路径。
`-count=5` 中位数：

| 场景 | 整批耗时 | 区间 | p50 | p95 | p99 | 吞吐 |
|---|---:|---:|---:|---:|---:|---:|
| 500 张 / 16 workers | 2.92 s | 2.63–6.73 s | 87.5 ms | 144.3 ms | 158.6 ms | 171.3/s |
| 500 张 / 32 workers | 2.64 s | 2.00–4.40 s | 163.1 ms | 212.2 ms | 283.2 ms | 189.8/s |
| 500 张 / 64 workers | 1.76 s | 1.52–6.02 s | 215.2 ms | 346.8 ms | 411.5 ms | 284.4/s |
| 1000 张 / 32 workers | 4.30 s | 4.02–8.03 s | 137.1 ms | 173.3 ms | 207.3 ms | 232.6/s |
| 1000 张 / 64 workers | 5.03 s | 4.78–6.61 s | 318.2 ms | 460.1 ms | 526.9 ms | 199.0/s |

### 3-CA 轮换风暴

`BenchmarkRotationStorm` 让 200/500/1000 张证书在 3 个本地 CA 间轮转，每个 worker
执行完整 `Schedule` → `Execute` 并校验版本号与签发 CA。与 p19 的串行
`BenchmarkMultiCARotationScale` 使用同一套落盘路径，只是把轮换并发化。
`-count=5` 中位数：

| 场景 | 整批耗时 | 区间 | p50 | p95 | p99 | 吞吐 |
|---|---:|---:|---:|---:|---:|---:|
| 200 张 / 16 workers | 1.32 s | 1.26–4.70 s | 97.9 ms | 158.0 ms | 172.3 ms | 151.0/s |
| 500 张 / 32 workers | 2.54 s | 2.40–2.56 s | 158.3 ms | 214.1 ms | 259.5 ms | 197.1/s |
| 500 张 / 64 workers | 2.74 s | 2.70–2.87 s | 337.6 ms | 520.1 ms | 592.7 ms | 182.4/s |
| 1000 张 / 64 workers | 5.18 s | 3.27–8.41 s | 318.5 ms | 477.8 ms | 536.3 ms | 192.9/s |

轮换风暴每张分配约 83 KB、2.9–7.3 k allocs，与 p19 串行轮换的单张分配一致；
并发只重叠 fsync 等待，没有改变单张成本结构。

### 结论与调优边界

- **批量续期 8 → 64 约 1.9×，明显低于线性。** 100 张批次从 941 ms 降到 493 ms，
  吞吐 106 → 203 renewals/s；16 → 64 只有 1.36×。SQLite 单写连接和共享盘队列
  仍是硬约束。
- **吞吐与尾延迟要一起看。** 500 张续期从 16 增到 64 worker，吞吐 171 → 284/s
  （1.66×），但 p99 从 159 ms 升到 412 ms（2.6×）。1000 张时 64 worker 反而比
  32 worker 慢（199 vs 233/s），p99 也更高，说明大规模突发下继续加并发会放大争用。
- **轮换风暴的甜点是 32 worker。** 500 张 / 32 worker 达到 **197 rotations/s**，
  约为 p19 串行轮换（15.9/s）的 **12×**；升到 64 worker 吞吐略降且 p95 从 214 ms
  升到 520 ms。3 个本地 CA 与 SQLite 写事务在 32 路时已接近饱和。
- **生产仍建议默认 8 并发。** 稳态续期速率远低于本地上限；只有在大批量补签、
  迁移或演练时，才临时把 `renewal.concurrency` 提到 16–32。64 只应在独占低延迟
  磁盘、CA 配额和 DNS 传播都有余量时短时使用，并同时观察磁盘 fsync p99 与
  续期失败率。
- 以上均为本地控制面数字：不含 ACME 网络、CA 等待和 DNS 传播；风暴基准直接驱动
  `Execute`，绕过 `ProcessDue` 的 100 条批次，因此吞吐高于真实调度路径。
  共享盘上单批仍有数秒级离群值（如 500 张 / 16 worker 的 6.73 s），容量评估应使用
  中位数和区间，不要按最好成绩承诺。
## P25 规模基准复跑（低延迟盘对照）

> 同一 P25 周期的并发/轮换规模迭代（fsync P95 521.85 ms）见上节；本节是低延迟盘
> （fsync 中位 7.47 ms、P95 7.70 ms）的独立复跑，两轮结论一致：p23 调优未回退。

在 p24 文档审计后的 `origin/main` @ `0ff028d` 上复跑 p20 引入的多 CA 轮换/校验规模
基准和 p23 的签发/批量续期基准。p20/p22/p23 基线分别见前文对应章节；代码路径没有
变化，本节用于确认 p23 的落盘调优在当前 `main` 上仍然成立，并给出共享开发机的最新对照。

```bash
export PATH=/home/appen/go1.25.5/go/bin:$PATH

make bench-rotation BENCH_ROTATION_COUNT=5
make bench-issue    BENCH_ISSUE_COUNT=5

# 校验路径的对照采样（共享机负载高时用于区分调度/GC 影响）
GOMAXPROCS=4 go test ./internal/certrepo -run '^$' \
  -bench BenchmarkValidateIssuedScale -benchtime=1x -count=3
```

环境：2026-12-13（UTC 2026-12-12 20:13 起），i7-12700 / 20 线程、31 GiB、
ext4 + NVMe 共享盘；使用率 98%、可用约 5.7 GiB，run 期间 load average 1.2–4.7。
4 KiB 文件 `fsync` 中位数 **7.47 ms**、P95 **7.70 ms**；`TMPDIR`/`GOTMPDIR` 均指向 `/tmp`。

### 多 CA 轮换（p20 规模，`-count=5`）

| 证书数 | p20 整批 / 单张 / 吞吐 | p25 整批 / 单张 / 吞吐 | 单张提升 |
|---:|---:|---:|---:|
| 100 | 5.03 s / 50.3 ms / 19.9 rps | 2.64 s / 26.4 ms / 37.9 rps | 1.9× |
| 500 | 29.5 s / 58.9 ms / 17.0 rps | 16.26 s / 32.5 ms / 30.8 rps | 1.8× |
| 1,000 | 62.9 s / 62.9 ms / 15.9 rps | 35.21 s / 35.2 ms / 28.4 rps | 1.8× |

- p23 的并行文件 `fsync`、减少目录同步和 `mkdir` 快路径在复跑中保持生效：
  单张轮换从 p20 的 50–63 ms 降到 26–35 ms，整批吞吐约 **1.8–1.9×**。
- 分配与 p20 基本一致：每张约 **1,425 allocs / 78.5 KB**（整批 100 张约 14.3 万 allocs），
  说明提升来自等待重叠和同步点减少，而不是算法或批量大小变化。
- 100 张批次仍最容易受短时磁盘抖动影响：5 次采样中 4 次为 2.55–2.64 s，
  另一次为 7.80 s；表中用中位数。500/1000 张的区间分别为 13.1–16.8 s 和
  30.3–36.3 s，规模越大越稳定。
- 单张耗时仍随规模略升（26.4 → 35.2 ms），来自 WAL checkpoint、页缓存和并发写入
  队列压力；这不是复杂度变化。

### 校验路径（p20 规模，`-count=5`）

| 证书数 | p20 单张 | p25 单张 | p25 整批中位 | p25 吞吐 | 分配/张 |
|---:|---:|---:|---:|---:|---:|
| 100 | 81.9 µs | 103.0 µs | 10.30 ms | 9.7 k/s | 212 allocs / 14.0 KB |
| 500 | 82.2 µs | 125.9 µs | 62.95 ms | 7.9 k/s | 212 allocs / 14.0 KB |
| 1,000 | 79.7 µs | 147.2 µs | 147.17 ms | 6.8 k/s | 212 allocs / 14.0 KB |

- p25 的绝对值比 p20 慢 1.3–1.8×，但每张分配完全一致（212 allocs / 14.0 KB），
  没有新增校验步骤；差异来自共享机负载与 Go GC 调度，而不是算法回归。上节在同一
  `main` 上测得 78.7–80.0 µs/张，说明这一项对宿主负载尤其敏感。
- `GOMAXPROCS=4` 对照采样（`-count=3`）为：100 张 **82.8 µs/张**、500 张 **81.2 µs/张**、
  1000 张 **112.2 µs/张**。前两档回到 p20 水平，1000 张仍偏高，说明大批次的
  ~14 MB/轮分配会放大 GC/调度争用。
- 即使按 p25 最慢值，1000 张全量校验也只需 **0.15 s**，相对轮换/落盘的秒级成本
  仍可忽略。比较这一项时应固定 `GOMAXPROCS`、记录 load average，并在空闲主机复测后再
  判断是否为回归。

### 签发与批量续期（p23 复测，`-count=5`）

| 场景 | p22 基线 | p23 复测 | p25 复跑 | p25 采样区间 |
|---|---:|---:|---:|---:|
| 100 并发签发 | 279.9 ms / 357 certs/s | 219 ms / 457 certs/s | 163.9 ms / **610 certs/s** | 156.9–263.9 ms |
| 100 张批量续期 | 5.51 s / 18.2 renewals/s | 0.93 s / 107 renewals/s | 0.776 s / **129 renewals/s** | 0.751–0.853 s |

- p25 单张签发 **1.64 ms**、单张续期 **7.76 ms**；与 p23 的 1.7–2.2 ms / 8.6–9.3 ms
  同量级，继续验证默认 8 路 `ProcessDue` 的收益。
- 绝对值和 p23 表格相比更好，主要是本轮共享盘更安静，不应视为 `main` 上又有新优化；
  关键是 p22 的串行基线（5.51 s/100 张）没有回退。
- 早先一次 `-count=3` 采样出现过 1.94 s 的签发离群值（fsync 抖动）；`-count=5` 的
  中位数稳定在 164 ms。容量评估仍应使用中位数和磁盘 p99，而不是单次最好/最差成绩。

**结论**：p20 的轮换/校验规模基准与 p23 的签发/批量续期基准在当前 `main` 上均可复现。
轮换和批量续期保持 p23 调优后的量级；校验项对宿主负载/GC 更敏感，比较时需固定环境。
本地控制面吞吐仍不是生产瓶颈——真实续期上限由 ACME/CA 限流与 DNS 传播决定。
容量建议与分片阈值见《容量建议》，无需因本次复跑调整。

## p26 多 CA / 多证书并发轮换规模迭代

p26 的轮换风暴固定 3 个 CA，这一轮把规模扩到 CA 池大小与证书数量两个维度：
`BenchmarkMultiCARotationConcurrent` 固定 500 张证书、32 worker，把 CA 池从 1 扩到
8；`BenchmarkMultiCertRotationScale` 固定 3 个 CA、32 worker，把证书数从 250 扩到
2000。两者复用 `benchmarkConcurrentRotation`，每张证书都执行完整的
`Schedule` → `Execute` → 版本递增，并校验签发 CA 属于当前池；签发仍是进程内
`localCA`，因此测的是本地控制面 + 落盘路径，不含 ACME/CA 网络等待。

复测于 2026-12-13（UTC 2026-12-12 22:29–22:35）在 `origin/main` @ `9feaf62`
上进行，`-count=5`、`-benchtime=1x`，取中位数。命令：

```bash
make bench-multica BENCH_MULTICA_COUNT=5
# 等价
go test ./internal/drill -run '^$' -bench 'BenchmarkMultiCARotationConcurrent' -benchtime=1x -count=5
go test ./internal/drill -run '^$' -bench 'BenchmarkMultiCertRotationScale'    -benchtime=1x -count=5
```

本轮共享盘的 fsync 抖动明显：35 次整批测量中有 15 次 p95 ≥ 500 ms，多数尖峰约
1.9 s，最大单批达到 27.9 s。因此表中同时给出中位吞吐与“无停顿轮次”的吞吐区间，
后者只统计 p95 < 500 ms 的轮次，用来观察稳态上限；不要把中位数当作 SLA。

### CA 池大小（500 张 / 32 worker）

| CA 数 | p50 中位 | p95 中位 | 吞吐中位 | 无停顿轮次吞吐 | 吞吐区间 | 停顿轮次 |
|---:|---:|---:|---:|---:|---:|---:|
| 1 | 143.0 ms | 375.9 ms | 176.2/s | 176–236/s | 40.3–236.0/s | 2/5 |
| 3 | 135.3 ms | 289.0 ms | 182.7/s | 183–235/s | 63.4–234.5/s | 2/5 |
| 5 | 157.1 ms | 1956.0 ms | 79.1/s | 193–234/s | 52.9–234.4/s | 3/5 |
| 8 | 138.4 ms | 171.3 ms | 234.6/s | 224–238/s | 88.0–238.3/s | 1/5 |

- **CA 池从 1 扩到 8 没有带来吞吐提升。** 无停顿轮次全部落在 176–238/s，
  单 CA 也能达到 236/s；p50 中位为 135–157 ms。签发证书的椭圆曲线运算不是瓶颈，
  SQLite 单写连接与共享盘 fsync 才是。
- **更多 CA 的价值是故障域与演练真实度，不是吞吐。** 3-CA 已足够覆盖 p19 的
  轮换/降级语义；继续加 CA 只会增加配置和证书链组合，容量规划不必为此扩容。
- **p95 的秒级尖峰与 CA 数无关。** 同一 CA 数下既有 170 ms 也有 1.9 s 的 p95，
  说明尖峰来自共享盘排队，而不是某个 CA 被串行化。

### 证书规模（3 个 CA / 32 worker）

| 证书数 | 整批耗时中位 | p50 中位 | p95 中位 | 吞吐中位 | 无停顿轮次吞吐 | 吞吐区间 | 停顿轮次 |
|---:|---:|---:|---:|---:|---:|---:|---:|
| 250 | 1.43 s | 136.9 ms | 332.0 ms | 175.2/s | 175–256/s | 23.1–256.0/s | 2/5 |
| 1,000 | 4.55 s | 148.9 ms | 184.8 ms | 219.6/s | 212–230/s | 35.8–230.3/s | 1/5 |
| 2,000 | 19.27 s | 135.7 ms | 1846.0 ms | 103.8/s | 139.8/s | 83.2–139.8/s | 4/5 |

- **单张成本在 250–2000 张之间基本不变**：p50 中位为 135–149 ms，单张分配约
  83–84 KB（2.9 k allocs），与 p19 串行轮换和 p26 500 张风暴一致；个别停顿轮次
  会把 p50 抬到秒级。
- **2000 张整批会把偶发 fsync 停顿放大成尾延迟。** 3/5 轮出现约 1.9 s 的 p95，
  另一轮 856 ms；中位吞吐从 1000 张的 220/s 降到 104/s，p50 没变，说明不是算法
  退化，而是 32 路 worker 在更长批次里持续撞上磁盘队列。
- **大规模补签/演练应分批。** 单批控制在 1000 张以内（约 4.5 s），或在低峰期执行；
  同时监控磁盘 fsync p99 与续期失败率，不要只按单张 p50 估算整批时间。

## p29 多证书并发轮换三档（100/500/1000）

p26 的证书规模扫描是 250/1000/2000，覆盖了大批次和超大批次，但日常容量评估更常
关心 100/500/1000 三档。本轮新增 `BenchmarkMultiCertRotationTiers`：固定 3 个本地 CA、
32 worker，复用 `benchmarkConcurrentRotation` 的完整 `Schedule` → `Execute` → 版本递增
路径，分别轮换 100、500、1000 张证书。它与 `BenchmarkMultiCertRotationScale` 并存，
后者继续保留 250/1000/2000 的历史对照。

复测于 2026-12-13（UTC 2026-12-13 01:21–01:23）在 `origin/main` @ `57c48bc`
上进行，`-count=5`、`-benchtime=1x`，取中位数。同期 load average 为 1.9–3.4，
磁盘使用率 95%、可用约 14 GiB，4 KiB `fsync` 中位 **10.09 ms**、P95 **474.17 ms**。

```bash
make bench-multica BENCH_MULTICA_COUNT=5
# 只跑三档
go test ./internal/drill -run '^$' \
  -bench 'BenchmarkMultiCertRotationTiers' -benchtime=1x -count=5 -benchmem
```

| 证书数 | 整批耗时中位 | p50 中位 | p95 中位 | p95 最大 | 吞吐中位 | 无停顿轮次吞吐 | 吞吐区间 | 停顿轮次 |
|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| 100 | 0.50 s | 160.1 ms | 195.0 ms | 239.9 ms | 200.5/s | 177.7–206.0/s | 177.7–206.0/s | 0/5 |
| 500 | 2.53 s | 156.2 ms | 213.1 ms | 2.50 s | 197.3/s | 197.3–214.1/s | 57.2–214.1/s | 2/5 |
| 1,000 | 5.10 s | 137.3 ms | 204.8 ms | 1.92 s | 196.0/s | 196.0–238.4/s | 75.5–238.4/s | 2/5 |

- **三档的稳态吞吐都在 196–210/s。** 100 张的无停顿轮次为 178–206/s，500 张为
  197–214/s，1000 张为 196–238/s；批次变大没有提升单实例吞吐，仍然受 SQLite 单写
  连接与共享盘 fsync 限制。
- **单张成本基本恒定。** 聚合 `ns/rotation` 中位约 5.0–5.1 ms，单张分配约 84 KB
  （约 1.46 k allocs），与 p26 的 500/1000 张结果一致。p50 端到端时延为
  137–160 ms，主要是 32 个 worker 排队重叠 fsync 的等待。
- **整批耗时近似线性，但尾部会被 fsync 停顿放大。** 100/500/1000 张的中位批次耗时
  为 0.50/2.53/5.10 s；500 和 1000 张各出现 2/5 轮约 1.9–2.5 s 的 p95 尖峰，
  使吞吐区间下探到 57–76/s。100 张批次较短，本轮没有撞上秒级停顿。
- **容量建议不变。** 100–500 张适合对尾延迟敏感的补签/演练；1000 张整批约 5 s，
  仍在 p26 给出的单批上限内；超过 1000 张应分批，并结合磁盘 fsync p99 评估。

## P33 告警生命周期 API 并发基准（50/500）

P31/P32 合入的告警生命周期把 ack、silence、resolve 落到 SQLite 的
`alert_state` / `alert_silences`，但此前没有并发基准。本轮新增
`BenchmarkAlertLifecycleSQLite`，直接调用公开的 `alerts.Lifecycle` API，底层使用
生产 `store.SQLiteStore`（WAL、`synchronous=NORMAL`、`MaxOpenConns(1)`），
因此数字包含真实的 SQLite 单写队列，而不是内存 fake。

复测于 2026-12-13（UTC 2026-12-13 04:00–04:01）在 `origin/main` @ `4d47ef9`
上进行，`-benchtime=1x -count=3`。同期 load average 约 1.5–2.0，根分区使用率
97%、可用约 8 GiB；共享盘仍会偶发秒级 WAL checkpoint 停顿。

```bash
make bench-alerts
# 等价
go test ./internal/store -run '^$' -bench 'BenchmarkAlertLifecycleSQLite' \
  -benchtime=1x -count=3
```

口径：

- 每个子基准是一批：**50 或 500 个 goroutine**，每个执行 **10 次**操作，
  每批 500 或 5,000 次操作；`-benchtime=1x` 表示一次迭代正好是一批。
- 每次操作使用唯一 key（`bench-cert-<op>-<n>`），避免命中去重/缓存；
  ack 和 resolve 的目标告警在计时前用 `PutAlert` 预置为 `firing`。
- p50/p95 是**单次操作的墙钟时延**，包含在 50/500 路并发下排队等待 SQLite
  单写连接的时间；吞吐是整批操作数除以批次墙钟。
- `create` = `Notify`（GetAlert + ListSilences + PutAlert）；
  `ack` = `Acknowledge`（ListAlerts + PutAlert）；`silence` = `Silence`
  （单条 PutSilence）；`resolve` = `Resolve`（ListAlerts + markResolved/PutAlert）。
- 下表取 3 轮的中位数；`p95 最大` 是 3 轮中最慢一次，用于暴露共享盘的停顿。

| 操作 | 并发 | p50 中位 | p95 中位 | p95 最大 | 吞吐中位 | 吞吐区间 |
|---|---:|---:|---:|---:|---:|---:|
| create | 50 | 6.6 ms | 70.4 ms | 73.9 ms | 2,468/s | 2,396–2,862/s |
| ack | 50 | 6.9 ms | 70.6 ms | 74.8 ms | 1,723/s | 1,633–1,767/s |
| silence | 50 | 2.9 ms | 54.6 ms | 57.2 ms | 4,734/s | 4,436–4,899/s |
| resolve | 50 | 5.5 ms | 66.4 ms | 69.7 ms | 1,847/s | 1,796–1,884/s |
| create | 500 | 187.0 ms | 494.7 ms | 2,328.5 ms | 2,056/s | 1,143–2,131/s |
| ack | 500 | 219.1 ms | 639.0 ms | 2,151.9 ms | 1,669/s | 1,083–1,746/s |
| silence | 500 | 73.0 ms | 350.5 ms | 1,883.1 ms | 3,688/s | 1,598–3,818/s |
| resolve | 500 | 190.8 ms | 608.2 ms | 2,170.7 ms | 1,741/s | 1,088–1,799/s |

分析：

- **吞吐由 SQLite 单写连接封顶。** 并发从 50 提到 500 后，四类操作的稳态吞吐
  基本不变（create 2.1k/s、ack 1.7k/s、silence 3.7k/s、resolve 1.7k/s），
  上升的只是排队时延：p50 从 3–7 ms 增到 73–219 ms，符合单写队列的线性等待。
- **ack/resolve 约是 create 的 1.5–2× 成本。** 两者都要先
  `ListAlerts` 再回写，且 seeded 记录更大；silence 只插入一行，是四类里最快的，
  50 并发 p50 2.9 ms、吞吐 4.7k/s。
- **尾部由磁盘停顿主导。** 500 并发下 p95 中位为 0.35–0.64 s，但 3 轮里各有
  一次 1.9–2.3 s 的 p95 尖峰；同一轮吞吐会从 ~2.0k/s 掉到 1.1k/s。这与
  §“已知偏差”记录的共享盘秒级 fsync/WAL 停顿一致，不是 API 或 SQL 退化。
  对延迟敏感的批量 ack/resolve，应按 100–200 路分批，而不是一次打满 500。
- **与上轮对比：无。** 这是告警生命周期 API 的首个基准，没有历史数字可直接
  比较；后续复测请用同一命令和同一批大小，并以 p50/吞吐中位为主、p95 结合
  `p95 最大` 一起看。
- **容量含义。** ack/silence/resolve 是运维与 `warden-server alerts` CLI 的
  低频操作，不是续期热路径；即使 500 路突发，5,000 次操作也在 1.4–4.6 s 内
  完成。真正的风险是 p95 尾延迟被共享盘放大，因此不要把大批量状态变更和
  续期落盘放在同一时间窗，也不要在每次续期事件里同步调用 ack/resolve。

## P36 告警生命周期 API 复跑（50/500）

本轮只复跑基准，不修改被测代码。基准文件与 P33 首次测量一致（当前 `HEAD` 与
`9de27b7` 的 `internal/store/alert_lifecycle_benchmark_test.go` 无差异），命令仍为：

```bash
make bench-alerts
# 等价
go test ./internal/store -run '^$' -bench 'BenchmarkAlertLifecycleSQLite' \
  -benchtime=1x -count=3
```

复测于 2026-12-13（UTC 2026-12-13 05:00–05:01）在 `origin/main` @ `a3ce9f1`
上进行，`-benchtime=1x -count=3`。同期 load average 约 2.1–6.6，根分区使用率
97%、可用约 9 GiB；共享盘仍会偶发秒级 WAL checkpoint 停顿。

| 操作 | 并发 | p50 中位 | p95 中位 | p95 最大 | 吞吐中位 | 吞吐区间 |
|---|---:|---:|---:|---:|---:|---:|
| create | 50 | 6.21 ms | 69.45 ms | 70.12 ms | 2,633/s | 2,475–3,202/s |
| ack | 50 | 6.46 ms | 86.28 ms | 91.29 ms | 1,587/s | 1,374–1,817/s |
| silence | 50 | 3.17 ms | 55.32 ms | 57.78 ms | 4,673/s | 4,068–5,307/s |
| resolve | 50 | 7.16 ms | 70.84 ms | 75.27 ms | 1,731/s | 1,624–1,743/s |
| create | 500 | 153.15 ms | 408.50 ms | 3,945.61 ms | 2,354/s | 392–2,376/s |
| ack | 500 | 185.81 ms | 548.45 ms | 2,041.03 ms | 1,976/s | 1,189–2,118/s |
| silence | 500 | 58.10 ms | 240.25 ms | 1,842.30 ms | 4,967/s | 1,770–5,013/s |
| resolve | 500 | 196.87 ms | 635.64 ms | 2,081.25 ms | 1,701/s | 1,127–1,907/s |

与 P33 首轮基线对比（p50 / 吞吐中位）：

| 操作 | 并发 | P33 p50 | P36 p50 | Δ p50 | P33 吞吐 | P36 吞吐 | Δ 吞吐 |
|---|---:|---:|---:|---:|---:|---:|---:|
| create | 50 | 6.6 ms | 6.21 ms | -5.9% | 2,468/s | 2,633/s | +6.7% |
| ack | 50 | 6.9 ms | 6.46 ms | -6.4% | 1,723/s | 1,587/s | -7.9% |
| silence | 50 | 2.9 ms | 3.17 ms | +9.3% | 4,734/s | 4,673/s | -1.3% |
| resolve | 50 | 5.5 ms | 7.16 ms | +30.2% | 1,847/s | 1,731/s | -6.3% |
| create | 500 | 187.0 ms | 153.15 ms | -18.1% | 2,056/s | 2,354/s | +14.5% |
| ack | 500 | 219.1 ms | 185.81 ms | -15.2% | 1,669/s | 1,976/s | +18.4% |
| silence | 500 | 73.0 ms | 58.10 ms | -20.4% | 3,688/s | 4,967/s | +34.7% |
| resolve | 500 | 190.8 ms | 196.87 ms | +3.2% | 1,741/s | 1,701/s | -2.3% |

分析：

- **500 并发中位反而更低。** create/ack/silence 的 p50 分别下降 18.1%/15.2%/20.4%，
  吞吐提升 14.5%/18.4%/34.7%；resolve 基本持平（p50 +3.2%、吞吐 -2.3%）。这与
  P33 的结论一致：稳态吞吐由 SQLite 单写连接封顶，差异主要来自共享盘和调度噪声，
  不能据此认定 API 变快或变慢。
- **50 并发落在噪声范围内。** 多数 p50 变化在 -6%～+9%，resolve 的 7.16 ms
  （+30.2%）仍远低于 500 并发下的排队时延；吞吐变化 -7.9%～+6.7%。
- **尾部仍由磁盘停顿主导。** create/c500 第 1 轮出现 p50 490.7 ms、p95 3,945.6 ms、
  吞吐 391/s 的整批停顿；取 3 轮中位数后为 p50 153 ms、吞吐 2,354/s。ack、silence、
  resolve 也各有一轮 1.8–2.1 s 的 p95 尖峰。结论继续以 p50/吞吐中位为主，p95 最大
  作为容量余量参考。
- **对比口径。** P33 基线以 `p33-bench-iter` 的基准文件为准；该文件已随
  `p33-bench-iter` 合入，当前 `main` 与分支版本一致。期间 `alerts.Lifecycle` 增加了
  expiry 分组逻辑（影响 `ReconcileExpiry`/`ResolveRenewal`），但本轮压测的
  `Notify`/`Acknowledge`/`Silence`/`Resolve` 四个入口未变，仍按同口径比较。
- **容量建议不变。** 对延迟敏感的批量 ack/resolve 仍建议按 100–200 路分批，避免与
  续期落盘共用同一时间窗；500 路突发可完成，但 p95 会被共享盘放大。

## P38 告警生命周期 API 复跑（50/500）

本轮不修改被测代码，只复跑 P33/P36 的 `BenchmarkAlertLifecycleSQLite`，并补充宿主
I/O 争用下的判读口径。当前 `HEAD` 与 P36 的
`internal/store/alert_lifecycle_benchmark_test.go` 逐字节一致（sha256
`2cd7a801…36aa413`）；P36 之后 `internal/alerts` / `internal/store` 只有
`#nosec` 注释差异，因此本轮应视为同代码复测。

命令形式不变；本轮把 `-count` 从 3 提到 5，以增加停顿分布的采样：

```bash
make bench-alerts BENCH_ALERT_COUNT=5
# 等价
go test ./internal/store -run '^$' -bench 'BenchmarkAlertLifecycleSQLite' \
  -benchtime=1x -count=5
```

正式采样于 2026-12-13（UTC 2026-12-13 06:31–06:33）在 `origin/main` @ `2b44807`
上进行，取 5 轮中位数。同期 load average 约 4.6–4.7，根分区使用率 99%、可用约
2.9 GiB；4 KiB `fsync` 中位 **13.85 ms**、P95 **28.10 ms**。

| 操作 | 并发 | p50 中位 | p95 中位 | p95 最大 | 吞吐中位 | 吞吐区间 |
|---|---:|---:|---:|---:|---:|---:|
| create | 50 | 5.00 ms | 58 ms | 77 ms | 3,225/s | 2,759–3,271/s |
| ack | 50 | 5.44 ms | 62 ms | 75 ms | 1,929/s | 1,798–2,083/s |
| silence | 50 | 0.85 ms | 103 ms | 1,222 ms | 4,301/s | 402–7,510/s |
| resolve | 50 | 4.39 ms | 59 ms | 76 ms | 2,037/s | 1,747–2,136/s |
| create | 500 | 155.94 ms | 391 ms | 1,814 ms | 2,451/s | 967–2,513/s |
| ack | 500 | 171.04 ms | 534 ms | 2,527 ms | 2,020/s | 815–2,214/s |
| silence | 500 | 58.61 ms | 277 ms | 298 ms | 4,833/s | 4,355–5,032/s |
| resolve | 500 | 193.15 ms | 601 ms | 2,177 ms | 1,765/s | 1,110–2,109/s |

与 P36 对比（p50 / 吞吐中位）：

| 操作 | 并发 | P36 p50 | P38 p50 | Δ p50 | P36 吞吐 | P38 吞吐 | Δ 吞吐 |
|---|---:|---:|---:|---:|---:|---:|---:|
| create | 50 | 6.21 ms | 5.00 ms | -19.5% | 2,633/s | 3,225/s | +22.5% |
| ack | 50 | 6.46 ms | 5.44 ms | -15.8% | 1,587/s | 1,929/s | +21.6% |
| silence | 50 | 3.17 ms | 0.85 ms | -73.1% | 4,673/s | 4,301/s | -8.0% |
| resolve | 50 | 7.16 ms | 4.39 ms | -38.7% | 1,731/s | 2,037/s | +17.7% |
| create | 500 | 153.15 ms | 155.94 ms | +1.8% | 2,354/s | 2,451/s | +4.1% |
| ack | 500 | 185.81 ms | 171.04 ms | -8.0% | 1,976/s | 2,020/s | +2.2% |
| silence | 500 | 58.10 ms | 58.61 ms | +0.9% | 4,967/s | 4,833/s | -2.7% |
| resolve | 500 | 196.87 ms | 193.15 ms | -1.9% | 1,701/s | 1,765/s | +3.8% |

分析：

- **50 并发没有回归。** create/ack/resolve 的 p50 为 4.4–5.4 ms、吞吐 1.9k–3.2k/s，
  与 P36 相比 p50 下降 16%–39%、吞吐提升 18%–23%；silence 的 p50 为 0.85 ms，
  吞吐 -8.0%（受一轮 1.22 s p95 停顿影响），仍在 ±10% 内。
- **500 并发 p50/吞吐与 P36 持平。** create 155.9 ms / 2,451 ops/s（+1.8%/+4.1%），
  ack 171.0 ms / 2,020 ops/s（-8.0%/+2.2%），silence 58.6 ms / 4,833 ops/s
  （+0.9%/-2.7%），resolve 193.1 ms / 1,765 ops/s（-1.9%/+3.8%）。所有子项均未出现
  >10% 的 p50 或吞吐中位回归。
- **尾部仍由共享盘 WAL/fsync 停顿主导。** 500 并发 create/ack/resolve 的 p95 中位为
  0.39–0.60 s，最大 1.8–2.5 s；silence 最稳（p95 277 ms）。50 并发 silence 有一轮
  1.22 s p95 尖峰，把该轮吞吐压到 402/s，但 5 轮中位数仍有 4.3k/s。
- **紧邻窗口的复跑验证。** 同一环境再跑 5 轮（UTC 06:33–06:34，load 4.6→6.7），
  50 并发 p50 为 3.9–4.4 ms、吞吐 2.0k–8.3k/s；500 并发 create/ack/silence 吞吐
  2.1k–5.3k/s。resolve/500 在 3/5 轮遇到 2.0–4.0 s p95 停顿，吞吐中位降到 884/s，
  但 p50 仍为 204.7 ms，与 P36 的 196.9 ms 同量级，属于批末尾延迟而不是 API 退化。
- **宿主争用会制造假回归。** 更早两轮在 load 7–10、其他任务同时执行
  `go test ./...`/pytest 时，多个子项中位吞吐降到 0.3–0.9k/s、p95 出现 1.3–4.3 s。
  为区分代码与磁盘，同一基准在 tmpfs 上跑了 5 轮作为控制组：500 并发
  create/ack/resolve 为 9.7k–10.6k ops/s、p50 36–37 ms，silence 35k ops/s、
  p50 8 ms；tmpfs 不含真实 fsync，不能替代生产数字，但说明 SQL/API 路径没有退化。
  P36→P38 的 `alerts`/`store` 也只有注释差异，因此本轮不修改生产代码，也不把受争用
  污染的轮次写入对比。
- **容量建议不变。** 对延迟敏感的批量 ack/resolve 仍建议按 100–200 路分批，避免与
  续期落盘共用同一时间窗；500 路突发可完成，但 p95 会被共享盘放大。

## P39 到期告警对账（ReconcileExpiry）基准

调度器每轮到期扫描结束时会调用 `alerts.Lifecycle.ReconcileExpiry`，把已经离开告警
窗口或已经跨到新档位的 firing 记录关闭。P33/P36/P38 只压了
`Notify`/`Acknowledge`/`Silence`/`Resolve` 四个入口，没有覆盖这条“读全表 → 按证书
分组 → 批量写回”的对账路径。本轮新增 `BenchmarkAlertReconcileExpiry`，用真实
SQLite（WAL、`synchronous=NORMAL`、`MaxOpenConns(1)`）测一轮对账的墙钟时间。

场景（每个证书预置 1–3 条 firing 的到期告警）：

| 场景 | 预置 | `active` 映射 | 每证书写入 | 含义 |
|---|---|---|---:|---|
| `steady` | 只有 7d 一条 | 命中 7d | 0 | 正常 tick：只读 + 分组，不写 |
| `kept` | 30d/7d/1d 三条 | 命中 7d | 2 | 停机/漏 tick 后补对账，旧档位静默关闭 |
| `left` | 30d/7d/1d 三条 | 不命中 | 3 | 证书续期/撤销后离开窗口，发一次 recovery 再关闭 |

`steady` 是常态；`kept`/`left` 是补账与离场的最坏情况。`left` 的第一条恢复事件
在基准里由丢弃型 notifier 接收，因此数字只包含 SQLite、分组与 trace 成本，不含
webhook 网络与模板渲染成本。

复现命令（每轮建库/灌数据在计时之外）：

```bash
make bench-reconcile BENCH_RECONCILE_COUNT=5
# 等价
go test ./internal/store -run '^$' -bench 'BenchmarkAlertReconcileExpiry' \
  -benchtime=1x -count=5
```

正式采样于 2026-12-13（UTC 08:00–08:02）在 `origin/main` @ `e19fb11` 上进行，取
5 轮中位；同期 load 1.5–2.2，根分区使用率 99%、可用约 3.0 GiB，4 KiB `fsync`
中位 **7.5–7.7 ms**、P95 **8.0–8.5 ms**。紧邻窗口再跑 5 轮，各子项中位相差在
±6% 以内。

| 场景 | 证书数 | 写入/轮 | 中位耗时 | 吞吐 | 单次写入 |
|---|---:|---:|---:|---:|---:|
| `steady` | 100 | 0 | 0.94 ms | 105.9k/s | — |
| `steady` | 500 | 0 | 4.88 ms | 102.4k/s | — |
| `steady` | 1000 | 0 | 9.95 ms | 100.5k/s | — |
| `kept` | 100 | 200 | 75.8 ms | 1,320/s | 379 µs |
| `kept` | 500 | 1000 | 442 ms | 1,130/s | 442 µs |
| `kept` | 1000 | 2000 | 968 ms | 1,033/s | 484 µs |
| `left` | 100 | 300 | 144 ms | 696/s | 479 µs |
| `left` | 500 | 1500 | 715 ms | 699/s | 477 µs |
| `left` | 1000 | 3000 | 1,455 ms | 687/s | 485 µs |

tmpfs 控制组（同代码，`TMPDIR` 指向内存盘，`-count=5`）：

| 场景 | 100 张 | 500 张 | 1000 张 | 单次写入 |
|---|---:|---:|---:|---:|
| `steady` | 1.15 ms | 4.70 ms | 9.25 ms | — |
| `kept` | 13.3 ms | 64.9 ms | 133 ms | 65–66 µs |
| `left` | 17.9 ms | 96.1 ms | 191 ms | 60–64 µs |

分析：

- **只读 tick 很便宜。** `steady` 的 100/500/1000 张分别为 0.94/4.88/9.95 ms，
  折合约 10 µs/证书；10k 张仍在 100 ms 量级，远低于
  `certwarden_scheduler_tick_seconds > 30` 的告警阈值；成本主要在 `ListAlerts`
  与 `groupAlerts` 的分组排序。
- **写路径由 WAL/fsync 主导。** tmpfs 上每次 `PutAlert` 约 65 µs；同一份代码在
  99% 占用的共享 NVMe 上是 379–485 µs，放大约 6–7 倍。`kept`/`left` 的耗时基本
  按写入条数线性增长，与 P33/P38 的单写成本一致。
- **补账/离场是容量边界。** 1,000 张证书同时跨档或离场需要 1.0–1.5 s；10,000 张
  约 10–15 s，接近但仍低于 30 s 告警线；50,000 张会超过 30 s，需要按证书分片，
  或把批量关闭改成单事务/分批提交。正常续期是涓流（见容量建议），只有“缩小告警
  窗口配置”“大批量撤销/导入”才会触发这种全量离场。
- **重写场景偶发 2.5–2.7 s 单轮尖峰。** 5 轮采样里 `kept/1000` 有一轮 2.67 s，
  紧邻窗口复跑再次出现（2.69 s）；把 `kept/1000` 单独跑 8 轮，尖峰随机落在第
  3 轮（2.62 s），其余 0.75–1.00 s。同期 `fsync` 探针正常、tmpfs 最大仅 139 ms，
  判断为共享盘写回/checkpoint 停顿，取中位判读，不作为代码退化依据。
- **单独跑与整组跑有 15–20% 差异。** 单独跑 `kept/1000` 中位约 0.76–0.80 s，低于
  整组连续跑的 0.92–0.97 s，因为前面的子基准会在同一进程内累积写回压力。对比时
  应在同一张表内取值，不要跨运行方式比较。
- **不改变生产代码。** 本轮只新增基准、Makefile 入口和文档；`ReconcileExpiry`
  的实现与 P38 一致。

## agent 生命周期遥测基准（p49）

本节测量 p48 接线的 agent 生命周期投影与 `/metrics` 暴露成本：`serve` 每个
`dashboard.refresh_interval`（默认 60s）从 SQLite 读取 agent 与安装报告，重建
`certwarden_agents_total{status}` 与整族替换的
`certwarden_agent_last_seen_seconds{agent}`；Prometheus 每次抓取再渲染文本 exposition。

基准代码：

- `internal/inventory/benchmark_test.go`：`BenchmarkAgentLifecycleProjection` 覆盖
  100/1,000/10,000 个 active agent 的 `Refresh`，证书数据为空，仅衡量 agent 投影
  （状态计数、last-seen 计算、标签构造与整族替换）。
- `internal/telemetry/benchmark_test.go`：`BenchmarkAgentLifecycleExposition` 覆盖同规模
  的 `SetAgentLastSeenSeries` + `Render`，即一次 scrape 的成本。

复现：

```bash
make bench-agent-lifecycle
# 等价
go test ./internal/inventory -run '^$' -bench 'BenchmarkAgentLifecycleProjection' \
  -benchtime=50x -count=3 -benchmem
go test ./internal/telemetry -run '^$' -bench 'BenchmarkAgentLifecycleExposition' \
  -benchtime=50x -count=3 -benchmem
```

测试环境：12th Gen Intel Core i7-12700、共 20 个逻辑线程、Linux、共享主机，
Go 1.26.12；磁盘使用率约 98%，但本节为纯内存 CPU 工作，受磁盘影响很小。
取 `-count=3` 的中位数：

| agent 数 | `Refresh` 中位 | 分配 | 一次 scrape 中位 | 分配 |
| ---: | ---: | ---: | ---: | ---: |
| 100 | 35.9 µs | 25.9 KB / 344 allocs | 82.8 µs | 50.4 KB / 729 allocs |
| 1,000 | 324.5 µs | 401 KB / 3,060 allocs | 542 µs | 476 KB / 7,038 allocs |
| 10,000 | 3.76 ms | 3.35 MB / 30.2k allocs | 7.03 ms | 5.93 MB / 70.1k allocs |

判读：

- 投影近似线性，约 0.38 µs/agent；10k agent 每 60s 刷新一次，平均 CPU 占用远低于
  0.01%，不是调度或 API 的瓶颈。
- scrape 约 0.70 µs/序列；10k agent 约 7 ms，远低于默认 10s scrape timeout。
- 主要成本是 `map[string]time.Time` 与标签字符串的分配；若 fleet 继续增长到数十万，
  应先降低基数（按域名/租户分片）或延长刷新周期，而不是缩短 scrape timeout。
- 与 p48 的 `TestAgentTelemetryFollowsRevocation` 配合：吊销后的 agent 不进入
  last-seen 序列，所以稳态序列数等于 active agent 数，不会因历史吊销持续增长。

指标含义、告警映射与新增指标检查单见 [`TELEMETRY.md`](TELEMETRY.md) §6。

## P50 告警生命周期 API 复跑（50/500）

本轮同样不修改被测代码，只复跑 P33/P36/P38 的 `BenchmarkAlertLifecycleSQLite`，
确认 p49 遥测目录与 p50 遥测接线（均为文档、契约测试与测试辅助代码）没有扰动告警
生命周期路径，并在磁盘条件明显好于 P38 的窗口补一次对照。

代码一致性：`HEAD` 与 P36/P38 的 `internal/store/alert_lifecycle_benchmark_test.go`
逐字节一致（sha256 `2cd7a801…36aa413`）。P38 之后 `internal/alerts` /
`internal/store` 的差异只有报名 token 的 agent 名校验、`ListCertificateExpiry`
只读投影、`EvaluateExpiry` 的剩余天数下限，以及新增的到期对账基准；均不在
`Notify`/`Acknowledge`/`Silence`/`Resolve` 的热路径上。

命令形式不变：

```bash
make bench-alerts BENCH_ALERT_COUNT=5
# 等价
go test ./internal/store -run '^$' -bench 'BenchmarkAlertLifecycleSQLite' \
  -benchtime=1x -count=5
```

正式采样于 2026-12-13（UTC 19:49–19:52）在 `origin/main` @ `a405527` 上进行，
取 5 轮中位数。同期 load average 约 3.7–9.5；根分区使用率 99%、可用约 4.0 GiB；
4 KiB `fsync` 中位 **7.55 ms**、P95 **7.80 ms**，接近历史低延迟窗口
（P25 的 7.47/7.70 ms），明显好于 P38 的 13.85/28.10 ms。

| 操作 | 并发 | p50 中位 | p95 中位 | p95 最大 | 吞吐中位 | 吞吐区间 |
|---|---:|---:|---:|---:|---:|---:|
| create | 50 | 4.83 ms | 57 ms | 61 ms | 3,236/s | 2,915–3,580/s |
| ack | 50 | 4.08 ms | 58 ms | 60 ms | 2,118/s | 2,045–2,157/s |
| silence | 50 | 0.72 ms | 51 ms | 60 ms | 8,056/s | 7,045–8,642/s |
| resolve | 50 | 4.24 ms | 61 ms | 1,612 ms | 1,940/s | 254–2,250/s |
| create | 500 | 160.54 ms | 422 ms | 1,945 ms | 2,405/s | 1,324–2,539/s |
| ack | 500 | 192.80 ms | 610 ms | 2,102 ms | 1,765/s | 1,065–2,207/s |
| silence | 500 | 58.59 ms | 261 ms | 276 ms | 4,797/s | 4,632–5,143/s |
| resolve | 500 | 186.49 ms | 598 ms | 2,066 ms | 1,831/s | 1,066–2,174/s |

与 P38 对比（p50 / 吞吐中位）：

| 操作 | 并发 | P38 p50 | P50 p50 | Δ p50 | P38 吞吐 | P50 吞吐 | Δ 吞吐 |
|---|---:|---:|---:|---:|---:|---:|---:|
| create | 50 | 5.00 ms | 4.83 ms | -3.5% | 3,225/s | 3,236/s | +0.3% |
| ack | 50 | 5.44 ms | 4.08 ms | -25.0% | 1,929/s | 2,118/s | +9.8% |
| silence | 50 | 0.85 ms | 0.72 ms | -15.8% | 4,301/s | 8,056/s | +87.3% |
| resolve | 50 | 4.39 ms | 4.24 ms | -3.4% | 2,037/s | 1,940/s | -4.8% |
| create | 500 | 155.94 ms | 160.54 ms | +2.9% | 2,451/s | 2,405/s | -1.9% |
| ack | 500 | 171.04 ms | 192.80 ms | +12.7% | 2,020/s | 1,765/s | -12.6% |
| silence | 500 | 58.61 ms | 58.59 ms | -0.0% | 4,833/s | 4,797/s | -0.7% |
| resolve | 500 | 193.15 ms | 186.49 ms | -3.4% | 1,765/s | 1,831/s | +3.7% |

**500 并发 create/ack 的 7 轮复跑。** 上表 ack/500 的 +12.7% 由两轮约 2.0 s 的
p95 停顿拉高；同窗口把这两个子项单独跑 7 轮（UTC 19:50–19:52，load 9.5）：

| 操作 | 并发 | p50 中位 | p95 中位 | p95 最大 | 吞吐中位 | 吞吐区间 |
|---|---:|---:|---:|---:|---:|---:|
| create | 500 | 171.4 ms | 398 ms | 1,927 ms | 2,379/s | 1,310–2,583/s |
| ack | 500 | 153.1 ms | 481 ms | 1,930 ms | 2,192/s | 1,211–2,246/s |

对应 P38：create 155.94 ms / 2,451/s（+9.9% / -2.9%），ack 171.04 ms / 2,020/s
（-10.5% / +8.5%）。ack 的 5 轮中位因此判定为共享盘停顿造成的假回归；create 的
7 轮中位吞吐仍在 ±3% 内，p50 略高但 7 轮呈 140–186 ms 的双峰分布。

分析：

- **50 并发与 P38 持平或更好。** create/ack/resolve 的 p50 为 4.1–4.8 ms，吞吐
  1.9k–3.2k/s；silence 0.72 ms / 8,056 ops/s，P38 的 4,301/s 被一轮 1.22 s 停顿
  压低，本轮 5 轮均无该级停顿。
- **500 并发没有代码退化。** create/silence/resolve 的 p50 与吞吐均在 ±4% 内；
  ack 在 5 轮混跑中偏高，但 7 轮定向复跑为 153.1 ms / 2,192 ops/s，低于 P38。
  同一窗口的另一次 5 轮全量跑（UTC 19:45，load 3.7）也出现 create/500 与 ack/500
  的排名互换（193.0 ms vs 192.5 ms），说明 500 并发的中位在 ±15% 内随盘抖动，
  不足以判定单项回归。
- **p50 由排队而非 fsync 决定。** 本轮 fsync 中位从 13.85 ms 降到 7.55 ms，
  但 500 并发 p50 仍在 150–190 ms：每个 worker 的 10 次操作排在单写者后面，
  p50 反映批内中段排队，真正的 fsync 改善体现在 50 并发与低分位吞吐上。
- **尾部仍由共享盘停顿主导。** 500 并发 p95 中位 0.26–0.61 s，5 轮中有 1–2 轮
  出现 1.6–2.1 s 的单次停顿，吞吐区间呈约 2 倍的双峰（例如 create 1.3k–2.5k/s）。
  这是宿主 I/O 争用，不是 API 路径变化；同期宿主上还有其他租户的 `bench.test`
  在用满单核并持续读写。
- **容量建议不变。** 对延迟敏感的批量 ack/resolve 仍建议按 100–200 路分批，
  并避开续期落盘窗口；500 路突发可以完成，但 p95 会被共享盘放大。

## P53 签发与批量续期复跑（100 并发 / 100 张）

本轮不修改基准代码，复跑 P22/P23 引入、P25/P26 使用的签发与批量续期口径，确认
P51 安全加固（证书名称/SAN、PEM 边界、密钥与 profile 校验）以及 p52 契约/运维合并
没有让本地控制面热路径回退。测量项仍是：

- `BenchmarkConcurrentIssuance100`：100 个 goroutine 同时签发新证书，覆盖密钥/证书
  生成、校验、私钥封装、5 个文件与目录 `fsync`、SQLite 写入；不含 ACME 网络。
- `BenchmarkBatchRenewal100`：100 张到期证书经生产 `ProcessDue`（默认 8 并发）完成
  调度、签发、落盘、版本切换与 renewal 历史。

命令与 P25 一致：

```bash
make bench-issue BENCH_ISSUE_COUNT=5
# 等价
go test ./internal/certrepo -run '^$' -bench 'BenchmarkConcurrentIssuance100' \
  -benchtime=1x -count=5
go test ./internal/renewal  -run '^$' -bench 'BenchmarkBatchRenewal100' \
  -benchtime=1x -count=5
```

正式采样于 2026-12-13（UTC 23:21:07–23:21:24）在 `origin/main` @ `13b7a4f` 上进行，
取 5 轮中位数。同期 load average 1.6–2.7；根分区使用率 99%、可用约 3.2 GiB；
4 KiB `fsync` 中位 **7.10 ms**、P95 **7.70 ms**，与 P25 的低延迟窗口
（7.47/7.70 ms）相当。`TMPDIR`/`GOTMPDIR` 均指向 `/tmp`。

| 场景 | 中位批次耗时 | 单证书 | 吞吐中位 | 采样区间（不含离群） | 分配/批 |
|---|---:|---:|---:|---:|---:|
| 100 并发签发 | 164.0 ms | 1.64 ms | 609.8 certs/s | 144.4–249.6 ms（400.6–692.4/s） | 6.0–6.2 MB / 93.1–94.2 k allocs |
| 100 张批量续期 | 0.773 s | 7.73 ms | 129.3 renewals/s | 730.3–775.1 ms（129.0–136.9/s） | 7.8 MB / 141.3–141.7 k allocs |

5 轮中各有一次共享盘停顿：签发 1.442 s（69.4 certs/s），续期 5.951 s
（16.8 renewals/s）；表内中位数已排除其影响，离群值与 P26 记录的 1.85 s / 4.37 s
同源，不是稳定吞吐。

与上两轮基线对比：

| 场景 | P25（`-count=5`） | P26（`-count=7`） | P53（`-count=5`） | Δ vs P25 |
|---|---:|---:|---:|---:|
| 100 并发签发 | 163.9 ms / 610 certs/s | 158 ms / ~633 certs/s | 164.0 ms / 609.8 certs/s | +0.1% / -0.0% |
| 100 张批量续期 | 0.776 s / 129 renewals/s | 934 ms / ~107 renewals/s | 0.773 s / 129.3 renewals/s | -0.4% / +0.2% |

分析：

- **与同口径 P25 基本重合。** 签发中位相差 0.1%，批量续期相差 0.4%，单证书
  1.64 ms / 7.73 ms 与 P25 的 1.64 ms / 7.76 ms 一致；P51/P52 的改动没有改变
  本地控制面的量级。
- **相对 P26 的 7 轮基线也没有回归。** P26 的续期中位 934 ms 是更差磁盘窗口下的
  结果，本轮 773 ms 反而更好；签发的 164 ms 落在 P26 151–164 ms 区间端点上。
  绝对差异来自共享盘 fsync，而不是算法变化。
- **p23 的落盘调优仍然有效。** 相对 P22 串行基线（签发 279.9 ms / 357 certs/s，
  批量续期 5.51 s / 18.2 renewals/s），本轮签发约 **1.7×**、批量续期约 **7.1×**，
  与 P25/P26 的结论一致。
- **批内分配没有放大。** 签发约 93–94 k allocs / 6 MB，续期约 141 k allocs /
  7.8 MB（约 78 KB/张），与 P25/P26 同量级；加并发只重叠 fsync 等待。
- **尾延迟仍由共享盘决定。** 本轮 fsync 中位虽低，5 轮内仍各撞上一次 1.4 s / 6.0 s
  停顿；容量评估继续使用中位数和区间，不用单次最好成绩。

## P61 运维阈值与基准复跑（2026-12-19）

本轮不修改生产代码、基准代码或告警规则，只在 `origin/main` @ `b3d4fa6`（p60 已合入）
上使用指定 Go 1.26.12 工具链复跑既有基准，为 p61-par-ops 的运维阈值演练提供当前
容量基线。机器仍为 12th Gen Intel Core i7-12700、20 逻辑线程共享主机，Linux amd64；
复跑期间根分区使用率约 87%、可用约 30 GiB，load average 约 3.7–8.2。100 次 4 KiB
`fsync` 探针（UTC 08:59）中位 **14.56 ms**、P95 **25.12 ms**、均值 **15.96 ms**、
最大 **31.62 ms**，高于 P53 的 7.10/7.70 ms 低延迟窗口，解释了下文部分轮次的尾部尖峰。

复现命令：

```bash
# 先确保 PATH 中的 go 为 Go 1.26.12 工具链
go version
make bench-issue BENCH_ISSUE_COUNT=5
make bench-alerts
make bench-reconcile
make bench-agent-lifecycle
make bench
```

### 签发与批量续期（100 并发 / 100 张）

采用 P25/P53 同口径 `make bench-issue BENCH_ISSUE_COUNT=5`（UTC 08:59:52–08:59:58）。
取 5 轮中位数：

| 场景 | 中位批次耗时 | 单证书 | 吞吐中位 | 采样区间 | 分配/批 |
|---|---:|---:|---:|---:|---:|
| 100 并发签发 | 158.4 ms | 1.58 ms | 631.4 certs/s | 145.6–171.7 ms（582.4–687.0/s），另有 265.5 ms 离群 | 5.9 MB / 93.4–93.6 k allocs（离群 9.1 MB / 98.6 k） |
| 100 张批量续期 | 0.769 s | 7.69 ms | 130.0 renewals/s | 767.6–800.4 ms（124.9–130.3/s） | 7.8 MB / 141.2–141.6 k allocs |

与 P53 对比：签发 164.0 ms / 609.8 certs/s → 158.4 ms / 631.4 certs/s（-3.4% / +3.5%），
批量续期 0.773 s / 129.3 renewals/s → 0.769 s / 130.0 renewals/s（-0.5% / +0.5%）。
P61 的续期 5 轮全部落在 768–800 ms，签发仅一次 265 ms 共享盘停顿；整体与 P53 持平，
p61 的文档/脚本/契约测试改动没有改变本地控制面热路径。

### 告警生命周期 API（50/500 并发）

采用 `make bench-alerts`（UTC 08:47:13–08:48:08，`-count=3`），取 3 轮中位数；
`make bench` 内的 20x 复跑作为交叉检查（同为单写者 SQLite，数值同量级）。

| 操作 | 并发 | p50 中位 | p95 中位 | p95 最大 | 吞吐中位 | 吞吐区间 |
|---|---:|---:|---:|---:|---:|---:|
| create | 50 | 4.32 ms | 56.3 ms | 60.1 ms | 3,419/s | 3,074–3,499/s |
| ack | 50 | 4.76 ms | 61.6 ms | 62.3 ms | 1,951/s | 1,910–2,133/s |
| silence | 50 | 0.995 ms | 51.6 ms | 54.3 ms | 7,336/s | 7,041–7,521/s |
| resolve | 50 | 5.83 ms | 62.8 ms | 77.9 ms | 1,934/s | 1,669–2,180/s |
| create | 500 | 181.4 ms | 429 ms | 452 ms | 2,219/s | 2,204–2,452/s |
| ack | 500 | 162.9 ms | 530 ms | 2,173 ms | 2,045/s | 806–2,063/s |
| silence | 500 | 56.3 ms | 238 ms | 255 ms | 5,131/s | 5,015–5,301/s |
| resolve | 500 | 193.2 ms | 1,496 ms | 1,884 ms | 1,201/s | 1,175–2,021/s |

- 50 并发 p50 为 0.995–5.83 ms、吞吐 1.9k–7.3k ops/s，与 P50 同一区间。
- 500 并发 create/silence 的 p50 与吞吐与 P50（160.5 ms/2,405/s、58.6 ms/4,797/s）
  相差在共享盘抖动范围内；ack/resolve 各有一轮约 2 s 尾部停顿，把中位 p95 拉到
  0.5–1.5 s，属于宿主 fsync 争用而非 API 路径变化（同期探针 P95 25 ms）。
- 判读不变：500 路突发可完成但 p95 被共享盘放大，延迟敏感的批量 ack/resolve 仍建议
  按 100–200 路分批并避开续期落盘窗口。

### 到期告警对账（ReconcileExpiry）

采用 `make bench-reconcile`（UTC 08:46:33–08:47:10，`-count=3`），取 3 轮中位数：

| 场景 | 100 张 | 500 张 | 1000 张 |
|---|---:|---:|---:|
| `steady`（只读 tick） | 1.03 ms | 5.06 ms | 12.6 ms |
| `kept`（2 写/证书） | 68.5 ms | 400.9 ms | 827.6 ms |
| `left`（3 写/证书） | 127.1 ms | 627.6 ms | 1,216.1 ms |

- 与 P39（steady 0.94/4.88/9.95 ms、kept 75.8/442/968 ms、left 144/715/1,455 ms）
  相比，只读 tick 与写路径均未退化，差异在共享盘波动范围内。
- 1,000 张补账 0.83 s、离场 1.22 s；按 P39 的线性外推，10,000 张仍在 10–15 s 量级，
  低于 `certwarden_scheduler_tick_seconds > 30` 阈值；50,000 张需分片或改批量关闭。

### agent 生命周期遥测

采用 `make bench-agent-lifecycle`（UTC 08:48:10–08:48:12，`-count=3`，`-benchmem`），
取中位数：

| agent 数 | `BenchmarkAgentLifecycleProjection` 中位 | 分配 | `BenchmarkAgentLifecycleExposition` 中位 | 分配 |
|---:|---:|---:|---:|---:|
| 100 | 36.5 µs | 26.3 KB / 355 allocs | 57.1 µs | 50.4 KB / 729 allocs |
| 1,000 | 368.6 µs | 401 KB / 3,071 allocs | 597.8 µs | 476 KB / 7,038 allocs |
| 10,000 | 3.92 ms | 3.36 MB / 30,188 allocs | 7.06 ms | 5.93 MB / 70,086 allocs |

纯内存 CPU 工作，与本轮磁盘抖动基本无关；与 P49 基线（100/1,000/10,000 agent：
35.9 µs / 324.5 µs / 3.76 ms，scrape 82.8 µs / 542 µs / 7.03 ms）同量级，
10k agent 每次刷新仍为毫秒级。

### 控制面 `make bench`

`make bench`（UTC 08:48:15–08:59:44，`BENCH_COUNT=1`）用于确认默认入口仍可运行：
本轮 store 包在共享盘长尾等待下耗时 642 s，属宿主 I/O 停顿而非代码问题；单轮结果
与历史中位同量级，仅作冒烟参考，不替代上表的 `-count=3/5` 中位数：

| 基准 | 结果 |
|---|---|
| `BenchmarkStoreListExpiring` 1k/10k/50k | 5.08 ms / 56.1 ms / 282.7 ms |
| `BenchmarkStoreListDueRenewals` 1k/10k/50k | 0.282 ms / 0.266 ms / 0.274 ms |
| `BenchmarkStoreGetCertificate` | 17.1 µs |
| `BenchmarkStoreSaveCertificateVersion` | 164.4 µs |
| `BenchmarkConcurrentRenewal` 1/4/8/16 worker | 28.1 / 68.3 / 115.0 / 183.4 renewals/s |
| `BenchmarkSchedulerTick` 1k/5k | 55.8 ms / 272.2 ms |

容量结论不变：50k 以内单实例足够，瓶颈在 ACME/CA/DNS 与磁盘 fsync；超过 100k 证书
按证书 ID 分片到多个 SQLite 实例，并保持告警阈值与 [`alert-thresholds.md`](alert-thresholds.md)
的对账演练。

## P62 发布预检与基准复跑（2026-12-19）

本轮不修改生产代码、基准代码或告警规则，只在 `origin/main` @ `2ce96c0`（p61 已合入）
上使用指定 Go 1.26.12 工具链复跑既有基准，为 p62-par-ops 的发布预检演练提供当前容量
基线。机器仍为 12th Gen Intel Core i7-12700、20 逻辑线程共享主机，Linux amd64；复跑期间
根分区使用率约 88%、可用约 29 GiB，load average 约 7.4。100 次 4 KiB `fsync` 探针
（UTC 09:54）中位 **7.15 ms**、P95 **13.77 ms**、均值 **7.81 ms**、最大 **17.79 ms**；
中位数回到低延迟区间，但负载下仍出现单次约 2 s 的落盘停顿。复跑窗口为 UTC
09:55:09–09:57:14。

复现命令：

```bash
# 先确保 PATH 中的 go 为 Go 1.26.12 工具链
go version
make bench-issue BENCH_ISSUE_COUNT=5
make bench-agent-lifecycle
make bench-reconcile
make bench-alerts
```

### 签发与批量续期（100 并发 / 100 张）

采用 P25/P53/P61 同口径 `make bench-issue BENCH_ISSUE_COUNT=5`（UTC 09:55:09–09:55:22）。
取 5 轮中位数：

| 场景 | 中位批次耗时 | 单证书 | 吞吐中位 | 采样区间 | 分配/批 |
|---|---:|---:|---:|---:|---:|
| 100 并发签发 | 182.2 ms | 1.82 ms | 548.9 certs/s | 140.1–196.1 ms（509.9–713.9/s），另有 2 轮约 1.96 s 停顿 | 5.9–6.3 MB / 93.5–94.2 k allocs（停顿轮 8.9 MB / 98.2 k） |
| 100 张批量续期 | 776.2 ms | 7.76 ms | 128.8 renewals/s | 765.9–907.0 ms（110.2–130.6/s） | 7.8–8.3 MB / 141.2–142.6 k allocs |

与 P61 对比：签发 158.4 ms / 631.4 certs/s → 182.2 ms / 548.9 certs/s，批量续期
0.769 s / 130.0 renewals/s → 776.2 ms / 128.8 renewals/s。批量续期基本持平；签发中位
偏高由 5 轮中的两次约 1.96 s 共享盘停顿拉高，三轮正常值（140.1–182.2 ms）仍在历史
区间内。p62 的脚本/契约测试/文档改动没有改变本地控制面热路径。

### 告警生命周期 API（50/500 并发）

采用 `make bench-alerts`（UTC 09:56:08–09:57:14，`-count=3`），取 3 轮中位数：

| 操作 | 并发 | p50 中位 | p95 中位 | p95 最大 | 吞吐中位 | 吞吐区间 |
|---|---:|---:|---:|---:|---:|---:|
| create | 50 | 4.25 ms | 79.4 ms | 117.4 ms | 2,758/s | 2,288–2,830/s |
| ack | 50 | 4.76 ms | 100.5 ms | 252.4 ms | 1,419/s | 249.5–1,954/s |
| silence | 50 | 0.791 ms | 103.1 ms | 1,972.8 ms | 4,380/s | 251.9–7,683/s |
| resolve | 50 | 4.43 ms | 84.8 ms | 86.4 ms | 1,786/s | 1,680–1,899/s |
| create | 500 | 181.7 ms | 503.9 ms | 3,000.8 ms | 1,978/s | 624.6–2,051/s |
| ack | 500 | 226.9 ms | 1,384.5 ms | 2,096.7 ms | 1,071/s | 786.4–2,117/s |
| silence | 500 | 55.7 ms | 243.3 ms | 2,049.0 ms | 5,125/s | 1,727–5,427/s |
| resolve | 500 | 176.7 ms | 591.4 ms | 2,139.3 ms | 1,241/s | 1,111–1,876/s |

- 50 并发 p50 为 0.79–4.76 ms，与 P50/P61 同量级；但每类操作都有一轮撞上约 2 s
  的宿主停顿（如 silence 50 单轮 p95 1.97 s、吞吐 251.9 ops/s），把中位 p95 拉到
  79–103 ms，最大 p95 达 2.5 s。属于共享盘争用而非 API 路径变化（同期探针 P95
  13.77 ms，签发票也出现同类停顿）。
- 500 并发 create/silence 的 p50 与吞吐仍在 P50/P61 区间；ack/resolve 各有一轮约
  2 s 尾部停顿，中位 p95 为 0.59–1.38 s。判读不变：500 路突发可完成，但延迟敏感的
  批量 ack/resolve 建议按 100–200 路分批并避开续期/落盘窗口。

### 到期告警对账（ReconcileExpiry）

采用 `make bench-reconcile`（UTC 09:55:24–09:56:07，`-count=3`），取 3 轮中位数：

| 场景 | 100 张 | 500 张 | 1000 张 |
|---|---:|---:|---:|
| `steady`（只读 tick） | 1.03 ms | 5.01 ms | 9.34 ms |
| `kept`（2 写/证书） | 70.1 ms | 352.5 ms | 809.0 ms |
| `left`（3 写/证书） | 118.5 ms | 596.0 ms | 1,517.2 ms |

- 与 P39/P61 相比，只读 tick 与写路径均未退化：steady 1k 张 9.34 ms（P61 12.6 ms，
  P39 9.95 ms），kept/left 的差异仍在共享盘波动范围内；left 1k 张 1.52 s 是本轮
  单轮 1.57 s 离群拉高的中位，仍属秒级。
- 1,000 张补账 0.81 s、离场 1.52 s；按 P39 线性外推，10,000 张仍在 10–15 s 量级，
  低于 `certwarden_scheduler_tick_seconds > 30` 阈值；50,000 张需分片或改批量关闭。

### agent 生命周期遥测

采用 `make bench-agent-lifecycle`（UTC 09:55:22–09:55:24，`-count=3`，`-benchmem`），
取中位数：

| agent 数 | `BenchmarkAgentLifecycleProjection` 中位 | 分配 | `BenchmarkAgentLifecycleExposition` 中位 | 分配 |
|---:|---:|---:|---:|---:|
| 100 | 32.1 µs | 26.3 KB / 355 allocs | 56.4 µs | 50.4 KB / 729 allocs |
| 1,000 | 344.9 µs | 401 KB / 3,071 allocs | 527.2 µs | 476 KB / 7,038 allocs |
| 10,000 | 3.44 ms | 3.36 MB / 30,188 allocs | 6.62 ms | 5.93 MB / 70,086 allocs |

纯内存 CPU 工作，与本轮磁盘抖动基本无关；与 P49/P61 基线（P61：36.5 µs / 368.6 µs /
3.92 ms 与 57.1 µs / 597.8 µs / 7.06 ms）一致略优，10k agent 每次刷新仍为毫秒级。

容量结论与 P61 不变：50k 以内单实例足够，瓶颈在 ACME/CA/DNS 与磁盘 fsync；超过
100k 证书按证书 ID 分片到多个 SQLite 实例。发布前先跑 `make release-preflight`
（元数据、acceptance 索引、`make alert-threshold-drill`、`make docs-consistency`），
再跑完整 `make pre-release-check` 构建/测试门禁；容量巡检、发布检查单与阈值对账见
[`RELEASE-CHECKLIST.md`](../RELEASE-CHECKLIST.md)、[`RUNBOOK.md`](RUNBOOK.md) 与
[`alert-thresholds.md`](alert-thresholds.md)。

## P63 升级回滚与基准复跑（2026-12-19）

本轮不修改生产代码、基准代码、告警规则或安装器，只在 `origin/main` @ `5c91cfb`（p62 已
合入）上使用指定 Go 1.26.12 工具链复跑既有基准，为 p63-par-ops 的升级/回滚演练
（`make rollback-drill`）提供当前容量基线。机器仍为 12th Gen Intel Core i7-12700、20 逻辑
线程共享主机，Linux amd64；复跑期间根分区使用率约 89%、可用约 27 GiB，load average 约
8.6。100 次 4 KiB `fsync` 探针（UTC 12:00）中位 **7.10 ms**、P95 **8.48 ms**、均值
**7.37 ms**、最大 **14.57 ms**；中位数虽低，负载下仍出现多秒级落盘停顿。

复现命令（先确保 `go` 为 Go 1.26.12 工具链）：

```bash
make bench-issue BENCH_ISSUE_COUNT=5
make bench-agent-lifecycle
make bench-reconcile
make bench-alerts
```

### 签发与批量续期（100 并发 / 100 张）

首轮 `make bench-issue BENCH_ISSUE_COUNT=5`（UTC 11:58:00–11:58:21）的批量续期有一次
13.4 s 的共享盘停顿，约 12:02 复跑一轮得到干净窗口；下表采用复跑中位数：

| 场景 | 中位批次耗时 | 单证书 | 吞吐中位 | 采样区间 | 分配/批 |
|---|---:|---:|---:|---:|---:|
| 100 并发签发 | 158.7 ms | 1.59 ms | 630.1 certs/s | 140.0–169.0 ms（591.7–714.1/s），另有 224.6 ms 离群 | 5.95–6.19 MB / 93.3–93.8 k allocs（离群 8.75 MB / 98.2 k） |
| 100 张批量续期 | 804.3 ms | 8.04 ms | 124.3 renewals/s | 738.7–834.8 ms（119.8–135.4/s） | 7.78–8.31 MB / 141.4–142.8 k allocs |

与 P61/P62 同量级：P62 签发 182.2 ms（受两次约 1.96 s 停顿影响）、续期 776.2 ms；本轮
续期 738.7–834.8 ms 全部落回历史正常窗口，签发 5 轮中仅一次 224.6 ms 轻尾。首轮续期的
13.4 s 离群值（7.44 renewals/s）与 p23–p26 观察到的单批 4–8 s 停顿同类，p63 的脚本/文档
改动没有改变本地控制面热路径。

### 告警生命周期 API（50/500 并发）

采用首轮 `make bench-alerts`（UTC 11:59:26–12:00:26，`-count=3`），取 3 轮中位数：

| 操作 | 并发 | p50 中位 | p95 中位 | p95 最大 | 吞吐中位 | 吞吐区间 |
|---|---:|---:|---:|---:|---:|---:|
| create | 50 | 4.56 ms | 59.0 ms | 71.8 ms | 3,280/s | 2,993–3,376/s |
| ack | 50 | 4.25 ms | 59.7 ms | 1,793.8 ms | 2,021/s | 141.6–2,049/s |
| silence | 50 | 0.922 ms | 51.6 ms | 1,779.2 ms | 7,551/s | 279.0–8,054/s |
| resolve | 50 | 4.67 ms | 56.5 ms | 58.6 ms | 2,082/s | 2,003–2,133/s |
| create | 500 | 145.6 ms | 402.2 ms | 2,204.3 ms | 2,477/s | 901.9–2,490/s |
| ack | 500 | 195.0 ms | 700.9 ms | 1,069.0 ms | 1,869/s | 1,553–1,946/s |
| silence | 500 | 58.0 ms | 260.8 ms | 317.2 ms | 4,909/s | 4,080–5,247/s |
| resolve | 500 | 199.1 ms | 1,288.2 ms | 2,168.3 ms | 1,169/s | 1,159–2,147/s |

- 50 并发 p50 为 0.92–4.67 ms、create/silence 吞吐 3.3k/7.6k ops/s，与 P50/P61/P62
  同量级；ack 50 与 silence 50 各有一轮撞上约 1.8 s 宿主停顿（单轮 p95 约 1.8 s、
  吞吐骤降到 141.6/279.0 ops/s），把 p95 最大拉高，但中位 p95 仍为 51.6–59.7 ms。
- 500 并发 create p50 145.6 ms / 2,477 ops/s 优于 P61/P62；ack/resolve 中位 p95 为
  0.70/1.29 s，各有一轮约 2.2 s 尾部停顿。判读不变：500 路突发可完成但 p95 被共享盘
  放大，延迟敏感的批量 ack/resolve 仍建议按 100–200 路分批并避开续期落盘窗口。

### 到期告警对账（ReconcileExpiry）

首轮 `make bench-reconcile`（UTC 11:58:23–11:59:26）在 kept/left 多个档位出现 2–7 s
落盘停顿；约 12:01 复跑 `-count=3`，steady 与 kept 500 全部干净，下表采用复跑中位数：

| 场景 | 100 张 | 500 张 | 1000 张 |
|---|---:|---:|---:|
| `steady`（只读 tick） | 0.97 ms | 5.00 ms | 9.49 ms |
| `kept`（2 写/证书） | 65.4 ms | 362.4 ms | 998.5 ms |
| `left`（3 写/证书） | 116.6 ms | 666.3 ms | 1,269.6 ms |

- 只读 tick 与写路径均未退化：steady 1k 张 9.49 ms（P61 12.6 ms、P39 9.95 ms），
  kept 100/500 为 65.4/362.4 ms（P61 68.5/400.9 ms），left 100/1000 为 116.6/1,269.6 ms
  （P61 127.1/1,216.1 ms）。
- 复跑中 kept 1000 有一轮 2.62 s 离群（另两轮 784/998 ms）、left 500 有一轮 2.34 s
  离群（另两轮 616/666 ms）；首轮则出现 kept 500 3.97 s、kept 1000 2.62 s 及 left
  1000 两轮 5.5/6.9 s 的停顿。这些是共享盘队列抖动，P63 的只读 tick 始终稳定在
  0.97/5.00/9.49 ms，说明没有算法回归。
- 1,000 张补账约 1.0 s、离场约 1.27 s；按 P39 线性外推，10,000 张仍在 10–15 s 量级，
  低于 `certwarden_scheduler_tick_seconds > 30` 阈值；共享盘严重抖动时需按 p99 预留余量，
  50,000 张需分片或改批量关闭。

### agent 生命周期遥测

采用 `make bench-agent-lifecycle`（UTC 11:58:21–11:58:23，`-count=3`，`-benchmem`），
取中位数：

| agent 数 | `BenchmarkAgentLifecycleProjection` 中位 | 分配 | `BenchmarkAgentLifecycleExposition` 中位 | 分配 |
|---:|---:|---:|---:|---:|
| 100 | 40.7 µs | 26.3 KB / 355 allocs | 60.2 µs | 50.4 KB / 729 allocs |
| 1,000 | 398.9 µs | 401 KB / 3,071 allocs | 558.6 µs | 476 KB / 7,038 allocs |
| 10,000 | 4.45 ms | 3.36 MB / 30,188 allocs | 8.11 ms | 5.93 MB / 70,086 allocs |

纯内存 CPU 工作，与本轮磁盘抖动基本无关；与 P49/P61/P62 基线（P62：32.1 µs / 344.9 µs /
3.44 ms 与 56.4 µs / 527.2 µs / 6.62 ms）相比本轮整体高约 10–25%，与同期 load average
8.6 的 CPU 争用一致，仍远低于毫秒级刷新的运维预算。

容量结论不变：50k 以内单实例足够，瓶颈在 ACME/CA/DNS 与磁盘 fsync；超过 100k 证书按
证书 ID 分片到多个 SQLite 实例。发布前先跑 `make release-preflight` 与 `make rollback-drill`
确认发布元数据、阈值演练、文档契约和升级/回滚链路，再跑完整 `make pre-release-check`
构建/测试门禁；容量巡检、发布检查单、回滚步骤与阈值对账见
[`RELEASE-CHECKLIST.md`](../RELEASE-CHECKLIST.md)、[`docs/RELEASE.md`](RELEASE.md)、
[`RUNBOOK.md`](RUNBOOK.md) 与 [`alert-thresholds.md`](alert-thresholds.md)。

## P64 告警升级 CLI 演练与基准复跑（2026-12-19）

本轮不修改生产代码、基准代码、告警规则或安装器，只在 `origin/main` @ `87d9592`
（p63 已合入）上使用 Go 1.26.12 复跑既有基准，为 p64-par-ops 的告警升级 CLI 演练
（`make alert-escalation-drill`）提供当前容量基线。机器仍为 12th Gen Intel Core i7-12700、
20 逻辑线程共享主机，Linux amd64；复跑期间根分区使用率约 90%、可用约 24 GiB，
load average 约 11.7–17.5，明显高于 P63 的 8.6。100 次 4 KiB `fsync` 探针（UTC 13:16）
中位 **151.52 ms**、P95 **1,859.38 ms**、均值 **516.30 ms**、最大 **2,804.06 ms**，
比 P63 的 7.10 ms 中位差一个数量级以上；同期出现多次 2–19 s 落盘停顿，绝对耗时不具
可比性，主要用于确认算法与分配稳定性。

复现命令（先确保 `go` 为 Go 1.26.12 工具链）：

```bash
make bench-issue BENCH_ISSUE_COUNT=5
make bench-agent-lifecycle
make bench-reconcile
make bench-alerts
```

### 签发与批量续期（100 并发 / 100 张）

首轮 `make bench-issue BENCH_ISSUE_COUNT=5`（UTC 13:17:06–13:17:49）出现一次 2.37 s 签发
离群和一次 5.14 s 续期离群；约 13:22 复跑一轮得到无秒级离群的窗口，下表采用复跑中位数：

| 场景 | 中位批次耗时 | 单证书 | 吞吐中位 | 采样区间 | 分配/批 |
|---|---:|---:|---:|---:|---:|
| 100 并发签发 | 276.2 ms | 2.76 ms | 362.1 certs/s | 255.9–298.9 ms（334.6–390.7/s） | 5.88–6.17 MB / 93.3–94.0 k allocs |
| 100 张批量续期 | 1,146.0 ms | 11.46 ms | 87.3 renewals/s | 862.9–1,565.8 ms（63.9–115.9/s） | 7.79–7.85 MB / 141.4–141.7 k allocs |

首轮签发中位 268.5 ms、续期中位 1,891.6 ms，离群值分别为 2.37 s（42.2 certs/s）与
5.14 s（19.4 renewals/s）。与 P63（158.7 ms / 804.3 ms）相比本轮签发约慢 1.7×、续期
约慢 1.4×，但仍处在 P25–P63 的 fsync 敏感区间；alloc/op 与 P63 基本一致，说明差异来自
宿主 I/O/CPU 争用而非代码回归。

### 告警生命周期 API（50/500 并发）

采用复跑 `make bench-alerts`（UTC 13:23:08–13:24:24，`-count=3`），取 3 轮中位数：

| 操作 | 并发 | p50 中位 | p95 中位 | p95 最大 | 吞吐中位 | 吞吐区间 |
|---|---:|---:|---:|---:|---:|---:|
| create | 50 | 5.06 ms | 56.8 ms | 60.9 ms | 3,272/s | 2,950–3,521/s |
| ack | 50 | 4.68 ms | 58.5 ms | 1,069.1 ms | 2,069/s | 249.5–2,069/s |
| silence | 50 | 1.07 ms | 52.8 ms | 53.8 ms | 7,394/s | 7,327–7,514/s |
| resolve | 50 | 4.48 ms | 56.8 ms | 77.1 ms | 2,093/s | 1,859–2,131/s |
| create | 500 | 146.6 ms | 400.2 ms | 3,422.3 ms | 2,460/s | 414.1–2,479/s |
| ack | 500 | 166.1 ms | 548.0 ms | 2,193.3 ms | 2,014/s | 825.3–2,098/s |
| silence | 500 | 63.7 ms | 284.6 ms | 292.2 ms | 4,535/s | 4,357–4,546/s |
| resolve | 500 | 266.2 ms | 1,151.0 ms | 2,135.7 ms | 955.9/s | 945.2–1,411/s |

- 50 并发 create/silence 吞吐 3.3k/7.4k ops/s、p50 为 1.07–5.06 ms，与 P63（3.3k/7.6k、
  0.92–4.67 ms）同量级；ack 50 有一轮撞上约 2.0 s 宿主停顿（单轮 p95 1.07 s、吞吐
  249.5 ops/s），中位 p95 仍为 58.5 ms。
- 500 并发 create p50 146.6 ms / 2,460 ops/s 与 P63（145.6 ms / 2,477 ops/s）一致；
  create 一轮 12.1 s 停顿把该轮 p95 拉到 3.42 s，ack 也有一轮 6.06 s 停顿；resolve
  中位 p95 1.15 s，三轮中有两轮超过 0.95 s。判读不变：500 路突发可完成但 p95 被共享盘
  放大，延迟敏感的批量 ack/resolve 仍建议按 100–200 路分批并避开续期落盘窗口。

### 到期告警对账（ReconcileExpiry）

采用复跑 `make bench-reconcile`（UTC 13:22:08–13:23:08，`-count=3`），取中位数：

| 场景 | 100 张 | 500 张 | 1000 张 |
|---|---:|---:|---:|
| `steady`（只读 tick） | 1.14 ms | 7.01 ms | 12.86 ms |
| `kept`（2 写/证书） | 102.9 ms | 486.8 ms | 864.9 ms |
| `left`（3 写/证书） | 165.7 ms | 781.4 ms | 1,259.1 ms |

- 只读 tick 为 1.14/7.01/12.86 ms（P63 0.97/5.00/9.49 ms），kept 100 为 102.9 ms
  （P63 65.4 ms，其中一轮 333.5 ms），left 100/500/1000 为 165.7/781.4/1,259.1 ms
  （P63 116.6/666.3/1,269.6 ms）。除 kept 100 与 left 500 各一次 333.5 ms / 5.83 s
  离群外，写路径与 P63 同量级；只读 tick 仍远低于 30 s 调度告警阈值。
- 首轮（UTC 13:17:54–13:19:51）负载更高：steady 1.95/5.49/13.45 ms，kept
  93.6/482.5/1,585.4 ms，left 2,016.9/1,361.8/7,591.0 ms，其中 left 500 出现一次
  6.70 s 停顿。复跑确认这是共享盘队列抖动，不是对账算法回归；1,000 张补账约 0.86 s、
  离场约 1.26 s，按 P39 线性外推 10,000 张仍在 10–15 s 量级。

### agent 生命周期遥测

采用复跑 `make bench-agent-lifecycle`（UTC 13:24:24–13:24:36，`-count=3`，`-benchmem`），
取中位数：

| agent 数 | `BenchmarkAgentLifecycleProjection` 中位 | 分配 | `BenchmarkAgentLifecycleExposition` 中位 | 分配 |
|---:|---:|---:|---:|---:|
| 100 | 70.3 µs | 26.3 KB / 355 allocs | 89.2 µs | 50.4 KB / 729 allocs |
| 1,000 | 1.69 ms | 401 KB / 3,071 allocs | 3.17 ms | 476 KB / 7,038 allocs |
| 10,000 | 18.56 ms | 3.36 MB / 30,189 allocs | 33.64 ms | 5.93 MB / 70,083 allocs |

纯内存 CPU 工作，分配与 P63 完全一致；绝对耗时比 P63（40.7 µs / 398.9 µs / 4.45 ms 与
60.2 µs / 558.6 µs / 8.11 ms）高约 1.5–5.7×，与同期 load average 11.7–17.5 的 CPU 争用
一致，仍未达到毫秒级刷新的运维预算量级。

容量结论不变：50k 以内单实例足够，瓶颈在 ACME/CA/DNS 与磁盘 fsync；超过 100k 证书按
证书 ID 分片到多个 SQLite 实例。发布前先跑 `make release-preflight`、
`make alert-escalation-drill` 与 `make rollback-drill` 确认发布元数据、告警升级 CLI 演练、
文档契约和升级/回滚链路，再跑完整 `make pre-release-check` 构建/测试门禁；容量巡检、
发布检查单、告警处置与阈值对账见 [`RELEASE-CHECKLIST.md`](../RELEASE-CHECKLIST.md)、
[`docs/RELEASE.md`](RELEASE.md)、[`runbook-alert-escalation.md`](runbook-alert-escalation.md)、
[`RUNBOOK.md`](RUNBOOK.md) 与 [`alert-thresholds.md`](alert-thresholds.md)。

## P65 看板发布 CLI 演练与基准复跑（2026-12-19）

本轮不修改生产代码、基准代码、看板渲染逻辑或安装器，只在 `origin/main` @ `ede1552`
（p64 已合入）上使用 Go 1.26.12 复跑既有基准，为 p65-par-ops 的看板发布/对账 CLI 演练
（`make dashboard-drill`）提供当前容量基线。机器仍为 12th Gen Intel Core i7-12700、
20 逻辑线程共享主机，Linux amd64；复跑期间根分区使用率约 92%、可用约 21 GiB，
load average 约 11.5–13.6（5 分钟均值约 7.2）。100 次 4 KiB `fsync` 探针（UTC 14:08:32）
中位 **7.44 ms**、P95 **22.50 ms**、均值 **11.18 ms**、最大 **47.77 ms**，明显好于 P64
的 151.52 ms 中位，但写路径仍出现一次 9.99 s 与两次约 4 s 的共享盘离群。

复现命令（先确保 `go` 为 Go 1.26.12 工具链）：

```bash
make bench-issue BENCH_ISSUE_COUNT=5
make bench-agent-lifecycle
make bench-reconcile
make bench-alerts
```

### 签发与批量续期（100 并发 / 100 张）

`make bench-issue BENCH_ISSUE_COUNT=5`（UTC 14:08:32–14:08:49，`-count=5`）取 5 轮中位数：

| 场景 | 中位批次耗时 | 单证书 | 吞吐中位 | 采样区间 | 分配/批 |
|---|---:|---:|---:|---:|---:|
| 100 并发签发 | 157.9 ms | 1.58 ms | 633.3 certs/s | 149.1–266.0 ms（375.9–670.9/s） | 5.89–8.90 MB / 93.3–98.3 k allocs |
| 100 张批量续期 | 790.2 ms | 7.90 ms | 126.6 renewals/s | 730.8–9,994.6 ms（10.0–136.8/s） | 7.81–8.26 MB / 141.6–142.5 k allocs |

- 签发 5 轮为 157.6–187.1 ms，仅首轮出现 266.0 ms（375.9 certs/s）；与 P63
  （158.7 ms / 630.6 certs/s）基本持平，比 P64 受高 I/O 争用时的 276.2 ms 快约 1.75×，
  与 fsync 探针从 151.5 ms 回落到 7.44 ms 一致。
- 续期 4 轮为 730.8–885.6 ms（112.9–136.8 renewals/s），另有一轮撞上 9.99 s 落盘停顿
  （10.0 renewals/s）；中位 790.2 ms 与 P63（804.3 ms）同量级。alloc/op 与 P63/P64
  基本一致（签发约 93–98 k、续期约 142 k），确认差异来自宿主 I/O 队列而非代码回归。

### 告警生命周期 API（50/500 并发）

`make bench-alerts`（UTC 14:09:32–14:10:25，`-count=3`），取 3 轮中位数：

| 操作 | 并发 | p50 中位 | p95 中位 | p95 最大 | 吞吐中位 | 吞吐区间 |
|---|---:|---:|---:|---:|---:|---:|
| create | 50 | 4.25 ms | 55.0 ms | 55.6 ms | 3,511/s | 3,376–3,519/s |
| ack | 50 | 4.26 ms | 60.4 ms | 107.9 ms | 2,035/s | 1,622–2,049/s |
| silence | 50 | 0.83 ms | 47.8 ms | 48.5 ms | 8,270/s | 8,191–8,533/s |
| resolve | 50 | 4.27 ms | 57.7 ms | 58.3 ms | 2,092/s | 2,057–2,101/s |
| create | 500 | 162.9 ms | 436.7 ms | 2,030.8 ms | 2,276/s | 1,247–2,502/s |
| ack | 500 | 159.4 ms | 530.5 ms | 2,045.1 ms | 2,042/s | 1,170–2,087/s |
| silence | 500 | 58.7 ms | 279.6 ms | 1,906.5 ms | 4,595/s | 1,771–5,122/s |
| resolve | 500 | 192.0 ms | 568.0 ms | 2,395.9 ms | 1,896/s | 1,093–2,027/s |

- 50 并发 create/silence 吞吐 3.5k/8.3k ops/s、p50 0.83–4.27 ms，与 P64（3.3k/7.4k、
  1.07–5.06 ms）同量级；ack 50 首轮 p95 107.9 ms 略高但仍为亚秒级，其余两轮 59–60 ms。
- 500 并发 create/ack/silence/resolve 各有一轮遇到约 1.9–2.4 s 的 p95 落盘停顿，但中位
  p95 仍为 279.6–568.0 ms，create/ack 吞吐约 2.0–2.3k ops/s、resolve 1.9k ops/s，与
  P64 中位（create 146.6 ms/2,460/s、ack 166.1 ms/548 ms、silence 63.7 ms/284.6 ms、
  resolve 266.2 ms/1,151 ms）同量级或更好。判读不变：500 路突发可完成但 p95 被共享盘
  放大，延迟敏感的批量 ack/resolve 仍建议按 100–200 路分批并避开续期落盘窗口。

### 到期告警对账（ReconcileExpiry）

`make bench-reconcile`（UTC 14:08:52–14:09:32，`-count=3`），取中位数：

| 场景 | 100 张 | 500 张 | 1000 张 |
|---|---:|---:|---:|
| `steady`（只读 tick） | 1.02 ms | 5.21 ms | 9.39 ms |
| `kept`（2 写/证书） | 63.0 ms | 548.2 ms | 799.1 ms |
| `left`（3 写/证书） | 116.9 ms | 634.3 ms | 1,178.0 ms |

- 只读 tick 为 1.02/5.21/9.39 ms，回到 P63（0.97/5.00/9.49 ms）水平，远低于 30 s
  调度告警阈值；P64 同项为 1.14/7.01/12.86 ms。
- `kept` 每组 3 轮中，500 与 1000 各有一轮落盘离群：500 为 4.16 s、1000 为 4.70 s，
  其余两轮分别约 0.50–0.55 s 与 0.80 s；`left` 为 116.9/634.3/1,178.0 ms，与 P63
  （116.6/666.3/1,269.6 ms）和 P64（165.7/781.4/1,259.1 ms）同量级。写路径耗时受
  共享盘队列支配，1,000 张补账约 0.8 s、离场约 1.18 s，按线性外推 10,000 张仍在
  10–15 s 量级，容量结论不变。

### agent 生命周期遥测

`make bench-agent-lifecycle`（UTC 14:08:49–14:08:52，`-count=3`，`-benchmem`），取中位数：

| agent 数 | `BenchmarkAgentLifecycleProjection` 中位 | 分配 | `BenchmarkAgentLifecycleExposition` 中位 | 分配 |
|---:|---:|---:|---:|---:|
| 100 | 46.8 µs | 26.3 KB / 355 allocs | 58.8 µs | 50.4 KB / 729 allocs |
| 1,000 | 381.0 µs | 401 KB / 3,071 allocs | 601.4 µs | 476 KB / 7,038 allocs |
| 10,000 | 3.98 ms | 3.36 MB / 30,188 allocs | 7.07 ms | 5.93 MB / 70,086 allocs |

纯内存 CPU 工作，分配与 P63/P64 完全一致（10,000 档 alloc 计数因采样批次显示为
30,188–30,189 与 70,085–70,086）；绝对耗时与 P63（40.7 µs / 398.9 µs / 4.45 ms 与
60.2 µs / 558.6 µs / 8.11 ms）相差约 -9%–+15%，比 P64 高负载窗口（70.3 µs / 1.69 ms /
18.56 ms 与 89.2 µs / 3.17 ms / 33.64 ms）明显回落，仍未达到毫秒级刷新的运维预算量级。

容量结论不变：50k 以内单实例足够，瓶颈在 ACME/CA/DNS 与磁盘 fsync；超过 100k 证书按
证书 ID 分片到多个 SQLite 实例。发布前先跑 `make release-preflight`、`make dashboard-drill`、
`make alert-escalation-drill` 与 `make rollback-drill` 确认发布元数据、看板发布 CLI 演练、
告警升级 CLI 演练、文档契约和升级/回滚链路，再跑完整 `make pre-release-check` 构建/测试门禁；
看板对账、容量巡检、发布检查单、告警处置与阈值对账见
[`DASHBOARD.md`](DASHBOARD.md)、[`RELEASE-CHECKLIST.md`](../RELEASE-CHECKLIST.md)、
[`docs/RELEASE.md`](RELEASE.md)、[`runbook-alert-escalation.md`](runbook-alert-escalation.md)、
[`RUNBOOK.md`](RUNBOOK.md) 与 [`alert-thresholds.md`](alert-thresholds.md)。

## P66 审计归档/保留 CLI 演练与基准复跑（2026-12-19）

本轮不修改生产代码、审计存储/CLI、基准代码、安装器或发布流程，只在 `origin/main` @
`daadceb`（p65-par-ops 已合入）上使用 Go 1.26.12 复跑既有基准，为 p66-par-ops 的审计
归档/保留 CLI 演练（`make audit-drill`）提供当前容量基线。机器仍为 12th Gen Intel Core
i7-12700、20 逻辑线程共享主机，Linux amd64；复跑期间根分区使用率 93%、可用约 18 GiB。
首轮从 UTC 15:09:24 开始（load average 4.93），15:11:25 结束；见首轮出现 1.97 s 签发停顿、
约 5 s 对账停顿和 500 并发告警慢轮后，于 UTC 15:15:57–15:17:31 复跑整组（start load
average 3.01、结束 4.82）。复跑前 UTC 15:15:25 的 100 次 4 KiB `fsync` 探针中位
**7.18 ms**、P95 **7.70 ms**、均值 **7.39 ms**、最大 **14.10 ms**，与 P65（7.44/22.50 ms）
同量级；两轮仍共出现约 2.6 s 与 4.1 s 的共享盘离群。

复现命令（先确保 `go` 为 Go 1.26.12 工具链）：

```bash
make bench-issue BENCH_ISSUE_COUNT=5
make bench-agent-lifecycle
make bench-reconcile
make bench-alerts
```

### 签发与批量续期（100 并发 / 100 张）

复跑 `make bench-issue BENCH_ISSUE_COUNT=5`（UTC 15:15:57 起，`-count=5`）取 5 轮中位数：

| 场景 | 中位批次耗时 | 单证书 | 吞吐中位 | 采样区间 | 分配/批 |
|---|---:|---:|---:|---:|---:|
| 100 并发签发 | 174.4 ms | 1.74 ms | 573.4 certs/s | 144.6–209.3 ms（477.8–691.4/s） | 5.92–9.02 MB / 93.5–98.4 k allocs |
| 100 张批量续期 | 839.1 ms | 8.39 ms | 119.2 renewals/s | 764.0–2,606.6 ms（38.4–130.9/s） | 7.79–8.26 MB / 141.3–142.6 k allocs |

- 签发 5 轮全部落在 144.6–209.3 ms（477.8–691.4 certs/s），中位 174.4 ms 比 P65
  （157.9 ms / 633.3/s）约慢 10%，在共享机波动范围内；alloc/op 与 P65（5.89–8.90 MB /
  93.3–98.3 k）基本一致。
- 续期 3 轮为 764.0–839.1 ms（119.2–130.9 renewals/s），另两轮撞上共享盘停顿约 2.57 s
  与 2.61 s（38.4/38.9 renewals/s）；中位 839.1 ms 仍与 P65（790.2 ms）和 P63
  （804.3 ms）同量级，alloc/op 不变（约 141–143 k）。
- 首轮（UTC 15:09:24–15:11:25）签发中位 216.4 ms / 462.0/s，含一轮 1.97 s 停顿；续期
  中位 927.7 ms / 107.8/s，5 轮 862.7–1,118.4 ms。复跑排除了秒级停顿后签发回到
  144.6–209.3 ms，确认差异来自宿主 I/O 队列而非代码回归。

### 告警生命周期 API（50/500 并发）

复跑 `make bench-alerts`（UTC 15:16 起，`-count=3`），取 3 轮中位数：

| 操作 | 并发 | p50 中位 | p95 中位 | p95 最大 | 吞吐中位 | 吞吐区间 |
|---|---:|---:|---:|---:|---:|---:|
| create | 50 | 4.35 ms | 57.5 ms | 69.0 ms | 3,387/s | 2,830–3,430/s |
| ack | 50 | 4.66 ms | 60.5 ms | 60.9 ms | 2,006/s | 1,896–2,030/s |
| silence | 50 | 0.81 ms | 49.2 ms | 49.4 ms | 8,072/s | 8,060–8,494/s |
| resolve | 50 | 6.93 ms | 63.0 ms | 66.9 ms | 1,868/s | 1,812–1,898/s |
| create | 500 | 161.4 ms | 422.8 ms | 1,969.5 ms | 2,298/s | 1,279–2,440/s |
| ack | 500 | 173.9 ms | 516.7 ms | 1,736.2 ms | 2,016/s | 1,204–2,143/s |
| silence | 500 | 56.1 ms | 236.3 ms | 269.2 ms | 4,991/s | 4,892–5,325/s |
| resolve | 500 | 152.3 ms | 500.8 ms | 528.3 ms | 2,092/s | 2,036–2,163/s |

- 50 并发 create/silence 吞吐 3.4k/8.1k ops/s、p50 0.81–6.93 ms，与 P65（3.5k/8.3k、
  0.83–4.27 ms）同量级；ack/resolve p50 略高 0.4–2.7 ms，仍为亚 10 ms。
- 500 并发 create/ack 各有一轮遇到约 1.7–2.0 s 的 p95 落盘停顿，中位 p50 仍为
  161–174 ms、p95 423–517 ms、吞吐约 2.0–2.3k ops/s；silence/resolve 3 轮均无秒级离群，
  p95 分别为 236 ms 和 501 ms。首轮 500 并发 create 曾整体偏慢（中位 p50 232.2 ms、
  822 ops/s），复跑在更低负载窗口恢复；容量判读不变：突发可完成但 p95 被共享盘放大，
  延迟敏感的批量 ack/resolve 仍建议按 100–200 路分批并避开续期落盘窗口。

### 到期告警对账（ReconcileExpiry）

复跑 `make bench-reconcile`（UTC 15:16 起，`-count=3`），取中位数：

| 场景 | 100 张 | 500 张 | 1000 张 |
|---|---:|---:|---:|
| `steady`（只读 tick） | 0.98 ms | 5.07 ms | 9.18 ms |
| `kept`（2 写/证书） | 60.8 ms | 364.7 ms | 792.2 ms |
| `left`（3 写/证书） | 117.3 ms | 597.6 ms | 1,197.5 ms |

- 只读 tick 为 0.98/5.07/9.18 ms，与 P65（1.02/5.21/9.39 ms）和 P63
  （0.97/5.00/9.49 ms）持平，远低于 30 s 调度告警阈值。
- `kept` 3 轮全部洁净（100 为 60.5–62.8 ms、500 为 355.5–388.8 ms、1000 为
  746.7–818.6 ms），中位 364.7 ms 比 P65 的 548.2 ms 快约 33%；`left` 的中位
  117.3/597.6/1,197.5 ms 与 P65（116.9/634.3/1,178.0 ms）同量级，其中 left-500
  有一轮 4.13 s 离群，另两轮为 597.6/593.7 ms。
- 首轮曾出现 left-1000 两轮 4.89/5.07 s（中位被抬到 4.89 s）与 kept-1000 一轮
  2.83 s；复跑 left-1000 三轮为 1,180.9–1,204.7 ms、kept-1000 为 746.7–818.6 ms。
  容量结论不变：1,000 张补账约 0.8 s、离场约 1.2 s，按线性外推 10,000 张仍在
  10–15 s 量级。

### agent 生命周期遥测

复跑 `make bench-agent-lifecycle`（UTC 15:16 起，`-count=3`，`-benchmem`），取中位数：

| agent 数 | `BenchmarkAgentLifecycleProjection` 中位 | 分配 | `BenchmarkAgentLifecycleExposition` 中位 | 分配 |
|---:|---:|---:|---:|---:|
| 100 | 43.7 µs | 26.3 KB / 355 allocs | 59.2 µs | 50.4 KB / 729 allocs |
| 1,000 | 429.4 µs | 401.5 KB / 3,071 allocs | 603.7 µs | 475.7 KB / 7,038–7,039 allocs |
| 10,000 | 4.06 ms | 3.36 MB / 30,188–30,189 allocs | 6.92 ms | 5.93 MB / 70,085–70,086 allocs |

纯内存 CPU 工作，分配与 P63/P65 完全一致。绝对耗时与 P65（46.8 µs / 381.0 µs / 3.98 ms
与 58.8 µs / 601.4 µs / 7.07 ms）相差约 -7%–+13%，10,000 档仍为个位数毫秒，远低于
分钟级刷新预算。

容量结论不变：50k 以内单实例足够，瓶颈在 ACME/CA/DNS 与磁盘 fsync；超过 100k 证书按
证书 ID 分片到多个 SQLite 实例。发布前先跑 `make release-preflight`、`make audit-drill`、
`make dashboard-drill`、`make alert-escalation-drill` 与 `make rollback-drill` 确认发布元数据、
审计归档/保留 CLI 演练、看板发布 CLI 演练、告警升级 CLI 演练、文档契约和升级/回滚链路，
再跑完整 `make pre-release-check` 构建/测试门禁；审计归档策略、保留清理、容量巡检、发布
检查单与告警处置见 [`ACCEPTANCE-AUDIT.md`](ACCEPTANCE-AUDIT.md)、
[`DASHBOARD.md`](DASHBOARD.md)、[`RELEASE-CHECKLIST.md`](../RELEASE-CHECKLIST.md)、
[`docs/RELEASE.md`](RELEASE.md)、[`runbook-alert-escalation.md`](runbook-alert-escalation.md)、
[`RUNBOOK.md`](RUNBOOK.md) 与 [`alert-thresholds.md`](alert-thresholds.md)。

## 容量建议

以 90 天证书、30 天续期窗口估算：稳态每日续期量 ≈ `证书数 / 90`。

| 证书规模 | 每日续期量 | 平均续期速率 | 建议 |
|---:|---:|---:|---|
| 10,000 | ~111 | 0.0013/s | 单实例，默认配置足够 |
| 50,000 | ~556 | 0.0064/s | 单实例；关注扫描内存与磁盘 fsync p99 |
| 100,000 | ~1,111 | 0.0129/s | 建议按证书 ID 分片为 2+ 实例，或先优化扫描 |
| > 100,000 | > 1,111 | — | 必须分片；SQLite 单写连接是硬瓶颈 |

具体建议：

1. **50k 以内保持单实例**。稳态续期速率比本地吞吐上限低 4 个数量级，
   真正的限制是 ACME/CA 限流与 DNS 传播，而不是本地持久化。
2. **控制突发**。`ProcessDue` 每轮最多 100 条，默认 `renewal.concurrency: 8`；
   p23/p25 实测 100 张约 0.9 秒；p25 在生产路径上测到 16 路约 146/s、32 路约
   182/s（目标盘 fsync P95 522 ms），p26 复测 8/16/32/64 并发分别为
   0.94/0.67/0.54/0.49 秒，但 64 并发的尾延迟和争用明显更高。默认并发已足够平滑
   单实例突发，继续调高前先确认 CA 配额、DNS 传播和磁盘 fsync p99 都有余量；
   `renewal.concurrency: 1` 可回到
   串行行为。
3. **磁盘优先**。续期落盘是 fsync 密集型。生产应使用 fsync p99 低的本地
   SSD；网络盘/高延迟云盘会把单次续期从几十毫秒推到数百毫秒。
4. **监控扫描耗时与内存**。50k 证书一次扫描分配约 61 MB；若 Tick 超过
   扫描周期的 10%（默认 >30 s）或 GC 峰值影响服务，应按证书 ID 分片，
   或把 `ListExpiring` 改为分批游标（需改代码）。
5. **磁盘容量**。每证书保留 3 个版本（`GC keep=3`），每版本 5 个文件。
   双 SAN 的 ECDSA 证书每版本约 3–5 KB，含中间链约 5–8 KB：
   50k 证书约 0.75–1.2 GB 证书数据，另加 SQLite、WAL 与备份保留。
   备份建议按“数据目录 × 2 + 30 天增量”预留。
6. **扩展路径**。超过 100k 证书时，优先按 `cert_` 前缀/租户分片到多个
   独立实例（各自 SQLite），而不是提高单库并发；这与当前单写连接模型一致。

容量巡检、升级前检查单和分片处置见 [`RUNBOOK.md` §7](RUNBOOK.md#7-容量与规模)；
`certwarden_certificates_total` 与 `certwarden_scheduler_tick_seconds` 的告警阈值见
[`MONITORING.md` §1.2](MONITORING.md#12-容量告警)。复测命令为 `make bench BENCH_COUNT=3`、
`make bench-rotation` 和 `make bench-storm`，应在空闲机器上比较中位数。

## 已知偏差

- in-process issuer 省去了 ACME 账户、订单轮询、CA 签名、DNS-01 传播与网络
  重试；真实续期 P95 通常由这些外部步骤决定。
- 多 CA 轮换基准同样使用进程内本地 CA，但保留完整校验、私钥加密、文件
  `fsync` 和 SQLite 写入，因此能代表本地控制面与持久化成本的上限。
- 开发机共享且磁盘接近满载（p20 复测时使用率 99%、可用约 3.3 GiB，p26 复测时
  99%、可用约 4.1 GiB），fsync 延迟波动大；同一基准不同时间点的绝对值可能相差数倍。
  已观测到单 worker 53–175 ms/op、单批 4–8 s 的离群值。
- 基准使用 `/tmp` 临时目录，未包含备份、压缩、异地复制等运维链路的开销；
  生产数据盘、文件系统和挂载参数不同会改变绝对耗时。
- 表中并发吞吐为对应 `-count` 的复测区间（p26 高并发表为 `-count=7`，风暴表为
  `-count=5`）；单轮 `-count=1` 仅用于快速判断量级。
