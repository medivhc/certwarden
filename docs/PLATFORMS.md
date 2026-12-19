# 平台支持：Linux / Windows / Android（Termux）

> 范围：`warden-server` 只交付 Linux（VPS）；`warden-agent` 与 Linux 同级支持 Windows 和 Android（arm64）。
> CI 矩阵见 [`.github/workflows/ci.yml`](../.github/workflows/ci.yml)：Linux 跑完整门禁，Windows 原生跑测试，Android 交叉编译二进制和全部测试包。

## 1. 支持矩阵

| 组件 | Linux | Windows | Android / Termux |
| --- | --- | --- | --- |
| `warden-server` | ✅ 主目标（systemd + Unix socket） | ❌ 不交付 | ❌ 不交付 |
| `warden-agent` | ✅ | ✅ Windows 服务 | ✅ Termux（arm64） |
| 加固 | ✅ 交叉编译 | ✅ 原生测试 + 交叉编译 | ✅ 交叉编译 + 测试编译 |
| cgo | 不需要 | 不需要 | 不需要 |
| 重载钩子 | systemd / 服务 reload | 直接 exe、`.bat`/`.cmd`、PowerShell | 默认关闭，按需开启 |

`go.mod` 使用纯 Go 的 `modernc.org/sqlite`，两个平台都保持 `CGO_ENABLED=0`。Unix 专属操作（目录 `fsync`、`current` 符号链接、信号集合）已隔离在带构建标签的小文件中：

- `internal/platform/sync_unix.go` / `sync_windows.go`
- `internal/agent/current_unix.go` / `current_windows.go`
- `cmd/warden-agent/signals_unix.go` / `signals_windows.go`
- `internal/hooks/command_unix.go` / `command_windows.go`

## 2. 构建与验证

```bash
# 本机完整门禁
make check

# Windows + Android 交叉编译、vet、测试编译（Linux 上执行）
make cross-check

# 单平台手工构建
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -o bin/warden-agent.exe ./cmd/warden-agent
CGO_ENABLED=0 GOOS=android GOARCH=arm64 go build -o bin/warden-agent-android-arm64 ./cmd/warden-agent

# 发布包：Linux 服务端 + Windows/Android agent
make release-platforms RELEASE_OUT=dist
```

Windows 测试在 `windows-latest` 原生执行；Android 测试二进制无法在 glibc 主机运行，因此 CI 编译全部测试包，运行时验收在 Termux 完成（见 §4）。

## 3. Windows

### 3.1 默认路径

| 用途 | 默认值 |
| --- | --- |
| 配置 | `C:\ProgramData\certwarden\agent.yaml` |
| 状态/密钥 | `C:\ProgramData\certwarden\agent-state` |
| 证书输出 | `C:\ProgramData\certwarden\certs` |

可以在 YAML 中覆盖 `state_dir` / `output_dir`。Windows 上这两个字段仍必须是绝对路径（例如 `D:\certwarden\state`）。

### 3.2 安装为服务

`warden-agent` 原生实现了 Windows 服务控制（`svc.Run` + `mgr`），不需要 WinSW/NSSM：

```powershell
# 以管理员身份运行（二进制先放到最终位置）
Copy-Item .\warden-agent.exe C:\ProgramData\certwarden\warden-agent.exe
.\warden-agent.exe service install --config C:\ProgramData\certwarden\agent.yaml
.\warden-agent.exe service start
.\warden-agent.exe service status
.\warden-agent.exe service stop
.\warden-agent.exe service uninstall
```

也可以使用仓库脚本完成目录、配置和 ACL 初始化：

```powershell
powershell -ExecutionPolicy Bypass -File deploy\windows\install-agent.ps1 `
  -Binary .\warden-agent.exe `
  -Config .\deploy\windows\agent.example.yaml
```

服务名固定为 `certwarden-agent`，启动类型为自动（延迟启动），执行 `warden-agent run --config <安装时的路径>`。`service install/uninstall/start/stop` 需要管理员权限。

**日志**：服务模式没有控制台。需要持久日志时用 `sc.exe` 包装输出，或在 `warden-agent run` 外层使用 Windows 事件日志/文件重定向；agent 不记录私钥或 token。

### 3.3 文件权限（ACL）

Windows 忽略 Unix mode 的 group/other 位。安装证书后应使用 ACL 收敛私钥：

```powershell
$root = 'C:\ProgramData\certwarden'
icacls $root /inheritance:r
icacls $root /grant:r 'SYSTEM:(OI)(CI)F' 'Administrators:(OI)(CI)F'
icacls "$root\agent-state" /grant:r 'SYSTEM:(OI)(CI)F' 'Administrators:(OI)(CI)F'
icacls "$root\certs" /grant:r 'SYSTEM:(OI)(CI)F' 'Administrators:(OI)(CI)F'
```

`files.key_mode: "0600"` 仍会被解析和校验，但 Windows 的最终访问控制以 ACL 为准。不要给 `Users` 或 `Everyone` 授予证书私钥目录读权限。

### 3.4 `current` 目录差异

Linux 使用相对符号链接 `current -> <version>`，切换是原子的。Windows 普通服务账号通常没有创建符号链接的权限，因此 agent 把版本目录**复制**为真实的 `current` 目录，再删除旧目录并重命名：

- 失败时保留旧 `current`，不会留下半个版本；
- Windows 不能原子替换非空目录，切换瞬间存在极短窗口，正在读取 `current` 的进程可能收到“文件不存在”；
- 需要真正的原子切换时，可给服务账号授予 `SeCreateSymbolicLinkPrivilege` 并自行替换 `internal/agent/current_windows.go`，或在 IIS/nginx 中直接引用 `<cert_id>\<version>\` 路径。

### 3.5 重载钩子（nginx / IIS / caddy）

钩子仍是本地 argv 数组，服务端无法下发命令。Windows 适配规则：

- `.exe` 直接执行；
- `.bat` / `.cmd` 通过 `cmd.exe /D /C` 执行；
- `.ps1` 通过 `powershell.exe -NoProfile -NonInteractive -ExecutionPolicy Bypass -File` 执行。

示例（`agent.yaml`）：

```yaml
hooks:
  - name: "validate-nginx"
    command: ["C:\\nginx\\nginx.exe", "-t"]
    timeout: "15s"
    on: ["validate"]
  - name: "reload-nginx"
    command: ["C:\\nginx\\nginx.exe", "-s", "reload"]
    timeout: "30s"
    on: ["issued", "renewed", "changed"]

  - name: "reload-iis"
    command: ["powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
              "-File", "C:\\certwarden\\reload-iis.ps1"]
    timeout: "60s"
    on: ["issued", "renewed", "changed"]

  - name: "reload-caddy"
    command: ["C:\\caddy\\caddy.exe", "reload", "--config", "C:\\caddy\\Caddyfile"]
    timeout: "30s"
    on: ["issued", "renewed", "changed"]
```

`reload-iis.ps1` 示例（按站点/应用池调整）：

```powershell
Import-Module WebAdministration
Restart-WebItem 'IIS:\Sites\Default Web Site'
# 或只回收应用池：
# Restart-WebAppPool 'DefaultAppPool'
```

IIS 场景建议把证书 PFX/绑定更新与 agent 的落盘路径解耦：agent 只负责写 PEM 文件，由 PowerShell 钩子转换为 PFX 并更新绑定。`iisreset` 会重启整个 IIS，生产优先使用站点/应用池级重载。

**不要**把 hook 配置成 `["cmd", "/c", <拼接字符串>]`；保持 argv 形式，避免证书域名等外部内容进入命令行解释器。

## 4. Android / Termux

### 4.1 安装

```bash
pkg update
pkg install -y golang curl tar
# 方式 A：在 Termux 内构建（arm64）
CGO_ENABLED=0 GOOS=android GOARCH=arm64 \
  go build -trimpath -o "$PREFIX/bin/warden-agent" ./cmd/warden-agent

# 方式 B：分发仓库/nexus 里的预编译包（推荐，见 §4.4）
curl -fLO https://<nexus>/certwarden-v1.0.0-android-arm64.tar.gz
sha256sum -c SHA256SUMS
tar -xzf certwarden-v1.0.0-android-arm64.tar.gz -C "$PREFIX/opt"
ln -sf "$PREFIX/opt/certwarden-v1.0.0-android-arm64/bin/warden-agent" "$PREFIX/bin/warden-agent"
```

### 4.2 默认路径

Termux 未 root，默认值全部落在 `$PREFIX`（私有应用目录）：

| 用途 | 默认值 |
| --- | --- |
| 配置 | `$PREFIX/etc/certwarden/agent.yaml` |
| 状态/密钥 | `$PREFIX/var/lib/certwarden-agent` |
| 证书输出 | `$PREFIX/etc/certwarden/certs` |

`PREFIX` 未设置时回退到 `$HOME/.certwarden/...`。示例配置见 [`deploy/termux/agent.example.yaml`](../deploy/termux/agent.example.yaml)。

### 4.3 运行与自启

```bash
warden-agent enroll --config "$PREFIX/etc/certwarden/agent.yaml" --token "$TOKEN"
warden-agent doctor --config "$PREFIX/etc/certwarden/agent.yaml"
warden-agent once   --config "$PREFIX/etc/certwarden/agent.yaml"

# 常驻：termux-services（sv）或 cron；先申请唤醒锁
pkg install termux-services cronie
termux-wake-lock
sv-enable warden-agent   # 需要把启动脚本放到 $PREFIX/var/service/warden-agent/run
```

`run` 的启动脚本示例：

```sh
#!/data/data/com.termux/files/usr/bin/sh
exec warden-agent run --config "$PREFIX/etc/certwarden/agent.yaml"
```

Android 会杀掉后台进程；长期运行需要关闭电池优化、使用 `termux-wake-lock`，并接受移动网络切换导致的短暂离线。

### 4.4 分发协议与 nexus 内网路径

- agent 只访问 `server_url`（Nexus overlay 地址）和可选 `fallback_url`；不依赖 Android 应用商店。
- 内网分发：把 `certwarden-*-android-arm64.tar.gz` 与 `SHA256SUMS` 发布到 Nexus 工作区/制品库，Termux 侧用 `curl` 拉取后 `sha256sum -c` 再解包；也可用 `adb push` 到设备后本地安装。
- 移动网络优先使用 Nexus 内网地址，公网 `fallback_url` 仅作为逃生通道；日志会标出实际使用的 transport。
- 弱网/移动网络的退避策略见 §5。

### 4.5 关闭重载钩子

Android 没有 systemd，通常也没有需要 reload 的本地服务。默认示例配置设置：

```yaml
hooks_disabled: true
```

也可以在单次运行时关闭（仍会校验并安装证书）：

```bash
warden-agent once --config ... --no-hooks
# 或
CERTWARDEN_NO_HOOKS=1 warden-agent run --config ...
```

只有在确实需要（例如 Termux 内跑 nginx/caddy）时才配置 hooks；`.ps1` 规则不适用于 Android，shell 脚本需自行保证可执行且路径在 `$PREFIX` 内。

## 5. 弱网与移动网络的退避策略

分发协议（agent → server）在弱网下的行为：

1. **幂等 GET 请求**（`/healthz`、证书列表、bundle 拉取）最多尝试 3 次，指数退避 `0.5s → 1s → 2s`，单次上限 5s，并加入最多 25% 抖动。仅对网络错误、HTTP 429 和 5xx 重试。
2. **POST 不自动重试**：enroll token、refresh token 轮换、安装报告和续期请求都可能有非幂等副作用。失败由下一轮同步重试，避免重复消耗一次性 token。
3. **fallback**：仅幂等 GET/HEAD 请求在主 `server_url` 失败后尝试 `fallback_url`，每个端点独立执行上述重试；POST（enroll/refresh/报告/续期请求）始终只发往主端点，不会因主端点 5xx/超时自动改发 fallback。
4. **bundle 断点语义**：`If-None-Match`/ETag 命中返回 304，弱网恢复后不会重复下载未变化的大包；已安装版本记录在 `state_dir`，重跑 `once` 是安全的。
5. **同步循环失败退避**：成功按 `check_interval + jitter` 等待；连续失败按 `30s → 1m → 2m → 4m → 8m → 16m → 32m → 1h` 重试，上限为 1h，且不超过 `check_interval`。恢复后立即回到正常节奏。
6. **401/403**：401 先刷新一次 token，仍失败则停止高频重试并保留旧证书（避免服务中断）；403 跳过未授权证书，不删除本地文件。
7. **时钟偏差**：每次刷新记录 `server_time` 偏移；偏差过大时按服务端时间签名，日志/看板告警。移动设备应开启网络自动对时。

建议：

- 移动网络把 `check_interval` 调到 `6h` 左右、`jitter` 保留 `10m`，避免整点拥塞；
- 证书临近过期（`renew_before`）时不要拉长 `check_interval`；
- 内网 Nexus 不稳定时配置 `fallback_url`，但不要把公网地址当作主路径；
- 关注 `consecutive_failures` 日志字段和安装报告中的 `reload_status`。

## 6. 与 Linux 的差异速查

| 项目 | Linux | Windows | Android/Termux |
| --- | --- | --- | --- |
| 服务管理 | systemd | 原生 SCM（`service` 子命令） | termux-services / cron |
| 默认配置 | `/etc/certwarden/agent.yaml` | `C:\ProgramData\certwarden\agent.yaml` | `$PREFIX/etc/certwarden/agent.yaml` |
| `current` 切换 | 原子符号链接 | 复制目录，短窗口非原子 | 原子符号链接 |
| 文件权限 | mode 0600/0700 | ACL（SYSTEM/Administrators） | Termux 私有目录 |
| 信号 | SIGINT/SIGTERM | Ctrl+C + SCM Stop/Shutdown | SIGINT/SIGTERM |
| 钩子 | 直接 argv / systemctl | exe、cmd.exe、PowerShell | 默认禁用 |
| 路径大小写 | 区分 | 不区分 | 区分 |
| `admin.sock` | Unix socket | 不适用（server 不交付） | 不适用（server 不交付） |

## 7. 验收清单

- [x] `make cross-check`：windows/amd64 与 android/arm64 构建、vet、测试编译全部通过（本地已复跑）
- [ ] Windows：`go test ./...` 全绿（CI `windows-latest`）；`service install/start/status/stop/uninstall` 可执行
- [ ] Windows：nginx/IIS/caddy 至少一种 reload 钩子实测；私钥目录 ACL 仅 SYSTEM/Administrators
- [ ] Termux：`enroll → doctor → once` 成功；证书落盘且 `state.json` 持久化
- [ ] Termux：`hooks_disabled: true` / `--no-hooks` 下安装成功、报告 `reload_status=ok`（接线逻辑已由单元测试覆盖，真机结果待验）
- [ ] nexus 内网分发：sha256 校验通过，断网重连后 `once` 不重复下载未变化 bundle
- [x] 弱网：模拟 5xx/超时，确认 GET 退避、POST 不重试（含不切换 fallback）、失败循环退避符合 §5（`internal/agent/client_*_test.go`、`runner_backoff_test.go`）
