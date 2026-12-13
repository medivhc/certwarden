# W43 下一迭代验收走查与缺口修复

- **分支**：`w43-next-iter`
- **基线**：`origin/main` @ `9181e2d`（已包含 w41/w42）
- **验收日期**：2026-12-13
- **环境**：Linux 5.15 x86_64；`go1.26.12 linux/amd64`；隔离目录 `/tmp/w43-quick`
- **结论**：**通过**。按“安装 → 配置 → 告警 → 恢复”走查发现 3 个缺口，全部修复并补回归测试。

本报告不覆盖真实公网 ACME、systemd/Caddy 实机切换、真实 Alertmanager 集群和跨主机灾备；
这些仍按 `REAL-ACME-SMOKE.md`、`DEPLOY.md` §7 与部署验收执行。

## 1. 走查矩阵

| 环节 | 命令 / 操作 | 期望 | 实测 |
|---|---|---|---|
| 构建 | `make build`、`warden-server/agent version` | 两个 `v1.0.0` | PASS |
| 安装 | `make verify-deployment`（staged install） | 安装 + doctor + 签发/续期 + serve + agent + 告警 + 退出 | PASS |
| 配置 | 按 `QUICKSTART` §5.1 写 `server.yaml`，启动 `serve` | admin socket、healthz/status 可用 | PASS |
| 证书生命周期 | `warden-server drill --work-dir ... --domain quickstart.example` | 8/8 步成功 | PASS |
| 校验 | `warden-server verify --data-dir ... --master-key ...` | `recovery check: OK` | PASS |
| 配置自检 | `warden-server doctor --config server.yaml --backup-dir ...` | 加载同一严格校验器 | PASS（1 条 0644 权限 WARN） |
| Agent 注册 | 创建 agent → `warden-agent enroll` → `once` | 注册成功并拉取 v2 证书 | PASS |
| Agent 预检 | `warden-agent status`、`doctor` | `enrolled: true`、`agent doctor: ok` | PASS |
| 告警自检 | `alert-test --list-scenarios`、`--dry-run`、真实本地 webhook | 6 个场景、payload 可解析、`webhook delivered` | PASS |
| 恢复 | `warden-server backup` → `restore-drill --master-key` | 恢复后 `recovery check: OK` | PASS |
| 端到端 | `make e2e-acceptance` | 安装/签发/续期/备份/恢复/告警全绿 | PASS |
| 失败保护 | 非空目录 `restore`、截断归档 `restore --force` | 拒绝覆盖/不破坏旧 DB | PASS |

> 本容器缺少 `groupadd`/`useradd`，`deploy/install.sh install` 的完整系统账户创建无法执行；
> 安装面由 `make verify-deployment` 的 staged install 与 `make e2e-acceptance` 覆盖。

## 2. 发现的缺口

### G1（高）注册名称不匹配会烧掉一次性 enroll token

复现：

```bash
# 配置里 agent_name 写错
warden-agent enroll --config wrong-name.yaml --token "$TOKEN"
# error: ... name does not match the enroll token
# 改对名称后重试同一 token：
warden-agent enroll --config right-name.yaml --token "$TOKEN"
# error: agent: server 401 unauthenticated
```

`distribution.Enroll` 先调用 `UseEnrollToken` 消费 token，再校验 `req.Name`；名称写错时
token 已标记 used，只能 revoke 旧 agent 后重建。

**修复**：`Store.UseEnrollToken` 增加 `expectedName` 参数，在消费 token 的同一事务内校验；
不匹配返回 `store.ErrEnrollNameMismatch`，事务回滚且 token 保持可用。服务层把它映射为
`400 name does not match the enroll token`。新增 store 单测与 HTTP 集成回归测试。

### G2（中）`distribution.encrypt_bundles=false` 静默无效

`DESIGN.md` 声称 dev 允许并打 warning、生产校验拒绝，但实现中 `EncryptBundles` 既未参与
校验，也未被 `distribution.Service` 使用（私钥始终密封）。`serve`/`doctor` 对
`encrypt_bundles: false` 直接放行，容易让运维误以为已关闭加密。

**修复**：字段改为 `*bool`，省略等同 `true`；显式 `false` 在配置校验阶段直接拒绝并提示
“agent bundles always seal the private key”。同时删除未使用的
`distribution.Options.EncryptBundles`，`DESIGN.md`、`DEPLOY.md`、`deploy/examples/server.yaml`
同步说明。新增默认开启与显式关闭被拒绝的配置测试。

### G3（中）agent 文件权限可被放宽到不安全值且 doctor 仍报 ok

复现：

```yaml
files:
  key_mode: "0644"
  cert_mode: "0666"
```

`warden-agent once` 成功，落盘 `privkey.pem` 为 `0644`、证书为 `0666`，`warden-agent doctor`
仍输出 `agent doctor: ok`。另外 `output_dir` 若已是 group/other 可写，doctor 也不会检查。

**修复**：

- `files.key_mode` 必须 owner-only（`0600` 或更严格）；
- `files.cert_mode` 禁止 group/other 可写（仍允许 world-readable）；
- `warden-agent doctor` 拒绝 group/other 可写的 `output_dir`；
- `docs/CLI.md` 与 `deploy/examples/agent.yaml` 同步约束。

新增配置加载测试与 doctor 回归测试（Unix 构建）。

## 3. 回归测试

```text
go test ./internal/store -run 'EnrollToken' -count=1
go test ./internal/config -run 'EncryptBundles|UnsafeFileModes' -count=1
go test ./internal/agent -run 'DoctorRejectsGroupWritableOutputDir' -count=1
go test ./internal/integration -run 'EnrollNameMismatchKeepsToken' -count=1
```

全部 PASS。修复后手工复跑：

- `warden-agent enroll` 名称写错 → 改对名称后同一 token 注册成功；
- `warden-server doctor`/`serve` 对 `encrypt_bundles: false` 返回 `[FAIL]` 与明确错误；
- `key_mode: "0644"` 与 `cert_mode: "0666"` 被配置校验拒绝。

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
cd /tmp/cw-w43

# 验收主链路
make build
./bin/warden-server drill --work-dir /tmp/w43-quick/drill --domain quickstart.example
./bin/warden-server verify --data-dir /tmp/w43-quick/drill/data \
  --master-key /tmp/w43-quick/drill/master.key
make verify-deployment
make e2e-acceptance

# 缺口回归
go test ./internal/store ./internal/config ./internal/agent ./internal/integration -count=1
```
