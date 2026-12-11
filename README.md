# certwarden

**全网证书仓库与自动续期服务（Go 单二进制）。**

中央化 ACME 签发 + 分发：服务端跑在 VPS，各节点跑轻量 agent 自动拉取/续期证书。
解决"每个域名手动两跳续期、每台机器各自 certbot"的碎片化管理。

## 设计目标

1. **服务端（warden-server）**：
   - ACME 客户端（Let's Encrypt ZeroSSL 等），DNS-01/HTTP-01 双挑战
   - 证书仓库：签发/存储/版本化，私钥永不出库
   - 分发 API：节点凭 token 拉取，支持按域名授权
2. **节点 agent（warden-agent）**：
   - 定时检查+热加载（nginx/caddy 重载钩子）
   - 30 天内到期的证书自动续
3. **安全**：agent 只有拉取权，私钥分权限；全链路 token 签名
4. **可观测**：到期看板（可静态页发布到 nexus 锚点）

## 技术选型（W-01 复核）

- Go 1.22+；ACME 库 eval：golang.org/x/crypto/acme vs lego
- 存储：SQLite + 文件系统；分发走 HTTPS + nexus 网络

## 工作包

见 docs/coordinator/00-overview.md 与 issues。
