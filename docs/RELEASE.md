# certwarden 版本化发布与升级回滚

本文说明如何生成、校验和安装版本化产物，以及升级/回滚的边界条件。日常命令速查见 [`RUNBOOK.md`](RUNBOOK.md)，完整部署见 [`DEPLOY.md`](DEPLOY.md)。

> 当前状态：**正式版 `v1.0.0`**。`serve` 已提供 agent 注册/分发 API 与本地 admin Unix socket；
> `warden-agent` 的 `enroll`/`run`/`once`/`sync`/`status`/`doctor` 已接通真实分发链路。
> 已知限制：dashboard 发布仍待接线；真实公网 ACME/DNS 必须在 staging 单独验收。配置 `acme.cas` 后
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
- 1.0 发布必须通过 `make e2e-acceptance`、`make post-install-acceptance`、`make prometheus-verify`、
  `make clean-install-smoke` 和完整发布清单。
- 发布包、`SHA256SUMS`、`MANIFEST.json`、release notes 与验收报告应一起归档。
- 已知限制：dashboard 发布仍待接线；`serve` 已接入真实 ACME 订单/续期调度，真实公网 ACME/DNS 须在 staging 用真实域名和凭据完成验收。

### 1.2 Tag 与 GitHub Release

版本号确认、测试门禁和安装包校验全部通过后，创建 annotated tag 并推送：

```bash
make check
make e2e-acceptance
make post-install-acceptance
make clean-install-smoke
make release
(cd dist && sha256sum -c SHA256SUMS)

git tag -a v1.0.0 -m "certwarden v1.0.0"
git push origin v1.0.0
```

`.github/workflows/release.yml` 会在 `v*` tag 推送后自动执行：

1. 校验 tag 与 `VERSION` 一致；
2. 运行 race 测试并构建 linux/amd64、linux/arm64 安装包与 source archive；
3. 校验 `SHA256SUMS`；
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

### 5.1 推荐：install.sh upgrade

```bash
# 解包新版本
tar -xzf certwarden-v1.2.4-linux-amd64.tar.gz
cd certwarden-v1.2.4-linux-amd64

# 自动预备份 -> 安装新二进制 -> 切换链接 -> restart -> verify 门禁
sudo deploy/install.sh upgrade \
  --binary bin/warden-server \
  --health-url https://warden.example.com/healthz
```

`--health-url` 可选；unit 无法常驻（例如没有 systemd 的 staging）时可加 `--skip-service-check`，但 `verify` 门禁仍会执行。升级前备份写入 `/var/backups/certwarden/pre-upgrade-<UTC>.tar.gz`。

### 5.2 同步 unit、配置和脚本

`upgrade` 只切换服务端二进制。发布包中的 systemd、备份/演练脚本、Caddy 片段或示例配置有变化时，再执行一次幂等安装：

```bash
sudo deploy/install.sh install \
  --domain warden.example.com \
  --binary bin/warden-server \
  --agent-binary bin/warden-agent
```

安装器不会覆盖已有 master key 和 `server.yaml`/`agent.yaml`；确需覆盖时用 `--force`（会先写 `.bak.<时间戳>`）。

### 5.3 升级后校验

```bash
sudo deploy/install.sh doctor
sudo warden-server verify \
  --data-dir /var/lib/certwarden \
  --master-key /etc/certwarden/master.key
```

版本指针：

```bash
cat /usr/local/lib/certwarden/warden-server.current
cat /usr/local/lib/certwarden/warden-server.previous
```

## 6. 回滚

```bash
# 回到上一个版本
sudo deploy/install.sh rollback

# 回到指定版本（版本文件名或版本号）
sudo deploy/install.sh rollback --to v1.2.3-<sha256前12位>
```

回滚只切换二进制并重启服务，不自动恢复数据库。若新版本已执行不兼容的 schema 迁移，必须用升级前备份做真实恢复：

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

恢复流程和归档安全校验见 [`DEPLOY.md`](DEPLOY.md) 第 4 章。回滚后仍应执行 `install.sh doctor` 与 `verify`。

## 7. 发布门禁与恢复演练

```bash
make check              # gofmt + vet + go test（含发布契约测试）
make cli-ux-smoke       # CLI 帮助、建议、错误提示、退出码、颜色与 JSON 输出
make install-test       # 安装器 staging 端到端
make product-drill      # 安装 + 签发/续期/备份/恢复全链路
make recovery-drill     # 一条命令重演 p3-recovery-drill
make p8-acceptance      # P8 验收：版本/演练/告警/发布包/staging 安装
make prometheus-check   # Prometheus 规则校验（本机无 promtool 时跳过）
```

> 完整、可签字、含证据记录的发布前门禁见根目录 [`RELEASE-CHECKLIST.md`](../RELEASE-CHECKLIST.md)。
> 本节的命令是其中的自动化部分。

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

- **备份格式**：恢复校验 manifest、校验和与路径重写；跨版本恢复前先用 `restore-drill` 验证。
- **数据库 schema**：升级可能迁移 schema。回滚二进制不会回退 schema，必要时按第 6 节恢复升级前备份。
- **master key**：不在发布包和备份包内，必须离线双份保管；丢失后所有私钥不可用。
- **代理/镜像**：交叉编译使用 `CGO_ENABLED=0`，不依赖目标机 libc；`modernc.org/sqlite` 为纯 Go 实现。
- **制品签名**：当前产物提供 SHA-256 校验；对外发布时建议在制品库层再加签名（cosign/minisign）并保留 `MANIFEST.json`。
- **不要把 `deploy/secrets/`、`server.yaml`、`agent.yaml`、`dist/` 提交到仓库**；发布脚本已剔除本地 secrets 和渲染配置。

## 9. 发布检查清单

完整、可签字的逐项门禁见根目录 [`RELEASE-CHECKLIST.md`](../RELEASE-CHECKLIST.md)。以下为摘要：

- [ ] `VERSION` 与 `CHANGELOG.md` 的版本段一致，CHANGELOG 已写清本次变更；
- [ ] `make check` 与 `make cli-ux-smoke` 通过（含 CLI 帮助、错误提示与 JSON 输出检查）；
- [ ] `make install-test`、`make product-drill`、`make recovery-drill`、`make p8-acceptance` 通过；
- [ ] `make prometheus-check` 通过（无 `promtool` 时至少跑 `go test ./deploy/prometheus`）；
- [ ] 工作树干净，`make release`（或显式 `VERSION=vX.Y.Z`）成功；
- [ ] `sha256sum -c SHA256SUMS` 通过，`MANIFEST.json` 的 commit/version 正确；
- [ ] 解包后 `VERSION`、`CHANGELOG.md`、两个二进制的 `version` 输出一致；
- [ ] 在 staging 用发布包执行 `install.sh install` 与 `install.sh doctor`；
- [ ] 用发布包执行一次 `install.sh upgrade` 和 `install.sh rollback`；
- [ ] 按 [`DEPLOY.md` §7](DEPLOY.md#7-端到端上线验收演练p8-检查单) 完成上线验收记录表；
- [ ] 按 [`RELEASE-CHECKLIST.md`](../RELEASE-CHECKLIST.md) 完成安全、可观测性、回滚准备与签字；
- [ ] 归档发布说明，记录已知限制（dashboard 发布与真实公网 DNS 验收待完成；ACME 调度已接线）。
