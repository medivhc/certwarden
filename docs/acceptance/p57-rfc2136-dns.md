# P57 验收：RFC 2136 DNS-01 provider 实现

- **验收对象**：`internal/dns` 的 `rfc2136` provider（自建 BIND/PowerDNS 的 TSIG 动态更新）。
- **对应工作包**：W-10（ACME 客户端：DNS-01 优先、多 CA 配置）。
- **分支**：`p57-rfc2136-dns`（从 `origin/main` @ `5048c2d` 新建）。
- **基线**：`origin/main` @ `5048c2d`（已合并 `p56-ops-iter` 与 `p56-xplat-matrix`）。
- **验收日期**：2026-12-19。
- **结论**：**通过**。`rfc2136` 不再是 `ErrNotImplemented` 占位：可按配置 `zone` 通过
  TSIG 认证的 RFC 2136 动态更新增删 `_acme-challenge` TXT，并能经配置的 nameserver
  检查传播；配置校验、TSIG 失败、越界名称、UDP/TCP 响应处理与文档契约均有测试覆盖。
  全量 build / vet / test 与文档契约通过。

## 1. 目标与实现

此前 `ProviderRFC2136` 已出现在 `docs/DESIGN.md` 的 provider 表、`docs/DEPLOY.md` 的
配置 schema、`internal/config` 的合法类型列表和 SQLite `dns_providers` 约束中，但
`handleDNSProvider`：

- `Factory.NewProvider` 返回空的 `&RFC2136{}`；
- `Present` / `CleanUp` / `CheckPropagation` 全部返回 `errs.ErrNotImplemented`；
- `serve` 启动时警告 `dns-01 uses the rfc2136 provider, which is not implemented yet`。

本轮实现：

| 能力 | 实现 |
|---|---|
| 凭据与校验 | JSON 凭据文件：`nameserver`（必填，省略端口默认 53）、`tsig_key_name`、`tsig_secret`（base64，支持无 padding 归一化）、可选 `tsig_algorithm`（默认 `hmac-sha256`，支持 `sha1/224/256/384/512`）、可选 `ttl`（默认 60）；`zone` 取自 `dns.providers.<name>.zone` 并要求非根域 |
| Present | 构造 `dns.Msg.SetUpdate(zone)`，`Insert` `TXT fqdn value`，附加 TSIG；先 UDP，响应 `Truncated` 时重建报文走 TCP |
| CleanUp | 同一更新报文改用 `Remove` 删除指定 TXT 值（保留同一名字下的其他 TXT） |
| CheckPropagation | 直接向配置的 `nameserver` 轮询 TXT，按 RFC 1035 拼接多段 TXT 值并匹配期望值 |
| 错误路径 | TSIG 校验失败（客户端和服务端双向）、非 `NOERROR` 响应码（如 `NOTAUTH`/`REFUSED`）带 nameserver 与响应码返回；记录名不属于配置 zone 时在发包前拒绝 |
| 依赖 | `go.mod` 将 lego 已间接引入的 `github.com/miekg/dns v1.1.72` 提升为直接依赖 |

`cmd/warden-server/acme.go` 删除“rfc2136 not implemented”警告；bootstrap 仍由
`Factory.Register` 接受 `rfc2136` 配置，凭据在解析 provider 时校验（与 cloudflare/acmedns
一致）。本项不改 ACME 订单流程、告警阈值、配置 schema 或其他 DNS provider。

## 2. 非目标（保持不变）

- 真实公网 ACME + 真实 BIND/PowerDNS 服务器的 staging 验收（需要真实域名、TSIG key 与
  权威 DNS，仍按 [`REAL-ACME-SMOKE.md`](../REAL-ACME-SMOKE.md) 执行）。
- 修改 `lego` 的传播检查策略；lego 仍按权威 NS 检查，`CheckPropagation` 供手动/订单流使用。
- 支持无 TSIG 的动态更新或 GSS-TSIG（Kerberos）；需要 IP ACL 的场景可继续用 `exec` 或
  `cloudflare`。
- `keys`/`dns`/`domain`/`agent`/`issue`/`order`/`cert` 预留 CLI 命令。

## 3. TDD 过程

先补测试，再实现 provider：

1. `internal/dns/rfc2136_test.go`：
   - 失败先暴露 `newRFC2136` 不存在与 factory 返回空实现；
   - `TestRFC2136ProviderLifecycle`：本地 `miekg/dns` UDP 服务器开启 `TsigSecret`
     并记录 UPDATE 内容，验证 Present 两值、CheckPropagation、CleanUp 只删指定值、
     最终清空以及清理后传播检查失败；
   - `TestRFC2136ProviderRejectsBadTSIG`：错误 secret 被服务端拒绝，zone 保持为空；
   - `TestRFC2136ProviderRejectsOutsideZone`：非 zone 名称在发包前被拒绝；
   - `TestRFC2136ConfigValidation` / `TestRFC2136NormalizationHelpers`：缺失/非法
     nameserver、zone、key、secret，算法映射，无端口默认 53、IPv6 与 raw base64 归一化。
2. `deploy/tests/p57_rfc2136_contract_test.go`：锁定示例凭据 JSON、配置示例、DEPLOY
   凭据说明与 `serve` 警告移除。

## 4. 验证结果

```text
gofmt -l .                无输出
go build ./...            PASS
go vet ./...              PASS
go test ./... -count=1    PASS
make docs-consistency     PASS
```

新增/更新的关键测试：

- `dns.TestRFC2136ProviderLifecycle`
- `dns.TestRFC2136ProviderRejectsBadTSIG`
- `dns.TestRFC2136ProviderRejectsOutsideZone`
- `dns.TestRFC2136ConfigValidation`
- `dns.TestRFC2136NormalizationHelpers`
- `tests.TestP57RFC2136ProviderContract`

## 5. 变更文件

- `internal/dns/rfc2136.go`、`internal/dns/rfc2136_test.go`、
  `internal/dns/dns.go`、`internal/dns/providers.go`
- `cmd/warden-server/acme.go`
- `go.mod`
- `deploy/examples/server.yaml`、`deploy/examples/rfc2136.json`、
  `deploy/examples/README.md`
- `deploy/tests/p57_rfc2136_contract_test.go`
- `docs/DEPLOY.md`、`docs/DESIGN.md`、`README.md`、`CHANGELOG.md`

## 6. 运维价值

- 自建 BIND/PowerDNS（含内网权威 DNS）可以真正使用 `rfc2136` 完成无人值守 DNS-01
  签发与续期，不再需要退回到手工 `manual`、外部脚本 `exec` 或把 zone 迁到 Cloudflare。
- TSIG 强制要求、zone 边界检查与明确的响应码错误降低了动态更新误写其他 zone 或排障
  只见 `not implemented` 的风险；`/metrics` 的 DNS 指标按 provider 名称记录该路径。
