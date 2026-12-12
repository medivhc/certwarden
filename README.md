# certwarden

**全网证书仓库与自动续期服务（Go 单二进制）。**

中央化 ACME 签发 + 分发：服务端跑在 VPS，各节点跑轻量 agent 自动拉取/续期证书。
解决"每个域名手动两跳续期、每台机器各自 certbot"的碎片化管理。

> **第一次使用？** 从 [`docs/QUICKSTART.md`](docs/QUICKSTART.md) 开始（5 分钟、无需 root）；常见问题见 [`docs/FAQ.md`](docs/FAQ.md)。
>
> **实现状态**：正式版 **`v1.0.0`**；`serve` 已提供 agent 注册/分发 API 与本地 admin Unix socket，配置 `acme.cas` 后会注册 ACME 账户并运行订单/续期 worker（真实 HTTP-01/DNS-01）；`warden-agent` 的 `enroll`/`run`/`once`/`sync`/`status`/`doctor` 已接通真实分发链路；`migrate`、`backup`、`restore`、`restore-drill`、`verify`、`doctor`、`drill`、`alert-test`、`version`、`help` 已实现。dashboard 发布仍待接线；真实公网 ACME/DNS 请在 staging 验收，并以 release notes 为准。

## 设计目标

1. **服务端（warden-server）**：
   - ACME 客户端（Let's Encrypt ZeroSSL 等），DNS-01/HTTP-01 双挑战
   - 证书仓库：签发/存储/版本化，私钥永不出库
   - 分发 API：节点凭 token 拉取，支持按域名授权
2. **节点 agent（warden-agent）**：
   - 定时检查+热加载（nginx/caddy 重载钩子）
   - 30 天内到期的证书自动续
3. **安全**：agent 只有拉取权，私钥分权限；全链路 token 签名
4. **可观测**：到期看板（可静态页发布到 nexus 锚点）

## 技术选型（W-01 复核）

- Go 1.25（`go.mod` 为 `go 1.25.0`，`toolchain go1.25.5`）；ACME 使用 lego v4
- 存储：SQLite + 文件系统；分发走 HTTPS + nexus 网络

## 构建与部署

```bash
make check          # gofmt + vet + go test
make cli-ux-smoke   # CLI 帮助、错误提示、退出码、颜色与 JSON 输出
make build          # bin/warden-server、bin/warden-agent
make docker         # 多角色容器镜像
make p8-acceptance  # P8 验收：版本/演练/告警/发布包/staging 安装
make e2e-acceptance # P10 一键端到端：安装/签发/续期/备份/恢复/校验 + 报告
make prometheus-verify    # 指标/规则契约测试 + promtool 语法校验（有则执行）
make clean-install-smoke  # 发布包在 env -i 干净环境中的安装冒烟
make post-install-acceptance # 安装后验收：签发 -> 续期 -> 备份 -> 恢复 -> 校验 + 报告
make rotation-drill       # 并发证书轮换演练（workers x renewals）+ JSON/Markdown 报告
make monitoring-integration # Prometheus/Alertmanager 配置契约 + 真实告警投递
make verify-deployment    # 部署一键验证：安装 -> serve -> 指标 -> agent -> 告警

# 版本化发布包（版本取自仓库根目录 VERSION；linux/amd64 + linux/arm64 + SHA256SUMS）
make release
```

版本号唯一来源是 [`VERSION`](VERSION)，用户可见变更见 [`CHANGELOG.md`](CHANGELOG.md)；发布前
同步更新两者（`go test ./...` 会检查一致性）。一键验收的报告字段与通过标准见
[`docs/E2E-ACCEPTANCE.md`](docs/E2E-ACCEPTANCE.md)。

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
sudo deploy/install.sh install --domain warden.example.com --binary bin/warden-server
sudo deploy/install.sh doctor
sudo deploy/install.sh upgrade --binary /tmp/warden-server   # 自动备份 + verify 门禁 + 失败回滚
sudo deploy/install.sh rollback
```

- 全链路与恢复演练（本地 CA，隔离目录）：

```bash
warden-server drill                    # 签发 -> 续期 -> 备份 -> 恢复 -> 校验
deploy/drill.sh --stage /tmp/cw-drill  # 一键部署 + 演练（无需 root）
deploy/recovery-drill.sh --json        # 一条命令重演恢复演练
```

- 版本化产物、升级/回滚边界与发布检查清单见 [`docs/RELEASE.md`](docs/RELEASE.md)。
- 发布前逐项门禁、证据记录与签字表见 [`RELEASE-CHECKLIST.md`](RELEASE-CHECKLIST.md)。
- 一页式 on-call 速查见 [`docs/RUNBOOK.md`](docs/RUNBOOK.md)。
- 裸机 systemd、Docker Compose、备份/演练脚本与示例配置见 [`deploy/README.md`](deploy/README.md)。
- 完整部署、备份、恢复演练、续期失败告警与故障排查见 [`docs/DEPLOY.md`](docs/DEPLOY.md)。
- CLI 完整命令、flag、退出码与 JSON 输出见 [`docs/CLI.md`](docs/CLI.md)。
- `/metrics` 抓取、Prometheus 告警规则与 Alertmanager 路由见 [`deploy/prometheus/README.md`](deploy/prometheus/README.md)。

## 运维

已实现的恢复与告警链路：

```bash
# 恢复到临时目录并验证证书可用，结束后自动清理
warden-server restore-drill --backup certwarden.tar.gz --master-key /etc/certwarden/master.key --json

# 真实恢复（默认恢复后自动验证）
warden-server restore --backup certwarden.tar.gz --data-dir /var/lib/certwarden --master-key /etc/certwarden/master.key

# 单独校验当前数据目录
warden-server verify --data-dir /var/lib/certwarden --master-key /etc/certwarden/master.key

# 安装后自检
warden-server doctor --data-dir /var/lib/certwarden --master-key /etc/certwarden/master.key

# 全链路演练（不碰生产数据）
warden-server drill

# 恢复演练脚本（种子 -> 备份 -> 恢复 -> 校验）
deploy/recovery-drill.sh --work-dir /var/tmp/cw-recovery --keep

# 告警自检
warden-server alert-test --dry-run
warden-server alert-test --url https://ntfy.example.com/certwarden --header 'Authorization: Bearer tk_...'
```

## 文档

| 文档 | 内容 |
|---|---|
| [`docs/QUICKSTART.md`](docs/QUICKSTART.md) | **5 分钟上手：构建、drill、serve、agent 注册与证书分发（真实命令+输出）** |
| [`docs/FAQ.md`](docs/FAQ.md) | 第一次使用常见问题与故障排查表 |
| [`docs/DEPLOY.md`](docs/DEPLOY.md) | 部署、systemd/Caddy、备份恢复、监控告警、升级回滚、P8 上线验收检查单 |
| [`docs/E2E-ACCEPTANCE.md`](docs/E2E-ACCEPTANCE.md) | P10 一键端到端验收、报告字段与通过标准 |
| [`docs/benchmarks.md`](docs/benchmarks.md) | 续期/SQLite/落盘/并发/调度基准、容量建议与复现命令 |
| [`docs/RELEASE.md`](docs/RELEASE.md) | 版本化产物、校验、安装、升级/回滚、发布清单 |
| [`RELEASE-CHECKLIST.md`](RELEASE-CHECKLIST.md) | 发布前逐项门禁、证据、安全/回滚准备与签字 |
| [`docs/RUNBOOK.md`](docs/RUNBOOK.md) | on-call 速查、巡检、故障处置、危险操作 |
| [`docs/CLI.md`](docs/CLI.md) | 命令、flag、退出码、JSON 输出、环境变量 |
| [`deploy/README.md`](deploy/README.md) | 安装器、容器、systemd、备份/演练脚本 |
| [`CHANGELOG.md`](CHANGELOG.md) | 版本变更记录 |
| [`VERSION`](VERSION) | 唯一版本号来源 |

## 工作包

见 `docs/coordinator/00-overview.md` 与 issues。
