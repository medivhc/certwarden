# p38 GA ops e2e 验收报告

- **分支**：`p38-ga-ops-e2e`
- **验收基线**：`origin/main` @ `2b44807`（p37 两支合入后）
- **验收日期**：2026-12-13
- **验收范围**：告警生命周期（ack/silence/recovery）e2e ≥3 场景；on-call 升级决策树落地为
  `docs/runbook-alert-escalation.md`
- **结论**：场景矩阵、决策树文档与门禁接线全部通过；构建、静态检查、全量测试、lint、安全扫描、
  告警生命周期 e2e 与文档一致性均绿。剩余限制见第 5 节。

## 1. 本次改动

| 领域 | 改动 |
|---|---|
| 告警 e2e 场景矩阵 | 新增 `internal/alerts/e2e_scenarios_test.go`：每个场景独立 SQLite + HTTP webhook + 模板 + 可注入时钟 |
| ack 场景 | `TestLifecycleScenarioAckEscalationAndRestart`：ack 抑制同级、重启后仍生效、severity 升级清除 ack、旧档位静默关闭 |
| silence 场景 | `TestLifecycleScenarioSilenceRecoveryAndExpiry`：静默抑制 firing、恢复通知照常投递、静默到期后新 firing 重新打开 |
| renewal 场景 | `TestLifecycleScenarioRenewalRecoveryAndReopen`：ack 后仍发送 `renewal.recovered`，再次失败重新打开并清除 ack |
| 跨档位场景 | `TestLifecycleScenarioCrossTierSilentSupersede`：旧档位静默关闭、离开窗口只发一次恢复、重复 reconcile 不重复通知 |
| 门禁 | `make alert-lifecycle-e2e` 从仅跑 `TestLifecycleEndToEnd` 扩展为 `-run 'TestLifecycle'`，覆盖基线链路 + 4 个场景；p33/p37 契约测试同步 |
| on-call 文档 | 新增 [`docs/runbook-alert-escalation.md`](../runbook-alert-escalation.md)：60 秒判断、L1/L2/L3 时限、决策树、ack/silence/recovery/resolve 操作、升级证据与常见误操作 |
| 文档入口 | `RUNBOOK.md` §5.1、`alerting.md` §2.5/§4.4、`CLI.md` §10.1、`README.md` 文档索引与
  `RELEASE-NOTES-GA.md` 均链接独立决策树 |
| 契约保护 | 新增 `deploy/tests/p38_ops_e2e_contract_test.go`，锁定场景数量、真实栈、文档入口与报告要素 |

## 2. 告警生命周期场景矩阵

| 场景 | 测试 | 覆盖点 |
|---|---|---|
| 基线链路 | `TestLifecycleEndToEnd` | firing → 去重 → ack → 升级 → silence → recovery → renewal recovery → repeat/prune |
| ack + 重启 | `TestLifecycleScenarioAckEscalationAndRestart` | ack 持久化、同级抑制、升级清除 ack、旧档位静默关闭、repeat tick |
| silence + recovery | `TestLifecycleScenarioSilenceRecoveryAndExpiry` | 空过滤器拒绝、静默抑制 firing、恢复绕过静默、到期失效、resolved 重新打开 |
| renewal recovery | `TestLifecycleScenarioRenewalRecoveryAndReopen` | ack 不阻断恢复、`renewal.recovered`、再次失败 reopen、清除旧 ack |
| 跨档位 | `TestLifecycleScenarioCrossTierSilentSupersede` | 旧档位静默 resolved、只发一次恢复、最高档位规则保留、重复 reconcile 幂等 |

每个场景都通过真实 HTTP 接收端断言 `certwarden.alert/v1` payload，并直接读取 SQLite
`alert_state` / `alert_silences` 校验持久化状态，不使用内存假实现。

## 3. 自动化门禁结果

| 门禁 | 命令 | 结果 |
|---|---|---|
| 格式 | `gofmt -l .` | 通过（无输出） |
| 静态检查 | `go vet ./...` | 通过 |
| 构建 | `CGO_ENABLED=0 go build ./...` | 通过 |
| 单元/集成测试 | `go test ./... -count=1` | 通过 |
| lint | `make lint` | 通过（staticcheck 零告警） |
| 安全扫描 | `make security-scan` | 通过（gosec 零告警；govulncheck 0 个可达漏洞） |
| 告警生命周期 e2e | `make alert-lifecycle-e2e` | 通过（基线 + 4 个场景） |
| OpenAPI/文档一致性 | `make docs-consistency` | 通过 |
| 发布自检 | `deploy/pre-release-check.sh --allow-dirty` | 通过（12 项，仅脏树告警） |

## 4. 文档与发布清单

- [x] `docs/runbook-alert-escalation.md` 覆盖 ack/silence/recovery、L1/L2/L3 时限、升级证据与
      “不要用 resolve 代替恢复验证”。
- [x] `RUNBOOK.md` §5.1 标注独立可打印版并保持同步。
- [x] `alerting.md` §2.5/§4.4、`CLI.md` §10.1、`README.md` 文档索引已加入口。
- [x] `CHANGELOG.md`、`docs/RELEASE-NOTES-GA.md`、`docs/GA-ITERATION.md`、
      `docs/E2E-ACCEPTANCE.md`、`RELEASE-CHECKLIST.md` 已记录 p38。
- [x] `make alert-lifecycle-e2e` 同时覆盖基线与 4 个场景。
- [ ] 发布负责人在目标 commit 上重跑全部门禁并签署记录。

## 5. 已知限制

- 场景测试使用注入时钟和本地 HTTP 接收端，不替代真实公网 ACME/DNS staging 验收；后者仍需按
  [`REAL-ACME-SMOKE.md`](../REAL-ACME-SMOKE.md) 执行。
- 恢复事件为信息级（`severity=info`），用于确认修复生效；它不是事故等级，也不替代
  `check --json` / `/metrics` 证据。
- Prometheus 的 L3 inhibit L1/L2 由 Alertmanager 负责；webhook 通道没有自动抑制，仍需
  `ack`/`silence` 人工去重。
- 本文档不改变 `serve` 的告警状态机，只补测试与值班文档。

## 6. 复现命令

```bash
go build ./...
go vet ./...
go test ./... -count=1
make alert-lifecycle-e2e
make lint
make security-scan
make docs-consistency
deploy/pre-release-check.sh --allow-dirty
go test ./internal/alerts -run 'TestLifecycleScenario' -count=1 -v
go test ./deploy/tests -run 'P38|GARCGateWiring|GAPolishGates' -count=1
```

## 7. 签字

| 角色 | 姓名 | 日期 | 结论 |
|---|---|---|---|
| 验收执行 | ________________ | __________ | __________ |
| 复核 | ________________ | __________ | __________ |
| 发布负责人 | ________________ | __________ | __________ |
