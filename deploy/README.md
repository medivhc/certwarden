# certwarden 部署工件

本目录提供可复制的 systemd、容器、备份/演练脚本和示例配置。完整部署步骤与故障排查见 [`../docs/DEPLOY.md`](../docs/DEPLOY.md)。

> **实现状态**：`serve`、`warden-agent` 仍为仓库骨架；`migrate`、`backup`、`restore`、`restore-drill`、`verify`、`alert-test` 已实现。请以 release notes 为准，先在 staging 跑通。

```text
deploy/
├── docker/
│   ├── compose.yaml          # 服务端 + 可选 agent profile
│   └── entrypoint.sh         # 按 CERTWARDEN_ROLE 选择二进制
├── examples/
│   ├── server.yaml           # 服务端目标配置（含 alerts）
│   ├── agent.yaml            # agent 目标配置
│   ├── backup.env.example
│   └── restore-drill.env.example
├── scripts/
│   ├── certwarden-backup.sh
│   └── certwarden-restore-drill.sh
├── secrets/                  # 本地密钥，git 忽略
└── systemd/
    ├── certwarden-server.service
    ├── certwarden-agent.service
    ├── certwarden-backup.{service,timer}
    └── certwarden-restore-drill.{service,timer}
```

## 1. 裸机 systemd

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
# 或者从离线保管介质恢复已有 master key；首次生成见 docs/DEPLOY.md §2.3。
# 注意：已有加密数据时不要重新生成，否则旧私钥无法解密。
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

## 3. 告警自检

`alert-test` 会同步发送一条合成事件，直接暴露 webhook 的鉴权、网络和格式问题：

```bash
# 只打印 payload，不发请求
warden-server alert-test --dry-run

# 发送到 ntfy / 自建网关
warden-server alert-test \
  --url https://ntfy.example.com/certwarden \
  --header 'Authorization: Bearer tk_...' \
  --days-left 5
```

生产配置仍使用 `server.yaml` 的 `alerts` 段；字段和 payload 见 `docs/DEPLOY.md` 第 5 章。

## 4. 升级检查

```bash
make check                 # gofmt + vet + go test
make build                 # bin/warden-server、bin/warden-agent
docker build --build-arg VERSION=$(git describe --tags --always) -t certwarden:$(git describe --tags --always) .
```
