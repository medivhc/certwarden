# certwarden 5 分钟快速上手

> 适用版本：`v1.0.0`（以仓库根目录 [`VERSION`](../VERSION) 为准）。
> 目标：**不装 systemd、不需要 root、不访问公网 ACME**，在本机 `/tmp` 下跑通
> “签发 → 续期 → 备份 → 恢复 → 校验”，再启动分发 API 并把证书拉到节点 agent。
>
> 全部命令都在仓库根目录执行。示例输出来自一次真实运行；证书 ID、时间戳、耗时和
> 磁盘余量每次会不同。第一次构建约 1 分钟，之后整套流程约 1–2 分钟。

## 0. 五分钟路线图

| 步骤 | 做什么 | 预计耗时 | 你会看到的证据 |
|---|---|---|---|
| 1 | 构建 `warden-server` / `warden-agent` | 约 60 秒（首次） | 两个 `v1.0.0` 版本号 |
| 2 | `warden-server drill` 跑完整证书生命周期 | 约 1–10 秒 | `certwarden drill: OK`，8/8 步成功 |
| 3 | `verify` 校验演练产物 | 约 1 秒 | `recovery check: OK`，证书 150 days left（模拟时钟） |
| 4 | 启动 `serve`，创建并注册一个节点 agent | 约 60 秒 | `enrolled agent ...` 与本地证书文件 |
| 5 | 清理临时目录 | 约 1 秒 | 无残留进程/目录 |

只需要验证“能不能跑”时，完成第 1–3 步即可；第 4 步演示真实的证书分发链路。

## 1. 前置条件

- Linux；本文以 Linux 为例。`warden-server` 官方只交付 Linux；`warden-agent` 另支持
  Windows 与 Android/Termux，见 [`PLATFORMS.md`](PLATFORMS.md)。
- Go 1.26.x（`go.mod` 要求 `go 1.26.0`，`toolchain go1.26.12`）。
- `make`、`git`、`curl`。
- 约 1 GiB 可用磁盘；`doctor` 默认建议至少 2 GiB，小磁盘主机可加
  `--disk-min-free 128MiB --disk-warn-free 256MiB`。
- 端口 `18443` 空闲（示例端口，避免与默认 `8443` 冲突）。

```bash
go version
```

```text
go version go1.26.12 linux/amd64
```

如果 Go 不在 `PATH`，先按安装方式导出，例如：

```bash
export PATH=/usr/local/go/bin:$PATH
```

## 2. 构建并确认版本（约 1 分钟）

```bash
make build
```

```text
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=v1.0.0" -o bin/warden-server ./cmd/warden-server
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=v1.0.0" -o bin/warden-agent ./cmd/warden-agent
```

确认两个二进制可用：

```bash
./bin/warden-server version
./bin/warden-agent version
```

```text
warden-server v1.0.0
warden-agent v1.0.0
```

> 构建版本来自仓库根目录 `VERSION`，`make build` 会自动注入；不需要手工改 `-ldflags`。
> 想先看命令总览可运行 `./bin/warden-server help` 或 `./bin/warden-server help drill`。

## 3. 一条命令跑通证书全链路（约 1–10 秒）

`drill` 使用本地临时 CA，不访问公网、不需要 DNS 凭据，也不会写生产目录。它依次完成：
生成 master key → 建库 → 签发 5 天证书 → 把调度时钟推进到续期窗口后续期（新证书有效期
90 天，按模拟时间计算；默认 1 轮，`--renewals N` 可做多轮轮换）→ 渲染指标 → 备份 → 恢复 → 校验。

```bash
export CERTWARDEN_TRACE=off
./bin/warden-server drill --work-dir /tmp/cw-quick/drill --domain quickstart.example
```

```text
==> drill: starting offline certificate lifecycle
==> drill: using work directory /tmp/cw-quick/drill
  [ok] master-key         0ms
  [ok] migrate          479ms
  [ok] issue           1500ms  cert_a7c274585f3a445ca5ec v1 (certwarden drill CA)
  [ok] renew            456ms  1 -> 2 (1 round(s), simulated 2027-02-11T04:19:25Z; 1 CA(s), 0 rotation(s), 0 fallback(s))
  [ok] metrics            0ms  renewal and expiry series present
  [ok] backup          1149ms  11 files
  [ok] restore         4505ms  12 files
  [ok] verify            70ms  1 certificate(s)
certwarden drill: OK
  work dir:   /tmp/cw-quick/drill
  data dir:   /tmp/cw-quick/drill/data
  restore:    /tmp/cw-quick/drill/restored
  backup:     /tmp/cw-quick/drill/certwarden-backup.tar.gz
  domain:     quickstart.example
  certificate: cert_a7c274585f3a445ca5ec (v1 -> v2)
  CA pool:    1 (rotations 0, fallbacks 0)
  artifacts:  kept
  duration:   8.692s
  steps:      8/8 succeeded
```

几个要点：

- 显式指定 `--work-dir` 时目录**不会自动删除**，正好留给下一步复用；不指定时使用临时目录并在成功后清理。
- 生成的 master key 在 `/tmp/cw-quick/drill/master.key`；证书数据在 `/tmp/cw-quick/drill/data`。
- 需要脚本消费结果时加 `--json`，stdout 会输出单个 JSON 文档（包含 `steps[]`、`certificate_id`、
  `initial_version`、`renewed_version`、`backup_files` 等字段），进度仍在 stderr。

## 4. 校验演练产物

```bash
./bin/warden-server verify \
  --data-dir /tmp/cw-quick/drill/data \
  --master-key /tmp/cw-quick/drill/master.key
```

```text
==> verify: checking /tmp/cw-quick/drill/data
recovery check: OK
  data dir: /tmp/cw-quick/drill/data
  database: /tmp/cw-quick/drill/data/certwarden.db (schema 2)
  certificates: 1, signing keys: 0
  cert_a7c274585f3a445ca5ec quickstart.example v2: ok (expires 2027-05-12T04:19:25Z, 150 days left)
  warning: token-signing directory contains no keys
```

`recovery check: OK` 且退出码为 `0` 即表示数据库、证书文件、私钥解密、SAN、链和有效期均通过。
`token-signing directory contains no keys` 是因为还没有启动 `serve`，下一步会创建。
完整的 `verify --json`、恢复和过期策略见 [`CLI.md`](CLI.md) §6–§7。

## 5. 启动分发 API，把证书拉到 agent（约 1 分钟）

这一步复用第 3 步的演练数据：`serve` 只读取现有证书库，不会自动签发新证书。
端口用 `18443`，admin API 走本地 Unix socket，不绑定网络。

### 5.1 写一份最小服务端配置

```bash
mkdir -p /tmp/cw-quick
cat > /tmp/cw-quick/server.yaml <<'YAML'
listen: "127.0.0.1:18443"
public_url: "http://127.0.0.1:18443"
data_dir: "/tmp/cw-quick/drill/data"
admin_socket: "/tmp/cw-quick/admin.sock"
tls:
  min_version: "1.3"
distribution:
  token_ttl: "15m"
  refresh_ttl: "720h"
  enroll_ttl: "24h"
  encrypt_bundles: true
  request_signature_skew: "120s"
alerts:
  webhook_url: ""
YAML
```

### 5.2 启动服务并等待 admin socket

```bash
./bin/warden-server serve \
  --config /tmp/cw-quick/server.yaml \
  --master-key /tmp/cw-quick/drill/master.key \
  > /tmp/cw-quick/serve.log 2>&1 &
echo $! > /tmp/cw-quick/server.pid
for i in $(seq 1 50); do
  [ -S /tmp/cw-quick/admin.sock ] && break
  sleep 0.1
done
ls -l /tmp/cw-quick/admin.sock
```

```text
srw------- 1 root root 0 Dec 12 12:19 /tmp/cw-quick/admin.sock
```

> 权限位 `srw-------` 表示只有当前用户能访问；生产环境请用 service 用户运行，见
> [`DEPLOY.md`](DEPLOY.md)。服务日志在 `/tmp/cw-quick/serve.log`。

确认服务端已加载演练证书：

```bash
curl --unix-socket /tmp/cw-quick/admin.sock -sS http://localhost/v1/admin/status
```

```text
{"version":"v1.0.0","time":"2026-12-12T04:19:38.756916323Z","uptime_seconds":0,"agents":0,"certificates":1}
```

### 5.3 创建节点与一次性注册令牌

`grants` 是允许该节点拉取的域名，必须覆盖证书的 SAN（`drill --domain quickstart.example`
会生成 `quickstart.example` 和 `www.quickstart.example`）。

```bash
curl --unix-socket /tmp/cw-quick/admin.sock -sS \
  -H 'Content-Type: application/json' \
  -d '{"name":"quickstart-node","grants":["quickstart.example","www.quickstart.example"]}' \
  http://localhost/v1/admin/agents | tee /tmp/cw-quick/agent.json
```

```text
{"agent_id":"agt_22c3b66a91303cd9cad7a36d","name":"quickstart-node","enroll_token":"cwe_JIIIz3bp2DgOHVghXMjZs7p8ertt_Xy61A0l6y9Djsc","enroll_expires_at":"2026-12-13T04:19:38.762093666Z","grants":["quickstart.example","www.quickstart.example"]}
```

`enroll_token` 只显示一次，注册后即失效。下面从响应里取出它（不依赖 `jq`）：

```bash
TOKEN=$(sed -n 's/.*"enroll_token":"\([^"]*\)".*/\1/p' /tmp/cw-quick/agent.json)
echo "token length: ${#TOKEN}"
```

```text
token length: 47
```

### 5.4 写 agent 配置并注册

```bash
cat > /tmp/cw-quick/agent.yaml <<'YAML'
server_url: "http://127.0.0.1:18443"
agent_name: "quickstart-node"
state_dir: "/tmp/cw-quick/agent-state"
output_dir: "/tmp/cw-quick/agent-certs"
check_interval: "6h"
jitter: "10m"
renew_before: "720h"
http_timeout: "30s"
files:
  key_mode: "0600"
  cert_mode: "0644"
  owner: ""
  keep_versions: 2
YAML
```

> `owner: ""` 表示不执行 chown，适合非 root 的本地演示；生产环境按运行用户设置，
> 见 [`deploy/examples/agent.yaml`](../deploy/examples/agent.yaml)。

注册并立即同步一次：

```bash
./bin/warden-agent enroll --config /tmp/cw-quick/agent.yaml --token "$TOKEN"
./bin/warden-agent once --config /tmp/cw-quick/agent.yaml
```

```text
enrolled agent agt_22c3b66a91303cd9cad7a36d (quickstart-node); next run: warden-agent run
```

`once` 成功时没有输出且退出码为 `0`，这是正常行为；证书与状态写入本地目录。

查看状态与预检：

```bash
./bin/warden-agent status --config /tmp/cw-quick/agent.yaml
./bin/warden-agent doctor --config /tmp/cw-quick/agent.yaml
```

```text
{
  "access_expiry": "2026-12-12T04:34:38.860092048Z",
  "agent_id": "agt_22c3b66a91303cd9cad7a36d",
  "certificates": {
    "cert_a7c274585f3a445ca5ec": {
      "version": 2,
      "fingerprint": "b466733cb0215d560992384d2b279ce0e51d6cb2d0689fd41e25dc7c8e01bdad",
      "bundle_etag": "\"v2-b466733cb0215d560992384d2b279ce0e51d6cb2d0689fd41e25dc7c8e01bdad\"",
      "installed_at": "2026-12-12T04:19:38.876651968Z",
      "reload_ok": true
    }
  },
  "enrolled": true
}
agent doctor: ok (server http://127.0.0.1:18443, output /tmp/cw-quick/agent-certs)
```

检查落盘结果：每个版本一个目录，`current` 指向当前版本。

```bash
find /tmp/cw-quick/agent-certs -maxdepth 3 | sort
```

```text
/tmp/cw-quick/agent-certs
/tmp/cw-quick/agent-certs/cert_a7c274585f3a445ca5ec
/tmp/cw-quick/agent-certs/cert_a7c274585f3a445ca5ec/2
/tmp/cw-quick/agent-certs/cert_a7c274585f3a445ca5ec/2/cert.pem
/tmp/cw-quick/agent-certs/cert_a7c274585f3a445ca5ec/2/chain.pem
/tmp/cw-quick/agent-certs/cert_a7c274585f3a445ca5ec/2/fullchain.pem
/tmp/cw-quick/agent-certs/cert_a7c274585f3a445ca5ec/2/meta.json
/tmp/cw-quick/agent-certs/cert_a7c274585f3a445ca5ec/2/privkey.pem
/tmp/cw-quick/agent-certs/cert_a7c274585f3a445ca5ec/current
/tmp/cw-quick/agent-certs/.staging
```

`current` 目录/链接里包含 `cert.pem`、`chain.pem`、`fullchain.pem`、`privkey.pem` 和 `meta.json`。
后续可把 nginx/Caddy 指向该路径，并用 `hooks` 做 reload；见 [`deploy/README.md`](../deploy/README.md)。

## 6. 清理

```bash
kill "$(cat /tmp/cw-quick/server.pid)" 2>/dev/null
wait "$(cat /tmp/cw-quick/server.pid)" 2>/dev/null
rm -rf /tmp/cw-quick
```

`serve` 会优雅关闭并删除 Unix socket。若进程没有退出，先看 `/tmp/cw-quick/serve.log`，
再 `kill -TERM`；不要直接删除 socket 文件来“修复”服务。

## 7. 下一步

| 想做 | 去哪里 |
|---|---|
| 用本地 Pebble 验证真实 ACME 签发/续期（需要 Docker） | `make pebble-integration` |
| 接入真实 Let's Encrypt（HTTP-01 或 DNS-01） | [`REAL-ACME-SMOKE.md`](REAL-ACME-SMOKE.md) + [`DEPLOY.md`](DEPLOY.md) §7 + `deploy/examples/server.yaml` |
| 生产安装、systemd、Caddy、升级/回滚 | [`DEPLOY.md`](DEPLOY.md) |
| Windows 服务、Android/Termux、平台差异 | [`PLATFORMS.md`](PLATFORMS.md) |
| 一条命令验证已安装的 serve + agent + 指标 + 告警 | `make verify-deployment`，见 [`GA-ITERATION.md`](GA-ITERATION.md) |
| 命令、flag、退出码、JSON 字段 | [`CLI.md`](CLI.md) |
| 安装/运行/证书分发常见问题 | [`FAQ.md`](FAQ.md) |
| on-call 巡检、故障处置、CA 断连/磁盘满/时钟偏移/续期风暴演练 | [`RUNBOOK.md`](RUNBOOK.md) |
| Prometheus 指标与告警规则 | [`MONITORING.md`](MONITORING.md) |
| 发布产物、校验与检查清单 | [`RELEASE.md`](RELEASE.md)、[`../RELEASE-CHECKLIST.md`](../RELEASE-CHECKLIST.md) |
| 备份/恢复/演练脚本 | [`deploy/README.md`](../deploy/README.md) |

## 8. 五分钟内没跑通？

### 8.1 常见错误速查

| 现象 | 原因 | 处理 |
|---|---|---|
| `config: /tmp/cw-quick/server.yaml: open ... no such file or directory` | 还没写配置或 `--config` 路径不对 | 按 §5.1 创建配置；错误后的 `hint:` 会指向 `deploy/examples/server.yaml` |
| `listen tcp 127.0.0.1:18443: bind: address already in use` | 端口被占用 | 停掉旧 `serve`，或同时修改 `server.yaml` 的 `listen` 与 agent 的 `server_url` |
| `enroll: --token or CERTWARDEN_ENROLL_TOKEN is required` | `TOKEN` 提取为空 | 确认 `/tmp/cw-quick/agent.json` 含 `enroll_token`，重新执行 §5.3 的 `sed` 命令 |
| `agent: no active session; enroll first` | 未注册，或 `state_dir` 与注册时不一致 | 用新的 `enroll_token` 重新 `enroll`；确认 agent 配置的 `state_dir` 没变 |
| `agent: server 401 unauthenticated` | token 过期、被撤销或系统时钟偏移 | 重新创建 agent 并 `enroll`；用 `date -u` 检查时钟 |
| `agent: server 403 domain_not_granted` | `grants` 没覆盖证书 SAN（含 `www.`） | 重新创建 agent 时补全域名，或通过 admin API 追加授权 |
| `curl: (7) Couldn't connect to server` | `serve` 未启动或 socket 路径不一致 | 看 `tail -n 50 /tmp/cw-quick/serve.log`；确认 `admin_socket` 路径 |
| `doctor` 报 `master-key`/`data-dir` `[FAIL]` | 路径写错或演练没成功 | 确认使用 `/tmp/cw-quick/drill/data` 与 `/tmp/cw-quick/drill/master.key` |
| `disk: 可用空间仅 ...，低于 512.0 MiB` | 本机磁盘余量不足（默认 `--disk-min-free 512MiB`） | 清理空间，或显式调低阈值：`--disk-min-free 128MiB --disk-warn-free 256MiB` |

本教程不配置 `acme.cas`，因此不会出现 ACME 订单错误。启用真实签发后，如果看到
`acme.email is required`、`dns.default_provider is required` 或 `order ... failed`，
按 [`REAL-ACME-SMOKE.md`](REAL-ACME-SMOKE.md)、[`../README.md`](../README.md#启用真实-acme-签发)
与 [`DEPLOY.md`](DEPLOY.md) §2.4 检查配置，或先用 `make pebble-integration` 在本地验证链路。

### 8.2 收集诊断信息

先看 [`FAQ.md`](FAQ.md) 的“常见故障排查表”，再按下面的顺序收集信息：

```bash
./bin/warden-server version
./bin/warden-server doctor --data-dir /tmp/cw-quick/drill/data --master-key /tmp/cw-quick/drill/master.key --backup-dir ""
tail -n 50 /tmp/cw-quick/serve.log
```

`doctor` 的 `[WARN]` 通常不影响继续上手；`[FAIL]` 才需要处理。若 `drill` 本身失败，
优先确认 `VERSION`、Go 版本和磁盘余量，并附上完整 stdout/stderr 提 issue。
