# P42 运维迭代：看板与 telemetry 对账、RUNBOOK 补齐

- **分支**：`p42-ops-iter`
- **基线**：`origin/main` @ `f41a788`（已包含 p41/w43/p40）
- **验收日期**：2026-12-13
- **环境**：Linux 5.15 x86_64；`go1.26.12 linux/amd64`；隔离目录 `/tmp/opencode/p42`
- **结论**：**通过**。修复看板与 `/metrics` 的口径漂移，补齐 RUNBOOK 的周期演练与
  telemetry 对账章节。

本报告不覆盖真实公网 ACME、DNS 提供商、systemd 实机 timer 触发和 Prometheus/Alertmanager
实机路由；这些仍按 `REAL-ACME-SMOKE.md`、`DEPLOY.md` §7 与部署验收执行。

## 1. 看板数据准确性核对

复核对象：`dashboard.Evaluate`、`status.json`、`serve` 的指标刷新、Prometheus 规则和
`deploy/prometheus/README.md`。

### F1（高）`certwarden_certificate_expiry_seconds` 生产不产生

`ObserveCertificateExpiry` 只在 `internal/drill` 调用；`serve` 只刷新
`certwarden_certificates_total{status}`。结果：生产环境看板能从 SQLite 算出到期状态，
但 Prometheus 的到期规则没有逐证书序列，两边无法对账，到期告警也不会按真实证书触发。

**修复**：新增 `internal/inventory`，`serve` 按 `dashboard.refresh_interval` 读取
`ListCertificateExpiry`（id/主域名/NotAfter/状态/版本/指纹）并写入
`certwarden_certificate_expiry_seconds{domain}`。已吊销证书不进入到期序列，避免已吊销
证书继续触发到期告警；重复主域名取最早到期的一张。

### F2（中）看板派生状态在 `/metrics` 中不可见

看板 summary 使用 ok/warning/critical/expired/revoked，而
`certwarden_certificates_total{status}` 只有 active/revoked/expired，且 active 证书越过
NotAfter 后看板会显示 expired、指标仍是 active，无法直接核对。

**修复**：新增 `certwarden_dashboard_certificates_total{state}` 与
`certwarden_dashboard_drift_total`，每次刷新用与页面完全相同的 `dashboard.Evaluate`、
`dashboard.thresholds` 计算。`internal/inventory` 的对账测试会同时构建 dashboard
`Snapshot` 并逐项比较 summary 与写出的 gauge。

### F3（中）删除证书后指标序列残留

原指标注册表只支持单标签 `set`，证书记录删除后旧 `domain` 序列会一直保留。看板刷新则
不会显示已删除证书，导致 `/metrics` 比页面多出“幽灵”到期项。

**修复**：新增 `telemetry.Metrics.SetCertificateExpiries(map)`，整族替换
`certwarden_certificate_expiry_seconds`，删除的 domain 自然消失；测试覆盖“第二刷新为空”
场景。

### F4（低）监控文档仍写“待接线”

`deploy/prometheus/README.md` 与 `docs/MONITORING.md` §7 仍称到期指标待 `serve` 刷新、
看板指标待接线。已更新为实际状态，并补充 `sum by (state)` 对账查询、已吊销排除和取整说明。

## 2. RUNBOOK 缺失章节

`docs/RUNBOOK.md` 新增并把入口落到日常巡检：

- **§3.1 每周生命周期演练**：`certwarden-drill.timer` 的时间、env、报告保留、失败处理、
  与 `restore-drill` 的分工；命令可直接复制。
- **§4.1 到期看板与 telemetry 对账**：页面 summary、`certwarden_dashboard_certificates_total`、
  `certwarden_dashboard_drift_total`、逐证书 `days_left` 与 expiry 秒数的对账命令与判读；
  发布失败排查和发布目录权限提醒。
- **§5 故障速查**新增“看板未更新/发布失败”“看板与 `/metrics` 计数不一致”“到期指标缺失”
  三行。
- **§2 建议频率**把看板刷新/对账和 `certwarden-drill.timer` 最近结果纳入每日/每周巡检。

## 3. 回归测试

```bash
go test ./internal/inventory -count=1 -v
go test ./internal/store -run 'CertificateStatusCounts|ListCertificateExpiryProjection' -count=1
go test ./internal/dashboard ./internal/telemetry ./deploy/prometheus -count=1
go test ./deploy/tests -count=1
```

`TestRefreshMatchesDashboardSnapshot` 直接比较 inventory 投影与
`dashboard.Build` 的 summary，并逐证书检查 `days_left = ceil(expiry_seconds/86400)`；
`TestRefreshReplacesStaleSeries` 锁定删除证书后的整族替换。

运行时冒烟（2026-12-13 实际执行）：

```bash
warden-server drill --work-dir /tmp/opencode/p42/drill \
  --domain drill.example.test --json
# => {"ok": true, "domain": "drill.example.test", ...}

warden-server dashboard --data-dir /tmp/opencode/p42/drill/data --json \
  | jq '.summary'
# => {"total":1,"ok":1,"warning":0,"critical":0,"expired":0,"revoked":0,"drift":0}
```

部署后可用同一数据核对 `/metrics`：

```bash
curl -fsS http://127.0.0.1:8443/metrics \
  | grep -E 'dashboard_(certificates|drift)_total'
```

## 4. 门禁

| 门禁 | 结果 |
|---|---|
| `gofmt -l .` | 无输出 |
| `go build ./...` | PASS |
| `go vet ./...` | PASS |
| `go test ./... -count=1` | PASS |
| `make docs-consistency` | PASS |
| `deploy/pre-release-check.sh --allow-dirty` | PASS（仅脏树告警） |

## 5. 复现

```bash
export PATH=/usr/local/go/bin:$PATH GOTOOLCHAIN=go1.26.12
cd /home/appen/repos/certwarden   # 或你的仓库检出目录
go test ./internal/inventory ./internal/dashboard ./internal/store ./deploy/prometheus -count=1
make docs-consistency
```
