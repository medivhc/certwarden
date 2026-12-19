# certwarden CLI 使用手册

> 适用版本：当前 `main`。命令以 `warden-server <command> [flags]` 形式调用。
> 第一次使用先看 [`QUICKSTART.md`](QUICKSTART.md)（5 分钟本地全链路），常见问题见 [`FAQ.md`](FAQ.md)；
> 部署、systemd、Caddy 与升级回滚见 [`DEPLOY.md`](DEPLOY.md)；本手册只聚焦 CLI。

## 1. 命令状态

| 命令 | 状态 | 用途 |
|---|---|---|
| `warden-server migrate` | 已实现 | 创建/升级 SQLite schema |
| `warden-server backup` | 已实现 | 一致性备份（DB + 证书 + ACME + token 密钥） |
| `warden-server verify` | 已实现 | 校验 DB、证书文件、私钥解密、SAN、链、有效期 |
| `warden-server restore` | 已实现 | 恢复备份到数据目录，默认恢复后自动校验 |
| `warden-server restore-drill` | 已实现 | 恢复到临时目录并校验；自动临时目录结束清理 |
| `warden-server doctor` | 已实现 | 安装后自检：权限、master key、DB、证书、配置、备份、磁盘 |
| `warden-server alert-test` | 已实现 | 同步发送一条合成 webhook 告警 |
| `warden-server audit` | 已实现 | 读取/导出/清理 append-only 管理审计日志（过滤、JSONL 归档、干跑清理） |
| `warden-server alerts` | 已实现 | 告警生命周期：list/ack/silence/silences/unsilence/resolve |
| `warden-server check` | 已实现 | 巡检健康报告：数据库、到期分级、续期异常、agent 失联、磁盘 |
| `warden-server drill` | 已实现 | 离线全链路演练：签发 → 续期 → 备份 → 恢复 → 校验 |
| `warden-server dashboard` | 已实现 | 从 SQLite 生成静态到期看板（index/styles/app/status.json） |
| `warden-server version` | 已实现 | 打印构建版本 |
| `warden-server help` | 已实现 | 打印命令列表 |
| `warden-server serve` | 已实现 | agent 注册/分发 API + 本地 admin Unix socket；配置 `acme.cas` 后运行 ACME 订单/续期 worker |
| `warden-server keys` | 已实现 | 本地 token 签名密钥列表与轮换：`list` / `rotate-token` |
| `warden-server dns` | 已实现 | 通过 admin socket 管理 DNS provider：`list` / `add` |
| `warden-server domain` | 已实现 | 管理域名到 provider 绑定：`list` / `add` |
| `warden-server agent` | 已实现 | 管理 enrolled agent：`list` / `create` / `grants` / `revoke` |
| `warden-server issue` | 已实现 | 通过 admin socket 请求立即签发 |
| `warden-server order` | 已实现 | 查询并继续/取消 ACME 订单：`show` / `continue` |
| `warden-server cert` | 已实现 | 证书元数据列表、强制续期与吊销：`list` / `renew` / `revoke` |
| `warden-agent version` | 已实现 | 打印 agent 构建版本 |
| `warden-agent help` | 已实现 | 打印 agent 命令列表 |
| `warden-agent run/once/enroll/doctor/status/sync` | 已实现 | 注册、同步、原子安装、状态与预检 |

状态含义：

- **已实现**：可执行、有测试、错误路径返回非零退出码；
- **骨架**：命令存在但返回 `not implemented`，不得用于生产；
- **未实现**：仅占位。

## 2. 通用约定

### 2.1 退出码

| 退出码 | 含义 |
|---|---|
| `0` | 成功；`doctor`/`check`/`verify`/`restore`/`drill` 的所有硬性检查通过 |
| `1` | 命令失败或检查未通过；stderr 给出原因 |
| `2` | 用法错误（缺参数、缺必填 flag、未知 flag、未知命令、多余参数） |

`-h`/`--help` 打印帮助后以 `0` 退出；不带参数时打印用法并以 `2` 退出。`warden-server` 与 `warden-agent` 使用相同的退出码约定。

### 2.2 路径约定

| 路径 | 默认值 | 说明 |
|---|---|---|
| 数据目录 | `/var/lib/certwarden` | `certwarden.db`、`certs/`、`acme/`、`token-signing/` |
| master key | `/etc/certwarden/master.key` | 32 字节原始内容或 base64；权限 `0600` |
| 服务配置 | `/etc/certwarden/server.yaml` | `serve`/`doctor` 使用 |
| 备份目录 | `/var/backups/certwarden` | 定时备份与升级前备份 |

`check` 不读取 master key，也不需要配置文件或备份目录。除 `doctor`/`check` 外，`--master-key` 没有默认值。不传时 `verify`/`restore-drill` 会失败（`restore-drill` 可用 `--skip-key-check` 显式降级为跳过私钥检查）；`restore` 会降级为跳过私钥检查并打印警告。生产恢复演练必须传 master key。

### 2.3 环境变量

| 变量 | 作用 |
|---|---|
| `CERTWARDEN_MASTER_KEY_FILE` | systemd 单元注入 master key 的方式；CLI 不自动读取，需显式 `--master-key` |
| `CERTWARDEN_ADMIN_SOCKET` | 管理命令连接的本地 admin Unix socket（默认 `/var/lib/certwarden/admin.sock`） |
| `CERTWARDEN_ADMIN_ACTOR` | 写入 admin 审计的 actor 名称（等价于 `--actor`）；默认 `admin` |
| `CERTWARDEN_TRACE` | `off` 完全关闭 trace |
| `CERTWARDEN_TRACE_PATH` | NDJSON trace 路径，默认 `./out/trace.ndjson` |
| `CERTWARDEN_TRACE_DIR` | trace 分段目录（优先于 `CERTWARDEN_TRACE_PATH`） |
| `CERTWARDEN_TRACE_LEVEL` | `trace`/`debug`/`info`/`warn`/`error`/`fatal` |
| `CERTWARDEN_TRACE_CAPACITY` | trace ring 容量 |

CI 或前台排障可设 `CERTWARDEN_TRACE=off` 避免写 `./out`。

### 2.4 输出约定、进度与颜色

CLI 把人可读诊断和机器可读结果严格分开：

| 流 | 内容 |
|---|---|
| stdout | 命令结果、报告正文、`--json` 文档；可安全管道给 `jq` 或归档 |
| stderr | 进度（`==>`）、步骤状态（`[ok]`）、警告、错误和 `hint:` |

长命令会实时输出进度，例如：

```text
==> drill: starting offline certificate lifecycle
  [ok] master-key         0ms
  [ok] migrate           46ms
  [ok] issue             51ms  cert_... v1
  [ok] renew             52ms  1 -> 2 (1 round(s), simulated ...)
...
```

自检类命令使用固定标签：`[PASS]`、`[WARN]`、`[FAIL]`、`[INFO]`、`[SKIP]`。错误统一写成
`error: ...`，并在下一行给出可执行的 `hint:`。拼写错误的命令会给出建议：

```text
$ warden-server verfy
error: unknown command "verfy"; did you mean "verify"?
hint: run 'warden-server help' to list commands

$ warden-server serve --config /etc/certwarden/server.yaml
error: config: /etc/certwarden/server.yaml: open /etc/certwarden/server.yaml: no such file or directory
hint: check that --config points to a readable server.yaml and uses documented fields; see deploy/examples/server.yaml and docs/CLI.md
```

常用展示选项（可放在命令前或命令后）：

| 选项 | 说明 |
|---|---|
| `-q`, `--quiet` | 抑制进度行；结果、警告和错误仍输出 |
| `--no-color` | 关闭 ANSI 颜色；也支持 `NO_COLOR=1` |
| `--color auto\|always\|never` | 控制颜色；`CERTWARDEN_COLOR=always` 可强制颜色，便于截图/测试 |
| `CERTWARDEN_TRACE=off` | 关闭 trace，避免 CI 写 `./out` |

`--json` 模式下 stdout 只包含一个 JSON 文档；进度、警告和错误仍在 stderr。脚本应依赖 `--json`
和退出码，而不是解析人类可读文本。

## 3. 数据库与版本

### 3.1 `migrate`

```text
warden-server migrate [--data-dir DIR] [--db PATH]
```

| Flag | 默认 | 说明 |
|---|---|---|
| `--data-dir` | `/var/lib/certwarden` | 数据目录 |
| `--db` | `<data-dir>/certwarden.db` | 显式数据库路径 |

```bash
sudo -u certwarden warden-server migrate --data-dir /var/lib/certwarden
```

成功输出 `migrated <path>`。重复执行是幂等的。

### 3.2 `version`

```bash
warden-server version
# warden-server v1.2.3

warden-server --version   # 等价简写
```

版本由构建参数 `-ldflags "-X main.version=..."` 注入；`make build` 默认读取仓库根目录的
[`VERSION`](../VERSION) 文件。

### 3.3 `help`

```bash
warden-server help                 # 分组命令总览、全局选项、退出码
warden-server help backup          # 单个命令的 usage、flags、示例和注意事项
warden-server help keys            # 查看管理命令的子命令、flag 与示例
warden-server backup -h            # 与 help backup 等价的命令内帮助
```

`help` 和 `-h` 都以 `0` 退出；未知命令或未知 flag 以 `2` 退出，并给出 `did you mean ...?` /
`hint:`。帮助文本直接从命令的 flag 集合渲染，避免文档与解析器漂移。

### 3.4 `warden-agent version/help`

```bash
warden-agent version
# warden-agent v1.2.3

warden-agent help
warden-agent help run
warden-agent run -h
```


## 4. 证书全链路演练（drill）

```text
warden-server drill [--work-dir DIR] [--domain NAME] [--renewals N]
                    [--ca-pool N] [--fail-ca-round N] [--keep] [--json]
```

| Flag | 默认 | 说明 |
|---|---|---|
| `--work-dir` | 临时目录 | 存放 data、backup、restored；显式指定时永不自动删除 |
| `--domain` | `drill.certwarden.internal` | 演练证书主域名，自动附加 `www.` |
| `--renewals` | `1` | 模拟到期后的续期/轮换轮数；每轮版本 +1 |
| `--ca-pool` | `1` | 轮换使用的临时 CA 池大小；`>=2` 时覆盖多 CA 轮换 |
| `--fail-ca-round` | `0` | 指定 1-based 轮次让主 CA 失败一次以验证降级（要求 `--ca-pool >= 2`） |
| `--keep` | `false` | 保留自动创建的临时目录 |
| `--json` | `false` | 输出机器可读报告 |

演练步骤：

1. 生成/复用 master key；
2. 初始化 SQLite schema；
3. 用**本地临时 CA**签发一张 5 天期证书；
4. 把调度器时钟推进到续期窗口，执行 N 轮续期；每轮先断言模拟时间已进入续期窗口，
   再要求版本 +1，并以模拟时间延长新证书的 `NotAfter`；
5. 渲染 `/metrics` 文本并确认续期/到期序列存在；
6. 生成备份；
7. 恢复到第二目录；
8. 用 master key 校验恢复后的私钥、SAN、链和有效期。

它不访问公网 ACME、不需要 DNS 凭据，也不读写生产数据目录；适合 staging、CI 和发布前验收。

```bash
# 默认临时目录，成功后清理
warden-server drill

# 保留现场，便于检查备份/恢复结果
warden-server drill --work-dir /var/tmp/certwarden-drill --keep

# 机器可读
warden-server drill --json
```

JSON 关键字段：`ok`、`steps[]`（`name`/`status`/`duration_ms`/`detail`）、`certificate_id`、
`initial_version`、`renewed_version`、`renewals`、`initial_not_after`、`renewed_not_after`、
`simulated_at`、`renewed_due_at`、`renew_before_hours`、`backup_files`、
`restored_certificates`、`kept`、`errors[]`。到期模拟与报告说明见 [`drill.md`](drill.md)。

并行轮换演练用 `deploy/rotation-drill.sh --workers 4 --renewals 3`（或 `make rotation-drill`），
汇总结果写入 `dist/rotation-<UTC>-<pid>/rotation-report.{json,md}`。

一键“部署 + 演练”：

```bash
deploy/drill.sh                     # 临时 staging，自动清理
deploy/drill.sh --stage /var/tmp/cw-drill --json
```

脚本会构建二进制、执行 `install.sh install --no-start`、`install.sh doctor`，再用已安装的 `warden-server drill` 跑全链路。无需 root/systemd/Caddy。

单独重演“备份 → 恢复 → 校验”可用：

```bash
deploy/recovery-drill.sh --json
deploy/recovery-drill.sh --work-dir /var/tmp/cw-recovery --keep
```

它先用本地 CA 生成种子数据和真实备份，再用 `restore-drill` 恢复到第二目录并独立 `verify`。完整说明见 [`RELEASE.md`](RELEASE.md) §7。

## 5. 备份

```text
warden-server backup --data-dir DIR --out FILE [--db PATH]
```

| Flag | 必填 | 说明 |
|---|---|---|
| `--out` | 是 | 输出 `.tar.gz` |
| `--data-dir` | 否 | 默认 `/var/lib/certwarden` |
| `--db` | 否 | 显式数据库路径 |

```bash
sudo -u certwarden warden-server backup \
  --data-dir /var/lib/certwarden \
  --out /var/backups/certwarden/certwarden-$(date -u +%Y%m%dT%H%M%SZ).tar.gz
```

备份包含一致性 DB 快照、证书版本文件、ACME 账号材料和 token 签名密钥；**不包含 master key**。成功后打印文件数和清单时间。

## 6. 校验

```text
warden-server verify [--data-dir DIR] [--master-key FILE] [--json]
                     [--skip-key-check] [--allow-expired]
```

| Flag | 说明 |
|---|---|
| `--master-key` | 解密每张当前证书的私钥；不传则私钥检查失败 |
| `--skip-key-check` | 把私钥检查降级为 WARN（仅诊断） |
| `--allow-expired` | 过期/未生效证书记为 WARN 而非 FAIL |
| `--json` | 输出 `VerifyReport` |

```bash
warden-server verify --data-dir /var/lib/certwarden \
  --master-key /etc/certwarden/master.key --json
```

检查项：DB integrity、schema 版本、证书指纹/serial/有效期与 DB 一致、SAN、私钥可解密且匹配、fullchain 签名关系、token 签名密钥可加载。任一硬性检查失败返回 `1`。

## 7. 恢复

### 7.1 `restore`

```text
warden-server restore --backup FILE --data-dir DIR [--master-key FILE]
                      [--force] [--skip-path-rewrite] [--allow-expired]
                      [--max-bytes N] [--json] [--verify=true|false]
```

| Flag | 说明 |
|---|---|
| `--backup` | 必填，备份归档 |
| `--data-dir` | 必填，目标数据目录 |
| `--force` | 允许覆盖已有 DB/非空目录；旧 DB 会保留为 `.pre-restore-<UTC>` |
| `--skip-path-rewrite` | 保留源绝对路径（仅诊断） |
| `--verify` | 默认 `true`，恢复后自动 `verify` |
| `--master-key` | 不传则跳过私钥检查并打印警告 |

```bash
sudo -u certwarden warden-server restore \
  --backup /var/backups/certwarden/certwarden-20261212T030000Z.tar.gz \
  --data-dir /var/lib/certwarden \
  --master-key /etc/certwarden/master.key
```

恢复会先安全解包并校验 manifest 校验和，再激活 DB、按目标目录重写绝对路径，最后校验证书可用性。归档损坏时不会破坏现有 DB。

### 7.2 `restore-drill`

```text
warden-server restore-drill --backup FILE [--work-dir DIR] [--master-key FILE]
                            [--keep] [--skip-key-check] [--allow-expired]
                            [--max-bytes N] [--json]
```

| Flag | 说明 |
|---|---|
| `--backup` | 必填，备份归档 |
| `--work-dir` | 恢复目标目录；显式指定时永不自动删除 |
| `--master-key` | 解密并校验私钥；不传时恢复和证书检查会失败 |
| `--keep` | 保留自动创建的临时目录 |
| `--skip-key-check` | 把私钥检查降级为 WARN（仅诊断） |
| `--allow-expired` | 过期证书记为 WARN |
| `--max-bytes` | 解压大小上限，`0` 表示使用库内默认值 |
| `--json` | 输出恢复结果、`verify` 报告、`kept` 和 `elapsed` |

```bash
# 临时目录，结束清理
warden-server restore-drill --backup /backup/certwarden.tar.gz \
  --master-key /etc/certwarden/master.key --json

# 保留现场
warden-server restore-drill --backup /backup/certwarden.tar.gz \
  --master-key /etc/certwarden/master.key --work-dir /var/tmp/cw-restore --keep
```

`--work-dir` 指向的目录由操作者拥有，命令不会自动删除；只有自动创建的临时目录才会清理。

生产备份的定时演练用 `deploy/scripts/certwarden-restore-drill.sh`；从零重演恢复链路用 `deploy/recovery-drill.sh`（见 §4）。

## 8. 安装后自检（doctor）

```text
warden-server doctor [--data-dir DIR] [--master-key FILE] [--config FILE]
                     [--backup-dir DIR] [--allow-expired] [--json]
                     [--disk-min-free SIZE] [--disk-warn-free SIZE]
```

| Flag | 默认 | 说明 |
|---|---|---|
| `--data-dir` | `/var/lib/certwarden` | 数据目录 |
| `--master-key` | `/etc/certwarden/master.key` | master key |
| `--config` | 空 | 可选 `server.yaml` 检查；使用与 `serve` 相同的严格加载/校验器 |
| `--backup-dir` | `/var/backups/certwarden` | 备份时效；传空字符串禁用 |
| `--allow-expired` | `false` | 过期证书降级为 WARN |
| `--disk-min-free` | `512MiB` | 可用空间低于该值时 FAIL；支持 `KiB/MiB/GiB/TiB`、`KB/MB/GB/TB` 或裸字节数 |
| `--disk-warn-free` | `2GiB` | 可用空间低于该值时 WARN；格式同上 |
| `--json` | `false` | 输出检查明细 |

小磁盘 CI 或临时环境可显式调低阈值，例如
`--disk-min-free 128MiB --disk-warn-free 256MiB`；生产环境不建议低于默认值。

```bash
sudo warden-server doctor \
  --data-dir /var/lib/certwarden \
  --master-key /etc/certwarden/master.key \
  --config /etc/certwarden/server.yaml \
  --backup-dir /var/backups/certwarden
```

检查项：

| 检查 | FAIL | WARN |
|---|---|---|
| master key | 缺失、无法解析 | 权限非 `0600` |
| 数据/备份目录 | 数据目录缺失、非目录、world-writable；备份目录非目录、world-writable | 数据/备份目录组可写；备份目录缺失 |
| 数据库/证书 | DB 缺失、integrity 失败、schema 不支持、证书/私钥不匹配、过期 | 无证书、无 token 签名密钥 |
| 配置 | `--config` 不可读、YAML/字段/校验错误（与 `serve` 同一加载器）、内嵌私钥材料 | 未设置 `public_url`/`listen`、无 `webhook_url` |
| 备份 | — | 目录无归档或最新归档超过 48h |
| 磁盘 | 可用空间 < `--disk-min-free`（默认 512 MiB） | 可用空间 < `--disk-warn-free`（默认 2 GiB） |

`doctor --config` 直接调用与 `serve` 相同的配置加载/校验器，因此未知字段、错误类型、非法
duration、未满足的 ACME/DNS 约束和内嵌私钥材料都会是 `[FAIL]`；`[WARN]` 仅保留
`public_url`/`listen` 未显式设置、未配置 `webhook_url` 等建议项。这样不会出现
“doctor 通过但 serve 启动失败”。

`deploy/install.sh doctor` 还会检查二进制版本指针、systemd unit、安装脚本、Caddy 导入和磁盘，并调用本命令。两者均以非零退出码表示失败。

## 9. 告警自检（alert-test）

```text
warden-server alert-test (--url URL | --dry-run) [--header 'Name: value']...
                           [--scenario NAME] [--list-scenarios]
                           [--repeat N] [--concurrency M]
                           [--type T] [--severity S] [--title T] [--message M]
                           [--cert-id ID] [--domain D] [--renewal-id ID]
                           [--trigger T] [--error E] [--days-left N]
                           [--timeout DURATION] [--max-retries N] [--retry-delay DURATION]
```

```bash
# 只打印 payload
warden-server alert-test --dry-run

# 查看与 RUNBOOK §6 对应的故障场景
warden-server alert-test --list-scenarios
warden-server alert-test --dry-run --scenario disk-full --domain drill.example

# 真实发送
warden-server alert-test \
  --url https://ntfy.example.com/certwarden \
  --header 'Authorization: Bearer tk_...' \
  --scenario clock-skew --domain warden.example.com

# 告警风暴：20 条唯一事件，4 路并发
warden-server alert-test --url http://127.0.0.1:18080/hook \
  --scenario renewal-storm --repeat 20 --concurrency 4
```

`--header` 可重复。`--scenario` 取 `renewal`（默认）、`expiry`、`ca-disconnect`、`disk-full`、`clock-skew`、
`renewal-storm`；除 `expiry` 生成 `certificate.expiring` / `warning` / 14 天外，其余 preset 生成
`renewal.failed`。显式 `--type/--severity/--title/--message/--error/--days-left` 会覆盖场景字段。
`--repeat`/`--concurrency` 只能配合 `--url` 使用；批量事件的证书/续期 ID 自动追加序号，便于验证接收端
去重与队列。发送成功输出 `alert-test: webhook delivered`（批量时为 `delivered N alerts`）；
鉴权、网络、非 2xx 或重试耗尽均返回非零。

## 10. 审计日志（audit）

```text
warden-server audit [--data-dir DIR] [--db PATH]
                    [--since DURATION|TIME] [--until DURATION|TIME]
                    [--action A] [--actor A] [--target T] [--limit N] [--json]

warden-server audit export --out FILE [--data-dir DIR] [--db PATH]
                    [--since DURATION|TIME] [--until DURATION|TIME]
                    [--action A] [--actor A] [--target T] [--json]

warden-server audit prune --older-than DURATION|TIME [--apply]
                    [--data-dir DIR] [--db PATH] [--json]
```

`serve` 的 admin API 在每个成功的写操作后向 SQLite `audit_log` 追加一条记录，动作包括
`agent.create`、`agent.grants`、`agent.revoke`、`order.create`、`order.continue`、
`order.cancel`、`certificate.renew`、`certificate.revoke`、`provider.upsert`、
`domain.upsert`、`backup.create`、`verify.run`。记录包含 UTC 时间、actor、action、target、
`detail_json` 与可选的 `X-Request-ID`；表只追加，不更新或删除。

`audit` 直接读取数据库，不要求 `serve` 正在运行，因此在停机排障或恢复后的主机上仍然可用：

```bash
# 最近 24 小时
warden-server audit --since 24h

# 最近 7 天某个 agent 的变更，机器可读
warden-server audit --since 7d --target agt_22c3b66a91303cd9cad7a36d --json

# 指定时间窗口与动作
warden-server audit \
  --since 2026-12-01T00:00:00Z --until 2026-12-13T00:00:00Z \
  --action certificate.revoke
```

`--since`/`--until` 接受相对时长（`24h`、`7d`，支持 `d` 后缀）、RFC3339 时间或 `all`
（仅 `--since`）。`--since` 为包含边界，`--until` 为排除边界；默认查询最近 24 小时、最多
100 条，`--limit` 上限 1000。`--json` 输出
`{"database","since","until","count","entries":[...]}`。数据库不存在时命令失败并提示先
运行 `migrate` 或 `serve`。

Admin socket 也提供同一份数据：`GET /v1/admin/audit?since=<RFC3339|YYYY-MM-DD>&until=<RFC3339|YYYY-MM-DD>&action=<A>&actor=<A>&target=<T>&limit=<N>`。
请求头 `X-Admin-Actor` 会写入 actor（默认 `admin`），`X-Request-ID` 会随记录保存。

产品验收用例矩阵、OpenAPI 一致性与残留风险见
[`ACCEPTANCE-AUDIT.md`](ACCEPTANCE-AUDIT.md)。

### 10.1 告警生命周期（alerts）

```bash
warden-server alerts list [--status firing|acknowledged|resolved] [filters] [--limit N] [--json]
warden-server alerts ack (--key KEY | filters) [--by NAME] [--note TEXT]
warden-server alerts silence (filters) [--for 2h | --until RFC3339] [--by NAME] [--note TEXT]
warden-server alerts silences [--json]
warden-server alerts unsilence --id ID
warden-server alerts resolve (--key KEY | filters) [--reason TEXT]
```

过滤器：`--type`、`--certificate`、`--rule`、`--domain`、`--severity`，至少传一个（避免误操作
全部告警）。`ack` 抑制同级重复，severity 升级会解除确认；`silence` 到期自动失效；恢复通知
不受确认/静默影响。命令直接读写 SQLite，可在 `serve` 运行时执行，不需要 master key：

```bash
# 值班确认
warden-server alerts ack --certificate cert_... --by alice --note 'OPS-42'

# 维护窗口静默 2 小时
warden-server alerts silence --domain example.com --for 2h --by alice --note 'DNS maintenance'

# 查看并解除静默
warden-server alerts silences --json
warden-server alerts unsilence --id sil_...

# 机器可读的 firing 队列
warden-server alerts list --status firing --json

# 按完整 key 人工关闭（key 用单引号传入转义形式）
warden-server alerts resolve \
  --key 'certificate.expiring\x00cert_...\x0030d' --reason renewed
```

`--key` 的告警 key 含 NUL 分隔符，argv 无法携带原始 NUL：CLI 接受字面量 `\x00`（或 JSON 的
`\u0000`），文本 `alerts list` 也以 `type\x00certificate_id\x00rule` 形式打印，可直接复制。
不要用 `$(warden-server alerts list --json | jq -r .key)`，命令替换会丢弃 NUL 导致
`alerts: alert not found`；脚本优先用 `--certificate/--rule/--type` 过滤器。`ack`/`resolve`
只处理未 resolved 的记录，对已 resolved 记录再操作会退出 1。`--json` 只写 stdout，
`alerts silence` 的 `INFO` 日志在 stderr。

`alerts ack`/`resolve` 和 `silences` 的写操作只改告警状态，不会触发新的通知；恢复通知由
`serve` 的续期 tick 在检测到证书恢复/续期成功时发出。完整语义和配置见
[`alerting.md` §4.4](alerting.md#44-告警生命周期ack--silence--recovery)，值班决策树见
[`runbook-alert-escalation.md`](runbook-alert-escalation.md) 与
[`RUNBOOK.md` §5.1](RUNBOOK.md#51-告警处置与升级决策树ack--silence--recovery)。

### 10.2 归档导出（audit export）

```bash
# 导出全部审计记录为 JSON Lines，并输出含 SHA-256 的回执
warden-server audit export --out /var/backups/certwarden/audit.jsonl --json

# 只导出某个时间窗口内的证书吊销动作
warden-server audit export --out /var/backups/certwarden/audit-revoke.jsonl \
  --since 2026-12-01T00:00:00Z --until 2026-12-13T00:00:00Z \
  --action certificate.revoke --json
```

- `--out` 必填，父目录不存在时自动创建（0700）；先写同目录临时文件再原子重命名，
  文件权限为 `0600`，失败不会覆盖旧的归档。
- 默认不加时间下界（等价 `--since all`），支持与查询相同的 `--since`/`--until`/
  `--action`/`--actor`/`--target` 过滤；`export` 不接受 `--limit`，始终导出全部匹配项，
  按时间正序（最旧在前），每行一个 `model.AuditEntry` JSON 对象。
- `--json` 回执字段为
  `{"database","out","format":"jsonl","count","bytes","sha256","since","until"}`，
  `since`/`until` 仅在指定过滤窗口时出现。文本模式打印条目数、字节数与 SHA-256。

### 10.3 保留清理（audit prune）

```bash
# 默认干跑：只统计将被删除的条数，不修改数据库
warden-server audit prune --older-than 90d --json

# 确认后真正删除早于 90 天的记录
warden-server audit prune --older-than 90d --apply --json
```

- `--older-than` 必填，接受正的相对时长（`90d`、`720h`）或过去的 RFC3339 时间戳；
  `0s`/`0d`、负数、`all`、未来时间戳都会被拒绝（退出码 2）。
- 未加 `--apply` 时始终为 dry-run，不执行 `DELETE`；添加 `--apply` 后删除
  `at < 截止时间` 的记录，正好等于截止时间的记录保留。
- `--json` 字段为
  `{"database","dry_run","before","older_than","matched","deleted"}`；干跑时
  `deleted` 为 0。建议先执行 `audit export` 留存归档，再运行 `prune --apply`。
- 可运行的归档/保留演练：`make audit-drill`（`deploy/tests/audit-drill.sh`）在隔离 SQLite
  数据目录中复跑过滤、边界、长详情截断、JSONL 原子导出与校验和、干跑、`--apply` 清理及
  护栏拒绝，报告写入 `dist/audit-drill-<UTC>/audit-drill.{json,md}`，不接触生产数据。

### 10.4 管理面控制平面（providers / domains / orders / certificates / backup / verify）

以下端点只存在于 `serve` 的本地 Unix socket（`admin_socket`），没有网络 listener；管理命令
（§10.5）与 `curl --unix-socket` 都调用这些端点。错误响应沿用 `ErrorEnvelope`，未配置依赖返回
`503`，校验失败返回 `400`。

| 方法 | 路径 | 请求 / 行为 | 成功响应与审计 |
|---|---|---|---|
| GET | `/v1/admin/providers` | 列出已保存 DNS provider（需要 master key 解密配置，但响应不回显任何凭据） | `200` `DNSProviderList`（`name`/`kind`/`zone`/`timeout`/时间戳） |
| POST | `/v1/admin/providers` | `CreateDNSProviderRequest`：`name`、`kind`（`manual`/`cloudflare`/`rfc2136`/`acmedns`/`exec`）及对应配置/凭据字段；配置用 master key 的 AES-GCM 加密并绑定 `name`+`kind` AAD，upsert 后刷新 live DNS factory（如已配置） | `200` `DNSProviderResponse`（不含任何凭据），审计 `provider.upsert` |
| GET | `/v1/admin/domains` | 列出域名/zone 与 provider 绑定 | `200` `DomainList`（`name`/`zone`/`dns_provider`/`notes`/`created_at`） |
| POST | `/v1/admin/domains` | `CreateDomainRequest`：`name`、可选 `zone`（默认规范化后的 name）、`dns_provider`（必须已配置）、可选 `notes`；name 必须位于 zone 内且 zone 不得是通配符 | `200` `DomainResponse`，审计 `domain.upsert` |
| GET | `/v1/admin/orders/{id}` | 查询单个订单的状态、错误、尝试次数、trigger 与 names | `200` `AdminOrder`；不存在返回 `404` |
| GET | `/v1/admin/certificates` | 列出证书元数据（不含 PEM/私钥）；可选 `?expiring=30d` 或 `720h`，只返回未吊销且在该窗口内到期的证书 | `200` `AdminCertificateList`；非法窗口返回 `400` |
| POST | `/v1/admin/backup` | 无请求体；复用 `backup.Create` 把一致性 DB 快照与 `certs`/`acme`/`token-signing` 写入 `backup_dir`（默认 `<data_dir>/backups`），不含 master key 与 live DB；同名时间戳自动追加序号 | `200` `BackupResponse`（`out`/`format`/`created_at`/`schema_version`/`data_dir`/`files`/`size_bytes`），审计 `backup.create` |
| POST | `/v1/admin/verify` | 可选 `VerifyRequest`：`dir`（默认 `data_dir`）、`allow_expired`、`allow_missing_master_key`；复用 `recovery.Verify` 并注入服务端 master key | `200` `VerifyReport`（即使 `ok=false` 也返回逐证书错误/警告），审计 `verify.run` |

```bash
# 通过本地 admin socket 添加/更新 provider（凭据只在请求体中出现，不回显）
curl --unix-socket /run/certwarden/admin.sock -sS -X POST \
  http://localhost/v1/admin/providers -H 'Content-Type: application/json' \
  -d '{"name":"cf","kind":"cloudflare","zone":"example.com","api_token":"..."}'

# 绑定域名并立即生成备份
curl --unix-socket /run/certwarden/admin.sock -sS -X POST \
  http://localhost/v1/admin/domains \
  -d '{"name":"api.example.com","zone":"example.com","dns_provider":"cf"}'
curl --unix-socket /run/certwarden/admin.sock -sS -X POST \
  http://localhost/v1/admin/backup

# 使用服务端注入的 master key 校验当前数据目录
curl --unix-socket /run/certwarden/admin.sock -sS -X POST \
  http://localhost/v1/admin/verify -d '{}'
```

`serve` 启动时（配置了 `acme.cas` 的 ACME runtime 路径）会解密并注册数据库中已保存的
provider；若 master key 不匹配或配置已损坏，启动失败而不是静默跳过。`backup` 与
`verify` 未配置 `data_dir` 时返回 `503`；`verify` 的失败检查通过报告中的 `ok=false`、
`errors`/`warnings` 与逐证书 `CertificateResult` 呈现，而不是把报告替换成通用错误。

### 10.5 管理 CLI（本地 Unix socket）

`dns`、`domain`、`agent`、`issue`、`order`、`cert` 通过 `internal/adminclient` 直接调用
`serve` 的本地 admin socket；不需要 curl，也不需要网络端口。所有子命令都接受
`--socket PATH`（默认 `$CERTWARDEN_ADMIN_SOCKET` 或 `/var/lib/certwarden/admin.sock`）、
`--actor NAME`（写入审计，默认 `$CERTWARDEN_ADMIN_ACTOR` 或 `admin`）与 `--json`
（stdout 输出单个 JSON 文档）。人类输出写 stdout，进度/警告写 stderr。

| 命令 | 子命令 | 主要 flags | 调用端点 |
|---|---|---|---|
| `warden-server keys` | `list` / `rotate-token` | `--data-dir DIR`、`--json` | 直接操作 `<data_dir>/token-signing/`，不需要 serve |
| `warden-server dns` | `list` / `add` | `add`: `--name`、`--kind`、`--zone`、`--timeout`、`--api-token`/`--api-email`/`--api-key`/`--api-url`、`--nameserver`/`--tsig-*`/`--ttl`、`--username`/`--password`/`--subdomain`/`--fulldomain`/`--server-url`、`--present`/`--cleanup` | `GET`/`POST /v1/admin/providers` |
| `warden-server domain` | `list` / `add` | `add`: `--name`、`--dns-provider`、`--zone`、`--notes` | `GET`/`POST /v1/admin/domains` |
| `warden-server agent` | `list` / `create` / `grants` / `revoke` | `create`: `--name`、`--grants CSV`（可重复）、`--version`；`grants`: `--id`、`--grants CSV`（整体替换，`--grants ''` 清空）；`revoke`: `--id` | `GET`/`POST /v1/admin/agents`、`.../{id}/grants`、`.../{id}/revoke` |
| `warden-server issue` | — | `--domain NAME`（可重复）、`--domains CSV`、`--challenge dns-01\|http-01`、`--dns-provider NAME`、`--account ID`、`--trigger T`、`--idempotency-key KEY` | `POST /v1/admin/orders` |
| `warden-server order` | `show` / `continue` | `--id ID`；`continue` 支持 `--cancel` | `GET /v1/admin/orders/{id}`、`POST /v1/admin/orders/{id}/continue` |
| `warden-server cert` | `list` / `renew` / `revoke` | `list`: `--expiring 30d\|720h`；`renew`/`revoke`: `--id ID`；`revoke`: `--reason CODE` | `GET /v1/admin/certificates`、`POST .../{id}/renew`、`POST .../{id}/revoke` |

```bash
# 查看与轮换本地 token 签名密钥（新 key 在 serve 重启后用于签发）
sudo -u certwarden warden-server keys list --data-dir /var/lib/certwarden
sudo -u certwarden warden-server keys rotate-token --data-dir /var/lib/certwarden --json

# 配置 DNS provider 与域名绑定，然后创建 agent
sudo -u certwarden warden-server dns add --name cf --kind cloudflare \
  --zone example.com --api-token "$CF_TOKEN"
sudo -u certwarden warden-server domain add --name api.example.com \
  --dns-provider cf --notes edge
sudo -u certwarden warden-server agent create --name edge-1 \
  --grants api.example.com,www.example.com

# 签发、查看/继续订单，再检查续期与吊销
sudo -u certwarden warden-server issue --domain api.example.com --dns-provider cf
sudo -u certwarden warden-server order show --id ord_... --json
sudo -u certwarden warden-server order continue --id ord_...
sudo -u certwarden warden-server cert list --expiring 30d
sudo -u certwarden warden-server cert renew --id cert_...
sudo -u certwarden warden-server cert revoke --id cert_... --reason 1
```

`--json` 输出可直接管道给 `jq`；管理员可加 `--actor` 标明操作者，审计会记录对应动作。
`order continue` 只对 `awaiting_dns` 等可恢复状态的订单生效，否则返回 `409` 与可执行的
`hint:`；`cert list --expiring` 只返回未吊销且到期时间不晚于窗口截止点的证书（含已过期）。`keys rotate-token`
写入 `0600` 原子文件并保留旧 key 供 token 验签，不会打印私钥；`serve` 重启后新 key
才成为 active signing key。

## 11. 巡检健康报告（check）

```text
warden-server check [--data-dir DIR] [--db PATH] [--json]
                    [--rules-file PATH] [--warn-days N] [--critical-days N]
                    [--renewal-window DURATION]
                    [--stale-agent DURATION] [--overdue-grace DURATION]
                    [--disk-min-free SIZE] [--disk-warn-free SIZE]
```

`check` 是 `doctor` 的只读巡检补充：不需要 master key、备份目录或运行中的 `serve`，直接读取
SQLite 并输出 on-call 需要的第一屏健康信息。它不会创建数据库或写入业务数据。

| Flag | 默认 | 说明 |
|---|---|---|
| `--data-dir` | `/var/lib/certwarden` | 数据目录；数据库默认取自 `<data-dir>/certwarden.db` |
| `--db` | 空 | 显式数据库路径，优先于 `--data-dir` |
| `--rules-file` | 空 | 读取与 `alerts.rules_file` 相同的到期分级 YAML；最宽的非 critical 档作为 `--warn-days`，最宽的 critical 档作为 `--critical-days` |
| `--warn-days` | `14` | active 证书在 N 天内到期时 WARN（与 Prometheus L2 一致）；显式设置时覆盖 `--rules-file` 推导值 |
| `--critical-days` | `3` | active 证书在 N 天内到期时 FAIL（与 Prometheus L3 一致）；显式设置时覆盖 `--rules-file` 推导值 |
| `--renewal-window` | `24h` | 统计续期结果的回溯窗口 |
| `--stale-agent` | `15m` | active agent 超过该时长未上报时 WARN |
| `--overdue-grace` | `1h` | 已到调度时间但未完成的续期超过该宽限期时 WARN |
| `--disk-min-free` | `512MiB` | 可用空间低于该值时 FAIL |
| `--disk-warn-free` | `2GiB` | 可用空间低于该值时 WARN |
| `--json` | `false` | 输出结构化报告（checks + summary） |

检查项与退出码：

| 检查 | FAIL | WARN |
|---|---|---|
| `database` | 数据库缺失、无法打开、`integrity_check`/外键失败、schema 读取失败 | — |
| `certificates` | 有 active 证书已过期，或有 active 证书在 `--critical-days` 内到期 | 有 active 证书在 `--warn-days` 内到期；无任何证书 |
| `renewals` | 窗口内失败 ≥ 3 次 | 窗口内失败 1–2 次；有超过 `--overdue-grace` 的 scheduled/running 续期 |
| `agents` | — | 有 active agent 超过 `--stale-agent` 未上报 |
| `disk` | 可用空间 < `--disk-min-free` | 可用空间 < `--disk-warn-free` |

```bash
# 每日巡检
sudo warden-server check --data-dir /var/lib/certwarden

# 复用服务端告警分级文件，巡检和 webhook 使用同一套阈值
sudo warden-server check --data-dir /var/lib/certwarden \
  --rules-file /etc/certwarden/alert-rules.yaml

# 发布冻结前提前预警、提前判定 FAIL
sudo warden-server check --warn-days 30 --critical-days 7

# 交给监控 sidecar / 工单系统
sudo warden-server check --data-dir /var/lib/certwarden --json
```

```json
{
  "ok": true,
  "generated_at": "2026-12-13T08:00:00Z",
  "database": "/var/lib/certwarden/certwarden.db",
  "checks": [
    {"name": "database", "status": "pass", "detail": "schema 8，integrity ok"},
    {"name": "certificates", "status": "pass", "detail": "active=42 revoked=0 expired=0，无临期证书"}
  ],
  "summary": {
    "certificates": {"total": 42, "active": 42, "revoked": 0, "expired": 0, "expiring_warn": 0, "expiring_critical": 0, "overdue": 0},
    "renewals": {"window": "24h0m0s", "total": 1, "succeeded": 1, "failed": 0, "scheduled": 0, "running": 0, "overdue": 0},
    "agents": {"total": 3, "active": 3, "stale": 0, "revoked": 0}
  }
}
```

`check` 只读本地数据库，默认使用与 Prometheus 规则一致的 14 天/3 天到期梯度和 15 分钟
agent 失联窗口；传入 `--rules-file` 时改用服务端 `alerts.rules_file` 的同一套分级，便于巡检
结果与 webhook 告警对齐。显式 `--warn-days`/`--critical-days` 仍可覆盖文件推导值。[WARN] 行
不影响退出码，[FAIL] 行返回 1。

### 11.1 到期看板（dashboard）

`dashboard` 读取与 `check` 相同的 SQLite 数据，生成静态页面到 `--out`。页面资产内嵌在
二进制中，安装后不依赖源码目录：

```bash
# 生成到本地目录（原子写入，status.json 最后发布）
sudo warden-server dashboard --data-dir /var/lib/certwarden --out /var/lib/certwarden/dashboard

# 只输出快照 JSON，便于脚本检查
sudo warden-server dashboard --data-dir /var/lib/certwarden --json

# 收紧视觉告警边界（默认 warning=720h、critical=168h）
sudo warden-server dashboard --out ./dashboard --warning 336h --critical 72h

# 共享页面时仅发布域名稳定哈希（sha256:<16-hex>；不加盐，可被字典穷举）
sudo warden-server dashboard --out ./dashboard --redact-domains
```

`serve` 在 `dashboard.enabled: true` 时按 `dashboard.refresh_interval` 周期性重建页面，
并在本地 admin socket 暴露：

```bash
curl --unix-socket /run/certwarden/admin.sock -sS -X POST \
  http://localhost/v1/admin/dashboard/publish
```

成功返回本次 `Snapshot` JSON；未配置 dashboard 时返回 503，发布失败返回 500。
`dashboard.publish.mode` 支持 `dir` 和 `nexus-page-dir`（`anchor` + 可选
`commit_command`）。页面只读，不包含私钥，但包含域名和 agent 名称；发布目录按部署文档
限制访问权限。设置 `dashboard.redact_domains: true` 或 CLI `--redact-domains` 后，
`primary_domain` 与 `names` 只输出 `sha256:` + 16 位十六进制稳定哈希（去空白/小写后的
SHA-256 前缀），`status.json`、页面、`--json` 与 admin publish 响应同步生效；哈希不加盐，
仅避免共享页面直接暴露明文域名，issuer、agent 名称与 `/metrics` 计数标签不变。

`serve` 还用同一 `dashboard.Evaluate` 与 `dashboard.thresholds` 刷新
`certwarden_certificate_expiry_seconds`、`certwarden_dashboard_certificates_total{state}` 和
`certwarden_dashboard_drift_total`，因此 `--json` 输出的 `summary` 可直接与 `/metrics`
对账（已吊销证书不进入到期序列）：

```bash
sudo warden-server dashboard --data-dir /var/lib/certwarden --json \
  | jq '.summary'
curl -fsS http://127.0.0.1:8443/metrics \
  | grep 'certwarden_dashboard_certificates_total'
```

完整对账步骤见 [`RUNBOOK.md` §4.1](RUNBOOK.md#41-到期看板与-telemetry-对账)。

## 12. 服务端分发与节点 agent

`warden-server serve` 启动两个监听：

- **网络接口**（`listen`，默认 `127.0.0.1:8443`）：`/v1/agent/enroll`、`/v1/agent/token/refresh`、
  `/v1/agent/certificates`、`/v1/agent/certificates/{id}/bundle`、`/v1/agent/reports`、
  `/v1/agent/certificates/{id}/renew-request`，以及 `/healthz`、`/readyz`、`/metrics`；
- **本地 admin Unix socket**（`admin_socket`，默认 `<data_dir>/admin.sock`，权限 `0600`）：
  agent 创建、授权、吊销与状态查询；配置 `acme.cas` 后还包括订单创建/继续、证书续期与吊销。
  admin API 不绑定网络地址。

完整路由、鉴权头、请求/响应 schema 与错误码见 [`openapi.yaml`](openapi.yaml)（OpenAPI 3.1）。
该文件与 `internal/api` 的路由表由 `TestOpenAPIRouteContract` 强制同步：新增或删除 handler
而未更新契约会让 `go test ./internal/api` 失败。

```bash
sudo warden-server serve --config /etc/certwarden/server.yaml \
  [--master-key /etc/certwarden/master.key]
```

在服务器本机通过 Unix socket 创建 agent（`grants` 是允许分发的域名或 `*.example.com` 通配）：

```bash
curl --unix-socket /run/certwarden/admin.sock -sS \
  -H 'Content-Type: application/json' \
  -d '{"name":"web-1","grants":["example.com","*.example.com"]}' \
  http://localhost/v1/admin/agents
```

响应包含 `agent_id` 和只显示一次的 `enroll_token`。节点上依次执行：

```bash
warden-agent enroll --config /etc/certwarden/agent.yaml --token <enroll_token>
warden-agent run    --config /etc/certwarden/agent.yaml   # 常驻循环
warden-agent once   --config /etc/certwarden/agent.yaml   # 单次同步
warden-agent status --config /etc/certwarden/agent.yaml   # 本地状态 JSON
warden-agent doctor --config /etc/certwarden/agent.yaml   # 预检
warden-agent once   --config /etc/certwarden/agent.yaml --no-hooks  # 不执行重载钩子
```

Windows 服务管理使用 `warden-agent service install|uninstall|start|stop|status`（仅 Windows，
需要管理员权限）。`--no-hooks` 与 `CERTWARDEN_NO_HOOKS=1` 等价；Android/Termux 建议在配置中
设置 `hooks_disabled: true`。Windows/Android 的路径、ACL、Termux 与弱网退避见
[`PLATFORMS.md`](PLATFORMS.md)。

首次同步用 refresh token 换取短期 access token；后续请求携带 Ed25519 CW1 签名。bundle 用 agent
的 X25519 公钥封装私钥，agent 校验 digest/证书链/私钥匹配后写入
`output_dir/<cert_id>/<version>/`，再原子切换 `current` 符号链接（Windows 上退化为复制目录，
见 [`PLATFORMS.md`](PLATFORMS.md) §3.4）；`run` 按 `check_interval`（加 `jitter`）循环，
连续失败按指数退避重试。

`files.key_mode` 必须是 owner-only（`0600` 或更严格）；`files.cert_mode` 可以 world-readable，
但不能 group/other 可写。`warden-agent doctor` 同时拒绝 group/other 可写的 `output_dir`，
避免本机其他用户替换已安装证书。

配置 `acme.cas` 后，可用 admin socket 发起真实签发。worker 异步处理订单；DNS-01 使用
`dns.default_provider`，HTTP-01 使用 `acme.http01_port`。完整的 staging 真实 ACME 冒烟、
证据采集和失败排查见 [`REAL-ACME-SMOKE.md`](REAL-ACME-SMOKE.md)：

```bash
# 队列化一个订单（返回 order_id）
curl --unix-socket /run/certwarden/admin.sock -sS \
  -H 'Content-Type: application/json' \
  -d '{"names":["example.com","www.example.com"],"challenge":"dns-01"}' \
  http://localhost/v1/admin/orders

# 手动 DNS provider：按提示添加 TXT 后继续
curl --unix-socket /run/certwarden/admin.sock -sS -X POST \
  http://localhost/v1/admin/orders/<order_id>/continue

# 立即续期 / 吊销已有证书
curl --unix-socket /run/certwarden/admin.sock -sS -X POST \
  http://localhost/v1/admin/certificates/<cert_id>/renew
curl --unix-socket /run/certwarden/admin.sock -sS -X POST \
  -H 'Content-Type: application/json' -d '{"reason":4}' \
  http://localhost/v1/admin/certificates/<cert_id>/revoke
```

日常运维可直接使用 `warden-server dns`/`domain`/`agent`/`issue`/`order`/`cert`
管理命令（§10.5），无需手写 curl；它们与上面的 admin 端点等价。看板发布由
`warden-server dashboard`、serve 的 `dashboard.enabled` 刷新和
`POST /v1/admin/dashboard/publish` 提供。

## 13. 排障速查

```bash
# 当前版本与路径
command -v warden-server && warden-server version

# 数据库是否可打开、schema 是否最新
warden-server migrate --data-dir /var/lib/certwarden

# 最小可用性检查
warden-server verify --data-dir /var/lib/certwarden \
  --master-key /etc/certwarden/master.key

# 全链路隔离演练（不碰生产数据）
warden-server drill

# 检查安装资产
sudo deploy/install.sh doctor

# 查看服务日志
journalctl -u certwarden-server -n 200 --no-pager
```

运行时错误统一输出 `error: ...`，并在需要时给出可执行的 `hint:`。配置加载错误会带上
配置文件路径（解析错误还带行号）。

常见错误：

| 错误 | 原因 | 处理 |
|---|---|---|
| `config: ... no such file or directory` | `--config` 路径错误或文件不存在 | 按 `hint:` 使用 `deploy/examples/server.yaml` / `agent.yaml` 或修正路径 |
| `config: parse ... field ... not found` | YAML 未知字段、缩进或类型错误 | 按报错行号修正；字段以本文和示例配置为准 |
| `config: ... server_url "http://..." must use https outside localhost` | 非本机地址使用明文 HTTP | 改用 `https://`；本地教程可用 `127.0.0.1` |
| `serve: acme.email is required ...` / `acme.accept_tos must be true` | 配置了 `acme.cas` 但账户信息不完整 | 补 `acme.email` 与 `accept_tos: true`；见 `deploy/examples/server.yaml` |
| `serve: dns.default_provider is required for dns-01` | `challenge: dns-01` 但没有默认 provider | 配置 `dns.default_provider` 与可用 provider，或改用 `http-01` |
| admin API `ACME order worker is not configured` | `serve` 未配置 `acme.cas` | 纯分发模式无需订单接口；要签发请追加 `acme` 段并重启 |
| `acme: fetch directory ...` / `order ... failed` | 出站 443、CA、TXT 传播或 DNS 凭据问题 | 先 `curl -I <directory_url>`，再查 provider 凭据/TXT；见 `RUNBOOK.md` §6.1 |
| `cryptox: load master key ... invalid master key` | 文件不是 32 字节，也不是合法 base64 | 从离线备份恢复正确 key；不要重新生成 |
| `verify: recovery checks failed` | 证书文件/私钥/DB 不一致或过期 | 用 `--json` 定位证书，按备份恢复 |
| `restore: ... already exists (use --force)` | 目标目录已有 DB | 换空目录，或确认后 `--force` |
| `doctor: one or more checks failed` | 权限、磁盘、配置或数据问题 | 看 `[FAIL]` 行逐项处理 |
| `unknown command` | 命令拼写错误或不属于当前二进制 | 看 `did you mean ...?` 或 `warden-server help` |
| `flag provided but not defined` | flag 拼写错误或版本不支持 | 用 `warden-server help <command>` 查看当前 flags |
| `--out is required` 等 | 缺少必填 flag | 按错误后的 `hint:` 补全；退出码为 `2` |

---

相关文档：

- [`DEPLOY.md`](DEPLOY.md)：部署、Caddy、systemd、备份恢复、监控告警；
- [`RELEASE.md`](RELEASE.md)：版本化产物、校验、升级/回滚、发布清单；
- [`../RELEASE-CHECKLIST.md`](../RELEASE-CHECKLIST.md)：发布前逐项门禁与签字表；
- [`RUNBOOK.md`](RUNBOOK.md)：on-call 速查、巡检、故障处置；
- [`DESIGN.md`](DESIGN.md)：目标架构与数据模型；
- [`../deploy/prometheus/README.md`](../deploy/prometheus/README.md)：`/metrics` 抓取与告警规则；
- [`../deploy/README.md`](../deploy/README.md)：部署工件与安装器。
`warden-agent` 的 `run`/`once`/`enroll`/`doctor`/`status`/`sync` 已接通分发链路；Windows 额外提供 `service`，`version` 和 `help` 继续可用。跨平台安装与限制见 [`PLATFORMS.md`](PLATFORMS.md)，用法见 §10。
