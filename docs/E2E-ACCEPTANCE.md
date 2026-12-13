# certwarden 一键端到端验收（P10）

本文说明 `deploy/e2e-acceptance.sh` / `make e2e-acceptance` 的用法、报告字段和通过标准。
它把上线前最关键的链路收敛成一条命令：

```text
build -> install -> doctor -> issue -> renew -> backup -> restore-drill -> verify -> alert
```

> 使用本地临时 CA 和隔离目录，不访问公网 ACME、不需要 DNS 凭据、不需要 root/systemd。
> 它验证的是仓库内真实的 `certrepo`、`renewal`、`backup`、`recovery`、`alerts` 代码路径。
> 真实公网 ACME/DNS 仍需按 [`DEPLOY.md` §7](DEPLOY.md#7-端到端上线验收演练p8-检查单) 在 staging 单独验收。
>
> 安装完成后的主机验收使用 `deploy/post-install-acceptance.sh`（或 `make post-install-acceptance`），
> 它先检查已安装版本与 `doctor`，再复用同一套本地 CA 链路做签发 → 续期 → 备份 → 恢复冒烟。

## 1. 快速开始

在仓库根目录（或解包后的发布包内，前提是包含源码/脚本）执行：

```bash
make e2e-acceptance
```

默认行为：

- 用 `VERSION` 构建 `warden-server` / `warden-agent`；
- 在临时目录里执行 `deploy/install.sh install --no-start` 和 `doctor`；
- 用 `warden-server drill` 完成本地 CA 签发与续期（v1 → v2），并断言加密私钥和 metrics；
- 用 `warden-server backup` 生成真实备份；
- 用 `warden-server restore-drill` 恢复到第二目录；
- 用 `warden-server verify` 独立校验恢复后的数据库、私钥、SAN、链和有效期；
- 用 `alert-test --dry-run` 校验告警 payload；
- 生成 JSON + Markdown 报告。

成功时最后一行类似：

```text
e2e-acceptance: OK — v1.0.0
  report: /path/to/dist/e2e-20261212T.../e2e-report.md
  json:   /path/to/dist/e2e-20261212T.../e2e-report.json
```

失败时保留临时工作目录，报告仍会写出，并以非零退出码结束。

## 2. 常用参数

```bash
# 保留现场，便于检查安装/演练/备份/恢复目录
make e2e-acceptance E2E_ACCEPTANCE_FLAGS="--keep"

# 指定报告目录和证书域名
make e2e-acceptance \
  E2E_REPORT_DIR=/var/tmp/cw-e2e-report \
  E2E_ACCEPTANCE_FLAGS="--domain e2e.staging.example --keep"

# 直接调用脚本；--json 把完整 JSON 报告打到 stdout
deploy/e2e-acceptance.sh --json --report-dir /var/tmp/cw-e2e
```

| 参数 / 环境变量 | 默认 | 说明 |
|---|---|---|
| `--work-dir DIR` / `E2E_WORK_DIR` | 临时目录 | 构建、安装、drill、备份、恢复的父目录 |
| `--report-dir DIR` / `E2E_REPORT_DIR` | `dist/e2e-<UTC>` | JSON/Markdown 报告输出目录 |
| `--domain NAME` / `E2E_DOMAIN` | `e2e.certwarden.internal` | 本地 CA drill 的主域名 |
| `--keep` / `E2E_KEEP=1` | 0 | 成功后保留工作目录 |
| `--json` | 0 | 将 JSON 报告输出到 stdout，便于 CI/自动化 |
| `GO` | `go` | Go 工具链 |
| `VERSION` | `VERSION` 文件 | 构建和报告使用的版本 |

## 3. 报告

每次运行都会写：

- `e2e-report.json`：机器可读，字段稳定，适合 CI artifact 或发布归档；
- `e2e-report.md`：人类可读的步骤表，适合贴到发布 issue / 验收记录。

JSON 结构：

```json
{
  "product": "certwarden",
  "kind": "p10-e2e-acceptance",
  "version": "v1.0.0",
  "commit": "abcdef123456",
  "domain": "e2e.certwarden.internal",
  "started_at": "2026-12-12T00:00:00Z",
  "finished_at": "2026-12-12T00:00:05Z",
  "ok": true,
  "work_dir": "/tmp/...",
  "report_dir": "dist/e2e-...",
  "steps": [
    {"name": "build", "status": "ok", "duration_ms": 1200, "detail": "warden-server v1.0.0 / warden-agent v1.0.0"},
    {"name": "install", "status": "ok", "duration_ms": 300, "detail": "staged install + doctor + warden-server v1.0.0"},
    {"name": "issue-renew", "status": "ok", "duration_ms": 500, "detail": "drill v1 -> v2; encrypted key; metrics asserted"},
    {"name": "backup", "status": "ok", "duration_ms": 40, "detail": "backup 12345 bytes"},
    {"name": "recovery-drill", "status": "ok", "duration_ms": 150, "detail": "restored and verified backup in a second directory"},
    {"name": "verify", "status": "ok", "duration_ms": 30, "detail": "independent verify on restored data"},
    {"name": "alert", "status": "ok", "duration_ms": 10, "detail": "alert payload schema/type verified (dry-run)"}
  ],
  "artifacts": {
    "install_root": "/tmp/.../stage",
    "drill_report": "/tmp/.../drill.json",
    "backup": "/tmp/.../backup/certwarden.tar.gz",
    "restore_report": "/tmp/.../restore-drill.json",
    "verify_report": "/tmp/.../verify.json"
  }
}
```

`ok` 只有在所有步骤都为 `ok` 时才为 `true`；任何一步失败都会写 `status: "failed"` 并以非零退出。

## 4. 通过标准

- [ ] `build`：两个二进制都报告 `VERSION` 中的版本；
- [ ] `install`：`install.sh install` 与 `doctor` 通过；
- [ ] `issue-renew`：drill `ok`，版本从 v1 递增到 v2，存在 `privkey.pem.enc`，无明文 `privkey.pem`，metrics 步骤通过；
- [ ] `backup`：生成真实 `.tar.gz` 备份；
- [ ] `recovery-drill`：`restore-drill` 在第二目录通过；
- [ ] `verify`：恢复目录独立 `verify` 通过；
- [ ] `alert`：`certwarden.alert/v1` / `renewal.failed` payload 正确；
- [ ] 报告已归档，且 `ok: true`。

## 5. 与其它门禁的关系

| 命令 | 侧重点 |
|---|---|
| `make e2e-acceptance` | 一条命令跑通安装到恢复的完整生命周期，并产出报告 |
| `make lint` | staticcheck 静态分析（固定版本，零告警） |
| `make security-scan` | gosec 代码安全扫描 + govulncheck 依赖/标准库漏洞扫描（零告警） |
| `make alert-lifecycle-e2e` | 告警生命周期：真实 SQLite + HTTP webhook 下的基线链路与 4 个独立场景（ack+重启、silence+recovery、renewal recovery、跨档位静默关闭） |
| `make docs-consistency` | OpenAPI 路由/响应契约与 CLI/发布清单/告警文档一致性 |
| `make post-install-acceptance` | 从发布包安装到隔离目录，再对安装后的二进制跑签发 → 续期 → 恢复冒烟 |
| `make product-drill` | 安装 + drill 的快速产品演练（无报告） |
| `make recovery-drill` | 备份 → 恢复 → 独立 verify 的恢复专项 |
| `make p8-acceptance` | 版本/CHANGELOG 契约、告警投递、发布包校验和 staging 安装 |
| `make prometheus-verify` | 指标/告警规则契约测试 + promtool 语法校验 |
| `make clean-install-smoke` | 发布包在 `env -i` 干净环境中的安装冒烟 |

发布前建议全部执行，并按 [`RELEASE-CHECKLIST.md`](../RELEASE-CHECKLIST.md) 记录证据。
GA 候选（p33-ga-rc）的告警生命周期与 OpenAPI/文档一致性复核结果见
[`acceptance/p33-ga-rc.md`](acceptance/p33-ga-rc.md)；post-GA 的 lint/安全扫描收尾见
[`acceptance/p36-post-ga-hardening.md`](acceptance/p36-post-ga-hardening.md)，最终 GA
回归与 OpenAPI 契约修正见 [`acceptance/p37-ga-polish.md`](acceptance/p37-ga-polish.md)。
