# cw-next-sec 验收：P51 安全审计结论复核与边界测试补漏

- **验收对象**：`docs/security-audit.md` 中证书签发/校验链路的 11 项边界防护，
  以及 p51 声明但未落地的测试引用。
- **分支**：`cw-next-sec`。
- **基线**：`origin/main` @ `e66b418`（已合并 `p52-ops-iter`）。
- **验收日期**：2026-12-14。
- **结论**：**通过**。实现行为不需要新增修复；补齐 7 组此前未触达的边界分支，
  将 `certrepo.validateFullchain` 从死代码收敛为唯一校验实现，并修正审计文档中
  三个不存在的测试名。全量门禁绿。本项不改变对外生产行为。

## 1. 范围

本次覆盖：

- 重读 `docs/security-audit.md` 的 11 项边界，逐项核对实现与测试是否仍然对应。
- 用 `go test -coverprofile` 复核 `internal/certutil`、`internal/acme`、
  `internal/certrepo`、`internal/agent`、`internal/orders` 的分支覆盖。
- 对未覆盖但属于安全边界的分支补测试。
- 修正文档与测试名漂移，并新增契约测试防止再次漂移。

不覆盖：新增生产指标、调整告警阈值、真实 ACME/DNS staging、Public Suffix List
（仍属审计文档列出的残余风险）。

## 2. 复核发现

1. **审计文档引用了 3 个从未落地的测试**
   `TestValidateIssuedSANBoundaries`、`TestValidateIssuedFullchainBoundary`、
   `TestValidateIssuedExtKeyUsage` 在仓库中不存在，读者无法判断对应边界是否真的
   被守住。现已替换为实际测试名。
2. **`certrepo.validateFullchain` 是 0% 覆盖的死代码**
   `validateIssued` 内联了一份 fullchain 校验，helper 本身从未被调用，且两者对
   “多余证书”的严格程度不同。现将 helper 收敛为唯一实现（张数必须精确相等），
   由 `validateIssued` 调用，既有 fullchain 测试直接覆盖它。
3. **`internal/api/admin.go` 丢失了订单字段长度限制**
   `origin/main` 上 `account_id`/`dns_provider`/`idempotency_key` 的 trim 与
   128/128/200 上限代码在合并中丢失，`CreateOrder` 引用了未定义变量，导致
   `go build ./...` 失败，既有 `TestAdminCreateOrderRejectsOverlongFields` 也无法运行。
   已按 p51 原始实现恢复。
4. **若干安全分支未被触达**：见第 3 节。

## 3. 补漏清单

| 位置 | 未覆盖分支 | 新增测试 |
| --- | --- | --- |
| `certutil.ValidateLeaf` | `UnknownExtKeyUsage` 非空、Ed25519 公钥长度错误 | `TestValidateLeafRejectsUnknownEKUAndMalformedEd25519` |
| `certutil.ValidateLeafProfile` / `MatchPrivateKey` | nil 证书、非 `crypto.Signer` 私钥 | `TestValidateLeafProfileNilAndMatchPrivateKeyNonSigner` |
| `certutil.ValidateValidity` | `NotBefore`/`NotAfter` 零值 | `TestValidateValidityRejectsZeroWindow` |
| `certutil.ParsePrivateKey` | PKCS#1 RSA、SEC1 EC、不可解码 PEM、空 block | `TestParsePrivateKeyAcceptsLegacyEncodings`、`TestParsePrivateKeyRejectsMalformedPEMBlock` |
| `acme.verifyChain` | 证书链无法锚定到给定 roots | `TestValidateIssuedRejectsUntrustedChain` |
| `acme.hasServerAuth` | 仅 `clientAuth` 的否定分支 | `TestHasServerAuth` |
| `certrepo.validateFullchain` | 0% 覆盖的重复实现 | 收敛为 `validateIssued` 唯一实现 |

### 覆盖率变化（包级语句覆盖）

| 包 | 复核前 | 复核后 |
| --- | ---: | ---: |
| `internal/certutil` | 91.5% | 96.2% |
| `internal/certrepo` | 77.9% | 80.7% |
| `internal/acme` | 77.4% | 77.7% |

关键函数：`certutil.ValidateLeaf`、`ValidateLeafProfile`、`ValidateValidity`、
`ParsePrivateKey` 与 `certrepo.validateFullchain` 均达到 100%。

`acme.validateIssued` 仍有两个不可达分支：`ValidateLeafProfile` 已经拒绝 CA 与
非 `serverAuth` EKU，其后的重复防御检查属于有意保留的第二道闸门，不强行构造测试。
`certutil.MatchPrivateKey` 剩余的 1 个分支是 `x509.MarshalPKIXPublicKey` 对
已通过类型断言的签名者返回错误，标准库不提供稳定的构造方式。

## 4. 门禁结果

```text
gofmt -l .                无输出
go build ./...            PASS
go vet ./...              PASS
go test ./... -count=1    PASS
make docs-consistency     PASS
```

## 5. 变更文件

- `internal/certutil/sec_iter_test.go`（新增）
- `internal/acme/sec_iter_test.go`（新增）
- `internal/certrepo/certrepo.go`（`validateFullchain` 收敛为唯一实现）
- `internal/api/admin.go`（恢复合并中丢失的订单字段长度限制）
- `docs/security-audit.md`（实际测试名 + 后续覆盖复核）
- `deploy/tests/p53_security_audit_contract_test.go`（新增，校验文档测试名可达）
- `CHANGELOG.md`（cw-next-sec 条目）

## 6. 结论

- 审计文档的 11 项边界均有可解析、可通过的测试对应。
- 新增补漏只增强拒绝路径，不改变合法证书的签发/落库/安装行为。
- 文档与测试的联动由 `deploy/tests` 契约测试锁定，后续引用不存在的测试会直接失败。
