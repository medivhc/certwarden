# certwarden

**全网证书仓库与自动续期服务（Go 单二进制）。**

中央化 ACME 签发 + 分发：服务端跑在 VPS，各节点跑轻量 agent 自动拉取/续期证书。
解决"每个域名手动两跳续期、每台机器各自 certbot"的碎片化管理。

> **第一次使用？** 从 [`docs/QUICKSTART.md`](docs/QUICKSTART.md) 开始（5 分钟、无需 root）；常见问题见 [`docs/FAQ.md`](docs/FAQ.md)。
>
> **实现状态**：正式版 **`v1.0.0`**；`serve` 已提供 agent 注册/分发 API 与本地 admin Unix socket，配置 `acme.cas` 后会注册 ACME 账户并运行订单/续期 worker（真实 HTTP-01/DNS-01）；`warden-agent` 的 `enroll`/`run`/`once`/`sync`/`status`/`doctor` 已接通真实分发链路；`migrate`、`backup`、`restore`、`restore-drill`、`verify`、`doctor`、`check`、`drill`、`dashboard`、`alert-test`、`audit`、`version`、`help` 已实现。`warden-agent` 支持 Linux、Windows 原生服务与 Android/Termux（见 [`docs/PLATFORMS.md`](docs/PLATFORMS.md)）；`warden-server` 只交付 Linux。dashboard 静态页生成/发布与每周定时生命周期演练已接通；真实公网 ACME/DNS 请按 [`docs/REAL-ACME-SMOKE.md`](docs/REAL-ACME-SMOKE.md) 在 staging 验收，并以 release notes 为准。

## 设计目标

1. **服务端（warden-server）**：
   - ACME 客户端（Let's Encrypt ZeroSSL 等），DNS-01/HTTP-01 双挑战
   - 证书仓库：签发/存储/版本化，私钥永不出库
   - 分发 API：节点凭 token 拉取，支持按域名授权
2. **节点 agent（warden-agent）**：
   - 定时检查+热加载（nginx/caddy 重载钩子）
   - 30 天内到期的证书自动续
3. **安全**：agent 只有拉取权，私钥分权限；全链路 token 签名
4. **可观测**：到期看板（`dashboard` 静态页生成/周期发布已接通，支持 `dir` 与 `nexus-page-dir`；主动告警以 `/metrics` + Prometheus/Alertmanager 为准）

## 技术选型（W-01 复核）

- Go 1.26（`go.mod` 为 `go 1.26.0`，`toolchain go1.26.12`）；ACME 使用 lego v4
- 存储：SQLite + 文件系统；分发走 HTTPS + nexus 网络

## 构建与部署

```bash
make check          # gofmt + vet + go test
make lint           # staticcheck 静态分析（固定版本）
make security-scan  # gosec + govulncheck（固定版本）
make pre-release-check # 发布前自检：版本/CHANGELOG/资产/脚本/构建/测试
make release-preflight # 快速发布预检：元数据/验收索引/阈值演练/文档契约 + JSON/Markdown 报告
make rollback-drill    # 可运行升级/回滚演练：v1→v2 预备份→回滚→失败自动回滚→--to v2
make cli-ux-smoke   # CLI 帮助、错误提示、退出码、颜色与 JSON 输出
make build          # bin/warden-server、bin/warden-agent
make cross-check    # windows/amd64、android/arm64 构建/vet/测试编译
make docker         # 多角色容器镜像
make alert-scenarios      # alert-test 全部场景、并发风暴与不可达 webhook
make alert-selftest       # 三级告警矩阵、payload 与指标契约
make alert-threshold-drill # 到期/续期/服务阈值边界、规则推导与文档对账
make alert-escalation-drill # 告警升级 CLI 演练：ack/静默/转义 key resolve/护栏 + 报告
make dashboard-drill      # 看板发布 CLI 演练：状态/漂移/阈值/原子发布/护栏 + 报告
make audit-drill          # 审计归档/保留演练：过滤/边界/导出/干跑/清理/护栏 + 报告
make alert-lifecycle-e2e  # 告警 ack/静默/恢复/重复 + 真实 SQLite 与 HTTP webhook
make docs-consistency     # OpenAPI 与 CLI/发布清单/告警文档一致性
make p8-acceptance  # P8 验收：版本/演练/告警/发布包/staging 安装
make e2e-acceptance # P10 一键端到端：安装/签发/续期/备份/恢复/校验 + 报告
make prometheus-verify    # 指标/规则契约测试 + promtool 语法校验（有则执行）
make clean-install-smoke  # 发布包在 env -i 干净环境中的安装冒烟
make post-install-acceptance # 安装后验收：签发 -> 续期 -> 备份 -> 恢复 -> 校验 + 报告
make rotation-drill       # 并发证书轮换演练（workers x renewals）+ JSON/Markdown 报告
make ops-drill            # 告警链路 + 轮换风暴 + 基准 smoke 一键演练
scripts/ops-drill-walkthrough.sh # 可重复的 ops drill 桌面走查 + 执行记录
make monitoring-integration # Prometheus/Alertmanager 配置契约 + 真实告警投递
make verify-deployment    # 部署一键验证：安装 -> serve -> 指标 -> agent -> 告警
make ga-acceptance        # GA 门禁：lint + security + alert-lifecycle-e2e + docs + rotation + monitoring + deployment

# 基准（不进 CI；在空闲机器上比较中位数，参数见 docs/benchmarks.md）
make bench             # 控制面：Store 扫描/落盘/并发续期/调度 Tick
make bench-issue       # 100 并发签发 + 100 张批量续期
make bench-rotation    # 多 CA 轮换规模
make bench-multica     # 1/3/5/8 CA、250/1000/2000 张 + 100/500/1000 张并发轮换
make bench-storm       # 8–64 并发续期 + 500/1000 张风暴 + 3-CA 轮换

# 版本化发布包（版本取自仓库根目录 VERSION；linux/amd64 + linux/arm64 + SHA256SUMS）
make release
# 校验 dist/：SHA256SUMS、MANIFEST、包内容、二进制版本与敏感文件
make release-verify
# 追加 Windows/amd64 与 Android/arm64 的 agent 包（server 仍只交付 Linux）
make release-platforms
```

版本号唯一来源是 [`VERSION`](VERSION)，用户可见变更见 [`CHANGELOG.md`](CHANGELOG.md)；发布前
同步更新两者（`go test ./...` 会检查一致性）。`make pre-release-check` 可用
`PRE_RELEASE_FLAGS="--allow-dirty"` 在提交前预跑；`make release-preflight` 是更快的发布
预检，串联元数据、验收报告索引、阈值演练与文档契约并生成 JSON/Markdown 报告；
`make release-verify` 会校验 `dist/` 的
校验和、MANIFEST、包内容、二进制版本与敏感文件，发布到制品库或创建 tag 前先跑一遍。
一键验收的报告字段与通过标准见 [`docs/E2E-ACCEPTANCE.md`](docs/E2E-ACCEPTANCE.md)。

发布包解压后直接安装：

```bash
tar -xzf certwarden-v1.0.0-linux-amd64.tar.gz
cd certwarden-v1.0.0-linux-amd64
sudo deploy/install.sh install --domain warden.example.com --binary bin/warden-server
sudo deploy/install.sh doctor
sudo deploy/post-install-acceptance.sh --install-root / --expected-version v1.0.0
```

- 一键安装/升级/回滚/自检：

```bash
deploy/pre-release-check.sh   # 源码仓库：发布前自检（无 root、无公网 ACME）
sudo deploy/install.sh install --domain warden.example.com --binary bin/warden-server
sudo deploy/install.sh doctor
sudo deploy/install.sh upgrade --binary /tmp/warden-server   # 自动备份 + verify 门禁 + 失败回滚
sudo deploy/install.sh install --agent-binary bin/warden-agent  # server 稳定后分批升级 agent
sudo deploy/install.sh rollback
```

生产升级顺序是 **server → canary agent → 全量 agent**；`rollback` 只覆盖服务端，agent 回滚用旧
二进制重装。升级前检查、分批升级与回滚决策见 [`docs/RELEASE.md`](docs/RELEASE.md) §5/§6。

- 全链路与恢复演练（本地 CA，隔离目录）：

```bash
warden-server drill                    # 签发 -> 续期 -> 备份 -> 恢复 -> 校验
deploy/drill.sh --stage /tmp/cw-drill  # 一键部署 + 演练（无需 root）
deploy/recovery-drill.sh --json        # 一条命令重演恢复演练
```

- 版本化产物、升级顺序、agent 分批升级/回滚决策与发布检查清单见 [`docs/RELEASE.md`](docs/RELEASE.md)。
- 发布前逐项门禁、证据记录与签字表见 [`RELEASE-CHECKLIST.md`](RELEASE-CHECKLIST.md)。
- 一页式 on-call 速查见 [`docs/RUNBOOK.md`](docs/RUNBOOK.md)；告警处置与升级决策树见
  [`docs/runbook-alert-escalation.md`](docs/runbook-alert-escalation.md)。
- 裸机 systemd、Docker Compose、备份/演练脚本与示例配置见 [`deploy/README.md`](deploy/README.md)。
- 完整部署、备份、恢复演练、续期失败告警与故障排查见 [`docs/DEPLOY.md`](docs/DEPLOY.md)。
- CLI 完整命令、flag、退出码与 JSON 输出见 [`docs/CLI.md`](docs/CLI.md)。
- `/metrics` 抓取、Prometheus 告警规则与 Alertmanager 路由见 [`deploy/prometheus/README.md`](deploy/prometheus/README.md)。

## 运维

已实现的恢复与告警链路：

```bash
# 首次安装或升级后初始化/迁移数据库
warden-server migrate --data-dir /var/lib/certwarden

# 备份（master key 不包含在归档内，必须单独离线保存）
warden-server backup --data-dir /var/lib/certwarden \
  --out /var/backups/certwarden/certwarden.tar.gz

# 恢复到临时目录并验证证书可用，结束后自动清理
warden-server restore-drill --backup certwarden.tar.gz --master-key /etc/certwarden/master.key --json

# 真实恢复（默认恢复后自动验证）
warden-server restore --backup certwarden.tar.gz --data-dir /var/lib/certwarden --master-key /etc/certwarden/master.key

# 单独校验当前数据目录
warden-server verify --data-dir /var/lib/certwarden --master-key /etc/certwarden/master.key

# 安装后自检
warden-server doctor --data-dir /var/lib/certwarden --master-key /etc/certwarden/master.key

# 巡检健康报告（只读；数据库/到期/续期/agent/磁盘）
warden-server check --data-dir /var/lib/certwarden

# 管理审计归档导出与保留清理（先导出留存；prune 默认干跑，加 --apply 才删除）
warden-server audit export --out /var/backups/certwarden/audit.jsonl --json
warden-server audit prune --older-than 90d --json

# 隔离审计归档/保留演练（过滤、边界、原子导出、干跑/清理、护栏 + 报告）
make audit-drill

# 全链路演练（不碰生产数据）
warden-server drill

# 恢复演练脚本（种子 -> 备份 -> 恢复 -> 校验）
deploy/recovery-drill.sh --work-dir /var/tmp/cw-recovery --keep

# 告警自检
warden-server alert-test --dry-run
warden-server alert-test --url https://ntfy.example.com/certwarden --header 'Authorization: Bearer tk_...'
```

## 最小配置示例

服务端 `/etc/certwarden/server.yaml`（字段说明见 [`docs/DEPLOY.md`](docs/DEPLOY.md)，完整示例见
[`deploy/examples/server.yaml`](deploy/examples/server.yaml)）：

```yaml
listen: "127.0.0.1:8443"
public_url: "https://warden.example.com"
data_dir: "/var/lib/certwarden"
admin_socket: "/var/lib/certwarden/admin.sock"
distribution:
  token_ttl: "15m"
  refresh_ttl: "720h"
  encrypt_bundles: true
alerts:
  webhook_url: ""          # 留空禁用告警；生产建议配置
```

> 这是**纯分发模式**（不配置 `acme.cas`）。需要 `serve` 自动签发/续期时，追加
> [`启用真实 ACME 签发`](#启用真实-acme-签发) 中的 `acme` 段。

节点 `/etc/certwarden/agent.yaml`（完整示例见 [`deploy/examples/agent.yaml`](deploy/examples/agent.yaml)）：

```yaml
server_url: "https://warden.example.com:8443"
agent_name: "vps-sg-1"
state_dir: "/var/lib/certwarden-agent"
output_dir: "/etc/certwarden/certs"
check_interval: "6h"
jitter: "10m"
renew_before: "720h"
files:
  key_mode: "0600"
  cert_mode: "0644"
  owner: "root:root"
  keep_versions: 2
```

启动与首次同步：

```bash
sudo warden-server serve --config /etc/certwarden/server.yaml \
  --master-key /etc/certwarden/master.key

# 另一个终端：通过 admin socket 创建一次性 enroll token（见 QUICKSTART §5.3）
sudo warden-agent enroll --config /etc/certwarden/agent.yaml --token "$TOKEN"
sudo warden-agent once   --config /etc/certwarden/agent.yaml
sudo warden-agent status --config /etc/certwarden/agent.yaml
```

## 启用真实 ACME 签发

不配置 `acme.cas` 时，`serve` 只做注册/分发；追加下面的片段后，`serve` 会在启动时注册 ACME
账户，并运行订单 worker 与续期调度：

```yaml
acme:
  email: "ops@example.com"
  challenge: "http-01"            # dns-01 需要可自动写 TXT 的 provider
  key_type: "ecdsa-p256"
  accept_tos: true
  http01_interface: "0.0.0.0"     # CA 需能从 80 端口访问挑战路径
  http01_port: "80"
  cas:
    - name: "letsencrypt-staging" # 先 staging，验收后再换正式 CA
      directory_url: "https://acme-staging-v02.api.letsencrypt.org/directory"
```

- HTTP-01：放行/转发 80 端口；容器部署时 `http01_interface` 不能绑 loopback。
- DNS-01：把 `challenge` 改为 `dns-01`，并配置 `dns.default_provider` 与可无人值守写 TXT 的
  provider（cloudflare / rfc2136 / acmedns / exec）。`manual` 只能人工完成，不能自动续期。
- ACME 账户需要出站 HTTPS；配置文件只放路径，DNS/CA 凭据通过文件或 systemd credential 注入。

通过 admin socket 发起一次签发（异步返回 `order_id`）：

```bash
curl --unix-socket /run/certwarden/admin.sock -sS \
  -H 'Content-Type: application/json' \
  -d '{"names":["example.com","www.example.com"],"challenge":"http-01"}' \
  http://localhost/v1/admin/orders
```

无公网环境可用 `make pebble-integration` 在 Docker 中验证同一链路。真实 staging 冒烟步骤、
证据采集和失败排查表见 [`docs/REAL-ACME-SMOKE.md`](docs/REAL-ACME-SMOKE.md)；完整字段、DNS
provider 配置和上线验收见 [`docs/DEPLOY.md`](docs/DEPLOY.md) §2.4/§7 与
[`docs/CLI.md`](docs/CLI.md) §10。

## 排障

先确认版本、自检结果和本地状态；命令都会把可执行的下一步写在 `hint:` 行。

```bash
./bin/warden-server version
./bin/warden-server doctor --data-dir /var/lib/certwarden \
  --master-key /etc/certwarden/master.key \
  --config /etc/certwarden/server.yaml \
  --backup-dir /var/backups/certwarden
./bin/warden-agent status --config /etc/certwarden/agent.yaml
journalctl -u certwarden-server -n 100 --no-pager
```

| 现象 | 先查 | 处理 |
|---|---|---|
| `config: ... no such file or directory` | `--config` 路径、文件是否已创建 | 使用 [`deploy/examples/`](deploy/examples) 示例或按上文最小配置创建；`hint:` 会指向对应示例 |
| `config: parse ... field ... not found` | 报错行号与字段拼写 | 只使用文档支持的字段；字段表见 [`docs/CLI.md`](docs/CLI.md) |
| `serve: acme.email is required ...` / `acme.accept_tos must be true` | 配了 `acme.cas` 但账户信息不完整 | 按 [`deploy/examples/server.yaml`](deploy/examples/server.yaml) 补 `acme.email` 与 `accept_tos: true` |
| `serve: dns.default_provider is required for dns-01` | `challenge` 为 `dns-01` 但没有默认 provider | 配置 `dns.default_provider` 与对应 provider，或改用 `http-01` |
| admin API 返回 `ACME order worker is not configured` | `serve` 未配置 `acme.cas` | 纯分发模式无需该接口；要签发请按上文追加 `acme` 段并重启 |
| `acme: fetch directory ...` / `order ... failed` | 出站 443、CA 状态、TXT 传播或 DNS 凭据问题 | 先 `curl -I <directory_url>`；检查 provider 凭据与 TXT 记录；见 [`docs/RUNBOOK.md`](docs/RUNBOOK.md) §6.1 |
| HTTP-01 `connection refused/timeout` | 80 端口不可达或 `http01_interface` 绑错 | 放行/转发 80；容器内绑定 `0.0.0.0` 并映射端口 |
| `listen tcp ...: bind: address already in use` | `ss -ltnp \| grep 8443` | 停掉旧进程，或同时修改 `listen` 与 `public_url`/agent `server_url` |
| `agent: no active session; enroll first` | `warden-agent status --config ...`、`state_dir` | 用新的 `enroll_token` 重新 `enroll`，确认 agent 使用同一 `state_dir` |
| `agent: server 401 unauthenticated` | token 是否过期、`date -u` | 重新创建 agent 并 `enroll`；校正 NTP |
| `agent: server 403 domain_not_granted` | agent 的 `grants` 与证书 SAN | 通过 admin API 追加授权后重新 `once` |
| `doctor: one or more checks failed` | `[FAIL]` 行 | 按行修复；`[WARN]` 为建议项，可暂缓 |
| `no space left on device` | `df -h`、`du -sh /var/lib/certwarden` | 清理或扩容；演练见 [`docs/RUNBOOK.md`](docs/RUNBOOK.md) |
| `badNonce` / 证书 `not yet valid` | `date -u`、`timedatectl` | 恢复 NTP 后重试；演练见 [`docs/RUNBOOK.md`](docs/RUNBOOK.md) |

完整排障表、证据收集命令与危险操作边界见 [`docs/FAQ.md`](docs/FAQ.md)、
[`docs/CLI.md`](docs/CLI.md) §12 和 [`docs/RUNBOOK.md`](docs/RUNBOOK.md)。

## 文档

| 文档 | 内容 |
|---|---|
| [`docs/QUICKSTART.md`](docs/QUICKSTART.md) | **5 分钟上手：构建、drill、serve、agent 注册与证书分发（真实命令+输出）** |
| [`docs/REAL-ACME-SMOKE.md`](docs/REAL-ACME-SMOKE.md) | **真实 staging ACME 冒烟：配置、订单、证据、失败排查表** |
| [`docs/FAQ.md`](docs/FAQ.md) | 第一次使用常见问题与故障排查表 |
| [`docs/DEPLOY.md`](docs/DEPLOY.md) | 部署、systemd/Caddy、备份恢复、监控告警、升级回滚、P8 上线验收检查单 |
| [`docs/PLATFORMS.md`](docs/PLATFORMS.md) | Linux/Windows/Android（Termux）支持矩阵、服务安装、路径/权限差异、弱网退避 |
| [`docs/E2E-ACCEPTANCE.md`](docs/E2E-ACCEPTANCE.md) | P10 一键端到端验收、报告字段与通过标准 |
| [`docs/release-acceptance.md`](docs/release-acceptance.md) | w41 发布验收：产物校验、本地部署演练、监控/遥测冒烟结果与问题记录 |
| [`docs/drill.md`](docs/drill.md) | 证书生命周期与并行轮换演练、到期模拟、报告字段与排障 |
| [`docs/alerting.md`](docs/alerting.md) | 到期分级规则、webhook/SMTP、tracekit 事件与告警自检 |
| [`docs/alert-thresholds.md`](docs/alert-thresholds.md) | webhook / `check` / Prometheus / Alertmanager 阈值对账表与边界演练 |
| [`docs/TELEMETRY.md`](docs/TELEMETRY.md) | `/metrics` 指标清单：类型/标签/生产者/接线状态、生命周期投影、告警映射与基数评估 |
| [`docs/DASHBOARD.md`](docs/DASHBOARD.md) | 到期看板数据流、配置、status.json 字段、发布模式、与 `/metrics` 对账和排障 |
| [`docs/benchmarks.md`](docs/benchmarks.md) | 签发/续期/SQLite/落盘/并发/调度/agent 遥测基准、耗时与内存数据、容量建议与复现命令 |
| [`docs/RELEASE.md`](docs/RELEASE.md) | 版本化产物、校验、安装、升级顺序、agent 分批升级、回滚决策、发布清单 |
| [`docs/RELEASE-NOTES-GA.md`](docs/RELEASE-NOTES-GA.md) | GA 发布说明：亮点、升级/回滚、ack/silence/recovery 用法与已知限制 |
| [`RELEASE-CHECKLIST.md`](RELEASE-CHECKLIST.md) | 发布前逐项门禁、证据、安全/回滚准备与签字 |
| [`docs/RUNBOOK.md`](docs/RUNBOOK.md) | on-call 速查、巡检、容量与规模、故障处置、危险操作 |
| [`docs/runbook-alert-escalation.md`](docs/runbook-alert-escalation.md) | on-call 告警处置与升级决策树（ack/silence/recovery，可打印） |
| [`docs/CLI.md`](docs/CLI.md) | 命令、flag、退出码、JSON 输出、环境变量 |
| [`docs/openapi.yaml`](docs/openapi.yaml) | Agent/admin HTTP API 契约（OpenAPI 3.1），与路由表由测试强制同步 |
| [`deploy/README.md`](deploy/README.md) | 安装器、容器、systemd、备份/演练脚本 |
| [`CHANGELOG.md`](CHANGELOG.md) | 版本变更记录 |
| [`VERSION`](VERSION) | 唯一版本号来源 |

## 工作包

见 `docs/coordinator/00-overview.md` 与 issues。
