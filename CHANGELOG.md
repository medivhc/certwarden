# Changelog

本文件记录 certwarden 的用户可见变更。格式参考 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/)，
版本号遵循 [Semantic Versioning](https://semver.org/lang/zh-CN/)。

版本号的唯一事实来源是仓库根目录的 [`VERSION`](VERSION)；`make build`、`make release`、
`deploy/release.sh` 和 CI 都从该文件读取默认版本。发布时同时更新本文件与 `VERSION`。

## [Unreleased]

### Added

- Prometheus 告警规则为证书到期、续期失败、服务不可用三条主线补齐 L1/L2/L3 三级升级，
  新增 `CertwardenCertificateExpiringInfo`、`CertwardenRenewalFailureRecent`、
  `CertwardenServiceDegraded`，并为所有规则增加 `tier`/`scenario` 标签，供 Alertmanager
  路由和按主线聚合。
- `deploy/tests/alert-selftest.sh` 与 `make alert-selftest`：验证三级矩阵、指标/标签契约、
  runbook 链接、info/warning/critical webhook payload、三档真实本地投递和不可达 webhook
  失败路径；CI 接入该自测。
- `TestAlertTierMatrix` 契约测试锁定三级完整性、`tier` 与 `severity` 映射以及核心场景的
  `scenario` 标签，防止规则或文档漂移。

### Changed

- `CertwardenCertificateExpiringSoon` 的 3–14 天窗口前增加 14–30 天 info 告警；
  `CertwardenRenewalFailure` 在 6 小时内失败达到 3 次时让位给 critical 告警，避免重复通知；
  服务不可用新增 5xx 1%–5% 的降级告警。
- `deploy/prometheus/README.md`、`docs/MONITORING.md` 增加三级告警矩阵、自测命令和
  基于 `tier` 的 Alertmanager 路由示例；`docs/DEPLOY.md`、`docs/RUNBOOK.md` 补充
  `make alert-selftest` 入口。

### 计划中

- `warden-server serve` 与 `warden-agent` 业务命令（run/once/enroll/doctor/status/sync）从骨架接入真实业务。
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
