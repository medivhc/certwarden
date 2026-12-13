# 边界输入安全审计（P51）

范围：证书签发与校验链路中所有由外部/半可信输入进入的边界——
`POST /v1/admin/orders` → `internal/orders` → `internal/acme`（`lego`）→
`internal/certrepo.SaveIssued`，以及 agent 侧 bundle 安装校验。
方法：阅读实现后按边界逐项构造输入，用表驱动测试固定行为；真实缺陷直接修复，
已正确的行为补回归测试防止退化。

## 检查项与结论

| # | 边界输入 | 风险 | 处理 | 测试 |
|---|----------|------|------|------|
| 1 | 空、纯空白、nil、列表中夹带空串的域名 | 空订单/静默丢域名，订单进入不可完成状态 | `certutil.NormalizeNames` 统一拒绝；`orders` 不再静默跳过空项 | `certutil.TestNormalizeNamesRejectsBoundaryInput`、`orders.TestCreateRejectsBoundaryNames` |
| 2 | 通配符位置：`*`、`*.*.com`、`a*.com`、`*.` | 只允许最左整标签；否则生成语义不明的 SAN | 仅接受 `*.` 前缀且后缀非空、无第二个 `*` | `certutil.TestNormalizeNamesRejectsBoundaryInput`、`orders.TestCreateRejectsUnsafeNames` |
| 3 | 标签字符集：空格、制表符、换行、NUL、`/`、`:`、`_` | 控制字符/路径分隔符进入 DNS provider、日志、文件名 | 只允许 `a-z0-9-`，标签首尾不得为 `-` | `TestNormalizeNamesRejectsBoundaryInput` |
| 4 | 超长标签（>63）、超长域名（>253）、IDNA 转换后长度变化 | 内存/下游 API 异常；Unicode 映射绕过长度检查 | 归一化与 IDNA 转换**之后**再做长度/字符校验 | `TestNormalizeNamesRejectsBoundaryInput`、`TestNormalizeNamesCanonicalizesValidInput` |
| 5 | IPv4/IPv6 字面量（含 `*.192.0.2.1`）当作 DNS 名 | 证书 DNS SAN 与浏览器 IP SAN 不匹配，签发成功但不可用 | 显式拒绝，要求走 IP SAN | `TestNormalizeNamesRejectsBoundaryInput` |
| 6 | 重复 SAN、通配符/精确名混淆、多出或缺失 SAN | 证书覆盖范围与订单不一致（越权覆盖） | `MatchNames` 排序后逐项相等比较；仓库/ACME 双边界都调用 | `certutil.TestMatchNamesRejectsWildcardAndDuplicateConfusion`、`certrepo.TestValidateIssuedDuplicateSAN` |
| 7 | 畸形 PEM/DER、空链、非 CERTIFICATE 块、链签发者不匹配 | 无链或错链被持久化，agent 分发不可用证书 | `ParseLeaf`/`ParseChain` 返回 `ErrInvalid`；仓库校验 `CheckSignatureFrom(chain[0])` | `certutil.TestParseChainBoundaryInput`、`certrepo.TestValidateIssuedChainBoundaries`、`certrepo.TestValidateIssuedRejectsWrongChainOrder` |
| 8 | 已过期 / 尚未生效 / 生效时间在时钟偏移外 | 存储不可用证书 | `NotAfter > now`，`NotBefore <= now+5m` | `certrepo.TestValidateIssuedLifecycleBoundaries` |
| 9 | 密钥类型/长度不符、私钥与证书不匹配、空私钥 | 私钥与证书错配，或降级到非预期算法 | `MatchPrivateKey` + `validateKeyType` 精确校验曲线/RSA 位数 | `TestSaveIssuedValidation` |
| 10 | `FullchainPEM` 首证书与 `CertPEM` 不一致 | 元数据/指纹与实际下发的叶证书不符 | `validateFullchain`：fullchain 必须以同一叶证书开头，且与 `chain.pem` 逐张一致 | `certrepo.TestValidateIssuedFullchainIntegrity`、`certrepo.TestSaveIssuedRejectsInconsistentFullchain`、`certrepo.TestSaveIssuedRejectsUnsafeValidationResults` |
| 11 | EKU 仅 `clientAuth`（或缺少 serverAuth） | 存入无法用于 TLS 服务端的证书 | `ValidateLeafProfile`：EKU 为空视为任意用途，否则必须含 `serverAuth` | `certrepo.TestValidateIssuedRejectsForbiddenLeafProfiles`、`acme.TestValidateIssuedRejectsForbiddenLeafProfiles` |

## 真实缺陷与修复

1. **`internal/orders/normalizeNames` 是弱化版校验器**（已修复）
   此前只做小写/去尾点/去重，`a..b`、`*.com`、含空格或 NUL 的名字、
   超长标签都能入队，直到 ACME 往返后才失败，浪费 CA 速率限额与重试次数。
   现在直接委托 `certutil.NormalizeNames`，错误归类为 `ErrInvalidOrder`。

2. **`certutil.NormalizeNames` 缺少标签级校验**（已修复）
   只查空串/`..`/通配符前缀，不校验字符集、标签长度、总长度、IP 字面量，
   且 IDNA 转换后未复检。现在 `ValidateName` 补齐标签级规则，
   并在 IDNA 转换后重新执行结构、通配符与长度校验（避免 Unicode 映射绕过）。

3. **仓库侧 `FullchainPEM` 未与叶证书绑定**（已修复）
   任意 fullchain 会被原样落盘并分发给 agent。新增 `validateFullchain`，要求首块
   与已验签 leaf 字节一致、张数与 `chain.pem` 完全相等且逐张一致；多余或缺失证书
   都会被拒绝。

4. **仓库侧未校验 EKU**（已修复）
   仅 `clientAuth` 的证书可被保存。`ValidateLeafProfile` 现在要求 EKU 为空或包含
   `serverAuth`/`any`，并拒绝未知 EKU 与非 DNS SAN。

## 已有正确行为（本次补回归测试）

- 过期/未生效边界、5 分钟时钟偏移（`TestValidateIssuedLifecycleBoundaries`）。
- 私钥与证书公钥匹配、EC P-256 / RSA-2048 / RSA-4096 精确匹配。
- SAN 必须与请求集合完全一致（不支持子集/超集）。
- 畸形链 PEM、空链、链签发者不匹配均拒绝。

## 后续覆盖复核（cw-next-sec）

对 p51 结论逐条复跑覆盖率后，补齐以下此前未触达的分支：

| 位置 | 未覆盖分支 | 新增测试 |
| --- | --- | --- |
| `certutil.ValidateLeaf` | `UnknownExtKeyUsage` 非空、Ed25519 公钥长度错误 | `TestValidateLeafRejectsUnknownEKUAndMalformedEd25519` |
| `certutil.ValidateLeafProfile` / `MatchPrivateKey` | nil 证书、非 `crypto.Signer` 私钥 | `TestValidateLeafProfileNilAndMatchPrivateKeyNonSigner` |
| `certutil.ValidateValidity` | `NotBefore`/`NotAfter` 零值 | `TestValidateValidityRejectsZeroWindow` |
| `certutil.ParsePrivateKey` | PKCS#1 RSA、SEC1 EC、无法解码的 PEM 块、空 block | `TestParsePrivateKeyAcceptsLegacyEncodings`、`TestParsePrivateKeyRejectsMalformedPEMBlock` |
| `acme.verifyChain` | 证书链无法锚定到给定 roots | `TestValidateIssuedRejectsUntrustedChain` |
| `acme.hasServerAuth` | 仅 `clientAuth` 的否定分支 | `TestHasServerAuth` |
| `certrepo.validateFullchain` | 之前是未被调用的重复实现（0% 覆盖） | 合并回 `validateIssued` 单一实现，由既有 fullchain 测试覆盖 |

复核同时修正了本文档中与实际测试名不一致的引用（旧文中 SAN、fullchain、EKU
边界三个测试名从未落地），并在 `deploy/tests` 增加契约测试，防止文档再次引用
不存在的测试。

## 残余风险（未在本次修改）

- `*.com` 这类公共后缀通配符仅按语法接受，未引入 Public Suffix List（避免新依赖）。
- `acme.validateIssued` 在 `ChainPEM` 为空时跳过信任链校验（依赖 ACME 通道真实性）；
  仓库侧只校验 `chain[0]` 签名，不回溯到信任根（信任根校验在 ACME 层完成）。
- agent `checkChain` 只验证逐级签名，不验证中间证书有效期/信任根（设计上信任已认证的服务端）。
- IDN 同形异义（homograph）不在本层处理，需在运营流程/域名审批侧控制。

## 验证

```bash
GOPROXY=off go build ./...   # pass
GOPROXY=off go vet ./...     # pass
GOPROXY=off go test ./...    # pass
```
