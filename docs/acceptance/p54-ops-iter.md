# P54 验收：告警生命周期回归、drill 自动化与 GA 后运维文档补全

- **验收对象**：告警生命周期跨进程回归、月度告警/轮换演练的可选定时化，以及
  GA 后运维文档的补全。
- **分支**：`p54-ops-iter`（从 `origin/main` @ `712f9c1` 新建）。
- **基线**：`origin/main` @ `712f9c1`（已合并 `p53-bench-iter`、`cw-next-sec`）。
- **验收日期**：2026-12-14。
- **结论**：**通过**。新增 CLI 级告警生命周期回归、可选的月度
  `certwarden-ops-drill.timer`（包装脚本 + systemd unit + 安装器 + env 模板）与
  `RUNBOOK.md` §3.3 / `drill.md` §10.2 文档；默认安装行为不变，全量门禁与安装
  staging 冒烟均通过。

## 1. 范围

本次覆盖：

- **告警生命周期回归**：`cmd/warden-server/alerts_lifecycle_regression_test.go`
  通过真实 `alerts` 子命令（`ack → silence → silences → resolve → list`）覆盖
  进程重启边界。每个子命令自行打开/关闭 SQLite，验证状态跨进程可见、resolve 后
  不再出现在 firing 视图。
- **drill 自动化**：新增 `deploy/scripts/certwarden-ops-drill.sh`，把
  `deploy/ops-drill.sh` 包装为可定时运行的任务：
  - `flock` 防重入；每次运行独立 `run-<UTC>-<pid>/` 目录；
  - 仅当报告 `"ok": true` 且退出码为 0 时更新 `REPORT_DIR/latest`；
  - 按 `RETENTION_RUNS`（默认 8）清理旧运行目录；失败保留现场并非零退出；
  - `PROFILE`、`SKIP_BENCH`、`WARDEN_SERVER_BIN`、`GO`、`REPO_DIR` 等可由 env 覆盖。
- **可选定时器**：`certwarden-ops-drill.service` / `.timer`（每月 1 日 04:17 UTC，
  随机延迟 ≤15 分钟），以及 `deploy/examples/ops-drill.env.example`；
  `deploy/install.sh` 增加 `--with-ops-drill-timer`，默认不安装、不启用。
- **文档**：`docs/RUNBOOK.md` §3.3（安装、变量、报告、失败处置、与
  `make ops-regression` 的分工）、`docs/drill.md` §9 表格与 §10.2（定时演练）。
- **契约与冒烟**：`deploy/tests/p54_ops_contract_test.go` 锁定脚本/unit/安装器/
  文档/环境模板；`deploy/tests/install-smoke.sh` 增加“默认不安装、开启后齐全、
  env 为 0600、doctor 通过”的 staging 断言。

不覆盖：新增生产指标、调整告警阈值、真实 Prometheus/Alertmanager 部署、真实
ACME/DNS staging 验收、把定时器设为默认安装。

## 2. 默认安装为何不需要 Go 工具链

`ops-drill.sh` 只在两处调用 Go：没有 `--binary` 时现场编译 `warden-server`，以及
`SKIP_BENCH=0` 时跑基准 smoke。定时器默认 env 同时设置：

```text
WARDEN_SERVER_BIN=/usr/local/bin/warden-server
SKIP_BENCH=1
```

因此默认组合直接使用已安装二进制、跳过基准，unit 的 `ProtectHome=true` 不影响
运行。若运维显式把 `SKIP_BENCH` 改为 `0` 或清空 `WARDEN_SERVER_BIN`，需保证
`GO` 可用且 `GOCACHE` / `GOMODCACHE` 对服务可写；`RUNBOOK.md` §3.3 已写明。

## 3. Drilling 包装脚本实测

在仓库内用临时目录跑一次默认组合：

```bash
REPO_DIR=$PWD REPORT_DIR=$tmp/reports RETENTION_RUNS=2 SKIP_BENCH=1 \
  LOCK_FILE=$tmp/lock bash deploy/scripts/certwarden-ops-drill.sh
```

结果：

```text
certwarden-ops-drill: OK; profile=quick duration=2388ms
report=$tmp/reports/run-<UTC>-<pid>
latest -> $tmp/reports/run-<UTC>-<pid>
ops-drill.json: "ok": true, profile=quick, duration_ms=2365
```

## 4. 门禁结果

```text
gofmt -l .                    无输出
go build ./...                PASS
go vet ./...                  PASS
go test ./... -count=1        PASS
make docs-consistency         PASS
bash deploy/tests/install-smoke.sh
                              PASS（含 --with-ops-drill-timer staging 断言）
```

新增/更新的关键测试：

- `cmd/warden-server.TestAlertsLifecycleSurvivesReopen`
- `deploy/tests.TestP54AlertLifecycleCLI`
- `deploy/tests.TestP54ScheduledOpsDrill`

## 5. 变更文件

- `cmd/warden-server/alerts_lifecycle_regression_test.go`（新增）
- `deploy/scripts/certwarden-ops-drill.sh`（新增）
- `deploy/systemd/certwarden-ops-drill.service`（新增）
- `deploy/systemd/certwarden-ops-drill.timer`（新增）
- `deploy/examples/ops-drill.env.example`（新增）
- `deploy/tests/p54_ops_contract_test.go`（新增）
- `deploy/tests/install-smoke.sh`（增加 opt-in 断言）
- `deploy/install.sh`（`--with-ops-drill-timer` 及 env/脚本/unit/doctor 接线）
- `docs/RUNBOOK.md` §3.3、`docs/drill.md` §9/§10.2、`CHANGELOG.md`

## 6. 结论

- 告警生命周期从“函数级”补到“CLI + 进程重启级”，覆盖 ack/silence/resolve 的持久化
  边界。
- `make ops-regression` 仍是默认的手工/值班回归入口；需要无人值守证据时，可显式
  安装月度 `certwarden-ops-drill.timer`，默认安装与生产行为不变。
- 发布前仍以 `make ga-acceptance` 为准；本项用于 GA 后的月度运维与变更后复核。
