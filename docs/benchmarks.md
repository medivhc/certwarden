# Certwarden 压力与规模基准（P5）

本文记录证书续期、SQLite 存储与持久化写入路径的基准数据，并据此给出容量建议。
基准代码位于：

- `internal/store/benchmark_test.go`：大规模 store 扫描、到期续期查询、点查、版本写入
- `internal/certrepo/benchmark_test.go`：单次续期落盘（校验 + 私钥封装 + fsync + SQLite）
- `internal/renewal/benchmark_test.go`：多证书并发续期端到端吞吐、调度扫描

> 数据来自开发机的一次测量，用于判断量级和瓶颈，不作为 SLA 或采购承诺。
> ACME/CA/DNS 网络耗时被 in-process issuer 替代，因此结果代表**本地控制面**上限。

## 测试环境

| 项目 | 值 |
|---|---|
| CPU | 12th Gen Intel(R) Core(TM) i7-12700（12 核 / 20 线程） |
| 内存 | 共享开发机，未隔离 |
| 磁盘 | ext4 + NVMe，使用率 98%，共享 I/O |
| OS | Linux amd64 |
| Go | go1.25.5 |
| SQLite | `modernc.org/sqlite`，WAL，`synchronous=NORMAL`，`MaxOpenConns(1)` |
| 文件持久化 | 每个证书版本 5 个文件，逐文件 `fsync`，另加 2 次目录 `fsync` |

该机器单次 `fsync` 实测约 **7.5 ms**，明显高于空闲 NVMe。持久化密集型基准
主要受此影响，绝对值会随磁盘/云盘 fsync 延迟大幅变化，但相对趋势可复用。

## 复现命令

```bash
export PATH=/home/appen/go1.25.5/go/bin:$PATH

go test ./internal/store    -run '^$' -bench . -benchtime=20x -count=1
go test ./internal/certrepo -run '^$' -bench . -benchtime=20x -count=1
go test ./internal/renewal  -run '^$' -bench 'BenchmarkConcurrentRenewal' -benchtime=60x -count=1
go test ./internal/renewal  -run '^$' -bench 'BenchmarkSchedulerTick'      -benchtime=10x -count=1
```

## Store 规模基准

`BenchmarkStoreListExpiring` 模拟续期扫描：一次取回窗口内全部活跃证书。

| 证书数 | 耗时 | 内存分配 | allocs/op |
|---:|---:|---:|---:|
| 1,000 | 4.82 ms | 1.19 MB | 44 k |
| 10,000 | 55.5 ms | 12.1 MB | 440 k |
| 50,000 | 263 ms | 61.0 MB | 2.2 M |

`BenchmarkStoreListDueRenewals` 取到期续期任务（`LIMIT 100`，走索引）：

| renewal 行数 | 耗时 |
|---:|---:|
| 1,000 | 0.30 ms |
| 10,000 | 0.73 ms |
| 50,000 | 0.44 ms |

其余点操作（50,000 证书库）：

| 操作 | 耗时 | allocs/op |
|---|---:|---:|
| `GetCertificate` | 16.8 µs | 70 |
| `SaveCertificateVersion`（仅 DB 事务，不含文件） | 0.28 ms | 209 |

结论：

- 扫描成本**线性**于窗口内证书数，约 5.3 µs/证书；到 50k 仍是亚秒级。
- 到期任务查询与表规模基本无关，瓶颈在索引与 `LIMIT`。
- 每次扫描会为全部命中证书分配内存（50k 约 61 MB），大库需关注 GC 峰值。

## 单次续期落盘基准

`BenchmarkSaveIssuedVersion` 走完整生产路径：证书/私钥校验、AES-256-GCM
私钥封装、5 个文件 `fsync`、2 次目录 `fsync`、版本与 current 指针事务。

| 场景 | 耗时 | 内存分配 |
|---|---:|---:|
| 2 个 SAN | 46–57 ms | 56 KB / 934 allocs |
| 1 个 SAN | 46 ms | 55 KB |
| 100 个 SAN | 46–57 ms | 188 KB / 2.5 k allocs |

结论：

- 时间由 **fsync 次数**主导，SAN 数量从 1 增到 100 对耗时没有显著影响。
- 在 fsync 7.5 ms 的磁盘上，约 8 次同步写解释了几乎全部耗时；CPU/加密不是瓶颈。
- 若更换为低延迟本地 SSD，该路径可降到数毫秒量级（需以目标环境实测为准）。

## 多证书并发续期

`BenchmarkConcurrentRenewal` 使用真实 SQLite + `certrepo` 布局，每轮执行：
`Schedule` → `Execute`（签发、加密、落盘、更新 renewal 行）。证书池 256，
并发数小于池大小，避免同一证书并发续期触发唯一索引。

| workers | 单次耗时 | 本地吞吐 |
|---:|---:|---:|
| 1 | 51.2 ms | 19.5 renewals/s |
| 4 | 26.8 ms | 37.3 renewals/s |
| 8 | 15.4 ms | 65.1 renewals/s |
| 16 | 9.63 ms | 103.9 renewals/s |

结论：

- 单 worker 与单次落盘基准一致（约 50 ms），说明调度与状态更新开销很小。
- 16 并发相对单并发约 **5.3×**，但远低于线性：SQLite 单写连接 + fsync 串行化。
- 本地控制面吞吐上限约 **100 renewals/s**；继续加 worker 收益递减，建议
  `ProcessDue` 并发不超过 8–16。

## 调度扫描

`BenchmarkSchedulerTick` 在稳态下（每证书已有 active renewal，`Schedule`
幂等返回）测量一次完整扫描：

| 证书数 | 每次 Tick | allocs/op |
|---:|---:|---:|
| 1,000 | 56.5 ms | 235 k |
| 5,000 | 280 ms | 1.17 M |

约 **56 µs/证书**。按默认 5 分钟扫描周期：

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
- 开发机共享且磁盘接近满载，fsync 延迟波动大；同一基准不同时间点的绝对值
  可能相差数倍（已观测到 50–440 ms/op）。
- 基准使用临时目录，未包含备份、压缩、异地复制等运维链路的开销。
