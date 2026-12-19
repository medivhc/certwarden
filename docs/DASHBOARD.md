# 证书到期看板

certwarden 的看板是一个**静态到期视图**：`serve` 从 SQLite 生成快照并原子发布 HTML/CSS/JS
与 `status.json`，不提供交互式后端。它和 `/metrics` 使用同一个 `dashboard.Evaluate`、同一
组阈值与同一时钟，因此页面 summary、逐证书剩余天数和 agent 漂移可以直接与 Prometheus
对账。

指标字段清单见 [`TELEMETRY.md`](TELEMETRY.md)；告警与 on-call 流程见
[`MONITORING.md`](MONITORING.md) 与 [`RUNBOOK.md`](RUNBOOK.md) §4.1。

## 1. 数据流

```text
SQLite (certificates / versions / agents / reports / renewals)
        │
        ▼
dashboard.Service.Build(now) ──► protocol.Snapshot
        │                              │
        │                              ├─ CLI: --json → stdout
        │                              └─ status.json
        ▼
dashboard.Service.Render ──► index.html styles.css app.js status.json
        │
        ▼
Publisher: dir | nexus-page-dir
        │
        ▼
serve refresh_interval / CLI --out / POST /v1/admin/dashboard/publish
```

实现位置：

- `internal/dashboard/dashboard.go`：快照构建、状态判定、内嵌资产渲染。
- `internal/dashboard/publisher.go`：目录原子写入、Nexus page dir 提交。
- `internal/dashboard/runner.go`：`serve` 周期刷新与发布指标。
- `cmd/warden-server/dashboard.go`：只读 CLI。
- `internal/api/admin.go`：`POST /v1/admin/dashboard/publish`。

## 2. 配置

```yaml
dashboard:
  enabled: true
  refresh_interval: "60s"          # 页面与 inventory 指标的统一刷新周期
  thresholds:
    warning: "720h"                # 30 天
    critical: "168h"               # 7 天
  redact_domains: false            # true 时仅发布域名的稳定哈希
  publish:
    mode: "dir"                    # dir（默认）或 nexus-page-dir
    dir: "/var/lib/certwarden/dashboard"
```

`enabled: true` 时：

- `refresh_interval` 必须为正；默认 `60s`。
- `warning`/`critical` 必须为正，且 `critical <= warning`；默认 `720h`/`168h`。
- `publish.dir` 必填，且 `serve` 必须可写。
- `mode` 只接受 `dir`、`nexus-page-dir`；`nexus-page-dir` 还要求 `anchor`，可选
  `commit_command` 与 `commit_timeout`（默认 30s）。

`enabled: false` 时不启动周期发布，admin publish 返回 503；CLI `dashboard --out` 仍可手工
生成页面。

`redact_domains: true`（默认 `false`）会在 `Build` 阶段把每张证书的 `primary_domain` 与
`names` 替换为 `sha256:<16 位十六进制>`：输入先去首尾空白并转小写，再取 SHA-256 的前 16
个十六进制字符，因此同一域名在多次刷新与各发布目标之间保持稳定、可用于跨快照对账，而
明文域名不会出现在 `status.json`、页面、`--json` 输出或 admin publish 响应中。空域名保持
为空字符串。该哈希**不加盐**，可被字典穷举还原域名，只用于避免在共享页面直接暴露明文；
`issuer`、证书 ID、agent 名称、续期错误文本与 `/metrics` 计数标签不受影响。同一开关可
通过 serve 配置 `dashboard.redact_domains` 或 CLI `--redact-domains` 指定。

示例配置见 [`deploy/examples/server.yaml`](../deploy/examples/server.yaml)。

## 3. 使用方式

### 3.1 CLI 生成

```bash
# 写入完整静态页（4 个文件，status.json 最后原子替换）
sudo warden-server dashboard --data-dir /var/lib/certwarden --out /var/lib/certwarden/dashboard

# 只输出 Snapshot JSON，便于脚本对账
sudo warden-server dashboard --data-dir /var/lib/certwarden --json

# 临时收紧阈值
sudo warden-server dashboard --out ./dashboard --warning 336h --critical 72h

# 共享页面时只发布域名哈希（稳定但可被字典穷举，不是匿名化）
sudo warden-server dashboard --out ./dashboard --redact-domains
```

要求 `--out` 或 `--json` 至少一个；`--warning`/`--critical` 必须为正且 critical 不大于
warning。CLI 不需要 master key，也不要求 `serve` 正在运行。

可运行的发布/对账演练：`make dashboard-drill`（`deploy/tests/dashboard-drill.sh`）在隔离
SQLite 数据目录中预置五种派生状态、多 SAN、续期记录与 agent 漂移，验证 `--json` 快照不变量、
`--out` 的 4 文件原子发布与 `status.json` 对账、`336h/72h` 阈值重分类以及缺参数/非法阈值/
缺失数据库拒绝，报告写入 `dist/dashboard-drill-<UTC>/dashboard-drill.{json,md}`。

### 3.2 serve 周期发布

`serve` 启动后立即发布一次，之后每个 `refresh_interval` 重建页面。发布失败只记录日志与
`certwarden_dashboard_publish_total{result="error"}`，不会停止服务或续期调度；下一周期
自动重试。

### 3.3 立即重建（admin socket）

```bash
curl --unix-socket /run/certwarden/admin.sock -sS -X POST \
  http://localhost/v1/admin/dashboard/publish | jq '.summary'
```

| 结果 | 含义 |
| --- | --- |
| `200` + `Snapshot` JSON | 已重建、渲染并发布成功 |
| `503` | 未配置 dashboard（`enabled: false` 或缺少 publisher） |
| `500` | 构建、渲染或发布失败；查看 `certwarden_dashboard_publish_total` 与服务日志 |

admin socket 仅本机可访问，权限由部署脚本设置为 `0600`。

## 4. status.json 结构

`Snapshot` 的 JSON 契约由 [`pkg/protocol`](../pkg/protocol/protocol.go) 锁定：

```json
{
  "generated_at": "2026-12-14T12:00:00Z",
  "summary": {
    "total": 12,
    "ok": 8,
    "warning": 2,
    "critical": 1,
    "expired": 0,
    "revoked": 1,
    "drift": 1
  },
  "certificates": [
    {
      "id": "cert_...",
      "primary_domain": "example.com",
      "names": ["example.com", "www.example.com"],
      "issuer": "Let's Encrypt",
      "not_after": "2027-03-01T00:00:00Z",
      "days_left": 77,
      "state": "ok",
      "current_version": 3,
      "last_renewal": {
        "id": "ren_...",
        "trigger": "scheduled",
        "status": "succeeded",
        "scheduled_at": "2026-12-01T00:00:00Z",
        "started_at": "2026-12-01T00:00:01Z",
        "finished_at": "2026-12-01T00:00:05Z"
      },
      "agents": [
        {
          "agent_id": "agt_...",
          "agent_name": "edge-1",
          "last_seen": "2026-12-14T11:59:00Z",
          "installed_version": 3,
          "fingerprint": "sha256:...",
          "reload_status": "ok",
          "reload_error": "",
          "drift": false
        }
      ]
    }
  ],
  "agents": [
    {
      "id": "agt_...",
      "name": "edge-1",
      "version": "v1.0.0",
      "last_seen": "2026-12-14T11:59:00Z",
      "installed_certificates": 4,
      "last_reload_status": "ok"
    }
  ]
}
```

### 4.1 summary

| 字段 | 含义 |
| --- | --- |
| `total` | 证书总数（含 revoked/expired） |
| `ok` | 未进入 warning/critical 且未过期/吊销 |
| `warning` | 剩余天数 `<= warning` 且 `> critical` |
| `critical` | 剩余天数 `<= critical` 且未过期 |
| `expired` | 存储状态为 expired，或 `NotAfter` 不晚于生成时间 |
| `revoked` | 存储状态为 revoked（优先级最高） |
| `drift` | 至少一个 agent 报告不同 current version 或 fingerprint 的证书数 |

状态优先级固定为 `revoked > expired > critical > warning > ok`。`days_left` 向上取整并
在过期时归零；`not_after` 为零时按 0 天处理。

### 4.2 certificates[]

| 字段 | 说明 |
| --- | --- |
| `id` / `primary_domain` | 证书主键与主域名 |
| `names` | SAN 列表；无记录时回退到主域名 |
| `issuer` | 签发 CA |
| `not_after` | UTC 到期时间 |
| `days_left` | 派生剩余天数（向上取整，最小 0） |
| `state` | 派生状态 |
| `current_version` | 当前不可变版本号 |
| `last_renewal` | 最近一次续期记录；无记录时省略 |
| `agents` | 该证书的逐 agent 安装状态，按 agent 名称/ID 排序 |

逐 agent 的 `drift` 判定：`installed_version != current_version`，或双方 fingerprint 均非空
且不相等。

### 4.3 agents[]

| 字段 | 说明 |
| --- | --- |
| `id` / `name` | agent 标识与显示名 |
| `version` | agent 上报的自身版本 |
| `last_seen` | 最近安装报告或 agent 心跳中的较晚时间 |
| `installed_certificates` | 该 agent 有安装报告的证书数 |
| `last_reload_status` | 最近一次报告的 reload 状态 |

## 5. 与 /metrics 对账

| 页面 | 指标 | 注意 |
| --- | --- | --- |
| `summary.ok/warning/critical/expired/revoked` | `certwarden_dashboard_certificates_total{state}` | 两次采集可能跨刷新周期 |
| `summary.drift` | `certwarden_dashboard_drift_total` | 同一证书多个 agent 漂移只计一次 |
| `summary.total` | `sum(certwarden_dashboard_certificates_total)` | 与存储状态计数口径不同 |
| `certificates[].days_left` | `certwarden_certificate_expiry_seconds{domain}` | `days_left = ceil(seconds/86400)`，已吊销证书无序列 |
| active/revoked agent 数 | `certwarden_agents_total{status}` | 与页面 `agents[]` 同源 |
| `agents[].last_seen` | `certwarden_agent_last_seen_seconds{agent}` | 已吊销 agent 无序列 |

```bash
DASHBOARD_DIR=${DASHBOARD_DIR:-/var/lib/certwarden/dashboard}

jq '.summary' "$DASHBOARD_DIR/status.json"
curl -fsS http://127.0.0.1:8443/metrics \
  | grep -E 'certwarden_dashboard_(certificates|drift)_total|certwarden_agents_total'
```

对账代码路径由 `internal/inventory` 与 `internal/integration` 的测试锁定；看板 summary 与
inventory gauge 必须来自同一 `dashboard.Evaluate`。

告警记录**不进入** `status.json`：该快照是对外协议契约，p55 不扩展其字段。告警状态通过
`certwarden_alerts_total{status}` 与 `certwarden_alert_silences_total` 暴露，供值班看板和
告警规则使用；需要查看具体告警时用 `warden-server alerts list`。

## 6. 发布与安全

- 目录模式使用“临时文件 + `fsync` + rename”，并按 `index.html`/`styles.css`/`app.js`
  再到 `status.json` 的顺序发布；读取方只会看到完整快照。
- 页面资产内嵌在二进制中，安装包不依赖源码目录。
- `nexus-page-dir` 在 `<dir>/<anchor>` 下发布，并可按配置执行 `commit_command`；命令超时
  按发布失败处理。
- 页面包含域名、issuer、agent 名称与安装状态，不包含私钥、token 或证书正文。发布目录与
  反向代理入口应按 [`DEPLOY.md`](DEPLOY.md) §6.3 限制访问。
- 页面是只读快照；ack/silence 等值班操作使用 [`alerts`](CLI.md) 命令，不在页面上执行。

## 7. 排障

| 现象 | 先看 | 处理 |
| --- | --- | --- |
| admin publish 返回 503 | `dashboard.enabled`、publisher 初始化日志 | 启用看板并配置 `publish.dir` |
| admin publish 返回 500 | 服务日志、发布目录权限/磁盘 | 修复目录写权限或磁盘空间 |
| `status.json` 的 `generated_at` 超过 2×`refresh_interval` | `certwarden_dashboard_publish_total{result="error"}` | 检查 publisher、Nexus commit 超时、目录挂载 |
| 页面与 `/metrics` 状态不一致 | 两次采集时间、`thresholds`、证书是否已吊销 | 等待一个刷新周期后重查；确认 `dashboard.thresholds` 一致 |
| 页面 days_left 与指标差 1 天 | 取整方式 | 页面向上取整，指标是精确秒数，属于正常误差 |
| agent 失联但页面仍有记录 | 页面保留最近报告，`agents_total` 才是当前 fleet | 以 `certwarden_agent_last_seen_seconds` 与 `agents_total` 为准 |

## 8. 契约与测试

| 测试 | 覆盖 |
| --- | --- |
| `internal/dashboard` 单元测试 | 状态优先级、阈值归一化、`days_left` 取整、快照排序、原子发布 |
| `internal/api/admin_dashboard_test.go` | 200/503/500 与 Snapshot 响应 |
| `internal/inventory` 与 `internal/integration` | 看板 summary、到期序列、agent 生命周期与 `/metrics` 对账 |
| `deploy/tests/p49_*` | 本文、指标清单与发布文档不漂移 |
| `make dashboard-drill` / `deploy/tests/p65_*` | 真实 `warden-server dashboard` 快照、原子发布、阈值与护栏 |
| `make docs-consistency` | OpenAPI、CLI 与运维文档契约 |

修改 `Snapshot` 字段时必须同步 `pkg/protocol`、OpenAPI（如涉及 admin 响应）、本页和
`internal/api` 的契约测试。
