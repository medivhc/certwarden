# certwarden 部署手册（VPS server + 节点 agent）

> 适用形态：**单 VPS `warden-server` + 全网只出站 `warden-agent`**，Linux + systemd，Go 单二进制。
> 对应设计：`docs/DESIGN.md` §4（服务端）、§7（agent）、§8（看板）。
> 本文使用 `warden.example.com` 作为占位域名；**不要把 IP 写死进配置**，公网 IP 可能变化。

> **实现状态（部署前必读）**
>
> 截至仓库 `4cd00ab`（W-11 合并后），`warden-server migrate` 与 `warden-server backup` 已落地；
> `serve`、`verify`、`keys`、`dns`、`domain`、`agent`、`issue`、`order`、`cert`、`dashboard`、`audit` 以及
> `cmd/warden-agent` 的 `run/enroll/...` 仍是 `errs.ErrNotImplemented` 骨架。
> 本文描述的是 W-12/W-13/W-14 完成后的**目标部署形态**，会随 `main` 合并持续更新。
> 真正上线前请以发布版本的 `--help`、release notes 和 `docs/DESIGN.md` 为准，并在 staging 环境先跑通。
> 文档中所有 `warden-server <子命令>` 都是**契约示例**，不是对当前骨架已实现的承诺。

---

## 0. 一览

```text
                         ┌──────────── VPS ────────────┐
  admin (ssh / unix.sock)│  warden-server :8443        │
  ──────────────────────▶│  ├─ admin.sock (0600)       │
                         │  ├─ SQLite + 加密私钥文件   │
                         │  ├─ ACME/lego + DNS provider│
                         │  └─ dashboard page-dir      │
                         └──────────────┬──────────────┘
                                        │ HTTPS（Nexus 覆盖网优先，公网 fallback）
              ┌─────────────────────────┼─────────────────────────┐
              ▼                         ▼                         ▼
       warden-agent               warden-agent               warden-agent
       nginx / caddy              postfix / dovecot          自定义服务
       pull → verify → install → reload hook → report
```

| 项目 | 约定 |
|---|---|
| 服务端二进制 | `/usr/local/bin/warden-server` |
| agent 二进制 | `/usr/local/bin/warden-agent` |
| 服务端配置 | `/etc/certwarden/server.yaml` |
| agent 配置 | `/etc/certwarden/agent.yaml` |
| 服务端数据 | `/var/lib/certwarden`（SQLite、证书、加密私钥、看板输出） |
| agent 状态 | `/var/lib/certwarden-agent`（0600 state、refresh token） |
| agent 证书 | `/etc/certwarden/certs/<cert_id>/<version>/`，`current` 指向当前版本 |
| 管理面 | Unix socket `/run/certwarden/admin.sock`（0600，不暴露公网） |
| agent API | `127.0.0.1:8443`，经 Caddy/nginx 反代到 `https://warden.example.com`（443）；Nexus 模式可直接发布 `:8443` |
| 看板 | 静态 `index.html` + `status.json`，写入 page-dir 锚点 |

**端口原则**：公网只开 `22`（SSH）和 `443`（反代 TLS）；`8443` 仅用于 Nexus/直连且默认只监听 loopback，admin socket 永远不发布。

---

## 1. 前置条件

### 1.1 服务端 VPS

- Debian 12 / Ubuntu 22.04+（systemd 249+），x86_64 或 arm64。
- 1 vCPU / 1 GB RAM / 20 GB 磁盘起步；证书和 SQLite 很小，但备份与日志要留空间。
- 已配置 `chrony`/`systemd-timesyncd`，时间偏差 < 1 分钟（token 校验允许 ±120s）。
- 一个可解析到 VPS 的域名，例如 `warden.example.com`；TLS 证书可用 Caddy 自动申请，或已有证书。
- 出站访问 ACME CA（Let's Encrypt / ZeroSSL）与 DNS provider API；DNS-01 不需要入站 80。
- 若走 Nexus：VPS 已加入目标网络，能把 `127.0.0.1:8443` 发布为 `warden.<net>.nexus:8443`，并配置 ACL。

### 1.2 节点 agent

- Linux + systemd；root（默认）或专用用户 + sudo 白名单（见 §3.10）。
- 只需**出站**到服务端（443/8443）；不需要公网入站。
- 能写目标证书目录、能 `systemctl reload` 对应服务。
- 目标服务（nginx/caddy/postfix 等）已安装并先跑通；agent 不负责改服务配置。

### 1.3 构建（在开发机或 VPS 上）

Go 基线是 **Go 1.25.5**（`go.mod` 的 `toolchain`）。服务端使用 `modernc.org/sqlite`，必须 `CGO_ENABLED=0` 以保持静态单二进制。

```bash
cd /path/to/certwarden
export CGO_ENABLED=0 GOOS=linux
export GOARCH=amd64            # arm64 机器改成 arm64

go build -trimpath -ldflags='-s -w' -o dist/warden-server ./cmd/warden-server
go build -trimpath -ldflags='-s -w' -o dist/warden-agent  ./cmd/warden-agent

file dist/warden-server dist/warden-agent
sha256sum dist/warden-server dist/warden-agent > dist/SHA256SUMS
```

在 VPS/节点上校验：

```bash
sha256sum -c SHA256SUMS
```

> 发布前至少跑一次 `go build ./... && go vet ./... && go test ./...`。生产二进制建议在 CI 构建并保留 commit SHA；不要在生产 VPS 上直接 `go build`。

---

## 2. 服务端（VPS）部署

### 2.1 创建用户与目录

```bash
sudo useradd --system --home-dir /var/lib/certwarden \
  --shell /usr/sbin/nologin certwarden

sudo install -d -m 0755 -o root -g root       /etc/certwarden
sudo install -d -m 0750 -o root -g certwarden /etc/certwarden/secrets
sudo install -d -m 0750 -o certwarden -g certwarden /var/lib/certwarden
sudo install -d -m 0750 -o certwarden -g certwarden /var/log/certwarden
```

`systemd` 的 `StateDirectory=`/`RuntimeDirectory=` 会再确保 `/var/lib/certwarden` 与 `/run/certwarden` 存在；手工创建便于首次迁移。

### 2.2 安装二进制

```bash
sudo install -m 0755 dist/warden-server /usr/local/bin/warden-server
warden-server --help
```

> SELinux 系统需要恢复上下文（如 `restorecon -v /usr/local/bin/warden-server`）；AppArmor 系统按发行版策略放行。

### 2.3 生成并保管 master key

master key 是 **32 字节 AES-256-GCM 密钥**，用于静态加密证书私钥和 ACME 账号密钥。丢失 master key = 所有私钥不可恢复，只能全部重签。

```bash
sudo sh -c 'openssl rand -base64 32 > /etc/certwarden/secrets/master.key'
sudo chown root:root /etc/certwarden/secrets/master.key
sudo chmod 0600 /etc/certwarden/secrets/master.key
```

要求：

- **离线备份两份**（密码管理器、加密 U 盘、纸质封存均可），与数据备份**分开存放**。
- 不写入 YAML、不提交 Git、不打印到日志/工单。
- 建议使用 systemd `LoadCredential` 注入（§2.6），避免进程环境变量被同机其他 root 进程读取；若当前版本只支持 `CERTWARDEN_MASTER_KEY` 环境变量，则用 `EnvironmentFile`，文件权限 0600 root。

### 2.4 准备服务端配置

`/etc/certwarden/server.yaml`，权限 `0640 root:certwarden`：

```yaml
listen: "127.0.0.1:8443"                 # 由 Caddy/nginx 反代；直连模式改成 0.0.0.0:8443
public_url: "https://warden.example.com"
data_dir: "/var/lib/certwarden"
admin_socket: "/run/certwarden/admin.sock"

tls:
  # 反代模式留空；直连模式填绝对路径
  cert_file: ""
  key_file: ""
  min_version: "1.3"

acme:
  email: "ops@example.com"
  challenge: "dns-01"                    # dns-01 | http-01
  key_type: "ecdsa-p256"                 # ecdsa-p256 | rsa-2048 | rsa-4096
  accept_tos: true
  cas:
    - name: "letsencrypt"
      directory_url: "https://acme-v02.api.letsencrypt.org/directory"
    # 首次联调建议加 staging，避免打爆生产速率限制：
    # - name: "letsencrypt-staging"
    #   directory_url: "https://acme-staging-v02.api.letsencrypt.org/directory"

dns:
  default_provider: "cloudflare"          # 无 API 的域名用 manual
  providers:
    cloudflare:
      type: "cloudflare"
      zone: "example.com"
      credentials_file: "/etc/certwarden/secrets/cloudflare.env"
    acmedns:
      type: "acmedns"
      credentials_file: "/etc/certwarden/secrets/acmedns.json"
    manual:
      type: "manual"
      timeout: "24h"                     # 注意：manual 不能自动续期

renewal:
  before: "720h"                         # 30 天
  check_interval: "5m"
  retry_backoff: ["15m", "1h", "6h", "24h"]
  ari: true

distribution:
  token_ttl: "15m"
  refresh_ttl: "720h"
  enroll_ttl: "24h"
  encrypt_bundles: true                  # 生产必须 true
  request_signature_skew: "120s"

dashboard:
  enabled: true
  refresh_interval: "60s"
  thresholds:
    warning: "720h"                      # 30 天
    critical: "168h"                     # 7 天
  publish:
    mode: "dir"                          # dir | nexus-page-dir | multi
    dir: "/var/lib/certwarden/dashboard"
    anchor: "certwarden"
    commit_command: ["nexus", "workspace", "commit", "-m", "certwarden dashboard"]
    commit_timeout: "30s"

alerts:
  webhook_url: ""                        # 可选 ntfy/Telegram/Discord 网关
  min_interval: "1h"
```

```bash
sudo chown root:certwarden /etc/certwarden/server.yaml
sudo chmod 0640 /etc/certwarden/server.yaml
```

安全规则：

- 配置文件**只放路径/环境变量名**，不放明文 token、EAB HMAC、DNS API key。
- `encrypt_bundles` 生产必须为 `true`；`false` 仅限开发并会在启动时告警。
- `manual` provider 只适合首次/应急签发；要满足 30 天自动续期，请使用 `acmedns` CNAME 委派、Cloudflare 或 RFC2136（见 `docs/DESIGN.md` §2.2）。
- `commit_command` 依赖当前 Nexus CLI；W-14 对具体命令做适配，失败只告警、不回滚页面。

### 2.5 DNS provider 凭据

以 Cloudflare 为例，按 lego provider 的环境变量约定准备（常用 `CF_DNS_API_TOKEN`；以 lego 版本文档为准）：

```bash
sudo install -m 0640 -o root -g certwarden /dev/null /etc/certwarden/secrets/cloudflare.env
sudo tee /etc/certwarden/secrets/cloudflare.env >/dev/null <<'EOF'
CF_DNS_API_TOKEN=replace-with-scoped-token
EOF
```

- Token 只授予必要权限：Zone/Zone/Read + Zone/DNS/Edit，并按 zone 隔离。
- 服务以 `certwarden` 用户运行，凭据文件用 `0640 root:certwarden`，目录用 `0750 root:certwarden`；仅 `master.key` 保持 `0600 root`（通过 systemd credential 注入）。
- acme-dns / RFC2136 凭据同理，使用独立文件。

### 2.6 systemd 单元（服务端）

`/etc/systemd/system/warden-server.service`：

```ini
[Unit]
Description=certwarden central server
Documentation=https://github.com/medivhc/certwarden
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=certwarden
Group=certwarden
ExecStart=/usr/local/bin/warden-server serve --config /etc/certwarden/server.yaml
Restart=on-failure
RestartSec=5s
TimeoutStopSec=30s
UMask=0077

# 沙箱
NoNewPrivileges=true
PrivateTmp=true
PrivateDevices=true
ProtectSystem=strict
ProtectHome=true
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectControlGroups=true
RestrictSUIDSGID=true
LockPersonality=true
MemoryDenyWriteExecute=true
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6

# 只允许写数据/日志；配置与 secrets 保持只读
ReadWritePaths=/var/lib/certwarden /var/log/certwarden
RuntimeDirectory=certwarden
RuntimeDirectoryMode=0750
StateDirectory=certwarden
StateDirectoryMode=0750
LogsDirectory=certwarden
LogsDirectoryMode=0750

# 推荐：master key 走 systemd credential，避免出现在 unit/YAML 中。
# 服务端从 $CREDENTIALS_DIRECTORY/master.key 读取；若当前版本尚未接入 credential，
# 删除本行并改用下面的 EnvironmentFile 方案。
LoadCredential=master.key:/etc/certwarden/secrets/master.key

# 备选（二选一，不要与 LoadCredential 同时使用）：
# EnvironmentFile=/etc/certwarden/secrets/server.env

[Install]
WantedBy=multi-user.target
```

备选 `EnvironmentFile` 内容（`/etc/certwarden/secrets/server.env`，`0600 root`）：

```bash
CERTWARDEN_MASTER_KEY=<base64 of master.key>
```

安装并做静态检查：

```bash
sudo systemctl daemon-reload
sudo systemd-analyze security warden-server.service
```

> `MemoryDenyWriteExecute=true` 对 Go 运行时通常安全；如遇启动失败，先临时注释该项定位，不要直接放弃其他沙箱项。
> 若使用直连 TLS，给 `certwarden` 用户读证书私钥的权限（`0640 root:certwarden`），并确认 `ReadWritePaths` 不包含 `/etc`。

### 2.7 初始化数据库

```bash
sudo -u certwarden warden-server migrate --data-dir /var/lib/certwarden
sudo -u certwarden warden-server migrate --data-dir /var/lib/certwarden   # 幂等，可重复
ls -l /var/lib/certwarden/certwarden.db
```

> 数据库文件、`certs/`、`tmp/` 必须在同一文件系统，保证临时文件 `fsync → rename` 原子切换。SQLite 使用 WAL；不要用普通 `cp` 备份正在写入的库，使用 `warden-server backup`（§2.11）。

### 2.8 TLS 反代（Caddy 或 nginx）

服务端默认只监听 `127.0.0.1:8443`，由反代终止 TLS。**只暴露 agent API 和 health 端点**，不要反代 admin socket。

#### Caddy 示例

```caddy
warden.example.com {
    encode zstd gzip

    @agent {
        path /v1/agent/* /healthz /readyz
    }
    handle @agent {
        reverse_proxy 127.0.0.1:8443 {
            header_up X-Forwarded-Proto {scheme}
            header_up X-Real-IP {remote_host}
        }
    }
    handle {
        respond "not found" 404
    }

    header {
        Strict-Transport-Security "max-age=31536000; includeSubDomains"
        X-Content-Type-Options "nosniff"
        Referrer-Policy "no-referrer"
        -Server
    }
}
```

#### nginx 示例

```nginx
server {
    listen 443 ssl http2;
    server_name warden.example.com;

    ssl_certificate     /etc/letsencrypt/live/warden.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/warden.example.com/privkey.pem;
    ssl_protocols       TLSv1.3;
    ssl_prefer_server_ciphers off;

    # agent API：保留原始 body（PoP 签名覆盖 body，不能被改写）
    location /v1/agent/ {
        proxy_pass         http://127.0.0.1:8443;
        proxy_http_version 1.1;
        proxy_set_header   Host              $host;
        proxy_set_header   X-Real-IP         $remote_addr;
        proxy_set_header   X-Forwarded-For   $proxy_add_x_forwarded_for;
        proxy_set_header   X-Forwarded-Proto $scheme;
        proxy_request_buffering on;
        client_max_body_size 4m;
        proxy_read_timeout 60s;
    }

    location = /healthz { proxy_pass http://127.0.0.1:8443; access_log off; }
    location = /readyz  { proxy_pass http://127.0.0.1:8443; access_log off; }

    location / { return 404; }

    add_header Strict-Transport-Security "max-age=31536000; includeSubDomains" always;
    add_header X-Content-Type-Options nosniff always;
    add_header Referrer-Policy no-referrer always;
}
```

> 如果 agent 只通过 Nexus 访问，可不开公网 443/8443，只在 overlay 上发布 `127.0.0.1:8443`；`public_url` 与 agent 的 `server_url` 使用 Nexus 域名。公网入口是 fallback，不是必需项。
> Caddy 首次自动签发通常需要 80/tcp（HTTP-01）；如果只开 443，请改用 DNS challenge 或预置证书。

### 2.9 启动与验收

```bash
sudo systemctl enable --now warden-server
sudo systemctl status --no-pager warden-server
sudo journalctl -u warden-server -n 100 --no-pager

curl -fsS http://127.0.0.1:8443/healthz
curl -fsS http://127.0.0.1:8443/readyz | jq .
ss -ltnp | grep 8443
```

`/readyz` 应至少覆盖：DB ping、master key 可解密、CA directory 可达、默认 DNS provider 存在（见 `docs/DESIGN.md` §4.4/§4.7）。失败时只返回不含敏感信息的摘要。

管理面仅本机：

```bash
curl --unix-socket /run/certwarden/admin.sock \
  http://localhost/v1/admin/status | jq .
```

### 2.10 管理员引导与首张证书

以下 CLI 为设计契约（以 `--help` 为准）：

```bash
# 1) 注册 DNS provider（凭据按 §2.5 放文件）
sudo -u certwarden warden-server dns add \
  --name cloudflare --type cloudflare --zone example.com \
  --credentials-file /etc/certwarden/secrets/cloudflare.env

# 2) 绑定域名
sudo -u certwarden warden-server domain add \
  --name example.com --zone example.com --provider manual

# 3) 首次签发（manual DNS）
sudo -u certwarden warden-server issue \
  --domains "example.com,*.example.com" --provider manual

# 4) 查看待添加的 TXT 记录
sudo -u certwarden warden-server order show --id ord_...

# 5) 在 DNS 控制台添加 TXT 后确认继续
dig +short TXT _acme-challenge.example.com
sudo -u certwarden warden-server order continue --id ord_...

# 6) 创建 agent + 授权 + 一次性 enroll token
sudo -u certwarden warden-server agent create \
  --name vps-sg-1 --domains "example.com,*.example.com"
```

> `manual` 订单在进程重启后不会续跑；MVP 明确要求重建。生产自动续期请改用 `acmedns`/Cloudflare/RFC2136。
> `agent create` 输出的一次性 token 只显示一次；立即交给节点执行 enroll，避免写入 shell 历史/聊天记录。

### 2.11 备份、恢复与恢复演练

**备份内容**：SQLite 一致性快照 + 证书文件（含 `certs/` 下的加密私钥与版本）+ ACME 账号密钥 + token 签名密钥；**不包含 master key**。看板输出是可再生文件，不进入备份。

```bash
# 生成目录：certwarden 用户可写；最终归档：root 只读目录
sudo install -d -m 0700 -o certwarden -g certwarden /var/backups/certwarden-staging
sudo install -d -m 0700 -o root -g root           /var/backups/certwarden

STAMP=$(date -u +%Y%m%dT%H%M%SZ)
sudo -u certwarden warden-server backup \
  --data-dir /var/lib/certwarden \
  --out "/var/backups/certwarden-staging/certwarden-$STAMP.tar.gz"

# 归档文件由 root 接管，避免运行服务的用户删改历史备份
sudo install -m 0600 -o root -g root \
  "/var/backups/certwarden-staging/certwarden-$STAMP.tar.gz" \
  /var/backups/certwarden/
sudo rm -f "/var/backups/certwarden-staging/certwarden-$STAMP.tar.gz"
```

备份包必须再加密后异地存放（`age`/`restic`/对象存储 SSE 均可）：

```bash
age -r age1... \
  -o "/var/backups/certwarden/certwarden-$STAMP.tar.gz.age" \
  "/var/backups/certwarden/certwarden-$STAMP.tar.gz"
```

systemd timer 示例：

```bash
#!/usr/bin/env bash
# /usr/local/sbin/certwarden-backup.sh  (root:root 0750)
set -euo pipefail
umask 077

DATA=/var/lib/certwarden
STAGING=/var/backups/certwarden-staging
DEST=/var/backups/certwarden
RECIPIENT_FILE=/etc/certwarden/backup-recipient.txt
STAMP=$(date -u +%Y%m%dT%H%M%SZ)

install -d -m 0700 -o certwarden -g certwarden "$STAGING"
install -d -m 0700 -o root -g root "$DEST"

sudo -u certwarden /usr/local/bin/warden-server backup \
  --data-dir "$DATA" --out "$STAGING/certwarden-$STAMP.tar.gz"

# age 公钥放 /etc/certwarden/backup-recipient.txt (0600 root)
age -r "$(cat "$RECIPIENT_FILE")" \
  -o "$DEST/certwarden-$STAMP.tar.gz.age" \
  "$STAGING/certwarden-$STAMP.tar.gz"

rm -f "$STAGING/certwarden-$STAMP.tar.gz"
find "$DEST" -name 'certwarden-*.tar.gz.age' -mtime +30 -delete
```

```ini
# /etc/systemd/system/certwarden-backup.service
[Unit]
Description=certwarden backup

[Service]
Type=oneshot
User=root
ExecStart=/usr/local/sbin/certwarden-backup.sh
```

```ini
# /etc/systemd/system/certwarden-backup.timer
[Unit]
Description=daily certwarden backup

[Timer]
OnCalendar=*-*-* 03:15:00 UTC
Persistent=true
RandomizedDelaySec=10m

[Install]
WantedBy=timers.target
```

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now certwarden-backup.timer
systemctl list-timers certwarden-backup.timer
```

**恢复步骤**（先停止服务，保留现场）：

```bash
sudo systemctl stop warden-server

# 1) 把旧数据目录整体移走，避免残留版本/旧 WAL
sudo mv /var/lib/certwarden "/var/lib/certwarden.pre-restore-$(date -u +%Y%m%dT%H%M%SZ)"
sudo install -d -m 0750 -o certwarden -g certwarden /var/lib/certwarden

# 2) 解包；备份里的 snapshot.db 需要还原为 certwarden.db
sudo tar -xzf /var/backups/certwarden/certwarden-YYYYmmddTHHMMSSZ.tar.gz \
  -C /var/lib/certwarden
sudo mv /var/lib/certwarden/snapshot.db /var/lib/certwarden/certwarden.db
sudo chown -R certwarden:certwarden /var/lib/certwarden

# 3) 从离线介质放回 master key（不要从同一备份包取）
sudo install -m 0600 -o root -g root master.key /etc/certwarden/secrets/master.key

# 4) 迁移 + 校验（校验 current 版本存在且可解密）
sudo -u certwarden warden-server migrate --data-dir /var/lib/certwarden
sudo -u certwarden warden-server verify --config /etc/certwarden/server.yaml

sudo systemctl start warden-server
curl -fsS http://127.0.0.1:8443/readyz | jq .
```

> 备份归档内的数据库文件名是 `snapshot.db`（一致性快照），恢复时必须改名为运行配置使用的 `certwarden.db`。
> 如果备份归档被 `age` 加密，先 `age -d -i key.txt -o backup.tar.gz backup.tar.gz.age` 再解包。
> 每季度至少做一次**完整恢复演练**（含 agent 无需重新 enroll）；备份没有演练等于没有备份。

### 2.12 升级与回滚

```bash
# 升级前：备份 + 保留旧二进制
sudo cp /usr/local/bin/warden-server /usr/local/bin/warden-server.bak
sudo -u certwarden warden-server backup --data-dir /var/lib/certwarden --out /var/backups/certwarden/pre-upgrade.tar.gz

sudo systemctl stop warden-server
sudo install -m 0755 dist/warden-server /usr/local/bin/warden-server
sudo -u certwarden warden-server migrate --data-dir /var/lib/certwarden
sudo systemctl start warden-server
curl -fsS http://127.0.0.1:8443/readyz | jq .
```

回滚：停服 → 放回旧二进制 → 视迁移情况恢复升级前备份 → 启动。**不要假设数据库迁移可逆**；跨版本升级前必须留备份。

### 2.13 防火墙与 SSH 加固

```bash
# UFW 示例
sudo ufw default deny incoming
sudo ufw default allow outgoing
sudo ufw allow 22/tcp
sudo ufw allow 443/tcp          # 反代入口；若只走 Nexus 可不开放
# sudo ufw allow 80/tcp        # Caddy HTTP-01 / ACME 跳转；DNS-01 不需要
# sudo ufw allow 8443/tcp       # 仅直连模式且必须公网时
sudo ufw enable
sudo ufw status verbose
```

- SSH：仅密钥登录，`PermitRootLogin prohibit-password`，`PasswordAuthentication no`，限制可登录用户。
- 安装 `fail2ban`、`unattended-upgrades`、`chrony`。
- 不要把 `admin.sock` 目录挂到任何 Web 根目录；不要给 8443 配公网 admin 路由。
- 反向代理只允许 `/v1/agent/*`、`/healthz`、`/readyz`；其他路径 404。

---

## 3. 节点 agent 部署

### 3.1 前置条件

- 目标服务已安装、配置可 `nginx -t` / `caddy validate` 通过。
- 节点能出站访问 `server_url`（Nexus 优先），时间同步正常。
- 明确证书最终路径与属主：root 服务（nginx master、postfix）通常可直接读 `0600` 私钥；以非 root 运行的 caddy 需要调整属主/组（见 §3.6）。
- 与服务端管理员确认 agent 名称、授权域名和一次性 enroll token。

### 3.2 安装二进制

```bash
sudo install -m 0755 dist/warden-agent /usr/local/bin/warden-agent
warden-agent --help
```

`CGO_ENABLED=0` 构建的静态二进制不依赖目标机 glibc 版本；仍建议与目标架构匹配（`amd64`/`arm64`）。

### 3.3 创建目录

```bash
sudo install -d -m 0755 -o root -g root /etc/certwarden
sudo install -d -m 0700 -o root -g root /var/lib/certwarden-agent
sudo install -d -m 0700 -o root -g root /etc/certwarden/certs
```

- state 目录 0700：包含 refresh token 与本地安装状态。
- 证书目录：私钥 `0600`、证书 `0644`；`files.owner` 可按服务用户调整。
- 不要把 state 目录放进备份的 Web 目录，也不要让普通用户读取。

### 3.4 agent 配置

`/etc/certwarden/agent.yaml`，权限 `0600 root:root`（默认 root 模式）；非 root 模式改为 `0640 root:certwarden`：

```yaml
server_url: "https://warden.example.com"            # 公网反代(443)；Nexus 模式：https://warden.<net>.nexus:8443
fallback_url: "https://warden.example.com"          # 可选，公网 fallback；没有就留空
agent_name: "vps-sg-1"
state_dir: "/var/lib/certwarden-agent"
output_dir: "/etc/certwarden/certs"
check_interval: "6h"
jitter: "10m"
renew_before: "720h"
http_timeout: "30s"

tls:
  ca_file: ""                                      # 私有 CA 时填；公网 CA 留空
  server_name: "warden.example.com"                # 必须与证书 SAN 匹配
  pin_sha256: ""                                   # 可选：SPKI pin

nexus:
  enabled: false                                   # 走 Nexus 时改为 true
  expected_node_id: ""
  use_http_proxy: false
  proxy_url: "http://127.0.0.1:10809"

manage:                                            # 可选；为空表示拉取所有被授权证书
  - "example.com"
  - "*.example.com"

files:
  key_mode: "0600"
  cert_mode: "0644"
  owner: "root:root"                               # caddy 等非 root 服务改成 "<user>:<group>"
  keep_versions: 2

hooks:
  - name: "validate-nginx"
    command: ["nginx", "-t"]
    timeout: "15s"
    on: ["validate"]

  - name: "reload-nginx"
    command: ["systemctl", "reload", "nginx"]
    timeout: "30s"
    on: ["issued", "renewed", "changed"]
```

Caddy 版本把 hooks 换成：

```yaml
hooks:
  - name: "validate-caddy"
    command: ["caddy", "validate", "--config", "/etc/caddy/Caddyfile"]
    timeout: "15s"
    on: ["validate"]
  - name: "reload-caddy"
    command: ["systemctl", "reload", "caddy"]
    timeout: "30s"
    on: ["issued", "renewed", "changed"]
```

> `hooks[].command` 必须是 **argv 数组**，默认 `shell: false`；不要用 `sh -c "..."` 拼接域名/路径。`shell: true` 仅限受控场景，并会被审计/告警。

### 3.5 注册（enroll）

先确认服务端已创建 agent 并拿到一次性 token（`cwe_...`）。在节点上：

```bash
read -rsp 'enroll token: ' CW_TOKEN; echo
sudo warden-agent enroll --config /etc/certwarden/agent.yaml --token "$CW_TOKEN"
unset CW_TOKEN
```

- enroll 成功后状态写入 `state_dir`，refresh token 只落本地 0600 文件，不上传日志。
- 一次性 token 失效/泄露时，让管理员撤销并重新创建 agent。
- 如果节点先启动 systemd 再 enroll，agent 会处于 `UNENROLLED` 并重试；建议先 enroll 再 `enable --now`。

### 3.6 证书落盘与目标服务接线

每个证书的布局：

```text
/etc/certwarden/certs/
└── <cert_id>/
    ├── <version>/
    │   ├── cert.pem
    │   ├── chain.pem
    │   ├── fullchain.pem
    │   ├── privkey.pem
    │   └── meta.json
    └── current -> <version>          # 原子切换的符号链接
```

查看本机 cert_id：

```bash
sudo find /etc/certwarden/certs -maxdepth 2 -name current -printf '%h\n'
```

#### nginx

```nginx
server {
    listen 443 ssl http2;
    server_name example.com;

    ssl_certificate     /etc/certwarden/certs/<cert_id>/current/fullchain.pem;
    ssl_certificate_key /etc/certwarden/certs/<cert_id>/current/privkey.pem;

    # ...
}
```

#### Caddy

```caddy
example.com {
    tls /etc/certwarden/certs/<cert_id>/current/fullchain.pem \
        /etc/certwarden/certs/<cert_id>/current/privkey.pem
    # ...
}
```

- nginx master 以 root 启动，能读 `0600` key；worker 不需要私钥。
- Caddy 通常以 `caddy` 用户运行：把 `files.owner` 改成 `caddy:caddy`，并把 `certs/` 父目录组设为可进入；或使用 `0640` + 服务组。改完先 `caddy validate`。
- agent **不修改**服务配置；只负责把文件放到约定路径并触发 reload。首次接线由人/配置管理完成。
- `current` 是符号链接；重载前 agent 会先跑 `validate` hooks，失败则保留旧版本。

### 3.7 systemd 单元（agent，默认 root）

`/etc/systemd/system/warden-agent.service`：

```ini
[Unit]
Description=certwarden agent
Documentation=https://github.com/medivhc/certwarden
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=root
Group=root
ExecStart=/usr/local/bin/warden-agent run --config /etc/certwarden/agent.yaml
Restart=on-failure
RestartSec=10s
TimeoutStopSec=30s
UMask=0077

NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ProtectHome=true
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectControlGroups=true
RestrictSUIDSGID=true
LockPersonality=true
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6

# 只允许写证书与状态；按实际 hook 需要追加 /etc/nginx /etc/caddy /etc/postfix 等
ReadWritePaths=/etc/certwarden /var/lib/certwarden-agent
StateDirectory=certwarden-agent
StateDirectoryMode=0700

[Install]
WantedBy=multi-user.target
```

> `ProtectSystem=strict` 会把 `/etc` 整体只读；证书写入依赖上面 `ReadWritePaths=/etc/certwarden`。
> 若 hooks 需要写其他目录（例如 postfix 的 map 缓存），把对应路径加入 `ReadWritePaths`，不要直接关掉 `ProtectSystem`。
> 默认 root 是为了写 `/etc` 并 `systemctl reload`；沙箱与 argv hook 是配套约束。

### 3.8 重载钩子（reload hooks）

agent 在证书**指纹变化**或上次 hook 失败时执行 reload；`on` 事件：

| 事件 | 时机 | 典型用途 |
|---|---|---|
| `validate` | staging 写入后、切换 current 前 | `nginx -t`、`caddy validate` |
| `issued` | 首次安装成功 | 首次 reload/通知 |
| `renewed` | 续期产生新版本并安装 | reload |
| `changed` | 任何指纹变化（含首次/续期） | 通用 reload |
| `unchanged` | 每次同步都执行（默认不推荐） | 特殊探活 |
| `rollback` | 回滚到旧版本（可选） | 恢复服务配置 |

Hook 环境变量（只读，供脚本判断）：

```text
CERTWARDEN_EVENT=validate|issued|renewed|changed|unchanged|rollback
CERTWARDEN_CERT_ID=cert_...
CERTWARDEN_DOMAINS=example.com,*.example.com
CERTWARDEN_CERT_PATH=/etc/certwarden/certs/<cert_id>/current/cert.pem
CERTWARDEN_CHAIN_PATH=...
CERTWARDEN_FULLCHAIN_PATH=...
CERTWARDEN_KEY_PATH=...
CERTWARDEN_FINGERPRINT=...
CERTWARDEN_NOT_AFTER=2027-03-10T12:00:00Z
CERTWARDEN_STAGING=1              # validate 阶段为 1
```

行为约束：

- 按声明顺序执行，每个 hook 独立超时；超时杀整个进程组。
- stdout/stderr 截断 4KB 写日志；不打印私钥/token。
- reload 失败：保留新证书（证书本身有效），标记 `DEGRADED`，按 `15s → 1m → 5m` 最多重试 3 次；看板标红，下一次同步继续尝试。
- 默认 `rollback_on_failure: false`；需要回滚时显式开启，并配置 `rollback` hook。
- 常见命令：
  - nginx：`["nginx","-t"]` + `["systemctl","reload","nginx"]`
  - caddy：`["caddy","validate","--config","/etc/caddy/Caddyfile"]` + `["systemctl","reload","caddy"]`
  - postfix：`["systemctl","reload","postfix"]`
  - dovecot：`["systemctl","reload","dovecot"]`
  - haproxy：`["systemctl","reload","haproxy"]`

### 3.9 启动与验收

```bash
# 预检：DNS/TLS/Nexus/权限/时钟
sudo warden-agent doctor --config /etc/certwarden/agent.yaml

# 单次同步（建议先 dry-run）
sudo warden-agent sync --config /etc/certwarden/agent.yaml --dry-run
sudo warden-agent once --config /etc/certwarden/agent.yaml

# 查看本地状态
sudo warden-agent status --config /etc/certwarden/agent.yaml --json | jq .

sudo systemctl enable --now warden-agent
sudo systemctl status --no-pager warden-agent
sudo journalctl -u warden-agent -f
```

验收清单：

```bash
# 证书链与到期时间
sudo find /etc/certwarden/certs -path '*/current/fullchain.pem' \
  -exec openssl x509 -in {} -noout -subject -issuer -enddate \;

# 服务实际使用的证书
echo | openssl s_client -connect 127.0.0.1:443 -servername example.com 2>/dev/null \
  | openssl x509 -noout -subject -enddate

# 重载是否成功
systemctl status nginx --no-pager
```

服务端看板应出现该 agent、证书版本、`last_seen` 与 `reload_status=ok`；若为 `drift`，检查 agent 是否已拉取最新版本。

### 3.10 非 root 运行（可选）

若组织要求 agent 不以 root 运行：

```bash
sudo useradd --system --home-dir /var/lib/certwarden-agent \
  --shell /usr/sbin/nologin certwarden
# 目录属主改为 certwarden；证书目录按服务组授权
sudo chown -R certwarden:certwarden /var/lib/certwarden-agent
```

sudo 白名单（**只允许精确命令**，路径以 `command -v systemctl` 为准）：

```sudoers
# /etc/sudoers.d/certwarden
Defaults:certwarden !requiretty
certwarden ALL=(root) NOPASSWD: /usr/bin/systemctl reload nginx
certwarden ALL=(root) NOPASSWD: /usr/bin/systemctl reload caddy
certwarden ALL=(root) NOPASSWD: /usr/sbin/nginx -t
```

hooks 改成：

```yaml
hooks:
  - name: "reload-nginx"
    command: ["sudo", "-n", "systemctl", "reload", "nginx"]
    timeout: "30s"
    on: ["issued", "renewed", "changed"]
```

systemd 中：

- `User=certwarden`、`Group=certwarden`。
- **移除 `NoNewPrivileges=true`**（否则 sudo setuid 被阻止），并用 sudoers 限制命令；这是安全性与便利性的取舍。
- `ReadWritePaths` 仍只给证书/状态目录；`ProtectSystem=strict` 保留。
- 证书私钥用 `0640` + 服务组，确保目标服务可读；不要 `chmod 0644` 私钥。

### 3.11 升级与卸载

```bash
sudo systemctl stop warden-agent
sudo cp /usr/local/bin/warden-agent /usr/local/bin/warden-agent.bak
sudo install -m 0755 dist/warden-agent /usr/local/bin/warden-agent
sudo systemctl start warden-agent
sudo warden-agent status --config /etc/certwarden/agent.yaml --json | jq .
```

卸载：

```bash
sudo systemctl disable --now warden-agent
sudo rm -f /usr/local/bin/warden-agent
# 配置、state、证书按保留策略处理；删除 state 会导致需要重新 enroll
```

---

## 4. 看板静态页部署

看板与 agent API 分离：只发布**只读**静态文件，不含私钥/token。

### 4.1 由服务端发布

`server.yaml` 的 `dashboard.publish` 指向 page-dir：

```yaml
dashboard:
  enabled: true
  publish:
    mode: "dir"                       # 本地目录；Nexus 用 nexus-page-dir
    dir: "/var/lib/certwarden/dashboard"
    anchor: "certwarden"
```

输出（W-14 目标形态）：

```text
/var/lib/certwarden/dashboard/certwarden/
├── index.html
├── status.json
└── history.json          # 可选
```

```bash
sudo -u certwarden warden-server dashboard publish
```

- 页面生成失败时保留上一版并告警；写入使用临时文件 + rename。
- `status.json` 建议 `Cache-Control: no-store`；页面可 60s 刷新。
- Nexus 模式把同一目录映射到工作区锚点，提交命令失败只告警。

### 4.2 原型页

仓库 `dashboard/` 是纯前端原型（`index.html` + `styles.css` + `app.js` + 示例 `status.json`），无外部依赖。用于预览/评审：

```bash
cd dashboard
python3 -m http.server 8080
# http://127.0.0.1:8080/
```

正式发布时把静态资源与真实 `status.json` 一起放入 page-dir；或由 W-14 的 `Render` 用 `go:embed` 生成等价单文件页面。

### 4.3 反向代理托管

```caddy
dashboard.example.com {
    root * /var/lib/certwarden/dashboard/certwarden
    file_server
    header {
        Cache-Control "no-store"
        X-Content-Type-Options "nosniff"
        Referrer-Policy "no-referrer"
    }
    # 公网托管建议加 basic_auth / IP allowlist
}
```

安全：

- 看板不包含密钥，但域名清单可能敏感；公网托管时加认证/allowlist，或只通过 Nexus 工作区 ACL 暴露。
- 不要与 agent API 同域混用；不要让看板路径可写。
- 若使用 `dashboard.redact_domains`（后续功能），按需开启先脱敏再发布。

---

## 5. 日常运维

### 5.1 健康检查

```bash
curl -fsS http://127.0.0.1:8443/healthz
curl -fsS http://127.0.0.1:8443/readyz | jq .
sudo systemctl status warden-server --no-pager
sudo journalctl -u warden-server --since '1 hour ago' --no-pager
```

Prometheus 指标（W-14/telemetry 目标）：`certwarden_certificate_expiry_seconds`、续期成功/失败计数、agent 在线数、队列长度。看板不是唯一告警通道。

### 5.2 首次签发与手动 DNS

```bash
warden-server issue --domains "example.com,*.example.com" --provider manual
warden-server order show --id ord_...
# 在 DNS 控制台添加 _acme-challenge 的 TXT，等待传播
warden-server order continue --id ord_...
```

- 手动订单不能自动续期；要无人值守，必须部署 `acme-dns` CNAME 委派、Cloudflare 或 RFC2136。
- 进程重启后手动订单失败，需要重建；这是设计边界，不是 bug。

### 5.3 续期与强制续期

```bash
# 查看即将到期
warden-server cert list --expiring 30d

# 强制续期（幂等键由 CLI 生成）
warden-server cert renew --id cert_...
```

调度器每 5 分钟扫描 `not_after < now + 30d`（或 ARI 窗口）；agent 每 6 小时带 jitter 拉取。续期失败按 `15m → 1h → 6h → 24h` 退避并告警。

### 5.4 agent 管理

```bash
# 追加授权
warden-server agent grant --id agt_... --domains "api.example.net"

# 撤销：旧 token 立即失效；agent 保留旧证书并告警
warden-server agent revoke --id agt_...

# 审计
warden-server audit --since 24h
```

agent 被撤销后不会删除本地证书（避免服务中断），但会进入 `UNAUTHORIZED`，停止高频重试。

### 5.5 密钥轮换

```bash
# 先备份 + 确认恢复演练可用
warden-server keys rotate-token
warden-server keys rotate-master     # 生成新 key_id，重加密所有私钥/账号 key
```

- master key 轮换期间保留旧 key 直到重加密完成；不要把旧 key 与备份一起丢弃。
- token 签名 key 轮换要保持 access token 短期有效（15m）。

### 5.6 日志与审计

- 服务端：`journalctl -u warden-server`，JSON/slog；审计事件不进普通 debug 日志。
- agent：`journalctl -u warden-agent`；hook stdout/stderr 截断 4KB。
- 日志不得出现私钥、refresh token、DNS API key、Authorization 原文。
- 建议日志保留 30 天，审计保留更久；导出到集中日志时继续脱敏。

---

## 6. 故障排查

| 症状 | 可能原因 | 处理 |
|---|---|---|
| `warden-server serve` 返回 `not implemented` | 当前仓库仍是骨架 | 使用含 W-12/W-13/W-14 的发布版本；本文为目标形态 |
| `readyz` 失败：master key | key 缺失/权限/格式错 | 检查 `/etc/certwarden/secrets/master.key` 0600、base64 32B；credential 路径是否正确 |
| `readyz` 失败：DB/磁盘 | 数据目录权限/磁盘满 | `df -h`、`journalctl`；确认 `certwarden` 可写 `/var/lib/certwarden` |
| agent 401 `bad_signature` | 时钟偏差/代理改写 body/重复 nonce | `chrony` 校时；反代不要改 body；确认请求未重放 |
| agent 401 `token_expired` | access token 15m 过期 | agent 应自动 refresh；检查 refresh token 状态与网络 |
| agent 403 `domain_not_granted` | grant 不含该 SAN | `agent grant` 补授权；检查 `manage` 过滤是否过窄 |
| agent 403 `agent_revoked` | 被撤销 | 管理员重新创建 agent + 重新 enroll |
| DNS-01 超时 | TXT 未传播/权限不足/manual 未确认 | `dig +short TXT _acme-challenge.<domain>`；检查 provider zone/token；manual 订单 `order continue` |
| `nginx -t` 失败 | validate hook 指向 staging/路径错误 | 看 agent 日志；保持 current 旧版本；修正后 `sync` |
| `reload failed` | 服务配置错/权限/服务未运行 | `systemctl status nginx`、`journalctl -u nginx`；手工执行 hook 命令定位 |
| 看板 `drift` | agent 未拉取最新版本/重载失败 | 看 agent `status --json`，手动 `once`；检查网络与 grant |
| 看板 `expired` | 续期连续失败 | `order show`/`audit`；修 DNS 后强制 `cert renew`；manual 模式需人工 |
| 看板空白 | 用 `file://` 打开/`status.json` 404 | 用 HTTP 静态服务器或反代；检查 page-dir/nginx 路径与 CSP |
| 502 / 无法连接 8443 | server 未监听/反代目标错 | `ss -ltnp \| grep 8443`；检查 `listen`、`public_url`、反代 upstream |
| agent 无证书 | grant/manage/尚未 enroll | 服务端 `agent create`；节点 `status`；检查 `manage` |
| 证书服务读取失败 | 文件属主/模式/`ProtectSystem` | 按 §3.6 设置 owner/group/mode；确认 `ReadWritePaths` |
| 时间漂移告警 | NTP 未同步 | 安装/启用 `chrony`；检查 `timedatectl` |
| 备份恢复后 agent 401 | refresh token 未恢复/DB 回退 | 恢复完整数据目录；必要时重新 enroll（设计上恢复后无需重 enroll） |

常用定位命令：

```bash
# 服务端
sudo systemctl status warden-server --no-pager
sudo journalctl -u warden-server -n 200 --no-pager
curl -fsS http://127.0.0.1:8443/readyz | jq .

# agent
sudo systemctl status warden-agent --no-pager
sudo journalctl -u warden-agent -n 200 --no-pager
sudo warden-agent doctor --config /etc/certwarden/agent.yaml
sudo warden-agent status --config /etc/certwarden/agent.yaml --json | jq .

# TLS
openssl s_client -connect warden.example.com:443 -servername warden.example.com </dev/null 2>/dev/null \
  | openssl x509 -noout -subject -issuer -enddate

# 证书目录
sudo find /etc/certwarden/certs -maxdepth 3 -type f -o -type l | sort
```

---

## 7. 安全清单（上线前逐项确认）

- [ ] 管理面只走 Unix socket；公网只暴露 agent API 与 health。
- [ ] TLS 1.3（或至少 1.2）+ 有效证书；HSTS；反代不改写请求 body。
- [ ] SSH 仅密钥、禁密码/root 密码登录；防火墙默认拒绝；fail2ban。
- [ ] master key 0600，离线双份，与数据备份分开；未进 Git/YAML/日志。
- [ ] DNS/ACME 凭据文件 0600/0640，按 zone 最小权限。
- [ ] `encrypt_bundles=true`；生产禁止明文 bundle。
- [ ] agent 默认 root 时启用 systemd 沙箱；hooks 只用 argv + timeout，禁用 shell。
- [ ] 非 root 方案使用精确 sudoers，且移除 `NoNewPrivileges`。
- [ ] 证书私钥 0600（或 0640 + 最小服务组），目录 0700/0750；不跟随符号链接。
- [ ] 每日加密备份 + 每季度恢复演练；备份不含 master key。
- [ ] NTP/chrony 正常，token skew ≤ 120s。
- [ ] 审计开启；日志脱敏；保留期满足要求。
- [ ] Nexus 模式 ACL 只允许 agent 节点；未发布 admin/看板写路径。
- [ ] 看板公网托管有认证/allowlist；`status.json` 不含密钥。
- [ ] 升级前备份；staging 先验证；保留回滚二进制。
- [ ] `systemd-analyze security` 检查服务端/agent 单元。
- [ ] `go build ./... && go vet ./... && go test ./...` 通过。

---

## 8. 附录

### 8.1 路径与权限速查

| 路径 | 属主/模式 | 说明 |
|---|---|---|
| `/usr/local/bin/warden-server` | root:root 0755 | 服务端二进制 |
| `/usr/local/bin/warden-agent` | root:root 0755 | agent 二进制 |
| `/etc/certwarden/server.yaml` | root:certwarden 0640 | 不含明文密钥 |
| `/etc/certwarden/agent.yaml` | root:root 0600；非 root 模式 root:certwarden 0640 | agent 配置 |
| `/etc/certwarden/secrets/` | root:certwarden 0750 | master key/凭据；组可遍历，文件按需 0600/0640 |
| `/etc/certwarden/secrets/master.key` | root:root 0600 | **离线另存** |
| `/var/lib/certwarden/` | certwarden:certwarden 0750 | DB/证书/看板 |
| `/var/lib/certwarden-agent/` | root:root 0700 | state/refresh token |
| `/etc/certwarden/certs/` | root:root 0700（按服务组调整） | current 符号链接 |
| `/run/certwarden/admin.sock` | certwarden:certwarden 0600 | 管理面 |

### 8.2 端口

| 端口 | 方向 | 用途 |
|---|---|---|
| 22/tcp | 入站 | SSH（密钥） |
| 443/tcp | 入站 | 反代 TLS（agent API 或看板） |
| 8443/tcp | 入站（可选） | 直连 agent API；默认只监听 loopback |
| 80/tcp | 入站（可选） | HTTP-01 / ACME 跳转；DNS-01 不需要 |
| 出站 443 | 出站 | ACME CA、DNS provider、Nexus |
| 出站 8443 | 出站 | agent → server |

### 8.3 CLI 速查

```text
# 服务端（目标形态）
warden-server serve --config /etc/certwarden/server.yaml
warden-server migrate --data-dir /var/lib/certwarden
warden-server verify --config /etc/certwarden/server.yaml
warden-server backup --data-dir /var/lib/certwarden --out /backup/certwarden.tar.gz
warden-server agent create --name <name> --domains "<domains>"
warden-server agent grant --id <agent_id> --domains "<domains>"
warden-server agent revoke --id <agent_id>
warden-server issue --domains "<domains>" --provider <provider>
warden-server order show --id <order_id>
warden-server order continue --id <order_id>
warden-server cert list --expiring 30d
warden-server cert renew --id <cert_id>
warden-server dashboard publish
warden-server audit --since 24h

# agent（目标形态）
warden-agent run --config /etc/certwarden/agent.yaml
warden-agent once --config /etc/certwarden/agent.yaml
warden-agent enroll --config /etc/certwarden/agent.yaml --token <token>
warden-agent doctor --config /etc/certwarden/agent.yaml
warden-agent status --config /etc/certwarden/agent.yaml --json
warden-agent sync --config /etc/certwarden/agent.yaml --dry-run
warden-agent version
```

### 8.4 systemd 沙箱验证

```bash
systemd-analyze security warden-server.service
systemd-analyze security warden-agent.service
systemd-analyze verify /etc/systemd/system/warden-server.service
systemd-analyze verify /etc/systemd/system/warden-agent.service
```

### 8.5 参考

- `docs/DESIGN.md`：§4 服务端、§5 仓库/加密/备份、§7 agent、§8 看板、§10 测试/G1。
- `docs/coordinator/00-overview.md`：阶段与工作包。
- `dashboard/README.md`：看板静态页原型与数据契约。
- lego DNS provider 文档：<https://go-acme.github.io/lego/dns/>
- Nexus 用户手册：`/home/appen/Nexus/docs/USER_MANUAL.md`（按本机实际路径）。
