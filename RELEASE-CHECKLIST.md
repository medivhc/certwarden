# certwarden 发布前检查清单

本清单用于每次正式发布（tag + 发布包）前的最终门禁。请在**干净工作树**、**目标 commit** 上逐项执行，
并把命令输出、CI URL 或制品哈希记录到发布记录中。任一项未通过时不得发布；确需例外时，必须由发布负责人
和复核人共同记录风险、影响范围与回滚方案。

> 详细背景：版本与产物见 [`docs/RELEASE.md`](docs/RELEASE.md)，一键验收见
> [`docs/E2E-ACCEPTANCE.md`](docs/E2E-ACCEPTANCE.md)，上线验收见
> [`docs/DEPLOY.md` §7](docs/DEPLOY.md#7-端到端上线验收演练p8-检查单)，命令与退出码见
> [`docs/CLI.md`](docs/CLI.md)，on-call 处置见 [`docs/RUNBOOK.md`](docs/RUNBOOK.md)。
>
> 当前版本为 **正式版 `v1.0.0`**：本清单全部通过后方可创建并推送 tag。
> 已知限制（真实公网 ACME/DNS staging、Windows/Termux 真机与审计归档明文保护）必须如实记录，
> 不得用本地 CA 演练结果替代公网证书验收；dashboard 发布、ACME 订单/续期调度与全部遥测
> family 已接入 `serve`（见 §0）。

## 发布元数据

| 项目 | 记录 |
|---|---|
| 版本（`VERSION`） | `v____.__.__` |
| 目标 commit | `____________` |
| 发布分支 / tag | `____________` |
| 远端同名 tag 检查 | `git ls-remote --tags origin '<tag>*'` → `__________` |
| 发布负责人 | `____________` |
| 复核人 | `____________` |
| 发布日期（UTC） | `YYYY-MM-DDTHH:MM:SSZ` |
| 验收环境 | `staging / production-like` |
| 已知限制摘要 | `____________` |

---

## 0. 发布决策与冻结

- [ ] 发布范围已确认：本版本包含的功能、修复与不包含项已写入 `CHANGELOG.md`。
- [ ] 正式版范围已冻结：`VERSION` 为 `v1.0.0`，且本清单新门禁全部通过。
- [ ] `VERSION` 使用 `vMAJOR.MINOR.PATCH`（预发布可带 `-rc.N`），且与 `CHANGELOG.md` 的
      `## [<version>]` 段一致。
- [ ] 已确认本次是否包含 schema 迁移、配置变更、systemd/Caddy 资产变更或 CLI 行为变更。
- [ ] p23 配置兼容已核对：未配置 `renewal.concurrency` 时默认 8（允许 1–64），旧配置无需改写；
      设为 `1` 可复现串行续期，便于对照排障。
- [ ] 已知限制已记录：`serve` 已接入真实 ACME 订单/续期调度、dashboard 发布、告警生命周期与
      全部遥测 family，`warden-agent` 业务命令可用；真实公网 ACME/DNS staging 与平台真机
      验收状态、审计归档明文保护已注明。
- [ ] 发布窗口、值守人和回滚决策人已确定；发布期间冻结无关合并。
- [ ] 工作树干净：`git status --porcelain` 无输出，`git rev-parse HEAD` 与目标 commit 一致。
- [ ] 打 tag 前已确认远端无同名 tag：`git ls-remote --tags origin 'v1.0.0*'` 无输出；
      已发布 tag 禁止用 `git tag -f` 或 `git push --force` 覆盖，需要修复时改用新的 patch 版本。

## 1. 代码与质量门禁

在仓库根目录执行：

```bash
git status --short
deploy/pre-release-check.sh   # 版本/资产/脚本/构建/gofmt/vet/test
make fmt-check
make vet
make test
make race          # 建议在 CI 或发布机上执行；至少覆盖本次改动包
make check
make lint          # staticcheck（v0.8.2，安装到 bin/tools）
make security-scan # gosec v2.30.0 + govulncheck v1.11.0
```

- [ ] `git status --short` 无输出（发布包不得包含未提交改动）。
- [ ] `deploy/pre-release-check.sh` 通过（准备提交时可先用 `--allow-dirty`）。
- [ ] `make fmt-check` 通过（`gofmt` 无差异）。
- [ ] `make vet` 通过。
- [ ] `make test` 通过（包含仓库级发布契约测试）。
- [ ] `make race` 通过，或已记录 CI 的 race 任务通过链接。
- [ ] `make check`（fmt + vet + test）通过。
- [ ] `make lint` 通过（staticcheck 零告警；抑制项必须带规则 ID 与理由）。
- [ ] `make security-scan` 通过（gosec 零告警，`#nosec` 必须带规则 ID 与理由；
      govulncheck 报告 0 个可达漏洞）。
- [ ] 新增/修改代码有确定性测试；错误路径有非零退出码断言。
- [ ] 没有提交密钥、token、真实域名凭据、`deploy/secrets/` 内容或渲染后的 `server.yaml`/`agent.yaml`。

证据：

```text
CI run: ______________________________
lint: ______________________________
security-scan: ______________________________
失败/跳过项与原因: ______________________________
```

## 2. CLI UX 门禁（P9）

```bash
make cli-ux-smoke
```

该目标会构建两个二进制并检查帮助分组、命令建议、可操作错误提示、退出码、`--quiet`、颜色开关以及
stdout/JSON 与 stderr 的分离。逐项确认：

- [ ] `make cli-ux-smoke` 通过。
- [ ] `warden-server help` 与 `warden-agent help` 按功能分组，包含全局选项和退出码说明。
- [ ] `warden-server help backup`、`warden-server backup -h`、`warden-agent help run` 均以 `0` 退出，
      并显示 usage、flags、示例或骨架说明。
- [ ] 拼写错误命令返回 `2`，stderr 给出 `did you mean ...?` 和 `hint:`，stdout 不输出帮助正文。
- [ ] 缺少必填 flag 返回 `2`，stderr 说明缺少什么并给出下一步命令。
- [ ] 未知 flag 返回 `2`，提示指向 `help <command>`，stdout 不被 usage 污染。
- [ ] `--quiet`/`-q` 抑制进度，但仍输出结果与错误；`--no-color`、`NO_COLOR=1` 关闭 ANSI 颜色，
      `CERTWARDEN_COLOR=always` 可强制颜色。
- [ ] `--json` 或 `--dry-run` 的 stdout 是单一合法 JSON；进度、警告、错误只出现在 stderr。
- [ ] 长命令（`drill`、`backup`、`restore`、`restore-drill`、`verify`、`doctor`、`migrate`）的进度
      使用 `==>` / `[ok]` / `[PASS]` / `[WARN]` / `[FAIL]`，失败时能直接定位步骤。
- [ ] 记录一段代表性的 `help`、错误和进度输出到发布记录（便于回归对比）。

证据：

```text
cli-ux smoke: PASS / FAIL
代表性输出: ______________________________
```

## 3. 功能验收

```bash
make alert-scenarios
make alert-selftest
make alert-threshold-drill
make alert-escalation-drill
make dashboard-drill
make audit-drill
make release-preflight
make rollback-drill
make alert-lifecycle-e2e
make docs-consistency
make install-test
make product-drill
make recovery-drill
make rotation-drill
make backup-corruption-drill
make backup-corruption-drill-cron
make monitoring-integration
make verify-deployment
make ga-acceptance
make p8-acceptance
make e2e-acceptance
make post-install-acceptance
make prometheus-verify
make clean-install-smoke
```

- [ ] `make alert-scenarios` 通过：全部 `alert-test` 场景、并发风暴和不可达 webhook 失败路径。
- [ ] `make alert-selftest` 通过：三级告警矩阵、`tier`/`severity` 映射与真实投递 payload。
- [ ] `make alert-threshold-drill` 通过：30/14/7/3/1d 边界证书的 `check` 默认 14/3、规则推导
      30/7、显式覆盖、非法阈值拒绝、`alert-test` payload 与阈值文档契约；见
      [`docs/alert-thresholds.md`](docs/alert-thresholds.md)。
- [ ] `make alert-escalation-drill` 通过：隔离数据目录中真实 `warden-server alerts` 的
      `list` 转义 key 输出、按证书 `alerts ack`、`silence`/`silences`/`unsilence`、按
      escaped key 精确 `resolve`，以及空过滤器/缺失记录/非法状态拒绝；报告写入
      `dist/alert-escalation-drill-<UTC>/alert-escalation-drill.json`。
- [ ] `make dashboard-drill` 通过：隔离数据目录中真实 `warden-server dashboard` 的
      `--json` 快照（五种状态、优先级、排序、`days_left`、续期、漂移去重）与 `dashboard --out`
      的 4 文件原子发布、`status.json` 对账、`336h/72h` 阈值重分类及护栏拒绝；报告写入
      `dist/dashboard-drill-<UTC>/dashboard-drill.json`。
- [ ] `make audit-drill` 通过：隔离数据目录中真实 `warden-server audit` 的默认/相对/全量
      过滤与动作/actor/target 过滤、`--since` 包含/`--until` 排除边界、`--limit`、长详情
      截断，`audit export --out` JSONL 正序、`0600`/目录 `0700`、原子替换与 `bytes`/`sha256`
      回执，`audit prune` 干跑不改库、`--apply` 仅删除早于截止时间记录且幂等，以及非法
      since/limit/窗口/导出参数/保留值/缺失库护栏；报告写入
      `dist/audit-drill-<UTC>/audit-drill.json`。
- [ ] `make release-preflight` 通过：版本/CHANGELOG/OpenAPI/release notes、全部
      `docs/acceptance/*.md` 在 CHANGELOG 与清单中的索引、必需发布资产、`pre-release-check`
      元数据、阈值演练与 `docs-consistency`；报告写入
      `dist/release-preflight-<UTC>/release-preflight.json`。
- [ ] `make rollback-drill` 通过：隔离 `CERTWARDEN_ROOT` 中 v1 安装 → v2 升级（生成
      pre-upgrade 备份）→ 回滚 v1 → 坏二进制升级自动回滚 → `rollback --to v2` → 回滚后
      `doctor`/`verify`/master key 不变；报告写入 `dist/rollback-drill-<UTC>/rollback-drill.json`。
- [ ] `make alert-lifecycle-e2e` 通过：真实 SQLite 与 HTTP 接收端覆盖基线链路和 4 个独立场景
      （ack+重启、silence+recovery、renewal recovery、跨档位静默关闭），并断言恢复通知不受 ack/silence 影响；
      记录见 [`docs/acceptance/p38-ga-ops-e2e.md`](docs/acceptance/p38-ga-ops-e2e.md)。
- [ ] `make docs-consistency` 通过：OpenAPI 路由/响应契约与 CLI、告警、发布清单文档一致。
- [ ] `make install-test` 通过：安装器在 staging 目录完成安装、自检与清理。
- [ ] `make product-drill` 通过：安装 → 本地 CA 签发 → 续期 → 备份 → 恢复 → 校验全链路。
- [ ] `make recovery-drill` 通过：真实备份 → 第二目录恢复 → 独立 `verify`。
- [ ] `make rotation-drill` 通过：并行 worker 轮换、版本递增、加密私钥与到期模拟断言。
- [ ] `make backup-corruption-drill` 通过：截断/位翻转/解压超限归档被拒绝，坏归档不破坏现有库，
      完好备份仍可 `restore --force` 并保留 `.pre-restore-*`；见
      [`docs/runbook-backup-corruption.md`](docs/runbook-backup-corruption.md)。
- [ ] `make backup-corruption-drill-cron` 通过：cron 包装脚本的锁、超时、`"ok": true`
      判据、报告保留与失败留证未回归；生产 cron 配置见
      [`docs/drill.md` §10.1](docs/drill.md#101-备份损坏演练常态化cron)。
- [ ] `make monitoring-integration` 通过：Prometheus/Alertmanager 配置契约与三档真实投递。
- [ ] `make verify-deployment` 通过：隔离安装 → `serve` → 指标 → agent → 告警 → 优雅退出。
- [ ] `make ga-acceptance` 通过：lint、security、告警生命周期、OpenAPI/文档一致性、rotation、
      monitoring、deployment 七项 GA 门禁。post-GA 收尾记录见
      [`docs/acceptance/p36-post-ga-hardening.md`](docs/acceptance/p36-post-ga-hardening.md)，
      最终回归与 OpenAPI 契约修正见
      [`docs/acceptance/p37-ga-polish.md`](docs/acceptance/p37-ga-polish.md)。
- [ ] `make p8-acceptance` 通过：版本一致性、全链路 drill、告警投递、发布包校验和、staging 安装。
- [ ] `make e2e-acceptance` 通过：一条命令完成安装 → 签发 → 续期 → 备份 → 恢复 → 独立校验，
      并生成 `e2e-report.json` / `e2e-report.md`（`ok: true`）。
- [ ] `make post-install-acceptance` 通过：从发布包安装到隔离目录后，对安装后的二进制完成
      签发 → 续期 → 备份 → 恢复 → 校验，并生成 `post-install-report.json` / `.md`。
- [ ] `make prometheus-verify` 通过：指标/规则契约测试必跑；有 `promtool` 时规则语法也通过。
      `make prometheus-check` 是等价别名，可沿用旧流程。
- [ ] `make clean-install-smoke` 通过：发布包在 `env -i` 干净环境、隔离 `CERTWARDEN_ROOT` 下完成安装、
      `doctor` 与版本校验，不依赖仓库源码。
- [ ] `warden-server doctor` 在 staging 通过（仅允许已记录的 `[WARN]`）。
- [ ] `warden-server verify` 在 staging 通过，master key、证书、私钥、SAN、链、有效期均正确。
- [ ] 如本版本涉及真实 ACME/DNS：已按 [`docs/REAL-ACME-SMOKE.md`](docs/REAL-ACME-SMOKE.md)
      在 staging 用真实域名完成一次申请、续期、分发与撤销/清理，
      并在 [`docs/DEPLOY.md` §7](docs/DEPLOY.md#7-端到端上线验收演练p8-检查单) 的验收记录表中签字。
- [ ] 告警链路已验证：`warden-server alert-test --url ...` 成功，接收端收到预期 JSON。

证据：

```text
alert-scenarios: ______________________________
alert-selftest: ______________________________
alert-lifecycle-e2e: ______________________________
docs-consistency: ______________________________
acceptance report: docs/acceptance/p33-ga-rc.md
final GA regression report: docs/acceptance/p37-ga-polish.md
ops e2e report: docs/acceptance/p38-ga-ops-e2e.md
install-test: ______________________________
product-drill: ______________________________
recovery-drill: ______________________________
rotation-drill report: ______________________________
backup-corruption-drill report: ______________________________
backup-corruption-drill-cron: ______________________________
monitoring-integration: ______________________________
verify-deployment report: ______________________________
ga-acceptance: ______________________________
p8-acceptance: ______________________________
e2e-acceptance report: ______________________________
post-install-acceptance report: ______________________________
prometheus-verify: ______________________________
clean-install-smoke: ______________________________
doctor/verify: ______________________________
```

## 4. 发布产物

确认工作树干净后执行：

```bash
make release
make release-verify
cd dist
sha256sum -c SHA256SUMS
cat MANIFEST.json
```

- [ ] `make release` 成功，版本默认来自 `VERSION`，未使用 `--allow-dirty` 或临时覆盖版本。
- [ ] `make release-verify` 通过（或 `deploy/verify-release.sh --targets "linux/amd64 linux/arm64" --require-source`），
      覆盖校验和、顶层/包内 MANIFEST、包内容、二进制版本与敏感文件。
- [ ] 产物齐全：linux/amd64、linux/arm64、source archive（干净树时）、`SHA256SUMS`、`MANIFEST.json`。
- [ ] `sha256sum -c SHA256SUMS` 全部 `OK`。
- [ ] `MANIFEST.json` 的 `version`、`commit`、`built_at`、`go_version`、`dirty=false` 与本次发布一致。
- [ ] 解包后包内 `VERSION` 与 `CHANGELOG.md` 存在且版本一致。
- [ ] 包内 `docs/openapi.yaml` 存在，且 `info.version` 与 `VERSION` 一致
      （`make release-verify` / `deploy/pre-release-check.sh` 已覆盖该检查）。
- [ ] `./bin/warden-server version` 与 `./bin/warden-agent version` 均输出发布版本。
- [ ] 包内包含 `deploy/`、`docs/`、`dashboard/`、`README.md`、`VERSION`、`CHANGELOG.md`、
      `MANIFEST.json`、`go.mod`、`go.sum`，且没有 `deploy/secrets/` 实际凭据。
- [ ] 发布包已归档到制品库，同时上传 `SHA256SUMS` 与 `MANIFEST.json`；如使用签名，已记录
      cosign/minisign 验证结果。
- [ ] 记录了每个制品的 SHA-256 和字节数。

证据：

```text
dist 路径: ______________________________
verify-release: ______________________________
SHA256SUMS: ______________________________
MANIFEST commit: ______________________________
```

## 5. 安装、升级与回滚演练

在 staging 使用**发布包**（不是源码目录）执行：

```bash
tar -xzf certwarden-<version>-linux-amd64.tar.gz
cd certwarden-<version>-linux-amd64
sudo deploy/install.sh install --domain warden.staging.example --binary bin/warden-server
sudo deploy/install.sh doctor
warden-server check --data-dir /var/lib/certwarden
warden-server verify --data-dir /var/lib/certwarden --master-key /etc/certwarden/master.key
sudo deploy/install.sh upgrade --binary bin/warden-server --health-url https://warden.staging.example/healthz
sudo deploy/install.sh install --agent-binary bin/warden-agent   # 分批升级 agent
sudo deploy/install.sh rollback
```

升级前记录 `check`/`doctor`/`verify` 基线与 `*.current`/`*.previous`；`install.sh upgrade` 只升级
服务端，agent 按 [`docs/RELEASE.md`](docs/RELEASE.md) §5.4 分批升级并保留旧二进制，回滚步骤见 §6.3。

- [ ] 发布包 `install.sh install` 成功；master key 与已有配置未被覆盖。
- [ ] `make clean-install-smoke` 已在干净环境（`env -i`、隔离 `CERTWARDEN_ROOT`）验证同一发布包。
- [ ] `install.sh doctor` 与 `warden-server doctor` 通过。
- [ ] `install.sh upgrade` 在升级前生成备份，`verify` 门禁通过；失败时能自动回滚。
- [ ] `install.sh rollback` 能切回上一版本，服务重启后 `version`、`doctor`、`verify` 正常。
- [ ] 按 [`docs/RELEASE.md`](docs/RELEASE.md) §6.3 用旧 agent 二进制回滚过一台 canary，`doctor`/`once` 正常。
- [ ] 如需真实恢复：`warden-server restore --backup pre-upgrade-<UTC>.tar.gz --data-dir DIR
      --master-key FILE --force` 成功，且恢复后 `verify` 通过。
- [ ] 配置兼容已核对（新增项有默认值，如 `renewal.concurrency` 默认 8、范围 1–64）。
- [ ] 记录了升级前备份路径、版本指针（`*.current`/`*.previous`）和回滚耗时。

证据：

```text
install: ______________________________
upgrade: ______________________________
rollback: ______________________________
restore: ______________________________
```

## 6. 文档与沟通

- [ ] `README.md`：实现状态、构建/发布入口、文档索引已更新。
- [ ] `CHANGELOG.md`：`Added` / `Changed` / `Fixed` / `Notes` 写清用户可见变更与已知限制。
- [ ] `docs/CLI.md`：新增/变更命令、flag、退出码、输出约定、示例已更新。
- [ ] `docs/RELEASE.md`：版本、产物、升级/回滚流程与本清单链接已更新。
- [ ] `docs/E2E-ACCEPTANCE.md`：一键验收用法、报告字段与通过标准已更新。
- [ ] `docs/acceptance/p33-ga-rc.md`：GA 候选告警生命周期 e2e、OpenAPI/文档一致性复核与
      门禁证据已记录，并与本清单、CHANGELOG 的版本/变更一致。
- [ ] `docs/acceptance/p37-ga-polish.md`：p32–p36 告警生命周期回归、`X-CW-Agent` /
      审计日期 / 空数组 OpenAPI 契约修正已记录，并与本清单、CHANGELOG、GA 说明一致。
- [ ] `docs/acceptance/p38-ga-ops-e2e.md`：告警生命周期 ≥3 场景 e2e、on-call 升级决策树
      落地与门禁证据已记录，并与本清单、CHANGELOG、GA 说明一致。
- [ ] `docs/acceptance/p46-post-merge-regression.md`：p42–p45 合并后的看板/telemetry、
      轮换冷却与失败告警整合回归 ≥3 场景通过，GA 发布说明已刷新到 p46，并与本清单、
      CHANGELOG、GA 说明一致。
- [ ] `docs/acceptance/p47-contract-snapshot.md`：OpenAPI 全量快照测试、快照指纹、
      备份损坏演练 cron 包装与安装器接线已记录，`make backup-corruption-drill-cron`
      通过，并与本清单、CHANGELOG、GA 说明一致。
- [ ] `docs/acceptance/p48-next-agent-telemetry.md`：agent 生命周期遥测接线、真实
      SQLite 吊销场景与 `/metrics` 整族替换已记录，并与本清单、CHANGELOG、GA 说明一致。
- [ ] `docs/acceptance/p49-telemetry-docs.md`：`internal/telemetry` catalog、`docs/TELEMETRY.md`、
      `docs/DASHBOARD.md` 与 agent 生命周期基准已记录，`make bench-agent-lifecycle` 可复现，
      并与本清单、CHANGELOG、GA 说明一致。
- [ ] `docs/acceptance/p50-telemetry-wiring.md`：catalog `Wired` 标记与生产调用点契约、
      看板发布结果值域修正已记录，`go test ./deploy/tests ./deploy/prometheus` 通过，并与
      本清单、CHANGELOG、GA 说明一致。
- [ ] `docs/acceptance/p51-release-iter.md`：p50 遥测接线的发布回归（build/vet/test 全绿、
      看板发布 `ok`/`error` 枚举与规则/文档一致）已记录，p48-next 至 p50 的 CHANGELOG
      条目齐全，并与本清单一致。
- [ ] `docs/acceptance/p52-contract.md`：OpenAPI 全量快照、响应枚举从 Go 常量派生与
      `reload_status` 枚举补齐已记录，并与本清单、CHANGELOG、GA 说明一致。
- [ ] `docs/acceptance/p52-ops-iter.md`：`make ops-regression` 组合回归入口、p51 合并修复
      与报告字段已记录，并与本清单、CHANGELOG、GA 说明一致。
- [ ] `docs/acceptance/cw-next-sec.md`：p51 安全审计结论复核、补齐的 7 组边界测试与
      `validateFullchain` 单实现收敛已记录，并与本清单、CHANGELOG、GA 说明一致。
- [ ] `docs/acceptance/p53-bench-iter.md`：签发/批量续期基准复跑数据与无回归判读已记录，
      并与本清单、CHANGELOG、GA 说明一致。
- [ ] `docs/acceptance/p54-ops-iter.md`：告警生命周期跨进程回归与可选月度 ops-drill
      timer 的安装、变量和失败处置已记录，并与本清单、CHANGELOG、GA 说明一致。
- [ ] `docs/acceptance/p55-ops-capacity.md`：readiness、告警生命周期与续期耗时/超时遥测
      接线及目标/非目标已记录，并与本清单、CHANGELOG、GA 说明一致。
- [ ] `docs/acceptance/p56-reserved-metrics.md`：distribution/DNS-01 预留指标接线、
      catalog 无预留 family 与告警可触发证据已记录，并与本清单、CHANGELOG、GA 说明一致。
- [ ] `docs/acceptance/p56-xplat-matrix.md`：三平台共享逻辑测试、GET/HEAD fallback 约束与
      仍需真机验收的人工项已记录，并与本清单、CHANGELOG、GA 说明一致。
- [ ] `docs/acceptance/p57-rfc2136-dns.md`：RFC 2136 provider、TSIG/zone 边界测试与示例
      凭据已记录，并与本清单、CHANGELOG、GA 说明一致。
- [ ] `docs/acceptance/p57-par-audit-emit.md`：`agent.create`、`order.continue`、
      `order.cancel`、`certificate.revoke` 专项审计发射测试与验收文档证据已记录，并与
      本清单、CHANGELOG、GA 说明一致。
- [ ] `docs/acceptance/p58-audit-retention.md`：`audit export` JSONL/0600/原子替换/SHA-256、
      `audit prune` 干跑与 `--apply` 边界、`docs/CLI.md` 与 help 同步及验收测试已记录，
      并与本清单、CHANGELOG、GA 说明一致。
- [ ] `docs/acceptance/p58-par-release-status.md`：发布/运维文档状态对账、发布说明与
      CHANGELOG p52–p57 补齐及文档契约测试已记录，并与本清单、CHANGELOG、GA 说明一致。
- [ ] `docs/acceptance/p59-admin-control-plane.md`：provider/domain upsert、AES-GCM 凭据、
      在线备份、数据校验、`backup_dir`、启动注册与 OpenAPI/契约测试已记录，并与本清单、
      CHANGELOG、GA 说明一致。
- [ ] 历史验收归档保持可追溯：`docs/acceptance/p30-ops-drill-walkthrough.md`、
      `docs/acceptance/p40-ops-iter.md`、`docs/acceptance/p41-ops-dashboard.md`、
      `docs/acceptance/p42-ops-iter.md`、`docs/acceptance/p43-release-audit.md`、
      `docs/acceptance/p44-ops-iteration.md`、`docs/acceptance/p45-security-hardening.md`、
      `docs/acceptance/p50-bench-iter.md`、`docs/acceptance/p59-par-release-audit.md`、
      `docs/acceptance/w43-next-iter.md` 均保留在 `docs/acceptance/` 且在 CHANGELOG 与本清单
      中被引用（`make release-preflight` 会检查全部报告索引）。
- [ ] `docs/acceptance/p60-admin-cli.md`：七个管理 CLI 与只读 admin API 的接线、错误路径、
      OpenAPI/契约测试与验收证据已记录，并与本清单、CHANGELOG、GA 说明一致。
- [ ] `docs/acceptance/p60-par-release-index.md`：管理面控制平面在 `CHANGELOG.md`、
      `docs/RELEASE-NOTES-GA.md` 与发布清单中的索引恢复与契约测试已记录。
- [ ] `docs/acceptance/p61-next.md`：上游 CA/DNS 可用性错误码（`ca_unavailable`/`dns_unavailable`）
      的 503 映射、OpenAPI 契约、`docs/contract-audit.md`/`docs/DESIGN.md`/`docs/FAQ.md` 口径与
      回归测试已记录，并与本清单、CHANGELOG 一致。
- [ ] `docs/acceptance/p61-par-ops.md`：告警阈值单页对账表、`make alert-threshold-drill` 边界
      演练、Prometheus/Alertmanager 契约与 2026-12-19 基准复跑已记录，并与本清单一致。
- [ ] `docs/acceptance/p62-par-ops.md`：`make release-preflight` 发布预检演练、验收归档/清单
      全量索引与基准刷新已记录，且 `make release-preflight` 通过。
- [ ] `docs/acceptance/p63-next.md`：agent 上报契约（指纹/时间/版本校验）、`check` 测试时钟与
      R5 契约关闭已记录，并与本清单、CHANGELOG 一致。
- [ ] `docs/acceptance/p63-par-ops.md`：`make rollback-drill` 升级/回滚演练、v1→v2 预备份、
      failed upgrade auto-rollback、`rollback --to v2` 显式回滚与基准刷新已记录，并与本清单一致。
- [ ] `docs/acceptance/p64-next.md`：JSON 请求 `Content-Type: application/json` 强制、缺失/
      非 JSON 拒绝与可选空体兼容、失败 enroll 不消耗 token 及契约/设计文档更新已记录，
      并与本清单一致。
- [ ] `docs/acceptance/p64-par-ops.md`：`make alert-escalation-drill` 告警升级 CLI 演练
      （ack/静默/转义 key resolve/护栏、JSON/Markdown 报告）、转义 key 文档与 2026-12-19
      基准刷新已记录，并与本清单一致。
- [ ] `docs/acceptance/p64-next.md`：JSON 请求 Content-Type 契约（非 JSON 头返回 400
      `bad_request`、空体可选 POST 兼容与 R4 关闭）已记录，并与本清单、CHANGELOG 一致。
- [ ] `docs/acceptance/p65-next.md`：JSON 404/405 兜底（`method_not_allowed`/`not_found`）、
      1 MiB `x-max-body-bytes` 契约、`decodeJSON` 提前拒绝与 R1/R3 关闭已记录，并与本清单、
      CHANGELOG 一致。
- [ ] `docs/acceptance/p65-par-ops.md`：`make dashboard-drill` 看板发布 CLI 演练
      （五种状态/漂移、原子发布与 `status.json` 对账、阈值重分类、护栏）、DASHBOARD/RUNBOOK
      接线与基准刷新已记录，并与本清单一致。
- [ ] `docs/acceptance/p66-par-ops.md`：`make audit-drill` 审计归档/保留 CLI 演练
      （过滤/边界、JSONL 导出校验和与原子替换、prune 干跑/`--apply`、护栏）、CLI/DEPLOY/
      RUNBOOK/RELEASE 接线与基准刷新已记录，并与本清单一致。
- [ ] `docs/DEPLOY.md`、`docs/RUNBOOK.md`、`docs/MONITORING.md`：受影响的部署、巡检、告警步骤已更新。
- [ ] `deploy/README.md` 与示例配置与当前 CLI 行为一致。
- [ ] 本检查清单已纳入发布流程，并在 `README.md`、`docs/RELEASE.md`、`docs/CLI.md` 中被引用。
- [ ] 发布说明已准备：亮点、升级注意事项、破坏性变更、已知限制、回滚方式、支持联系人；
      以 [`docs/RELEASE-NOTES-GA.md`](docs/RELEASE-NOTES-GA.md) 为基线，并与
      `CHANGELOG.md` 的当前版本段一致。
- [ ] 如涉及 CLI 输出变化，已通知依赖文本解析的自动化维护者，或确认其使用 `--json`。

## 7. 安全与凭据

- [ ] 发布包和源码归档中没有 master key、ACME 账号私钥、token 签名密钥、webhook token、
      `deploy/secrets/` 实际内容或渲染后的 `server.yaml`/`agent.yaml`。
- [ ] 仓库历史中未新增密钥文件；如有误提交，已按事故流程轮换并清理。
- [ ] master key 已离线双份保管，权限 `0600`，与备份分开存放。
- [ ] 如导出管理审计归档：归档以 `0600` 保存并核对 SHA-256 回执；归档为未加密 JSONL，
      未提交仓库或发布包，清理前已确认 `audit prune --older-than` 干跑与 `--apply` 范围。
- [ ] 生产目录、备份目录、配置和密钥权限符合 `doctor` 要求（无 world-writable）。
- [ ] 发布制品通过 SHA-256 校验；对外分发建议使用 cosign/minisign 签名并记录公钥指纹。
- [ ] 发布涉及的 webhook、API token、DNS 凭据已确认有效期与轮换计划。
- [ ] 回滚包与回滚步骤不依赖本次发布的新凭据。

## 8. 可观测性与回滚准备

- [ ] Prometheus 已抓取 `/metrics`，`certwarden.rules.yaml` 已加载，告警路由已通知到值守人。
- [ ] agent 生命周期指标已出现：`certwarden_agents_total{status}` 与 active agent 的
      `certwarden_agent_last_seen_seconds{agent}`；已吊销/删除 agent 不再保留 last-seen 序列。
- [ ] 到期看板已更新并可访问（`warden-server dashboard` 或 `POST /v1/admin/dashboard/publish`，并核对 `certwarden_dashboard_publish_total`）。
- [ ] 最近一次备份在 24 小时内，且 `restore-drill` 最近一次通过。
- [ ] 上一版本二进制、发布包、旧 agent 二进制和升级前备份均可获取。
- [ ] 已确认升级顺序为 server → canary agent → 全量 agent，并保留一台 canary 用于回滚演练。
- [ ] 已确认 schema 迁移是否向后兼容；`serve` 启动会执行幂等 `migrate`，不兼容时已准备恢复升级前备份的步骤。
- [ ] 回滚决策人、on-call 联系人和事故通道已确认。
- [ ] 发布后 30 分钟内有人值守，检查 `/healthz`、`/metrics`、日志和首轮续期/备份任务。

## 9. 发布签字

| 角色 | 姓名 | 结论 | 证据（CI/命令/文件） | 日期（UTC） |
|---|---|---|---|---|
| 发布负责人 | | 通过 / 拒绝 | | |
| 复核人 | | 通过 / 拒绝 | | |
| 运维/on-call | | 已知悉 / 未确认 | | |
| 安全复核（如需要） | | 通过 / 拒绝 | | |

最终确认：

- [ ] 以上所有必选项已勾选，证据已归档。
- [ ] 例外项已记录风险、影响范围、补偿措施和回滚方案，并由发布负责人与复核人共同签字。
- [ ] 发布 tag 指向已验证的 commit，发布包哈希与 `MANIFEST.json` 已归档。
- [ ] annotated tag `v1.0.0` 已推送，且 `git rev-parse 'v1.0.0^{}'` 与目标 commit 一致；
      `.github/workflows/release.yml` 已创建 GitHub Release 并上传安装包与校验和。
- [ ] release notes 与 `CHANGELOG.md` 的 `## [v1.0.0]` 段一致，包含已知限制与升级说明。
- [ ] 发布完成公告已发送，包含版本、产物位置、升级方式、已知限制和回滚方式。

---

## 附：一键门禁速查

```bash
# 代码质量 + 安全 + CLI 体验
make fmt-check vet test lint security-scan cli-ux-smoke

# 功能与发布验收
make install-test product-drill recovery-drill rotation-drill backup-corruption-drill backup-corruption-drill-cron
make p8-acceptance e2e-acceptance post-install-acceptance prometheus-verify clean-install-smoke

# 构建并校验发布包
make release
cd dist && sha256sum -c SHA256SUMS && cat MANIFEST.json

# 打 tag 前确认远端不存在同名 tag；已发布 tag 禁止强制覆盖
git ls-remote --tags origin 'v1.0.0*'   # 必须无输出

# 创建并推送 tag；release.yml 会构建安装包并创建 GitHub Release
git tag -a v1.0.0 -m "certwarden v1.0.0"
git push origin v1.0.0
```

如任一命令失败：停止发布，记录失败输出，修复后从对应章节重新执行；不要用 `--allow-dirty`、
`--skip-tests` 或手工跳过检查来“通过”发布门禁。
