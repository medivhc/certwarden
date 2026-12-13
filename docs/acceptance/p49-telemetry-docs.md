# P49 验收：telemetry 指标清单、看板文档与 agent 生命周期基准

- **验收对象**：`/metrics` 指标 catalog、运维指标清单、到期看板文档，以及 agent 生命周期
  遥测基准与 Makefile 入口。
- **分支**：`p49-telemetry-docs`。
- **基线**：`origin/main` @ `5095c61`（已合并 `p48-next` 的 agent 生命周期遥测接线）。
- **验收日期**：2026-12-14。
- **结论**：**通过**。文档与代码 catalog 由测试锁定，基准可复现；本项不改变生产行为，
  未发现阻塞问题。

## 1. 范围

本次覆盖：

- 把 `/metrics` 的 family 元数据集中到 `internal/telemetry/catalog.go`，作为类型、HELP、
  标签、生产者、更新时机与接线状态的唯一事实来源。
- 新增 [`docs/TELEMETRY.md`](../TELEMETRY.md)：完整指标清单、标签取值、证书与 agent
  生命周期投影、告警规则映射、常用查询、基数与性能、预留指标接线检查单。
- 新增 [`docs/DASHBOARD.md`](../DASHBOARD.md)：看板数据流、配置约束、CLI/serve/admin
  publish 用法、`status.json` 字段、发布模式、与 `/metrics` 对账和排障。
- 新增 agent 生命周期基准：
  `BenchmarkAgentLifecycleProjection`（inventory 刷新）与
  `BenchmarkAgentLifecycleExposition`（scrape 渲染），以及
  `make bench-agent-lifecycle`。
- 在 `README.md`、`docs/MONITORING.md`、`docs/benchmarks.md`、`CHANGELOG.md` 与
  `RELEASE-CHECKLIST.md` 中接入新文档与基准。

不覆盖：新增生产指标、改变告警阈值、真实 Prometheus/Grafana 部署、真实公网 ACME。

## 2. 交付物

| 文件 | 作用 |
| --- | --- |
| `internal/telemetry/catalog.go` | `MetricDoc` / `Catalog()`：family 的类型、HELP、标签、生产者、更新时机、接线状态 |
| `deploy/prometheus/rules_contract_test.go` | schema 由 catalog 派生；校验实际 `/metrics` 的 HELP/TYPE/标签 |
| `docs/TELEMETRY.md` | 运维指标清单与生命周期投影、告警映射、基数/性能、接线检查单 |
| `docs/DASHBOARD.md` | 看板数据流、配置、`status.json`、发布模式、指标对账、排障 |
| `internal/inventory/benchmark_test.go` | `BenchmarkAgentLifecycleProjection`（100/1k/10k agents） |
| `internal/telemetry/benchmark_test.go` | `BenchmarkAgentLifecycleExposition`（100/1k/10k agents） |
| `Makefile` | `bench-agent-lifecycle` 目标与 `BENCH_AGENT_*` 参数 |
| `deploy/tests/p49_telemetry_docs_contract_test.go` | 文档覆盖全部 catalog family、接线状态、链接、基准入口与 CHANGELOG |

## 3. 契约检查

- **catalog ↔ exposition**：`go test ./deploy/prometheus` 逐个 family 校验
  `# HELP`、`# TYPE` 与标签集合；新增指标若未登记 catalog，`len` 检查会失败。
- **catalog ↔ 文档**：`deploy/tests` 遍历 `telemetry.Catalog()`，要求
  `docs/TELEMETRY.md` 存在对应表格行，且类型与“✅ 生产 / ⏳ 预留”标记一致。
- **链接与基准**：测试同时检查 `README.md`、`docs/TELEMETRY.md`、`docs/DASHBOARD.md`、
  `docs/benchmarks.md`、`Makefile`、两个 benchmark 文件与 `CHANGELOG.md` 的关键字符串。
- **接线状态**：`certwarden_distribution_requests_total`、`certwarden_dns_present_*`、
  `certwarden_health_checks_total` 仍标为“⏳ 预留”；agent 与证书生命周期指标标为
  “✅ 生产”，与 p48 的实际接线一致。

## 4. 基准结果

环境：12th Gen Intel Core i7-12700（20 逻辑线程）、Linux、Go 1.26.12、共享主机，
磁盘使用率约 98%。基准为纯内存 CPU 工作，`-benchtime=50x -count=3 -benchmem`，取中位数：

| agent 数 | `Refresh` | 分配 | 一次 scrape | 分配 |
| ---: | ---: | ---: | ---: | ---: |
| 100 | 35.9 µs | 25.9 KB / 344 allocs | 82.8 µs | 50.4 KB / 729 allocs |
| 1,000 | 324.5 µs | 401 KB / 3,060 allocs | 542 µs | 476 KB / 7,038 allocs |
| 10,000 | 3.76 ms | 3.35 MB / 30.2k allocs | 7.03 ms | 5.93 MB / 70.1k allocs |

判读：投影约 0.38 µs/agent，10k agent 每 60s 刷新的 CPU 占用远低于 0.01%；scrape 约
0.70 µs/序列，10k agent 约 7 ms，远低于默认 10s scrape timeout。增长到数十万序列前应
优先降低基数或延长刷新周期。完整数据与容量建议见 [`docs/benchmarks.md`](../benchmarks.md)。

复现：

```bash
make bench-agent-lifecycle
```

## 5. 门禁证据

```text
gofmt -l .                无输出
go build ./...            PASS
go vet ./...              PASS
go test ./... -count=1    PASS
make docs-consistency     PASS
```

## 6. 残留风险

- 文档表格的接线状态目前靠人工维护，测试只能校验它与 catalog 一致；若某指标在 catalog
  标为已接线但生产路径实际未调用，仍需代码审查发现。`/metrics` 契约测试覆盖“已渲染
  family”的 HELP/TYPE/标签，不覆盖调用频率。
- 基准在共享、磁盘接近满载的主机上采集；绝对值有波动，趋势与 allocs/op 更可靠。生产
  规模变化后应复跑并把中位数记入 `docs/benchmarks.md`。
- 基准只覆盖 agent 生命周期；证书到期序列随证书数增长，容量判断仍以
  `docs/benchmarks.md` 的 store/续期数据为准。
