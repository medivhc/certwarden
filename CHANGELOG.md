# Changelog

本文件记录 certwarden 的用户可见变更。格式参考 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/)，
版本号遵循 [Semantic Versioning](https://semver.org/lang/zh-CN/)。

版本号的唯一事实来源是仓库根目录的 [`VERSION`](VERSION)；`make build`、`make release`、
`deploy/release.sh` 和 CI 都从该文件读取默认版本。发布时同时更新本文件与 `VERSION`。

## [Unreleased]

### Added

- 新增 [`docs/QUICKSTART.md`](docs/QUICKSTART.md)：5 分钟本地上手教程，覆盖构建、
  `drill` 全链路、`verify`、`serve` + agent 注册/证书分发，命令与输出来自真实运行。
- 新增 [`docs/FAQ.md`](docs/FAQ.md)：第一次使用 FAQ、常见故障排查表与诊断信息收集清单。
- 新增 `deploy/tests/quickstart_contract_test.go`：校验快速上手/FAQ 中的命令、flag、
  输出片段与版本号与当前实现一致，防止文档漂移。
- `docs/RUNBOOK.md` 新增“故障演练手册（可复现）”：CA 断连、磁盘满、时钟偏移、并发续期风暴，
  每项包含触发信号、隔离环境命令、预期日志/JSON/退出码和恢复验证步骤。
- `warden-server alert-test` 新增 `--scenario`（`renewal`、`ca-disconnect`、`disk-full`、
  `clock-skew`、`renewal-storm`）、`--list-scenarios`、`--repeat` 与 `--concurrency`；
  批量发送自动生成唯一证书/续期 ID，用于接收端去重和告警风暴演练。
- 新增 `deploy/tests/alert-scenarios.sh` 与 `make alert-scenarios`：验证全部场景 payload、真实本地投递、
  12 条并发风暴和不可达 webhook 失败路径，并接入 CI。
- `internal/acme` 新增 `TestLegoIssuerFailsWhenCAUnavailable`：真实 fake CA 断连后签发必须返回错误。

### Changed

- `warden-server help serve` 与 `warden-agent help` 不再把已实现的 `serve`、`run`、`once`、
  `sync`、`enroll`、`status`、`doctor` 标为 skeleton，帮助文案与实际行为一致。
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

### 计划中

- `warden-server serve` 的 ACME 自动签发/续期调度（注册、令牌与证书分发已实现；
  当前用离线 `drill` 覆盖签发/续期代码路径）。
- dashboard 发布与 `keys`/`dns`/`domain`/`issue`/`order`/`cert`/`audit` 管理命令。
- 真实公网 ACME + DNS-01 的 staging 端到端验收（当前由本地 CA `drill` 覆盖同一代码路径）。
- rc 验收通过后冻结正式版 `v1.0.0`。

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

- 将 ACME 签发/续期调度与 dashboard 发布接入 `serve`。
- 真实公网 ACME + DNS-01 的 staging 端到端验收（当前由本地 CA `drill` 覆盖同一代码路径）。

### Notes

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

[Unreleased]: https://github.com/medivhc/certwarden/compare/v1.0.0-rc.1...HEAD
[v1.0.0-rc.1]: https://github.com/medivhc/certwarden/releases/tag/v1.0.0-rc.1
[v0.8.0]: https://github.com/medivhc/certwarden/releases/tag/v0.8.0
- `warden-server serve`：agent 注册与令牌刷新、按域名授权的证书列表、密封 bundle 拉取（ETag/304）、
  安装报告与续期请求 API；本地 admin Unix socket 支持创建/授权/吊销 agent；暴露
  `/healthz`、`/readyz`、`/metrics`。
- `warden-agent enroll/run/once/sync/status/doctor`：Ed25519 CW1 请求签名、refresh token 轮换、
  X25519 密封私钥解封、digest/证书链/私钥匹配校验、原子版本安装与本地 hooks。
- 严格 YAML 配置加载与校验、文件型 token 签名 keyring、分发链路单元与集成测试。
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

### Changed

- 命令输出明确区分 stdout（结果/JSON）与 stderr（进度/警告/错误/提示）；`--json` 的 stdout 保持单一 JSON。
- 错误信息统一为 `error: ...` + `hint: ...`；拼写错误命令给出 `did you mean ...?`，退出码保持 `0/1/2`。
- `doctor` 增加通过/警告/失败计数摘要；`verify`/`restore`/`restore-drill` 的警告和错误使用统一标签与颜色。
- `docs/CLI.md`、`docs/RELEASE.md`、`README.md` 补充输出约定、帮助入口、CLI UX 门禁和发布清单链接。
