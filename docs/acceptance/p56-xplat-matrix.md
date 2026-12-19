# P56 验收：W-40 三平台矩阵补齐

- **验收对象**：Linux / Windows / Android（Termux）三平台矩阵的共享逻辑可测性与分发协议弱网行为。
- **分支**：`p56-xplat-matrix`（从 `origin/main` @ `23596e0` 新建）。
- **基线**：`origin/main` @ `23596e0`（已含 `p55-ops-capacity` 与 p39 revert）。
- **验收日期**：2026-12-19。
- **结论**：**通过**（Linux 主平台全量门禁 + windows/amd64、android/arm64 交叉编译/测试编译）。
  需要真实 Windows 主机或 Termux 设备的运行项仍保留为人工验收项，见 §3。

## 1. 目标与实现

W-40 已在 `fd48c2c` 落地 Windows 服务、Android/Termux 路径和跨平台构建；但三平台
专属实现此前大多无法在普通测试运行中触达，且 `fallback_url` 会把 POST 重放到备用端点，
与 [`docs/PLATFORMS.md`](../PLATFORMS.md) §5 “POST 不重试”的约定冲突。本轮补齐：

| 目标 | 实现 | 测试 |
|---|---|---|
| Termux 路径优先级规则可测 | 抽出 `resolveTermuxBase(PREFIX, HOME, err)`，`paths_android.go` 只调用它 | `config.TestResolveTermuxBasePrecedence` |
| Windows 钩子适配器可测 | 抽出纯函数 `windowsCommandSpec`，`command_windows.go` 只调用它 | `hooks.TestWindowsCommandSpec`、`TestWindowsCommandSpecEmptyArgv` |
| Windows `current` 镜像切换可测 | 抽出 `mirrorCurrentDir`，`current_windows.go` 复用 | `agent.TestMirrorCurrentDirReplacesExistingDirectory`、`TestMirrorCurrentDirFailurePreservesPreviousCurrent` |
| Windows 服务参数解析可测 | 把 `serviceConfigPath` / `hasFlag` 移到非 tagged 文件 | `main.TestServiceConfigPath`、`main.TestHasFlagExactToken` |
| `hooks_disabled` 真正不接线 | 抽出 `wireHooks`，`hooks_disabled` 时 installer 与 runner 都不接钩子 | `main.TestWireHooksHonorsHooksDisabled` |
| 弱网 fallback 不重放 POST | 仅 GET/HEAD 尝试 `fallback_url`；主端点 5xx 重试耗尽后切换到 fallback；POST 只发主端点 | `agent.TestClientFallbackRetriesGETPerEndpoint`、`TestClientPOSTDoesNotFailoverToFallback`、`TestClientRetriesGETOnTransientStatus`、`TestClientDoesNotRetryPOST` |
| ETag/304 与退避边界 | `FetchBundle` 发送 `If-None-Match` 并在 304 返回 `ErrNotModified`；退避延迟带 25% 上限抖动 | `agent.TestFetchBundleSendsETagAndHandlesNotModified`、`TestRetryWaitBackoffBounds` |

## 2. TDD 与验证

- 新增测试先暴露 `resolveTermuxBase`、`windowsCommandSpec`、`mirrorCurrentDir`、`serviceConfigPath`、
  `wireHooks` 不存在；补齐实现后全部通过。
- `TestClientFallbackRetriesGETPerEndpoint` 先暴露主端点 5xx 重试耗尽后不会进入 fallback 的缺陷；
  修复 `doWithHeaders` 的 transient 分支后通过。同时把 fallback 限制为 GET/HEAD，避免
  enroll/refresh/report/renew-request 等 POST 在备用端点重复执行。

```text
gofmt -l .                          无输出
go build ./...                      PASS
go vet ./...                        PASS
go test ./... -count=1              PASS
make cross-check                    PASS (windows/amd64, android/arm64)
make docs-consistency               PASS
deploy/pre-release-check.sh         PASS
```

`deploy/tests/platform_contract_test.go` 继续锁定 `docs/PLATFORMS.md`、CI 矩阵、Makefile
与发布脚本中的 Windows/Android 接线，并新增对 GET/HEAD fallback 说明的检查。

## 3. 仍属人工/真机验收的项

- Windows 原生 `go test ./...`（CI `windows-latest`）与真实 `service install/start/stop/uninstall`。
- Windows nginx/IIS/caddy 实际 reload 钩子与 `icacls` 私钥目录 ACL。
- Termux 真机 `enroll → doctor → once`、`state.json` 持久化与 `hooks_disabled` 运行结果。
- nexus 内网断网重连后的 `once` 幂等与真实弱网链路。

## 4. 变更文件

- `internal/config/paths_android.go`、`paths_termux.go`、`paths_termux_test.go`
- `internal/hooks/command_windows.go`、`command_windows_args.go`、`command_windows_args_test.go`
- `internal/agent/current_windows.go`、`current_mirror.go`、`current_mirror_test.go`
- `internal/agent/client.go`、`client_fallback_test.go`
- `cmd/warden-agent/service_windows.go`、`service_args.go`、`service_args_test.go`
- `cmd/warden-agent/run.go`、`hooks_wiring_test.go`
- `deploy/tests/platform_contract_test.go`
- `docs/PLATFORMS.md`、`CHANGELOG.md`
