# p36 post-GA 加固验收报告

- **分支**：`p36-post-ga-hardening`
- **验收基线**：`origin/main` @ `a3ce9f1`（p35 release notes 合入后）
- **复检基线**：`origin/main` @ `2b44807`（p36/p37 合入后）
- **验收日期**：2026-12-13
- **验收范围**：复查 GA 门禁遗留的 lint/安全扫描并修复；为 `v1.0.0` tag 准备可签字的发布清单
- **结论**：lint、代码安全扫描与依赖漏洞扫描均达到零告警；p37 合入后的门禁复检与
  CHANGELOG 修复已完成，`v1.0` tag 清单已补齐证据位，剩余限制见第 5 节。

## 1. 本次改动

| 领域 | 改动 |
|---|---|
| 静态分析 | 新增 `make lint`（staticcheck v0.8.2），清理 21 条 U1000/SA1019/SA1012/S1008/SA4006 告警 |
| 安全扫描 | 新增 `make security-scan`（gosec v2.30.0 + govulncheck v1.11.0），零告警策略与固定版本 |
| 安全修复 | TLS 证书 pin 时禁用会话恢复，避免 `VerifyPeerCertificate` 被复用会话绕过；修复 statfs 块大小校验并确认文件大小非负 |
| 依赖基线 | Go 1.26（`go 1.26.0` / `toolchain go1.26.12`）；升级 `x/net`、`x/crypto`、`x/text`、`x/sys`、`go-jose` |
| 风险抑制 | 38 处经复核的 G304/G202/G204/G117/G404/G703 使用 `#nosec <rule> -- 理由`，并由 `-nosec-require-justification -nosec-require-rules` 强制 |
| 发布门禁 | `make ga-acceptance` 与 CI 并入 `lint`、`security-scan`；`RELEASE-CHECKLIST.md` 增加命令、勾选项与证据位 |
| 契约保护 | 新增 `deploy/tests/post_ga_hardening_contract_test.go`，锁定工具版本、门禁接线、Go 基线、清单和本报告 |
| 门禁复检 | 在 p37 合入后的 `origin/main` 上复跑 build/vet/test、lint、security、告警生命周期与文档一致性；修复 p37-ops-iter 合并覆盖的 p37 CHANGELOG 条目 |
| tag 清单 | `RELEASE-CHECKLIST.md`/`docs/RELEASE.md` 增加“远端同名 tag 必须为空、已发布 tag 不得强制覆盖”的检查 |

## 2. 自动化门禁结果

| 门禁 | 命令 | 结果 |
|---|---|---|
| 格式 | `gofmt -l .` | 通过（无输出） |
| 静态检查 | `go vet ./...` | 通过 |
| 构建 | `CGO_ENABLED=0 go build ./...` | 通过 |
| 单元/集成测试 | `go test ./... -count=1` | 通过 |
| lint | `make lint` | 通过（staticcheck 零告警） |
| 安全扫描 | `make security-scan` | 通过（gosec 零告警；govulncheck 0 个可达漏洞） |
| 告警生命周期 e2e | `make alert-lifecycle-e2e` | 通过 |
| OpenAPI/文档一致性 | `make docs-consistency` | 通过 |
| race（改动相关包） | `go test -race ./internal/alerts ./internal/store ./internal/renewal ./internal/agent ./internal/acme` | 通过 |
| GA 门禁 | `make ga-acceptance` | 通过（lint + security + 生命周期 + 文档 + rotation + monitoring + deployment） |

### 2.1 安全扫描明细

govulncheck 在加固前报告 31 项（标准库与模块依赖），升级 Go 工具链和依赖后：

```text
No vulnerabilities found.
Your code is affected by 0 vulnerabilities.
This scan also found 1 vulnerability in packages you import and 0
vulnerabilities in modules you require, but your code doesn't appear to call
these vulnerabilities.
```

gosec 初始 40 项，处理方式：

| 规则 | 数量 | 处理 |
|---|---|---|
| G115 整数转换 | 2 | 1 修复（statfs 块大小增加正数校验）；1 复核并抑制（已确认 stat 文件大小非负） |
| G123 TLS 会话恢复 | 1 | 修复：`PinSHA256` 启用时设置 `SessionTicketsDisabled = true` |
| G404 弱随机数 | 3 | 复核：仅用于续期/同步 jitter 与重试退避，非安全随机 |
| G703 路径注入 | 3 | 复核：路径来自操作员配置或服务端数据库，且写入为 0600 |
| G304 文件路径变量 | 23 | 复核：配置、备份、恢复、密钥与状态文件的既定路径 |
| G202 SQL 片段拼接 | 5 | 复核：片段来自内部常量/占位符，值使用绑定参数 |
| G204 子进程参数 | 2 | 复核：执行操作员配置的 hook 或 DNS helper |
| G117 敏感字段序列化 | 1 | 复核：agent token 状态写入 0700 目录、0600 文件 |

所有抑制均带规则 ID 与理由，CI 使用 `-nosec-require-justification -nosec-require-rules`
拒绝裸 `#nosec`。

### 2.2 p37 合入后的复检

在 `origin/main` @ `2b44807` 上复跑门禁时，`deploy/tests` 的
`TestGAPolishDocsAndReport` 失败：p37-ops-iter 的合并提交 `2b44807` 在解决
`CHANGELOG.md` 冲突时覆盖了 p37 GA polish 条目，导致 CHANGELOG 缺少 `X-CW-Agent` 与
`docs/acceptance/p37-ga-polish.md`。本次恢复该条目并补充 p36 复检记录，随后
`go test ./... -count=1` 与 `make docs-consistency` 恢复通过。

本次复检未改动运行时代码，复跑了 build/vet/test、lint、security、告警生命周期 e2e 与
docs-consistency；rotation、monitoring、deployment 三项 drill 沿用原 p36 基线记录，
未重复执行。

`make ga-acceptance` 本次在隔离本地环境通过：4 worker × 3 轮轮换（含 CA 故障回退）、
Prometheus/Alertmanager 契约与三档真实投递、安装 → serve → 指标/admin → agent →
告警 → 优雅退出。报告写入 `dist/rotation-<UTC>/` 与 `dist/deploy-<UTC>/`，不进入仓库。

## 3. lint 修复清单

| 类别 | 处理 |
|---|---|
| U1000 未使用函数 | 删除 CLI 内部的 `run*`/`wrapUsage`/`runWithTracing`/`runWithConfig` 兼容包装及未使用的 `execCredentialsDoc` |
| SA1019 弃用 API | `dns01.GetRecord` → `GetChallengeInfo`；`tar.TypeRegA` → `tar.TypeReg`；去掉 `runtime.GOROOT`，改用显式 `GOROOT` 回退 |
| SA1012 nil context | webhook 清理与 fan-out 回滚统一使用 `context.Background()` |
| S1008 可简化分支 | `errors.As` 直接返回 |
| SA4006 未使用值 | 测试中首个 `errOut` 改为空白标识符，后续使用 `:=` 声明 |

## 4. v1.0 tag 准备

- [x] `VERSION` 保持 `v1.0.0`；本次不创建 tag，不直接修改 `main`。
- [x] `RELEASE-CHECKLIST.md` §1 增加 `make lint`、`make security-scan` 与证据位；
      §3 的 `ga-acceptance` 更新为七项门禁；一键速查同步。
- [x] `docs/RELEASE.md`、`docs/GA-ITERATION.md`、`docs/E2E-ACCEPTANCE.md`、`README.md`
      与 `docs/RELEASE-NOTES-GA.md` 同步 lint/安全门禁、Go 1.26 基线与本报告入口。
- [x] `CHANGELOG.md` 的 `[Unreleased]` 记录 p36 加固与依赖升级。
- [x] CI 在 race 测试后运行 `make lint` 与 `make security-scan`。
- [x] `RELEASE-CHECKLIST.md`/`docs/RELEASE.md` 增加 tag 前置校验：`git ls-remote --tags
      origin 'v1.0.0*'` 必须无输出；已发布 tag 禁止 `git tag -f`/`git push --force` 覆盖，
      需要修复时改用新的 patch 版本。
- [x] p37-ops-iter 合并覆盖的 p37 CHANGELOG 条目已恢复，p37 契约测试重新通过。
- [ ] 发布负责人在目标 commit 上重跑全部门禁，并按清单签署 tag 发布记录。

## 5. 已知限制

- `gosec` 是静态规则扫描，不等价于渗透测试或人工安全评审；高风险路径（认证、授权、
  master key、备份恢复）仍建议由安全复核人抽查。
- `govulncheck` 只报告可达调用链；未调用依赖漏洞仍会在升级依赖时被动清除。
- 真实公网 ACME/DNS staging 验收、dashboard 发布接线与生产回滚演练仍按
  [`p33-ga-rc.md`](p33-ga-rc.md) 第 6 节跟踪，本报告不替代这些签字。
- 工具版本固定但规则库会随版本变化；升级 `STATICCHECK_VERSION`/`GOSEC_VERSION`/
  `GOVULNCHECK_VERSION` 时必须重新跑门禁并更新本报告。

## 6. 签字

| 角色 | 姓名 | 结论 | 证据 |
|---|---|---|---|
| 验收执行 | cl-w05 | 通过 | 本文件 §2–§4 |
| 复核人 | | 待签 | |
| 发布负责人 | | 待签 | |

报告路径：`docs/acceptance/p36-post-ga-hardening.md`。
