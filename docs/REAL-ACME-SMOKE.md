# 真实 ACME 冒烟验收（staging）

> 适用版本：以仓库根目录 [`VERSION`](../VERSION) 为准。
> 目标：用**真实公网 ACME staging CA + staging 域名**完成一次“注册账户 → 发起订单 →
> HTTP-01/DNS-01 挑战 → 证书入库 → 校验 → 分发到 agent”的冒烟，并留下可复核的证据。
>
> 这是 [`DEPLOY.md`](DEPLOY.md) §7“轨道 B”的详细操作页。它和下面两条离线链路不是一回事：
>
> | 方式 | 是否走 ACME 协议 | 是否访问公网 CA | 是否验证真实域名/DNS/80 端口 |
> |---|---|---|---|
> | `warden-server drill` | 否（进程内本地 CA） | 否 | 否 |
> | `make pebble-integration` | 是（本地 Pebble） | 否 | 否 |
> | 本文（真实 staging） | 是 | 是（Let's Encrypt staging 等） | 是 |
>
> **不要**把本地 CA 或 Pebble 的结果当成公网证书已经签发；也不要把 staging 证书导入生产信任链。

## 1. 前置条件

- Linux 主机或一次性 staging VM；`warden-server` 官方只交付 Linux。
- 一台可被公网访问的 staging 主机，或可让 CA 访问的 80 端口（HTTP-01）；DNS-01 则只需要
  可写 TXT 的 DNS provider API。
- 一个**只用于验收**的 staging 域名（例如 `cw-smoke.example.com`）。不要直接用生产主域。
- 出站 HTTPS（443）可达 ACME directory；系统时间由 NTP 同步。
- 已构建的二进制和发布包版本：

```bash
cat VERSION
make build
./bin/warden-server version
./bin/warden-agent version
```

- 准备好 `sqlite3`（可选，但强烈建议，用于直接查看订单/证书状态）；没有它也可用
  `warden-server verify`、`/metrics` 和日志完成判定。
- 凭据只放在文件或 systemd credential 中，**不要写进 YAML 或本文命令历史**。

记录本次冒烟元数据：

```bash
cat > /var/tmp/cw-acme-smoke.env <<'EOF'
export WORK=/var/tmp/cw-acme-smoke
export DATA="$WORK/data"
export KEY="$WORK/master.key"
export SOCK="$WORK/admin.sock"
export STAGING_DOMAIN="cw-smoke.example.com"
export ACME_EMAIL="ops@example.com"
EOF
. /var/tmp/cw-acme-smoke.env
mkdir -p "$WORK"
printf 'version=%s\ncommit=%s\ndate=%s\n' \
  "$(cat VERSION)" "$(git rev-parse --short HEAD 2>/dev/null || echo packaged)" \
  "$(date -u +%Y-%m-%dT%H:%M:%SZ)" | tee "$WORK/record.txt"
```

## 2. 选择挑战类型

| 场景 | 选择 | 必须满足 |
|---|---|---|
| 单域名/普通 SAN，主机有公网 80 | `http-01` | staging 域名 A/AAAA 指向本机；80 端口可达；`http01_interface` 不能只绑 loopback |
| 通配符（`*.example.com`） | `dns-01` | DNS provider 能无人值守写 TXT；`manual` 只能人工继续，不能自动续期 |
| 主机没有公网 80，但有 DNS API | `dns-01` | 同上 |
| 不想碰真实 DNS/公网 | 不要用本文 | 用 `drill` 或 `make pebble-integration` |

HTTP-01 的临时监听端口由 `acme.http01_port` 控制；CA 始终访问**公网 80**，所以如果服务端
绑定非 80 端口，需要由反向代理/端口转发把 `/.well-known/acme-challenge/` 转到该端口。

## 3. 最小 staging 配置

> 下面的域名、邮箱、路径是占位示例；复制前替换成你的 staging 域名和可收信邮箱。

### 3.1 HTTP-01

```bash
cat > "$WORK/server.yaml" <<'YAML'
listen: "127.0.0.1:8443"
public_url: "https://warden-staging.example.com"
data_dir: "/var/tmp/cw-acme-smoke/data"
admin_socket: "/var/tmp/cw-acme-smoke/admin.sock"

acme:
  email: "ops@example.com"
  challenge: "http-01"
  key_type: "ecdsa-p256"
  accept_tos: true
  http01_interface: "0.0.0.0"
  http01_port: "80"
  cas:
    - name: "letsencrypt-staging"
      directory_url: "https://acme-staging-v02.api.letsencrypt.org/directory"

renewal:
  before: "720h"
  check_interval: "5m"

alerts:
  webhook_url: ""
YAML
```

### 3.2 DNS-01（以 Cloudflare 为例）

在上面的 `acme` 段把 `challenge` 改为 `dns-01`，并增加 `dns` 段；凭据只放在文件里：

```yaml
acme:
  challenge: "dns-01"

dns:
  default_provider: "cloudflare"
  providers:
    cloudflare:
      type: "cloudflare"
      zone: "example.com"
      credentials_file: "/var/tmp/cw-acme-smoke/secrets/cloudflare.env"
```

```bash
# 文件内容只有一行；目录/文件仅运行 serve 的用户可读
install -d -m 0700 "$WORK/secrets"
umask 077
cat > "$WORK/secrets/cloudflare.env" <<'EOF'
CF_API_TOKEN=replace-with-scoped-token
EOF
```

生产环境把路径换成 `/etc/certwarden/secrets/`，属主设为运行 `serve` 的服务用户（`install.sh`
安装时为 `certwarden`），并保持 `0600`。

`exec`/`acmedns` 的凭据格式见 [`deploy/examples/server.yaml`](../deploy/examples/server.yaml) 与
[`DEPLOY.md`](DEPLOY.md) §2.4。`manual` provider 只适合人工订单：订单会停在 `awaiting_dns`，
必须调用 `POST /v1/admin/orders/<id>/continue` 才会继续，无法支撑无人值守续期。

## 4. 启动 serve 并确认 ACME 运行时

```bash
sudo env CERTWARDEN_TRACE_PATH="$WORK/trace.ndjson" \
  "$PWD/bin/warden-server" serve \
  --config "$WORK/server.yaml" \
  --master-key "$KEY" \
  >"$WORK/serve.log" 2>&1 &
echo $! >"$WORK/server.pid"

for i in $(seq 1 100); do
  [ -S "$SOCK" ] && break
  sleep 0.1
done
curl --unix-socket "$SOCK" -sS http://localhost/v1/admin/status
```

`serve` 会自动迁移数据库；`--master-key` 指向的文件不存在时会生成一把新的，并在日志中提示
“generated a new master key”。**生成后立即离线备份**；丢失后已入库私钥无法恢复。

确认日志出现以下关键行（`serve` 使用 JSON 日志，字段顺序可能不同）：

```json
{"level":"INFO","msg":"admin socket listening","path":"/var/tmp/cw-acme-smoke/admin.sock"}
{"level":"INFO","msg":"ACME account ready","ca":"letsencrypt-staging","account_id":"..."}
{"level":"INFO","msg":"renewal scheduler started",...}
{"level":"INFO","msg":"ACME order worker started",...}
```

如果启动阶段就失败，直接跳到 §7 的排查表。`serve` 返回 non-zero 时，日志会带
`hint:` 指向 `acme.cas`、`acme.challenge`、`dns.default_provider` 或配置文件字段。

## 5. 发起一次真实订单

```bash
ORDER_JSON=$(curl --unix-socket "$SOCK" -sS \
  -H 'Content-Type: application/json' \
  -d "{\"names\":[\"$STAGING_DOMAIN\"],\"challenge\":\"http-01\",\"idempotency_key\":\"smoke-$(date -u +%Y%m%dT%H%M%SZ)\"}" \
  http://localhost/v1/admin/orders)
printf '%s\n' "$ORDER_JSON" | tee "$WORK/order.json"
ORDER_ID=$(printf '%s' "$ORDER_JSON" | sed -n 's/.*"order_id":"\([^"]*\)".*/\1/p')
echo "order_id=$ORDER_ID"
```

预期响应（HTTP `202`）：

```json
{"challenge_type":"http-01","names":["cw-smoke.example.com"],"order_id":"ord_...","status":"queued","trigger":"manual"}
```

DNS-01 把请求里的 `"challenge":"http-01"` 改为 `"dns-01"`。

订单由 worker 异步推进；成功没有单独的普通日志行，但会写 trace 事件。用下面的循环等待终态：

```bash
for i in $(seq 1 60); do
  row=$(sqlite3 "$DATA/certwarden.db" \
    "select status||'|'||attempts||'|'||replace(error,char(10),' ') from orders where id='$ORDER_ID';")
  case "$row" in
    valid\|*) break ;;
    invalid\|*|expired\|*|canceled\|*) break ;;
  esac
  sleep 5
done
printf 'order: %s\n' "$row"
sqlite3 -header -column "$DATA/certwarden.db" \
  "select o.id,o.status,o.attempts,o.error,
          c.id as cert_id,c.issuer,c.serial,c.not_after,c.current_version
     from orders o left join certificates c on c.order_id=o.id
    where o.id='$ORDER_ID';"
```

没有 `sqlite3` 时，可用 `curl .../v1/admin/status` 观察 `certificates` 计数变化，并运行：

```bash
find "$DATA/certs" -mindepth 1 -maxdepth 1 -type d -printf '%f\n' | sort
"$PWD/bin/warden-server" verify --data-dir "$DATA" --master-key "$KEY"
```

成功的判定条件：

- `orders.status = valid`，`orders.error` 为空；
- `certificates` 有新行，`issuer` 是预期 staging CA，`not_after` 在未来；
- 版本目录下存在 `cert.pem`、`chain.pem`、`fullchain.pem`、`privkey.pem.enc`；
- **不存在**明文 `privkey.pem`；
- `verify` 输出 `recovery check: OK` 且退出码为 `0`；
- trace/`/metrics` 中能看到 `order.process.done`、`acme.issue.done` 和
  `certwarden_acme_attempts_total{result="success"}`（指标标签值以实际为准）。

示例证据收集：

```bash
CERT_ID=$(sqlite3 "$DATA/certwarden.db" \
  "select id from certificates where order_id='$ORDER_ID' limit 1;")
printf 'cert_id=%s\n' "$CERT_ID"
find "$DATA/certs/$CERT_ID" -maxdepth 2 -type f | sort
test -z "$(find "$DATA/certs/$CERT_ID" -name 'privkey.pem' -print)" && echo "no plaintext key"
"$PWD/bin/warden-server" verify --data-dir "$DATA" --master-key "$KEY" --json >"$WORK/verify.json"

curl -sS http://127.0.0.1:8443/metrics \
  >"$WORK/metrics.txt"
grep -E 'certwarden_(acme_attempts|orders|fallbacks)_total' "$WORK/metrics.txt" || true

grep -Rh 'order.process.done\|acme.issue.done\|acme.issue.error\|order.process.error' \
  "$WORK"/*.ndjson 2>/dev/null | tail -20 || true
```

如果配置了 TLS，把 `http://127.0.0.1:8443/metrics` 换成实际 `listen`/反向代理地址。

## 6. 分发到 agent（可选但建议）

真实 ACME 冒烟只证明服务端能签发；再拉一次 agent 可证明分发链路没有回归。创建一个只授权
该 staging 域名的 agent：

```bash
AGENT_JSON=$(curl --unix-socket "$SOCK" -sS \
  -H 'Content-Type: application/json' \
  -d "{\"name\":\"acme-smoke-node\",\"grants\":[\"$STAGING_DOMAIN\"]}" \
  http://localhost/v1/admin/agents)
printf '%s\n' "$AGENT_JSON" | tee "$WORK/agent.json"
TOKEN=$(printf '%s' "$AGENT_JSON" | sed -n 's/.*"enroll_token":"\([^"]*\)".*/\1/p')

cat > "$WORK/agent.yaml" <<YAML
server_url: "http://127.0.0.1:8443"
agent_name: "acme-smoke-node"
state_dir: "$WORK/agent-state"
output_dir: "$WORK/agent-certs"
check_interval: "6h"
jitter: "10m"
renew_before: "720h"
files:
  key_mode: "0600"
  cert_mode: "0644"
  keep_versions: 2
YAML

"$PWD/bin/warden-agent" enroll --config "$WORK/agent.yaml" --token "$TOKEN"
"$PWD/bin/warden-agent" once   --config "$WORK/agent.yaml"
"$PWD/bin/warden-agent" status --config "$WORK/agent.yaml"
"$PWD/bin/warden-agent" doctor --config "$WORK/agent.yaml"
find "$WORK/agent-certs" -maxdepth 3 | sort
```

预期：

- `enroll` 打印 `enrolled agent ...`；
- `once` 成功时通常没有输出，退出码 `0`；
- `status` 中 `enrolled: true`，且 `certificates` 含刚签发的证书与版本；
- `doctor` 打印 `agent doctor: ok (...)`；
- `output_dir/<cert_id>/<version>/` 下有 `cert.pem`、`chain.pem`、`fullchain.pem`、`privkey.pem`、
  `meta.json`，`current` 指向当前版本。

生产环境把 `server_url` 换成 `https://...`，并配置 TLS 与 ACL；本地明文 HTTP 只用于
`127.0.0.1` 冒烟。

## 7. 失败排查表

先保留现场：`serve.log`、`order.json`、`verify.json`、trace NDJSON、`/metrics` 输出，以及
`sqlite3` 查询结果。下表按“最先看到的现象”排序。

| 现象 / 错误 | 常见原因 | 先查什么 | 处理 |
|---|---|---|---|
| `serve: ensure ACME account for <ca>: ...` | 出站 443、代理、CA 维护、邮箱无效、EAB 不匹配、私有 CA 根未信任、时钟偏差 | `curl -I <directory_url>`；`date -u`；EAB 文件；`acme.ca_file`；CA 状态页 | 修复出站/代理/NTP；补 `acme.email`/`accept_tos`；EAB 与 CA 绑定；私有 CA 把根 PEM 放进 `ca_file` |
| `config: parse ... field ... not found` | YAML 未知字段、缩进或类型错误；`doctor --config` 与 `serve` 现在使用同一严格加载器 | 报错行号、字段拼写、示例配置 | 只使用文档字段；对照 [`deploy/examples/server.yaml`](../deploy/examples/server.yaml)；改完重启 |
| `serve: acme.email is required when acme.cas is configured` | 配了 `cas` 但没配账户邮箱 | `acme.email` | 补邮箱；staging 也要真实可收信地址 |
| `serve: acme.accept_tos must be true when acme.cas is configured` | 未接受 CA 条款 | `acme.accept_tos` | 设为 `true`（表示已阅读并接受 CA 条款） |
| `serve: dns.default_provider is required for dns-01` | `challenge: dns-01` 但没有默认 provider | `dns.default_provider`、`dns.providers` | 配置 provider 与凭据，或改用 `http-01` |
| `dns: provider not configured` / `acme: no DNS-01 provider resolver configured` | provider 名称与 `default_provider` 不一致 | 两个字段的拼写 | 让 `default_provider` 精确匹配 `providers.<name>` |
| `dns: credentials_file is required` / `dns: read credentials file ...` | 凭据文件缺失、路径错、权限不足 | 文件是否存在、`0600`、运行用户可读 | 放到 `/etc/certwarden/secrets/`，按 provider 格式写；不要写进 YAML |
| `dns: cloudflare provider "...": set CF_API_TOKEN...` / `dns: cloudflare API: ...` | token 缺失、权限不足、zone 不对、API 限流 | token scope、zone、Cloudflare 审计日志 | 使用该 zone 的 DNS Edit token；核对 `zone`；限流时等待 |
| `dns: TXT <name> not visible: context deadline exceeded` | TXT 传播慢、split-horizon、CNAME、provider 未真正写入 | `dig +short TXT <name>`（以权威 NS 为准）；provider 控制台 | 延长 `dns_propagation_timeout`；修正 DNS 委派/zone；确认 cleanup 没有提前删记录 |
| `dns: manual provider requires operator confirmation` / 订单停在 `awaiting_dns` | `manual` 只支持人工完成 | `order_challenges.txt_name`/`txt_value` | 手工加 TXT 后 `POST /v1/admin/orders/<id>/continue`；自动续期改用 API provider |
| HTTP-01 `connection refused` / `timeout` / `unauthorized` | 域名未指向本机、80 被防火墙/安全组挡住、`http01_interface` 绑定错误、反向代理未转发挑战路径 | `dig +short <domain>`；`ss -ltnp \| grep :80`；安全组；`curl http://<domain>/.well-known/acme-challenge/test` | 放行 80；绑定 `0.0.0.0` 或正确接口；把挑战路径转发到 `http01_port`；避免登录跳转 |
| `order attempt failed; retry queued`，随后 `order failed` | 瞬时 CA/网络错误已自动重试；达到 `max_attempts` 后置 `invalid` | `orders.error`、`order_challenges.error`、`serve.log` | 按具体错误修复；不要手工高频重排，遵循退避与 `acme.retry` |
| `429` / `rate limited` / `too many certificates` | staging/生产 CA 限流；短时间重复申请 | CA 响应、`certwarden_acme_attempts_total{result="..."}` | 等待限流窗口；复用域名与账户；删除无效订单后重试；生产先 staging |
| `badNonce` / JWS / `not yet valid` / `expired` | 系统时钟偏移，或 NTP 未同步 | `date -u`、`timedatectl` | 恢复 NTP 后重试；持续偏移会让 `acme.retry` 也失败 |
| `acme: ca "<name>": certificate authority temporarily unavailable` | 同一 CA 连续失败触发熔断，正在冷却 | `certwarden_acme_fallbacks_total`、`acme.failover` | 检查主 CA；等待 `cooldown`；确认 `fallback_cas` 已在 `cas` 中注册 |
| `acme: no fallback account for ca "<name>"` / `acme: account ... is not registered` | fallback CA 未启动账户，或账户表/密钥不一致 | `acme.cas` 是否包含该 CA；启动日志 `ACME account ready` | 把 fallback CA 加入 `cas` 并重启；不要手工改账户表 |
| `x509: certificate signed by unknown authority` / TLS 校验失败 | 私有/测试 CA 根未加入信任池 | `acme.ca_file`、CA 根 PEM | 设置 `ca_file` 指向根证书 PEM；公共 CA 保持为空 |
| `acme: unsupported challenge type: ...` / wildcard 要求 DNS-01 | 请求了不支持的挑战，或通配符用了 HTTP-01 | 订单 `challenge`、域名是否 `*.` | 只用 `http-01`/`dns-01`；通配符改 `dns-01` |
| `ACME order worker is not configured; set acme.cas ...` | `serve` 运行在纯分发模式 | `server.yaml` 是否有 `acme.cas` | 追加 `acme` 段并重启；纯分发模式不需要订单接口 |
| `serve: listen tcp ...: bind: address already in use` | 端口冲突；旧进程未退出 | `ss -ltnp` | 停旧进程，或同时修改 `listen`/`public_url`/agent `server_url` |
| `save certificate: ... no space left on device` / `permission denied` | 数据盘满、目录属主/权限错误 | `warden-server doctor`、`df -h`、`ls -ld "$DATA"` | 清理/扩容；按 service 用户修正属主；见 [`RUNBOOK.md`](RUNBOOK.md) §6.2 |
| agent `403 domain_not_granted` | `grants` 未覆盖证书 SAN（含 `www.`/通配符规则） | `/v1/admin/agents` 与证书 SAN | 重新创建 agent 或 `POST /v1/admin/agents/<id>/grants` 追加授权 |
| agent `404 not_found: certificate not found` | 证书尚未入库、数据目录指错、订单失败 | `admin/status` 的 `certificates`、`orders` | 先让订单 `valid`；确认 agent 与服务端指向同一数据目录 |

更完整的 on-call 处置、证据收集和危险操作边界见 [`RUNBOOK.md`](RUNBOOK.md) §6.1、
[`FAQ.md`](FAQ.md) §2 和 [`CLI.md`](CLI.md) §12。

## 8. 通过标准与记录

一次真实 staging 冒烟至少记录以下内容（建议写入本次发布记录/`$WORK/record.txt`）：

- [ ] `serve` 启动日志包含 `ACME account ready` 与 `ACME order worker started`；
- [ ] 订单最终 `valid`，`orders.error` 为空；失败时记录错误并建立跟踪项；
- [ ] 记录 CA 名称、directory URL、staging 域名、证书 `serial`、`not_after`、签名时间；
- [ ] `warden-server verify` 退出码 `0`，`recovery check: OK`；
- [ ] 版本目录有 `privkey.pem.enc`，无明文 `privkey.pem`；
- [ ] `/metrics` 中 `certwarden_acme_attempts_total`/`certwarden_orders_total` 有成功计数；
- [ ] agent（如启用）`once` 退出码 `0`，`status` 显示已安装版本，`doctor` 为 ok；
- [ ] 记录 `VERSION`、commit、运行时间、主机/区域、DNS/HTTP-01 方式和证据文件路径。

真实 staging 失败但本地 `drill`/Pebble 通过时，**不要**用本地结果替代；在发布说明或
`RELEASE-CHECKLIST.md` 中明确记录失败原因、外部依赖和跟踪项。

## 9. 清理

```bash
kill "$(cat "$WORK/server.pid")" 2>/dev/null || true
wait "$(cat "$WORK/server.pid")" 2>/dev/null || true

# 可选：先通过 admin API 吊销 staging 测试证书（reason 4 = superseded）
# curl --unix-socket "$SOCK" -sS -X POST \
#   -H 'Content-Type: application/json' -d '{"reason":4}' \
#   http://localhost/v1/admin/certificates/<cert_id>/revoke

# 保留证据，再删除数据目录
# rm -rf "$WORK"
```

- staging 证书不受公共信任，验收后不要导入生产。
- 如果启用了 DNS-01，确认 TXT 记录已由 provider cleanup 删除；失败残留时手工清理。
- master key 与凭据文件不要随临时目录一起提交或上传；需要复现时只保留脱敏日志。
- 不要直接删除正在使用的 Unix socket 来“修复”服务；先正常停止 `serve`。

## 10. 相关文档

- [`DEPLOY.md`](DEPLOY.md)：生产部署、systemd/TLS、配置字段和 §7 上线检查单。
- [`CLI.md`](CLI.md)：`serve`、admin API、`verify`、退出码与 JSON。
- [`FAQ.md`](FAQ.md)：本地教程与常见故障排查。
- [`RUNBOOK.md`](RUNBOOK.md)：CA 断连、磁盘满、时钟偏移、续期风暴演练。
- [`MONITORING.md`](MONITORING.md)：`/metrics`、Prometheus 规则与告警路由。
- [`RELEASE-CHECKLIST.md`](../RELEASE-CHECKLIST.md)：发布前真实 ACME 验收签字项。
