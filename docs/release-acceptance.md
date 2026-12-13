# certwarden w41 发布验收报告

- **分支**：`w41-release-acceptance`
- **验收基线**：`origin/main` @ `ce53917`（w40-cross 合入后）
- **版本**：`v1.0.0`
- **验收日期**：2026-12-13
- **环境**：Linux amd64，Go `1.26.12`，`CGO_ENABLED=0`，无 root、无公网 ACME/DNS
- **结论**：**PASS**。构建产物、本地部署演练、监控/遥测冒烟与 Go 门禁全部通过；
  无阻塞问题，非阻塞限制见第 5 节。

## 1. 验收范围

| 阶段 | 内容 | 入口 |
|---|---|---|
| 构建产物 | host 二进制、Linux amd64/arm64 发布包、源码包、校验和与 manifest | `make build`、`make release`、`make release-verify` |
| 本地部署演练 | 安装、doctor、本地 CA 签发/轮换、serve、健康/指标/admin、agent 注册同步、告警投递、优雅退出 | `make verify-deployment` |
| 监控冒烟 | Prometheus/Alertmanager 配置契约、receiver、三级真实投递、webhook v4 | `make monitoring-integration` |
| 遥测冒烟 | `/metrics` 契约、调度指标、tracekit 到期/续期事件落盘 | `make prometheus-verify`、`go test ./internal/telemetry ./internal/tracing ./internal/alerts -run 'TestMetrics\|TestSchedulerTick\|TestTrace'` |

发布验收只覆盖仓库内可重复执行的本地链路；真实公网 ACME/DNS staging 仍需按
[`REAL-ACME-SMOKE.md`](REAL-ACME-SMOKE.md) 使用真实域名与凭据单独执行。

## 2. 构建产物

### 2.1 Host 二进制

```text
$ make build
warden-server v1.0.0
warden-agent  v1.0.0
```

### 2.2 发布包

```text
$ make release RELEASE_TARGETS="linux/amd64 linux/arm64"
release: building certwarden-v1.0.0-linux-amd64
release: building certwarden-v1.0.0-linux-arm64
release: creating certwarden-v1.0.0-source.tar.gz
release: version v1.0.0 (commit ce53917e5cff, dirty=false)

  52172a77bdcb011ae08f01ea38bdf7deb62dbaddc9c6435d631396b2654f4d90  certwarden-v1.0.0-linux-amd64.tar.gz (11659003 bytes)
  ce846b85a500d9de2b102236faaca762ef5ab9b4acca2dca944618472f5563eb  certwarden-v1.0.0-linux-arm64.tar.gz (10562622 bytes)
  ba31a77e43167ee3b7496bdc356796116f9a7fc6e28223ced697f61301b384ef  certwarden-v1.0.0-source.tar.gz (683623 bytes)
```

`make release` 在打包前执行 `go test ./...` 并通过；产物写入 `dist/`（git-ignored，不进入仓库）。

### 2.3 产物校验

```text
$ make release-verify
[PASS] dist: /tmp/cw-w41/dist
[PASS] checksums: ok
[PASS] commit: HEAD ce53917e5cff
[PASS] manifest: ok
[PASS] targets: ok
[PASS] bundle-linux-amd64: ok
[PASS] bundle-linux-arm64: ok
[PASS] source: ok
verify-release: result: PASS  (8 checks, 0 failed, 0 warned)

$ (cd dist && sha256sum -c SHA256SUMS)
certwarden-v1.0.0-linux-amd64.tar.gz: 成功
certwarden-v1.0.0-linux-arm64.tar.gz: 成功
certwarden-v1.0.0-source.tar.gz: 成功
```

## 3. 本地部署演练

命令：

```bash
make verify-deployment VERIFY_DEPLOYMENT_FLAGS="--report-dir /tmp/w41-acceptance/deploy"
```

结果：**PASS**，版本 `v1.0.0`，2 轮强制轮换，隔离 `CERTWARDEN_ROOT`，无 root/systemd/公网依赖。

| 步骤 | 状态 | 耗时 | 证据 |
|---|---|---|---|
| build | ok | 574ms | `v1.0.0` server + agent |
| install | ok | 457ms | 分阶段安装 + doctor + 已安装二进制校验 |
| issue-rotate | ok | 432ms | v1 → v3（2 轮） |
| serve | ok | 442ms | `127.0.0.1:35047`；admin socket ready |
| health-metrics | ok | 60ms | `/healthz`、`/readyz`、`/metrics`、admin status |
| agent | ok | 254ms | `agt_cd7617b704105b83f3ce5a43` enrolled；v3 installed；私钥 `0600` |
| alerts | ok | 39ms | critical 告警投递到本地 receiver |
| shutdown | ok | 26ms | SIGTERM 优雅退出；socket 已删除 |

报告摘要：

- `ok: true`，`renewed_version: 3`，`server_port: 35047`；
- 报告 JSON/Markdown 写入 `/tmp/w41-acceptance/deploy/`，工作目录在成功后自动清理；
- 未使用 `--skip-agent` 或 `--skip-alerts`，agent 与告警链路均为真实路径。

## 4. 监控与遥测冒烟

### 4.1 监控集成

```text
$ make monitoring-integration
step 1/5: configuration contract            ok
step 2/5: receiver healthy                  ok
step 3/5: info/warning/critical delivered   ok (3/3)
step 4/5: Alertmanager webhook-v4 payload   ok
step 5/5: optional tooling                  amtool/promtool missing; docker compose config passed
monitoring-integration: OK
```

### 4.2 Prometheus 规则与指标契约

```text
$ make prometheus-verify
prometheus-verify: running metric/rule contract tests
ok  github.com/medivhc/certwarden/deploy/prometheus
ok  github.com/medivhc/certwarden/internal/telemetry
ok  github.com/medivhc/certwarden/internal/alerts
prometheus-verify: rule file contains 23 alert rules
prometheus-verify: promtool not found; deterministic Go contract tests are the required gate
prometheus-verify: OK
```

### 4.3 tracekit 遥测

```text
$ go test -count=1 -v ./internal/telemetry ./internal/tracing ./internal/alerts \
    -run 'TestMetrics|TestSchedulerTick|TestTrace'
--- PASS: TestMetricsRenderIsDeterministic
--- PASS: TestSchedulerTickMetric
--- PASS: TestMetricsHandlerAndMiddleware
--- PASS: TestMetricsLabelEscaping
--- PASS: TestTraceRecordsExpiryAndRenewalEvents
--- PASS: TestTraceEventNameCoversKnownAndCustomTypes
PASS
```

`TestTraceRecordsExpiryAndRenewalEvents` 使用真实 tracekit NDJSON 落盘，验证
`alert.certificate.expiring`（warn）与 `alert.renewal.failed`（error）的档位、`rule`、
`days_left`、`not_after`、`renewal_id` 等字段；部署演练同时抓取了
`certwarden_http_requests_total` 等 `/metrics` 序列。

## 5. 问题与限制

### 5.1 非阻塞问题

| 问题 | 影响 | 处理 |
|---|---|---|
| `promtool` 未安装 | 无法做 Prometheus 规则文件解析级校验 | 确定性 Go 契约测试已覆盖 23 条规则；发布机可安装 promtool 后执行 `promtool check rules deploy/prometheus/certwarden.rules.yaml` |
| `amtool` 未安装 | 无法做 Alertmanager 配置解析级校验 | Go 路由契约测试与 `docker compose config` 已通过；发布机可安装 amtool 后补跑 |
| 部署演练工作目录自动清理 | 事后无法直接查看 `serve.log`/`install.log` | 报告 JSON 已记录步骤与端口；需要现场时使用 `--keep` 重跑 |

以上均为验收环境可选工具缺失，不构成发布阻塞；脚本已明确将缺失项标记为可选步骤。

### 5.2 范围外限制

- 未执行真实公网 ACME + DNS-01 staging；需真实域名、DNS 凭据和出站网络，按
  [`REAL-ACME-SMOKE.md`](REAL-ACME-SMOKE.md) 单独验收。
- dashboard 发布已接通；真实公网 ACME/DNS 仍按 GA 已知限制在 staging 单独验收。
- 本次未启动 `docker compose` 整套监控栈，只校验 compose 配置并启动参考 receiver；
  需要真实 Prometheus/Alertmanager 进程时按 [`MONITORING.md` §5](MONITORING.md#5-可启动的监控栈与接入验证) 执行。
- 未创建或移动任何 tag；`v1.0.0` 已有 tag 保持不变。

## 6. Go 门禁

| 门禁 | 命令 | 结果 |
|---|---|---|
| 格式 | `gofmt -l .` | 通过（无输出） |
| 构建 | `go build ./...` | 通过 |
| 静态检查 | `go vet ./...` | 通过 |
| 单元/集成测试 | `go test ./... -count=1` | 通过 |
| 发布包自测 | `make release`（内部 `go test ./...`） | 通过 |
| 产物校验 | `make release-verify` | 通过（8/8） |
| 部署演练 | `make verify-deployment` | 通过（8/8 步骤） |
| 监控集成 | `make monitoring-integration` | 通过（5/5 步骤） |
| Prometheus 契约 | `make prometheus-verify` | 通过（23 条规则） |

## 7. 复现命令

```bash
export PATH=/usr/local/go/bin:$PATH GOTOOLCHAIN=go1.26.12

make build
make release RELEASE_TARGETS="linux/amd64 linux/arm64"
make release-verify
(cd dist && sha256sum -c SHA256SUMS)

make verify-deployment VERIFY_DEPLOYMENT_FLAGS="--report-dir /tmp/w41-acceptance/deploy"
make monitoring-integration
make prometheus-verify
go test -count=1 -v ./internal/telemetry ./internal/tracing ./internal/alerts \
  -run 'TestMetrics|TestSchedulerTick|TestTrace'

gofmt -l .
go build ./...
go vet ./...
go test ./... -count=1
```

## 8. 结论

w41 发布验收通过：版本化产物可构建、可校验，可在隔离环境完成安装→签发/轮换→serve→
健康/指标/admin→agent→告警→优雅退出的完整部署演练，监控三级投递与 tracekit 遥测事件
均可复现。剩余事项均为已记录的可选工具或范围外 staging 验收，不阻塞 `v1.0.0` 发布。
