# Certwarden 压力与规模基准

本文记录证书续期、SQLite 存储与持久化写入路径的基准数据，并据此给出容量建议。
基准代码位于：

- `internal/store/benchmark_test.go`：大规模 store 扫描、到期续期查询、点查、版本写入
- `internal/certrepo/benchmark_test.go`：单次续期落盘（校验 + 私钥封装 + fsync + SQLite）
- `internal/renewal/benchmark_test.go`：多证书并发续期端到端吞吐、调度扫描

> 适用版本：`v1.0.0`（以仓库根目录 [`VERSION`](../VERSION) 为准）。
> 最近复测：2026-12-12 UTC，基于 `origin/main` @ `3b074e3`。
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
| 内存 | 31 GiB，共享开发机，未隔离；测试时 load average 约 1–3 |
| 磁盘 | ext4 + NVMe，使用率 100%，可用空间 <1 GiB，共享 I/O |
| OS | Linux amd64 |
| Go | go1.25.5 |
| SQLite | `modernc.org/sqlite`，WAL，`synchronous=NORMAL`，`MaxOpenConns(1)` |
| 文件持久化 | 每个证书版本 5 个文件，逐文件 `fsync`，另加 2 次目录 `fsync` |

该机器单次 4 KiB 文件 `fsync` 实测（100 次）：中位数 **7.18 ms**，P95 **9.37 ms**，
均值 **7.56 ms**，明显高于空闲 NVMe。持久化密集型基准主要受此影响，绝对值会随
磁盘/云盘 fsync 延迟大幅变化，但相对趋势可复用。作为对照，`/dev/shm` 上同样操作的
`fsync` 约 0.3 µs，说明瓶颈在真实块设备而非系统调用本身。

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
```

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
私钥封装、5 个文件 `fsync`、2 次目录 `fsync`、版本与 current 指针事务。
`BenchmarkSaveIssuedVersionsSizes` 在同一路径上对比 1 个和 100 个 SAN。

| 场景 | 耗时 | 内存分配 |
|---|---:|---:|
| 2 个 SAN | 48.0 ms | 56 KB / 935 allocs |
| 1 个 SAN | 49.9 ms | 55 KB / 913 allocs |
| 100 个 SAN | 53.8 ms | 187 KB / 2.5 k allocs |

结论：

- 时间由 **fsync 次数**主导，SAN 数量从 1 增到 100 对耗时没有显著影响（约 +8%）。
- 在文件 fsync 中位数 7.18 ms 的磁盘上，约 8 次同步写解释了几乎全部耗时；
  CPU/加密不是瓶颈。
- 若更换为低延迟本地 SSD，该路径可降到数毫秒量级（需以目标环境实测为准）。
- 生产使用网络盘/高延迟云盘时，应按 fsync p95 而非平均值规划续期窗口与并发。

## 多证书并发续期

`BenchmarkConcurrentRenewal` 使用真实 SQLite + `certrepo` 布局，每轮执行：
`Schedule` → `Execute`（签发、加密、落盘、更新 renewal 行）。证书池 256，
并发数小于池大小，避免同一证书并发续期触发唯一索引。

| workers | 单次耗时 | 本地吞吐 |
|---:|---:|---:|
| 1 | 53–60 ms | 17–19 renewals/s |
| 4 | 29–34 ms | 30–35 renewals/s |
| 8 | 18–20 ms | 49–57 renewals/s |
| 16 | 11.0–11.2 ms | 89–91 renewals/s |

结论：

- 单 worker 与单次落盘基准一致（约 50–60 ms），说明调度与状态更新开销很小。
- 16 并发相对单并发约 **5×**，但远低于线性：SQLite 单写连接 + fsync 串行化。
- 本地控制面吞吐上限约 **90–110 renewals/s**；继续加 worker 收益递减，建议
  `ProcessDue` 并发不超过 8–16。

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
2. **控制突发**。`ProcessDue` 每轮最多 100 条；16 并发下约 1 秒处理完，
   单并发约 5 秒。默认行为足以平滑 CA 限流，无需再放大并发。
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

## 已知偏差

- in-process issuer 省去了 ACME 账户、订单轮询、CA 签名、DNS-01 传播与网络
  重试；真实续期 P95 通常由这些外部步骤决定。
- 开发机共享且磁盘接近满载（复测时使用率 100%、可用 <1 GiB），fsync 延迟波动大；
  同一基准不同时间点的绝对值可能相差数倍。已观测到单 worker 53–175 ms/op。
- 基准使用 `/tmp` 临时目录，未包含备份、压缩、异地复制等运维链路的开销；
  生产数据盘、文件系统和挂载参数不同会改变绝对耗时。
- 表中并发吞吐为 `-count=2` 的复测区间；单轮 `-count=1` 仅用于快速判断量级。
