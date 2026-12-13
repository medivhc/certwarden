# GA 迭代工作包（p10-ga-iteration）

本文记录 v1.0.0 之后针对“完整产品”目标的自评结论和下一阶段工作包。它不是新的发布版本，
版本号仍以根目录 [`VERSION`](../VERSION) 为准。

## 1. 现状自评（v1.0.0）

已具备：

- 真实 agent 注册/分发链路、Ed25519 请求签名、refresh token 轮换与加密 bundle；
- 本地 CA 的签发、续期、备份、恢复、独立 `verify` 与一键 `drill`；
- `e2e-acceptance`、`post-install-acceptance`、`clean-install-smoke` 与发布包校验；
- 三级 Prometheus 告警规则、`alert-test` 场景矩阵与 webhook 投递自测。

仍缺少面向 GA 运维闭环的三块能力：

| 缺口 | 现状 | 风险 |
|---|---|---|
| 批量轮换演练 | `drill` 默认只续期一次，没有并发/多轮轮换的验收入口 | 无法证明续期风暴、批量轮换时的版本递增与密钥重加密 |
| 监控接入 | 规则和路由示例只在文档里，没有可直接启动的 Prometheus/Alertmanager/receiver 栈与投递契约 | 用户需要手工拼配置，路由写错只能在故障时发现 |
| 部署验证 | `e2e` 覆盖离线生命周期，安装后脚本覆盖签发/恢复，但没有一条命令验证“已安装的 serve + agent + 指标 + 告警” | 上线检查仍依赖 QUICKSTART 的手工步骤 |

## 2. 工作包范围

### 2.1 证书轮换演练

- `warden-server drill` 新增 `--renewals N`，每轮通过真实 renewal scheduler 强制续期一次，
  写入新的不可变版本并重新加密私钥。
- `deploy/rotation-drill.sh` / `make rotation-drill`：并行启动 N 个隔离 worker，每个 worker
  执行 `issue -> rotate x R`，断言版本递增、`renewals` 计数、加密私钥存在且无明文私钥。
- 产出 `rotation-report.json` / `rotation-report.md`，记录每个 worker 的域名、版本与失败原因。

```bash
make rotation-drill
deploy/rotation-drill.sh --workers 4 --renewals 3 --keep
```

### 2.2 监控告警接入

- `deploy/monitoring/prometheus.yml`：抓取 `/metrics`、加载告警规则、指向 Alertmanager。
- `deploy/monitoring/alertmanager.yml`：按 `tier=L1/L2/L3` 路由到 chat/on-call，并用 inhibit
  规则抑制低级重复告警。
- `deploy/monitoring/compose.yaml`：Prometheus + Alertmanager + blackbox exporter + 参考 receiver。
- `deploy/monitoring/receiver`：可独立运行的 webhook sink，同时接受 certwarden
  `certwarden.alert/v1` payload 和 Alertmanager webhook v4。
- `deploy/tests/monitoring-integration.sh` / `make monitoring-integration`：配置契约测试、
  三种严重度真实投递、Alertmanager v4 payload 校验，可选 `amtool`/`promtool`/compose 校验。

```bash
make monitoring-integration
docker compose -f deploy/monitoring/compose.yaml up -d --build
```

### 2.3 部署一键化验证

- `deploy/verify-deployment.sh` / `make verify-deployment`：在隔离 `CERTWARDEN_ROOT` 中完成
  build → install → doctor → 本地 CA 签发/轮换 → 启动 `serve` → `/healthz`、`/readyz`、
  `/metrics`、admin status → 创建并注册 agent → `once` 拉取 → 版本/权限断言 →
  告警投递 → 优雅停止。
- 产出 `deploy-report.json` / `deploy-report.md`，包含每一步耗时、端口、证书版本和证据文件。

```bash
make verify-deployment
deploy/verify-deployment.sh --renewals 3 --keep
```

## 3. 验收标准

`make ga-acceptance` 必须全绿，等价于依次执行：

1. `make lint`：staticcheck 零告警（固定版本，安装到 `bin/tools`）；
2. `make security-scan`：gosec 零告警（抑制项必须带规则 ID 与理由）+ govulncheck 零可达漏洞；
3. `make alert-lifecycle-e2e`：真实 SQLite + HTTP webhook 的基线链路与 4 个独立场景
   （ack+重启、silence+recovery、renewal recovery、跨档位静默关闭）；
4. `make docs-consistency`：OpenAPI 路由/响应契约与 CLI、发布清单、告警文档一致；
5. `make rotation-drill`：所有 worker `ok=true`，版本增量为 `renewals`，无明文私钥；
6. `make monitoring-integration`：配置契约、三种严重度投递、Alertmanager v4 payload 均通过；
7. `make verify-deployment`：安装、serve、指标、admin、agent、告警、优雅退出全部通过；
8. 完整门禁 `make check`、`make race`、`make e2e-acceptance`、`make post-install-acceptance` 不回归。

报告默认写入 `dist/rotation-<UTC>-<pid>/` 与 `dist/deploy-<UTC>/`，CI 会作为 artifact 上传；
GA 候选的告警生命周期与文档一致性复核记录见
[`acceptance/p33-ga-rc.md`](acceptance/p33-ga-rc.md)，post-GA 加固与最终 GA polish 回归见
[`acceptance/p36-post-ga-hardening.md`](acceptance/p36-post-ga-hardening.md) 和
[`acceptance/p37-ga-polish.md`](acceptance/p37-ga-polish.md)，告警场景矩阵与 on-call 决策树见
[`acceptance/p38-ga-ops-e2e.md`](acceptance/p38-ga-ops-e2e.md)。

## 4. 不在本工作包内

- 真实公网 ACME + DNS-01 的 staging 验收（仍需真实域名/凭据；步骤见
  [`REAL-ACME-SMOKE.md`](REAL-ACME-SMOKE.md)）；
- dashboard 发布接线（`serve` 的 ACME 订单/续期 worker 已在后续迭代接线）；
- systemd 服务的真实启停（验证脚本使用 `--no-start` + 前台进程）；
- 生产 Alertmanager 的高可用、静默策略和通知模板定制。
