# P48 主线深化：演练失败上报与证书轮换旅程

- **分支**：`main-dev`
- **基线**：`origin/main` @ `ba4fb06`（p47 contract snapshot 合入后的 merge commit）
- **验收日期**：2026-12-14
- **环境**：Linux 5.15 x86_64；`go1.26.12 linux/amd64`
- **结论**：**通过**。cron 备份损坏演练的失败上报链路已从“包装脚本非零退出 + MAILTO
  兜底”扩展为结构化 `drill.failed` 告警，并用本地 HTTP sink + `FAILURE_HOOK` 做了
  端到端演练；证书轮换旅程新增真实 SQLite + 分发 API + agent installer/runner 的产品
  测试，覆盖初次安装、到期续期、新版本分发、agent 重装与稳态不再重装。

本报告不替代真实 cron/systemd/SMTP 实机调度、生产备份目录或真实公网 ACME/DNS 验收；
这些仍按 `docs/drill.md`、`docs/runbook-backup-corruption.md` 与
`docs/REAL-ACME-SMOKE.md` 执行。

## 1. cron 演练失败上报链路

### 1.1 链路

```text
cron / systemd timer
  -> certwarden-backup-corruption-drill.sh
  -> FAILURE_WEBHOOK_URL  (certwarden.alert/v1, type=drill.failed, critical)
     和/或 FAILURE_HOOK   (stdin JSON + DRILL_FAILURE_* 环境变量)
  -> 值班 webhook / Alertmanager / 邮件
  -> cron MAILTO 或 systemd OnFailure 兜底
```

包装脚本新增：

- `FAILURE_WEBHOOK_URL`：失败时用 `curl` POST 一条 `certwarden.alert/v1`
  `drill.failed` 告警，字段包含 `error`、`exit_code`、`report`、`artifacts`、`log`、
  `host`；
- `FAILURE_HOOK`：失败时执行本地命令，stdin 是同一 JSON，并注入
  `DRILL_FAILURE_REASON` / `DRILL_FAILURE_EXIT` / `DRILL_FAILURE_REPORT` /
  `DRILL_FAILURE_ARTIFACTS`；
- 只有失败才上报；成功路径不发通知；
- 上报失败只打印 warning，不改变非零退出，避免告警通道故障掩盖演练失败；
- 失败现场（`run-*`、`drill.err`、报告）继续保留。

配置模板与 cron 示例：

- `deploy/examples/backup-corruption.env.example`
- `deploy/examples/cron.d/certwarden-backup-corruption`
- 安装器生成的 `/etc/certwarden/backup-corruption.env` 增加
  `FAILURE_WEBHOOK_URL=`、`FAILURE_WEBHOOK_TIMEOUT=10`、`FAILURE_HOOK=`。

### 1.2 端到端演练

| 项目 | 内容 |
| --- | --- |
| 脚本 | `deploy/tests/backup-corruption-cron-failure.sh` |
| Make 入口 | `make backup-corruption-drill-failure` |
| 本地 sink | `python3` HTTP server（仅绑定 `127.0.0.1`） |
| 失败注入 | 故意返回 `{"ok": false}` 且退出 1 的假 drill |
| 成功对照 | 仓库真实 `scripts/drill-backup-corruption.sh` |

断言：

- 失败路径退出码非零，stderr 含 `FAILED`；
- webhook 收到 `schema=certwarden.alert/v1`、`type=drill.failed`、
  `severity=critical`、`exit_code=1`、`report` 与 `artifacts`；
- `FAILURE_HOOK` 收到与 webhook 相同的 payload；
- `run-*/drill.err` 与报告保留；
- 真实 drill 成功路径退出 0、报告 `ok: true`，且 webhook 计数不增加、
  `FAILURE_HOOK` 不执行。

本次执行结果：

```text
step 1/2: deliberately broken drill reports through webhook and hook
  - exit=1 webhook+hook delivered; evidence=.../failure/run-...
step 2/2: real drill succeeds without sending a failure report
  - exit=0 no failure notification; report=.../success/reports/backup-corruption-....json
PASS: failure path reports via webhook+hook and keeps evidence; success path stays quiet
```

### 1.3 文档固化

- `docs/runbook-backup-corruption.md` §3.4：完整链路、payload、`FAILURE_HOOK` 示例、
  上报语义、手工/自动复跑与 `MAILTO` 兜底说明；
- `docs/RUNBOOK.md` §6.8：触发信号、`make backup-corruption-drill-failure` 与处置入口；
- `docs/drill.md` §10.1：包装脚本能力与失败上报说明。

## 2. 证书轮换旅程产品测试

| 项目 | 内容 |
| --- | --- |
| 测试 | `internal/integration/rotation_journey_test.go` 的 `TestCertificateRotationJourney` |
| Make 入口 | `make rotation-journey`（等价于 `go test ./internal/integration -run '^TestCertificateRotationJourney$' -v`） |
| 依赖 | 真实 SQLite、证书仓库、分发 API、agent runner/installer；仅替换 ACME issuer |
| 场景 | 初次安装 → 到期续期 → 新版本入库 → 分发 → agent 重装 → 上报 → 稳态 no-op |

断言：

1. 初次 `runner.Once` 安装版本 1，hook 类型为 `issued`，agent 状态版本 1、reload ok；
2. scheduler 在 30 天窗口内发现 10 天证书并完成续期，issuer 只调用一次；
3. 证书 `CurrentVersion=2`，指纹变化但域名不变，`NotAfter` 约 90 天；
4. 版本表保留 v1/v2 且只有 v2 为 current，续期记录为 `succeeded`；
5. 第二次 `runner.Once` 拉取 v2，hook 类型为 `renewed`，安装目录 `current/meta.json`
   为版本 2，`1/` 与 `2/` 均保留，报告 upsert 为版本 2 / reload ok；
6. 分发元数据与 bundle 均变为版本 2，ETag 与 v1 不同；
7. 第三次 `runner.Once` 使用新 ETag，不重装、不新增 hook，证明稳态幂等。

本次执行结果：`TestCertificateRotationJourney` PASS（约 0.5s）。

## 3. 发布说明与清单

- `docs/RELEASE-NOTES-GA.md` 覆盖范围追加 p48，补充失败上报链路与轮换旅程测试；
- `CHANGELOG.md` 的 `[Unreleased]/Added` 增加 p48 条目并链接本报告；
- `RELEASE-CHECKLIST.md` 增加 `make backup-corruption-drill-failure` 与
  `make rotation-journey`；
- `docs/RELEASE.md` 的 1.0 必跑门禁加入两个新入口。

## 4. 门禁结果

| 门禁 | 命令 | 结果 |
| --- | --- | --- |
| 格式 | `gofmt -l .` | 无输出 |
| 构建 | `go build ./...` | PASS |
| 静态检查 | `go vet ./...` | PASS |
| 单元/集成测试 | `go test ./... -count=1` | PASS |
| 文档契约 | `make docs-consistency` | PASS |
| 轮换旅程 | `make rotation-journey` | PASS（0.75s） |
| cron 失败上报 | `make backup-corruption-drill-failure` | PASS |
| cron 成功烟雾 | `make backup-corruption-drill-cron` | PASS（8/8，failures=0） |
| 安装器 | `make install-test` | PASS |
| 发布检查 | `deploy/pre-release-check.sh --allow-dirty` | PASS（12 checks，0 failed，1 warned） |

## 5. 复现

```bash
export PATH=/usr/local/go/bin:$PATH GOTOOLCHAIN=go1.26.12
cd /home/appen/repos/certwarden

make rotation-journey
make backup-corruption-drill-failure
make backup-corruption-drill-cron
```

## 6. 遗留风险

- 本地演练验证的是包装脚本 → HTTP sink / hook 的代码路径；真实 cron 的 `MAILTO`、
  SMTP 中继、systemd `OnFailure` 仍必须在目标主机用同一 env 文件手工复跑一次。
- `FAILURE_WEBHOOK_URL` 依赖 `curl`；极小镜像若没有 `curl`，请改用 `FAILURE_HOOK`
  或安装 curl，并在上线前确认告警通道可达。
- 轮换旅程测试替换了 ACME issuer，不覆盖真实 CA 速率限制、DNS 传播或 HTTP-01
  挑战；这些仍由 `make pebble-integration`、`docs/REAL-ACME-SMOKE.md` 与 staging
  验收负责。
- 轮换测试使用 fixture 时钟对齐 scheduler 与分发服务；真实部署仍应通过
  `renewal`/`check` 与 Prometheus 指标观察续期延迟和失败。
