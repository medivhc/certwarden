# Changelog

本文件记录 certwarden 的用户可见变更。格式参考 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/)，
版本号遵循 [Semantic Versioning](https://semver.org/lang/zh-CN/)。

版本号的唯一事实来源是仓库根目录的 [`VERSION`](VERSION)；`make build`、`make release`、
`deploy/release.sh` 和 CI 都从该文件读取默认版本。发布时同时更新本文件与 `VERSION`。

## [Unreleased]

### Security

- 安全审计结论复核与边界测试补漏（cw-next-sec）：按 `docs/security-audit.md` 的 11 项
  边界逐条核对实现与测试，补齐此前未触达的分支——`ValidateLeaf` 的未知 EKU 与畸形
  Ed25519 公钥、`ValidateLeafProfile(nil)`、非 `crypto.Signer` 私钥、零值有效期窗口、
  `ParsePrivateKey` 的 PKCS#1/SEC1/损坏 PEM 分支、`acme.verifyChain` 的不可信链拒绝，
  以及 `hasServerAuth` 的否定分支。`certrepo.validateFullchain` 从 0% 覆盖的死代码收敛
  为 `validateIssued` 的唯一 fullchain 校验实现（张数、首证书与逐张一致性）。同时修正
  审计文档中三个从未落地的测试引用，并新增契约测试确保文档中的 `Test...` 名称都能在
  `internal/**/*_test.go` 中解析到。复核还恢复了 `internal/api/admin.go` 在合并中丢失的
  订单字段 trim 与长度上限（`account_id`/`dns_provider`/`idempotency_key`），使
  `go build ./...` 与既有 `TestAdminCreateOrderRejectsOverlongFields` 恢复通过。验收记录见
  [`docs/acceptance/cw-next-sec.md`](docs/acceptance/cw-next-sec.md)。
- 证书签发/校验边界输入审计（p51-security-audit）：`certutil.NormalizeNames` 现在拒绝
  NUL/控制字符、空白、路径分隔符、下划线、非法连字符、超长 label/name（63/253 字节）、
  超过 100 个 SAN、通配符误用与 IP 字面量；订单创建复用同一套规则，避免非法 SAN 进入
  ACME 客户端。`ParseLeaf`/`ParseChain` 拒绝尾部非 PEM 数据与超长链（>16 张），PEM 输入
  上限 4 MiB。新增 `certutil.ValidateLeaf`，在 ACME 签发、证书落库与 agent 安装三处统一
  校验：禁止 CA 证书/非 DNS SAN、重复 SAN、零或超 20 字节序列号、倒置或超过 825 天的
  有效期、弱于 RSA-2048/ECDSA P-256 的公钥。`certrepo` 额外校验调用方提供的 fullchain
  首证书与已验签 leaf 一致。订单创建增加并发去重（同一账号/挑战/SAN 集合在途时返回
  409），HTTP JSON 解码拒绝超过 1 MiB 的请求体与多文档尾随数据；admin 订单接口不再把
  SQL/文件系统等内部错误文本返回给调用方，并限制 account_id/dns_provider/idempotency_key
  长度。agent 安装器收紧 certificate id 字符集与长度，防止输出路径穿越。

### Added

- 审计归档/保留 CLI 演练与基准刷新（p66-par-ops）：新增可执行 `deploy/tests/audit-drill.sh` 与
  `make audit-drill`，在隔离 SQLite 数据目录中预置跨 90 天保留边界的审计记录，使用真实
  `warden-server audit` 验证默认 24h、`7d`/`all`、动作/actor/target 过滤、`--since` 包含与
  `--until` 排除边界、`--limit`、长 `detail_json` 文本截断，`audit export --out` 的 JSON Lines
  正序、`0600`/目录 `0700`、原子替换、过滤导出与 `bytes`/`sha256` 回执，`audit prune` 默认干跑
  不改库、`--apply` 仅删除早于截止时间的记录且幂等，以及非法窗口/limit/导出参数/保留值/缺失
  数据库护栏，输出 JSON/Markdown 报告；新增 `TestP66AuditDrillContract` /
  `TestP66AuditDrillRuns`；同步 `docs/CLI.md`、`docs/DEPLOY.md`、`docs/RUNBOOK.md`、
  `docs/RELEASE.md`、`README.md`、`deploy/README.md` 与 `RELEASE-CHECKLIST.md`；补记
  `docs/acceptance/p65-next.md` 的 CHANGELOG 与发布清单索引；刷新 2026-12-19 基于 `daadceb`
  的基准数据到 `docs/benchmarks.md`。验收记录见
  [`docs/acceptance/p66-par-ops.md`](docs/acceptance/p66-par-ops.md)。
- 看板发布 CLI 演练与基准刷新（p65-par-ops）：新增可执行 `deploy/tests/dashboard-drill.sh` 与
  `make dashboard-drill`，在隔离 SQLite 数据目录中预置五种派生状态、多 SAN、续期记录、agent
  与漂移报告，使用真实 `warden-server dashboard --json`/`--out` 验证 summary、状态优先级、
  到期排序、`days_left` 向上取整、续期选择、逐证书漂移去重、4 文件原子发布与 `status.json`
  对账、`336h/72h` 阈值重分类以及缺参数/非法阈值/缺失数据库/多余参数的失败闭合，并输出
  JSON/Markdown 报告；新增 `TestP65DashboardDrillContract` / `TestP65DashboardDrillRuns`；
  同步 `docs/DASHBOARD.md`、`docs/RUNBOOK.md`、`docs/RELEASE.md`、`README.md`、
  `deploy/README.md` 与 `RELEASE-CHECKLIST.md`；补记 `docs/acceptance/p64-next.md` 的发布
  清单索引；刷新 2026-12-19 基于 `ede1552` 的基准数据到 `docs/benchmarks.md`。验收记录见
  [`docs/acceptance/p65-par-ops.md`](docs/acceptance/p65-par-ops.md)。
- API 兜底错误与请求体上限契约闭环（p65-next）：关闭 `docs/contract-audit.md` §6 R1 与 R3。
  新增 `jsonErrorMux` 包装路由器，未匹配的 405 返回 JSON `method_not_allowed`（保留 `Allow`），
  其余兜底返回 JSON `not_found`，不再输出纯文本；`decodeJSON` 在读取前按 `Content-Length`
  提前拒绝超过 1 MiB 的请求体，未知长度仍走有界读取；OpenAPI 12 个带 `requestBody` 操作声明
  `x-max-body-bytes: 1048576`，补齐 `method_not_allowed` 错误码枚举与设计/契约审计口径；
  新增 `TestRouterFallbackErrorsUseErrorEnvelope`、`TestDecodeJSONEnforcesBodySizeLimit`、
  `TestOpenAPIBodyLimitContract` 与 `TestP65NextContract`；恢复 `p65-par-ops` 合并时丢失的
  `docs/acceptance/p65-next.md` 索引。验收记录见
  [`docs/acceptance/p65-next.md`](docs/acceptance/p65-next.md)。
- JSON 请求 Content-Type 契约强制（p64-next）：关闭 `docs/contract-audit.md` R4。`decodeJSON`
  在读取/解码前通过 `mime.ParseMediaType` 要求 `Content-Type` 媒体类型为 `application/json`
  （接受 `charset` 参数与大小写差异）；缺失、`text/plain`、表单类型或畸形头返回 400
  `bad_request: Content-Type must be application/json`，不消费业务状态，失败 enroll 不会
  烧掉一次性 token；无请求体的可选空体 POST 保持兼容。同步 `docs/contract-audit.md` R4、
  `docs/DESIGN.md` API 说明，并恢复发布清单中 p63-next 索引、补入 p64-next 索引。验收记录见
  [`docs/acceptance/p64-next.md`](docs/acceptance/p64-next.md)。
- agent 上报契约服务端校验（p63-next）：关闭 `docs/contract-audit.md` R5。`distribution.RecordReport`
  现在要求 `fingerprint_sha256` 非空、`installed_at` 非零（不再静默使用当前时间），并校验
  上报的 `version` 必须是该证书已存版本、规范化（trim + 小写）后的指纹必须与该版本指纹一致；
  任一失败返回 400 `bad_request` 且不落库、不更新 agent last_seen。合法上报仍写入规范化
  小写指纹，`POST /v1/agent/reports` 成功路径不变。同步 `docs/contract-audit.md` R5 与
  `docs/DESIGN.md` 上报说明；同时为 `check` 增加可选时钟入口 `runCheckUIAt` 修复固定日期
  演练漂移，并在 `RELEASE-CHECKLIST.md` 补全 p61/p63 验收索引。验收记录见
  [`docs/acceptance/p63-next.md`](docs/acceptance/p63-next.md)。
- 上游 CA/DNS 可用性错误码闭环（p61-next）：`writeServiceError` 现在用 `errors.Is` 映射
  `acme.ErrCAUnavailable` → 503 `ca_unavailable`、`dns.ErrProviderNotFound` → 503
  `dns_unavailable`（含 `fmt.Errorf("%w")` 包装）；admin 订单创建/继续、证书续期与吊销
  在遇到上述上游错误时复用同一映射，不再落入 500/409/502 通用错误。补全 503 契约的
  Go 端发射与测试，更新 `docs/contract-audit.md` R2、`docs/DESIGN.md` 错误表与
  `docs/FAQ.md` 排障表。验收记录见
  [`docs/acceptance/p61-next.md`](docs/acceptance/p61-next.md)。
- 管理命令行与只读 admin API（p60-admin-cli）：实现此前预留的七个 `warden-server` 管理命令。
  `dns`（list/add）、`domain`（list/add）、`agent`（list/create/grants/revoke）、`issue`、
  `order`（show/continue/--cancel）、`cert`（list/--expiring/renew/revoke）通过新增
  `internal/adminclient` 的 Unix socket 客户端调用本地 admin API，统一支持 `--socket`、
  `--actor`（写入 `X-Admin-Actor` 审计）与 `--json`；`keys list`/`keys rotate-token` 直接
  管理 `<data_dir>/token-signing/`，原子写入 `0600` 新 key 且保留旧 key 供验签（重启 serve
  后生效，不打印私钥）。admin API 新增四个只读端点：`GET /v1/admin/providers`（不返回凭据）、
  `GET /v1/admin/domains`、`GET /v1/admin/orders/{id}`、`GET /v1/admin/certificates`
  （`?expiring=30d|720h` 只返回未吊销且窗口内到期的证书），同步 OpenAPI schema、契约测试与
  snapshot；`help`/根帮助不再把管理命令标为 reserved，`docs/CLI.md`、`docs/DESIGN.md`、
  `docs/DEPLOY.md` 同步命令与端点说明。验收记录见
  [`docs/acceptance/p60-admin-cli.md`](docs/acceptance/p60-admin-cli.md)。
- 管理面控制平面四个预留端点落地（p59-admin-control-plane）：把 `POST /v1/admin/providers`、
  `POST /v1/admin/domains`、`POST /v1/admin/backup`、`POST /v1/admin/verify` 从 501 占位
  升级为真实实现。新增 `store.UpsertDNSProvider`/`GetDNSProvider`/`ListDNSProviders` 与
  `store.UpsertDomain`/`GetDomain`/`ListDomains`；`MasterKey.EncryptConfig`/`DecryptConfig`
  使用 AES-GCM 与 provider name/kind AAD 加密配置（`CC1.<key_id>.<nonce>.<ciphertext>`），
  响应不含凭据；`dns.ManagedConfig` 支持内存态内联凭据并可在启动时由
  `registerStoredDNSProviders` 注册到 live factory；admin provider 更新同时刷新 factory。
  `backup` 复用 `backup.Create` 写入 `backup_dir`（默认 `<data_dir>/backups`，不含 master key
  与 live DB），`verify` 复用 `recovery.Verify` 并注入服务端 master key，检查失败仍返回
  200 结构化报告。新增审计动作 `provider.upsert`、`domain.upsert`、`backup.create`、
  `verify.run`；OpenAPI/契约测试/CLI/设计文档同步。验收记录见
  [`docs/acceptance/p59-admin-control-plane.md`](docs/acceptance/p59-admin-control-plane.md)。
- 管理审计归档导出与保留清理（p58-audit-retention）：在 append-only 管理审计日志上补齐
  `docs/ACCEPTANCE-AUDIT.md` R3 缺口。存储层新增 `ExportAudit`（按时间正序流式回调、
  忽略列表 limit）、`CountAuditBefore` 与 `PruneAudit`（`at < cutoff`，等于截止时间保留）；
  CLI 新增 `warden-server audit export --out FILE`（JSON Lines、自动建目录、0600 临时
  文件原子替换、回执含 count/bytes/SHA-256）与 `warden-server audit prune --older-than`
  （默认 dry-run，仅 `--apply` 删除；拒绝 0/负数/`all`/未来时间戳）。`--json` 报告字段与
  干跑语义写入 `docs/CLI.md`，`help audit` 同步；验收记录见
  [`docs/acceptance/p58-audit-retention.md`](docs/acceptance/p58-audit-retention.md)。
- RFC 2136 DNS-01 provider（p57-rfc2136-dns）：`internal/dns` 的 `rfc2136` 从占位实现
  升级为可用 provider，支持 TSIG 认证动态增删 `_acme-challenge` TXT、传播检查、UDP
  截断回退 TCP 与 zone 边界校验；示例凭据与部署说明见 `deploy/examples/rfc2136.json`
  与 `docs/DEPLOY.md`。验收记录见
  [`docs/acceptance/p57-rfc2136-dns.md`](docs/acceptance/p57-rfc2136-dns.md)。
- 遥测预留指标清零（p56-ops-iter）：分发 API 的 `certwarden_distribution_requests_total`
  与 DNS-01 的 `certwarden_dns_present_total`/`_seconds` 接入真实生产调用点；catalog
  不再有 `Wired=false` family，`CertwardenDistributionErrors` 与 `CertwardenDNSFailures`
  告警可收到样本。验收记录见
  [`docs/acceptance/p56-reserved-metrics.md`](docs/acceptance/p56-reserved-metrics.md)。
- 管理员审计动作发射测试补全（p57-par-audit-emit）：为 `docs/ACCEPTANCE-AUDIT.md`
  R5 记录的 `agent.create`、`order.continue`、`order.cancel`、`certificate.revoke`
  补齐真实 HTTP 路由到 SQLite `audit_log` 的专项测试，校验 target/actor/request id/detail
  与订单 continue/cancel 的独立记录。验收文档的占位说明替换为真实测试名，并新增契约测试
  确保文档引用的 `Test...` 均可在仓库 `*_test.go` 解析到、不得再残留“待补专项发射测试”。
  不改变审计写入语义、schema、OpenAPI 或 CLI；验收记录见
  [`docs/acceptance/p57-par-audit-emit.md`](docs/acceptance/p57-par-audit-emit.md)。
- 三平台矩阵补齐与弱网分发收敛（p56-xplat-matrix）：把 Windows/Android 平台专属逻辑抽成
  可跨宿主测试的共享实现——Termux 路径优先级（`resolveTermuxBase`）、Windows 钩子适配规则
  （`windowsCommandSpec`，`.bat/.cmd` 走 `cmd.exe /D /C`、`.ps1` 走非交互 PowerShell）、
  Windows `current` 目录镜像切换（`mirrorCurrentDir`）与服务参数解析；`hooks_disabled` 时
  安装器与同步循环都不接线钩子。分发客户端修复主端点 5xx 重试耗尽后不切 `fallback_url`
  的问题，并把 fallback 限制为 GET/HEAD，POST（enroll/refresh/报告/续期请求）只发主端点，
  避免非幂等副作用被重放；新增 ETag/304 与退避抖动边界测试。验收记录见
  [`docs/acceptance/p56-xplat-matrix.md`](docs/acceptance/p56-xplat-matrix.md)。
- 运维容量与可观测性深化（p55-ops-capacity）：接通三处此前只有文档、没有样本的观察点。
  `/readyz` 的每次探针现在产生 `certwarden_health_checks_total{status="ready|not_ready"}`
  （`health.Checker.SetObserver` + `AgentAPI.SetMonitoring`），状态码与 JSON 不变。inventory
  刷新新增告警投影，输出 `certwarden_alerts_total{status="firing|acknowledged|resolved"}`
  与 `certwarden_alert_silences_total`，与证书/agent gauge 同一 `dashboard.refresh_interval`
  节奏，只读 SQLite，不改告警状态机。续期新增 `certwarden_renewal_duration_seconds{result}`
  并把 `context.DeadlineExceeded` / `net.Error.Timeout()` 从 `failed` 中分离为 `timeout`；
  进程关闭导致的取消仍不计入结果。目标与非目标见 [`docs/ops-capacity.md`](docs/ops-capacity.md)，
  验收记录见 [`docs/acceptance/p55-ops-capacity.md`](docs/acceptance/p55-ops-capacity.md)。
  本项不改任务状态机、`pkg/protocol.Snapshot`、加密层或生产配置。
- 告警生命周期与 drill 自动化补全（p54-ops-iter）：新增
  `TestAlertsLifecycleSurvivesReopen`，用 `alerts ack → silence → silences →
  resolve → list` 的真实 CLI 调用覆盖进程重启边界（每个子命令自行打开/关闭 SQLite），
  确认 ack/silence/resolve 状态跨进程可见且 resolve 后不再出现在 firing 视图。新增
  **可选** 月度告警/轮换演练：`deploy/scripts/certwarden-ops-drill.sh` 以
  `flock`、独立运行目录、`"ok": true` 判据和 `RETENTION_RUNS` 清理包装
  `deploy/ops-drill.sh`，配套 `certwarden-ops-drill.service` / `.timer`（每月 1 日
  04:17 UTC）与 `deploy/examples/ops-drill.env.example`；`deploy/install.sh` 增加
  `--with-ops-drill-timer`，默认不安装。`docs/RUNBOOK.md` §3.3 与 `docs/drill.md`
  §10.2 给出安装、变量、报告与失败处置；`install-smoke.sh` 校验默认不安装、开启后
  单元/脚本/env 齐全。本项不改生产行为；验收记录见
  [`docs/acceptance/p54-ops-iter.md`](docs/acceptance/p54-ops-iter.md)。
- 签发与批量续期基准复跑（p53-bench-iter）：在 `origin/main` @ `13b7a4f` 上按 P25 同口径
  运行 `make bench-issue BENCH_ISSUE_COUNT=5`，100 并发签发中位 **164.0 ms /
  609.8 certs/s**、100 张批量续期中位 **0.773 s / 129.3 renewals/s**；相对 P25 分别
  +0.1% / -0.0% 与 -0.4% / +0.2%，相对 P26 的 7 轮基线也没有回归。同期 4 KiB fsync
  中位 7.10 ms、P95 7.70 ms；5 轮内各一次 1.4 s / 6.0 s 共享盘停顿按离群处理。被测
  基准函数未改，数据与判读记入 [`docs/benchmarks.md`](docs/benchmarks.md)，验收记录见
  [`docs/acceptance/p53-bench-iter.md`](docs/acceptance/p53-bench-iter.md)。本项不改
  生产行为。
- GA 后运维回归入口（p52-ops-iter）：新增 `deploy/tests/post-ga-ops-regression.sh` 与
  `make ops-regression`，一条命令串联告警生命周期、telemetry/文档契约与
  `deploy/ops-drill.sh` 的告警/轮换链演练，输出 `ops-regression.json` / `.md`，记录每步
  命令、耗时、退出码、detail 与日志路径；`--skip-drill`（快速复核）标记为 skipped 而
  不判失败，`--bench` 追加 `BenchmarkRotationStorm` smoke，`--profile` 切换 quick/full。
  `RUNBOOK.md` §3.2 给出频率、与 `ga-acceptance` 的分工及失败处置，`TELEMETRY.md`
  §7.1 说明回归中的 telemetry 检查。本项不改生产行为；验收记录见
  [`docs/acceptance/p52-ops-iter.md`](docs/acceptance/p52-ops-iter.md)。
- 告警生命周期 API 基准复跑（p50-bench-iter）：在 `origin/main` @ `a405527` 上按
  P33/P36/P38 同口径复跑 `BenchmarkAlertLifecycleSQLite`（50/500 并发 ×
  create/ack/silence/resolve，`-count=5`，另对 500 并发 create/ack 做 7 轮定向复跑），
  记录 p50/p95/吞吐中位数并与 P38 对比。被测基准文件与 P33/P36/P38 逐字节一致；
  500 并发 create/silence/resolve 在 ±4% 内，ack 的 5 轮中位偏高被 7 轮复跑证伪，
  尾部停顿仍来自共享盘 I/O 争用。数据与判读记入
  [`docs/benchmarks.md`](docs/benchmarks.md)，验收记录见
  [`docs/acceptance/p50-bench-iter.md`](docs/acceptance/p50-bench-iter.md)。本项不改
  生产行为。
- telemetry 接线契约（p50-telemetry-wiring）：新增
  `deploy/tests/p50_telemetry_impl_contract_test.go`，把 catalog 的 `Wired` 标记变成可执行
  契约——每个标记为“生产”的 family 必须在 `internal/`/`cmd/` 的非测试代码里存在真实调用点，
  预留 family 则不得存在，避免 p49 验收报告提到的“文档/规则已上线、生产从未写入”漂移。
  本项不改生产行为；验收记录见
  [`docs/acceptance/p50-telemetry-wiring.md`](docs/acceptance/p50-telemetry-wiring.md)。
- telemetry 指标清单、看板文档与 agent 生命周期基准（p49-telemetry-docs）：新增
  `internal/telemetry/catalog.go` 作为 `/metrics` family 的代码事实来源（名称、类型、
  HELP、标签、生产者、更新时机、接线状态），`deploy/prometheus` 契约测试改为直接派生
  schema 并校验实际 exposition 的 HELP/TYPE；新增 [`docs/TELEMETRY.md`](docs/TELEMETRY.md)
  覆盖全部 family、标签取值、证书/agent 生命周期投影、告警映射、基数评估与新增指标
  检查单，新增 [`docs/DASHBOARD.md`](docs/DASHBOARD.md) 记录看板数据流、配置、
  `status.json` 字段、发布模式、与 `/metrics` 对账和排障。agent 生命周期新增
  `BenchmarkAgentLifecycleProjection` 与 `BenchmarkAgentLifecycleExposition`
  （100/1,000/10,000 agents）及 `make bench-agent-lifecycle`，数据记入
  [`docs/benchmarks.md`](docs/benchmarks.md)。本项不改生产行为；验收记录见
  [`docs/acceptance/p49-telemetry-docs.md`](docs/acceptance/p49-telemetry-docs.md)。
- agent 生命周期遥测接线（p48-next）：`serve` 的 inventory 刷新现在同时从 SQLite 投影
  agent 生命周期，新增 `certwarden_agents_total{status="active|revoked"}`，并把此前仅在
  文档与规则中出现、生产路径未发出的 `certwarden_agent_last_seen_seconds{agent}` 真正接线。
  最后上报时间取 agent `last_seen_at` 与最近一次安装报告时间的较大值，缺失时回退到注册
  时间；已吊销 agent 只计入 `status="revoked"`，不进入 last-seen 序列，删除或吊销后的
  标签随整族替换从 `/metrics` 消失，避免 `CertwardenAgentStale` 对主动下线的节点持续告警。
  新增真实 SQLite 集成测试 `TestAgentTelemetryFollowsRevocation`，并同步更新
  `deploy/prometheus/README.md`、`docs/MONITORING.md`、`docs/RUNBOOK.md` §4.1 与
  `docs/DESIGN.md`；验收记录见
  [`docs/acceptance/p48-next-agent-telemetry.md`](docs/acceptance/p48-next-agent-telemetry.md)。
- OpenAPI 全量契约快照与备份损坏演练 cron 常态化（p47）：新增
  `TestOpenAPIContractSnapshot`，把 `docs/openapi.yaml` 规范化为带 SHA-256 的
  `internal/api/testdata/openapi.snapshot.json`；任何未显式更新的契约改动都会在
  `go test ./internal/api` / `make docs-consistency` 失败，更新入口为
  `make openapi-snapshot-update`。新增
  `deploy/scripts/certwarden-backup-corruption-drill.sh`，把
  `scripts/drill-backup-corruption.sh` 包装成 cron 可跑任务：`flock` 防重入、
  `DRILL_TIMEOUT` 硬超时、`"ok": true` 与退出码双重判据、报告原子写入、
  `RETENTION_RUNS` 保留、失败保留现场；安装器新增
  `/etc/certwarden/backup-corruption.env` 与 `/usr/local/sbin/certwarden-backup-corruption*`
  脚本，并提供 `deploy/examples/cron.d/certwarden-backup-corruption` 模板与
  `make backup-corruption-drill-cron` 烟雾测试。`docs/RELEASE-NOTES-GA.md` 覆盖范围刷新到
  p47。验收记录见
  [`docs/acceptance/p47-contract-snapshot.md`](docs/acceptance/p47-contract-snapshot.md)。
- post-merge 整合回归与 GA 发布说明刷新（p46）：新增 `internal/integration/post_merge_regression_test.go`
  三条真实 SQLite + HTTP webhook 场景——看板/telemetry 与告警生命周期在证书吊销后对账、
  伪造 `days_left` 仍按服务端剩余时间展示且限流、真实续期失败告警贯通 scheduler →
  lifecycle → 看板；新增 `make post-merge-regression`。`docs/RELEASE-NOTES-GA.md` 覆盖范围
  从 p29–p38 刷新到 p29–p46，补齐 p40–p45 的看板接线、telemetry 对账、备份损坏演练与
  安全加固，并移除“dashboard 发布待接线”的过期限制。验收记录见
  [`docs/acceptance/p46-post-merge-regression.md`](docs/acceptance/p46-post-merge-regression.md)。
- 证书轮换与失败告警安全加固（p45）：agent `renew-request` 的 `days_left` 改为纯提示，
  服务端按证书行计算剩余时间；健康证书继续 24h 限一次，只有服务端确认剩余 ≤7d 才绕过
  冷却，杜绝伪造 `days_left=1` 触发续期风暴。`renewal.failed` 告警不再依赖证书行或
  `failed` 状态写库成功：证书不可读时按 `certificate_id` 发送 error 告警，持久化失败时
  仍写指标、trace 与告警并附带 `persist failure`。新增
  `TestRequestFromAgentRateLimitAndCriticalBypass`、
  `TestFailureAlertSurvivesCertificateLookupError`、
  `TestFailureAlertSurvivesPersistError` 与集成用例
  `TestAgentRenewalCooldownUsesServerDerivedExpiry`。验收记录见
  [`docs/acceptance/p45-security-hardening.md`](docs/acceptance/p45-security-hardening.md)。
- 备份损坏演练闭环与 OpenAPI 抽查（p44）：备份损坏演练的完好基线/覆盖恢复场景现在
  捕获退出码、写 `*.exit`/`*.err` 和 `report.json`，并强制校验 `ok: true`；拒绝归档
  只接受退出码 1，避免把用法错误或崩溃当成安全拒绝。`make backup-corruption-drill`
  纳入 `RELEASE-CHECKLIST.md` 与 `docs/RELEASE.md` 发布前门禁。新增
  `TestOpenAPISpotCheckP44` 对 5 个端点做运行时契约抽查。验收记录见
  [`docs/acceptance/p44-ops-iteration.md`](docs/acceptance/p44-ops-iteration.md)。
- 发布审计与备份损坏演练（p43）：复核 p40–p42 合入的 CHANGELOG、验收记录与文档入口，
  补齐 p41/p42 的验收报告链接；新增 `scripts/drill-backup-corruption.sh`
  （`make backup-corruption-drill`）与
  [`docs/runbook-backup-corruption.md`](docs/runbook-backup-corruption.md)，在隔离目录验证
  截断、位翻转、解压超限归档被 `restore-drill`/`restore --force` 拒绝、现有
  `certwarden.db` 校验和不变，完好备份仍可恢复并保留 `.pre-restore-*`；RUNBOOK §6.8、
  `docs/drill.md`、Makefile 与契约测试同步。验收记录见
  [`docs/acceptance/p43-release-audit.md`](docs/acceptance/p43-release-audit.md)。
- 看板与 telemetry 对账（p42）：新增 `internal/inventory`，由 `serve` 按
  `dashboard.refresh_interval` 从 SQLite 投影证书到期、派生状态与 agent 漂移；
  `certwarden_certificate_expiry_seconds` 现在由生产 `serve` 逐证书刷新（已吊销证书不产生
  序列），并新增 `certwarden_dashboard_certificates_total{state}` 与
  `certwarden_dashboard_drift_total`。看板 `status.json` 与这些 gauge 共用
  `dashboard.Evaluate`/`dashboard.thresholds`，可直接对账；删除的证书会随整族替换从
  `/metrics` 消失。`docs/RUNBOOK.md` 新增 §3.1 每周生命周期演练与 §4.1 看板/telemetry
  对账，`docs/MONITORING.md`、`deploy/prometheus/README.md`、`docs/DEPLOY.md` §6.3 同步。
  验收记录见 [`docs/acceptance/p42-ops-iter.md`](docs/acceptance/p42-ops-iter.md)。
- 到期看板接线（p41）：`internal/dashboard` 完成 SQLite → `protocol.Snapshot` 构建、内嵌
  `index.html`/`styles.css`/`app.js` 渲染与原子发布；新增 `warden-server dashboard --out DIR
  [--json] [--warning/--critical]`，`serve` 在 `dashboard.enabled: true` 时按
  `dashboard.refresh_interval` 周期重建，`POST /v1/admin/dashboard/publish` 可立即触发并返回
  `Snapshot`。看板状态区分 ok/warning/critical/expired/revoked，并汇总 agent 版本漂移；
  `dashboard.publish.dir` 为启用时的必填项，`nexus-page-dir` 校验 anchor 并支持带超时的
  `commit_command`。OpenAPI 增加 `Snapshot` 等 6 个 schema，`contract-audit.md` 同步。
  验收记录见 [`docs/acceptance/p41-ops-dashboard.md`](docs/acceptance/p41-ops-dashboard.md)。
- 证书生命周期边界用例（p41）：补充到期规则在“恰好今天/已过期”时归零的边界测试与实现，
  避免负天数进入告警文案；覆盖续期窗口恰好命中/差 1 秒不命中、agent 续期请求 8d/7d 临界、
  签发校验中 NotAfter 恰好等于当前时间、NotBefore 恰好等于/超出 5 分钟 skew 的用例。
- 生命周期演练常态化（p41）：新增 `deploy/scripts/certwarden-drill.sh` 与
  `certwarden-drill.{service,timer}`，安装后每周日 05:37 UTC 运行离线 issue→renew→backup→
  restore→verify drill；用 `flock` 防重入、JSON 报告原子写入、`RETENTION_RUNS=8` 保留最近
  运行，失败保留现场并非零退出。`deploy/install.sh` 安装 `/etc/certwarden/drill.env` 与
  脚本/单元，`docs/drill.md` §10、`docs/DEPLOY.md` §3.4 与示例 env 同步。
- ops drill 桌面走查脚本化（p30）：新增 `scripts/ops-drill-walkthrough.sh`（`make
  ops-drill-walkthrough`），把 RUNBOOK §6.7 原先人工复跑的 quick、`--skip-bench`、
  bench-only 与失败路径固定成可重复矩阵，校验 `ops-drill.json` 的 `ok`/`skipped`/失败
  保留语义、文档与 `--help` 入口；执行记录写入
  [`docs/acceptance/p30-ops-drill-walkthrough.md`](docs/acceptance/p30-ops-drill-walkthrough.md)。
  RUNBOOK 同时补充 bench-smoke 只接受 200/16、500/32、500/64、1000/64 组合，其他组合
  会以 `produced no metrics` 失败而不是数据面回归。
- 告警生命周期场景矩阵与 on-call 决策树（p38）：`make alert-lifecycle-e2e` 在原有基线链路外新增
  4 个独立场景（ack+重启、silence+recovery、renewal recovery、跨档位静默关闭），每个场景都使用
  真实 SQLite、模板渲染与 HTTP webhook；on-call 升级决策树落地为
  [`docs/runbook-alert-escalation.md`](docs/runbook-alert-escalation.md)，并从 RUNBOOK、alerting、
  CLI 与 README 建立入口；验收记录见
  [`docs/acceptance/p38-ga-ops-e2e.md`](docs/acceptance/p38-ga-ops-e2e.md)。
- GA 门禁复检与 `v1.0.0` tag 清单收尾（p36 复检）：在 p37 合入后的 `origin/main` 上复跑
  `go build`/`go vet`/`go test`、`make lint`、`make security-scan`、`make alert-lifecycle-e2e`
  与 `make docs-consistency`；修复 p37-ops-iter 合并时被覆盖的 p37 CHANGELOG 条目，并在
  `RELEASE-CHECKLIST.md`/`docs/RELEASE.md` 增加“打 tag 前确认远端无同名 tag、已发布 tag
  不得强制覆盖”的检查项。验收记录见
  [`docs/acceptance/p36-post-ga-hardening.md`](docs/acceptance/p36-post-ga-hardening.md)。
- 值班告警处置走查（p37）：`docs/RUNBOOK.md` 新增 §5.1“告警处置与升级决策树”，把
  ack → silence → 处置 → 恢复验证 → 升级的判定顺序、L1/L2/L3 时限和“不要用 resolve
  代替恢复验证”等约束放到 on-call 第一屏；`docs/alerting.md` §2.5 与 `docs/CLI.md` §10.1
  同步链接并修正示例。
- `warden-server alerts --key` 现在接受 `alerts list` 打印的转义 key（`\x00`/`\u0000`）：
  argv 不能携带 NUL，旧示例的 `$'...\x00...'` 会被 shell 截断。文本 `alerts list` 也改为
  打印转义 key，便于复制；`unsilence` 未知 id 返回 `alerts: silence "..." not found`。
- GA 候选回归与契约收尾（p37）：复跑 p32–p36 告警生命周期门禁
  （`go build`/`go vet`/`go test` 与 `make alert-lifecycle-e2e`）；修正 OpenAPI 与实现偏差：
  agent 受保护端点显式声明 `X-CW-Agent`（`agentHeader`）安全方案，
  `GET /v1/admin/audit` 的 `since`/`until` 不再错误声明 `format: date-time`，
  agent `grants`、order `names`、certificate/bundle `names` 空结果统一返回 `[]` 而非 `null`，
  并补充 `AgentReport.reload_status` 枚举；新增契约测试与
  [`docs/acceptance/p37-ga-polish.md`](docs/acceptance/p37-ga-polish.md) 验收记录。
  本轮 GA 门禁复检覆盖 `go build`/`go vet`/`go test` 与 `make alert-lifecycle-e2e`，
  结果见同一验收报告。
- post-GA 安全与 lint 收尾（p36）：新增 `make lint`（staticcheck v0.8.2）与
  `make security-scan`（gosec v2.30.0 + govulncheck v1.11.0），两者与告警生命周期、
  文档一致性一起并入 `make ga-acceptance` 和 CI。修复 staticcheck 发现的未使用包装函数、
  nil context、弃用 API 与可简化分支；修复 gosec 的 TLS 会话恢复校验绕过风险和整数转换，
  其余经复核的文件/命令/随机数调用均加上带规则 ID 与理由的 `#nosec` 抑制。验收记录见
  [`docs/acceptance/p36-post-ga-hardening.md`](docs/acceptance/p36-post-ga-hardening.md)。
- GA 发布说明（p35）：新增 [`docs/RELEASE-NOTES-GA.md`](docs/RELEASE-NOTES-GA.md)，
  汇总 GA 亮点、升级/回滚注意事项、p29–p34 变更索引、已知限制与验收命令，
  并为告警生命周期 ack / silence / recovery 提供可复制的值班用法示例；README、
  `docs/RELEASE.md` 与 `RELEASE-CHECKLIST.md` 已加入口。
- GA 候选（p33）验收收尾：新增 `internal/alerts/e2e_test.go`，用真实 SQLite、通知模板和
  HTTP webhook 覆盖 firing → 去重 → ack → 升级 → 静默 → 恢复 → 续期恢复 → 重复/清理；
  新增 `make alert-lifecycle-e2e`、`make docs-consistency` 并接入 `make ga-acceptance` 与 CI。
  `RELEASE-CHECKLIST.md` 增加告警生命周期、OpenAPI/文档一致性与
  [`docs/acceptance/p33-ga-rc.md`](docs/acceptance/p33-ga-rc.md) 验收报告要求。
- 文档一致性复核：`docs/RELEASE.md`/`docs/QUICKSTART.md` 的数据库 schema 更新为 v2，
  `docs/alerting.md` 明确跨档位只静默关闭旧档位、不发恢复通知；新增
  `deploy/tests/ga_rc_contract_test.go` 锁定门禁接线、e2e 覆盖、验收报告与 schema 文档。
- 告警恢复闭环：新增 `alerts.Lifecycle` 与 SQLite `alert_state`/`alert_silences`（schema v2），
  实现告警确认（ack）、静默（silence）、离开到期窗口/续期成功后的恢复通知
  （`certificate.recovered`/`renewal.recovered`；跨档位只静默关闭旧档位）、去重、重复提醒、
  通知预算节流与 resolved 记录保留；
  状态持久化后重启仍有效。新增 `warden-server alerts list|ack|silence|silences|unsilence|resolve`，
  可直接操作运行中 `serve` 的告警队列。配置新增 `repeat_interval`、`throttle_interval`、
  `max_per_interval`、`retention`、`title_template`、`message_template`。
- Webhook 渠道扩展：`alerts.webhooks[]` 支持多个接收端、按事件过滤，以及 `json`/`slack`/
  `discord`/`teams`/`ntfy`/`pagerduty` payload 格式；保留 `webhook_url`/`headers` 单渠道兼容配置
  （二者互斥）。多 Webhook 与 SMTP 统一经 `Fanout` 扇出，单渠道失败不影响其他渠道。
- 配置加载阶段编译通知模板并校验 webhook 名称/URL/格式；`serve` 在续期 tick 中调用
  `ReconcileExpiry`/`ResolveRenewal`/`Tick` 完成恢复、重复与清理，`docs/alerting.md`、
  `docs/CLI.md` 与 `deploy/examples/server.yaml` 同步更新。
- 新增 [`docs/openapi.yaml`](docs/openapi.yaml)（OpenAPI 3.1）记录 agent API 与本地 admin
  Unix socket 的全部路由、鉴权要求、请求/响应 schema 和错误码；`internal/api` 的路由改为
  显式注册表，`TestOpenAPIRouteContract` 会校验路由与契约双向一致（新增/删除 handler 必须
  同步更新文档，agent 路由必须声明 `agentBearer`，路径参数必须在 spec 中声明），
  `TestOpenAPIOperationIDsAreUnique` 防止 `operationId` 重复。

- 新增 `deploy/pre-release-check.sh` 与 `make pre-release-check`：在源码仓库内快速检查
  `VERSION`/`CHANGELOG.md` 一致性、必需发布资产、脚本可执行与语法、工作树清洁、被跟踪的
  密钥/渲染配置、版本化构建，以及 `gofmt`/`go vet`/`go test`；支持 `--allow-dirty`、
  `--skip-tests` 和 `--json`，不需要 root 或公网 ACME。
- 新增 `deploy/verify-release.sh` 与 `make release-verify`：在发布目录上校验 `SHA256SUMS`、
  顶层/包内 `MANIFEST.json`、归档路径安全、包内 `VERSION`/`CHANGELOG.md`/必需资产、可执行位、
  敏感文件，并在宿主架构上执行两个二进制的 `version`；支持 `--targets`、`--require-source`、
  `--allow-dirty`、`--skip-binaries` 和 `--json`。GitHub Release 与 CI 构建后统一走该门禁。
- 新增 `warden-server check` 只读巡检命令：直接读取 SQLite，输出数据库完整性、证书到期
  分级、续期失败/超期、agent 失联与磁盘余量的健康报告，支持 `--json` 和可调阈值；
  [FAIL] 退出非零、[WARN] 仅提示，不需要 master key 或运行中的 `serve`。新增
  `--rules-file`，可复用 `alerts.rules_file` 的到期分级（最宽非 critical 档作为 WARN、
  最宽 critical 档作为 FAIL），让巡检与 webhook 告警使用同一套可配置阈值。
- 演练脚本幂等化：`deploy/drill.sh`、`deploy/rotation-drill.sh`、`deploy/recovery-drill.sh`
  每次在 `--stage`/`--work-dir` 下创建新的 `run-<UTC>`（恢复演练为
  `seed-<UTC>`/`restored-<UTC>`）子目录，同一目录重跑不会复用上一次的 data/worker 状态；
  `RUNBOOK.md` 补充幂等约定。
- Prometheus 规则补充续期异常覆盖：`CertwardenRenewalStalled`（临期证书但 24h 无续期
  尝试）和 `CertwardenRenewalStorm`（尝试量相对活跃证书数异常放大），与到期/失败规则
  共享三级升级链；[`docs/MONITORING.md`](docs/MONITORING.md)、
  [`docs/alerting.md`](docs/alerting.md)、[`docs/RUNBOOK.md`](docs/RUNBOOK.md) 与
  [`docs/CLI.md`](docs/CLI.md) 同步更新巡检与告警对照。
- admin API 现在把成功的 agent/order/certificate 写操作追加到 SQLite `audit_log`
  （actor、action、target、detail、request id），新增 `GET /v1/admin/audit` 与
  `warden-server audit`（支持时间窗口、动作/actor/target 过滤和 `--json`）。
- 容量监控与运维入口：`serve` 每分钟从 SQLite 刷新 `certwarden_certificates_total{status}`，
  续期调度器每次扫描后更新 `certwarden_scheduler_tick_seconds`；新增
  `CertwardenCertificateInventoryLarge`（50k）、`CertwardenCertificateInventoryShard`（100k）
  和 `CertwardenSchedulerTickSlow`（>30s）三条 `scenario=capacity` 告警。
- [`docs/RUNBOOK.md`](docs/RUNBOOK.md) 新增“容量与规模”章节：p20 容量基线、巡检查询、
  升级/扩容前检查单、分片路径和基准复测命令；[`docs/benchmarks.md`](docs/benchmarks.md)、
  [`docs/DEPLOY.md`](docs/DEPLOY.md)、[`docs/FAQ.md`](docs/FAQ.md) 与告警文档同步交叉链接。
- p22 性能基准新增 `BenchmarkConcurrentIssuance100`（100 并发签发）与
  `BenchmarkBatchRenewal100`（100 张批量续期），并新增 `make bench-issue`；实测的
  耗时、吞吐与内存占用写入 [`docs/benchmarks.md`](docs/benchmarks.md)。
- 续期调度调优：`ProcessDue` 改为默认 8 并发的受控 worker pool，新增
  `renewal.concurrency`（1–64）；`certrepo` 并行写入版本文件、常规续期跳过重复
  `certs` 根目录同步。p23 基准 100 张批量续期从 5.31 s 降到 0.86–0.93 s，100 并发签发
  从 288 ms 降到 168–219 ms，对比与复测方法见 [`docs/benchmarks.md`](docs/benchmarks.md)。
- p26 规模压测新增 `BenchmarkBatchRenewalHighConcurrency`（`renewal.concurrency`
  8/16/32/64）、`BenchmarkRenewalStorm`（500/1000 张续期风暴）和
  `BenchmarkRotationStorm`（200/500/1000 张、3-CA 轮换风暴），并新增 `make bench-storm`；
  实测吞吐、尾延迟与调优边界写入 [`docs/benchmarks.md`](docs/benchmarks.md)。
- p26 并发轮换规模再扩展：新增 `BenchmarkMultiCARotationConcurrent`（1/3/5/8 个 CA）
  与 `BenchmarkMultiCertRotationScale`（250/1000/2000 张证书），并新增
  `make bench-multica`。单 CA 与 8-CA 在无停顿轮次都约 176–238 rotations/s，说明
  CA 池大小不提升吞吐，SQLite 与共享盘 fsync 才是瓶颈；2000 张批次会放大秒级尾延迟，
  建议单批控制在 1000 张以内。数据见 [`docs/benchmarks.md`](docs/benchmarks.md)。
- p29 多证书并发轮换三档：新增 `BenchmarkMultiCertRotationTiers`（3 个 CA、32 worker、
  100/500/1000 张证书）并纳入 `make bench-multica`；实测三档稳态吞吐约 196–210/s，
  聚合单张成本约 5.0–5.1 ms，说明批次大小不改变单实例吞吐上限，只放大整批耗时和
  fsync 停顿的尾部影响。数据与复现命令见 [`docs/benchmarks.md`](docs/benchmarks.md)。
- p33 告警生命周期 API 并发基准：新增 `BenchmarkAlertLifecycleSQLite`，用生产 SQLite
  `StateStore` 覆盖 create/ack/silence/resolve 在 50/500 并发下的 p50/p95 与吞吐，
  新增 `make bench-alerts` 并写入 [`docs/benchmarks.md`](docs/benchmarks.md) 的 P33 段；
  50 并发 p50 为 2.9–6.9 ms，500 并发吞吐稳定在 1.7k–3.7k ops/s，尾部由共享盘
  WAL 停顿主导。这是该 API 的首个基线。
- p36 告警生命周期基准复跑：在 `origin/main` @ `a3ce9f1` 以同口径复跑 50/500 并发，
  500 并发 create/ack/silence 的 p50 中位为 153/186/58 ms、吞吐 2.35k/1.98k/4.97k ops/s，
  与 P33 基线的差异落在共享盘噪声与改善之间，尾部仍有 1.8–3.9 s p95 尖峰；对比与
  口径见 [`docs/benchmarks.md`](docs/benchmarks.md) 的 P36 段。
- p38 告警生命周期基准复跑：在 `origin/main` @ `2b44807` 以 `-count=5` 复跑 50/500
  并发，50 并发 p50 为 0.85–5.44 ms、500 并发 p50 为 58.6–193.1 ms；与 P36 相比
  所有子项的 p50/吞吐中位均未出现 >10% 回归，500 并发吞吐为 1.8k–4.8k ops/s，
  尾部仍由共享盘 fsync 停顿主导。对比、tmpfs 控制组与受争用轮次的判读见
  [`docs/benchmarks.md`](docs/benchmarks.md) 的 P38 段。
- 演练常态化：新增 `deploy/ops-drill.sh` 与 `make ops-drill`，一条命令串起告警/轮换链路
  证据（`drill.result` 失败/成功、`alert-test` 全 preset 与 12 条并发风暴）、并行轮换风暴
  和 `BenchmarkRotationStorm` smoke，默认产出 `dist/ops-drill-<UTC>/` JSON/Markdown 报告；
  `alert-scenarios.sh` 支持复用预构建二进制，SOP 见 [`docs/RUNBOOK.md`](docs/RUNBOOK.md) §6.7。
- `serve` 接入真实 ACME：配置 `acme.cas` 后启动时注册账户、运行订单 worker 与续期调度，
  自动处理签发、版本化入库、失败重试和告警/trace 事件；未配置 `acme.cas` 时保持纯分发模式。
- 新增 SQLite 持久化 ACME 账户（私钥经 master key 加密，落盘为 `data/acme/accounts/*.key`）。
- 新增 DNS provider 实现：`exec`、Cloudflare、acme-dns，并保留 `manual`；HTTP-01 增加
  `http01_interface`/`http01_port` 配置，DNS-01 增加传播超时/间隔配置。
- admin socket 新增可用端点：`POST /v1/admin/orders`、`/orders/{id}/continue`、
  `/certificates/{id}/renew`、`/certificates/{id}/revoke`。
- 新增 `make pebble-integration` 与 `deploy/tests/pebble-integration.sh`：用本地 Pebble 容器
  验证真实 HTTP-01 签发、账户持久化、certrepo 入库和续期版本递增（需要 Docker）。
- `warden-server drill` 新增 `--renewals N`：每轮通过真实 renewal scheduler 强制续期，
  用于多轮证书轮换演练；`drill` 报告新增 `renewals` 字段。
- 新增 `deploy/rotation-drill.sh` 与 `make rotation-drill`：并行 worker 执行
  `issue -> rotate x N`，断言版本递增、加密私钥和续期计数，产出 JSON/Markdown 报告。
- 轮换演练增加到期模拟证据：`drill` 先断言模拟时间已越过续期窗口再轮换，并以模拟时间延长
  `NotAfter`；报告新增 `simulated_at`、`renewed_due_at`、`renew_before_hours`，
  `rotation-drill` 汇总新增 `expiry_simulated` 与逐 worker 到期时间。
- 新增 [`docs/drill.md`](docs/drill.md)：生命周期 drill、并行轮换、到期模拟、报告字段与排障。
- 告警规则接入 tracekit：证书到期档位（`alert.certificate.expiring`）、续期失败
  （`alert.renewal.failed`）和 drill 终态（`drill.result`）写入 NDJSON；未配置 webhook/SMTP
  时仍产生事件，便于日志平台和事故复盘。
- 迭代 [`docs/alerting.md`](docs/alerting.md)：新增 tracekit 事件契约、字段优先级、查询示例和
  排障；[`docs/MONITORING.md`](docs/MONITORING.md) 补充 tracekit 作为第三条告警通道。
- 新增 `deploy/monitoring/` 参考监控栈：Prometheus 抓取/规则接线、按 `tier` 路由的
  Alertmanager 配置、blackbox exporter、compose 文件与可独立运行的 webhook receiver。
- 新增 `deploy/tests/monitoring-integration.sh` 与 `make monitoring-integration`：
  配置契约、info/warning/critical 真实投递、Alertmanager webhook v4 payload 校验。
- 新增 `deploy/verify-deployment.sh` 与 `make verify-deployment`：隔离安装后启动 `serve`，
  验证健康/就绪/指标/admin API、agent 注册与拉取、告警投递与优雅退出，并生成报告。
- 新增 `make ga-acceptance` 与 `docs/GA-ITERATION.md`，串联轮换、监控与部署三项 GA 门禁。
- 新增 [`docs/REAL-ACME-SMOKE.md`](docs/REAL-ACME-SMOKE.md)：真实 staging ACME 冒烟的配置、
  订单/证据采集、通过标准，以及按错误信息索引的失败排查表。

### Changed

- 发布索引与审计归档文档对账（p59-par-release-audit）：恢复 p58-par-release-status 合并时
  覆盖丢失的 p58-audit-retention CHANGELOG 条目；将 p58 管理审计归档导出/保留清理补入
  `docs/RELEASE-NOTES-GA.md` 的覆盖范围、验收链接、发布亮点、变更摘要、已知限制与验收
  叙述，并在 `RELEASE-CHECKLIST.md` 补齐验收项与已知限制口径；`docs/DEPLOY.md` §6.4 新增
  审计归档/清理操作与明文归档保护说明，`README.md` 补充运维示例。新增发布索引契约测试，
  要求全部 `docs/acceptance/*.md` 都被 CHANGELOG 引用，并锁定 p58 审计归档与发布说明、
  清单、部署文档的一致性。本项不改生产行为；验收记录见
  [`docs/acceptance/p59-par-release-audit.md`](docs/acceptance/p59-par-release-audit.md)。
- 发布索引与管理面控制平面文档对账（p60-par-release-index）：恢复 p59-admin-control-plane
  合并时覆盖丢失的 CHANGELOG 条目；将 p59 管理面控制平面（provider/domain upsert、
  AES-GCM 凭据、在线备份与数据校验、`backup_dir`、启动注册）补入 `docs/RELEASE-NOTES-GA.md`
  的覆盖范围、验收链接、发布亮点、变更摘要、已知限制与验证叙述，并在 `RELEASE-CHECKLIST.md`
  补齐验收项；新增发布索引契约测试。不改生产行为。验收记录见
  [`docs/acceptance/p60-par-release-index.md`](docs/acceptance/p60-par-release-index.md)。
- 运维告警阈值对账与基准刷新（p61-par-ops）：新增
  [`docs/alert-thresholds.md`](docs/alert-thresholds.md) 单页矩阵，统一记录 webhook/SMTP、
  `check --rules-file`、Prometheus 规则与 Alertmanager 路由的阈值、等级、抑制和升级时限；
  新增 `deploy/tests/alert-thresholds.sh`、`make alert-threshold-drill` 与
  `TestP61AlertThresholdDrill`，用 30/14/7/3/1d 边界证书验证默认 14/3、规则推导 30/7、
  显式覆盖、非法阈值拒绝和 `alert-test --dry-run` 契约；在 `docs/benchmarks.md` 记录
  2026-12-19 基于 `b3d4fa6` 的签发/续期、告警生命周期、到期对账与 agent 遥测基准复跑。
  不改生产行为。验收记录见
  [`docs/acceptance/p61-par-ops.md`](docs/acceptance/p61-par-ops.md)。
- 发布预检演练与验收索引补齐（p62-par-ops）：新增 `deploy/tests/release-preflight.sh` 与
  `make release-preflight`，串联版本/`CHANGELOG.md`/`docs/openapi.yaml`/release notes 一致性、
  全部 `docs/acceptance/*.md` 在 CHANGELOG 与 `RELEASE-CHECKLIST.md` 的索引检查、必需发布
  资产、`deploy/pre-release-check.sh --skip-tests --allow-dirty --json`、`make alert-threshold-drill`
  与 `make docs-consistency`，并输出 `release-preflight.json`/`.md` 报告；补齐
  `RELEASE-CHECKLIST.md` 中 `make alert-threshold-drill`、`make release-preflight` 及 p60/p61
  与历史验收归档索引；在 `docs/benchmarks.md` 记录 2026-12-19 基于 `2ce96c0` 的基准复跑。
  不改生产行为。验收记录见
  [`docs/acceptance/p62-par-ops.md`](docs/acceptance/p62-par-ops.md)。
- 告警升级 CLI 演练与基准刷新（p64-par-ops）：新增可执行 `deploy/tests/alert-escalation-drill.sh` 与
  `make alert-escalation-drill`，在隔离 SQLite 数据目录中预置 firing 告警，使用真实
  `warden-server alerts` 验证 `list` 的转义 key 输出、按证书 `alerts ack`、
  `silence`/`silences`/`unsilence`、按 escaped key 精确 `resolve`，以及空过滤器/缺失记录/
  非法状态的非零拒绝，并输出 JSON/Markdown 报告；新增 `TestP64AlertEscalationDrillContract` /
  `TestP64AlertEscalationDrillRuns`；将演练接入 README、`docs/RELEASE.md`、
  `deploy/README.md`、`docs/RUNBOOK.md`、`docs/runbook-alert-escalation.md`、`docs/MONITORING.md`
  与 `RELEASE-CHECKLIST.md`；补记 `docs/acceptance/p63-next.md` 的发布清单索引；刷新
  2026-12-19 基于 `87d9592` 的基准数据到 `docs/benchmarks.md`。
  验收记录见 [`docs/acceptance/p64-par-ops.md`](docs/acceptance/p64-par-ops.md)。
- 升级回滚演练与基准刷新（p63-par-ops）：新增可执行 `deploy/tests/rollback-drill.sh` 与
  `make rollback-drill`，在隔离 `CERTWARDEN_ROOT` 中构建并安装 v1 → 升级 v2（断言
  `pre-upgrade-*.tar.gz` 备份、版本指针与 `doctor`）→ 回滚 v1 → 注入失败二进制验证升级自动
  回滚 v1 → `rollback --to v2` 显式切换 → 校验 `doctor`、数据目录 `verify` 与 master key
  不变，并输出 JSON/Markdown 报告；新增 `TestP63RollbackDrillContract` /
  `TestP63RollbackDrillRuns`；将 `make rollback-drill` 纳入 `RELEASE-CHECKLIST.md` 并在
  README/RELEASE 文档记录；补记 `docs/acceptance/p61-next.md` 的发布清单索引；修复
  `TestP61AlertThresholdDrill` 依赖真实时钟导致跨整点后边界桶漂移的问题（`checkNow` 测试
  时钟注入），不改变生产默认行为；在 `docs/benchmarks.md` 记录 2026-12-19 基于 `5c91cfb`
  的基准复跑。验收记录见
  [`docs/acceptance/p63-par-ops.md`](docs/acceptance/p63-par-ops.md)。
- 发布与运维文档状态对账（p58-par-release-status）：移除 `README.md`、`docs/DEPLOY.md`、
  `docs/MONITORING.md` 与 `docs/RELEASE.md` 中“dashboard 发布待接线”“订单/DNS 指标尚未
  由生产产生”等过期表述；`docs/RELEASE-NOTES-GA.md` 覆盖范围、验收链接与变更摘要补齐
  到 p57，`RELEASE-CHECKLIST.md` 补齐 p52–p57 报告项，并补记此前遗漏的 p52-contract、
  p56-ops-iter、p57-rfc2136-dns CHANGELOG 条目。新增发布状态契约测试防止过期口径回归；
  不改生产行为。验收记录见
  [`docs/acceptance/p58-par-release-status.md`](docs/acceptance/p58-par-release-status.md)。
- 发布回归与迭代记录核对（p51-release-iter）：在 `origin/main` @ `663e117` 上复跑
  `gofmt -l .`、`go build ./...`、`go vet ./...`、`go test ./... -count=1` 与
  `make docs-consistency`，全部通过；定向复核 p50 遥测接线契约与看板发布值域，
  `internal/dashboard/runner.go` 只发出 `ok`/`error`，规则与运维文档只选择
  `result="error"`。核对 `[Unreleased]` 中 p48-next 至 p50 的迭代条目与验收链接，无遗漏。
  本项不改生产行为；验收记录见 `docs/acceptance/p51-release-iter.md`。
- 构建基线升级到 Go 1.26（`go 1.26.0` / `toolchain go1.26.12`），同步升级
  `golang.org/x/net`、`golang.org/x/crypto`、`golang.org/x/text`、`golang.org/x/sys`
  与 `go-jose` 以清除 govulncheck 报告的标准库/依赖漏洞；`make security-scan` 现在要求
  0 个可达漏洞。
- 发布产物补齐 OpenAPI 契约：`deploy/release.sh` 现在复制 `docs/` 下所有文件（含
  `docs/openapi.yaml`），`deploy/verify-release.sh` 校验包内 `info.version` 与 `VERSION`
  一致；`deploy/pre-release-check.sh` 新增源码侧 `openapi-version` 检查，
  `TestOpenAPIVersionMatchesProductVersion` 在 `go test` 时锁定二者。
- 运维演练文档复审：`RUNBOOK.md` §6.7 修正 `--skip-*` 的 `skipped` 判据、失败/成功
  work dir 保留语义和 quick 耗时说明，补充告警阈值与 L1/L2/L3 升级路径；
  `alerting.md`、`MONITORING.md`、`deploy/README.md`、`drill.md` 同步阈值、路由与升级
  入口，并由 `TestOpsDrillDocsCoverThresholdsAndEscalation` 锁定。
- 修复 `deploy/release.sh` 在 linked worktree 中把 `.git` 当作目录判断的问题：worktree 的
  `.git` 是文件，旧逻辑会漏检脏工作树并可能从脏树生成源码归档；现在统一用
  `git rev-parse --git-dir` 判断，`deploy/verify-release.sh` 也会拒绝 `dirty=true` 的发布目录
  （本地验证需显式 `--allow-dirty`）。
- 发布审计迭代：README 补齐 p25/p26 的基准与告警/轮换/部署门禁，`docs/RELEASE.md` 增加
  升级前检查、server → canary agent → 全量 agent 的升级顺序、agent 回滚与二进制/数据恢复
  回滚决策；`RELEASE-CHECKLIST.md`、`docs/RUNBOOK.md`、`deploy/README.md` 同步新门禁和
  `renewal.concurrency` 容量建议；修正 README/DEPLOY 中“开启 dashboard 即生成静态页”的过时描述。
- p25 并发/轮换规模迭代：复跑并发续期、100 并发签发/批量续期、多 CA 轮换与
  校验基准，更新 [`docs/benchmarks.md`](docs/benchmarks.md)：修正仍是 v1.0.0 数字的
  并发续期表（p23 后同 worker 吞吐约 1.9–2.1×），新增 `BenchmarkBatchRenewalScale`
  覆盖 1/4/8/16/32 路 `ProcessDue`，并记录本轮 fsync P95 522 ms 造成的签发/轮换
  离群值。与 p20/p22/p23 相比无吞吐回归，100 张批量续期仍约 0.94 s。
- p25 规模基准低延迟盘复跑：同一 `origin/main` 上以 fsync 中位 7.47 ms、P95 7.70 ms
  复跑，多 CA 轮换保持 26–35 ms/张、100 张批量续期 0.78 s、100 并发签发 164 ms；
  校验路径 103–147 µs/张（宿主负载敏感，`GOMAXPROCS=4` 对照回到
  82.8/81.2/112.2 µs）。与上一条的高延迟盘结果互为对照，均未发现 p20/p22/p23
  吞吐回退。
- [`docs/RUNBOOK.md`](docs/RUNBOOK.md) 新增 §6.5“告警/轮换链路失效”演练：覆盖
  `drill.result` 失败/成功终态、CA 池降级、webhook 断连与恢复判据；[`docs/alerting.md`](docs/alerting.md)
  与 [`docs/drill.md`](docs/drill.md) 增加交叉链接。
- 发布文档审计：同步 p23 落盘调优后的常规续期同步次数（7 次）、示例配置/quickstart 与
  当前 CLI 输出，并清理“ACME 未接线”等已过时描述；示例配置与 5 分钟流程已按文档级复跑。
- 监控契约扩展到 `certwarden_scheduler_tick_seconds`；`deploy/prometheus/README.md` 标注
  `certwarden_certificates_total` 已由 `serve` 自动刷新，并补充容量告警清单与处置链接。
- 修正监控 compose/prometheus 样例的监听地址说明：容器内抓取要求 certwarden 监听可达地址
  （如 `0.0.0.0:8443`），只绑定 `127.0.0.1` 时 `host.docker.internal` 无法访问。
- 示例配置与 DEPLOY/QUICKSTART/RUNBOOK/CLI 文档同步真实 ACME、HTTP-01 与 DNS provider 用法。
- CI 增加轮换演练、监控接入、部署验证步骤，并上传轮换/部署报告 artifact。
- 清理误提交的 `deploy/tests/out/` 测试产物，并将该目录与 `deploy/monitoring/received/`
  加入 `.gitignore`。
- `deploy/README.md`、`README.md`、`docs/MONITORING.md`、`docs/QUICKSTART.md` 同步新门禁与监控栈。
- `README.md`、`docs/QUICKSTART.md`、`docs/FAQ.md`、`docs/CLI.md` 补充最小 server/agent 配置、
  `migrate`/`backup` 示例，以及配置加载、端口占用、agent 注册/授权的排障章节。
- README 新增“启用真实 ACME 签发”示例（staging CA、HTTP-01、订单请求），FAQ/CLI/RUNBOOK
  更新“ACME 未接线”的旧说法并补充订单、DNS-01、HTTP-01 排障入口。
- README/QUICKSTART/CLI/DEPLOY/RELEASE-CHECKLIST 链接真实 ACME 冒烟页；QUICKSTART 的 `drill`
  续期输出、模拟时钟说明和 `verify` 剩余天数示例同步当前 CLI；FAQ 平台支持改为
  Linux server + Linux/Windows/Android agent，并链接 `PLATFORMS.md`。

### Fixed

- OpenAPI 响应枚举与快照复核（p52-contract）：`openAPIEnums` 改为从 Go 常量派生，
  新增 `TestOpenAPIResponseEnumCoverage` 遍历响应枚举；补齐 `AgentCertStatus.reload_status`
  的 `ok|failed|skipped|pending` 枚举并更新契约快照。验收记录见
  [`docs/acceptance/p52-contract.md`](docs/acceptance/p52-contract.md)。
- 修复 p51 security-audit 合并产生的重复声明与测试冲突（p52-ops-iter）：
  `internal/certutil/certutil.go` 同时保留两套常量与两个 `ValidateLeaf`，
  `internal/acme`、`internal/certrepo`、`internal/agent` 也重复调用
  `ValidateLeaf`/`ValidateLeafProfile`，导致 `go build ./...` 与测试编译失败。现已收敛为
  单一常量集与 `ValidateLeaf(leaf, now, skew)`（含 profile、SAN、序列号、有效期与密钥
  强度校验），保留 `ValidateLeafProfile`/`ValidateValidity`；`ParseLeaf` 恢复单证书严格
  语义，`MatchNames` 改回逐元素比较并拒绝非 DNS SAN；同步修复 `orders` 错误链（`%v` 改
  `%w`）与重复测试函数名。全量门禁与 `make ops-regression` 复跑通过；验收记录见
  [`docs/acceptance/p52-ops-iter.md`](docs/acceptance/p52-ops-iter.md)。
- 看板发布告警选择永不命中的 `failed` 结果（p50-telemetry-wiring）：
  `CertwardenDashboardPublishFailed` 与 `MONITORING.md`/`TELEMETRY.md` 曾写
  `result=~"error|failed"`，但 `internal/dashboard/runner.go` 只发出 `ok`/`error`；
  规则与文档已收敛为 `result="error"`，新增
  `TestDashboardPublishResultValuesMatchEmitter` 从真实调用点校验规则值域。同时澄清证书
  状态计数每次刷新覆盖全部已知 `status`/`state`（含零值），与到期/agent last-seen 的
  整族替换语义区分开；发布回归见
  [`docs/acceptance/p51-release-iter.md`](docs/acceptance/p51-release-iter.md)。
- P40 告警升级文档桌面走查拆分 webhook 与 Prometheus 阈值：不再用一张合并表把
  “单次续期失败”固定为 L2，也不再把 webhook 的 ≤7d L3 边界套到 Prometheus 的 <3d 规则上。
  `RUNBOOK.md` §5.1、`runbook-alert-escalation.md`、`alerting.md` §2.5 和 `MONITORING.md`
  §1.1 现在明确同一证书在 3–7d 区间可能 webhook 已 L3、Prometheus 仍 L2；新增文档契约测试。
- P40 修复续期失败告警的 7 天边界：`days_left` 改为与到期规则一致的向上取整，7d12h 仍为
  `error`（>7d），6d23h 才是 `critical`（≤7d）；新增边界回归测试，避免提前升级。
- P40 补齐演练脚本的幂等性：`drill.sh`/`rotation-drill.sh`/`recovery-drill.sh`/`ops-drill.sh`
  的 `run-<UTC>`/`seed-<UTC>` 目录名加入 PID，同一 UTC 秒内的并发或重试不再共享目录；
  `docs/drill.md`、`RUNBOOK.md`、`deploy/README.md` 与 `--help` 同步，新增契约测试锁定
  防碰撞规则。验收记录见 [`docs/acceptance/p40-ops-iter.md`](docs/acceptance/p40-ops-iter.md)。
- W43 验收走查修复 agent 注册的一次性 token 被提前消耗：`agent_name` 与 token 绑定的名称
  不一致时，服务端现在在消费 token 的同一事务内校验并返回 `ErrEnrollNameMismatch`，token
  保持可用；改对名称后可用同一 token 重新注册。新增 store 与 HTTP 集成回归测试，验收记录见
  [`docs/acceptance/w43-next-iter.md`](docs/acceptance/w43-next-iter.md)。
- W43 验收走查修复 `distribution.encrypt_bundles` 的静默无效配置：该字段此前既不影响
  bundle（私钥始终密封），也不触发 DESIGN 声称的 dev warning/生产拒绝。现在省略等同 `true`，
  显式 `false` 会被配置校验直接拒绝并给出修复提示，同时删除未使用的
  `distribution.Options.EncryptBundles`；DESIGN/DEPLOY/示例配置同步说明。
- W43 验收走查加固 agent 文件权限：`files.key_mode` 现在必须 owner-only（`0600` 或更严格），
  `files.cert_mode` 禁止 group/other 可写，`warden-agent doctor` 同时拒绝 group/other 可写的
  `output_dir`；新增配置与 doctor 回归测试，避免本机其他用户读取私钥或替换证书。
- 修复 `audit --json` 与 `GET /v1/admin/audit` 在无匹配记录时把 `entries` 返回为
  `null` 的问题（p34），现返回 `[]`，与 OpenAPI `AuditList.entries` 数组契约一致；新增空结果
  回归测试和[管理员审计产品验收报告](docs/ACCEPTANCE-AUDIT.md)。
- P32 发布迭代收敛 OpenAPI 响应契约：`POST /v1/admin/orders`、`/orders/{id}/continue` 和
  `/certificates/{id}/renew` 的 handler 把所有服务错误映射为 `400`/`409`，不会经过
  `writeServiceError`，因此删除文档和 `TestOpenAPIResponseContract` 中不可达的 `500`，
  让发布契约与真实状态码集合一致。
- P32 交叉核对告警场景文档：`MONITORING.md` 不再声称 `renewal.failed` 是“当前生产唯一会发”
  的事件类型（到期调度同样会发 `certificate.expiring`）；`TestAlertScenarioTablesStayInSync`
  新增 `alerting.md` 的事件类型与 `--list-scenarios` 自检入口校验，并对换行后的旧措辞做
  空白归一化检查，避免负向断言漏检。`deploy/README.md` 同步把 `--list-scenarios` 描述为
  全部 preset（含 RUNBOOK §6 的四类故障场景）。
- 修复 `p30-release-prep` 合入 `main` 时漏带的契约与监控改动（p31 回收）：恢复
  `internal/api/openapi_test.go` 的 `openAPIResponse` 类型、`docs/openapi.yaml` 的
  `401/404/410/429/500` 响应声明，以及 `AgentAPI.Routes` 让中间件与 `/metrics`
  复用同一 registry。修复前 `go vet ./...` 因 `resp.Ref` 编译失败，
  `TestDefaultMetricsRegistryIsShared` 与 `TestOpenAPIResponseContract` 也会失败。
- 修正 `MONITORING.md` 的 `alert-test` 场景表：补回 `expiry` 行，并说明只有 `expiry`
  使用 `certificate.expiring`，其余 preset 仍是 `renewal.failed`；契约测试改为解析
  `alertScenarioOrder`，同时校验 RUNBOOK/MONITORING 的 severity 与 days_left 一致。
- OpenAPI 契约与 handler 实际行为对齐：`enroll` 改为声明真实会返回的 `401`（不再声明
  未实现的 `409`）；证书 bundle/report/renew-request 补齐 `410`（证书已吊销/过期），
  `renew-request` 补齐 `404` 与实际的 `429`（续期冷却/限流），并为可能返回的
  `500` 统一增加 `InternalError` 响应；`EnrollRequest` 只把 token 与两把公钥标为必填。
  新增 `TestOpenAPIResponseContract` 为每个端点锁定精确状态码集合。
- 修复 `AgentAPI.Routes` 在 `Metrics == nil` 时重复创建 registry 的问题：中间件与
  `/metrics` handler 现在共享同一个默认 registry，请求计数不会再写入无人读取的实例；
  新增 `TestDefaultMetricsRegistryIsShared` 回归覆盖。
- 修正 `RUNBOOK.md` §6.5 对 `make alert-scenarios` 成功输出的描述：脚本最后一行是
  `all alert-test scenarios passed`，不是 `PASS`；同时对齐 §6.7 的 quick 耗时和
  `--skip-*` 步骤状态。
- 到期告警投递失败时仍写入 `alert.certificate.expiring` trace 事件，仅跳过
  `expirySent` 标记以便下轮重试，与其他告警先写 trace、后投递的语义一致。
- `alert.renewal.failed` trace 事件复用 `alerts.min_interval` 的
  `type + certificate_id` 冷却窗口，避免续期重试风暴放大 trace 流量。
- `serve` 的 ACME 启动配置错误附带可执行 `hint:`；admin API 在未配置 `acme.cas` 时
  返回说明如何启用的错误，而不是只有 “not configured”。
- `warden-server doctor` 的磁盘阈值改为可配置：新增 `--disk-min-free`（默认 `512MiB`）
  与 `--disk-warn-free`（默认 `2GiB`），支持 `KiB/MiB/GiB/TiB`、`KB/MB/GB/TB`
  或裸字节数；小磁盘 CI 不再必须触发磁盘 FAIL。
- Doctor 系列测试不再依赖宿主磁盘余量与 `/tmp` 目录权限：测试显式 `chmod`
  临时目录，并通过 `doctorOptions` 注入磁盘阈值；仅默认阈值用例在磁盘不足时
  `t.Skip`，避免把环境问题当成代码回归。
- `docs/benchmarks.md` 更新为 v1.0.0 复测数据：Store 扫描、到期查询、单次落盘、
  并发续期与调度 Tick 全部换用 2026-12-12 的实测值，并记录 fsync 中位数/P95、
  首轮离群值与 P5 基线对比；README 文档表与 DEPLOY 容量建议新增入口。
- 新增 `make bench`：一条命令复现四组控制面基准，支持 `BENCH_COUNT` 与各组
  `benchtime` 覆盖；基准不进入 CI，避免共享磁盘抖动造成假失败。
- `warden-server doctor --config` 改为使用与 `serve` 相同的严格配置加载/校验器：未知字段、
  错误类型/时长、非法 ACME/DNS 组合会直接 `[FAIL]`，不再出现“doctor 通过但 serve 启动失败”；
  `[WARN]` 仅保留 `public_url`/`listen` 未显式设置和未配置 `webhook_url` 等建议项。
- `serve` 与 `warden-agent` 的配置加载错误补充可执行的 `hint:`（指向
  `deploy/examples/server.yaml` / `agent.yaml`），缺失配置文件不再显示重复的
  `open: open` 前缀。

### 计划中

- dashboard 静态页发布接线；ACME 订单与续期调度已接入 `serve`。
- 真实公网 ACME + DNS-01 的 staging 端到端验收（当前由本地 CA `drill` 覆盖同一代码路径）。

## [v1.0.0] - 2026-12-12

certwarden 1.0 正式发布：真实 agent 注册/分发链路、一键端到端验收、安装后验收、三级告警与可复现故障演练。

### Added

- 新增 `deploy/post-install-acceptance.sh` 与 `make post-install-acceptance`：在已安装环境执行版本/`doctor` 检查、
  本地 CA 签发 → 续期 → 备份 → 恢复 → 独立校验，并生成 JSON/Markdown 报告。
- 新增 `.github/workflows/release.yml`：`v*` tag 自动构建 linux/amd64 + linux/arm64 安装包、
  `SHA256SUMS`、`MANIFEST.json`，并从 `CHANGELOG.md` 提取 release notes 创建 GitHub Release。
- 新增 `deploy/tests/release_v1_contract_test.go`：锁定 `v1.0.0`、CHANGELOG、发布资产、安装后验收脚本与 CI 接线。
- `warden-server serve`：agent 注册/令牌刷新、按域名授权的证书列表、密封 bundle 拉取（ETag/304）、
  安装报告与续期请求 API；本地 admin Unix socket 支持创建/授权/吊销 agent；暴露 `/healthz`、`/readyz`、`/metrics`。
- `warden-agent enroll/run/once/sync/status/doctor`：Ed25519 CW1 请求签名、refresh token 轮换、
  X25519 密封私钥解封、digest/证书链/私钥匹配校验、原子版本安装与本地 hooks。
- 严格 YAML 配置加载与校验、文件型 token 签名 keyring、分发链路单元与集成测试。
- `docs/RUNBOOK.md` 新增“故障演练手册（可复现）”：CA 断连、磁盘满、时钟偏移、并发续期风暴，
  每项包含触发信号、隔离环境命令、预期日志/JSON/退出码和恢复验证步骤。
- `warden-server alert-test` 新增 `--scenario`（`renewal`、`ca-disconnect`、`disk-full`、
  `clock-skew`、`renewal-storm`）、`--list-scenarios`、`--repeat` 与 `--concurrency`；
  批量发送自动生成唯一证书/续期 ID，用于接收端去重和告警风暴演练。
- 新增 `deploy/tests/alert-scenarios.sh` 与 `make alert-scenarios`：验证全部场景 payload、真实本地投递、
  12 条并发风暴和不可达 webhook 失败路径，并接入 CI。
- `internal/acme` 新增 `TestLegoIssuerFailsWhenCAUnavailable`：真实 fake CA 断连后签发必须返回错误。

### Changed

- `VERSION` 从 `v1.0.0-rc.1` 提升为正式版 `v1.0.0`；`CHANGELOG.md` 增加 1.0 发布说明。
- `README.md`、`docs/RELEASE.md`、`RELEASE-CHECKLIST.md`、`docs/DEPLOY.md`、`docs/E2E-ACCEPTANCE.md`、
  `deploy/README.md` 更新为正式版版本号，并补充安装后验收与 tag/release 流程。
- CI 修复 Prometheus 规则步骤中重复的 YAML `run` 键，确保 `make prometheus-check` 与
  `make product-drill` 分别执行；新增安装后验收步骤并上传报告 artifact。
- `docs/MONITORING.md`、`docs/DEPLOY.md`、`docs/CLI.md`、`deploy/README.md` 同步 alert-test 场景矩阵、
  `make alert-scenarios` 和 RUNBOOK §6 演练链接。
- `deploy/tests/p8-acceptance.sh` 的告警验收说明同步场景 payload 与批量投递。
- Prometheus 告警规则为证书到期、续期失败、服务不可用三条主线补齐 L1/L2/L3 三级升级，
  新增 `CertwardenCertificateExpiringInfo`、`CertwardenRenewalFailureRecent`、
  `CertwardenServiceDegraded`，并为所有规则增加 `tier`/`scenario` 标签，供 Alertmanager
  路由和按主线聚合。
- `deploy/tests/alert-selftest.sh` 与 `make alert-selftest`：验证三级矩阵、指标/标签契约、
  runbook 链接、info/warning/critical webhook payload、三档真实本地投递和不可达 webhook
  失败路径；CI 接入该自测。
- `TestAlertTierMatrix` 契约测试锁定三级完整性、`tier` 与 `severity` 映射以及核心场景的
  `scenario` 标签，防止规则或文档漂移。


- `CertwardenCertificateExpiringSoon` 的 3–14 天窗口前增加 14–30 天 info 告警；
  `CertwardenRenewalFailure` 在 6 小时内失败达到 3 次时让位给 critical 告警，避免重复通知；
  服务不可用新增 5xx 1%–5% 的降级告警。
- `deploy/prometheus/README.md`、`docs/MONITORING.md` 增加三级告警矩阵、自测命令和
  基于 `tier` 的 Alertmanager 路由示例；`docs/DEPLOY.md`、`docs/RUNBOOK.md` 补充
  `make alert-selftest` 入口。

### Fixed

- 修复发布 CI 中 Prometheus 规则步骤重复 `run` 键导致规则校验被 `product-drill` 覆盖的问题。
- 修正文档中残留的 `v1.0.0-rc.1` 示例，统一为正式版 `v1.0.0`（历史 CHANGELOG 段除外）。

### Notes

- 本版本是 certwarden 的 **1.0 正式版**。服务端 `serve` 已提供 agent 注册/分发 API 与本地 admin
  Unix socket；agent 的 `enroll`/`run`/`once`/`sync`/`status`/`doctor` 已接通真实分发链路。
- 已知限制（v1.0.0 发布时点）：ACME 签发/续期调度与 dashboard 发布仍待接线；真实公网 ACME +
  DNS-01 需按 [`docs/DEPLOY.md` §7](docs/DEPLOY.md#7-端到端上线验收演练p8-检查单) 在 staging 用真实
  域名和凭据单独验收。本地 CA `drill` 与真实 ACME 走同一套存储、续期、备份、恢复、校验代码，但不应把
  本地演练结果冒充公网证书已签发。后续 `[Unreleased]` 已将 ACME 订单/续期调度接入 `serve`；
  dashboard 发布仍待接线。
- 发布资产（`linux/amd64`、`linux/arm64` 安装包、source archive、`SHA256SUMS`、`MANIFEST.json`）
  与 `post-install` / `e2e` 验收报告应一起归档。

## [v1.0.0-rc.1] - 2026-12-12

P10 1.0 候选冻结：发布工程、一键端到端验收、Prometheus 指标/告警最终校验，以及发布包在干净环境中的安装冒烟。

### Added

- 新增根目录 [`RELEASE-CHECKLIST.md`](RELEASE-CHECKLIST.md)：覆盖代码质量、CLI UX、功能验收、发布产物、
  安装/升级/回滚、文档、安全、可观测性与签字表，并要求记录命令输出或 CI 证据。
- 新增 `internal/cliui` 共享展示层：分组帮助、状态标签、颜色控制、进度行、可操作 `hint:` 与命令拼写建议。
- `warden-server` / `warden-agent` 新增 `help <command>`、`--version`/`-V`，以及 `-q/--quiet`、
  `--no-color`、`--color auto|always|never`；全局选项可放在命令前或命令后。
- 新增 `make cli-ux-smoke` 与 `deploy/tests/cli-ux-smoke.sh`，并在 CI 中执行；覆盖帮助、建议、退出码、
  错误提示、quiet、颜色和 JSON/stdout 分离。
- `warden-server drill` 支持实时步骤进度回调，长命令的进度写入 stderr。
- 新增 CLI UX 与发布清单契约测试（`cmd/*/ux_test.go`、`internal/cliui/*_test.go`、
  `deploy/tests/release_checklist_test.go`）。
- 新增 `deploy/e2e-acceptance.sh` 与 `make e2e-acceptance`：一条命令完成安装 → 签发 → 续期 → 备份 →
  恢复演练 → 独立校验，并生成 JSON/Markdown 验收报告。
- 新增 `deploy/tests/prometheus-verify.sh` 与 `make prometheus-verify`：先跑指标/规则契约测试，
  有 `promtool` 时再做规则语法校验，避免“没有 promtool 就静默跳过”。
- 新增 `deploy/tests/clean-install-smoke.sh` 与 `make clean-install-smoke`：从发布包解包，在 `env -i`
  干净环境、隔离 `CERTWARDEN_ROOT` 下完成安装、`doctor` 和版本校验，不依赖仓库源码。
- 新增 `docs/E2E-ACCEPTANCE.md`：说明一键验收用法、报告字段与通过标准。
- 新增 `deploy/tests/p10_contract_test.go`：锁定 1.0 候选版本、P10 脚本、Makefile/CI 接线和文档链接。

### Changed

- `VERSION` 冻结为 `v1.0.0-rc.1`；`CHANGELOG.md` 同步提升为 1.0 候选发布段。
- `make prometheus-check` 现在始终运行 `go test ./deploy/prometheus ./internal/telemetry ./internal/alerts`，
  仅在 `promtool` 存在时追加规则语法校验。
- `RELEASE-CHECKLIST.md`、`docs/RELEASE.md`、`README.md`、`deploy/README.md` 增加 P10 门禁
  （`e2e-acceptance`、`prometheus-verify`、`clean-install-smoke`）和 1.0 候选说明。
- CI 增加 Prometheus 校验、P10 端到端验收和干净环境安装冒烟步骤，并上传 E2E 报告 artifact。
- 命令输出明确区分 stdout（结果/JSON）与 stderr（进度/警告/错误/提示）；`--json` 的 stdout 保持单一 JSON。
- 错误信息统一为 `error: ...` + `hint: ...`；拼写错误命令给出 `did you mean ...?`，退出码保持 `0/1/2`。
- `doctor` 增加通过/警告/失败计数摘要；`verify`/`restore`/`restore-drill` 的警告和错误使用统一标签与颜色。
- `docs/CLI.md`、`docs/RELEASE.md`、`README.md` 补充输出约定、帮助入口、CLI UX 门禁和发布清单链接。

### Fixed

- 修正文档中残留的 `v0.8.0` 示例，统一为 1.0 候选版本。
- 修复 Prometheus 规则校验在缺少 `promtool` 时只打印“跳过”、缺少确定性断言的问题。
- 修复端到端验收需要手工拼接 `drill`、`backup`、`restore-drill`、`verify` 的问题，改为单命令可复现报告。

### Notes

- 本版本是 **1.0 候选（rc）**，不是最终 1.0。`serve` 与 agent 分发命令已接通真实链路；真实公网 ACME/DNS
  仍需在 staging 用真实域名和凭据完成一次验收，完成后才能冻结 `v1.0.0`。
- 本地 CA `drill` 与真实公网 ACME 走同一套存储、续期、备份、恢复、校验代码；rc 验收报告会明确区分
  本地 CA 证据与真实 ACME 待办，不会把本地结果冒充公网证书已签发。
- 发布包、`SHA256SUMS`、`MANIFEST.json` 和 E2E 报告应一起归档，便于复核 1.0 候选。

## [v0.8.0] - 2026-12-12

P8 发布就绪：统一版本号、版本化发布包、CHANGELOG、新手上线验收检查单与阶段验收测试。

### Added

- 根目录 `VERSION` 作为唯一版本来源；`Makefile`、`deploy/release.sh`、CI 与文档统一读取。
- `CHANGELOG.md`，并纳入发布包与发布检查清单。
- `docs/DEPLOY.md` 新增“端到端上线验收演练（P8 检查单）”：安装 → ACME 申请 → 加密存储 →
  续期轮换 → 告警 → 升级/回滚，逐步给出命令、预期输出和记录表，区分本地 CA 演练与真实 ACME/DNS 验收。
- `deploy/tests/p8-acceptance.sh` 与 `make p8-acceptance`：构建版本校验、全链路 `drill`、
  `alert-test` 告警投递、发布包校验和 staging 安装自检。
- `deploy/tests/release_contract_test.go`：锁定 `VERSION`、`CHANGELOG.md`、发布脚本、Makefile、
  部署检查单与 README 之间的一致性，随 `go test ./...` 执行。

### Changed

- `make release` 不显式传 `VERSION` 时使用 `VERSION` 文件，而不是 `git describe` 的提交哈希。
- `deploy/release.sh` 的默认版本优先取 `VERSION` 文件，仍可用 `--version` 覆盖。
- 发布包新增 `CHANGELOG.md` 与 `VERSION` 文件；`MANIFEST.json` 继续记录版本、提交、目标平台和校验和。
- `.github/workflows/ci.yml` 增加 P8 验收步骤；发布包构建显式使用 `VERSION` 文件。
- `README.md`、`docs/RELEASE.md`、`docs/DEPLOY.md` 的版本示例统一指向 `VERSION` 与 `CHANGELOG.md`。

### Fixed

- 避免“文档写 v1.2.3、二进制打印提交哈希、发布脚本再用另一个版本”的版本漂移。
- 发布检查清单补充 CHANGELOG 与验收记录要求，防止发布包缺少变更说明。

### Notes

- 本版本仍是 pre-1.0：`serve`、agent 业务命令为骨架；其余运维命令（`migrate`、`backup`、
  `restore`、`restore-drill`、`verify`、`doctor`、`drill`、`alert-test`、`version`、`help`）已实现。
- 本地 CA `drill` 与真实公网 ACME 走同一套存储、续期、备份、恢复、校验代码；真实 ACME/DNS
  仍需在 staging 用真实域名和凭据完成一次验收，并在检查单中单独记录。

## 更早的里程碑

以下内容在 P1–P7 阶段陆续合入，未单独打 tag；在此汇总便于追溯：

- 设计评审、Go 骨架与 ACME 库选型。
- ACME 客户端（DNS-01 优先、多 CA 配置）与证书仓库（版本化、私钥不出库、SQLite）。
- 分发 API（token 鉴权、按域名授权、agent 拉取协议）与节点 agent 骨架。
- 到期看板、Prometheus 指标与告警规则。
- 安装器 `deploy/install.sh`（版本目录、符号链接、升级/回滚、doctor）。
- 备份/恢复/恢复演练与 `deploy/recovery-drill.sh`。
- 全链路 `warden-server drill`（本地 CA 签发 → 续期 → 备份 → 恢复 → 校验）。
- 监控/告警场景测试、`docs/MONITORING.md`、`docs/RUNBOOK.md`、`docs/CLI.md`。
- P7 重构：抽取 `certutil` 共享校验并统一 store 错误分类。

[Unreleased]: https://github.com/medivhc/certwarden/compare/v1.0.0...HEAD
[v1.0.0]: https://github.com/medivhc/certwarden/releases/tag/v1.0.0
[v1.0.0-rc.1]: https://github.com/medivhc/certwarden/releases/tag/v1.0.0-rc.1
[v0.8.0]: https://github.com/medivhc/certwarden/releases/tag/v0.8.0
