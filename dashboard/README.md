# certwarden 看板静态页原型

`dashboard/` 是到期看板的**静态页面基线**：读取同目录下的 `status.json`，渲染证书到期、分发漂移和 agent 重载状态。无构建步骤、无 npm、无 CDN、无外部字体或脚本。

> 服务端 `internal/dashboard` 内嵌本目录的 `index.html`、`styles.css`、`app.js`，从 SQLite
> 生成 `status.json` 并原子发布到 page-dir；`warden-server dashboard --out DIR`、serve 的
> `dashboard.enabled` 刷新和 `POST /v1/admin/dashboard/publish` 都使用同一套资产。修改页面后
> 需同步 `internal/dashboard/assets/`。
> 示例数据中的域名、证书 ID、指纹均为虚构。

## 文件

| 文件 | 作用 |
|---|---|
| `index.html` | 页面骨架、汇总卡片、证书表、agent 表、CSP |
| `styles.css` | 深浅色主题、响应式布局、状态色；全部使用系统字体 |
| `app.js` | 读取 `status.json`、排序/筛选/搜索、行展开、自动刷新 |
| `status.json` | 示例数据，字段与 `pkg/protocol.Snapshot` 一致 |

## 与服务端的关系

| 入口 | 行为 |
|---|---|
| `warden-server dashboard --out DIR` | 从本地 SQLite 生成快照并写入四个文件 |
| `serve` + `dashboard.enabled` | 按 `refresh_interval` 周期性重建并发布 |
| `POST /v1/admin/dashboard/publish` | 通过本地 admin socket 立即重建 |

发布顺序固定为资产先、`status.json` 最后，读者不会看到半更新的页面。

## 本地预览

```bash
cd dashboard
python3 -m http.server 8080
# 打开 http://127.0.0.1:8080/
```

必须通过 HTTP 打开。浏览器禁止 `file://` 页面用 `fetch` 读取本地 JSON；直接双击 `index.html` 会显示明确的错误提示。任意静态服务器都可以，不要求 Python。

替换数据：用服务端生成的 `status.json` 覆盖本目录同名文件，刷新页面即可。生产发布时把 `index.html`、`styles.css`、`app.js`、`status.json` 一起放进 page-dir 锚点，例如：

```text
/srv/nexus/certwarden-dashboard/certwarden/
├── index.html
├── styles.css
├── app.js
└── status.json
```

## 功能

- **汇总卡片**：总数、健康、关注、严重、过期、吊销、漂移；点击卡片按状态筛选。
- **证书表**：按紧急程度/剩余天数/域名/到期时间/签发者排序；显示状态、剩余天数进度、到期日、签发者、当前版本、分发节点数、最近续期结果。
- **搜索与筛选**：匹配主域名、SAN、证书 ID、签发者、agent 名称；状态 chip 与搜索可叠加。
- **行展开**：查看全部 SAN、证书 ID、最近续期错误、每个 agent 的已安装版本/上报时间/重载状态。
- **agent 表**：最后上报时间、已安装证书数、最近重载；超过 12 小时标记离线。
- **自动刷新**：每 60 秒重新拉取 `status.json`（页面隐藏时暂停）；也可按 `R` 或点刷新按钮手动刷新。
- **深/浅色主题**：跟随系统偏好，手动切换后写入 `localStorage`。
- **可访问性**：键盘 `/` 聚焦搜索、`Esc` 清空/收起、表格 caption、状态 `aria-pressed`、焦点样式、`prefers-reduced-motion`。
- **安全**：CSP 限制为同源资源；所有快照字段通过 `textContent` 插入，不执行任何来自 JSON 的 HTML。

## 数据契约

`status.json` 对应 `pkg/protocol/protocol.go` 中的 `Snapshot`：

```json
{
  "generated_at": "2026-12-11T18:20:00Z",
  "summary": {
    "total": 9, "ok": 3, "warning": 3, "critical": 1,
    "expired": 1, "revoked": 1, "drift": 3
  },
  "certificates": [
    {
      "id": "cert_...",
      "primary_domain": "example.com",
      "names": ["example.com", "*.example.com"],
      "issuer": "Let's Encrypt",
      "not_after": "2027-03-10T12:00:00Z",
      "days_left": 89,
      "state": "ok",
      "current_version": 3,
      "last_renewal": { "id": "ren_...", "trigger": "schedule", "status": "success" },
      "agents": [
        {
          "agent_id": "agt_...", "agent_name": "vps-sg-1",
          "last_seen": "2026-12-11T18:19:00Z", "installed_version": 3,
          "fingerprint": "...", "reload_status": "ok",
          "reload_error": "", "drift": false
        }
      ]
    }
  ],
  "agents": [
    {
      "id": "agt_...", "name": "vps-sg-1", "version": "v0.1.0",
      "last_seen": "2026-12-11T18:19:00Z",
      "installed_certificates": 4, "last_reload_status": "ok"
    }
  ]
}
```

兼容性处理：

- 缺字段、`null`、时间格式异常不会让页面崩溃，按 `days_left` 或 `not_after` 推导状态。
- 汇总数字由前端按 `certificates[].state` 和 `agents[].drift`/重载失败重新统计，保证卡片数字与筛选结果一致；`summary` 仍保留在契约中供其他消费者使用。
- `state` 支持 `ok|warning|critical|expired|revoked`；未知值会按剩余天数回退。
- 状态阈值与设计文档一致：`ok > 30d`、`warning 8–30d`、`critical ≤ 7d`、`expired ≤ 0d`、`revoked` 独立状态。

## 与后端的集成建议

1. W-14 的 `Render` 输出 `status.json` 与本目录静态资源；把 `styles.css`、`app.js` 和模板化后的 `index.html` 用 `go:embed` 打包进 `warden-server`，避免部署时散落文件。
2. `Publisher` 写 page-dir 时采用“临时目录 + rename”原子替换，保留上一版；`status.json` 响应/文件使用 `no-store` 或短缓存。
3. 若由 Caddy/nginx 直接托管页面：

```caddy
# Caddy 片段：只读静态页，不代理 agent API
handle_path /certwarden/* {
    root * /srv/certwarden-dashboard/certwarden
    file_server
    header {
        Cache-Control "no-store"
        X-Content-Type-Options "nosniff"
        Referrer-Policy "no-referrer"
    }
}
```

4. 域名清单本身可能敏感；公网托管时加 basic auth、IP allowlist 或只经 Nexus 工作区 ACL 暴露，不要把 page-dir 与 agent API 混在同一公开域名下。

## 已知限制（原型范围）

- 只渲染当前快照，不展示历史趋势（`history.json` 留待后续）。
- 没有登录/权限；访问控制依赖 page-dir 的宿主（Nexus ACL、反向代理 basic auth）。
- 不自动发现数据地址，固定读取同目录 `status.json`。
- 依赖较新的浏览器特性（`fetch`、CSS `color-mix`）；现代 Chrome/Firefox/Safari 可用，旧浏览器会降级为无状态色但仍可读。
