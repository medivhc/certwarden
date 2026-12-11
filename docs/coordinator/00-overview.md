# certwarden 协调者总览

> 2026-12-11 建仓。目标：全网证书中央签发/分发/自动续期。

## 阶段与门槛

**阶段 0**：W-01 设计评审 ─▶ W-02 骨架

**阶段 1（串行）**
- W-10 ACME 客户端（库选型、DNS-01 优先、多 CA 配置）
- W-11 证书仓库（签发/版本化/私钥不出库、SQLite）
- W-12 分发 API（token 鉴权、按域名授权、agent 拉取协议）
- W-13 节点 agent（定时检查、热加载钩子、续期）
- W-14 到期看板（静态页，发布到 nexus 锚点 page-dir）
- W-15 e2e：真实域名走一遍签发→分发→续期

**门槛 G1**：bewith.link 全链路真实证书跑通一次签发+分发。

## 决策记录

- D1：Go；ACME 库 W-01 裁决（lego vs x/crypto/acme）
- D2：DNS-01 需要域名 API——bewith.link 无 API，支持手动 TXT 模式 + 支持 Cloudflare 等有 API 的场景
- D3：服务端部署目标 VPS（124.221.50.187），agent 全网分发
