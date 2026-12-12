# Changelog

本文件记录 certwarden 的用户可见变更。格式参考 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/)，
版本号遵循 [Semantic Versioning](https://semver.org/lang/zh-CN/)。

版本号的唯一事实来源是仓库根目录的 [`VERSION`](VERSION)；`make build`、`make release`、
`deploy/release.sh` 和 CI 都从该文件读取默认版本。发布时同时更新本文件与 `VERSION`。

## [Unreleased]

### Added


### 计划中

- 将 ACME 签发/续期调度与 dashboard 发布接入 `serve`。
- 真实公网 ACME + DNS-01 的 staging 端到端验收（当前由本地 CA `drill` 覆盖同一代码路径）。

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

[Unreleased]: https://github.com/medivhc/certwarden/compare/v0.8.0...HEAD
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
