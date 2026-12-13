# P53 验收：签发/续期基准复跑与 p52 契约回归

- **验收对象**：`BenchmarkConcurrentIssuance100` 与 `BenchmarkBatchRenewal100` 的同口径
  复跑，以及 p52 合入的 OpenAPI 契约/响应枚举测试在最新 `main` 上的回归。
- **分支**：`p53-bench-iter`，基于 `origin/main` @ `13b7a4f`。
- **验收日期**：2026-12-13（UTC 23:21 起）。
- **结论**：**通过**。签发与批量续期相对 P25 同口径在 ±0.4% 内，相对 P26 的 7 轮基线
  也没有回归；p52 契约快照、响应枚举覆盖和 D1–D9 审计测试全部通过。本项不改生产
  代码。

## 1. 基准

命令与 P25 相同：

```bash
make bench-issue BENCH_ISSUE_COUNT=5
# 等价
go test ./internal/certrepo -run '^$' -bench 'BenchmarkConcurrentIssuance100' \
  -benchtime=1x -count=5
go test ./internal/renewal  -run '^$' -bench 'BenchmarkBatchRenewal100' \
  -benchtime=1x -count=5
```

环境：i7-12700 / 20 线程、31 GiB、ext4 + NVMe 共享盘；根分区使用率 99%、可用约
3.2 GiB；run 期间 load average 1.6–2.7；`TMPDIR`/`GOTMPDIR` 指向 `/tmp`。100 次
4 KiB `fsync` 实测中位 **7.10 ms**、P95 **7.70 ms**，与 P25 的低延迟窗口
（7.47/7.70 ms）相当。

| 场景 | 中位批次耗时 | 单证书 | 吞吐中位 | 采样区间（不含离群） | 分配/批 |
|---|---:|---:|---:|---:|---:|
| 100 并发签发 | 164.0 ms | 1.64 ms | 609.8 certs/s | 144.4–249.6 ms（400.6–692.4/s） | 6.0–6.2 MB / 93.1–94.2 k allocs |
| 100 张批量续期 | 0.773 s | 7.73 ms | 129.3 renewals/s | 730.3–775.1 ms（129.0–136.9/s） | 7.8 MB / 141.3–141.7 k allocs |

5 轮中各有一次共享盘停顿：签发 1.442 s、续期 5.951 s；中位数已排除其影响。

### 与上轮对比

| 场景 | P25（`-count=5`） | P26（`-count=7`） | P53（`-count=5`） | Δ vs P25 |
|---|---:|---:|---:|---:|
| 100 并发签发 | 163.9 ms / 610 certs/s | 158 ms / ~633 certs/s | 164.0 ms / 609.8 certs/s | +0.1% / -0.0% |
| 100 张批量续期 | 0.776 s / 129 renewals/s | 934 ms / ~107 renewals/s | 0.773 s / 129.3 renewals/s | -0.4% / +0.2% |

判读：

- 与同口径 P25 基本重合；P26 的续期差异来自更差的磁盘窗口，本轮反而更好。
- 相对 P22 串行基线（279.9 ms / 357 certs/s、5.51 s / 18.2 renewals/s），p23 的落盘
  调优仍保持约 **1.7×** / **7.1×** 的收益。
- 被测的两个基准函数未修改；P51 安全加固与 p52 合并只影响校验/文档路径，未改变
  本地控制面吞吐量级。

## 2. p52 契约回归

p52-contract 已通过 `60c62c6` 合入 `main`。在 `13b7a4f` 上复核：

| 命令 | 结果 |
| --- | --- |
| `go test ./internal/api -run 'TestOpenAPI(ResponseEnumCoverage\|ContractSnapshot)$' -count=1` | PASS |
| `go test ./deploy/tests -run '^TestContractAuditCoversEveryOpenAPIOperation$' -count=1` | PASS |
| `go test ./internal/api -run 'TestOpenAPI' -count=1` | PASS（含 route/response/parameter/spot-check 断言） |
| `go test ./deploy/tests -run 'Contract' -count=1` | PASS |

快照指纹保持 p52 更新后的 `sha256:ba41065c0823401b4ae6f30d014be9b2bfb4f02f1c446134218b67e7d473f911`，
无需重新生成；`AgentCertStatus.reload_status` 的枚举与 `AgentRow.last_reload_status`
的空值豁免均仍由 `TestOpenAPIResponseEnumCoverage` 锁定。

## 3. 门禁

- `gofmt -l .`：无输出。
- `go build ./...`、`go vet ./...`：通过。
- `go test ./... -count=1`：通过。
- `make docs-consistency`：通过。
- `deploy/pre-release-check.sh --allow-dirty`：通过。

## 4. 残留风险

- 共享盘仍会产生秒级停顿；本轮 5 次采样各出现一次 1.4 s / 6.0 s 离群，容量评估应
  使用中位数与区间。
- 基准只覆盖本地控制面；真实签发/续期上限仍由 ACME/CA 限流、DNS 传播和网络重试
  决定。
- p52 契约测试的枚举派生依赖 `model`/`protocol`/`dashboard`/`health` 的导出常量表；
  后续新增状态时需同步加入对应切片，否则文档不会自动更新。
