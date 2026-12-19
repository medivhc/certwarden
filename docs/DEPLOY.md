# certwarden 部署与运维手册

> 适用形态：**单 VPS `warden-server` + 全网只出站 `warden-agent`**，Linux + systemd，Go 单二进制。
> 对应设计：`docs/DESIGN.md` §4（服务端）、§5.7（备份恢复）、§7（agent）、§8（看板）。
>
> 本文使用 `warden.example.com`、`/var/lib/certwarden` 作为占位值，部署时按实际环境替换。
> **不要把公网 IP 写死进配置**；公网入口优先走 Nexus/内网，DNS 记录再指向可用入口。
>
> 第一次接触 certwarden？先按 [`QUICKSTART.md`](QUICKSTART.md) 在 `/tmp` 跑通 5 分钟本地
> 全链路，再回到本文做生产部署；常见问题见 [`FAQ.md`](FAQ.md)。
> Windows 服务、Android/Termux 与弱网退避见 [`PLATFORMS.md`](PLATFORMS.md)。

## 0. 实现状态与文档边界

当前仓库已经落地的运维命令：

| 命令 | 状态 | 说明 |
|---|---|---|
| `warden-server migrate` | 已实现 | 创建/升级 SQLite schema |
| `warden-server backup` | 已实现 | 一致性快照 + 证书/ACME/token 文件 + 校验清单 |
| `warden-server restore` | 已实现 | 真实恢复并自动执行完整性校验 |
| `warden-server restore-drill` | 已实现 | 恢复到临时目录并验证证书可用；自动临时目录结束后清理 |
| `warden-server verify` | 已实现 | 校验 DB、证书文件、私钥解密、SAN、链、有效期 |
| `warden-server doctor` | 已实现 | 安装后自检：权限、master key、DB/证书、配置、备份时效、磁盘 |
| `warden-server drill` | 已实现 | 离线全链路演练：签发 → 续期 → 备份 → 恢复 → 校验 |
| `warden-server alert-test` | 已实现 | 同步发送一条合成告警，验证 webhook 鉴权/网络/格式 |
| `warden-server version` | 已实现 | 打印构建版本（`-ldflags -X main.version`） |
| `warden-server help` | 已实现 | 打印命令列表；`-h`/`--help` 退出码 0 |
| `warden-server serve` | 已实现 | agent 注册/分发 API + 本地 admin Unix socket；配置 `acme.cas` 后同时运行订单 worker 与续期调度 |
| `warden-agent version/help` | 已实现 | 打印 agent 版本/命令列表 |
| `warden-agent run/once/enroll/doctor/status/sync` | 已实现 | 注册、同步、原子安装、状态与预检 |

因此本文第 2～4 章描述的是**目标部署形态**：分发面（注册、令牌刷新、证书拉取、报告、续期请求）与
节点 agent 已可用；配置 `acme.cas` 后，`serve` 会在启动时注册 ACME 账户并运行订单与续期 worker，
dashboard 静态页发布、告警生命周期与 telemetry 投影均已接线。第 5～7 章的备份、恢复、恢复演练、
全链路 drill、版本化发布、续期失败告警和 P8 端到端验收检查单是**当前已经可以执行**的部分。任何
“契约示例”命令都应在 staging 环境先验证，再用于生产。

版本化产物与升级/回滚的完整说明见 [`RELEASE.md`](RELEASE.md)，一页式 on-call 速查见 [`RUNBOOK.md`](RUNBOOK.md)。

---

## 1. 前置条件

### 1.1 服务端 VPS

- Linux x86_64/arm64，2 vCPU / 2 GB RAM / 20 GB 磁盘起步；证书数量和日志量增长后按需扩容。
- 一个可解析的域名（如 `warden.example.com`），以及 DNS provider 的 API 凭据。
- 仅开放 SSH 和 443；管理面（8443、admin socket）只允许本机或 Nexus 内网访问。
- 时间同步（chrony/systemd-timesyncd）必须正常，ACME、token 和证书有效期都依赖准确时间。
- 磁盘建议启用 LUKS 或云盘加密；备份归档必须再加密后异地保存。
- 证书规模、续期吞吐与磁盘 fsync 对容量的影响见 [`benchmarks.md`](benchmarks.md)；
  50k 证书以内通常单实例足够，超过 100k 建议分片。巡检、告警与升级前检查单见
  [`RUNBOOK.md` §7](RUNBOOK.md#7-容量与规模)。

### 1.2 节点 agent

- Linux + systemd；需要写证书目录和重载 nginx/caddy 的权限（通常 root）。
- 只需出站 HTTPS 到 `warden.example.com:443`，不需要开放入站端口。
- 节点本地保留上一版证书；服务端不可达时继续使用现有证书。

### 1.3 构建

```bash
# 在开发机或 VPS 上构建（仓库自带 Makefile）
git clone https://github.com/medivhc/certwarden.git
cd certwarden
make check          # gofmt + vet + go test
make build          # 输出 bin/warden-server、bin/warden-agent
make install-test   # 安装器 staging 端到端（无需 root）
make product-drill  # 一键部署 + 签发/续期/备份/恢复全链路演练
make deploy-check   # 安装器 + drill + Prometheus 规则完整门禁
make recovery-drill # 一条命令重演恢复演练
make release         # 版本化产物 + SHA256SUMS + MANIFEST（版本取自 VERSION）
make release-verify  # 校验 dist/：校验和、MANIFEST、包内容、二进制版本
make p8-acceptance   # P8 验收：版本/演练/告警/发布包/staging 安装
# 需要临时覆盖版本时：make release VERSION=v1.2.3
# 或直接：
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=local" -o bin/warden-server ./cmd/warden-server
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=local" -o bin/warden-agent  ./cmd/warden-agent
```

容器镜像：

```bash
docker build --build-arg VERSION=dev -t certwarden:dev .
docker run --rm certwarden:dev version
```

---

## 2. 服务端部署

### 2.0 一键安装（推荐）

`deploy/install.sh` 把用户、目录权限、master key、示例配置、版本化二进制、systemd 单元、备份/演练脚本、Caddy 反代片段和 schema 初始化一次完成：

```bash
git clone https://github.com/medivhc/certwarden.git
cd certwarden
make check build

# 安装 + 配置 Caddy 站点 + 启动
sudo deploy/install.sh install \
  --domain warden.example.com \
  --binary bin/warden-server

# 安装后自检
sudo deploy/install.sh doctor
```

常用变体：

```bash
# 先只落盘、不启动，便于人工审阅配置
sudo deploy/install.sh install --domain warden.example.com --no-start

# 同时安装节点 agent（同一台机器或镜像构建场景）
sudo deploy/install.sh install --domain warden.example.com \
  --binary bin/warden-server --agent-binary bin/warden-agent

# 不使用 Caddy（已有 nginx/其他反代）
sudo deploy/install.sh install --domain warden.example.com --no-caddy

# 覆盖已存在的 server.yaml（会先备份为 .bak.<时间戳>）
sudo deploy/install.sh install --domain warden.example.com --force

# 预演：只打印动作；或把文件布局落到临时根目录
sudo deploy/install.sh install --domain warden.example.com --dry-run
CERTWARDEN_ROOT=/tmp/stage deploy/install.sh install --domain test.example.com --no-start
```

安装器行为：

| 项目 | 默认值 / 行为 |
|---|---|
| 服务账户 | 创建 `certwarden` system 用户/组 |
| `/etc/certwarden` | `0750 root:certwarden` |
| `server.yaml` | 从 `deploy/examples/server.yaml` 渲染；Caddy 模式监听 `127.0.0.1:8443`；已存在则保留（`--force` 覆盖并备份） |
| master key | 仅在缺失时生成；已存在则保留并强制 `0600` |
| 数据目录 | `/var/lib/certwarden` `0750 certwarden:certwarden`，随后执行 `migrate` |
| 二进制 | `/usr/local/lib/certwarden/versions/` 下按版本+校验和保存，`/usr/local/bin` 为相对符号链接 |
| 回滚记录 | `warden-server.current` / `.previous` 指针文件 |
| systemd | 安装服务端、备份、恢复演练、生命周期演练的 unit/timer 并 enable/start（`--no-start` 只 enable） |
| 备份/演练 | 脚本安装到 `/usr/local/sbin`，env 模板渲染到 `/etc/certwarden/*.env`（不覆盖已有） |
| Caddy | 渲染 `/etc/caddy/certwarden.caddy`，幂等追加 `import` 到 Caddyfile，`caddy validate` 通过才保留 |
| 自检 | `deploy/install.sh doctor` 结合 `warden-server doctor` |

> 安装器不会覆盖已有 master key 和配置；`--force` 只影响 `server.yaml`/`agent.yaml`，并会先写 `.bak.<时间戳>`。务必离线备份 master key。

### 2.1 用户与目录

> 使用 `deploy/install.sh install` 时本节命令已由安装器执行，以下内容用于审阅或手工部署。

```bash
sudo useradd --system --home /var/lib/certwarden --shell /usr/sbin/nologin certwarden
sudo install -d -m 0750 -o certwarden -g certwarden /var/lib/certwarden
sudo install -d -m 0750 -o root       -g certwarden /etc/certwarden
sudo install -d -m 0700 -o root       -g root       /etc/certwarden/secrets
sudo install -d -m 0700 -o certwarden -g certwarden /var/backups/certwarden-staging
```

数据目录布局：

```text
/var/lib/certwarden/
├── certwarden.db                    # SQLite（WAL 模式）
├── certs/
│   └── cert_<id>/<version>/
│       ├── cert.pem                 # 叶子证书
│       ├── chain.pem                # 中间链（可能为空）
│       ├── fullchain.pem            # leaf + chain
│       └── privkey.pem.enc          # AES-256-GCM 信封，CW1.<kid>.<nonce>.<ct>
├── acme/<ca>/<account>/             # ACME 账号材料
└── token-signing/<kid>.key          # 访问 token 签名密钥
```

master key 不在数据目录：默认 `/etc/certwarden/master.key`，`0600 root:root`，单独离线保管，绝不进备份。

### 2.2 安装二进制

```bash
sudo install -m 0755 -o root -g root /tmp/warden-server /usr/local/bin/warden-server
sudo install -m 0755 -o root -g root /tmp/warden-agent  /usr/local/bin/warden-agent
```

推荐直接用 `deploy/install.sh upgrade`（版本目录 + 符号链接 + 自动回滚），见 §6.5。手工方式仍是先 `install` 到临时名，再 `mv` 原子替换。

### 2.3 生成并保管 master key

> `deploy/install.sh` 在 key 缺失时会生成一份 base64 master key，权限 `0600 root:root`；已存在时不会覆盖。生产环境仍应使用离线生成的密钥并妥善备份。

master key 是 32 字节 AES-256 密钥，可用两种文件形式：

- 32 字节原始二进制；
- 32 字节的 base64 文本（推荐，便于抄录/校验）。

```bash
# 生成一份 base64 文本密钥（默认 key id 为 v1）
sudo sh -c 'head -c 32 /dev/urandom | base64 > /etc/certwarden/master.key'
sudo chmod 0600 /etc/certwarden/master.key

# 记录校验值，离线保存两份（不同介质/不同地点）
sha256sum /etc/certwarden/master.key
```

要求：

1. **master key 不进备份包**，必须单独离线备份；
2. 至少两份离线副本，存放在不同介质/地点；
3. 恢复演练必须使用真实的离线 master key，否则无法证明私钥可用；
4. master key 丢失 = 全部历史私钥不可恢复，只能全部重签。

### 2.4 服务端配置

`/etc/certwarden/server.yaml`（目标形态）：

```yaml
listen: "127.0.0.1:8443"
public_url: "https://warden.example.com"
data_dir: "/var/lib/certwarden"
admin_socket: "/run/certwarden/admin.sock"

tls:
  cert_file: "/etc/certwarden/tls/server.crt"
  key_file: "/etc/certwarden/tls/server.key"
  min_version: "1.3"

acme:
  email: "ops@example.com"
  challenge: "dns-01"             # dns-01 | http-01
  key_type: "ecdsa-p256"
  accept_tos: true
  http01_interface: "0.0.0.0"     # http-01 临时监听；容器内不要用 loopback
  http01_port: "80"
  dns_propagation_timeout: "120s"
  dns_propagation_interval: "2s"
  ca_file: ""                     # 私有/测试 CA 的 PEM；公共 CA 留空。设置后会自动追加系统根，公网+内部双通道可共存
  default_ca: "letsencrypt"       # 未指定账户时使用的 CA；默认 cas[0]
  cas:
    - name: "letsencrypt"
      directory_url: "https://acme-v02.api.letsencrypt.org/directory"
    - name: "zerossl"
      directory_url: "https://acme.zerossl.com/v2/DV90"
      eab_kid: "kid-from-zerossl"
      eab_hmac_file: "/etc/certwarden/secrets/zerossl-eab.hmac"
    - name: "internal"
      directory_url: "https://ca.internal.example.com/acme/directory"
  # 同一 CA 内的瞬时错误重试（bad nonce、5xx、网络故障）。
  retry:
    max_attempts: 3
    initial_backoff: "2s"
    max_backoff: "30s"
    multiplier: 2
    jitter: 0.2
  # 失败切换：按顺序尝试 fallback_cas。同一 CA 连续失败 failure_threshold 次后
  # 在 cooldown 内跳过，续期继续走备用通道。
  failover:
    fallback_cas: ["internal"]
    failure_threshold: 3
    cooldown: "5m"

dns:
  default_provider: "cloudflare"  # dns-01 需要可无人值守写 TXT 的 provider
  providers:
    manual:
      type: "manual"
      timeout: "24h"
    cloudflare:
      type: "cloudflare"
      zone: "example.com"
      credentials_file: "/etc/certwarden/secrets/cloudflare.env"
    rfc2136:
      type: "rfc2136"              # 自建 BIND/PowerDNS，TSIG 动态更新
      zone: "example.com"
      credentials_file: "/etc/certwarden/secrets/rfc2136.json"
      timeout: "15s"
    hook:
      type: "exec"                # present/cleanup 命令，见 dns-hook.json
      credentials_file: "/etc/certwarden/secrets/dns-hook.json"
      timeout: "30s"

renewal:
  before: "720h"                  # 30d
  check_interval: "5m"
  retry_backoff: ["15m", "1h", "6h", "24h"]
  concurrency: 8                  # 单轮最多 8 条并发续期（1–64）
  ari: true

distribution:
  token_ttl: "15m"
  refresh_ttl: "720h"
  enroll_ttl: "24h"
  encrypt_bundles: true            # 只支持 true；省略等同 true，false 会被拒绝
  request_signature_skew: "120s"

dashboard:
  enabled: true
  refresh_interval: "60s"
  thresholds: { warning: "720h", critical: "168h" }
  publish:
    mode: "nexus-page-dir"
    dir: "/srv/nexus/certwarden-dashboard"
    anchor: "certwarden"

# 续期失败告警；留空 webhook_url 即关闭
alerts:
  webhook_url: ""                 # 例如 https://ntfy.example.com/certwarden
  min_interval: "1h"
  timeout: "10s"
  max_retries: 3
  queue_size: 128
  headers: {}
```

续期并发：`renewal.concurrency` 控制单轮 `ProcessDue` 最多同时执行的续期数，默认 8，
取值 1–64。并发用于重叠落盘 fsync 与 CA 往返；调高前先确认 CA 配额、DNS 传播时间
和磁盘 fsync p99，`1` 可恢复逐条串行。基准对比见
[`benchmarks.md`](benchmarks.md#p23-并发与落盘调优复测)。

ACME 多 CA 与降级：

- `acme.cas` 中的每个 CA 启动时都会注册独立账户；订单/续期按账户的 CA 签发，`default_ca` 只影响未指定账户的请求。
- `acme.retry` 只重试同一 CA 的瞬时错误（bad nonce、5xx、网络抖动），不会重试速率限制、标识符被拒或授权失败。
- `acme.failover.fallback_cas` 构成第二发行通道。主 CA 的瞬时/服务端错误会按顺序切换；策略类错误（域名不允许、授权失败）不会切换，避免在错误的 CA 上重复失败。
- 同一 CA 连续失败达到 `failure_threshold` 后进入 `cooldown`，期间直接使用备用 CA；冷却结束后放行一次半开探测。
- 指标：`certwarden_acme_attempts_total{ca,result}` 与 `certwarden_acme_fallbacks_total{from,to}`；日志中的 `acme.issue.done` 会记录最终使用的 `ca`。
- 内部 CA 场景把其根证书放进 `ca_file`；服务端会自动追加系统根，因此公网与内部 CA 可以在同一实例共存。

权限：

```bash
sudo chown root:certwarden /etc/certwarden/server.yaml
sudo chmod 0640 /etc/certwarden/server.yaml
```

密钥和凭据只通过文件或 systemd `LoadCredential` 注入；配置文件本身不要写明文 token、DNS key、EAB HMAC。
`cloudflare` 的凭据文件使用 `CF_API_TOKEN=...`；`acmedns` 使用客户端导出的 JSON；
`exec` 使用 `{"present":[...],"cleanup":[...],"timeout":"30s"}`，命令末尾会追加 FQDN 与 TXT 值；
`rfc2136` 使用 JSON：

```json
{
  "nameserver": "127.0.0.1:53",
  "tsig_key_name": "certwarden.",
  "tsig_secret": "base64-tsig-secret",
  "tsig_algorithm": "hmac-sha256",
  "ttl": 60
}
```

`zone` 必须写在 `dns.providers.<name>.zone`（`rfc2136` 只允许在该 zone 内增删 TXT）；
`nameserver` 省略端口时默认 53，TSIG key 与 secret 必填（算法支持
`hmac-sha1`/`224`/`256`/`384`/`512`，默认 `hmac-sha256`）。`tsig_secret` 按 base64 解码后交给
miekg/dns 签名；`ttl` 默认 60 秒。服务器返回非 `NOERROR`（例如 `NOTAUTH`/`REFUSED`）时
`Present`/`CleanUp` 会返回带 `nameserver` 与响应码的错误，便于直接定位 key 或 ACL 问题。
`manual` provider 仅用于人工介入场景，自动续期应使用 `exec`、Cloudflare、RFC 2136 或 acme-dns。

### 2.5 初始化数据库

```bash
sudo -u certwarden /usr/local/bin/warden-server migrate \
  --data-dir /var/lib/certwarden
```

确认：

```bash
sudo -u certwarden sqlite3 /var/lib/certwarden/certwarden.db \
  'select version, applied_at from schema_migrations order by version;'
```

### 2.6 systemd 单元

仓库已提供可直接安装的单元文件：`deploy/systemd/certwarden-server.service`、`certwarden-agent.service`、`certwarden-backup.{service,timer}`、`certwarden-restore-drill.{service,timer}`、`certwarden-drill.{service,timer}`。`deploy/install.sh install` 会自动安装并 enable；下面给出服务端单元的核心内容，便于审阅：

`/etc/systemd/system/certwarden-server.service`：

```ini
[Unit]
Description=certwarden server
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=certwarden
Group=certwarden
UMask=0077
ExecStart=/usr/local/bin/warden-server serve --config /etc/certwarden/server.yaml
Restart=on-failure
RestartSec=5s
TimeoutStopSec=30s

# 最小权限
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ProtectHome=true
ReadWritePaths=/var/lib/certwarden
StateDirectory=certwarden
RuntimeDirectory=certwarden
RuntimeDirectoryMode=0750

# master key 单独注入，避免配置文件引用
LoadCredential=master-key:/etc/certwarden/master.key
Environment=CERTWARDEN_MASTER_KEY_FILE=/run/credentials/certwarden-server.service/master-key

[Install]
WantedBy=multi-user.target
```

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now certwarden-server
sudo systemctl status certwarden-server --no-pager
```

### 2.7 TLS 反代

推荐 Caddy 自动证书，或 nginx + certbot 前置。只反代到 `127.0.0.1:8443`，不要直接暴露 8443。

`deploy/install.sh install --domain warden.example.com` 会渲染仓库内 [`deploy/caddy/certwarden.caddy`](../deploy/caddy/certwarden.caddy) 到 `/etc/caddy/certwarden.caddy`，并幂等地向 `/etc/caddy/Caddyfile` 追加 `import`；校验失败会恢复原 Caddyfile。手工方式见下面的示例。

Caddy 示例：

```caddyfile
warden.example.com {
    encode zstd gzip
    reverse_proxy 127.0.0.1:8443
    header {
        Strict-Transport-Security "max-age=31536000; includeSubDomains"
        X-Content-Type-Options "nosniff"
        X-Frame-Options "DENY"
    }
}
```

nginx 示例（片段）：

```nginx
server {
    listen 443 ssl http2;
    server_name warden.example.com;

    ssl_certificate     /etc/letsencrypt/live/warden.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/warden.example.com/privkey.pem;
    ssl_protocols TLSv1.2 TLSv1.3;

    add_header Strict-Transport-Security "max-age=31536000; includeSubDomains" always;
    add_header X-Content-Type-Options nosniff always;

    location / {
        proxy_pass http://127.0.0.1:8443;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto https;
    }
}
```

### 2.8 防火墙与 SSH

```bash
sudo ufw default deny incoming
sudo ufw default allow outgoing
sudo ufw allow 22/tcp
sudo ufw allow 443/tcp
sudo ufw enable
```

- 8443、admin socket、SQLite 文件均不对公网开放；
- SSH 只允许密钥登录，禁用 root 密码登录；
- 若使用 Nexus，优先只允许 Nexus 网段访问 443，公网入口按需保留。

### 2.9 容器化部署（Docker Compose）

仓库提供多角色镜像和 `deploy/docker/compose.yaml`：

```bash
# 1) 准备配置和 master key
install -d -m 0700 deploy/secrets
head -c 32 /dev/urandom | base64 > deploy/secrets/master.key
chmod 0600 deploy/secrets/master.key
cp deploy/examples/server.yaml deploy/server.yaml
$EDITOR deploy/server.yaml

# 2) 启动服务端（只发布到宿主机 127.0.0.1:8443）
cd deploy/docker
docker compose up -d --build server
docker compose logs -f server
```

要点：

- 镜像内以 UID/GID `10001` 运行，默认 `read_only`、`cap_drop: ALL`、`no-new-privileges`；
- master key 通过 Docker secret 挂载到 `/run/secrets/master_key`，环境变量 `CERTWARDEN_MASTER_KEY_FILE` 指向它；
- 配置以只读 bind mount 挂到 `/etc/certwarden/server.yaml`；
- 数据目录是命名卷 `certwarden-data`，备份目录是 `certwarden-backups`；
- 容器内监听 `0.0.0.0:8443`，宿主机仍应只让 Caddy/nginx 访问 `127.0.0.1:8443`；
- agent profile 仅适合测试或无宿主机 reload hook 的场景；生产 agent 通常直接跑在节点 systemd 上。

容器内执行运维命令：

```bash
cd deploy/docker
docker compose exec server warden-server version
docker compose exec server warden-server verify \
  --data-dir /var/lib/certwarden --master-key /run/secrets/master_key
docker compose exec server warden-server restore-drill \
  --backup /var/backups/certwarden/xxx.tar.gz \
  --master-key /run/secrets/master_key --json
```

注意：bind mount 的宿主机目录需要 `chown 10001:10001`；命名卷首次创建时会继承镜像目录属主，通常无需手工处理。

### 2.10 安装后自检（doctor）

两层自检都返回非零退出码，可直接放进 CI 或上线检查单：

```bash
# 资产层：目录/权限、unit、脚本、Caddy 导入、磁盘、版本指针
sudo deploy/install.sh doctor

# 数据层：master key、DB 完整性/schema、每张证书的私钥/链/SAN/有效期、备份时效
sudo warden-server doctor \
  --data-dir /var/lib/certwarden \
  --master-key /etc/certwarden/master.key \
  --config /etc/certwarden/server.yaml \
  --backup-dir /var/backups/certwarden

# 机器可读
sudo warden-server doctor --data-dir /var/lib/certwarden \
  --master-key /etc/certwarden/master.key --json
```

检查项与预期：

| 检查 | FAIL 条件 | WARN 示例 |
|---|---|---|
| 目录权限 | 数据/配置目录缺失、world-writable | 备份目录不存在、组可写 |
| master key | 缺失、无法解析 | 权限非 `0600` |
| 数据库/恢复校验 | DB 缺失、integrity 失败、schema 不支持、证书/私钥不匹配、证书过期 | 尚无证书、无 token 签名密钥 |
| 配置 | 指定了 `--config` 但不可读、内嵌私钥材料 | 未设置 `public_url`、未配置 `webhook_url` |
| 备份 | — | 目录无归档或最新归档超过 48h |
| 磁盘 | 可用空间 < 512 MiB | 可用空间 < 2 GiB |

`deploy/install.sh doctor` 在不使用 `CERTWARDEN_ROOT` 时会额外检查 unit 是否 enable、服务是否 active、Caddy 配置是否可校验。切换 staging 根目录或 CI 中可跳过 systemd 检查。

---

## 3. 备份

### 3.1 手工备份

```bash
STAMP=$(date -u +%Y%m%dT%H%M%SZ)
sudo -u certwarden /usr/local/bin/warden-server backup \
  --data-dir /var/lib/certwarden \
  --out "/var/backups/certwarden-staging/certwarden-$STAMP.tar.gz"

sudo install -m 0600 -o root -g root \
  "/var/backups/certwarden-staging/certwarden-$STAMP.tar.gz" \
  /var/backups/certwarden/
sudo rm -f "/var/backups/certwarden-staging/certwarden-$STAMP.tar.gz"
```

备份包内容：

```text
snapshot.db        # VACUUM INTO 生成的一致性快照
manifest.json      # 格式、时间、schema、源 data_dir、逐文件 SHA-256
certs/...          # 证书版本和加密私钥
acme/...           # ACME 账号材料
token-signing/...  # token 签名密钥
```

明确不包含：

- `master.key`；
- 在线 `certwarden.db` 本身（用快照替代）；
- 看板产物（可再生）；
- 任何明文私钥或 DNS 凭据。

### 3.2 归档加密与异地

备份包本身不含 master key，但仍包含大量敏感材料，必须再加密：

```bash
age -r age1... \
  -o "/var/backups/certwarden/certwarden-$STAMP.tar.gz.age" \
  "/var/backups/certwarden/certwarden-$STAMP.tar.gz"
```

保留策略建议：

- 每日一份，保留 14 天；
- 每周一份，保留 8 周；
- 每月一份，保留 12 个月；
- 至少一份在异地/对象存储，使用独立凭据和 SSE；
- 定期用 `age -d` 抽查归档可解密，但抽查环境必须隔离。

### 3.3 systemd timer 与仓库脚本

仓库已提供生产脚本和单元文件，避免把大段 shell 粘到 `/etc`：

```bash
sudo install -m 0750 -o root -g root deploy/scripts/certwarden-backup.sh /usr/local/sbin/
sudo install -m 0750 -o root -g root deploy/scripts/certwarden-restore-drill.sh /usr/local/sbin/
sudo install -m 0600 deploy/examples/backup.env.example /etc/certwarden/backup.env
sudo install -m 0644 deploy/systemd/certwarden-backup.service /etc/systemd/system/
sudo install -m 0644 deploy/systemd/certwarden-backup.timer   /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now certwarden-backup.timer
systemctl list-timers certwarden-backup.timer
```

脚本行为：

- 使用 `flock` 防止备份重叠；
- 先写 staging，再 `age` 加密到备份目录；
- 未配置 `AGE_RECIPIENT_FILE` 且未显式 `ALLOW_UNENCRYPTED=1` 时**拒绝**落盘；
- 按 `RETENTION_DAYS` 清理旧归档；
- 失败时退出非零，可接 systemd `OnFailure=` 或外部监控。

环境变量模板见 `deploy/examples/backup.env.example`。

### 3.4 每周生命周期演练

`certwarden-drill.timer` 每周日 05:37 UTC 运行一次已安装二进制的离线 drill，覆盖签发、
续期、备份、恢复和私钥校验。它使用临时本地 CA 与隔离目录，不读取生产数据：

```bash
systemctl list-timers certwarden-drill.timer
journalctl -u certwarden-drill.service -n 100 --no-pager
```

环境变量在 `/etc/certwarden/drill.env`（模板
`deploy/examples/drill.env.example`）。`RETENTION_RUNS` 默认保留最近 8 份成功报告和
运行目录；失败时保留现场并以非零退出。把 `OnFailure=` 接到告警通道，或监控最新
`drill-*.json` 的时间和 `ok` 字段。详细产物说明见 [`drill.md`](drill.md) §10。

---

## 4. 恢复与恢复演练

恢复能力不是“有备份文件”就算完成，必须能证明恢复后的证书**可解密、可匹配、可继续使用**。本仓库把这件事拆成两条命令：

- `restore-drill`：恢复到临时目录，验证后自动清理，适合定时演练；
- `restore`：恢复到真实数据目录，默认在恢复后立即验证，适合灾难恢复。

### 4.1 恢复演练（推荐每季度 + 每次升级后）

```bash
sudo /usr/local/bin/warden-server restore-drill \
  --backup /var/backups/certwarden/certwarden-20261212T031700Z.tar.gz \
  --master-key /etc/certwarden/master.key \
  --json >/var/backups/certwarden/drill-$(date -u +%Y%m%dT%H%M%SZ).json
```

默认行为：

1. 在系统临时目录创建 `certwarden-drill-*`；
2. 安全解包归档，拒绝绝对路径、`..`、链接、设备文件、重复条目和超大展开；
3. 校验 `manifest.json` 中每个文件的 SHA-256，拒绝清单外文件；
4. 把 `snapshot.db` 激活为 `certwarden.db`；
5. 若 `manifest.data_dir` 与临时目录不同，重写数据库中的绝对路径；
6. 打开 SQLite，执行 `PRAGMA integrity_check` 和 `PRAGMA foreign_key_check`；
7. 对每个逻辑证书的 current version 做完整校验；
8. 校验 `token-signing/*.key` 可加载；
9. 输出 JSON 报告；任何证书不可用则退出非零；
10. 未指定 `--keep` 时删除临时目录。

关键参数：

| 参数 | 作用 |
|---|---|
| `--backup` | 必需，`.tar.gz` 备份路径 |
| `--master-key` | 完整演练必需；用于解密 `privkey.pem.enc` 并证明与叶子证书匹配 |
| `--work-dir` | 指定空目录而不是系统临时目录；该目录由操作者拥有，命令不会自动删除 |
| `--keep` | 保留自动创建的临时恢复目录，便于人工检查 |
| `--allow-expired` | 允许已过期/未生效证书，仅降级为 warning；用于历史归档演练 |
| `--skip-key-check` | 跳过私钥解密，只做结构校验；**降级演练**，不能证明私钥可用 |
| `--json` | 机器可读报告，便于定时任务和告警 |
| `--max-bytes` | 限制解压后总大小，默认 2 GiB |

退出码：`0` = 全部通过；非 `0` = 恢复失败或验证失败。定时任务应当把非零视为告警。

### 4.2 验证项清单

`restore-drill` / `verify` 会对每个 current version 检查：

- 数据库页结构完整、无外键违规；
- schema 版本存在且受支持；
- `cert.pem`、`chain.pem`、`fullchain.pem`、`privkey.pem.enc` 存在；
- 叶子证书 SHA-256 指纹与数据库 `fingerprint_sha256` 一致；
- 逻辑证书指纹与版本指纹一致；
- 序列号与数据库记录一致；
- SAN 与数据库中的证书名称集合一致；
- 公钥算法/曲线与配置的 key type 一致（ECDSA P-256、RSA-2048、RSA-4096）；
- `fullchain.pem` 以叶子证书开头，相邻证书签名可验证；
- `chain.pem` 与 `fullchain.pem` 去掉叶子后的内容一致；
- 使用 master key 解密 `privkey.pem.enc`，并验证私钥公钥半部与叶子证书完全匹配；
- 证书当前在有效期内（`--allow-expired` 可降级）；
- token 签名密钥可解析。

JSON 报告示例：

```json
{
  "ok": true,
  "dir": "/tmp/certwarden-drill-123456",
  "database_path": "/tmp/certwarden-drill-123456/certwarden.db",
  "schema_version": 1,
  "certificates": [
    {
      "id": "cert_0123456789abcdefghij",
      "primary_domain": "example.com",
      "version": 3,
      "fingerprint_sha256": "…",
      "not_after": "2027-03-01T00:00:00Z",
      "days_left": 79,
      "status": "ok"
    }
  ],
  "signing_keys": 1
}
```

### 4.3 定时演练

仓库脚本 `deploy/scripts/certwarden-restore-drill.sh` 会自动选择最新归档、执行 `restore-drill --json`、原子写入报告，并在 `"ok"` 不为 true 时退出非零：

```bash
sudo install -m 0750 -o root -g root deploy/scripts/certwarden-restore-drill.sh /usr/local/sbin/
sudo install -m 0600 deploy/examples/restore-drill.env.example /etc/certwarden/restore-drill.env
sudo install -m 0644 deploy/systemd/certwarden-restore-drill.service /etc/systemd/system/
sudo install -m 0644 deploy/systemd/certwarden-restore-drill.timer   /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now certwarden-restore-drill.timer
```

如果备份目录只有 `*.tar.gz.age`，在 `restore-drill.env` 中设置 `AGE_IDENTITY_FILE`，脚本会先解密到 staging，演练完成后删除明文。

环境变量模板见 `deploy/examples/restore-drill.env.example`。把 systemd 的 `OnFailure=` 接到告警通道，或让监控系统检查 `drills/` 最新报告时间与 `ok` 字段。

### 4.4 真实灾难恢复

前提：服务已停止；备份包和 master key 都已确认可用；旧数据目录先保留，不要直接删除。

```bash
# 1) 停止服务
sudo systemctl stop certwarden-server

# 2) 把旧数据目录整体移走（保留现场）
sudo mv /var/lib/certwarden /var/lib/certwarden.before-restore-$(date -u +%Y%m%dT%H%M%SZ)

# 3) 恢复到一个全新目录
sudo install -d -m 0750 -o certwarden -g certwarden /var/lib/certwarden
sudo /usr/local/bin/warden-server restore \
  --backup /var/backups/certwarden/certwarden-20261212T031700Z.tar.gz \
  --data-dir /var/lib/certwarden \
  --master-key /etc/certwarden/master.key

# 4) 单跑一次严格校验
sudo /usr/local/bin/warden-server verify \
  --data-dir /var/lib/certwarden \
  --master-key /etc/certwarden/master.key

# 5) 修正属主（restore 以 root/你的身份创建文件时）
sudo chown -R certwarden:certwarden /var/lib/certwarden
sudo chmod 0600 /var/lib/certwarden/certwarden.db

# 6) 启动并观察
sudo systemctl start certwarden-server
sudo systemctl status certwarden-server --no-pager
curl -fsS https://warden.example.com/readyz
```

说明：

- `restore` 默认会覆盖目标目录中的 `certwarden.db` / `snapshot.db` 需要 `--force`；全新目录不需要。
- 如果恢复到与备份源不同的目录，工具会依据 `manifest.data_dir` 重写数据库中的绝对路径；旧备份没有 `data_dir` 时会给出 warning，并回退到标准 `certs/<certID>/<version>/` 布局。
- `--skip-path-rewrite` 只用于诊断，生产恢复不要使用。
- 恢复后 `certwarden.db` 的权限必须是 `0600`，目录 `0750`，属主为服务用户。
- master key 不要从备份包中找；它本来就不在包内。

### 4.5 原地恢复（不推荐，除非空间不足）

```bash
sudo systemctl stop certwarden-server
sudo /usr/local/bin/warden-server restore \
  --backup /path/to/backup.tar.gz \
  --data-dir /var/lib/certwarden \
  --master-key /etc/certwarden/master.key \
  --force
sudo chown -R certwarden:certwarden /var/lib/certwarden
sudo systemctl start certwarden-server
```

`--force` 会保留目标目录中不在备份里的本地文件（例如 `master.key`），但会覆盖备份中存在的同名文件。旧数据库不会在解包前删除：只有新归档解包并通过 manifest 校验后，旧 `certwarden.db` 才会被改名为 `certwarden.db.pre-restore-<UTC 时间戳>` 保留，随后新快照才激活；归档损坏时旧数据库保持原样。恢复前仍建议先做一次目录级快照。

### 4.6 恢复失败排查

| 现象 | 可能原因 | 处理 |
|---|---|---|
| `checksum mismatch` | 归档损坏、下载截断、磁盘错误 | 换一份备份；检查归档 SHA-256 和存储介质 |
| `unexpected archive entry` | 归档含清单外文件，或版本不匹配 | 不要强行恢复；用原始备份重新下载/校验 |
| `unsafe archive path` / symlink 拒绝 | 恶意或损坏归档 | 拒绝该归档；检查备份来源和写入权限 |
| `decrypt private key` 失败 | master key 错误、key id 不匹配、归档损坏 | 用离线校验值核对 master key；尝试另一份离线副本 |
| `private key does not match leaf certificate` | 文件与数据库版本错配 | 停止恢复，保留现场；检查备份生成时间和版本 |
| `certificate expired` | 备份太旧或归档是历史快照 | 生产恢复必须换新备份；历史演练可用 `--allow-expired` |
| `database integrity` 失败 | SQLite 快照损坏 | 换备份；检查磁盘和快照流程 |
| `manifest has no source data directory` warning | 旧版本备份 | 标准布局可继续；自定义布局需恢复到原路径或手工核对 |
| `token-signing directory contains no keys` | 备份不完整 | 检查备份范围；token 会失效，需重新签发 |

---

## 5. 续期失败告警

> 到期分级规则、SMTP 渠道和完整配置参考见 [`alerting.md`](alerting.md)。本章保留 Webhook 的部署与排查要点。

### 5.1 配置

```yaml
alerts:
  webhook_url: "https://ntfy.example.com/certwarden"
  min_interval: "1h"
  timeout: "10s"
  max_retries: 3
  queue_size: 128
  headers:
    Authorization: "Bearer <topic-token>"
```

字段：

| 字段 | 默认 | 说明 |
|---|---|---|
| `webhook_url` | 空 | 留空即关闭告警；必须是 `http(s)://` |
| `min_interval` | `1h` | 同一 `type + certificate_id` 的去重窗口；`0` 关闭去重 |
| `timeout` | `10s` | 单次 HTTP 请求超时 |
| `max_retries` | `3` | 首次失败后的额外重试次数，指数退避，单次延迟上限 30s |
| `queue_size` | `128` | 内存队列上限；满时丢弃新事件并记录 warning，不阻塞续期 |
| `headers` | 空 | 静态请求头，例如 ntfy token、网关鉴权 |

投递是**异步、非阻塞**的：续期失败路径只负责入队，webhook 慢或不可用不会卡住 ACME/续期/HTTP 请求。

### 5.2 触发条件与严重级别

当前在 `renewal.Scheduler.fail` 中触发：

- 事件类型：`renewal.failed`；
- 证书剩余有效期 `<= 7d`：`severity=critical`；
- 其他失败：`severity=error`；
- 同一证书在 `min_interval` 内重复失败会被去重；
- 成功后不会发送失败告警。

### 5.3 Payload

```json
{
  "schema": "certwarden.alert/v1",
  "type": "renewal.failed",
  "severity": "critical",
  "title": "certwarden renewal failed: example.com",
  "message": "renewal ren_... for example.com failed: CA unavailable",
  "sent_at": "2026-12-12T01:02:03Z",
  "certificate_id": "cert_0123456789abcdefghij",
  "primary_domain": "example.com",
  "renewal_id": "ren_...",
  "trigger": "scheduled",
  "error": "CA unavailable",
  "not_after": "2026-12-18T00:00:00Z",
  "days_left": 5
}
```

Payload 只包含证书元数据和截断后的错误信息，不包含私钥、token、DNS 凭据。

### 5.4 接收端示例

ntfy：

```yaml
alerts:
  webhook_url: "https://ntfy.example.com/certwarden"
  headers:
    Authorization: "Bearer tk_..."
```

自建 JSON 接收器的最小验证方式：

```bash
python3 - <<'PY'
from http.server import BaseHTTPRequestHandler, HTTPServer
class H(BaseHTTPRequestHandler):
    def do_POST(self):
        n = int(self.headers.get('Content-Length', 0))
        print(self.rfile.read(n).decode())
        self.send_response(204); self.end_headers()
HTTPServer(('127.0.0.1', 18080), H).serve_forever()
PY
```

然后在 staging 配置 `webhook_url: "http://127.0.0.1:18080/hook"`，制造一次续期失败或运行注入测试，确认收到 JSON、鉴权头和重试行为。

### 5.5 告警排查

| 现象 | 检查 |
|---|---|
| 完全收不到 | `webhook_url` 是否为空；服务是否在启动时构造了 notifier；网络/DNS/代理 |
| 401/403 | `headers` 中的 token 是否正确；ntfy topic 权限 |
| 429/5xx | 接收端限流；`max_retries` 和退避是否符合预期；避免把 webhook 配成同步关键路径 |
| 告警风暴 | 调大 `min_interval`；确认去重键是 `type + certificate_id` |
| 队列满 | 增大 `queue_size`，但优先修复接收端；日志会记录 `alerts: webhook delivery failed` |
| 告警延迟 | 检查 `timeout`、重试次数和接收端响应时间；告警本身不应影响续期 |

### 5.6 用 alert-test 自检

`alert-test` 同步投递一条或多条合成事件，失败会直接返回非零，适合上线前和改接收端后验证：

```bash
# 只打印 payload，不发请求
warden-server alert-test --dry-run

# 查看与故障演练对应的场景
warden-server alert-test --list-scenarios

# 按场景验证 receiver 模板（CA 断连/磁盘满/时钟偏移/续期风暴）
warden-server alert-test --dry-run --scenario ca-disconnect --domain drill.example
warden-server alert-test --url https://ntfy.example.com/certwarden \
  --header 'Authorization: Bearer tk_...' --scenario disk-full

# 验证 webhook + 鉴权头，并显式覆盖场景字段
warden-server alert-test \
  --url https://ntfy.example.com/certwarden \
  --header 'Authorization: Bearer tk_...' \
  --severity critical --days-left 5

# 告警风暴：发送 20 条唯一证书事件，4 路并发
warden-server alert-test --url http://127.0.0.1:18080/hook \
  --scenario renewal-storm --repeat 20 --concurrency 4 --max-retries 0

# 验证必失败场景（确认重试与错误传播）
warden-server alert-test --url http://127.0.0.1:9/hook --max-retries 1
```

单条发送成功输出 `alert-test: webhook delivered`；批量发送输出
`alert-test: delivered N alerts (scenario=..., concurrency=...)`。`--scenario` 的字段矩阵和每个场景的
可复现演练见 [`RUNBOOK.md` §6](RUNBOOK.md#6-故障演练手册可复现)；`make alert-scenarios` 会一次验证所有 preset
与并发投递。

---

## 6. 日常运维

### 6.1 健康检查

```bash
curl -fsS https://warden.example.com/healthz
curl -fsS https://warden.example.com/readyz
```

`readyz` 应覆盖 DB、master key、CA、DNS 可用性；不要把敏感信息放进响应。

### 6.2 证书与续期

- 默认剩余 30 天触发续期；
- 失败退避 `15m → 1h → 6h → 24h`；
- 连续失败/临近过期触发 webhook 告警；
- 日常管理命令已通过本地 admin Unix socket 接线：`warden-server dns`/`domain`/`agent`/`issue`/`order`/`cert`（支持 `--socket`、`--actor` 与 `--json`），`warden-server keys list`/`rotate-token` 直接管理 `<data_dir>/token-signing/`（`rotate-token` 写入新 key 后需重启 `serve` 才用于签发，旧 key 保留验签）；用法见 [`CLI.md` §10.5](CLI.md#105-管理-cli本地-unix-socket)；
- 续期成功后 agent 按 ETag 重新拉取，无需手工通知所有节点。

### 6.3 看板与监控

- `dashboard.enabled: true` 时 `serve` 按 `dashboard.refresh_interval` 生成并发布
  `index.html` / `styles.css` / `app.js` / `status.json`；`dashboard.publish.mode` 支持
  `dir` 与 `nexus-page-dir`（后者可带 `anchor`、`commit_command`）；
- 手工重建同样可用 `warden-server dashboard --out DIR`，或通过本地 admin socket
  `POST /v1/admin/dashboard/publish`；发布失败只记录 warning 并增加
  `certwarden_dashboard_publish_total{result="error"}`，不影响发证；
- `warning` / `critical` 阈值默认 30d / 7d，仅用于看板与 telemetry 的派生状态；webhook/check
  的到期分级仍由 `alerts.rules_file`（或 `check --warn-days/--critical-days`）决定；
- `serve` 按同一 `dashboard.refresh_interval` 与同一 `dashboard.Evaluate` 刷新
  `certwarden_certificate_expiry_seconds`、`certwarden_dashboard_certificates_total{state}`、
  `certwarden_dashboard_drift_total` 和 `certwarden_certificates_total{status}`；页面
  `status.json` 的 `summary` 可直接与 `/metrics` 对账，已吊销证书不进入到期序列；
- 看板不是唯一告警通道；仍以 Prometheus 指标 + Alertmanager 为准；
- 关键指标：证书剩余天数、看板派生状态/漂移、续期失败次数、ACME 错误率、agent 离线数、备份年龄、最近一次恢复演练结果。

`/metrics` 使用 Prometheus 文本格式。仓库提供可直接加载的告警规则与抓取示例：

```bash
# Prometheus 规则
deploy/prometheus/certwarden.rules.yaml

# 抓取/blackbox/Alertmanager 示例与指标清单
deploy/prometheus/README.md

# 场景化监控/告警手册（查询、处置、测试矩阵）
docs/MONITORING.md

# 如果本机有 promtool
promtool check rules deploy/prometheus/certwarden.rules.yaml

# 三级告警矩阵、payload 和本地投递自测
make alert-selftest
```

规则覆盖：服务不可抓取、`/readyz` 失败、HTTP 5xx 比例、证书 14 天/3 天到期、续期失败/连续失败、ACME 订单失败、DNS-01 失败、agent 分发 5xx、agent 失联、看板发布失败，以及活跃证书规模/续期扫描耗时的容量告警。证书到期、续期失败、服务不可用三条主线均按 L1/L2/L3 三级升级；容量告警使用独立的 `scenario=capacity`，不参与该抑制链。`make alert-selftest` 会校验三级矩阵、指标/标签契约和三种严重度的投递路径。服务端自身 webhook 告警（第 5 章）与 Prometheus/Alertmanager 是两条独立通道，生产建议同时启用。容量阈值、复测命令与分片路径见 [`RUNBOOK.md` §7](RUNBOOK.md#7-容量与规模)。

当前 `serve` 已提供注册/分发 API、健康/指标端点、看板周期发布与告警生命周期，并在配置
`acme.cas` 后由真实订单/续期 worker 更新 ACME、订单、DNS、续期与告警指标；p56 起
catalog 中全部指标 family 均已接线（订单/ACME/DNS 样本依赖 `acme.cas` 与实际订单执行）。
`warden-server drill` 会实际渲染 `/metrics` 并校验续期与到期序列，可作为监控接线的最小冒烟检查。

### 6.4 日志与审计

- 服务日志进 journald：`journalctl -u certwarden-server -f`；
- 结构化 trace/NDJSON 默认写到 `./out/trace.ndjson`，生产应配置到持久目录并轮转；
- 审计事件覆盖签发、分发、续期、恢复、配置变更；
- 归档导出：`warden-server audit export --out /var/backups/certwarden/audit.jsonl --json`
  按时间正序写 JSON Lines；父目录自动创建（0700），文件 `0600`，同目录临时文件 + 原子替换，
  `--json` 回执含 `count`/`bytes`/`sha256`。支持与 `audit` 查询相同的过滤，但不接受 `--limit`。
- 保留清理：先用 `warden-server audit prune --older-than 90d --json` 干跑核对 `matched`，
  确认后加 `--apply` 才执行删除；等于截止时间的记录保留。`--older-than` 只接受正时长或
  过去 RFC3339 时间，非法/零/负值/`all`/未来时间返回退出码 2。清理不会自动运行，需由
  cron/systemd timer 或人工执行。
- 归档为未加密、未签名的明文，需与备份同等级保护，并在清理/交接前保存 SHA-256 回执；
  建议先 `audit export` 留存归档，再执行 `prune --apply`。
- 日志中不得出现私钥、token、DNS 凭据；发现后立即轮换。
- 隔离演练：`make audit-drill` 在临时 SQLite 数据目录中用真实 `warden-server audit` 复跑
  过滤/时间边界、JSONL 归档导出（`0600`/原子替换/`sha256` 回执）、`prune` 干跑与 `--apply`
  清理以及护栏拒绝；报告写入 `dist/audit-drill-<UTC>/audit-drill.{json,md}`，不读取生产库。

### 6.5 一键升级与回滚

版本化产物的生成、校验和包内安装步骤见 [`RELEASE.md`](RELEASE.md)。`deploy/install.sh` 使用不可变版本目录 + 符号链接，升级与回滚都是一条命令，并带自动保护：

```bash
# 升级：自动预备份 -> 安装新版本 -> 切换链接 -> restart -> verify 门禁
sudo deploy/install.sh upgrade --binary /tmp/warden-server

# 可选：升级后 HTTP 健康检查（失败自动回滚）
sudo deploy/install.sh upgrade --binary /tmp/warden-server \
  --health-url https://warden.example.com/healthz

# 可选：滚动升级期间暂不检查 systemd active（verify 门禁仍生效）
sudo deploy/install.sh upgrade --binary /tmp/warden-server --skip-service-check

# 从解包后的发布包升级（版本号来自二进制 -X main.version）
sudo deploy/install.sh upgrade --binary /path/to/certwarden-vX.Y.Z/bin/warden-server

# 回滚到上一个版本
sudo deploy/install.sh rollback

# 回滚到指定版本（版本号或版本文件名均可）
sudo deploy/install.sh rollback --to v1-8bd0308af79b

# 查看当前/上一版
cat /usr/local/lib/certwarden/warden-server.current
cat /usr/local/lib/certwarden/warden-server.previous
```

升级流程：

1. 若 DB 存在，先用**当前二进制**在 `/var/backups/certwarden/pre-upgrade-<UTC>.tar.gz` 生成升级前备份；
2. 新二进制安装到 `versions/warden-server-<version>-<sha256前12位>`；
3. 更新 `.previous`/`.current` 指针并原子切换 `/usr/local/bin/warden-server`；
4. `systemctl restart certwarden-server`；
5. 用新二进制执行 `verify`（有 `--health-url` 时再探测 HTTP）；
6. 任一步失败自动切回上一版并再次校验，命令返回非零。

回滚只切换二进制，不自动恢复数据库。若 schema 已发生不兼容迁移，仍需按第 4 章用升级前备份做真实恢复；升级前备份路径会在升级日志中打印。unit、配置、脚本的变更用幂等的 `deploy/install.sh install` 同步（不会覆盖已有 master key 和配置）。

`install.sh upgrade`/`rollback` 只覆盖 `warden-server`；agent 需要按 [`RELEASE.md`](RELEASE.md) §5.4 分批升级、按 §6.3 用旧二进制回滚。

保留策略：默认保留 `--keep 3` 个旧版本，`.current`/`.previous` 永不清理。手工排障时可直接执行：

```bash
sudo /usr/local/lib/certwarden/versions/warden-server-<version>-<sum> version
sudo /usr/local/lib/certwarden/versions/warden-server-<version>-<sum> verify \
  --data-dir /var/lib/certwarden --master-key /etc/certwarden/master.key
```

### 6.6 全链路产品演练（drill）

发布前或每季度用一条命令验证“安装 → 签发 → 续期 → 备份 → 恢复 → 校验”：

```bash
# 临时 staging：构建、安装、doctor、drill，成功后自动清理
deploy/drill.sh

# 保留现场，便于检查备份和恢复目录
deploy/drill.sh --stage /var/tmp/cw-drill --json

# 只用已安装的二进制在隔离目录演练（不碰生产数据）
sudo warden-server drill --work-dir /var/tmp/cw-drill --keep
```

`deploy/drill.sh` 不要求 root、systemd、Caddy、DNS 或公网 ACME：它在 staging 根目录执行 `install.sh install --no-start` 和 `install.sh doctor`，再用已安装的 `warden-server drill` 跑完整生命周期。

`warden-server drill` 使用本地临时 CA，签发一张 5 天期证书，然后由真实续期调度器续到 90 天，生成备份并恢复到第二目录，最后用 master key 校验私钥、SAN、链和有效期。它验证的是仓库内真实的 `certrepo`、`renewal`、`backup`、`recovery` 实现，而不是 mock HTTP 接口。

注意：

- drill 会写入指定的 `--work-dir`；自动创建的临时目录成功后删除，失败时保留便于排障；
- 显式 `--work-dir` 永不自动删除；
- 不要把 drill 证书导入生产信任链；它只用于验证产品链路；
- 真实 ACME/DNS 链路仍需在 staging 用真实域名和凭据验证。

### 6.7 发布门禁与实测记录

本地或 CI 用一条命令跑完“安装器冒烟 → 部署 + 全链路 drill → Prometheus 规则校验”：

```bash
make deploy-check
# 等价于依次执行：
#   bash deploy/tests/install-smoke.sh
#   bash deploy/drill.sh
#   bash deploy/tests/prometheus-check.sh
```

`.github/workflows/ci.yml` 的 `test` job 按同样顺序执行这三步；任何一步失败都会阻断合并。`prometheus-check` 优先使用 `PATH` 或 `$PROMTOOL` 中的 `promtool`，否则按 `$PROMETHEUS_VERSION`（CI 固定 `3.17.0`）下载对应平台的官方发布包，校验后删除临时文件。

**实测记录**（2026-12-12，Linux x86_64，Go 1.25.5，Prometheus 3.17.0，非 root 用户）：

| 检查 | 结果 |
|---|---|
| `deploy/tests/install-smoke.sh` | `install.sh smoke test: OK`；install/upgrade/回滚/dry-run 全部通过 |
| `deploy/drill.sh --json` | `ok=true`，8/8 步骤 OK；证书 `v1 -> v2`；备份 11 个文件；恢复 12 个文件 / 1 张证书；约 322ms |
| `make prometheus-check` | `SUCCESS: 13 rules found` |
| `go test -count=1 ./...` | 18 个包全部 `ok`，无 `FAIL` |
| `go test -race -count=1 ./...` | 全部 `ok`，无数据竞争 |

drill 的逐步骤结果：

```text
master-key  ok   0ms
migrate     ok  33ms
issue       ok  47ms   cert_... v1
renew       ok  48ms   1 -> 2
metrics     ok   0ms   renewal and expiry series present
backup      ok  30ms   11 files
restore     ok 117ms   12 files
verify      ok  24ms   1 certificate(s)
```

这些结果来自隔离的本地 CA 和临时 staging 目录，可重复执行；它们证明安装、签发、续期、指标、备份、恢复、校验链路在当前提交上可工作。真实 ACME/DNS 和生产目录仍需在 staging 用真实凭据单独验收。
### 6.8 版本化发布包与恢复演练脚本

发布包：

```bash
make release          # 版本号来自仓库根目录 VERSION
make release-verify   # 校验校验和、MANIFEST、包内容与二进制版本
version=$(cat VERSION)
cd dist && sha256sum -c SHA256SUMS && cat MANIFEST.json
tar -xzf "certwarden-$version-linux-amd64.tar.gz"
cd "certwarden-$version-linux-amd64"
sudo deploy/install.sh install --domain warden.example.com --binary bin/warden-server
```

产物包含两个二进制、`deploy/`、`docs/`、`dashboard/`、`VERSION`、`CHANGELOG.md`、`MANIFEST.json` 和根 `SHA256SUMS`；干净工作树额外生成源码归档。完整步骤、升级/回滚边界和发布检查清单见 [`RELEASE.md`](RELEASE.md)。

恢复演练：

```bash
# 从零重演 p3-recovery-drill：种子数据 -> 备份 -> 恢复 -> 校验
deploy/recovery-drill.sh --json

# 保留现场
deploy/recovery-drill.sh --work-dir /var/tmp/cw-recovery --keep
```

脚本先用本地 CA 生成隔离数据和真实备份，再用 `restore-drill` 恢复到第二目录，最后独立 `verify` 数据库、私钥、SAN、链和有效期。生产环境从最新备份自动演练仍使用 `deploy/scripts/certwarden-restore-drill.sh`（§4.3）。

---

## 7. 端到端上线验收演练（P8 检查单）

本章是给**第一次部署 certwarden 的人**用的验收脚本：按顺序执行，就能证明“ACME 申请 → 加密存储 →
续期轮换 → 失败告警”整条链路可用。每一步都给出命令、预期结果和记录位置；全部通过后再进入
[`§8 安全清单`](#8-安全清单)。

> **两条轨道，不要混淆：**
>
> - **轨道 A（必做，离线、可重复）**：本地 CA + 隔离目录，覆盖真实 `certrepo`、`renewal`、
>   `backup`、`recovery`、`alerts` 代码路径。CI 同款命令，不需要域名、DNS 凭据或公网。
> - **轨道 B（上线前必做一次）**：真实公网 ACME + DNS-01（或 HTTP-01），使用 staging 域名和真实凭据。
>   `serve` 在配置 `acme.cas` 后会注册账户并启动订单/续期 worker；验收时请记录实际 CA、域名和
>   `not_after`，不要把轨道 A 的本地 CA 结果当成公网证书已签发。

### 7.1 准备

在仓库根目录或解包后的发布包内执行：

```bash
cat VERSION                 # 唯一版本号，例如 v1.0.0
make build                  # 生成 bin/warden-server、bin/warden-agent
./bin/warden-server version # 期望输出 warden-server v1.0.0
./bin/warden-agent version  # 期望输出 warden-agent v1.0.0
make check                  # gofmt + vet + go test（发布包内用 go test ./...）
```

需要：`bash`、`go`（仅源码轨道）、`tar`、`sha256sum`、可写临时目录。`alert-test` 的本地接收端
示例需要 `python3`，没有也可以只用 `--dry-run` 验证 payload。

先记录本次验收的版本、提交和日期：

```bash
printf 'version=%s\ncommit=%s\ndate=%s\n' \
  "$(cat VERSION)" "$(git rev-parse --short HEAD 2>/dev/null || echo packaged)" \
  "$(date -u +%Y-%m-%dT%H:%M:%SZ)" | tee p8-acceptance-record.txt
```

### 7.2 一键验收（推荐先跑）

```bash
make e2e-acceptance         # P10：安装→签发→续期→备份→恢复→独立校验，产出 JSON/Markdown 报告
make post-install-acceptance # 安装后验收：版本/doctor → 签发 → 续期 → 备份 → 恢复
make p8-acceptance          # P8：版本/演练/告警/发布包/ staging 安装
```

`make post-install-acceptance` 从发布包解包并安装到隔离目录，然后调用
`deploy/post-install-acceptance.sh` 对安装后的二进制执行本地 CA 签发、续期、备份、恢复和独立校验，
生成 `post-install-report.json` / `post-install-report.md`。它就是“安装后验收”的标准脚本；在真实主机上
可直接运行：

```bash
sudo deploy/post-install-acceptance.sh --install-root / --expected-version v1.0.0
```

`make e2e-acceptance` 会把完整生命周期收敛成一条命令，并在 `dist/e2e-<UTC>/` 生成
`e2e-report.json` 与 `e2e-report.md`；字段与通过标准见 [`E2E-ACCEPTANCE.md`](E2E-ACCEPTANCE.md)。
最后一行应为：

```text
e2e-acceptance: OK — v1.0.0
```

`make p8-acceptance` 会依次执行：版本/CHANGELOG/文档契约检查 → 构建并校验两个二进制的 `version` →
本地 CA 全链路 `drill`（申请、存储、轮换、备份、恢复）→ `alert-test` 告警投递 → 发布包与
`SHA256SUMS` 校验 → 从发布包做 staging 安装和 `doctor`。最后一行应为：

```text
p8-acceptance: OK
```

失败时脚本会保留临时目录并在 stderr 指出失败步骤；先按输出排障，再重跑。

### 7.3 步骤 1：安装与自检

轨道 A（不需要 root/systemd）：

```bash
tmp=$(mktemp -d)
CERTWARDEN_ROOT=$tmp deploy/install.sh install \
  --binary bin/warden-server --domain p8.example.com --no-start
CERTWARDEN_ROOT=$tmp deploy/install.sh doctor
```

预期：

- `install.sh` 打印安装的版本、生成的 master key 路径、systemd/Caddy/备份资产；
- `doctor` 退出码为 0；没有证书时应只有“尚无证书/无 token 签名密钥”之类的 warning；
- `$tmp/etc/certwarden/master.key` 存在且权限为 `0600`，内容非空。

生产安装把 `CERTWARDEN_ROOT` 去掉，见 [`§2.0`](#20-一键安装推荐)。

- [ ] `install.sh doctor` 退出码 0
- [ ] master key 存在、`0600`、已离线备份两份
- [ ] `server.yaml` 中 `listen` 只绑定 `127.0.0.1:8443`

### 7.4 步骤 2：ACME 申请（轨道 A：本地 CA）

用一条命令跑完整生命周期，并保留现场：

```bash
work=$(mktemp -d)
bin/warden-server drill --work-dir "$work" --domain p8.example.com --keep --json \
  >"$work/drill.json"
```

预期 `drill.json` 中 `ok: true`，且步骤包含 `issue`、`renew`、`backup`、`restore`、`verify`、
`metrics`。关键检查：

```bash
python3 - "$work/drill.json" <<'PY'
import json,sys
r=json.load(open(sys.argv[1]))
assert r["ok"] is True, r
steps={s["name"]:s["status"] for s in r["steps"]}
for name in ("issue","renew","backup","restore","verify","metrics"):
    assert steps.get(name)=="ok", (name, steps)
print("drill OK:", r["certificate_id"], r["initial_version"], "->", r["renewed_version"])
PY
```

说明：

- `drill` 使用**临时本地 CA**，不访问公网 ACME，不读写 `/var/lib/certwarden`；
- 它走的是真实的 `certrepo` 签发、私钥加密、版本化、续期调度、备份、恢复和 `verify` 代码；
- drill 证书**不要**导入生产信任链。

轨道 B（真实 ACME/DNS，staging）：

> 可复制的配置、订单/证据命令、通过标准和按错误信息索引的排查表见
> [`REAL-ACME-SMOKE.md`](REAL-ACME-SMOKE.md)。

1. 在 staging 配置 `acme.email`、`acme.challenge: dns-01`（或 `http-01`）、真实 DNS provider
   凭据文件；先用 Let's Encrypt staging directory；
2. 启动 `serve`，确认日志出现 “ACME account ready” 与 worker started；
3. 通过 admin socket `POST /v1/admin/orders` 用 staging 域名发起一次申请（不要直接用生产主域）；
4. 确认签发结果写入 `certrepo`，且 `privkey.pem.enc` 不是明文；
5. 记录 CA、域名、签发时间、证书序列号和 `not_after`；可用 `make pebble-integration` 在本地
   Docker + Pebble 先验证同一链路。

- [ ] 轨道 A `drill` 的 `ok` 为 true，`issue`→`renew` 版本号递增
- [ ] 轨道 B 真实 ACME 结果已记录（通过，或明确记录失败原因与跟踪项）
- [ ] DNS 凭据只放在 `deploy/secrets/` 或 systemd credential，未写进 YAML

### 7.5 步骤 3：加密存储验证

用轨 A 的现场检查“私钥不出库、落盘必加密”：

```bash
find "$work" -name 'privkey.pem.enc' -print
test -z "$(find "$work" -name 'privkey.pem' -print)" && echo "no plaintext keys"
warden_server_bin=bin/warden-server
"$warden_server_bin" verify \
  --data-dir "$work/data" --master-key "$work/master.key" --json | tee "$work/verify.json"
```

预期：

- 每个证书版本目录下是 `cert.pem`、`chain.pem`、`fullchain.pem`、`privkey.pem.enc`；
- 没有任何 `privkey.pem` 明文；
- `verify.json` 的 `ok` 为 true，私钥与叶子证书匹配、SAN/链/有效期均通过；
- 删除或替换 master key 后 `verify` 必须失败（证明密钥真的参与解密，而不是只看文件存在）。

再做一次恢复演练，证明存储可搬移：

```bash
bin/warden-server restore-drill \
  --backup "$work/certwarden-backup.tar.gz" \
  --master-key "$work/master.key" --json | tee "$work/restore-drill.json"
```

- [ ] 只有 `privkey.pem.enc`，无明文私钥
- [ ] `verify --json` 的 `ok` 为 true
- [ ] 错误 master key 会让 `verify` 非零退出
- [ ] `restore-drill --json` 的 `ok` 为 true

### 7.6 步骤 4：续期轮换

轨 A 的 `drill` 已经用真实续期调度器把证书从 v1 续到 v2。检查轮换证据：

```bash
python3 - "$work/drill.json" <<'PY'
import json,sys
r=json.load(open(sys.argv[1]))
assert r["renewed_version"] == r["initial_version"] + 1, r
print("rotation OK:", r["initial_version"], "->", r["renewed_version"])
PY

grep -Fq '"name": "metrics"' "$work/drill.json" \
  && echo "metrics step present: renewal/expiry series asserted by drill"
```

生产配置核对（`/etc/certwarden/server.yaml`）：

```yaml
renewal:
  before: "720h"          # 剩余 30 天开始续期
  check_interval: "5m"
  retry_backoff: ["15m", "1h", "6h", "24h"]
  concurrency: 8          # 默认 8 并发续期；确认 CA/磁盘余量后再调高
  ari: true
```

staging 可把 `before` 临时调大（例如 `3000h`）制造一次“即将到期”，确认：

- 调度器在 `check_interval` 内触发续期；
- 成功后 `CurrentVersion` 递增，`renewals` 历史为 `succeeded`；
- agent 按 ETag 重新拉取，节点钩子重载后仍能提供新证书；
- `/metrics` 出现 `certwarden_renewals_total{result="succeeded"}` 和
  `certwarden_certificate_expiry_seconds`。

- [ ] drill 中 `renewed_version = initial_version + 1`
- [ ] staging 真实续期（若已接线）产生 `succeeded` 历史
- [ ] `/metrics` 有续期成功与到期序列
- [ ] 节点重载后证书链可用（agent 轨道接线后补测）

### 7.7 步骤 5：失败告警

先只验证 payload，不访问网络：

```bash
bin/warden-server alert-test --dry-run --severity critical --days-left 5 \
  --domain p8.example.com
```

预期输出一个 JSON，包含 `"schema": "certwarden.alert/v1"`、`"type": "renewal.failed"`、
`"severity": "critical"`、`days_left` 和证书元数据，且**不含**私钥/token/DNS 凭据。

再用场景 preset 验证四类故障的 receiver 模板（不会新增事件类型）：

```bash
for scenario in ca-disconnect disk-full clock-skew renewal-storm; do
  bin/warden-server alert-test --dry-run --scenario "$scenario" --domain p8.example.com
done
```

预期每个 JSON 的 `type` 都是 `renewal.failed`；severity/error/days_left 与
[`RUNBOOK.md` §6](RUNBOOK.md#6-故障演练手册可复现) 的场景矩阵一致。一次验证全部 preset 与并发投递：

```bash
make alert-scenarios
```

再验证真实投递。没有现成 webhook 时，用 Python 起一个本地接收端：

```bash
python3 - <<'PY' &
from http.server import BaseHTTPRequestHandler, HTTPServer
class H(BaseHTTPRequestHandler):
    def do_POST(self):
        n=int(self.headers.get('Content-Length',0))
        print("Authorization:", self.headers.get('Authorization'), flush=True)
        print(self.rfile.read(n).decode(), flush=True)
        self.send_response(204); self.end_headers()
    def log_message(self, *args):
        pass
HTTPServer(('127.0.0.1',18080),H).serve_forever()
PY
receiver=$!

bin/warden-server alert-test \
  --url http://127.0.0.1:18080/hook \
  --header 'Authorization: Bearer p8-acceptance' \
  --severity critical --days-left 5 --domain p8.example.com

kill "$receiver"
```

预期：命令打印 `alert-test: webhook delivered`，接收端打印同样的 JSON，且 `Authorization` 头到达。

最后验证失败路径会返回非零（证明告警失败不会被吞掉）：

```bash
if bin/warden-server alert-test --url http://127.0.0.1:9/hook --max-retries 1 --timeout 1s; then
  echo "expected alert-test to fail" >&2; exit 1
fi
echo "alert failure path OK"
```

生产接收端、重试/去重/队列边界和 Prometheus 规则见 [`§5`](#5-续期失败告警) 与
[`MONITORING.md`](MONITORING.md)；规则可加载性用：

```bash
promtool check rules deploy/prometheus/certwarden.rules.yaml  # 无 promtool 时跑 go test ./deploy/prometheus
```

- [ ] `alert-test --dry-run` payload 字段正确、无敏感材料
- [ ] `alert-test --list-scenarios` 与四个故障场景 payload 通过（或 `make alert-scenarios`）
- [ ] 本地/真实 webhook 收到请求，命令打印 `webhook delivered`
- [ ] `--repeat`/`--concurrency` 风暴投递返回 0 且接收端无重复 ID
- [ ] 不可达 webhook 返回非零，未被静默忽略
- [ ] 生产 `alerts.webhook_url` 已配置并在 staging 验证
- [ ] Prometheus 规则可加载（或 `go test ./deploy/prometheus` 通过）

### 7.8 步骤 6：升级与回滚

用同一个二进制验证安装器不会把系统卡死在坏版本：

```bash
# 记录当前版本
CERTWARDEN_ROOT=$tmp deploy/install.sh doctor
cat "$tmp/usr/local/lib/certwarden/warden-server.current" 2>/dev/null || true

# 升级到同一个版本（幂等）或下一个构建
CERTWARDEN_ROOT=$tmp deploy/install.sh upgrade --binary bin/warden-server

# 回滚
CERTWARDEN_ROOT=$tmp deploy/install.sh rollback
CERTWARDEN_ROOT=$tmp/usr/local/bin/warden-server version
```

预期：升级后 `version` 与新二进制一致；回滚后回到旧版本；日志中出现升级前备份路径
`/var/backups/certwarden/pre-upgrade-<UTC>.tar.gz`。完整边界见 [`§6.5`](#65-一键升级与回滚) 和
[`RELEASE.md`](RELEASE.md)。

- [ ] `install.sh upgrade` 成功，`version` 已切换
- [ ] `install.sh rollback` 成功，`version` 已回退
- [ ] 升级前备份存在且可用于 `restore-drill`

### 7.9 验收记录表

把结果填进 `p8-acceptance-record.txt` 或发布 issue，至少包含：

| 项目 | 命令 | 预期 | 实际 | 日期/验收人 |
|---|---|---|---|---|
| 版本统一 | `cat VERSION` + `warden-server version` | 两者一致 | | |
| 安装自检 | `install.sh doctor` | 退出码 0 | | |
| 本地 CA 申请 | `warden-server drill` | `ok: true`，`issue=ok` | | |
| 真实 ACME（轨道 B） | staging 真实域名 + DNS-01/HTTP-01 | 签发成功并记录 CA/序列号 | | |
| 加密存储 | `find ... privkey.pem.enc` + `verify` | 无明文，`ok: true` | | |
| 轮换 | `drill` 版本递增 + staging 续期 | `vN → vN+1` | | |
| 告警 payload | `alert-test --dry-run` | 字段完整、无敏感材料 | | |
| 告警投递 | `alert-test --url ...` | `webhook delivered` | | |
| 告警失败路径 | 不可达 URL | 非零退出 | | |
| 恢复演练 | `restore-drill --json` | `ok: true` | | |
| 升级/回滚 | `install.sh upgrade/rollback` | 版本往返正确 | | |
| 发布包 | `make release` + `sha256sum -c` | 校验通过 | | |

### 7.10 通过标准

同时满足以下条件才算 P8 上线验收通过：

- [ ] `make check` 与 `make p8-acceptance` 通过；
- [ ] 轨道 A 的 `drill`、`verify`、`restore-drill`、`alert-test` 全部通过；
- [ ] 轨道 B 的真实 ACME/DNS 已通过；若因外部 CA 限制未通过，发布说明中明确记录原因与跟踪项；
- [ ] 加密存储无明文私钥，master key 双份离线备份；
- [ ] 续期轮换有版本递增和指标证据；
- [ ] 告警真实投递成功，失败路径非零退出；
- [ ] 升级/回滚往返成功，升级前备份可用；
- [ ] 验收记录表已归档到发布 issue 或 `p8-acceptance-record.txt`。

---

## 8. 安全清单

上线前逐项确认：

- [ ] master key 已离线备份两份，校验值已记录；
- [ ] 备份包已加密并异地保存，抽查可解密；
- [ ] `restore-drill` 在最近一个季度成功，并保留 JSON 报告；
- [ ] 续期失败 webhook 已配置并在 staging 验证；
- [ ] `/var/lib/certwarden` 属主为服务用户，DB/密钥文件 `0600`；
- [ ] 8443、admin socket、SQLite 不对公网开放；
- [ ] TLS 仅 1.2/1.3，HSTS 已开启；
- [ ] SSH 仅密钥登录，防火墙默认拒绝入站；
- [ ] DNS/ACME 凭据通过文件或 systemd credential 注入，不在 YAML 中；
- [ ] 日志、审计、看板中无敏感材料；
- [ ] `deploy/install.sh doctor` 与 `warden-server doctor` 均通过；
- [ ] 升级前备份、升级后 `verify`/doctor 已纳入流程，回滚路径已演练；
- [ ] `deploy/drill.sh` 或 `warden-server drill` 已通过，`/metrics` 告警规则已加载；
- [ ] Caddy 片段已 `caddy validate`，8443 仍只监听 `127.0.0.1`；
- [ ] 灾难恢复手册已实际演练，而不是只读文档。

---

## 9. CLI 速查

```bash
# 数据库
warden-server migrate --data-dir /var/lib/certwarden

# 备份
warden-server backup --data-dir /var/lib/certwarden --out /backup/certwarden.tar.gz

# 恢复演练（临时目录，结束清理）
warden-server restore-drill --backup /backup/certwarden.tar.gz \
  --master-key /etc/certwarden/master.key --json

# 保留现场
warden-server restore-drill --backup /backup/certwarden.tar.gz \
  --master-key /etc/certwarden/master.key --keep

# 降级演练（不验证私钥）
warden-server restore-drill --backup /backup/certwarden.tar.gz --skip-key-check

# 真实恢复
warden-server restore --backup /backup/certwarden.tar.gz \
  --data-dir /var/lib/certwarden --master-key /etc/certwarden/master.key

# 单独校验
warden-server verify --data-dir /var/lib/certwarden \
  --master-key /etc/certwarden/master.key

# 机器可读
warden-server verify --data-dir /var/lib/certwarden \
  --master-key /etc/certwarden/master.key --json

# 安装后自检（数据层）
warden-server doctor --data-dir /var/lib/certwarden \
  --master-key /etc/certwarden/master.key \
  --config /etc/certwarden/server.yaml

# 安装后自检（资产层 + 数据层）
sudo deploy/install.sh doctor

# 全链路演练（本地 CA，隔离目录）
warden-server drill
deploy/drill.sh --stage /var/tmp/cw-drill

# 恢复演练（种子 -> 备份 -> 恢复 -> 校验）
deploy/recovery-drill.sh --json

# 版本化发布包（默认读取 VERSION）
make release
make release VERSION=v1.2.3   # 临时覆盖

# P8 端到端验收
make p8-acceptance

# 查看 Prometheus 规则
less deploy/prometheus/certwarden.rules.yaml

# 告警自检（dry-run 只打印 payload）
warden-server alert-test --dry-run
warden-server alert-test --url https://ntfy.example.com/certwarden \
  --header 'Authorization: Bearer tk_...'

# 版本
warden-server version
warden-agent version
```

完整命令、flag、退出码和 JSON 输出见 [`CLI.md`](CLI.md)；发布包与升级/回滚见 [`RELEASE.md`](RELEASE.md)。

---

## 10. 附录

### 10.1 端口

| 端口 | 用途 | 暴露范围 |
|---|---|---|
| 22/tcp | SSH | 管理网/固定 IP |
| 443/tcp | 公网入口（反代） | 公网或 Nexus |
| 8443/tcp | warden-server 本地监听 | 仅 127.0.0.1 |
| admin.sock | 管理 Unix socket | 本机/受控管理容器 |

### 10.2 权限速查

| 路径 | 权限 | 属主 |
|---|---|---|
| `/etc/certwarden` | 0750 | root:certwarden |
| `/etc/certwarden/server.yaml` | 0640 | root:certwarden |
| `/etc/certwarden/secrets` | 0700 | root:root |
| `/etc/certwarden/master.key` | 0600 | root:root |
| `/var/lib/certwarden` | 0750 | certwarden:certwarden |
| `/var/lib/certwarden/certwarden.db` | 0600 | certwarden:certwarden |
| `/var/backups/certwarden` | 0700 | root:root |
| `/usr/local/lib/certwarden/versions` | 0755 | root:root |
| `/usr/local/sbin/certwarden-*.sh` | 0750 | root:root |
| `/etc/caddy/certwarden.caddy` | 0644 | root:root |

### 10.3 参考

- `docs/DESIGN.md` §5.7 备份与恢复
- `docs/DESIGN.md` §4.2 配置
- `deploy/README.md`：安装器、systemd、容器、脚本和示例配置清单
- `deploy/install.sh`：一键安装/升级/回滚/doctor
- `deploy/caddy/certwarden.caddy`：反代片段
- `deploy/drill.sh`：一键部署 + 全链路演练
- `deploy/recovery-drill.sh`：一条命令重演恢复演练
- `deploy/release.sh`：版本化发布包构建
- `VERSION`：唯一版本号来源
- `CHANGELOG.md`：用户可见变更记录
- `deploy/prometheus/certwarden.rules.yaml`：Prometheus 告警规则
- `docs/RELEASE.md`：版本化产物、升级/回滚、发布清单
- `docs/RUNBOOK.md`：on-call 运维速查
- `docs/CLI.md`：CLI 完整使用手册
- `internal/drill`：离线签发/续期/恢复演练实现
- `internal/recovery` 恢复/校验实现与测试
- `internal/alerts` webhook 实现与测试
- `internal/config/alerts.go` 告警配置装配
