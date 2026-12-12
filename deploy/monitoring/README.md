# certwarden 监控栈

本目录是一套可直接启动的参考监控栈：

| 文件/目录 | 作用 |
|---|---|
| `prometheus.yml` | 抓取 certwarden `/metrics`、加载告警规则、指向 Alertmanager；blackbox 探测 `/readyz` |
| `alertmanager.yml` | 按 `tier=L1/L2/L3` 路由；inhibit 规则抑制低级重复通知 |
| `compose.yaml` | Prometheus + Alertmanager + receiver + blackbox exporter |
| `receiver/` | 参考 webhook sink，接受 certwarden 告警和 Alertmanager webhook v4 |

## 1. 启动

```bash
docker compose -f deploy/monitoring/compose.yaml up -d --build
curl -fsS http://127.0.0.1:9090/-/ready
curl -fsS http://127.0.0.1:9093/-/ready
curl -fsS http://127.0.0.1:19090/healthz
```

默认抓取 `host.docker.internal:8443/metrics`。启动 certwarden 前请按实际监听地址修改
`prometheus.yml` 的 `certwarden` 与 `certwarden-readyz` 目标；compose 已为 Linux 加上
`host.docker.internal:host-gateway` 映射。

receiver 会把每条通知写成 `received/alert-<UTC>-<seq>.json`，便于演练断言：

```bash
ls deploy/monitoring/received/
docker compose -f deploy/monitoring/compose.yaml down
```

## 2. 路由契约

- `tier="L3"` → `certwarden-oncall`，`repeat_interval: 1h`
- `tier="L2"` → `certwarden-chat`，`repeat_interval: 4h`
- `tier="L1"` → `certwarden-chat`，`repeat_interval: 12h`
- 同一 `scenario`/`service` 下，L3 抑制 L2/L1，L2 抑制 L1

这些约束由 `deploy/monitoring/config_test.go` 锁定；改路由时必须同步测试。
生产环境把 `receivers[].webhook_configs[].url` 换成真实的聊天/值班接收端。

## 3. 验证

```bash
make monitoring-integration
```

脚本会：

1. 运行 `go test ./deploy/monitoring ./deploy/monitoring/receiver`，校验抓取目标、
   规则文件、三级路由、inhibit 规则、compose 服务和 receiver Dockerfile；
2. 构建并启动 receiver，用真实 `warden-server alert-test` 投递 info/warning/critical；
3. 发送 Alertmanager webhook v4 payload，校验 receiver 识别并落盘；
4. 本机有 `amtool`/`promtool` 时追加官方配置/规则校验；
5. 本机有 `docker compose` 时执行 `docker compose config`，设置 `MONITORING_STACK=1`
   会直接启动整套栈。

告警规则、指标清单和故障场景见 [`../../docs/MONITORING.md`](../../docs/MONITORING.md)。
