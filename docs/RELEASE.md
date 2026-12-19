# certwarden 版本化发布与升级回滚

本文说明如何生成、校验和安装版本化产物，以及升级/回滚的边界条件。发布前先跑
`deploy/pre-release-check.sh`；生产升级顺序是 **server → canary agent → 全量 agent**，回滚决策见第 6 节。
日常命令速查见 [`RUNBOOK.md`](RUNBOOK.md)，完整部署见 [`DEPLOY.md`](DEPLOY.md)。

> 当前状态：**正式版 `v1.0.0`**。`serve` 已提供 agent 注册/分发 API 与本地 admin Unix socket；
> `warden-agent` 的 `enroll`/`run`/`once`/`sync`/`status`/`doctor` 已接通真实分发链路。
> 已知限制：真实公网 ACME/DNS 必须在 staging 单独验收。dashboard 静态页生成/发布与每周定时
> 生命周期演练已接通。配置 `acme.cas` 后
> `serve` 会运行真实的订单与续期 worker；本地可用 `make pebble-integration` 验证同一链路。

## 1. 版本与产物

- **版本号唯一来源是仓库根目录的 `VERSION` 文件**（当前为 `v1.0.0`）；`Makefile`、`deploy/release.sh`、CI 和文档都读取它。
- 版本号使用 `vMAJOR.MINOR.PATCH`，预发布可用 `v1.2.3-rc.1`；不要包含 `/`、空格或 shell 元字符。
- 发布前必须同时更新 `VERSION` 与 [`CHANGELOG.md`](../CHANGELOG.md) 的版本段，二者必须一致（`go test ./...` 会检查）。
- 每个二进制包包含：`bin/warden-server`、`bin/warden-agent`、`deploy/`、`docs/`、`dashboard/`、`README.md`、`VERSION`、`CHANGELOG.md`、`RELEASE-CHECKLIST.md`、`MANIFEST.json`、`go.mod`/`go.sum`。
- 发布目录还包含 `SHA256SUMS` 和总 `MANIFEST.json`；干净工作树额外生成 `certwarden-<version>-source.tar.gz`。
- 二进制包保持仓库布局，`deploy/install.sh` 可以直接从包内找到安装资产。

### 1.1 1.0 正式发布

- `VERSION`、`CHANGELOG.md`、`RELEASE-CHECKLIST.md` 已按 `v1.0.0` 对齐；`go test ./deploy/tests` 会锁定版本/发布段一致。
- 1.0 发布必须通过 `deploy/pre-release-check.sh`、`make lint`、`make security-scan`、
  `make alert-lifecycle-e2e`、`make docs-consistency`、`make e2e-acceptance`、`make post-install-acceptance`、
  `make rotation-drill`、`make backup-corruption-drill`、`make monitoring-integration`、`make verify-deployment`、
  `make prometheus-verify`、`make clean-install-smoke` 和完整发布清单。
- 发布包、`SHA256SUMS`、`MANIFEST.json`、release notes 与验收报告应一起归档。
- GA 发布说明见 [`RELEASE-NOTES-GA.md`](RELEASE-NOTES-GA.md)：汇总亮点、升级/回滚、
  告警生命周期 ack/silence/recovery 用法与已知限制；`CHANGELOG.md` 的 `## [v1.0.0]` 段
  仍是 GitHub Release 的提取来源。
- 已知限制：`serve` 已接入真实 ACME 订单/续期调度与 dashboard 发布，真实公网 ACME/DNS 须在 staging 用真实域名和凭据完成验收。

### 1.2 Tag 与 GitHub Release

版本号确认、测试门禁和安装包校验全部通过后，创建 annotated tag 并推送：

> 打 tag 前必须确认远端不存在同名 tag：`git ls-remote --tags origin 'v1.0.0*'` 应无输出。
> 已发布的 tag 不得用 `git tag -f` 或 `git push --force` 覆盖；需要修复发布时，改用新的
> patch 版本（例如 `v1.0.1`）并重新执行本清单。

```bash
deploy/pre-release-check.sh
make check
make lint
make security-scan
make alert-lifecycle-e2e
make docs-consistency
make e2e-acceptance
make post-install-acceptance
make clean-install-smoke
make release
(cd dist && sha256sum -c SHA256SUMS)

# 远端同名 tag 必须为空；已发布 tag 不得强制覆盖
git ls-remote --tags origin 'v1.0.0*'

git tag -a v1.0.0 -m "certwarden v1.0.0"
git push origin v1.0.0
```

`.github/workflows/release.yml` 会在 `v*` tag 推送后自动执行：

1. 校验 tag 与 `VERSION` 一致，并跑一次 `make pre-release-check` 元数据门禁；
2. 运行 race 测试并构建 linux/amd64、linux/arm64 安装包与 source archive；
3. 用 `deploy/verify-release.sh` 校验 `SHA256SUMS`、顶层/包内 `MANIFEST.json`、包内容、
   二进制版本与敏感文件；
4. 从 `CHANGELOG.md` 提取 `## [v1.0.0]` 段作为 release notes；
5. 创建 GitHub Release 并上传 `certwarden-*.tar.gz`、`SHA256SUMS`、`MANIFEST.json`。

示例产物（假设 `VERSION=v1.0.0`）：

```text
dist/
├── certwarden-v1.0.0-linux-amd64.tar.gz
├── certwarden-v1.0.0-linux-arm64.tar.gz
├── certwarden-v1.0.0-source.tar.gz
├── SHA256SUMS
└── MANIFEST.json
```

## 2. 生成发布包

```bash
# 完整发布：先跑 go test，再交叉编译 linux/amd64 + linux/arm64
# 版本默认为仓库根目录 VERSION 的内容
make release

# 同时产出 Windows/amd64 与 Android/arm64 的 agent 包
# 这两个平台只包含 warden-agent；warden-server 仍只交付 Linux
make release-platforms

# 显式覆盖版本（仅用于临时验证）
make release VERSION=v1.2.3

# 只构建当前架构，跳过测试（仅用于本地验证）
make release VERSION=v1.2.3 \
  RELEASE_TARGETS=linux/amd64 \
  RELEASE_OUT=dist \
  RELEASE_FLAGS="--skip-tests --allow-dirty"

# 直接调用脚本；不传 --version 时同样读取 VERSION
deploy/release.sh --out dist --targets "linux/amd64 linux/arm64"
```

脚本默认拒绝脏工作树，避免产物与提交不一致；`--allow-dirty` 只用于本地验证，产物的 `MANIFEST.json` 会记录 `"dirty": true`。`--no-source` 可跳过源码归档，`--skip-tests` 可跳过 `go test ./...`。

当打包的版本等于 `VERSION` 文件内容时，脚本还会要求 `CHANGELOG.md` 中存在对应的 `## [<version>]` 段，否则直接失败；显式覆盖的临时版本（例如 CI 的 `ci-<sha>`）不受此限制。

发布前建议按第 7 节跑完整门禁。

## 3. 校验与解包

```bash
# 一键校验整个发布目录（推荐在归档/上传前执行）
deploy/verify-release.sh --version v1.0.0

# CI/制品库场景可要求固定目标平台与源码归档
deploy/verify-release.sh --version v1.0.0 \
  --targets "linux/amd64 linux/arm64" --require-source

cd dist
sha256sum -c SHA256SUMS

# 查看构建元数据
cat MANIFEST.json

# 解包
tar -xzf certwarden-v1.0.0-linux-amd64.tar.gz
cd certwarden-v1.0.0-linux-amd64
cat VERSION                 # 与发布版本一致
head -40 CHANGELOG.md       # 发布说明
./bin/warden-server version
./bin/warden-agent version
```

`MANIFEST.json` 记录 `version`、`commit`、`target`、`built_at`、`go_version`、`dirty` 和每个归档的 SHA-256/字节数。发布到制品库时同时上传 `SHA256SUMS` 与 `MANIFEST.json`，不要只上传 tar.gz。

`deploy/verify-release.sh` 会交叉校验 `SHA256SUMS` 与顶层 `MANIFEST.json` 的哈希/字节数，检查每个归档的顶层目录、`VERSION`、CHANGELOG 段、必需资产、可执行位和 `deploy/secrets/`，并校验包内 `docs/openapi.yaml` 的 `info.version` 与发布版本一致，再在宿主平台与目标一致时执行 `bin/warden-server version`/`bin/warden-agent version`。`--targets` 可固定目标平台集合，`--require-source` 要求源码归档存在；`--allow-dirty` 只用于本地验证脏树产物，`--skip-binaries` 跳过执行，`--json` 输出机器可读报告。临时 CI 版本（如 `ci-<sha>`）不要求 CHANGELOG 段，与 `deploy/release.sh` 的行为一致。

> 二进制包不包含 Go 源码，因此包内的 `deploy/release.sh`/`deploy/drill.sh` 不能重新编译；安装和运维请使用包内 `bin/` 或系统已安装的 `warden-server`。需要从源码复现时使用 `-source.tar.gz`。

## 4. 全新安装

```bash
tar -xzf certwarden-v1.0.0-linux-amd64.tar.gz
cd certwarden-v1.0.0-linux-amd64

# 安装服务端；需要 agent 时加 --agent-binary
sudo deploy/install.sh install \
  --domain warden.example.com \
  --binary bin/warden-server \
  --agent-binary bin/warden-agent

sudo deploy/install.sh doctor
sudo warden-server doctor \
  --data-dir /var/lib/certwarden \
  --master-key /etc/certwarden/master.key \
  --config /etc/certwarden/server.yaml
```

安装器会生成/保留 master key、写入版本化二进制、安装 systemd/Caddy 资产并执行 `migrate`。已有数据目录时不要重新生成 master key。

## 5. 升级

升级顺序是**先服务端、后 agent 舰队**：服务端先提供新的分发/管理能力，旧 agent 仍可按既有协议拉取；
确认服务端稳定后，再分批升级 agent。当前 Unreleased 没有删除分发端点或修改 bundle 格式；如 release
notes 标注破坏性变更，按“server → canary agent → 全量 agent”执行。

### 5.1 升级前检查

```bash
# 源码仓库：发布前自检（版本/CHANGELOG/脚本/构建/测试）
deploy/pre-release-check.sh

# 生产主机：记录基线并确认回滚资产
warden-server version
sudo warden-server check --data-dir /var/lib/certwarden
sudo warden-server doctor --data-dir /var/lib/certwarden \
  --master-key /etc/certwarden/master.key \
  --config /etc/certwarden/server.yaml
sudo warden-server verify --data-dir /var/lib/certwarden \
  --master-key /etc/certwarden/master.key
df -h /var/lib/certwarden /var/backups/certwarden
cat /usr/local/lib/certwarden/warden-server.current
cat /usr/local/lib/certwarden/warden-server.previous
```

- 阅读 `CHANGELOG.md`/release notes 中的“配置变更”“schema 迁移”和“已知限制”。
- 确认 master key 可读且已离线备份；没有 master key 时历史私钥无法解密。
- 确认 `/var/backups/certwarden` 有足够空间；数据库存在时 `install.sh upgrade` 会自动写
  `pre-upgrade-<UTC>.tar.gz`。
- 如果本次包含 schema 迁移，先在最近的生产备份上跑一次 `restore-drill`，再升级。
- 配置了 `acme.cas` 时避开续期高峰；记录 `renewal.concurrency`（默认 8）和活跃证书数，
  升级后对比 `certwarden_scheduler_tick_seconds`。
- 保留一台旧 agent 二进制作为回滚资产（见 6.3）。

### 5.2 推荐：install.sh upgrade

```bash
# 解包新版本
tar -xzf certwarden-v1.2.4-linux-amd64.tar.gz
cd certwarden-v1.2.4-linux-amd64

# 自动预备份 -> 安装新二进制 -> 切换链接 -> restart -> verify 门禁
sudo deploy/install.sh upgrade \
  --binary bin/warden-server \
  --health-url https://warden.example.com/healthz
```

`--health-url` 可选；unit 无法常驻（例如没有 systemd 的 staging）时可加 `--skip-service-check`，
但 `verify` 门禁仍会执行。升级前备份写入 `/var/backups/certwarden/pre-upgrade-<UTC>.tar.gz`。

服务端升级成功后，安装器会更新 `warden-server.previous`；restart、`verify` 门禁或 `--health-url`
检查失败时会自动回滚到旧二进制。注意它**只升级服务端**，agent 需按 5.4 单独升级。

### 5.3 同步 unit、配置和脚本

`upgrade` 只切换服务端二进制。发布包中的 systemd、备份/演练脚本、Caddy 片段或示例配置有变化时，
再执行一次幂等安装：

```bash
sudo deploy/install.sh install \
  --domain warden.example.com \
  --binary bin/warden-server \
  --agent-binary bin/warden-agent
```

安装器不会覆盖已有 master key 和 `server.yaml`/`agent.yaml`；确需覆盖时用 `--force`
（会先写 `.bak.<时间戳>`）。新增配置均有默认值，例如 `renewal.concurrency` 未配置时使用 8，
旧配置不需要改写；设为 `1` 可临时恢复串行续期以便对照排障。

### 5.4 升级 agent 舰队

服务端升级并校验通过后，按节点分批升级 agent。先保留旧二进制：

```bash
sudo cp /usr/local/bin/warden-agent \
  "/var/backups/certwarden/warden-agent-$(warden-agent version | awk '{print $2}')"
```

对 canary 节点执行（`--binary` 指回当前已安装的 server，避免重复切换服务端）：

```bash
server_bin=$(readlink -f "$(command -v warden-server)")
sudo deploy/install.sh install --domain warden.example.com \
  --binary "$server_bin" \
  --agent-binary /path/to/new/warden-agent

warden-agent version
warden-agent doctor --config /etc/certwarden/agent.yaml
warden-agent status --config /etc/certwarden/agent.yaml
sudo systemctl status certwarden-agent --no-pager
```

确认 canary 完成一次 `once`/`run` 同步、证书校验和 hooks 正常后，再升级其余节点。agent 只需要
服务端的 HTTPS 分发 API；升级窗口内旧 agent 可继续拉取，不需要与 server 同时重启。

### 5.5 升级后校验

```bash
sudo deploy/install.sh doctor
sudo warden-server verify \
  --data-dir /var/lib/certwarden \
  --master-key /etc/certwarden/master.key
sudo warden-server check --data-dir /var/lib/certwarden
curl -fsS https://warden.example.com/healthz
```

- `check` 无 FAIL；`doctor` 只允许已记录的 `[WARN]`。
- `/metrics` 中 `certwarden_scheduler_tick_seconds`、`certwarden_renewals_total` 和
  `certwarden_certificates_total` 正常更新。
- 首轮续期/备份任务完成后没有新的 `CertwardenRenewalFailure`、`CertwardenRenewalStalled` 或
  `CertwardenRenewalStorm`。

版本指针：

```bash
cat /usr/local/lib/certwarden/warden-server.current
cat /usr/local/lib/certwarden/warden-server.previous
```

## 6. 回滚

先判断回滚类型，不要只切二进制而忽略 schema/数据：

| 现象 | 首选动作 | 说明 |
|---|---|---|
| 新版本无法启动、`verify`/健康检查失败、续期异常 | 6.1 二进制回滚 | 数据未发生不兼容迁移时最快 |
| 新版本执行了不兼容 schema 迁移、数据损坏 | 6.2 数据恢复 | 必须用升级前备份恢复数据库 |
| 单个 agent 异常或版本不兼容 | 6.3 agent 回滚 | `install.sh rollback` 只覆盖 server |

### 6.1 二进制回滚

```bash
# 回到上一个版本
sudo deploy/install.sh rollback

# 回到指定版本（版本文件名或版本号）
sudo deploy/install.sh rollback --to v1.2.3-<sha256前12位>
```

回滚只切换二进制并重启服务，不自动恢复数据库；回滚后安装器会再跑 `verify` 门禁（配置了
`--health-url` 时也检查健康端点）。

### 6.2 数据恢复回滚

若新版本已执行不兼容的 schema 迁移，或数据库/证书仓库损坏，用升级前备份恢复：

```bash
sudo systemctl stop certwarden-server
sudo warden-server restore \
  --backup /var/backups/certwarden/pre-upgrade-<UTC>.tar.gz \
  --data-dir /var/lib/certwarden \
  --master-key /etc/certwarden/master.key \
  --force
sudo chown -R certwarden:certwarden /var/lib/certwarden
sudo systemctl start certwarden-server
```

恢复前先确认备份文件与 SHA-256/大小，恢复流程和归档安全校验见 [`DEPLOY.md`](DEPLOY.md) 第 4 章。
若备份也来自问题版本，先回滚二进制再恢复旧备份。

### 6.3 agent 回滚

`install.sh rollback` 目前只切换 `warden-server`。agent 回滚用 5.4 保留的旧二进制重装：

```bash
server_bin=$(readlink -f "$(command -v warden-server)")
sudo deploy/install.sh install --domain warden.example.com \
  --binary "$server_bin" \
  --agent-binary /var/backups/certwarden/warden-agent-<old-version>

warden-agent version
warden-agent doctor --config /etc/certwarden/agent.yaml
sudo systemctl restart certwarden-agent
```

agent 只拉取服务端版本，不会回退服务端证书版本；回滚后执行一次 `once` 或等待下一轮 `run`，
确认 bundle 校验通过。

### 6.4 回滚后验证

```bash
warden-server version
sudo deploy/install.sh doctor
sudo warden-server check --data-dir /var/lib/certwarden
curl -fsS https://warden.example.com/healthz
```

- 记录实际回滚版本、`*.previous` 指针、备份路径与回滚耗时。
- 观察至少 30 分钟：续期失败/停滞、agent 失联、磁盘余量、`certwarden_scheduler_tick_seconds`。
- 若回滚原因是 schema 不兼容，确认后续版本已修复迁移后再重新安排升级。

## 7. 发布门禁与恢复演练

```bash
deploy/pre-release-check.sh  # 元数据 + 脚本 + 版本化构建 + gofmt/vet/test
make release-preflight       # 元数据 + 验收索引 + 阈值演练 + 文档契约 + JSON/Markdown 报告
make rollback-drill          # 隔离 staging：升级/回滚/失败自动回滚/--to 演练 + 报告
make check                   # gofmt + vet + go test（含发布契约测试）
make lint                    # staticcheck（固定版本，安装到 bin/tools）
make security-scan           # gosec + govulncheck（固定版本，必须零告警）
make cli-ux-smoke            # CLI 帮助、建议、错误提示、退出码、颜色与 JSON 输出
make alert-scenarios         # alert-test 全部场景 + 并发风暴 + 不可达 webhook
make alert-selftest          # 三级告警矩阵、payload 与指标契约
make alert-escalation-drill  # 告警升级 CLI 演练：ack/静默/转义 key resolve/护栏 + 报告
make dashboard-drill         # 看板发布 CLI 演练：状态/漂移/阈值/原子发布/护栏 + 报告
make audit-drill             # 审计归档/保留演练：过滤/边界/导出/干跑/清理/护栏 + 报告
make alert-lifecycle-e2e     # ack/静默/升级/恢复/重复 + 真实 SQLite 与 HTTP webhook
make docs-consistency        # OpenAPI 路由契约 + CLI/发布清单/告警文档一致性
make install-test            # 安装器 staging 端到端
make product-drill           # 安装 + 签发/续期/备份/恢复全链路
make recovery-drill          # 一条命令重演备份 -> 恢复 -> 校验
make rotation-drill          # 并发证书轮换演练 + JSON/Markdown 报告
make backup-corruption-drill # 截断/位翻转/超限归档被拒，坏备份不破坏现有库
make backup-corruption-drill-cron # cron 包装：锁/超时/ok 判据/报告保留
make monitoring-integration  # Prometheus/Alertmanager 配置 + 真实告警投递
make verify-deployment       # 安装 -> serve -> 指标 -> agent -> 告警 + 报告
make ga-acceptance           # GA 门禁：lint + security + 告警生命周期 + 文档 + rotation + monitoring + deployment
make p8-acceptance           # P8 验收：版本/演练/告警/发布包/staging 安装
make e2e-acceptance          # P10 一键端到端验收 + JSON/Markdown 报告
make post-install-acceptance # 安装后验收：签发 -> 续期 -> 备份 -> 恢复 + 报告
make prometheus-verify       # 指标/规则契约测试 + promtool 语法校验
make clean-install-smoke     # 发布包在 env -i 干净环境安装冒烟
make release                 # 版本化产物 + SHA256SUMS + MANIFEST
make release-verify          # 校验 dist/：校验和、MANIFEST、包内容、二进制版本
```

`deploy/pre-release-check.sh` 是最快的本地门禁：它检查 `VERSION`/`CHANGELOG.md` 一致性、
`docs/openapi.yaml` 的 `info.version`、必需资产、脚本可执行与语法、工作树清洁、被跟踪的密钥/
渲染配置、示例配置、带版本号的构建，以及 `gofmt`/`go vet`/`go test`。准备提交时可用 `--allow-dirty`；只做元数据检查时用 `--skip-tests`；
`--json` 输出机器可读报告。它不访问公网 ACME/DNS，也不需要 root 或生产数据。

`make release-verify` 校验已生成的 `dist/`：CI 在 `make release` 之后、创建 GitHub Release 之前执行，
本地归档/上传制品前也应执行。它不重新编译，只对产物做交叉校验，适合制品库入库前的最后一道门禁。

`make release-preflight` 是最轻量的发布文档/运维预检：校验 `VERSION`/`CHANGELOG.md`/
`docs/openapi.yaml`/`docs/RELEASE-NOTES-GA.md` 一致，确认全部 `docs/acceptance/*.md` 在
`CHANGELOG.md` 与 `RELEASE-CHECKLIST.md` 中可追溯，检查必需发布资产，运行
`deploy/pre-release-check.sh --skip-tests --allow-dirty --json` 元数据门禁，再串起
`make alert-threshold-drill` 与 `make docs-consistency`，并把逐步结果写入
`dist/release-preflight-<UTC>/release-preflight.json` 与 `.md`。它不替代完整构建/测试门禁。

`make rollback-drill` 是可运行的升级/回滚演练：在隔离 `CERTWARDEN_ROOT` 中构建 v1/v2 两个
`warden-server` 并安装 v1，升级 v2 校验 `pre-upgrade-<UTC>.tar.gz` 备份、版本指针与 `doctor`，
回滚 v1 后验证，再注入 verify 失败的坏二进制确认升级失败会自动回滚 v1，最后用
`rollback --to v2` 显式切回并复验 master key 不变、数据目录可校验；结果写入
`dist/rollback-drill-<UTC>/rollback-drill.json` 与 `.md`（报告目录可用
`ROLLBACK_DRILL_REPORT_DIR` 覆盖）。它不需要 root、systemd、网络或生产数据。

`make alert-escalation-drill` 是可运行的 on-call 告警升级 CLI 演练：在隔离数据目录中
`migrate` 并预置 firing 告警，使用真实 `warden-server alerts` 验证 `list` 的转义 key 输出、
按证书 `alerts ack`、`silence`/`silences`/`unsilence`、按转义 key
（`type\x00certificate_id\x00rule`，由 `alerts list` 打印后加单引号传入）精确 `resolve`，
以及空过滤器/缺失记录/非法状态的非零拒绝；结果写入
`dist/alert-escalation-drill-<UTC>/alert-escalation-drill.json` 与 `.md`（报告目录可用
`ALERT_ESCALATION_REPORT_DIR` 覆盖）。它不连生产数据库、不需要 root 或网络。

`make dashboard-drill` 是可运行的看板发布 CLI 演练：在隔离 SQLite 数据目录中预置覆盖
`ok`/`warning`/`critical`/`expired`/`revoked` 的证书、多 SAN、续期记录、agent 与漂移报告，
用真实 `warden-server dashboard --json` / `dashboard --out` 校验 summary、排序、`days_left`
取整、状态优先级、逐证书漂移去重、4 个静态文件的原子发布与 `status.json` 对账，再用
`--warning 336h --critical 72h` 验证阈值重分类，并确认无 `--out/--json`、非法阈值、
缺失数据库和多余参数全部失败闭合；结果写入
`dist/dashboard-drill-<UTC>/dashboard-drill.json` 与 `.md`（报告目录可用
`DASHBOARD_DRILL_REPORT_DIR` 覆盖）。它不连生产数据库、不需要 root 或网络。

`make audit-drill` 是可运行的审计归档/保留 CLI 演练：在隔离 SQLite 数据目录中预置跨 90 天
保留边界的审计记录，使用真实 `warden-server audit` 校验默认 24h、`7d`/`all`、动作/actor/
target 过滤、`--since` 包含与 `--until` 排除边界、`--limit`、长 `detail_json` 文本截断，
再验证 `audit export --out` 的 JSON Lines 正序、`0600`/目录 `0700`、原子替换、过滤导出与
`bytes`/`sha256` 回执，`audit prune` 默认干跑不改库、`--apply` 仅删除早于截止时间的记录且
幂等，以及非法窗口/limit/导出参数/保留值/缺失数据库全部非零拒绝；结果写入
`dist/audit-drill-<UTC>/audit-drill.json` 与 `.md`（报告目录可用 `AUDIT_DRILL_REPORT_DIR`
覆盖）。它不连生产数据库、不需要 root 或网络。

> 完整、可签字、含证据记录的发布前门禁见根目录 [`RELEASE-CHECKLIST.md`](../RELEASE-CHECKLIST.md)。
> 本节的命令是其中的自动化部分；CI 会执行除基准以外的这些门禁。

`make p8-acceptance` 是新手上线验收的一键入口，逐步说明见
[`DEPLOY.md` §7](DEPLOY.md#7-端到端上线验收演练p8-检查单)。它覆盖版本一致性、本地 CA 全链路
`drill`、`alert-test` 告警投递、发布包校验和与 staging 安装自检；不访问公网 ACME，也不需要 root。

`deploy/recovery-drill.sh` 是恢复演练的一键入口：

```bash
# 临时目录，成功后清理
deploy/recovery-drill.sh

# 保留现场并输出 JSON
deploy/recovery-drill.sh --work-dir /var/tmp/cw-recovery --keep --json

# 使用已安装的二进制
WARDEN_SERVER_BIN=/usr/local/bin/warden-server deploy/recovery-drill.sh
```

它执行：本地 CA 种子数据 → 生成真实备份 → `restore-drill` 恢复到第二目录 → 独立 `verify` 校验数据库、私钥、SAN、链和有效期。不会访问公网 ACME，也不会读写生产数据目录。

生产环境已有的定时演练脚本 `deploy/scripts/certwarden-restore-drill.sh` 仍用于从最新生产备份自动演练；两者关系见 [`DEPLOY.md`](DEPLOY.md) §4.3。

## 8. 兼容性与注意事项

- **升级顺序**：先 server、后 agent。服务端分发 API 当前保持向后兼容；agent 版本落后时仍可拉取。
  如 release notes 标注破坏性变更，先升级 canary agent 再全量，并保留旧 agent 二进制。
- **配置兼容**：新增配置项均有默认值。例如 p23 的 `renewal.concurrency` 未配置时为 8（范围 1–64），
  旧配置无需改写；设为 `1` 可恢复串行续期用于对照排障。
- **备份格式**：恢复校验 manifest、校验和与路径重写；跨版本恢复前先用 `restore-drill` 验证。
- **数据库 schema**：`serve` 启动时执行幂等 `migrate`；当前 schema 为 **v2**，新增
  `alert_state` / `alert_silences` 两张告警生命周期表（v1 库会自动升级，旧表与数据保留）。
  升级前先备份；回滚二进制不会回退 schema，若需回到旧版本必须按第 6.2 节恢复升级前备份。
- **告警生命周期**：确认、静默和 resolved 记录都在 SQLite 中，`serve` 与 `warden-server alerts`
  共享同一份状态；升级不会丢失值班确认或静默窗口。发布验收必须包含
  `make alert-lifecycle-e2e` 与 `docs/acceptance/p33-ga-rc.md` 记录；最终 GA 回归与 OpenAPI
  契约修正见 `docs/acceptance/p37-ga-polish.md`。
- **master key**：不在发布包和备份包内，必须离线双份保管；丢失后所有私钥不可用。
- **代理/镜像**：交叉编译使用 `CGO_ENABLED=0`，不依赖目标机 libc；`modernc.org/sqlite` 为纯 Go 实现。
- **制品签名**：当前产物提供 SHA-256 校验；对外发布时建议在制品库层再加签名（cosign/minisign）并保留 `MANIFEST.json`。
- **不要把 `deploy/secrets/`、`server.yaml`、`agent.yaml`、`dist/` 提交到仓库**；发布脚本已剔除本地 secrets 和渲染配置。

## 9. 发布检查清单

完整、可签字的逐项门禁见根目录 [`RELEASE-CHECKLIST.md`](../RELEASE-CHECKLIST.md)。以下为摘要：

- [ ] `VERSION` 与 `CHANGELOG.md` 的版本段一致，CHANGELOG 已写清本次变更；
- [ ] `deploy/pre-release-check.sh` 通过（版本、资产、脚本、构建、gofmt/vet/test）；
- [ ] `make check` 与 `make cli-ux-smoke` 通过（含 CLI 帮助、错误提示与 JSON 输出检查）；
- [ ] `make lint` 与 `make security-scan` 通过（staticcheck、gosec、govulncheck 零告警）；
- [ ] `make alert-scenarios`、`make alert-selftest`、`make alert-escalation-drill`、`make dashboard-drill`、`make audit-drill` 通过；
- [ ] `make alert-lifecycle-e2e` 与 `make docs-consistency` 通过，验收记录写入
      [`docs/acceptance/p33-ga-rc.md`](acceptance/p33-ga-rc.md) 与
      [`docs/acceptance/p37-ga-polish.md`](acceptance/p37-ga-polish.md)；
- [ ] `make install-test`、`make product-drill`、`make recovery-drill`、`make rotation-drill`、
      `make backup-corruption-drill`、`make backup-corruption-drill-cron` 通过；
- [ ] `make monitoring-integration`、`make verify-deployment`、`make ga-acceptance` 通过；
- [ ] `make p8-acceptance`、`make e2e-acceptance`、`make post-install-acceptance` 通过；
- [ ] `make prometheus-verify` 与 `make clean-install-smoke` 通过；
- [ ] 工作树干净，`make release`（或显式 `VERSION=vX.Y.Z`）成功；
- [ ] `make release-verify`（或显式 `--targets`/`--require-source`）通过；
- [ ] `sha256sum -c SHA256SUMS` 通过，`MANIFEST.json` 的 commit/version 正确；
- [ ] 解包后 `VERSION`、`CHANGELOG.md`、两个二进制的 `version` 输出一致；
- [ ] 在 staging 用发布包执行 `install.sh install` 与 `install.sh doctor`；
- [ ] 用发布包执行一次 `install.sh upgrade` 和 `install.sh rollback`；
- [ ] 按 §5.4/§6.3 演练一次 agent 分批升级与旧 agent 二进制回滚；
- [ ] 按 [`DEPLOY.md` §7](DEPLOY.md#7-端到端上线验收演练p8-检查单) 完成上线验收记录表；
- [ ] 按 [`RELEASE-CHECKLIST.md`](../RELEASE-CHECKLIST.md) 完成安全、可观测性、回滚准备与签字；
- [ ] 归档发布说明，记录已知限制（真实公网 ACME/DNS 与平台真机验收项；dashboard 发布、ACME 调度与全部遥测 family 均已接线）。
