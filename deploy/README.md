# certwarden 部署工件

本目录提供一键安装器、systemd、容器、备份/演练脚本和示例配置。完整部署步骤与故障排查见 [`../docs/DEPLOY.md`](../docs/DEPLOY.md)；Windows 服务与 Android/Termux 见 [`../docs/PLATFORMS.md`](../docs/PLATFORMS.md)。

> **实现状态**：`serve` 已实现 agent 注册/分发 API 与本地 admin socket；配置 `acme.cas` 后同时注册 ACME 账户并运行订单 worker 与续期调度（真实 HTTP-01/DNS-01）。`warden-agent` 的 `run/once/enroll/doctor/status/sync` 已接通分发链路。`migrate`、`backup`、`restore`、`restore-drill`、`verify`、`doctor`、`drill`、`alert-test` 以及两个二进制的 `version`/`help` 已实现。`make pebble-integration` 可用本地 Pebble 验证真实 ACME 链路；请以 release notes 为准，先在 staging 跑通。

```text
deploy/
├── install.sh                # 安装/升级/回滚/doctor
├── drill.sh                  # 一键部署 + 签发/续期/恢复全链路演练
├── ops-drill.sh              # 告警链路 + 轮换风暴 + 基准 smoke 一键演练
├── recovery-drill.sh         # 一条命令重演备份 -> 恢复 -> 校验
├── release.sh                # 版本化发布包 + SHA256SUMS + MANIFEST
├── verify-release.sh         # 发布目录校验：校验和/MANIFEST/包内容/二进制版本
├── caddy/
│   └── certwarden.caddy      # 反代片段模板
├── docker/
│   ├── compose.yaml          # 服务端 + 可选 agent profile
│   └── entrypoint.sh         # 按 CERTWARDEN_ROLE 选择二进制
├── examples/
│   ├── server.yaml           # 服务端目标配置（含 alerts）
│   ├── agent.yaml            # agent 目标配置（Linux）
│   ├── backup.env.example
│   └── restore-drill.env.example
├── windows/
│   ├── install-agent.ps1     # 原生 Windows 服务安装（管理员）
│   ├── uninstall-agent.ps1
│   └── agent.example.yaml
├── termux/
│   ├── install-agent.sh      # Android/Termux 安装（arm64）
│   └── agent.example.yaml
├── prometheus/
│   ├── certwarden.rules.yaml # Prometheus 告警规则
│   └── README.md             # 抓取示例、指标清单、Alertmanager 路由
├── scripts/
│   ├── certwarden-backup.sh
│   └── certwarden-restore-drill.sh
├── secrets/                  # 本地密钥，git 忽略
├── tests/
│   └── install-smoke.sh      # 无 root 的安装器端到端测试
└── systemd/
    ├── certwarden-server.service
    ├── certwarden-agent.service
    ├── certwarden-backup.{service,timer}
    └── certwarden-restore-drill.{service,timer}
```

## 0. 一键安装（推荐）

```bash
make check build
sudo deploy/install.sh install --domain warden.example.com --binary bin/warden-server
sudo deploy/install.sh doctor
```

安装器会创建服务账户与目录、生成/保留 master key、渲染 `server.yaml`、把二进制放进 `/usr/local/lib/certwarden/versions/` 并链接到 `/usr/local/bin`、安装 systemd unit 与 timer、安装备份/演练脚本、写入 Caddy 片段并执行 `migrate`。

```bash
# 只落盘不启动；或预演
sudo deploy/install.sh install --domain warden.example.com --no-start
sudo deploy/install.sh install --domain warden.example.com --dry-run

# 同时装 agent
sudo deploy/install.sh install --domain warden.example.com --agent-binary bin/warden-agent

# 升级 / 回滚
sudo deploy/install.sh upgrade --binary /tmp/warden-server
sudo deploy/install.sh rollback
```

`CERTWARDEN_ROOT=/tmp/stage` 可把文件布局落到临时根目录（跳过 systemd/Caddy 动作），用于测试与打包。

## 1. 裸机 systemd

> 已用 `install.sh install` 时无需重复本节；以下用于手工部署或审阅安装器行为。

```bash
# 二进制
make build
sudo install -m 0755 bin/warden-server /usr/local/bin/
sudo install -m 0755 bin/warden-agent  /usr/local/bin/

# 服务账户（服务端 systemd 单元以 certwarden 运行）
sudo groupadd --system certwarden 2>/dev/null || true
sudo useradd --system --gid certwarden --home-dir /var/lib/certwarden \
  --shell /usr/sbin/nologin certwarden 2>/dev/null || true

# 配置与密钥目录
sudo install -d -m 0750 -o root -g certwarden /etc/certwarden
sudo install -d -m 0700 -o root -g root       /etc/certwarden/secrets
sudo install -m 0640 -o root -g certwarden deploy/examples/server.yaml /etc/certwarden/server.yaml
# 仅全新安装：从离线保管介质恢复已有 master key；已有加密数据时不要重新生成，
# 否则旧私钥无法解密。
sudo sh -c 'head -c 32 /dev/urandom | base64 > /etc/certwarden/master.key'
sudo chown root:root /etc/certwarden/master.key
sudo chmod 0600 /etc/certwarden/master.key

# 运维脚本
sudo install -m 0750 -o root -g root deploy/scripts/certwarden-backup.sh /usr/local/sbin/
sudo install -m 0750 -o root -g root deploy/scripts/certwarden-restore-drill.sh /usr/local/sbin/

# 文档
sudo install -D -m 0644 docs/DEPLOY.md /usr/share/doc/certwarden/DEPLOY.md

# systemd
sudo install -m 0644 deploy/systemd/certwarden-server.service /etc/systemd/system/
sudo install -m 0644 deploy/examples/agent.yaml /etc/certwarden/agent.yaml
sudo install -m 0644 deploy/systemd/certwarden-agent.service /etc/systemd/system/
sudo install -m 0644 deploy/systemd/certwarden-backup.service /etc/systemd/system/
sudo install -m 0644 deploy/systemd/certwarden-backup.timer /etc/systemd/system/
sudo install -m 0644 deploy/systemd/certwarden-restore-drill.service /etc/systemd/system/
sudo install -m 0644 deploy/systemd/certwarden-restore-drill.timer /etc/systemd/system/
sudo systemctl daemon-reload
```

备份/演练环境文件：

```bash
sudo install -m 0600 deploy/examples/backup.env.example /etc/certwarden/backup.env
sudo install -m 0600 deploy/examples/restore-drill.env.example /etc/certwarden/restore-drill.env
sudo editor /etc/certwarden/backup.env /etc/certwarden/restore-drill.env
```

启用：

```bash
sudo systemctl enable --now certwarden-server.service
# 节点上：
# sudo systemctl enable --now certwarden-agent.service
sudo systemctl enable --now certwarden-backup.timer
sudo systemctl enable --now certwarden-restore-drill.timer
systemctl list-timers 'certwarden-*'
```

备份脚本默认要求 age 加密；没有 `AGE_RECIPIENT_FILE` 时会拒绝写入。演练脚本会解压最新备份、用 master key 验证证书可用性，并把 JSON 报告写到 `REPORT_DIR`；失败时退出非零。

## 2. 容器（Docker Compose）

构建镜像：

```bash
make docker
# 或
docker build --build-arg VERSION=dev -t certwarden:dev .
```

准备配置和密钥：

```bash
install -d -m 0700 deploy/secrets
head -c 32 /dev/urandom | base64 > deploy/secrets/master.key
chmod 0600 deploy/secrets/master.key
cp deploy/examples/server.yaml deploy/server.yaml
$EDITOR deploy/server.yaml
```

启动：

```bash
cd deploy/docker
docker compose up -d --build server
docker compose logs -f server
```

说明：

- 容器内监听 `0.0.0.0:8443`，compose 只发布 `127.0.0.1:8443`；由宿主机 Caddy/nginx 终止公网 TLS。
- 数据目录使用命名卷 `certwarden-data`；备份目录使用 `certwarden-backups`。
- master key 通过 compose secret 挂载到 `/run/secrets/master_key`，并由 `CERTWARDEN_MASTER_KEY_FILE` 指向。
- 容器以 UID/GID `10001` 运行，`read_only`、`cap_drop: ALL`、`no-new-privileges` 默认开启。
- 可选 agent profile 仅用于测试或无宿主机 reload hook 的场景：
  `docker compose --profile agent up -d`。

容器内执行运维命令：

```bash
cd deploy/docker
docker compose exec server warden-server version
docker compose exec server warden-server verify --data-dir /var/lib/certwarden --master-key /run/secrets/master_key
docker compose exec server warden-server restore-drill \
  --backup /var/backups/certwarden/xxx.tar.gz \
  --master-key /run/secrets/master_key --json
```

## 3. 安装后自检

```bash
sudo deploy/install.sh doctor     # 目录/unit/脚本/Caddy/磁盘 + 数据层
sudo warden-server doctor \
  --data-dir /var/lib/certwarden \
  --master-key /etc/certwarden/master.key \
  --config /etc/certwarden/server.yaml \
  --backup-dir /var/backups/certwarden
```

两者都以非零退出码表示失败，可直接接入 CI/发布门禁。`CERTWARDEN_ROOT` 模式下跳过 systemd 检查。

## 3.1 全链路演练

```bash
# 隔离目录：签发 -> 续期 -> 备份 -> 恢复 -> 校验
warden-server drill --work-dir /var/tmp/cw-drill --keep

# 一键部署 + 演练（无需 root）
deploy/drill.sh --stage /var/tmp/cw-drill --json
```

drill 使用本地临时 CA，验证真实的 `certrepo`、`renewal`、`backup`、`recovery` 路径；不访问公网 ACME。完整说明见 `docs/DEPLOY.md` §6.6 与 [`docs/drill.md`](../docs/drill.md)。

三个演练脚本都可重复执行：`deploy/drill.sh`、`rotation-drill.sh`、`recovery-drill.sh` 会在
`--stage`/`--work-dir` 下创建新的 `run-<UTC>-<pid>`（恢复演练为 `seed-<UTC>-<pid>`/`restored-<UTC>-<pid>`）
子目录，复跑不会复用上一次的 data 或 worker 状态。

并行轮换演练会推进模拟时钟，让证书进入续期窗口后由真实 scheduler 自动轮换，并校验版本递增、
`NotAfter` 延长、私钥加密和报告：

```bash
make rotation-drill
deploy/rotation-drill.sh --workers 2 --renewals 2 --report-dir /tmp/cw-rotation
python3 -m json.tool /tmp/cw-rotation/rotation-report.json
```

报告默认写入 `dist/rotation-<UTC>-<pid>/`；字段、到期模拟机制和排障见 [`docs/drill.md`](../docs/drill.md)。

告警链路与轮换风暴可以一条命令串起来，并额外跑一次 `BenchmarkRotationStorm` smoke：

```bash
make ops-drill                              # quick: 16 worker x 2 轮 + 200/16 smoke
make ops-drill OPS_DRILL_PROFILE=full       # 32 worker x 3 轮 + 500/32 smoke
deploy/ops-drill.sh --skip-bench --json     # 机器可读，跳过基准 smoke
```

报告默认写入 `dist/ops-drill-<UTC>-<pid>/`（`ops-drill.json`/`.md`、告警证据、轮换报告和
基准日志）；SOP、告警阈值与升级路径见 [`docs/RUNBOOK.md`](../docs/RUNBOOK.md) §6.7。
`--skip-alert`/`--skip-rotation`/`--skip-bench` 跳过的步骤在报告中记为 `skipped`，不算失败；
任一步失败时 work dir 自动保留，成功时用 `--keep` 保留现场。脚本不需要 root、systemd、
DNS 或公网 ACME。

恢复演练可以单独重演：

```bash
# 种子数据 -> 备份 -> restore-drill -> 独立 verify
deploy/recovery-drill.sh --json
deploy/recovery-drill.sh --work-dir /var/tmp/cw-recovery --keep

# 使用已安装二进制
WARDEN_SERVER_BIN=/usr/local/bin/warden-server deploy/recovery-drill.sh
```

该脚本不需要 root/ACME/DNS，验证真实 `backup`、`restore-drill`、`recovery.Verify` 路径；生产定时演练仍使用 §1 的 `certwarden-restore-drill.sh`。

## 4. 告警自检

`alert-test` 会同步发送一条或多条合成事件，直接暴露 webhook 的鉴权、网络和格式问题：

```bash
# 只打印 payload，不发请求
warden-server alert-test --dry-run

# 查看全部 preset（含 RUNBOOK §6 的四类故障场景）
warden-server alert-test --list-scenarios
warden-server alert-test --dry-run --scenario disk-full --domain drill.example

# 发送到 ntfy / 自建网关
warden-server alert-test \
  --url https://ntfy.example.com/certwarden \
  --header 'Authorization: Bearer tk_...' \
  --scenario clock-skew --days-left 5

# 告警风暴/接收端压力
warden-server alert-test --url http://127.0.0.1:18080/hook \
  --scenario renewal-storm --repeat 20 --concurrency 4
```

生产配置仍使用 `server.yaml` 的 `alerts` 段；字段和 payload 见 `docs/DEPLOY.md` 第 5 章，
四类故障的可复现步骤与预期输出见 `docs/RUNBOOK.md` §6。`make alert-scenarios` 会一次验证所有 preset
和并发投递。

到期规则、续期失败和 drill 终态还会写入 tracekit NDJSON（`alert.certificate.expiring`、
`alert.renewal.failed`、`drill.result`），即使没有配置 webhook/SMTP 也会产生；事件字段和查询示例见
[`../docs/alerting.md`](../docs/alerting.md) §5。

## 4.1 Prometheus 规则

```bash
promtool check rules deploy/prometheus/certwarden.rules.yaml
```

抓取 `/metrics`、blackbox `/readyz`、指标清单、告警说明和 Alertmanager 路由示例见 [`prometheus/README.md`](prometheus/README.md)。`make prometheus-verify` 会先跑指标/规则契约测试，再在本机有 `promtool` 时校验规则语法。

## 5. 升级检查与发布

```bash
deploy/pre-release-check.sh # 发布前自检：版本/资产/脚本/构建/gofmt/vet/test
make release-preflight     # 快速发布预检：元数据/验收索引/阈值演练/文档契约 + 报告
make rollback-drill        # 升级/回滚演练：v1→v2 预备份→回滚→失败自动回滚→--to v2
make alert-escalation-drill # 告警升级 CLI 演练：ack/静默/转义 key resolve/护栏 + 报告
make dashboard-drill       # 看板发布 CLI 演练：状态/漂移/阈值/原子发布/护栏 + 报告
make audit-drill           # 审计归档/保留演练：过滤/边界/导出/干跑/清理/护栏 + 报告
make check                 # gofmt + vet + go test
make deploy-check          # 完整门禁：安装器 + drill + Prometheus 规则
make install-test          # 安装器 staging 端到端（无需 root）
make product-drill         # 部署 + 签发/续期/备份/恢复全链路
make prometheus-check      # promtool 规则校验（自动下载固定版本）
make recovery-drill        # 一条命令重演恢复演练
make alert-scenarios       # alert-test 全部场景 preset + 并发风暴投递
make p8-acceptance         # P8 验收：版本/演练/告警/发布包/staging 安装
make e2e-acceptance        # P10 一键端到端验收 + JSON/Markdown 报告
make prometheus-verify     # 指标/规则契约测试 + promtool 语法校验
make clean-install-smoke   # 发布包在 env -i 干净环境安装冒烟
make post-install-acceptance # 安装后验收：签发 -> 续期 -> 备份 -> 恢复 + 报告
make rotation-drill        # 并发证书轮换演练（N workers x R rounds）+ 报告
make ops-drill             # 告警链路 + 轮换风暴 + BenchmarkRotationStorm smoke
make monitoring-integration # 监控配置契约 + 三种严重度真实投递 + Alertmanager payload
make verify-deployment     # 部署一键验证：安装 -> serve -> 指标 -> agent -> 告警 + 报告
make ga-acceptance         # GA 门禁：rotation + monitoring + deployment 三项
make release               # 版本化产物 + SHA256SUMS + MANIFEST（版本取自 VERSION）
make release-verify        # 校验 dist/：校验和、MANIFEST、包内容、二进制版本与敏感文件
make build                 # bin/warden-server、bin/warden-agent
docker build --build-arg VERSION=$(cat VERSION) -t certwarden:$(cat VERSION) .

# 生产升级（自动预备份、verify 门禁、失败自动回滚）
sudo deploy/install.sh upgrade --binary bin/warden-server

# server 稳定后分批升级 agent（rollback 只覆盖 server）
sudo deploy/install.sh install --agent-binary bin/warden-agent

# 回滚
sudo deploy/install.sh rollback
```

升级前检查、agent 分批升级与回滚决策见 [`../docs/RELEASE.md`](../docs/RELEASE.md) §5/§6。

版本号唯一来源是根目录 `VERSION`（当前正式版 `v1.0.0`），变更记录见 [`../CHANGELOG.md`](../CHANGELOG.md)；新手上线按
[`../docs/DEPLOY.md` §7](../docs/DEPLOY.md#7-端到端上线验收演练p8-检查单) 的 P8 检查单执行，
一键回归见 [`../docs/E2E-ACCEPTANCE.md`](../docs/E2E-ACCEPTANCE.md)，安装后验收用
`deploy/post-install-acceptance.sh`（签发 → 续期 → 恢复冒烟）。
发布包内容、校验、从发布包升级/回滚、tag/release 流程以及发布检查清单见 [`../docs/RELEASE.md`](../docs/RELEASE.md)；日常 on-call 命令见 [`../docs/RUNBOOK.md`](../docs/RUNBOOK.md)。

GA 迭代门禁与三块新能力（证书轮换演练、可启动监控栈、部署一键验证）见
[`../docs/GA-ITERATION.md`](../docs/GA-ITERATION.md)；监控栈配置在
[`monitoring/README.md`](monitoring/README.md)。
