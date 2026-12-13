# P41 运维迭代：演练常态化、生命周期边界与到期看板

- **分支**：`p41-ops-dashboard`
- **基线**：`origin/main` @ `d9a48cb`（已包含 P40/w43）
- **验收日期**：2026-12-13
- **环境**：Linux 5.15 x86_64；`go1.26.12 linux/amd64`；隔离目录 `/tmp/opencode/p41`
- **结论**：**通过**。完成生命周期演练的安装级定时任务、证书生命周期边界用例，以及此前
  完全未实现的静态到期看板（生成、发布、serve 刷新、admin 触发）。

本报告不覆盖真实公网 ACME、DNS 提供商、systemd 实机 timer 触发和正式 Caddy 反代切换；
这些仍按 `REAL-ACME-SMOKE.md`、`DEPLOY.md` §7 与部署验收执行。

## 1. 范围与结果

| 方向 | 交付 | 结果 |
|---|---|---|
| 运维演练常态化 | `deploy/scripts/certwarden-drill.sh`、`certwarden-drill.{service,timer}`、`drill.env` 模板与 install 接线 | PASS |
| 证书生命周期边界 | 到期规则负天数归零、alert/renewal/certrepo 边界用例 | PASS |
| 状态看板完善 | `internal/dashboard` 构建/渲染/原子发布、`warden-server dashboard`、serve 周期刷新、admin publish、OpenAPI/契约 | PASS |

## 2. 到期看板（此前完全未实现）

`internal/dashboard` 原先所有入口返回 `ErrNotImplemented`。本次实现：

- **构建**：`DataSource` 读取 `ListCertificates`/`ListCertificateNames`/`ListAgents`/
  `ListRenewals`/`ListReports`，生成 `protocol.Snapshot`。
- **状态派生**：`revoked` > `expired`（状态或 `NotAfter <= now`）>
  `critical`（`daysLeft <= critical`）> `warning`（`<= warning`）> `ok`；
  `daysLeft` 向上取整并在过期时归零。
- **漂移**：agent 上报版本或指纹与证书当前版本不一致即标记 `drift`，摘要按“至少一个
  agent 漂移”的证书计数。
- **渲染**：内嵌 `index.html`/`styles.css`/`app.js`，与 `dashboard/` 视觉基线一致；
  `status.json` 由快照生成。
- **发布**：`DirPublisher` 逐文件临时文件 + rename，`status.json` 最后写入；
  `NexusPageDirPublisher` 额外校验 `anchor` 越界并在超时内运行 `commit_command`。
- **入口**：
  - `warden-server dashboard --out DIR [--json] [--warning/--critical]`；
  - `serve` 在 `dashboard.enabled: true` 时按 `refresh_interval` 周期发布；
  - `POST /v1/admin/dashboard/publish` 立即重建并返回 `Snapshot`。
- **契约**：OpenAPI 新增 `Snapshot`/`Summary`/`CertRow`/`AgentCertStatus`/`AgentRow`/
  `Renewal` 六个 schema，`contract-audit.md` 同步为 34 个 schema。

运行时验证（使用 drill 生成的临时数据库）：

```text
certificates: total=1 ok=1 warning=0 critical=0 expired=0 revoked=0 drift=0
generated_at: 2026-12-13T10:51:03Z
```

`--out` 目录写入 `app.js`、`index.html`、`status.json`、`styles.css` 四个文件；
`--json` 输出可被 `json.Unmarshal` 回读的 `Snapshot`。

## 3. 生命周期演练常态化

`deploy/install.sh install` 现在安装：

- `/usr/local/sbin/certwarden-drill.sh`；
- `/etc/certwarden/drill.env`（已存在则保留）；
- `certwarden-drill.service` / `certwarden-drill.timer` 并 enable。

脚本行为：

- `flock` 防止与手工演练重叠；
- 每次运行目录 `run-<UTC>-<pid>`，报告原子写入 `reports/drill-<UTC>-<pid>.json`；
- 仅当退出码为 0 且报告 `"ok": true` 才成功，失败保留现场并非零退出；
- 成功运行后按 `RETENTION_RUNS`（默认 8）清理最旧运行。

运行时验证：连续运行 3 次、`RETENTION_RUNS=2` 后只保留 2 份报告和 2 个运行目录；
用失败 stub 验证非零退出且保留唯一证据目录。

## 4. 证书生命周期边界

- `alerts.EvaluateExpiry` 对 `now` 之后已过期的证书把 `daysLeft` 归零，避免负天数进入
  告警标题；补“恰好当前时刻/已过期 72h”用例。
- 续期调度：恰好命中 30d 窗口调度、超出 1 秒不调度；agent 请求 8d 被限流、7d 可越过。
- 签发校验：`NotAfter == now` 被拒绝、剩余 1 秒可接受；`NotBefore` 恰好等于 5 分钟
  skew 可接受、超出 1 秒被拒绝。

## 5. 门禁

| 门禁 | 结果 |
|---|---|
| `gofmt -l .` | 无输出 |
| `go build ./...` | PASS |
| `go vet ./...` | PASS |
| `go test ./... -count=1` | PASS |
| `make docs-consistency` | PASS |
| `bash deploy/tests/install-smoke.sh` | PASS |
| `deploy/pre-release-check.sh --allow-dirty` | PASS（仅脏树告警） |

## 6. 复现

```bash
export PATH=/usr/local/go/bin:$PATH GOTOOLCHAIN=go1.26.12
cd /tmp/cw-p41

make build
./bin/warden-server drill --work-dir /tmp/p41/drill --domain drill.example.test
./bin/warden-server dashboard --data-dir /tmp/p41/drill/data --out /tmp/p41/page
./bin/warden-server dashboard --data-dir /tmp/p41/drill/data --json

go test ./internal/dashboard ./internal/alerts ./internal/renewal ./internal/certrepo \
  ./internal/api ./internal/config ./deploy/tests -count=1
make docs-consistency
```
