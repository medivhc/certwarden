# certwarden FAQ 与常见故障排查

> 面向第一次接触 certwarden 的用户。5 分钟上手步骤见 [`QUICKSTART.md`](QUICKSTART.md)；
> 生产部署、systemd、Caddy、升级回滚见 [`DEPLOY.md`](DEPLOY.md)；
> on-call 处置与故障演练见 [`RUNBOOK.md`](RUNBOOK.md)。

## 1. 快速回答（FAQ）

### Q1：5 分钟教程需要 root 吗？

不需要。教程只在 `/tmp/cw-quick` 下创建文件、监听 `127.0.0.1:18443`，并用本地 CA 演练。
生产安装（`deploy/install.sh`、systemd、`/var/lib/certwarden`）才需要 root 或对应 service 用户。

### Q2：教程会访问 Let's Encrypt 或公网吗？

不会。教程配置里没有 `acme.cas`，`serve` 只运行注册/分发 API；`warden-server drill` 使用进程内
临时 CA；agent 只连本机 `127.0.0.1:18443`。整个流程不需要真实域名、DNS 凭据或出网。

### Q3：`serve` 会自动签发/续期证书吗？

分两种模式：

- **不配置 `acme.cas`**（教程/纯分发部署）：只做 agent 注册、令牌、证书分发、状态/指标，不签发。
- **配置 `acme.cas`**：启动时注册 ACME 账户，运行订单 worker 与续期调度，真实执行 HTTP-01/DNS-01
  签发和续期。

`drill` 始终使用进程内临时 CA，不访问公网。真实公网 ACME/DNS 需要出站 HTTPS、挑战可达和 DNS
provider 凭据，上线前仍必须在 staging 验收（见 [`REAL-ACME-SMOKE.md`](REAL-ACME-SMOKE.md)、
[`DEPLOY.md`](DEPLOY.md) §2.4/§7 与 [`E2E-ACCEPTANCE.md`](E2E-ACCEPTANCE.md)）。启用示例见
[`../README.md`](../README.md#启用真实-acme-签发)。

### Q4：证书、私钥和 master key 分别在哪？

| 内容 | 教程路径 | 生产默认 |
|---|---|---|
| SQLite 数据库 | `/tmp/cw-quick/drill/data/certwarden.db` | `/var/lib/certwarden/certwarden.db` |
| 证书版本与加密私钥 | `/tmp/cw-quick/drill/data/certs/` | `/var/lib/certwarden/certs/` |
| master key | `/tmp/cw-quick/drill/master.key` | `/etc/certwarden/master.key` |
| agent 安装结果 | `/tmp/cw-quick/agent-certs/<cert_id>/<version>/` | `output_dir`，默认 `/etc/certwarden/certs` |

私钥在服务端以 master key 加密保存，分发时再用 agent 的 X25519 公钥封装；agent 落盘的是解密后的
`privkey.pem`（权限由 `files.key_mode` 控制）。**master key 不包含在备份里，必须单独离线备份；
丢失后已加密私钥无法恢复。**

### Q5：`warden-agent once` 没有输出，是失败了吗？

不是。`once` 成功时通常没有 stdout，退出码为 `0`。用 `echo $?` 确认，再运行
`warden-agent status` 查看已安装版本。只有需要看细节时才加日志/前台 `run`。

### Q6：agent 显示 `enrolled: true`，但 `certificates` 是空的？

常见原因：

1. 服务端证书库为空（教程里必须先跑 `drill`）；
2. agent 的 `grants` 没有覆盖证书 SAN（通配符只匹配一级，例如 `*.example.com`）；
3. 证书已过期或被撤销；
4. `serve` 启动后证书库/数据目录指错。

先查服务端状态与授权，再重新 `once`：

```bash
curl --unix-socket /tmp/cw-quick/admin.sock -sS http://localhost/v1/admin/status
curl --unix-socket /tmp/cw-quick/admin.sock -sS http://localhost/v1/admin/agents
./bin/warden-agent once --config /tmp/cw-quick/agent.yaml
```

### Q7：`doctor` 里的 `[WARN]` 需要处理吗？

`[WARN]` 是建议项，不影响命令成功；`[FAIL]` 才会让 `doctor` 返回非零。教程环境中常见警告：

- `certificates: 尚无证书`：还没跑 `drill` 或数据目录不对；
- `token-signing directory contains no keys` / `missing`：还没启动过 `serve`；
- `disk: 可用空间 ... 建议至少 2 GiB`：CI/小磁盘主机的提示，低于 512 MiB 才会变成 `FAIL`；
  可用 `--disk-min-free`/`--disk-warn-free` 显式调整阈值（例如 `128MiB`/`256MiB`）；
- `backups: 没有备份归档`：还没有执行 `backup`。

`doctor --config` 使用与 `serve` 相同的严格加载/校验器：未知字段、类型错误、非法
duration、未满足的 ACME/DNS 约束和内嵌私钥材料都会让该行变成 `[FAIL]`，不会再出现
“doctor 通过但 serve 启动失败”。`[WARN]` 只保留 `public_url`/`listen` 未显式设置、未配置
`webhook_url` 等建议项。完整字段以 [`CLI.md`](CLI.md) §8 和
[`deploy/examples/server.yaml`](../deploy/examples/server.yaml) 为准。

### Q8：端口 18443 或 admin socket 被占用怎么办？

改 `server.yaml` 的 `listen` 和 `admin_socket`，agent 的 `server_url` 同步改端口。Unix socket
是文件路径，删除前先确认没有旧进程仍在使用；正常退出时 `serve` 会自己删除。

### Q9：二进制版本、`VERSION` 和文档不一致？

唯一版本来源是仓库根目录 [`VERSION`](../VERSION)。`make build` 会自动注入；手工 `go build`
不会，除非显式传 `-ldflags "-X main.version=$(cat VERSION)"`。升级后重新 `make build`，
再用 `warden-server version` 确认。

### Q10：这个 5 分钟流程能直接上生产吗？

不能。教程刻意使用 `/tmp`、本地 CA、明文 HTTP 和前台进程，只用于验证链路。生产需要：
独立 service 用户、`/var/lib/certwarden`、TLS（Caddy 或反向代理）、systemd、真实 ACME/DNS、
备份定时器与监控告警——从 [`DEPLOY.md`](DEPLOY.md) 开始。

### Q11：支持 Windows / Android 吗？

`warden-server` 官方只交付 Linux（生产 VPS）。`warden-agent` 与 Linux 同级支持：

- **Windows**：原生 Windows 服务（`warden-agent service install|start|status|stop|uninstall`），
  默认路径在 `C:\ProgramData\certwarden`，私钥目录用 ACL 收敛；
- **Android/Termux**：arm64 交叉编译，默认路径落在 `$PREFIX`，常驻需 termux-services/cron 与
  唤醒锁；
- **Linux**：systemd 或前台运行。

安装脚本、路径/权限差异、`current` 目录语义、钩子和弱网退避见
[`PLATFORMS.md`](PLATFORMS.md)。macOS 仅建议用于本地开发和 `drill`，生产部署以 Linux 为准。

### Q12：一个实例能管多少张证书？什么时候要分片？

p20 基准建议 50k 活跃证书以内保持单实例；50k 起进入容量观察，100k 前完成按证书 ID/租户
分片到 2+ 实例，超过 100k 必须分片。主要限制不是稳态续期速率，而是 SQLite 单写连接、
一次 Tick 扫描的内存（50k 约 61 MB）和落盘 fsync 延迟。看
[`benchmarks.md`](benchmarks.md) 的容量表与复测命令，处置和升级前检查单见
[`RUNBOOK.md` §7](RUNBOOK.md#7-容量与规模)。

## 2. 常见故障排查表

> 先跑 `./bin/warden-server version` 与 `./bin/warden-server doctor ...`，保留完整 stdout/stderr。
> 下表的命令默认在仓库根目录、教程路径下执行。

| 现象 | 可能原因 | 先查什么 | 处理 |
|---|---|---|---|
| `make build` 报 `go: command not found` | Go 未安装或不在 `PATH` | `go version`、`echo $PATH` | 安装 Go 1.26.x 或 `export PATH=/usr/local/go/bin:$PATH` |
| `make build` 报模块下载失败 | 无网络/代理/ GOPROXY 配置 | `go env GOPROXY` | 配置可用代理或在有缓存的机器构建；CI 使用 setup-go |
| `serve: listen tcp 127.0.0.1:18443: bind: address already in use` | 端口被其他进程占用 | `ss -ltnp \| grep 18443` | 停掉旧进程，或改 `listen`/`server_url` 端口 |
| `curl: (7) Couldn't connect to server`（Unix socket） | `serve` 未启动或 socket 路径不一致 | `ls -l /tmp/cw-quick/admin.sock`、`tail -n 50 /tmp/cw-quick/serve.log` | 按配置路径启动 `serve`；不要手工创建 socket 文件 |
| `serve: admin socket path ... already exists and is not a socket` | 同名普通文件挡住了 socket | `ls -l <admin_socket>` | 确认不是运行中的服务后删除该文件，再启动 |
| `agent: no active session; enroll first` | 未注册或 `state_dir` 指错 | `warden-agent status --config ...` | 用新的 `enroll_token` 重新 `enroll`，确认 `state_dir` 一致 |
| `agent: server 401 unauthenticated` | 令牌过期/被撤销/时钟偏差 | 服务端日志、`date -u` | 重新创建 agent 并 `enroll`；校正 NTP |
| `agent: server 403 domain_not_granted` | `grants` 未覆盖证书 SAN | `curl .../v1/admin/agents`、证书 SAN | 用 `POST /v1/admin/agents/{id}/grants` 追加域名后重试 |
| `agent: server 404 not_found: certificate not found` | 服务端没有该证书或 ID 过期 | `admin/status` 的 `certificates` 数 | 先跑 `drill` 生成证书，或确认 `data_dir` |
| `enroll: --token or CERTWARDEN_ENROLL_TOKEN is required` | 没传令牌 | 查看命令 | 从创建 agent 的响应里取 `enroll_token`，或设置环境变量 |
| `config: ... no such file or directory` | `--config` 路径错误或文件未创建 | `ls -l <config>`、启动命令 | 按 `hint:` 指向的 `deploy/examples/server.yaml` / `agent.yaml` 创建配置 |
| `config: parse ... field ... not found` | YAML 出现未知字段、缩进或类型错误 | 报错行号与配置内容 | 只使用 [`CLI.md`](CLI.md) 支持的字段；`serve`/agent 与 `doctor --config` 使用同一严格解析器 |
| `config: ... server_url "http://..." must use https outside localhost` | 非本机地址使用明文 HTTP | agent 配置与 `date -u` | 生产必须用 `https://`；本地教程改用 `127.0.0.1` |
| `verify: recovery checks failed` | 证书/私钥/DB 不一致或过期 | `verify --json` 与 `[FAIL]` 行 | 从已知可用备份恢复；不要手工改 DB |
| `cryptox: load master key ... invalid master key` | 不是 32 字节原始内容或合法 base64 | `wc -c <master.key>`、权限 | 恢复正确的离线 master key；**不要重新生成** |
| `doctor: one or more checks failed` | 权限、磁盘、配置或数据问题 | `doctor` 的 `[FAIL]` 行 | 按行修复；`[WARN]` 可暂缓 |
| `no space left on device` | 数据盘/备份盘满 | `df -h`、`du -sh /var/lib/certwarden` | 清理或扩容；演练见 [`RUNBOOK.md`](RUNBOOK.md) §6.2 |
| `badNonce` / 证书 `not yet valid` | 系统时钟偏移 | `date -u`、`timedatectl` | 恢复 NTP；演练见 [`RUNBOOK.md`](RUNBOOK.md) §6.3 |
| ACME 连接超时 / `ca_unavailable` / `dns_unavailable` | 出网、DNS 或 CA 故障；API 返回 503 上游 code | `curl -I <directory_url>`、`dig TXT _acme-challenge.<domain>`、防火墙 | 恢复出网/CA/DNS provider；演练见 [`RUNBOOK.md`](RUNBOOK.md) §6.1 |
| `unknown command "verfy"; did you mean "verify"?` | 命令拼写错误 | 错误行 | 按建议修正；`warden-server help` |
| `flag provided but not defined: -xxx` | flag 拼错或版本不支持 | `warden-server help <command>` | 使用当前版本支持的 flag |
| 退出码 `2` 且提示缺参数 | 用法错误 | `error:` / `hint:` | 补齐必填 flag；退出码含义见 [`CLI.md`](CLI.md) §2.1 |

## 3. 收集诊断信息

本地教程环境：

```bash
./bin/warden-server version
./bin/warden-server doctor --data-dir /tmp/cw-quick/drill/data \
  --master-key /tmp/cw-quick/drill/master.key --backup-dir ""
./bin/warden-server verify --data-dir /tmp/cw-quick/drill/data \
  --master-key /tmp/cw-quick/drill/master.key --json
./bin/warden-agent status --config /tmp/cw-quick/agent.yaml
tail -n 100 /tmp/cw-quick/serve.log
```

生产环境：

```bash
warden-server version
sudo warden-server doctor --data-dir /var/lib/certwarden \
  --master-key /etc/certwarden/master.key \
  --config /etc/certwarden/server.yaml \
  --backup-dir /var/backups/certwarden
journalctl -u certwarden-server -n 200 --no-pager
journalctl -u certwarden-agent -n 200 --no-pager
```

提交 issue 时请附：版本、OS/架构、完整命令、退出码、脱敏后的日志；**不要粘贴 master key、
私钥、enroll/refresh token 或真实域名证书内容。**

## 4. 相关文档

- [`QUICKSTART.md`](QUICKSTART.md)：5 分钟本地全链路。
- [`REAL-ACME-SMOKE.md`](REAL-ACME-SMOKE.md)：真实 staging ACME 冒烟与失败排查表。
- [`DEPLOY.md`](DEPLOY.md)：生产部署、TLS、systemd、备份、升级/回滚、上线检查单。
- [`CLI.md`](CLI.md)：命令、flag、退出码、JSON 输出。
- [`RUNBOOK.md`](RUNBOOK.md)：on-call 速查、巡检、容量与规模、故障演练（CA 断连/磁盘满/时钟偏移/续期风暴）。
- [`MONITORING.md`](MONITORING.md)：`/metrics`、Prometheus 规则与告警。
- [`benchmarks.md`](benchmarks.md)：续期/SQLite/落盘/调度基准与容量建议。
