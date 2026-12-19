# certwarden 设计文档（W-01）

> 状态：设计评审稿 · 2026-12-11
> 范围：server / agent 架构、ACME 库裁决（D1）、证书仓库 schema、分发 token 协议、agent 部署模型（Nexus + 服务重载）、到期看板；复核 D1–D3。
> 验收：本文完整覆盖 issue #1 的交付项，可直接拆成 W-02 / W-10…W-15 的实现任务。

---

## 0. 摘要与结论

certwarden 采用 **“中央签发 + 只读分发”** 的双进程架构（每个进程都是单二进制）：

- `warden-server` 跑在 VPS：负责 ACME 账号、DNS-01 挑战、签发/续期、证书与私钥仓库、按域名授权的分发 API、到期看板。
- `warden-agent` 跑在各节点：只持有“拉取权”，定时拉取、校验、原子安装证书，并执行 nginx/caddy 等系统服务重载钩子。
- 私钥在服务端 **加密落盘**，只通过 TLS + 按 agent 公钥封装的 bundle 交给被授权的 agent；agent 不参与签发，不接触 CA 账号密钥。
- 管理面只走 **Unix socket（本机 CLI）** 或 mTLS；对网络暴露的只有 agent API。
- 到期看板生成纯静态 HTML + JSON，发布到 Nexus 工作区的 `page-dir` 锚点，也可由反向代理直接托管。

### 0.1 决策复核结论

| 决策 | 复核结论 | 关键理由 |
|---|---|---|
| **D1** Go + ACME 库 | **改为：lego v4.35.x；不采用 x/crypto/acme 作为主客户端** | lego 原生 DNS-01、200+ DNS provider、传播检查、CNAME、ARI、profiles；x/crypto/acme 只提供 ACME 协议原语，DNS provider 与续期编排要全部自研。 |
| **D2** DNS-01 / 无 API 域名 | **确认，但补充“手动模式不能自动续期”的边界** | `bewith.link` 首次签发可用手动 TXT；要满足 30 天自动续期，必须部署 `acme-dns` CNAME 委派、迁到 Cloudflare，或使用 RFC2136。 |
| **D3** VPS + 全网 agent | **确认，增加单点约束与备份/加固要求** | 单 VPS 是 MVP 的可接受 SPOF；必须做 DB+密钥的异地备份、恢复演练、管理面不公网暴露；公网入口与 Nexus 入口二选一或并存。 |

### 0.2 新增设计决策（本文裁决）

| 编号 | 决策 |
|---|---|
| D4 | 存储用 **SQLite（modernc.org/sqlite，纯 Go、免 cgo）+ 文件系统**；WAL、单写者、嵌入式迁移。 |
| D5 | 分发 token 用 **Ed25519 签名的短期 access token + 每 agent 请求签名（PoP）+ 轮换 refresh token**；域名授权以数据库为准，token 只做快照。 |
| D6 | 私钥静态加密 **AES-256-GCM**；传输时再用 agent 的 **X25519 sealed box** 封装；TLS 1.3 是底线，不是唯一防线。 |
| D7 | 到期看板输出 **无外部依赖的静态 HTML + status.json**，通过 `Publisher` 接口发布到 Nexus `page-dir`，本地目录/反向代理是等价 fallback。 |
| D8 | agent 默认以 root 运行但启用 systemd 沙箱；重载钩子只接受 **argv 数组 + 白名单 + 超时**，默认不经过 shell；证书安装原子化、可回滚。 |
| D9 | 项目 Go 基线提升为 **Go 1.26+**（CI/构建使用 go1.26.12）；lego 固定在 v4.35.x，v5 迁移另行评估。 |

---

## 1. 背景、目标与边界

### 1.1 目标

1. **集中签发**：一个服务端管理多个 ACME 账号/CA，优先 DNS-01，支持 HTTP-01 兜底。
2. **集中仓库**：证书、链、私钥、版本、订单、审计统一存储；私钥不以明文出现在数据库或日志中。
3. **按域名分发**：agent 只拿到自己被授权的域名对应的证书；token 可撤销、可轮换、短寿命。
4. **自动续期**：服务端调度 + ARI + agent 本地到期兜底；默认剩余 30 天续期，失败退避并告警。
5. **节点自治**：agent 断网可继续用已安装证书；恢复后自动追平；安装/重载失败不破坏旧证书。
6. **可观测**：到期看板、Prometheus 指标、结构化日志、审计日志。
7. **可部署**：单二进制、systemd、无 cgo、无外部数据库；适配 Nexus 覆盖网络。

### 1.2 非目标（MVP 不做）

- 不做多租户 SaaS、不做计费、不做 Web 管理后台（CLI + API 足够）。
- 不做证书透明日志（CT）监控、OCSP stapling 管理、HSM/KMS 集成（预留接口）。
- 不做 agent 自动升级（先手动/包管理器升级，agent 上报版本）。
- 不做多活服务端；先做单 VPS + 可恢复备份。
- 不做自研 ACME 协议栈；协议细节交给 lego。

### 1.3 约束与假设

- 服务端部署目标：VPS `124.221.50.187`（D3；代码/配置中不硬编码 IP，使用 DNS 名）。
- agent 分布在全网，可能位于 NAT 后；**只允许 agent 出站**，不要求入站端口。
- Nexus 网络提供 `NodeId` 身份、覆盖网路由和 `.nexus` 内部域名；agent 能解析 `warden.<net>.nexus` 时优先走 Nexus，否则回退公网 HTTPS。
- `bewith.link` 当前 DNS 无 API（D2）；G1 首次签发允许人工 TXT，自动续期需额外委派方案。
- 时间同步是硬前提：服务端/agent 都要有 NTP/chrony；token 校验允许 ±120s 时钟偏差。
- 生产环境 TLS 必须有效；自签仅限开发/内网测试。

### 1.4 术语

| 术语 | 含义 |
|---|---|
| CA | ACME 证书颁发机构，如 Let's Encrypt、ZeroSSL |
| order | 一次 ACME 订单；可对应首次签发或续期 |
| certificate | 逻辑证书对象（按主域名/业务标识），跨多次续期保持不变 |
| version | 某次签发的不可变证书版本（leaf + chain + 加密私钥） |
| bundle | 分发给 agent 的版本包（证书链 + 封装后的私钥 + 元数据） |
| grant | 某 agent 被授权管理的域名模式 |
| page-dir | Nexus 工作区中用于发布静态页面的稳定目录/锚点 |

---

## 2. 决策记录复核（D1–D3）

### 2.1 D1：ACME 库选型

#### 2.1.1 候选对比（2026-12-11 核对）

| 维度 | `github.com/go-acme/lego/v4`（v4.35.2） | `golang.org/x/crypto/acme`（v0.61.0） |
|---|---|---|
| 定位 | 完整 ACME 客户端 + 库 + CLI | ACME 协议原语；`autocert` 面向自动 TLS |
| DNS-01 | 一等公民；内置传播检查、CNAME 跟随、200+ provider | 只提供 `DNS01ChallengeRecord` 计算 TXT 值；**没有 provider 抽象/记录 CRUD/传播检查** |
| HTTP-01 / TLS-ALPN-01 | 支持 | 支持（`autocert` 主要覆盖 HTTP-01/TLS-ALPN-01） |
| 通配符证书 | 支持（DNS-01） | 协议层可做，编排需自研 |
| 续期 / ARI | 支持 ARI（RFC 9773）、profiles | API 列表未见 ARI 封装；续期编排自研 |
| 账号注册 / EAB | 有 registration 助手 | 低层 `Register`/`UpdateReg`；EAB 需自己处理 |
| 证书/CSR/链 | `certificate.Obtain/Renew`、bundle | 低层 `AuthorizeOrder`/`CreateCertFromOrder` |
| 依赖体积 | 模块大，但只编译 import 的 provider | 很小 |
| 可控性/可替换性 | 较高（可自定义 challenge provider） | 最高（协议层裸接口） |
| 维护方 | go-acme 社区，活跃 | Go 官方 |
| License | MIT | BSD-3-Clause |
| 当前 Go 要求 | v4.35.2 要求 **Go 1.25.0**；v5.10.0 要求 Go 1.26.0 | v0.61.0 要求 Go 1.26.0 |

#### 2.1.2 裁决

**采用 lego v4.35.x 作为唯一 ACME 客户端实现。**

理由：

1. 本项目核心难点不是“发一个 HTTP 请求”，而是 **DNS-01 的多 provider 适配、传播等待、CNAME、通配符、失败重试、ARI**。lego 已经把这些做成稳定接口；用 x/crypto 等于把 lego 的 DNS 层和编排层重写一遍，收益低、风险高。
2. D2 要求同时支持“手动 TXT”和“Cloudflare 等有 API 的场景”。lego 的 provider 模型可以直接适配手动 provider，也能按需引入 Cloudflare/RFC2136/acme-dns；x/crypto 没有这层抽象。
3. lego v4.35 已有 ARI/profiles；v5 的新特性对本项目不是硬需求。本次已将 Go 基线升级到 1.26，但 lego v5 有 API breaking change，迁移单独评估。
4. 依赖体积可通过“只 import 需要的 provider 包”控制；不引入 lego 的 CLI 主程序。

#### 2.1.3 版本与升级策略

- `go.mod`：`go 1.26.0`，`toolchain go1.26.12`（与目标构建环境一致）。
- 固定 `github.com/go-acme/lego/v4 v4.35.2`；provider 子包随主模块版本。
- 每季度复核一次 lego v4 安全更新；lego v5 迁移因 API breaking change 单独 issue 评估。
- 禁止在业务代码中直接调用 `x/crypto/acme`；如未来需要协议级补洞，只在 `internal/acme` 适配层内使用。

### 2.2 D2：DNS-01 与无 API 域名

#### 2.2.1 复核结论

**确认 D2 的方向，但必须明确“手动 TXT 只能用于首次/应急，不能支撑无人值守续期”。**

`bewith.link` 没有 DNS API 时：

- 首次签发：服务端创建订单，进入 `awaiting_dns`，输出 `_acme-challenge.bewith.link` 的 TXT 名称/值；管理员在 DNS 控制台添加后，调用 `orders continue`；服务端等待传播并完成签发。
- 续期：同样的流程需要人工介入。若无人值守，30 天后会续期失败，最终过期。这与“自动续期”目标冲突。

#### 2.2.2 支持的 DNS 模式

| 模式 | 自动化 | 适用场景 | 说明 |
|---|---|---|---|
| `manual` | 否 | `bewith.link` 首次/应急、临时域名 | 订单暂停等待人工确认；默认 24h 超时；进程重启后该订单失败，需要重建。 |
| `cloudflare` | 是 | 把 DNS 迁到 Cloudflare | API Token 权限：Zone/Zone/Read + Zone/DNS/Edit；lego 原生 provider。 |
| `rfc2136` | 是 | 自建 BIND/PowerDNS | TSIG 动态更新；适合自己控制权威 DNS 的场景。 |
| `acmedns` | 是 | 注册商无 API，但可加 CNAME | 一次性把 `_acme-challenge.bewith.link` CNAME 到 acme-dns；之后续期全自动。**推荐给 bewith.link。** |
| `exec` / `httpreq` | 是 | 自定义脚本/内部 API | 强大但高风险；默认禁用，需显式开启并限制参数。 |
| `http-01` | 是 | 域名 A 记录指向服务端且 80 可达 | 不能签通配符；只作为兜底，不作为默认。 |
| `tencentcloud` / `alidns` 等 | 是 | 国内 DNS | lego 已有 provider；按需在 `internal/dns/factory.go` 增加 import。 |

#### 2.2.3 对 G1 的建议（需要协调者决策）

G1 要求 `bewith.link` 全链路真实签发 + 分发。首次签发用 `manual` 可以过关；但 W-15 的“续期”验收必须解决自动化。建议优先级：

1. **acme-dns 委派**（改动最小）：在 DNS 控制台加一条 `_acme-challenge.bewith.link CNAME <id>.acme-dns.io`，服务端用 `acmedns` provider 写入 TXT；之后续期无需人工。
2. **迁到 Cloudflare**（最通用）：把 `bewith.link` 的 NS 迁到 Cloudflare，使用 API Token。
3. **RFC2136**：如果 `bewith.link` 的权威 DNS 是自建 BIND/PowerDNS。
4. 若以上都不可行：G1 的“自动续期”降级为“手动续期演练”，并在看板上明确标注人工依赖；这是产品缺口，不是实现可以弥补的。

### 2.3 D3：服务端 VPS 与全网 agent

#### 2.3.1 复核结论

**确认 D3，但加上单点、备份、入口与加固约束。**

- 服务端：单 VPS（`124.221.50.187`），systemd 托管；MVP 接受 SPOF。
- agent：全网分布，只出站；不要求公网入站。
- 入口：
  - **Nexus 优先**：`warden.<net>.nexus:8443`，只对加入该网络的 agent 开放；管理面不发布。
  - **公网 fallback**：`https://<server-fqdn>:8443`，Caddy/nginx 终止 TLS；仅暴露 agent API。
  - **管理面**：Unix socket `/run/certwarden/admin.sock`（0600），本机 CLI；远程管理走 SSH 隧道，不开公网 admin 端口。
- 备份：SQLite 快照 + 证书文件 + **master key 单独备份**；至少每日一次异地；每季度恢复演练。
- 加固：SSH 仅密钥、禁 root 登录、防火墙只开 22/443/8443（按需）、fail2ban、chrony、自动安全更新。
- 公网 IP 可能变化：配置和文档使用域名；IP 只作为部署备注。

### 2.4 复核后的决策表

| 编号 | 原决策 | 复核后 |
|---|---|---|
| D1 | Go；lego vs x/crypto/acme 待裁决 | **Go 1.26+；lego v4.35.x；x/crypto 仅作底层原语** |
| D2 | DNS-01 需域名 API；bewith.link 无 API，支持手动 TXT + Cloudflare 等 | **确认；新增 acme-dns/RFC2136；明确手动模式不自动续期；G1 前需委派方案** |
| D3 | 服务端 VPS，agent 全网分发 | **确认；管理面不公网暴露；Nexus 优先；备份/恢复/加固为门槛** |

---

## 3. 总体架构

### 3.1 组件图

```
                         ┌────────────────────── VPS / warden-server ──────────────────────┐
                         │                                                                  │
  admin CLI ──unix.sock─▶│  admin API ──┐                                                   │
  (ssh / local)          │              ▼                                                   │
                         │        ┌──────────────┐    ┌──────────────┐   ┌───────────────┐  │
                         │        │ cert service │───▶│ ACME issuer  │──▶│ lego + DNS    │  │
                         │        └──────┬───────┘    └──────────────┘   │ providers     │  │
                         │               │                              └───────┬───────┘  │
                         │        ┌──────▼───────┐    ┌──────────────┐          │          │
                         │        │ repository   │    │  scheduler   │          ▼          │
                         │        │ SQLite+files │    │  renewal/ARI │      CA (LE/ZeroSSL)│
                         │        └──────┬───────┘    └──────────────┘                     │
                         │               │                                                  │
                         │        ┌──────▼───────┐    ┌──────────────┐                     │
                         │        │ dashboard    │───▶│ publisher    │──▶ Nexus page-dir   │
                         │        │ snapshot     │    │ dir/nexus    │                     │
                         │        └──────────────┘    └──────────────┘                     │
                         │                                                                  │
                         │        agent API :8443 (TLS, token + PoP)                         │
                         └───────────────────────────────┬──────────────────────────────────┘
                                                         │ HTTPS（Nexus 覆盖网优先 / 公网 fallback）
                    ┌────────────────────────────────────┼────────────────────────────────────┐
                    ▼                                    ▼                                    ▼
             warden-agent (nginx)                 warden-agent (caddy)                 warden-agent (postfix)
             pull → verify → install              pull → verify → install              pull → verify → install
             reload hook: systemctl reload nginx  reload hook: systemctl reload caddy  reload hook: systemctl reload postfix
```

### 3.2 职责边界

| 组件 | 负责 | 不负责 |
|---|---|---|
| `warden-server` | ACME 账号/订单/挑战、签发、仓库、续期调度、分发鉴权、看板、审计 | 不管理各节点的服务配置；不执行 agent 侧重载 |
| `warden-agent` | 拉取、校验、解密、原子安装、重载钩子、状态上报 | 不持有 CA 账号密钥；不发起 ACME 挑战；不签发 |
| `lego` | ACME 协议、订单状态机、DNS provider 调用、传播检查 | 不负责证书仓库、token、agent |
| Nexus | 覆盖网路由、`.nexus` 域名、工作区/page-dir | 不负责证书信任与授权 |
| DNS provider | TXT 记录 CRUD | 不负责证书 |

### 3.3 关键流程

#### 流程 A：首次签发（自动 DNS）

```
admin → server: create domain + DNS provider + certificate request
server → DB: order(queued)
worker → lego: AuthorizeOrder(names)
lego → server: authz + dns-01 challenge
server → DNS provider: Present(_acme-challenge.<name>, TXT)
server → DNS: poll authoritative NS until propagated
server → lego: Accept(challenge); WaitAuthorization
lego → CA: finalize CSR
server: verify leaf (SAN/expiry/key match/chain) → encrypt key → write files → DB version(current)
server → dashboard: refresh snapshot
agent → server: GET certificate list/bundle (ETag)
agent: verify → decrypt → atomic install → reload hook → report
```

#### 流程 B：手动 DNS（bewith.link 首次/应急）

```
admin → server: POST /v1/admin/orders {names, challenge=dns-01, provider=manual}
server: order → awaiting_dns; return order_id + TXT records
admin: 在 DNS 控制台创建 TXT
admin → server: POST /v1/admin/orders/{id}/continue
server: 传播检查 → Accept → 签发 → 入库
admin: 删除 TXT（或由 server 提示）
```

> 手动订单在进程重启后不能续跑：MVP 明确失败并提示重建。自动 provider 的订单可重试；中断的订单由 worker 标记 `invalid/expired` 并允许重新发起。

#### 流程 C：续期与分发

```
scheduler: 每 5m 扫描 not_after < now+30d（或 ARI window）
scheduler → DB: 插入 renewal(scheduled)，唯一约束防重
worker: 执行签发流程 → 新 version
agent: 每 6h（带 jitter）拉取；ETag 变化 → 安装 → 重载 → 上报
dashboard: 读取 DB + agent 报告 → 重新生成静态页
```

### 3.4 信任边界与威胁模型

| 威胁 | 影响 | 缓解 |
|---|---|---|
| agent 被入侵 | 该 agent 的域名私钥泄露；可伪造上报 | 最小 grant；token 短寿命 + PoP；服务端仍以 DB grant 为准；可撤销 agent；审计 |
| token 被窃 | 在 TTL 内冒用 | 15m TTL；请求必须用 agent 私钥签名（PoP）；refresh 轮换 + 重用检测；Nexus ACL/mTLS 可选 |
| 服务端被入侵 | 全部私钥/master key 泄露 | 最小化公网面；管理面 Unix socket；systemd 沙箱；master key 用 systemd credential；审计；备份加密 |
| DNS provider 凭据泄露 | 可改 DNS | 凭据加密存储、只给必要 zone、按 provider 隔离；审计；轮换 |
| MITM | 窃取 token/bundle | TLS 1.3 + 证书校验；Nexus 模式可 pin 证书指纹/NodeId；bundle 再封装 |
| 重放 | 重复安装/重复续期 | 请求 nonce + 时间窗；renewal 唯一约束；bundle ETag/fingerprint 幂等 |
| 路径穿越/符号链接 | 覆盖任意文件 | 严格 ID 正则；`O_NOFOLLOW`；临时目录 + rename；写入前校验目标在允许根目录内 |
| 磁盘/主机丢失 | 全部数据丢失 | 异地加密备份；master key 单独保管；恢复演练 |

---

## 4. 服务端设计

### 4.1 进程与模块

`warden-server` 单进程，模块：

```
cmd/warden-server/main.go
internal/server/
  httpapi/     HTTP 路由、中间件、请求 ID、限流
  auth/        access token 校验、请求签名、grant 判定
  orders/      订单 worker、状态机、手动 DNS 暂停/继续
  issuer/      lego 适配、CSR/证书校验、密钥生成
  dns/         provider 工厂、manual/cloudflare/rfc2136/acmedns/exec
  repo/        Store 接口 + SQLite 实现
  renewal/     调度器、ARI、退避
  dashboard/   snapshot、模板、publisher
  admin/       Unix socket API + CLI 客户端
  crypto/      master key、token 签名、bundle seal、AES-GCM
  config/      YAML 加载、校验、热加载（仅安全字段）
  telemetry/   slog、Prometheus、审计
```

### 4.2 配置（`/etc/certwarden/server.yaml`）

```yaml
listen: "127.0.0.1:8443"          # 由 Caddy/nginx 反代；Nexus 模式可监听 overlay IP
public_url: "https://warden.example.com"
data_dir: "/var/lib/certwarden"
backup_dir: "/var/lib/certwarden/backups"   # 默认 <data_dir>/backups
admin_socket: "/run/certwarden/admin.sock"

tls:
  cert_file: "/etc/certwarden/tls/server.crt"
  key_file: "/etc/certwarden/tls/server.key"
  min_version: "1.3"

acme:
  email: "ops@example.com"
  challenge: "dns-01"             # dns-01 | http-01
  key_type: "ecdsa-p256"          # ecdsa-p256 | rsa-2048 | rsa-4096
  accept_tos: true
  http01_interface: "0.0.0.0"     # http-01 临时监听；容器内需非 loopback
  http01_port: "80"
  dns_propagation_timeout: "120s"
  dns_propagation_interval: "2s"
  skip_dns_propagation_check: false
  ca_file: ""                     # 私有/测试 CA 的 PEM；公共 CA 留空。设置后追加系统根
  default_ca: "letsencrypt"       # 未指定账户时的 CA；默认 cas[0]
  cas:
    - name: "letsencrypt"
      directory_url: "https://acme-v02.api.letsencrypt.org/directory"
    - name: "zerossl"
      directory_url: "https://acme.zerossl.com/v2/DV90"
      eab_kid: "..."              # 从环境/文件注入，不写明文
      eab_hmac_file: "/etc/certwarden/secrets/zerossl-eab.hmac"
    - name: "internal"
      directory_url: "https://ca.internal.example.com/acme/directory"
  retry:
    max_attempts: 3
    initial_backoff: "2s"
    max_backoff: "30s"
    multiplier: 2
    jitter: 0.2
  failover:
    fallback_cas: ["internal"]
    failure_threshold: 3
    cooldown: "5m"

dns:
  default_provider: "manual"
  providers:
    manual:
      type: "manual"
      timeout: "24h"
    cloudflare:
      type: "cloudflare"
      zone: "example.com"
      credentials_file: "/etc/certwarden/secrets/cloudflare.env"
    rfc2136:
      type: "rfc2136"
      zone: "example.com"
      credentials_file: "/etc/certwarden/secrets/rfc2136.json"
    acmedns:
      type: "acmedns"
      credentials_file: "/etc/certwarden/secrets/acmedns.json"
    exec:
      type: "exec"
      credentials_file: "/etc/certwarden/secrets/dns-hook.json"
      timeout: "30s"

renewal:
  before: "720h"                  # 30d
  check_interval: "5m"
  retry_backoff: ["15m", "1h", "6h", "24h"]
  concurrency: 8                  # 单轮 ProcessDue 并发续期数（1–64）
  ari: true

distribution:
  token_ttl: "15m"
  refresh_ttl: "720h"
  enroll_ttl: "24h"
  encrypt_bundles: true
  request_signature_skew: "120s"

dashboard:
  enabled: true
  refresh_interval: "60s"
  thresholds: { warning: "720h", critical: "168h" }   # 30d / 7d
  publish:
    mode: "nexus-page-dir"        # dir | nexus-page-dir
    dir: "/srv/nexus/certwarden-dashboard"
    anchor: "certwarden"
    commit_command: ["nexus", "workspace", "commit", "-m", "certwarden dashboard"]
    commit_timeout: "30s"

alerts:
  webhook_url: ""                 # 可选：ntfy/Telegram/Discord 网关；空=关闭
  min_interval: "1h"              # 同一证书同类事件去重窗口
  timeout: "10s"                  # 单次投递超时
  max_retries: 3                  # 首次失败后的额外重试次数
  queue_size: 128                 # 异步队列上限，满则丢弃且不阻塞续期
  headers: {}                     # 静态鉴权头，例如 ntfy token
```

> 所有密钥/凭据只允许通过环境变量、`*_FILE`、systemd `LoadCredential` 注入；配置文件本身不含明文密钥。

### 4.3 HTTP API

#### 4.3.1 Agent API（唯一网络暴露面）

| 方法 | 路径 | 作用 |
|---|---|---|
| POST | `/v1/agent/enroll` | 用一次性 enroll token 注册 agent 公钥，换取 refresh/access token |
| POST | `/v1/agent/token/refresh` | 轮换 refresh token，返回新 access token |
| GET | `/v1/agent/certificates` | 列出该 agent 被授权的证书（可按 `domain` 过滤） |
| GET | `/v1/agent/certificates/{id}` | 证书元数据 |
| GET | `/v1/agent/certificates/{id}/bundle` | 下载 bundle；支持 `If-None-Match` |
| POST | `/v1/agent/certificates/{id}/renew-request` | agent 本地临近到期时催续期（幂等、限流） |
| POST | `/v1/agent/reports` | 上报安装/重载状态 |
| GET | `/healthz` | 进程存活（无鉴权） |
| GET | `/readyz` | DB/master key/CA/DNS 可用性（无鉴权，不含敏感信息） |

所有 `/v1/agent/*`（除 enroll）要求：

```
Authorization: Bearer <access_token>
X-CW-Agent: agt_...
X-CW-Timestamp: 1765459200
X-CW-Nonce: <base64url 16B>
X-CW-Signature: <base64url Ed25519(canonical)>
```

#### 4.3.2 Admin API（Unix socket，本机 CLI）

| 方法 | 路径 | 作用 |
|---|---|---|
| GET | `/v1/admin/status` | 版本、队列、DB、CA 状态 |
| GET | `/v1/admin/providers` | 列出 DNS provider（不含凭据；需要 master key 解密配置） |
| POST | `/v1/admin/providers` | 新增/更新 DNS provider（AES-GCM 加密配置，刷新 live factory） |
| GET | `/v1/admin/domains` | 列出域名/zone 与 provider 绑定 |
| POST | `/v1/admin/domains` | 绑定域名/zone 到已配置的 provider |
| POST | `/v1/admin/agents` | 创建 agent + 一次性 enroll token + grants |
| POST | `/v1/admin/agents/{id}/grants` | 追加/替换域名授权 |
| POST | `/v1/admin/agents/{id}/revoke` | 撤销 agent 与全部 token |
| POST | `/v1/admin/orders` | 发起签发（可指定 manual/auto） |
| GET | `/v1/admin/orders/{id}` | 订单状态、错误、尝试次数与触发来源 |
| POST | `/v1/admin/orders/{id}/continue` | 继续/取消订单（手动 DNS 确认或取消） |
| GET | `/v1/admin/certificates` | 证书元数据列表（不含 PEM/私钥），`?expiring=30d` 过滤 |
| POST | `/v1/admin/certificates/{id}/renew` | 强制续期（幂等键） |
| POST | `/v1/admin/certificates/{id}/revoke` | 吊销证书 |
| GET | `/v1/admin/audit` | 审计查询 |
| GET | `/v1/admin/dashboard/status.json` | 看板 JSON |
| POST | `/v1/admin/dashboard/publish` | 立即发布静态页 |
| POST | `/v1/admin/backup` | 写入一致性备份包到 `backup_dir`（不含 master key 与 live DB） |
| POST | `/v1/admin/verify` | 注入服务端 master key 校验数据目录，返回结构化报告 |

Admin API 不注册到公网 listener；`warden-server` CLI 通过 `internal/adminclient` 的 Unix
socket 客户端调用（`dns`/`domain`/`agent`/`issue`/`order`/`cert` 管理命令，`keys` 直接读写
本地 `token-signing/`），便于人工操作与脚本化。
provider 配置使用 `MasterKey.EncryptConfig` 以 `provider name` + `kind` 作为 AAD 加密后
持久化，API 响应只返回 name/kind/zone/timeout 与时间戳，从不回显凭据；DOM/域名绑定必须
引用已配置 provider，且域名必须位于声明的 zone 内。`backup` 复用 `backup.Create`，默认
输出到 `<data_dir>/backups`；`verify` 复用 `recovery.Verify`，即使 `ok=false` 也返回 200
报告，便于调用方读取逐证书错误/警告。

所有携带 JSON 请求体的端点要求 `Content-Type: application/json`（允许 `charset` 等参数）；
缺失或非 JSON 媒体类型在解码前返回 400 `bad_request: Content-Type must be application/json`，
且不会写入数据或消耗一次性 token。无请求体的可选空体 POST 仍保持可用。请求体上限为
1 MiB（OpenAPI `x-max-body-bytes: 1048576`），声明 `Content-Length` 超限时在读取前拒绝。
未知路径或方法不匹配时路由器同样返回 JSON `ErrorEnvelope`（404 `not_found` / 405
`method_not_allowed`，405 带 `Allow`），不再返回标准库纯文本错误。

#### 4.3.3 错误模型

```json
{
  "error": {
    "code": "domain_not_granted",
    "message": "agent is not granted for \"foo.example.com\"",
    "request_id": "req_01J..."
  }
}
```

| HTTP | code | 场景 |
|---|---|---|
| 400 | `bad_request` | 参数/请求体格式错误 |
| 401 | `unauthenticated` / `token_expired` / `bad_signature` | token/PoP 失败 |
| 403 | `domain_not_granted` / `agent_revoked` | 授权不足 |
| 404 | `not_found` | 证书/订单不存在（不泄露是否存在）；亦用于未知路由 |
| 405 | `method_not_allowed` | 路径存在但方法不匹配；响应带 `Allow` 头 |
| 409 | `conflict` | 幂等/状态冲突 |
| 410 | `certificate_invalid` | 证书已吊销或过期 |
| 429 | `rate_limited` | 续期/请求过频 |
| 500 | `internal_error` | 未预期的服务端失败 |
| 503 | `ca_unavailable` / `dns_unavailable` | 上游 CA/DNS 暂时不可用（由 `writeServiceError` 映射 `acme.ErrCAUnavailable`/`dns.ErrProviderNotFound`）；也用于未配置子系统 |

### 4.4 ACME 签发器

`internal/issuer` 对 lego 做薄封装，负责：

1. **账号**：按 `(ca_name, email)` 复用/创建 lego 账号；账号私钥用 master key 加密存文件；EAB 从文件/环境读取。
2. **密钥**：默认 ECDSA P-256；按 policy 可选 RSA-2048/4096；私钥只在内存中生成，签发后立即加密落盘。
3. **订单**：`AuthorizeOrder` → 每个 authz 选择 DNS-01（或 HTTP-01）→ `Present` → 传播检查 → `Accept` → `WaitAuthorization` → `CreateCertFromOrder`。
4. **校验**：解析 leaf/chain，检查：
   - SAN 集合与请求一致（含通配符）；
   - `NotAfter` 合理（> now，<= 预期上限）；
   - 私钥与 leaf 公钥匹配；
   - chain 能验证到系统根或配置的 CA 根；
   - 指纹/序列号记录。
5. **清理**：无论成功失败，`CleanUp` 所有已 Present 的 TXT；失败记录 `cleanup_pending` 并告警，后台重试。
6. **幂等**：同一证书同一时间只允许一个 active renewal（DB 唯一约束）；admin 强制续期需带 `Idempotency-Key`。

#### 4.4.1 手动 DNS 的暂停/继续

lego 的 challenge provider 是同步接口。手动模式的实现：

```go
func (p *manualProvider) Present(domain, token, keyAuth string) error {
    rec := dns01.GetRecord(domain, keyAuth) // 或按 RFC 8555 计算
    p.order.SetPendingTXT(rec.FQDN, rec.Value) // DB: awaiting_dns
    select {
    case <-p.confirm:      // POST /orders/{id}/continue
        return nil
    case <-time.After(p.timeout):
        return ErrManualTimeout
    case <-p.ctx.Done():
        return p.ctx.Err()
    }
}
```

- 订单 worker 在 `Present` 处阻塞；`GET /v1/admin/orders/{id}` 返回 TXT 指令。
- `continue` 只关闭 channel；lego 随后做传播检查/`Accept`。
- 超时 24h；进程重启导致 channel 丢失 → 订单失败，需重建。这是手动模式的明确限制。
- 自动 provider 的 `Present` 直接调用 API；不阻塞。

#### 4.4.2 DNS 传播检查

- 只查询权威 NS（从 zone 的 NS 记录解析），不信任递归缓存。
- 默认：间隔 2s，超时 120s（可配置）；对 Cloudflare/RFC2136 可放宽。
- 检查 TXT 值精确匹配；CNAME 场景先解析 `_acme-challenge` 的 CNAME 目标。
- 连续失败：订单失败并记录 provider 响应（脱敏）。

#### 4.4.3 多 CA、重试与降级

`internal/acme` 以账户为锚点选择 CA：每个 `(ca_name, email)` 一个账户，订单/续期可通过 `account_id` 显式指定；未指定时使用 `default_ca` 对应的账户。多 CA 的价值在于**发行通道降级**，而不只是并存配置。

- **同 CA 重试**：仅对瞬时错误重试——ACME `badNonce`、HTTP 5xx、网络错误；`rateLimited`、`rejectedIdentifier`、`unauthorized` 等策略错误立即停止，避免放大限流。退避为指数加对称抖动，默认 `2s → 30s`，最多 3 次。
- **跨 CA 切换**：`failover.fallback_cas` 是主 CA 失败后的有序候选。每次尝试使用该 CA 自己的账户（启动时已注册），因此切换不会复用错误的 KID/EAB。策略类错误不触发切换。
- **熔断**：同一 CA 连续 `failure_threshold` 次失败后在 `cooldown` 内标记为不可用，后续请求直接走备用通道；冷却结束后允许一个半开探测，成功即恢复。
- **可观测性**：`certwarden_acme_attempts_total{ca,result}` 记录 `success/retryable_error/permanent_error/circuit_open`，`certwarden_acme_fallbacks_total{from,to}` 记录切换；`IssueResult.CAName/AccountID` 回传最终发行方，日志 `acme.issue.done` 带 `ca`。
- **信任根**：`ca_file` 用于私有 CA 的目录 TLS 与签发链校验；加载时会追加系统根，保证公网 CA 与内部 CA 双通道同时可用。
- **降级失败语义**：所有候选都失败时返回 `errors.Join` 的聚合错误；熔断跳过记为 `ErrCAUnavailable`，调用方可以据此区分“暂时不可用”与配置错误。

### 4.5 续期调度

- 每 `check_interval`（默认 5m）扫描 `status='active'` 且 `not_after < now + before`。
- 触发条件：
  1. ARI `suggestedWindow.start` 已到（优先）；
  2. 无 ARI 时 `not_after - now <= 30d`；
  3. 生命周期比例兜底：剩余 <= 1/3 总寿命（防止 90d 证书在 30d 前被漏掉）；
  4. agent 的 `renew-request`（服务端按 `cert.not_after` 计算剩余时间，健康证书限流
     1 次/24h/证书；剩余 ≤7d 的 critical 证书可绕过冷却；客户端 `days_left` 仅作参考，
     不参与冷却或严重度判定）。
- 去重：`renewals` 部分唯一索引 `WHERE status IN ('scheduled','running')`；插入冲突即跳过。
- 批量执行：每轮最多取 100 条到期记录，默认 `renewal.concurrency: 8` 并发执行（1–64）；
  并发只跨证书，单证书仍由唯一索引保证最多一个 active renewal。
- 退避：失败后 `15m → 1h → 6h → 24h`；连续 3 次失败告警；剩余 <7d 升级为 critical。
- 抖动：每个证书按 ID 哈希加 0–10% 抖动，避免整点尖峰。
- 成功后：写入新 version、清 current 标记、更新 `certificates.current_version`、审计、看板刷新。
- 旧版本保留（默认最近 3 个），永不删除最后一个可用版本。

### 4.6 限流、幂等与并发

- 订单 worker 并发默认 2（ACME/CA 限流友好）；每 CA 独立令牌桶。
- agent API：每 agent 60 req/min；bundle 下载 30 req/min；enroll 每 IP 10/min。
- 续期请求：每证书 1 次/24h；admin 强制续期需幂等键。
- 所有写操作带 `request_id`，审计日志记录 actor/action/target/结果。
- Let's Encrypt 速率限制：默认使用 staging 做集成测试；生产失败时解析 `Retry-After` 并退避；支持切 ZeroSSL。

### 4.7 可观测性

- 日志：`log/slog` JSON；字段 `ts, level, component, request_id, agent_id, cert_id, order_id, error_code`；**禁止**记录私钥、token 明文、DNS 凭据、完整 bundle。
- 指标（Prometheus）：
  - `certwarden_certificates_total{status}`
  - `certwarden_certificate_expiry_seconds{domain}`
  - `certwarden_renewals_total{result}`
  - `certwarden_scheduler_tick_seconds`
  - `certwarden_orders_total{status,challenge}`
  - `certwarden_distribution_requests_total{code}`
  - `certwarden_agents_total{status}`
  - `certwarden_agent_last_seen_seconds{agent}`
  - `certwarden_dns_present_seconds{provider,result}`
  - `certwarden_dashboard_publish_total{result}`
  - family 的类型、HELP、标签、生产者、更新时机与接线状态以 `internal/telemetry/catalog.go`
    为事实来源，运维清单见 `docs/TELEMETRY.md`，看板字段见 `docs/DASHBOARD.md`。
- `/readyz` 检查：DB ping、master key 可解密、CA directory 可达（缓存 1m）、默认 DNS provider 配置存在。
- 审计：登录/创建 agent/改 grant/签发/续期/吊销/下载 bundle/发布看板/备份。

---

## 5. 证书仓库设计

### 5.1 不变式

1. **证书版本不可变**：一个 `certificate_version` 写入后，证书/链/私钥文件不再修改；续期产生新版本。
2. **每个证书最多一个 current version**：数据库部分唯一索引保证。
3. **私钥不以明文进入 DB/日志**：DB 只存加密文件路径和包装方式；明文只在签发/分发内存中存在。
4. **写入前校验**：leaf/chain 可解析、SAN 匹配、私钥匹配、未过期；失败不落库。
5. **先文件后 DB，再切 current**：文件 fsync + rename 成功后，事务写 version 并切 current；崩溃时最多留下孤儿文件，不产生“DB 指向缺失文件”。
6. **软删除**：证书只标记 `revoked/expired`，不物理删除；版本按保留策略 GC，至少保留当前 + 上一个。
7. **所有时间 UTC RFC3339**：`TEXT` 存储，便于 SQLite 排序/比较。
8. **外键开启**：`PRAGMA foreign_keys=ON`；SQLite 单写者（WAL + busy_timeout）。

### 5.2 SQLite schema（v1）

```sql
PRAGMA journal_mode = WAL;
PRAGMA foreign_keys = ON;
PRAGMA busy_timeout = 5000;
PRAGMA synchronous = NORMAL;

CREATE TABLE IF NOT EXISTS schema_migrations (
  version     INTEGER PRIMARY KEY,
  applied_at  TEXT NOT NULL
);

-- DNS provider 配置（凭据加密）
CREATE TABLE IF NOT EXISTS dns_providers (
  name        TEXT PRIMARY KEY,
  kind        TEXT NOT NULL CHECK (kind IN ('manual','cloudflare','rfc2136','acmedns','exec')),
  config_enc  BLOB NOT NULL,
  created_at  TEXT NOT NULL,
  updated_at  TEXT NOT NULL
);

-- 域名 -> zone/provider 映射（长后缀匹配）
CREATE TABLE IF NOT EXISTS domains (
  name         TEXT PRIMARY KEY,          -- FQDN 或 zone apex
  zone         TEXT NOT NULL,
  dns_provider TEXT NOT NULL REFERENCES dns_providers(name) ON UPDATE CASCADE,
  created_at   TEXT NOT NULL,
  notes        TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_domains_zone ON domains(zone);

-- ACME 账号（每个 CA/email 一个）
CREATE TABLE IF NOT EXISTS acme_accounts (
  id                   TEXT PRIMARY KEY,
  ca_name              TEXT NOT NULL,
  directory_url        TEXT NOT NULL,
  email                TEXT NOT NULL,
  account_key_enc_path TEXT NOT NULL,
  kid                  TEXT NOT NULL DEFAULT '',
  status               TEXT NOT NULL DEFAULT 'active'
                       CHECK (status IN ('active','deactivated','revoked')),
  created_at           TEXT NOT NULL,
  UNIQUE (directory_url, email)
);

-- 订单
CREATE TABLE IF NOT EXISTS orders (
  id               TEXT PRIMARY KEY,
  account_id       TEXT NOT NULL REFERENCES acme_accounts(id),
  domains_json     TEXT NOT NULL,
  challenge_type   TEXT NOT NULL CHECK (challenge_type IN ('dns-01','http-01')),
  status           TEXT NOT NULL DEFAULT 'queued'
                   CHECK (status IN ('queued','awaiting_dns','processing','valid','invalid','expired','canceled')),
  acme_order_url   TEXT NOT NULL DEFAULT '',
  error            TEXT NOT NULL DEFAULT '',
  attempts         INTEGER NOT NULL DEFAULT 0,
  idempotency_key  TEXT NOT NULL DEFAULT '',
  trigger          TEXT NOT NULL DEFAULT 'manual'
                   CHECK (trigger IN ('manual','scheduler','agent','ari')),
  created_at       TEXT NOT NULL,
  updated_at       TEXT NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_orders_idem
  ON orders(idempotency_key) WHERE idempotency_key <> '';
CREATE INDEX IF NOT EXISTS idx_orders_status ON orders(status);

-- 每个 identifier 的挑战/待处理 TXT
CREATE TABLE IF NOT EXISTS order_challenges (
  id                TEXT PRIMARY KEY,
  order_id          TEXT NOT NULL REFERENCES orders(id) ON DELETE CASCADE,
  identifier        TEXT NOT NULL,
  challenge_type    TEXT NOT NULL CHECK (challenge_type IN ('dns-01','http-01')),
  dns_provider      TEXT NOT NULL DEFAULT '',
  token             TEXT NOT NULL,
  key_authorization TEXT NOT NULL,
  txt_name          TEXT NOT NULL DEFAULT '',
  txt_value         TEXT NOT NULL DEFAULT '',
  status            TEXT NOT NULL DEFAULT 'pending'
                    CHECK (status IN ('pending','presented','valid','invalid','cleaned')),
  error             TEXT NOT NULL DEFAULT '',
  validated_at      TEXT,
  UNIQUE (order_id, identifier, challenge_type)
);

-- 逻辑证书
CREATE TABLE IF NOT EXISTS certificates (
  id                 TEXT PRIMARY KEY,
  primary_domain     TEXT NOT NULL,
  key_type           TEXT NOT NULL CHECK (key_type IN ('ecdsa-p256','rsa-2048','rsa-4096')),
  issuer             TEXT NOT NULL,
  serial             TEXT NOT NULL,
  fingerprint_sha256 TEXT NOT NULL UNIQUE,
  not_before         TEXT NOT NULL,
  not_after          TEXT NOT NULL,
  status             TEXT NOT NULL DEFAULT 'active'
                     CHECK (status IN ('active','revoked','expired')),
  current_version    INTEGER NOT NULL DEFAULT 0,
  order_id           TEXT REFERENCES orders(id),
  created_at         TEXT NOT NULL,
  updated_at         TEXT NOT NULL,
  revoked_at         TEXT
);
CREATE INDEX IF NOT EXISTS idx_certs_not_after ON certificates(not_after);
CREATE INDEX IF NOT EXISTS idx_certs_status    ON certificates(status);

-- SAN 归一化，便于按域名查询
CREATE TABLE IF NOT EXISTS certificate_names (
  certificate_id TEXT NOT NULL REFERENCES certificates(id) ON DELETE CASCADE,
  name           TEXT NOT NULL,
  is_wildcard    INTEGER NOT NULL DEFAULT 0 CHECK (is_wildcard IN (0,1)),
  PRIMARY KEY (certificate_id, name)
);
CREATE INDEX IF NOT EXISTS idx_cert_names_name ON certificate_names(name);

-- 不可变版本
CREATE TABLE IF NOT EXISTS certificate_versions (
  id                 TEXT PRIMARY KEY,
  certificate_id     TEXT NOT NULL REFERENCES certificates(id) ON DELETE CASCADE,
  version            INTEGER NOT NULL,
  cert_pem_path      TEXT NOT NULL,
  chain_pem_path     TEXT NOT NULL,
  fullchain_pem_path TEXT NOT NULL,
  privkey_enc_path   TEXT NOT NULL,
  key_wrap           TEXT NOT NULL,                 -- 例: aes-256-gcm:v1
  serial             TEXT NOT NULL,
  fingerprint_sha256 TEXT NOT NULL,
  not_before         TEXT NOT NULL,
  not_after          TEXT NOT NULL,
  issued_at          TEXT NOT NULL,
  order_id           TEXT REFERENCES orders(id),
  is_current         INTEGER NOT NULL DEFAULT 0 CHECK (is_current IN (0,1)),
  created_at         TEXT NOT NULL,
  UNIQUE (certificate_id, version)
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_one_current_version
  ON certificate_versions(certificate_id) WHERE is_current = 1;
CREATE INDEX IF NOT EXISTS idx_versions_cert
  ON certificate_versions(certificate_id, version DESC);

-- agent 身份
CREATE TABLE IF NOT EXISTS agents (
  id                    TEXT PRIMARY KEY,
  name                  TEXT NOT NULL UNIQUE,
  signing_public_key    TEXT NOT NULL,   -- Ed25519 PEM
  encryption_public_key TEXT NOT NULL,   -- X25519 base64
  status                TEXT NOT NULL DEFAULT 'active'
                        CHECK (status IN ('active','revoked')),
  version               TEXT NOT NULL DEFAULT '',
  created_at            TEXT NOT NULL,
  last_seen_at          TEXT,
  revoked_at            TEXT
);

-- 按域名授权（pattern 语义见 §6.5）
CREATE TABLE IF NOT EXISTS agent_domain_grants (
  agent_id       TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
  domain_pattern TEXT NOT NULL,
  created_at     TEXT NOT NULL,
  created_by     TEXT NOT NULL,
  PRIMARY KEY (agent_id, domain_pattern)
);
CREATE INDEX IF NOT EXISTS idx_grants_pattern ON agent_domain_grants(domain_pattern);

-- enroll / refresh token（只存哈希）
CREATE TABLE IF NOT EXISTS agent_tokens (
  id          TEXT PRIMARY KEY,
  agent_id    TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
  kind        TEXT NOT NULL CHECK (kind IN ('enroll','refresh')),
  family_id   TEXT NOT NULL,
  token_hash  BLOB NOT NULL UNIQUE,
  expires_at  TEXT NOT NULL,
  used_at     TEXT,
  revoked_at  TEXT,
  replaced_by TEXT,
  created_at  TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_tokens_agent ON agent_tokens(agent_id, kind);

-- agent 安装/重载上报（看板/漂移检测）
CREATE TABLE IF NOT EXISTS agent_cert_reports (
  agent_id           TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
  certificate_id     TEXT NOT NULL REFERENCES certificates(id) ON DELETE CASCADE,
  version            INTEGER NOT NULL,
  fingerprint_sha256 TEXT NOT NULL,
  installed_at       TEXT NOT NULL,
  last_seen_at       TEXT NOT NULL,
  reload_status      TEXT NOT NULL DEFAULT 'pending'
                     CHECK (reload_status IN ('ok','failed','skipped','pending')),
  reload_error       TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (agent_id, certificate_id)
);

-- 续期记录；部分唯一索引保证同一证书最多一个 active
CREATE TABLE IF NOT EXISTS renewals (
  id             TEXT PRIMARY KEY,
  certificate_id TEXT NOT NULL REFERENCES certificates(id) ON DELETE CASCADE,
  trigger        TEXT NOT NULL CHECK (trigger IN ('scheduler','agent','manual','ari')),
  status         TEXT NOT NULL DEFAULT 'scheduled'
                 CHECK (status IN ('scheduled','running','succeeded','failed','skipped')),
  scheduled_at   TEXT NOT NULL,
  started_at     TEXT,
  finished_at    TEXT,
  error          TEXT NOT NULL DEFAULT '',
  created_at     TEXT NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_one_active_renewal
  ON renewals(certificate_id) WHERE status IN ('scheduled','running');
CREATE INDEX IF NOT EXISTS idx_renewals_due ON renewals(status, scheduled_at);

-- 审计
CREATE TABLE IF NOT EXISTS audit_log (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  at          TEXT NOT NULL,
  actor       TEXT NOT NULL,
  action      TEXT NOT NULL,
  target      TEXT NOT NULL,
  detail_json TEXT NOT NULL DEFAULT '{}',
  request_id  TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_audit_at ON audit_log(at);

-- 运行期设置（active token key 等）
CREATE TABLE IF NOT EXISTS settings (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
);

PRAGMA user_version = 1;
```

### 5.3 文件布局

```text
/var/lib/certwarden/                        0700 certwarden:certwarden
├── certwarden.db                           0600
├── master.key                              0600  # 或 systemd credential，二者不并存
├── token-signing/
│   └── <kid>.key                           0600  # Ed25519 私钥（active + 轮换保留）
├── acme/
│   └── <ca_name>/<account_id>/key.pem.enc  0600
├── certs/
│   └── <cert_id>/<version>/
│       ├── cert.pem                        0644  # leaf
│       ├── chain.pem                       0644  # issuer chain
│       ├── fullchain.pem                   0644  # leaf + chain
│       ├── privkey.pem.enc                 0600  # AES-256-GCM
│       └── meta.json                       0644  # 序列号/指纹/SAN/时间
├── tmp/                                    0700  # 同文件系统，供 rename
└── dashboard/                              0755  # 可发布 page-dir（无密钥）
```

约束：

- `tmp/` 与 `certs/` 必须在同一文件系统，保证 `rename(2)` 原子。
- 所有写入使用 `O_CREATE|O_EXCL|O_WRONLY`（临时文件）→ `fsync` → `rename` → `fsync(dir)`。
- p23 起 5 个版本文件并行写入并各自 `fsync`（共享文件系统 journal commit）；常规续期只同步
  staging 与版本父目录，`certs/` 根目录仅在首次创建证书目录时同步。持久化语义不变。
- 文件路径只由服务端生成；`cert_id` 正则 `^cert_[0-9a-z]{20,}$`，`version` 为正整数；拒绝 `..`、`/`、符号链接。
- 私钥文件不进入备份的“可读副本”？备份包含加密文件；master key 单独保管，二者分开存放。

### 5.4 私钥加密与密钥管理

**静态加密**：

- 算法：AES-256-GCM；随机 12B nonce；AAD 绑定上下文。
- 文件格式：`CW1.<key_id>.<base64url(nonce)>.<base64url(ciphertext)>`。
- AAD：`certwarden:v1:<cert_id>:<version>:privkey`。
- master key：32B 随机，`CERTWARDEN_MASTER_KEY`（base64）或 systemd `LoadCredential=master.key`；文件模式 0600。
- 轮换：`warden-server keys rotate-master` 生成新 key_id，重加密所有 `privkey.pem.enc`/account key；旧 key 保留到重加密完成。格式中的 `key_id` 为将来多 key 预留。

**传输加密**：

- TLS 1.3 + 服务端证书校验（Nexus 模式可 pin）。
- bundle 中的私钥再用 agent 的 X25519 公钥封装：
  - `box.SealAnonymous`（X25519 + XSalsa20-Poly1305），输出 `ephemeral_pk(32B) || ciphertext`；nonce 由双方公钥派生，不额外存储；
  - 字段 `sealed_private_key`（base64）；agent 用本地 X25519 私钥 `box.OpenAnonymous` 解封。
- `distribution.encrypt_bundles` 只支持 `true`（省略等同 `true`）；显式 `false` 会被配置校验
  拒绝并提示修复，因为 agent bundle 始终要求密封私钥。

**日志/错误**：

- 私钥、token、DNS 凭据、account key 永不进入 `slog` 字段；错误包装只保留操作与 ID。
- HTTP body 限制（bundle 响应除外），请求日志不记录 Authorization/签名原文。

### 5.5 事务与版本切换

续期成功写入流程：

```text
1. 在 tmp/ 写入 cert/chain/fullchain/privkey.enc/meta，fsync
2. rename tmp/<id> -> certs/<cert_id>/<version>
3. BEGIN IMMEDIATE
   a. UPDATE certificate_versions SET is_current=0 WHERE certificate_id=? AND is_current=1
   b. INSERT certificate_versions(..., version=n+1, is_current=1)
   c. UPDATE certificates SET current_version=n+1, serial=?, fingerprint=?, not_before=?, not_after=?, updated_at=?
   d. INSERT audit_log
   COMMIT
4. 若 DB 失败：删除刚 rename 的目录（或留作孤儿，后台 GC）；current 仍指向旧版本
5. 成功后：dashboard 刷新；旧版本按保留策略 GC（保留当前 + 最近 2 个）
```

`BEGIN IMMEDIATE` 避免并发写升级锁冲突；SQLite 连接池设置 `MaxOpenConns(1)` 用于写连接，读连接可多个（WAL）。

### 5.6 查询与域名匹配

按请求域名查找候选证书：

```sql
-- 精确匹配 + 一级通配符匹配（通配符只匹配一个 label）
SELECT c.*
FROM certificates c
JOIN certificate_names n ON n.certificate_id = c.id
WHERE c.status = 'active'
  AND c.not_after > ?
  AND n.name IN (?, ?);
-- 参数: now, requested_name, '*.' || parent_domain(requested_name)
```

然后 Go 侧用 `Covers(pattern, name)` 做最终判定（见 §6.5），并要求 **证书的所有 SAN 都被该 agent 的 grants 覆盖**，才允许列出/下载。这样不会因为一张多 SAN 证书泄露未授权域名。

多 SAN 证书的授权规则：

- 若证书 SAN = `[example.com, www.example.com]`，agent 必须同时拥有覆盖两者的 grant（如 `example.com` + `*.example.com`，或显式两条）。
- 若只授权其中一个，服务端不返回该证书；admin 应拆分证书或补 grant。
- 通配符证书 SAN `*.example.com` 本身按字面匹配 grant `*.example.com`；`example.com` 的 grant 不覆盖 `*.example.com`（反之亦然）。

### 5.7 备份与恢复

- `warden-server backup --out /backup/certwarden-YYYYmmdd.tar.gz`：
  1. `VACUUM INTO '/tmp/snapshot.db'`（一致性快照）；
  2. 打包 `snapshot.db`、`certs/`、`acme/`、`token-signing/`（可选）、`meta.json`、manifest（版本/校验和）；
  3. **不打包** `master.key`；备份包用 age/restic 加密后异地存放。
- 恢复：`warden-server restore --backup <tar.gz> --data-dir <dir> --master-key <key>` 会安全解包、校验 manifest、激活数据库、按需重写绝对路径并自动验证；也可在临时目录执行 `warden-server restore-drill --backup <tar.gz> --master-key <key>`，校验所有 current version 的证书/私钥/SAN/链/有效期后自动清理。
- 安装与自检：`deploy/install.sh` 负责用户/目录/权限、systemd、Caddy 片段和版本化升级/回滚；`warden-server doctor` 与 `deploy/install.sh doctor` 提供数据层和资产层自检，均以非零退出码表示失败。
- 全链路演练：`warden-server drill` 用本地临时 CA 在隔离目录执行签发、续期、备份、恢复和校验；`deploy/drill.sh` 把 staging 安装、doctor 与 drill 串成一条命令。`/metrics` 的 Prometheus 告警规则见 `deploy/prometheus/`。
- `warden-server verify` 可单独复核 DB 完整性、schema、证书文件存在性、指纹/序列号/SAN 匹配、私钥解密与链签名。
- 每季度演练一次，并保留 JSON 报告；恢复后 agent 会按 ETag 重新拉取（无需手动通知）。
- 可复制的 systemd、Docker Compose、备份/演练脚本与示例配置见 `deploy/README.md`；完整运维手册见 `docs/DEPLOY.md`。
- 灾难场景：master key 丢失 = 所有私钥不可用，只能全部重签；因此 master key 必须离线保管两份。

---

## 6. 分发 token 协议

### 6.1 角色与生命周期

```
admin --create agent--> agents 表 + grants
                         │
                         └─ 一次性 enroll_token（24h，单次使用，只存哈希）
agent --enroll(公钥)----> 验证 enroll_token → 创建 refresh_token（30d，轮换）
                         │
agent --refresh---------> 轮换 refresh_token → 新 access_token（15m）
                         │
agent --API + PoP-------> 服务端校验 access_token + 请求签名 + DB grant
```

- **enroll token**：高熵随机（32B），单次使用，24h 过期；只存 SHA-256。
- **refresh token**：高熵随机（32B），30d，轮换；只存 SHA-256；带 `family_id`，重用即撤销整个 family + agent。
- **access token**：Ed25519 签名，15m，无状态；agent 视为不透明字符串；服务端校验。
- agent 本地只持久化 refresh token（0600）；access token 只在内存。

### 6.2 注册与刷新

**Enroll**

```http
POST /v1/agent/enroll
Content-Type: application/json

{
  "enroll_token": "cwe_...",
  "name": "vps-sg-1",
  "agent_version": "0.1.0",
  "signing_public_key": "-----BEGIN PUBLIC KEY-----\n...\n-----END PUBLIC KEY-----",
  "encryption_public_key": "base64url(x25519 32B)"
}
```

```http
201 Created
{
  "agent_id": "agt_01J...",
  "refresh_token": "cwr_...",
  "access_token": "cwa_...",
  "access_expires_at": "2026-12-11T15:05:00Z",
  "server_time": "2026-12-11T14:50:00Z"
}
```

服务端：
1. 校验 enroll token 哈希、未使用、未过期；
2. 校验名称唯一、公钥格式；
3. 事务：标记 token used、插入 agent、写入 grants（创建时指定）、生成 refresh token；
4. 审计 `agent.enrolled`。

**Refresh**

```http
POST /v1/agent/token/refresh
Authorization: Bearer <access_token>          # 允许过期 token，仅用于定位 agent
X-CW-Agent / Timestamp / Nonce / Signature    # 必须 PoP

{ "refresh_token": "cwr_..." }
```

- 校验 refresh token 哈希、未使用、未过期、agent active；
- 生成新 refresh token，旧 token 标记 `used_at`/`replaced_by`；
- 若旧 token 已被使用过（重放）：撤销整个 family、agent 置 `revoked`、审计 `token.reuse_detected`，返回 401；
- 返回新 access + 新 refresh。

### 6.3 Access token 格式

采用 JWT 兼容的紧凑格式（header.payload.signature），但只实现 EdDSA 子集；不引入 JWT 库，使用 `encoding/json` + `encoding/base64` + `crypto/ed25519`。

Header：

```json
{"alg":"EdDSA","typ":"JWT","kid":"tk_7f3a1c2d"}
```

Claims：

```json
{
  "iss": "certwarden",
  "sub": "agt_01J...",
  "aud": "warden-server",
  "scope": ["cert:list","cert:read","cert:report","cert:renew-request"],
  "domains": ["example.com","*.example.com"],
  "iat": 1765459200,
  "exp": 1765460100,
  "jti": "tok_01J..."
}
```

校验：

1. 签名（按 `kid` 找公钥；支持轮换期多 key）；
2. `alg=EdDSA`、`iss/aud` 固定；
3. `exp > now-120s`、`iat <= now+120s`；
4. `sub` 对应 agent 存在且 `status=active`；
5. `jti` 不要求在 access token 上做全局重放缓存（读操作可接受 15m 内重放）；**但请求 PoP 的 nonce 必须去重**（见 §6.4）；
6. 域名：token 的 `domains` 只是快照；**最终以 DB `agent_domain_grants` 为准**（即时撤销）。

### 6.4 请求签名（Proof of Possession）

目的：即使 access token 被窃，没有 agent 的 Ed25519 私钥也不能下载 bundle。

规范字符串：

```text
CW1
<HTTP method uppercase>
<path with query, 原样，不含 scheme/host>
<unix timestamp seconds>
<nonce base64url(16B)>
<lowercase hex SHA-256(request body)>     # GET 用空 body 的哈希
```

签名：

```text
signature = base64url(ed25519.Sign(agent_signing_key, canonical))
```

请求头：

```text
X-CW-Agent: agt_...
X-CW-Timestamp: 1765459200
X-CW-Nonce: 9jW... 
X-CW-Signature: 3k...
Authorization: Bearer <access_token>
```

服务端：

- 时间窗 ±120s（可配置）；
- 每个 agent 维护 10m 的 nonce LRU/布隆过滤器；重复 nonce 返回 401；
- 从 `sub` 查 agent 公钥验签；
- body 读取后计算 SHA-256；限制最大 body（报告接口 64KB）；
- TLS 仍必须启用；PoP 是纵深防御，不替代 TLS。

### 6.5 域名授权匹配

Grant pattern 语法：

| pattern | 匹配 | 不匹配 |
|---|---|---|
| `example.com` | `example.com` | `www.example.com`、`a.b.example.com` |
| `*.example.com` | `www.example.com`、`a.example.com` | `example.com`、`a.b.example.com` |
| `*.b.example.com` | `a.b.example.com` | `b.example.com`、`a.c.b.example.com` |

实现：

```go
func Covers(pattern, name string) bool {
    pattern = strings.ToLower(strings.TrimSuffix(pattern, "."))
    name = strings.ToLower(strings.TrimSuffix(name, "."))
    if pattern == name {
        return true
    }
    if strings.HasPrefix(pattern, "*.") {
        suffix := pattern[1:] // ".example.com"
        if !strings.HasSuffix(name, suffix) {
            return false
        }
        label := strings.TrimSuffix(name, suffix)
        return label != "" && !strings.Contains(label, ".")
    }
    return false
}
```

- 不支持 `**`、正则、中间通配；需要多级子域时显式列出或按业务拆分。
- 证书 SAN 中的通配符按字面处理：`Covers("*.example.com","*.example.com") == true`（相等分支）。
- 授权检查函数：

```go
func Authorized(grants []string, names []string) bool {
    for _, n := range names {
        ok := false
        for _, g := range grants {
            if Covers(g, n) { ok = true; break }
        }
        if !ok { return false }
    }
    return true
}
```

### 6.6 撤销与轮换

| 操作 | 行为 |
|---|---|
| 撤销 agent | `agents.status=revoked`；撤销全部 refresh token；access token 因 DB 校验立即失效；审计 |
| 撤销单个 grant | 删除 grant；下一次请求即拒绝；不回收已下载的私钥（无法回收，需换证书/密钥） |
| 轮换 agent 密钥 | 生成新 enroll token + 要求重新注册；旧 agent 置 revoked；旧证书可继续用直到续期 |
| refresh 重用 | 撤销 family + agent；看板/告警提示 |
| token 签名 key 轮换 | 新 key 设为 active；旧 key 保留至少 access TTL；`kid` 选择；无需 agent 操作 |
| 证书私钥泄露 | 吊销证书 + 重新签发新 key；agent 拉取新版本；审计 |

### 6.7 传输与 Nexus

- **公网模式**：Caddy/nginx 终止 TLS；`warden-server` 监听 `127.0.0.1:8443`；HTTP/2 可选；HSTS。
- **Nexus 模式**：
  - 服务端加入 `certwarden` 网络，发布 `warden.<net>.nexus:8443`（部署脚本用 `nexus publish`/端口发布；具体命令由 W-13 对接）。
  - agent 配置 `server_url=https://warden.certwarden.nexus:8443`；`nexusd` 负责 `.nexus` 解析/覆盖网路由。
  - agent 可选 `expected_node_id`，`warden-agent doctor` 通过 `nexus node info` 校验；运行时以 TLS 证书 pin/CA 校验为主。
  - Nexus ACL 只允许 agent 节点访问 8443；管理面绝不发布。
- **mTLS（可选增强）**：Nexus 内可为 agent 签发客户端证书；服务端 `tls.RequireAndVerifyClientCert`；token+PoP 仍然保留（双因素）。
- 失败回退：agent 配置 `fallback_url`（公网）；仅在 Nexus 连接失败时使用；不得静默降级到明文 HTTP。

### 6.8 分发 API 示例

**列出**

```http
GET /v1/agent/certificates?domain=foo.example.com
Authorization: Bearer ...
X-CW-Agent: agt_...
X-CW-Timestamp: ...
X-CW-Nonce: ...
X-CW-Signature: ...
```

```json
{
  "certificates": [
    {
      "id": "cert_01j...",
      "primary_domain": "example.com",
      "names": ["example.com", "*.example.com"],
      "issuer": "Let's Encrypt",
      "not_after": "2027-03-10T12:00:00Z",
      "current_version": 3,
      "fingerprint_sha256": "…",
      "bundle_etag": "\"sha256:…\""
    }
  ]
}
```

**下载 bundle**

```http
GET /v1/agent/certificates/cert_01j.../bundle
If-None-Match: "sha256:…"
```

- `200`：`application/vnd.certwarden.bundle+json`，带 `ETag`、`X-CW-Fingerprint`；
- `304`：未变化；
- `403 domain_not_granted`：证书含未授权 SAN；
- `410`：证书已吊销/过期。

Bundle 示例：

```json
{
  "schema": "certwarden.bundle/v1",
  "certificate_id": "cert_01j...",
  "version": 3,
  "primary_domain": "example.com",
  "names": ["example.com", "*.example.com"],
  "issuer": "Let's Encrypt",
  "serial": "03:...",
  "not_before": "2026-12-10T12:00:00Z",
  "not_after": "2027-03-10T12:00:00Z",
  "fingerprint_sha256": "…",
  "chain_pem": "-----BEGIN CERTIFICATE-----\n...",
  "fullchain_pem": "-----BEGIN CERTIFICATE-----\n...",
  "sealed_private_key": "base64url(ephemeral_pk || ciphertext)",
  "sealed_key_alg": "x25519-xsalsa20-poly1305-sealedbox",
  "digest_sha256": "sha256 over canonical bundle fields (excluding digest_sha256)"
}
```

`digest_sha256` 计算：对 UTF-8 字符串按以下顺序拼接后做 SHA-256（字段间单个 `\n`，末尾无 `\n`）：

```text
schema
certificate_id
version（十进制）
fingerprint_sha256
fullchain_pem
sealed_private_key
```

`ETag` 使用 `"sha256:<digest_sha256>"`；agent 只在 digest 变化时重新安装。

**上报**

```http
POST /v1/agent/reports
{
  "certificate_id": "cert_01j...",
  "version": 3,
  "fingerprint_sha256": "…",
  "installed_at": "2026-12-11T14:55:00Z",
  "reload_status": "ok",
  "reload_error": ""
}
```

- 服务端校验所有契约必填字段：`certificate_id` 非空、`version > 0`、`fingerprint_sha256`
  非空、`installed_at` 非零、`reload_status ∈ {ok, failed, skipped, pending}`；缺失或
  非法返回 400 `bad_request`。
- `version` 必须对应该证书已存储的版本，且规范化后的 `fingerprint_sha256` 必须与该版本
  指纹一致，否则返回 400 并且不写入报告、不更新 agent 的 last_seen / 状态。

**催续期**

```http
POST /v1/agent/certificates/cert_01j.../renew-request
{ "reason": "local_cert_expiring", "days_left": 21 }
```

- 返回 `202 {"renewal_id":"..."}` 或 `200 {"status":"already_scheduled"}`；
- 服务端按证书行计算剩余天数：健康证书每 24h 限一次，剩余 ≤7d 时可立即重试；
  `days_left` 只是 agent 提示，不能用于绕过限流或改变 `renewal.failed` 严重度。

---

## 7. Agent 设计

### 7.1 运行模型

单进程、常驻循环；也可 `--once` 由 systemd timer/CI 调用。

```
load config/state
loop:
  ensure token (refresh if within 80% TTL)
  list authorized certificates (filter config.manage)
  for each cert:
    if local fingerprint == remote fingerprint and reload last ok: continue
    fetch bundle (If-None-Match)
    verify bundle (digest, chain, SAN, key match, expiry)
    decrypt private key (sealed box)
    stage files → validate hooks → atomic install
    run reload hooks (only if changed)
    report installation/reload status
  sleep(check_interval + jitter)
```

状态机：

```
UNENROLLED → ENROLLING → READY → SYNCING → INSTALLING → RELOADING → READY
                                   ↘ BACKOFF (network/5xx)
                                   ↘ DEGRADED (hook failed / disk error)
                                   ↘ UNAUTHORIZED (revoked/grant lost)
```

- `UNAUTHORIZED`：停止重试，打印明确指引（联系管理员），继续服务旧证书。
- `DEGRADED`：旧证书继续服务；指数退避重试安装/重载；告警。
- 进程重启：从磁盘状态恢复；若 refresh token 丢失，需重新 enroll（管理员发新 token）。

### 7.2 配置（`/etc/certwarden/agent.yaml`）

```yaml
server_url: "https://warden.certwarden.nexus:8443"
fallback_url: "https://warden.example.com:8443"
agent_name: "vps-sg-1"
state_dir: "/var/lib/certwarden-agent"
output_dir: "/etc/certwarden/certs"
check_interval: "6h"
jitter: "10m"
renew_before: "720h"
http_timeout: "30s"

tls:
  ca_file: "/etc/certwarden/ca.pem"        # 私有 CA 时使用；公网 CA 可省略
  server_name: "warden.certwarden.nexus"
  pin_sha256: ""                           # 可选：证书 SPKI pin

nexus:
  enabled: true
  expected_node_id: ""                     # 可选：doctor 校验
  use_http_proxy: false                    # true 时用 127.0.0.1:10809
  proxy_url: "http://127.0.0.1:10809"

manage:                                    # 可选；为空表示拉取所有被授权证书
  - "example.com"
  - "*.example.com"

files:
  key_mode: "0600"
  cert_mode: "0644"
  owner: "root:root"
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

### 7.3 拉取、校验、解密

1. **TLS**：系统根或 `ca_file`；`server_name` 必须匹配；可选 SPKI pin。
2. **bundle digest**：按规范重算 `digest_sha256`；不匹配即拒绝。
3. **证书链**：`x509.ParseCertificates`；leaf 的 SAN 必须等于 bundle `names`；`NotAfter > now`；`NotBefore <= now+5m`。
4. **链验证**：`leaf.Verify` 到系统根或配置根；允许 intermediates 由 bundle 提供。
5. **私钥匹配**：解封后解析私钥，比较公钥与 leaf 公钥；不匹配即拒绝，且不写盘。
6. **解密**：`box.OpenAnonymous(sealed, &agentX25519Private)`；失败视为 bundle 损坏/非本 agent，记录错误（不含密文）。
7. **路径**：输出路径 = `output_dir/<cert_id>/<version>/`；拒绝 `cert_id` 非法字符；使用 `O_NOFOLLOW`。
8. **内存清理**：私钥 `[]byte` 写盘后尽量清零；不打印。

### 7.4 原子安装

```text
1. 在 output_dir/.staging/<cert_id>-<version>-<rand>/ 写入:
   cert.pem, chain.pem, fullchain.pem, privkey.pem, meta.json
   - 目录 0700；私钥 0600；证书 0644
   - fsync 每个文件 + 目录
2. 运行 `on: ["validate"]` 的 hooks，env 指向 staging 路径
   - 失败：删除 staging，保留当前版本，返回错误
3. rename staging -> output_dir/<cert_id>/<version>
4. 原子切换 current:
   - 若使用目录布局：创建临时 symlink `current.tmp` -> <version>，rename 为 `current`
   - 若使用固定文件路径（nginx 常见）：对每个目标文件 temp+rename
5. 运行 reload hooks（env 指向 current 路径）
6. 成功：写 state（fingerprint/version/hook result）；保留最近 N 个版本
7. 失败：保留新版本（证书本身有效），current 仍指向新版本；标记 DEGRADED，重试 reload
   - 配置 `rollback_on_failure: true` 时，切回 previous 并重跑 reload（默认 false）
```

Hook 环境变量：

```text
CERTWARDEN_EVENT=validate|issued|renewed|changed|unchanged|rollback
CERTWARDEN_CERT_ID=cert_...
CERTWARDEN_DOMAINS=example.com,*.example.com
CERTWARDEN_CERT_PATH=/etc/certwarden/certs/cert_.../current/cert.pem
CERTWARDEN_CHAIN_PATH=...
CERTWARDEN_FULLCHAIN_PATH=...
CERTWARDEN_KEY_PATH=...
CERTWARDEN_FINGERPRINT=...
CERTWARDEN_NOT_AFTER=2027-03-10T12:00:00Z
CERTWARDEN_STAGING=1          # validate hooks 时为 1
```

### 7.5 重载钩子

- **argv 数组**，默认 `shell=false`；需要 shell 时显式 `shell: true` 并记录审计（不推荐）。
- 顺序执行；每个 hook 独立超时；超时杀整个进程组；stdout/stderr 截断 4KB 写入日志。
- 只在证书指纹变化或上次 hook 失败时执行；`on: ["unchanged"]` 可强制每次执行（默认不）。
- 失败重试：`15s → 1m → 5m`，最多 3 次；仍失败则标记 `reload_status=failed`，看板红色，下一次同步继续尝试。
- 常见示例：
  - nginx：`["systemctl", "reload", "nginx"]`，前置 `["nginx", "-t"]`；
  - caddy：`["systemctl", "reload", "caddy"]` 或 `["caddy", "reload", "--config", "/etc/caddy/Caddyfile"]`；
  - postfix：`["systemctl", "reload", "postfix"]`；
  - dovecot：`["systemctl", "reload", "dovecot"]`；
  - haproxy：`["systemctl", "reload", "haproxy"]`。
- 不自动修改服务配置；agent 只负责把文件放到约定路径并触发重载。服务配置由配置管理/人维护。

### 7.6 Nexus 对接

- `server_url` 使用 `warden.<net>.nexus`；agent 不直接依赖 Nexus SDK，只依赖系统 DNS/覆盖网。
- 前提：`nexusd` 已运行、已加入同一网络、有到服务端节点的路由；`warden-agent doctor` 做预检：
  - 解析 `server_url`；
  - TLS 握手 + 证书校验/pin；
  - 可选：`nexus node info <server>` 校验 `expected_node_id`；
  - `GET /healthz`。
- 若 Nexus 路由不可用：使用 `fallback_url`（公网）；日志明确 `transport=fallback`，看板展示。
- 服务端发布：
  - 部署脚本在 VPS 上执行 `nexus publish`/端口发布，把 `127.0.0.1:8443` 暴露为 `warden.<net>.nexus:8443`；
  - Nexus ACL 仅允许 certwarden agent 节点；不发布 admin socket/端口。
  - 若当前 Nexus 版本只支持工作区/WebDAV 而不支持服务发布，则退化为“overlay IP + TLS”，agent 配置直接用 overlay IP；公网 fallback 仍可用。
- 看板：agent 不需要访问 page-dir；看板由人/监控通过 Nexus 工作区读取。

### 7.7 自愈、退避、离线

- 网络错误/5xx：指数退避 `30s → 1m → 5m → 15m → 1h`，上限 1h；恢复后立即同步。
- 401：尝试一次 refresh；仍失败 → `UNAUTHORIZED`，停止高频重试（每小时一次），保留旧证书。
- 403：grant 被撤销/证书 SAN 不再授权 → 跳过该证书并告警，不删除本地文件（避免服务中断）。
- 本地证书过期但服务端无新证书：看板 critical + 告警；agent 继续重试。
- 磁盘满/权限错误：`DEGRADED`，不破坏旧文件；告警。
- 时钟偏差：用 `server_time` 计算偏移；>5m 告警；续期判断用本地时间但记录偏差。

### 7.8 部署模型

#### Linux（首选，systemd）

```ini
# /etc/systemd/system/warden-agent.service
[Unit]
Description=certwarden agent
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=root
ExecStart=/usr/local/bin/warden-agent run --config /etc/certwarden/agent.yaml
Restart=on-failure
RestartSec=10
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ProtectHome=true
ReadWritePaths=/etc/certwarden /var/lib/certwarden-agent
# 按需加入服务目录：/etc/nginx /etc/caddy /etc/postfix ...
TimeoutStopSec=30

[Install]
WantedBy=multi-user.target
```

- 默认 root：因为要写 `/etc/...` 并 `systemctl reload`；用 `NoNewPrivileges`、`ProtectSystem=strict`、`ReadWritePaths` 白名单收敛。
- 非 root 替代：agent 以 `certwarden` 用户运行，hooks 用 `sudo -n` 白名单（`/etc/sudoers.d/certwarden` 只允许特定 `systemctl reload` 命令）；证书目录 group 可读。MVP 默认 root，文档给出非 root 方案。
- 安装：`install -m 0755 warden-agent /usr/local/bin/`；创建用户/目录；`systemctl daemon-reload && enable --now`。
- 升级：替换二进制 + `systemctl restart`；状态/证书保留；版本上报到看板。

#### macOS（launchd）

- `LaunchDaemon` plist；`UserName=root`；`RunAtLoad=true`；`KeepAlive`；hooks 用 `launchctl kickstart -k`。
- 路径：`/usr/local/etc/certwarden/agent.yaml`、`/usr/local/var/certwarden-agent`。

#### Windows（服务）

- 用 `sc.exe create` 或 WinSW 包装；证书路径 `C:\ProgramData\certwarden\certs`；hooks 用 `powershell -NoProfile -Command Restart-Service ...`（argv 形式，禁用 shell 拼接）。
- 文件 ACL：私钥仅 SYSTEM/Administrators 可读。

### 7.9 安全加固

- 私钥/refresh token 文件 0600；目录 0700；umask 077。
- 不跟随符号链接；写入前 `EvalSymlinks` 校验目标在允许根目录内。
- 不执行来自服务端的任意命令；hooks 只在本地配置，服务端无法下发命令。
- bundle/证书大小限制（如 2MB）；HTTP 超时；TLS 最低 1.3（可配 1.2 兼容旧系统，但生产建议 1.3）。
- 日志脱敏；崩溃日志不含私钥/token。
- 可选：`agent` 以只读根文件系统运行，证书目录单独挂载。

---

## 8. 到期看板

### 8.1 数据模型

看板快照由 DB 实时生成（不额外维护表）：

```go
type Snapshot struct {
    GeneratedAt  time.Time   `json:"generated_at"`
    Summary      Summary     `json:"summary"`
    Certificates []CertRow   `json:"certificates"`
    Agents       []AgentRow  `json:"agents"`
}

type Summary struct {
    Total    int `json:"total"`
    OK       int `json:"ok"`
    Warning  int `json:"warning"`
    Critical int `json:"critical"`
    Expired  int `json:"expired"`
    Revoked  int `json:"revoked"`
    Drift    int `json:"drift"`
}

type CertRow struct {
    ID             string    `json:"id"`
    PrimaryDomain  string    `json:"primary_domain"`
    Names          []string  `json:"names"`
    Issuer         string    `json:"issuer"`
    NotAfter       time.Time `json:"not_after"`
    DaysLeft       int       `json:"days_left"`
    State          string    `json:"state"` // ok|warning|critical|expired|revoked
    CurrentVersion int       `json:"current_version"`
    LastRenewal    *Renewal  `json:"last_renewal,omitempty"`
    Agents         []AgentCertStatus `json:"agents"`
}

type AgentCertStatus struct {
    AgentID       string    `json:"agent_id"`
    AgentName     string    `json:"agent_name"`
    LastSeen      time.Time `json:"last_seen"`
    InstalledVersion int    `json:"installed_version"`
    Fingerprint   string    `json:"fingerprint"`
    ReloadStatus  string    `json:"reload_status"`
    ReloadError   string    `json:"reload_error"`
    Drift         bool      `json:"drift"` // 本地指纹 != 服务端 current
}
```

状态阈值：

| 状态 | 条件 | 颜色 |
|---|---|---|
| `ok` | `days_left > 30` | 绿 |
| `warning` | `7 < days_left <= 30` | 黄 |
| `critical` | `0 < days_left <= 7` | 红 |
| `expired` | `days_left <= 0` | 深红/闪烁 |
| `revoked` | 证书 status=revoked | 灰 |
| `drift` | 任一 agent 指纹 != current，或 reload failed | 紫/红标 |

### 8.2 静态页与 JSON

- 输出：
  - `index.html`：单文件、内联 CSS、可选少量内联 JS（排序/过滤）；无 CDN/外部字体；`<meta http-equiv="refresh" content="300">`；CSP 允许 `unsafe-inline` 样式/脚本，禁止外部资源。
  - `status.json`：机器可读；`Cache-Control: no-store`。
  - `history.json`（可选）：最近 90 天续期事件，供趋势图。
- 页面内容：
  - 顶部汇总卡片：总数/警告/严重/过期/漂移；
  - 证书表：主域名、SAN 数、签发者、到期日、剩余天数、当前版本、最近续期结果、已分发 agent 数、漂移标记；
  - agent 表：名称、版本、最后在线、已安装证书数、最近重载状态；
  - 排序：默认按剩余天数升序；支持按域名/状态过滤（JS 不可用时服务端默认顺序仍可用）。
- 生成：`dashboard.Build(ctx)` 读 DB（只读连接）+ 生成快照；模板 `html/template`；`go:embed` 静态资源；写入临时文件 → rename；生成失败保留上一版并告警。
- 触发：每 `refresh_interval` + 续期/上报/手动发布事件后去抖（如 5s 内合并）。

### 8.3 Nexus page-dir 发布

```go
type Publisher interface {
    Publish(ctx context.Context, files map[string][]byte) error
}
```

实现：

1. `DirPublisher`：原子写本地目录（`*.tmp` → `rename`）；适合 Caddy/nginx 直接托管。
2. `NexusPageDirPublisher`：
   - 目标 `dir`（Nexus 工作区内的目录，或挂载点）；
   - 在 `dir/<anchor>/` 写入 `index.html`、`styles.css`、`app.js`、`status.json`（`status.json` 最后发布）；
   - 可选执行 `commit_command`（如 `nexus workspace commit -m "certwarden dashboard"`），超时/失败只告警，不回滚页面；
   - 页面通过 Nexus 工作区 snapshot/commit 发布；其他设备可 mount/`nexus workspace serve --webdav` 读取。
3. `MultiPublisher`：内部组合器，需要同时写多个目标时在代码中组合上述 publisher；
   `server.yaml` 的 `dashboard.publish` 当前只暴露单个目标。

配置示例：

```yaml
dashboard:
  publish:
    mode: "nexus-page-dir"
    dir: "/srv/nexus/certwarden-dashboard"
    anchor: "certwarden"
    commit_command: ["nexus", "workspace", "commit", "-m", "certwarden dashboard"]
```

> “锚点”约定：`<page-dir>/certwarden/index.html`。具体 Nexus 发布命令由 W-14 按当前 CLI 对接；设计只依赖“写入目录 + 可选 commit 命令”这一最小契约。

### 8.4 告警

- 状态迁移触发：`ok→warning`、`warning→critical`、`→expired`、`renewal failed`、`agent offline > 2×check_interval`、`reload failed`、`drift`。
- 通道：通用 webhook（ntfy/Telegram/Discord/自建），JSON payload；`min_interval` 去重。
- 看板不是告警唯一通道；Prometheus `certwarden_certificate_expiry_seconds` 可接 Alertmanager。
- 告警内容不含私钥/token；只含域名、证书 ID、到期时间、agent 名称。

### 8.5 访问控制

- page-dir 不含密钥；访问控制继承 Nexus 工作区 ACL。
- 若用公网反向代理托管：加 basic auth / IP allowlist；不要与 agent API 同域暴露管理信息。
- `status.json` 可公开给监控；`dashboard.redact_domains: true`（或 CLI `--redact-domains`）会把
  `primary_domain`/`names` 替换为 `sha256:` + 16 位十六进制稳定哈希（去空白、转小写后取
  SHA-256 前缀；不加盐，可被字典穷举，仅避免直接暴露明文），不改变 issuer、agent 与指标标签。

---

## 9. Go 接口草案

### 9.1 包布局

```text
github.com/medivhc/certwarden
├── cmd/
│   ├── warden-server/main.go
│   └── warden-agent/main.go
├── internal/
│   ├── acme/          # lego 适配、Issuer 实现、账号
│   ├── dns/           # DNSProvider 工厂 + manual/cloudflare/rfc2136/acmedns
│   ├── store/         # Store 接口 + SQLite + migrations
│   ├── model/         # 领域类型（Certificate/Order/Agent/Version）
│   ├── certrepo/      # 证书服务：签发落库、版本切换、查询
│   ├── orders/        # 订单 worker/状态机
│   ├── renewal/       # 调度器/ARI/退避
│   ├── auth/          # token 签发/校验、PoP、grant
│   ├── api/           # agent/admin HTTP handler、wire 类型
│   ├── dashboard/     # snapshot/template/publisher
│   ├── agent/         # client、state、installer、doctor
│   ├── hooks/         # hook runner
│   ├── cryptox/       # master key、AES-GCM、sealed box、token keys
│   ├── config/        # YAML + 校验
│   └── telemetry/     # slog/metrics/audit
├── pkg/protocol/      # 可复用的 wire 类型（bundle、claims、errors）
└── docs/DESIGN.md
```

### 9.2 领域类型

```go
package protocol

type CertificateMeta struct {
    ID                 string    `json:"id"`
    PrimaryDomain      string    `json:"primary_domain"`
    Names              []string  `json:"names"`
    Issuer             string    `json:"issuer"`
    NotBefore          time.Time `json:"not_before"`
    NotAfter           time.Time `json:"not_after"`
    CurrentVersion     int       `json:"current_version"`
    FingerprintSHA256  string    `json:"fingerprint_sha256"`
    BundleETag         string    `json:"bundle_etag"`
}

type Bundle struct {
    Schema            string    `json:"schema"`
    CertificateID     string    `json:"certificate_id"`
    Version           int       `json:"version"`
    PrimaryDomain     string    `json:"primary_domain"`
    Names             []string  `json:"names"`
    Issuer            string    `json:"issuer"`
    Serial            string    `json:"serial"`
    NotBefore         time.Time `json:"not_before"`
    NotAfter          time.Time `json:"not_after"`
    FingerprintSHA256 string    `json:"fingerprint_sha256"`
    ChainPEM          string    `json:"chain_pem"`
    FullchainPEM      string    `json:"fullchain_pem"`
    SealedPrivateKey  string    `json:"sealed_private_key"`
    SealedKeyAlg      string    `json:"sealed_key_alg"`
    DigestSHA256      string    `json:"digest_sha256"`
}

type AgentReport struct {
    CertificateID     string    `json:"certificate_id"`
    Version           int       `json:"version"`
    FingerprintSHA256 string    `json:"fingerprint_sha256"`
    InstalledAt       time.Time `json:"installed_at"`
    ReloadStatus      string    `json:"reload_status"`
    ReloadError       string    `json:"reload_error"`
}

type HookEvent struct {
    Type          string    `json:"type"` // validate|issued|renewed|changed|unchanged|rollback
    CertificateID string    `json:"certificate_id"`
    Names         []string  `json:"names"`
    CertPath      string    `json:"cert_path"`
    ChainPath     string    `json:"chain_path"`
    FullchainPath string    `json:"fullchain_path"`
    KeyPath       string    `json:"key_path"`
    Fingerprint   string    `json:"fingerprint"`
    NotAfter      time.Time `json:"not_after"`
    Staging       bool      `json:"staging"`
}
```

### 9.3 核心接口

```go
// internal/acme
type IssueRequest struct {
    AccountID     string
    Names         []string
    KeyType       protocol.KeyType
    Challenge     protocol.ChallengeType
    DNSProvider   string
    IdempotencyKey string
}

type IssueResult struct {
    CertPEM      []byte
    ChainPEM     []byte
    FullchainPEM []byte
    PrivateKeyPEM []byte // 仅内存，调用方立即加密/清零
    Serial       string
    Fingerprint  string
    NotBefore    time.Time
    NotAfter     time.Time
    ACMEOrderURL string
}

type Issuer interface {
    Issue(ctx context.Context, req IssueRequest) (*IssueResult, error)
    Revoke(ctx context.Context, cert *model.Certificate, reason RevocationReason) error
}

// internal/dns
type DNSProvider interface {
    Present(ctx context.Context, fqdn, value string) error
    CleanUp(ctx context.Context, fqdn, value string) error
    CheckPropagation(ctx context.Context, fqdn, value string) error
}

// 手动 provider 额外实现；Present 阻塞等待 Continue
type ManualDNSProvider interface {
    DNSProvider
    Pending(ctx context.Context, fqdn, value string) (ManualInstruction, error)
    Continue(orderID string) error
}

// internal/store
type Store interface {
    // orders
    CreateOrder(ctx context.Context, o *model.Order) error
    UpdateOrder(ctx context.Context, o *model.Order) error
    GetOrder(ctx context.Context, id string) (*model.Order, error)
    ListRunnableOrders(ctx context.Context, limit int) ([]*model.Order, error)

    // certificates
    SaveVersion(ctx context.Context, v *model.CertificateVersion) (*model.Certificate, error)
    GetCertificate(ctx context.Context, id string) (*model.Certificate, error)
    GetCurrentVersion(ctx context.Context, certID string) (*model.CertificateVersion, error)
    FindCertificatesForName(ctx context.Context, name string) ([]*model.Certificate, error)
    ListExpiring(ctx context.Context, before time.Time) ([]*model.Certificate, error)

    // agents
    CreateAgent(ctx context.Context, a *model.Agent) error
    GetAgent(ctx context.Context, id string) (*model.Agent, error)
    ListGrants(ctx context.Context, agentID string) ([]string, error)
    UseEnrollToken(ctx context.Context, hash []byte, now time.Time) (*model.Agent, error)
    RotateRefreshToken(ctx context.Context, oldHash, newHash []byte, now time.Time) (*model.Agent, error)
    RecordReport(ctx context.Context, r *model.AgentReport) error
}

// internal/auth
type Claims struct {
    Issuer    string   `json:"iss"`
    Subject   string   `json:"sub"`
    Audience  string   `json:"aud"`
    Scope     []string `json:"scope"`
    Domains   []string `json:"domains"`
    IssuedAt  int64    `json:"iat"`
    ExpiresAt int64    `json:"exp"`
    TokenID   string   `json:"jti"`
}

type TokenService interface {
    IssueAccess(agent *model.Agent, now time.Time) (token string, expiresAt time.Time, err error)
    VerifyAccess(token string, now time.Time) (*Claims, error)
    NewOpaqueToken(agentID, kind, familyID string, ttl time.Duration) (plain string, hash []byte, err error)
    VerifyRequestSignature(agent *model.Agent, r *http.Request, body []byte, now time.Time) error
}

// internal/agent
type DistributionClient interface {
    Enroll(ctx context.Context, req protocol.EnrollRequest) (*protocol.EnrollResponse, error)
    Refresh(ctx context.Context, refreshToken string) (*protocol.RefreshResponse, error)
    ListCertificates(ctx context.Context, domain string) ([]protocol.CertificateMeta, error)
    FetchBundle(ctx context.Context, certID, etag string) (*protocol.Bundle, string, error)
    Report(ctx context.Context, report protocol.AgentReport) error
    RequestRenewal(ctx context.Context, certID string, daysLeft int) error
}

type Installer interface {
    Validate(ctx context.Context, b *protocol.Bundle) (*InstallPlan, error)
    Apply(ctx context.Context, b *protocol.Bundle, p *InstallPlan) (InstallResult, error)
}

type HookRunner interface {
    Run(ctx context.Context, event protocol.HookEvent) error
}

// internal/dashboard
type Publisher interface {
    Publish(ctx context.Context, files map[string][]byte) error
}

type Builder interface {
    Build(ctx context.Context, now time.Time) (*protocol.Snapshot, error)
    Render(ctx context.Context, s *protocol.Snapshot) (map[string][]byte, error)
}
```

### 9.4 依赖清单与理由

| 依赖 | 版本 | 用途 | 理由 |
|---|---|---|---|
| `github.com/go-acme/lego/v4` | v4.35.2 | ACME + DNS providers | D1 裁决；只 import 需要的 provider 子包 |
| `modernc.org/sqlite` | 最新稳定 | SQLite 驱动 | 纯 Go、免 cgo，单二进制/交叉编译友好 |
| `golang.org/x/crypto` | 与 lego 兼容版本 | `nacl/box` sealed box | bundle 私钥封装；避免自研密码学 |
| `gopkg.in/yaml.v3` | v3 | 配置解析 | 人类可读；比 JSON 适合运维 |
| `github.com/prometheus/client_golang` | 最新稳定 | 指标 | 标准 exposition；可后续替换 |
| `golang.org/x/time` | 最新稳定 | 限流 | `rate.Limiter`，避免自研令牌桶 |

不引入 Web 框架（stdlib `net/http` + Go 1.22 路由模式）、不引入 ORM、不引入 JWT 库（EdDSA 子集自实现，代码少且可控）。

### 9.5 错误模型

```go
type ErrorCode string

const (
    CodeBadRequest        ErrorCode = "bad_request"
    CodeUnauthenticated   ErrorCode = "unauthenticated"
    CodeTokenExpired      ErrorCode = "token_expired"
    CodeBadSignature      ErrorCode = "bad_signature"
    CodeDomainNotGranted  ErrorCode = "domain_not_granted"
    CodeAgentRevoked      ErrorCode = "agent_revoked"
    CodeNotFound          ErrorCode = "not_found"
    CodeMethodNotAllowed  ErrorCode = "method_not_allowed"
    CodeConflict          ErrorCode = "conflict"
    CodeCertificateInvalid ErrorCode = "certificate_invalid"
    CodeRateLimited       ErrorCode = "rate_limited"
    CodeCAUnavailable     ErrorCode = "ca_unavailable"
    CodeDNSUnavailable    ErrorCode = "dns_unavailable"
    CodeInternal          ErrorCode = "internal_error"
)

type APIError struct {
    Code      ErrorCode `json:"code"`
    Message   string    `json:"message"`
    RequestID string    `json:"request_id"`
}
```

内部错误用 `fmt.Errorf("...: %w", err)`；HTTP 层映射到 `APIError`；不把底层 ACME/DNS 响应原文直接回给 agent（防泄露），只回 code + 简短 message。

---

## 10. 测试与验收

### 10.1 测试层次

| 层级 | 内容 | 工具 |
|---|---|---|
| 单元 | token 签发/校验、domain `Covers`、bundle digest、AES-GCM/sealed box、renewal planner、hook argv/超时 | `go test`、`t.TempDir`、fake clock |
| 存储 | migrations、current version 唯一、事务回滚、并发续期去重 | `modernc` in-memory/temp DB |
| 集成 | Pebble ACME + challtestsrv（DNS-01/HTTP-01）、mock DNS provider、HTTP handler | `httptest`、Pebble |
| agent | 拉取→校验→解密→安装→hook→report；坏 bundle/坏签名/超时/磁盘错误 | temp dirs、fake server |
| 安全 | token 篡改/过期/重放、PoP nonce、路径穿越、symlink、私钥日志扫描 | 单元 + `grep`/secret scanner |
| E2E | `bewith.link` 真实域名：签发→分发→安装→续期（G1） | staging LE first, then prod |

### 10.2 确定性要求

- 所有时间通过 `Clock` 接口注入；测试不依赖真实等待（DNS 传播/退避用 fake clock）。
- 随机数通过接口注入或使用固定 seed 的测试实现（生产用 `crypto/rand`）。
- 文件系统测试用 `t.TempDir()`；不写用户主目录。
- 网络测试用 `httptest`/本地监听；不依赖公网（E2E 除外）。

### 10.3 G1 验收清单

- [ ] `bewith.link` 通过 DNS-01 签发成功（首次可 manual）。
- [ ] 证书入库：DB 版本、文件、指纹、SAN、到期时间正确；私钥文件为密文。
- [ ] 创建 agent + grant；agent enroll 成功；只能拉取被授权证书。
- [ ] agent 安装到目标路径；nginx/caddy `reload` 成功；HTTPS 证书链正确。
- [ ] 服务端强制续期/到期续期产生新版本；agent 在检查周期内自动更新并重载。
- [ ] 到期看板静态页包含该证书，剩余天数/状态正确；发布到 Nexus page-dir 可读。
- [ ] 撤销 agent 后，旧 token 立即无法拉取；agent 保留旧证书并告警。
- [ ] 备份/恢复演练：恢复后 DB/证书/私钥可用，agent 无需重新 enroll。
- [ ] `go build ./... && go vet ./... && go test ./...` 全绿。

### 10.4 质量门

- `go build ./...`、`go vet ./...` 必须过（AGENTS 硬规则）。
- `go test ./...`；关键包覆盖率目标 >= 70%（不强制卡 CI，但 W-10…W-15 要补）。
- 禁止提交密钥/凭据；CI 加 secret scan（`gitleaks` 可选）。
- 日志审查：私钥/token/凭据不得出现。

---

## 11. 工作包拆分与顺序

| 工作包 | 内容 | 依赖 | 本文对应 |
|---|---|---|---|
| W-02 | 骨架：Go module、cmd、config、SQLite migrations、CI/build/vet | W-01 | §9.1、§9.4 |
| W-10 | ACME 客户端：lego 适配、账号、DNS provider 工厂、manual/cloudflare/rfc2136/acmedns、订单 worker | W-02 | §2.1、§4.4、§4.6 |
| W-11 | 证书仓库：Store、版本化、AES-GCM、bundle seal、备份 | W-02 | §5、§6.4/6.7 |
| W-12 | 分发 API：token、PoP、grant、agent endpoints、限流/审计 | W-10/W-11 | §6、§4.3 |
| W-13 | agent：client、state、installer、hooks、Nexus/fallback、systemd | W-12 | §7 |
| W-14 | 看板：snapshot、静态页、Nexus page-dir publisher、告警 | W-11/W-13 | §8 |
| W-15 | e2e：bewith.link 真实签发→分发→续期；G1 | W-10…W-14 | §10.3 |

建议顺序：W-02 → W-10/W-11 并行 → W-12 → W-13 → W-14 → W-15。W-01 的 D2 委派方案（acme-dns/Cloudflare）必须在 W-15 前定案。

---

## 12. 风险与开放问题

| 风险 | 影响 | 缓解/决策 |
|---|---|---|
| `bewith.link` 无 DNS API，手动模式不能自动续期 | G1 续期验收失败 | W-15 前部署 acme-dns CNAME 或迁 Cloudflare；否则明确降级并记录 |
| 单 VPS SPOF / 磁盘丢失 | 全部证书与私钥不可用 | 每日异地加密备份；master key 离线双份；季度恢复演练 |
| lego v5 / Go 1.26 迁移 | 未来升级成本 | 固定 v4.35.x；季度复核；单独 issue 评估 |
| ACME 速率限制 | 签发失败/封禁 | staging 测试；每 CA 令牌桶；解析 Retry-After；ZeroSSL fallback |
| Nexus 服务发布 API 不稳定 | agent 连不上 | `transport` 适配层；overlay IP/公网 fallback；doctor 预检 |
| agent 被入侵 | 该节点私钥泄露 | 最小 grant；短 token + PoP；撤销；审计；证书轮换 |
| 服务端 master key 泄露 | 全部私钥泄露 | systemd credential；最小公网面；审计；轮换工具；未来 KMS/HSM |
| 手动订单重启丢失 | 首次签发需重来 | 明确文档；自动 provider 不受影响；订单状态可见 |
| 多 SAN 证书授权过宽/过窄 | 泄露或无法分发 | 全 SAN 覆盖规则；admin 拆分证书/补 grant；看板提示 |
| 时钟漂移 | token/续期异常 | chrony/NTP；`server_time` 偏移告警；±120s 容忍 |
| 证书文件权限/服务用户 | 服务读不到或权限过宽 | 可配置 mode/owner；root+sandbox 或 sudo 白名单；文档化 |

### 开放问题（需协调者/后续工作包确认）

1. `bewith.link` 的 DNS 是否可加 CNAME（acme-dns）？若可以，优先该方案。
2. 服务端公网入口是否必须？若所有 agent 都在 Nexus 内，可只开 overlay，进一步收敛攻击面。
3. 是否要求 agent 非 root？若要求，需要为每种服务维护 sudo 白名单，W-13 增加工作量。
4. 证书保留策略（默认当前 + 2 个旧版本）是否满足审计要求？
5. 看板是否需要历史趋势/多租户过滤？MVP 先做单租户静态页。

---

## 附录 A：服务端 CLI（草案）

```text
warden-server serve --config /etc/certwarden/server.yaml
warden-server migrate --data-dir /var/lib/certwarden
warden-server verify --data-dir /var/lib/certwarden --master-key /etc/certwarden/master.key
warden-server backup --out /backup/certwarden.tar.gz
warden-server keys list --data-dir /var/lib/certwarden
warden-server keys rotate-token --data-dir /var/lib/certwarden

warden-server dns list
warden-server dns add --name cloudflare --kind cloudflare --zone example.com --api-token ...
warden-server domain list
warden-server domain add --name bewith.link --zone bewith.link --dns-provider manual
warden-server agent list
warden-server agent create --name vps-sg-1 --grants "bewith.link,*.bewith.link"
warden-server agent grants --id agt_... --grants "bewith.link,*.bewith.link"
warden-server agent revoke --id agt_...
warden-server issue --domains "bewith.link,*.bewith.link" --dns-provider manual
warden-server order show --id ord_...
warden-server order continue --id ord_...
warden-server cert list --expiring 30d
warden-server cert renew --id cert_...
warden-server cert revoke --id cert_... --reason 1
warden-server audit --since 24h
```

## 附录 B：agent CLI（草案）

```text
warden-agent run --config /etc/certwarden/agent.yaml
warden-agent once --config ...               # 单次同步（systemd timer/CI）
warden-agent enroll --config ... --token cwe_...
warden-agent doctor --config ...             # DNS/TLS/Nexus/权限/时钟预检
warden-agent status --config ... [--json]
warden-agent sync --config ... --dry-run
warden-agent version
```

## 附录 C：参考资料

- certwarden issue #1：<https://github.com/medivhc/certwarden/issues/1>
- lego：<https://github.com/go-acme/lego>、<https://go-acme.github.io/lego/>
- lego Cloudflare provider：<https://go-acme.github.io/lego/dns/cloudflare/>
- lego Manual provider：<https://go-acme.github.io/lego/dns/manual/>
- lego DNS Update (RFC2136)：<https://go-acme.github.io/lego/dns/dnsupdate/>
- lego acme-dns：<https://go-acme.github.io/lego/dns/acmedns/>
- `golang.org/x/crypto/acme`：<https://pkg.go.dev/golang.org/x/crypto/acme>
- RFC 8555（ACME）、RFC 9773（ARI）、RFC 8737（TLS-ALPN-01）、RFC 8738（IP 证书）
- Nexus 用户手册：`/home/appen/Nexus/docs/USER_MANUAL.md`（NodeId、`.nexus` 内部域名、工作区 WebDAV、`nexus workspace commit`）
- 项目总览：`docs/coordinator/00-overview.md`；协作规则：`AGENTS.md`

---

## 变更记录

| 日期 | 版本 | 说明 |
|---|---|---|
| 2026-12-11 | W-01 v1 | 初稿：架构、D1 裁决、schema、token 协议、agent 部署、看板、接口草案、D1–D3 复核 |
