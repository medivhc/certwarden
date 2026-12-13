# 故障演练：备份归档损坏（backup corruption）

> 适用版本：`v1.0.0` 及之后
> 脚本：`scripts/drill-backup-corruption.sh`（`make backup-corruption-drill`）
> 相关：[`RUNBOOK.md` §6.8](RUNBOOK.md#68-备份归档损坏)、[`CLI.md` §7](CLI.md#7-恢复)、
> [`drill.md`](drill.md)、[`DEPLOY.md` §6.8](DEPLOY.md#68-版本化发布包与恢复演练脚本)

## 1. 目标

备份只有在**能恢复**时才有价值。定时 `certwarden-restore-drill.timer` 验证“最新备份
可以恢复”；本演练反过来验证**坏备份不会造成二次事故**：

1. 截断、位翻转或解压后超限的归档必须被 `restore-drill`/`restore` 拒绝；
2. 拒绝发生在激活数据库之前，失败目标目录不出现 `certwarden.db`；
3. 对已有生产库执行 `restore --force` 时，坏归档不能改动现有 `certwarden.db`，
   也不会生成 `.pre-restore-*`；
4. 同一份源数据生成的完好备份仍能恢复、替换旧库并把旧库保留为
   `certwarden.db.pre-restore-<UTC>`。

## 2. 触发/信号

生产上出现以下任一情况，应按本演练复现并确认备份链仍可用：

- `warden-server restore` / `restore-drill` 非零退出，错误含
  `recovery: read gzip`、`manifest checksum`、`unexpected manifest format`、
  `archive expands beyond` 或 `archive contains neither`；
- 定时恢复演练报告 `ok: false`，或 `restore-drill` 报告缺失；
- 备份文件大小异常（明显小于上一份、恰好是整数截断）、`gzip -t` 失败、
  备份所在磁盘出现过 `no space left on device`；
- 恢复目标目录出现半成品文件但没有可用的 `certwarden.db`；
- `restore --force` 后旧库没有 `.pre-restore-*` 副本，或服务启动后证书/私钥校验失败。

**不要**直接用生产数据目录验证坏归档。先按第 3 节在隔离目录复现，确认命令行为与
错误文案；生产恢复只在维护窗口、已有可用备份和回滚路径时进行。

## 3. 一键离线演练

```bash
# 构建 bin/warden-server，本地 CA 生成种子数据与真实备份，
# 跑 6 个场景；成功时临时目录自动删除
make backup-corruption-drill

# 保留现场：run-<UTC>-<pid>/ 下有 seed、坏归档、各场景 stdout/stderr/exit
scripts/drill-backup-corruption.sh --work-dir /tmp/cw-backup-corruption --keep

# 机器可读报告（stdout 单个 JSON，同时写入 <run>/report.json）
scripts/drill-backup-corruption.sh --json

# 复用已安装二进制
WARDEN_SERVER_BIN=/usr/local/bin/warden-server \
  scripts/drill-backup-corruption.sh --work-dir /var/tmp/cw-backup-corruption --keep
```

脚本只用本地 CA、隔离目录和一次性归档，不需要 root、systemd、DNS、公网 ACME，
也不读写 `/var/lib/certwarden` 或 `/var/backups/certwarden`。

### 3.1 场景矩阵

| # | 场景 | 构造 | 预期 |
|---|---|---|---|
| 1 | 完好备份基线 | `warden-server drill` 生成的原始归档 | `restore-drill` 退出码 0，报告 `ok: true` |
| 2 | 截断归档 | `head -c 512 backup > truncated.tar.gz` | 非零退出；目标目录无 `certwarden.db` |
| 3 | 位翻转归档 | 在 gzip 数据区写入 `0xFF` | 非零退出；目标目录无 `certwarden.db` |
| 4 | 解压超限 | `restore-drill --max-bytes 1024` | 非零退出，错误含 `expands beyond 1024 bytes` |
| 5 | 坏归档覆盖现有库 | `restore --force` + 位翻转归档 | 非零退出；现有 `certwarden.db` 校验和不变；无 `.pre-restore-*` |
| 6 | 完好归档覆盖现有库 | `restore --force` + 原始归档 | 退出码 0；旧库保留为 `certwarden.db.pre-restore-<UTC>` |

场景 2–4 的恢复目标由脚本预先创建为空目录；场景 5/6 的 `live/` 是种子数据目录的副本，
因此可以在不碰生产数据的前提下验证“坏归档不破坏现有库”。

### 3.2 手工复现（与脚本等价）

```bash
WORK=$(mktemp -d /tmp/cw-backup-corruption.XXXXXX)
BIN=./bin/warden-server
"$BIN" drill --work-dir "$WORK/seed" --domain drill.example.test --keep --json >"$WORK/seed.json"

backup="$WORK/seed/certwarden-backup.tar.gz"
key="$WORK/seed/master.key"

# 基线
"$BIN" restore-drill --backup "$backup" --work-dir "$WORK/restore-ok" \
  --master-key "$key" --json | jq -e '.verify.ok == true'

# 截断
head -c 512 "$backup" >"$WORK/backup-truncated.tar.gz"
"$BIN" restore-drill --backup "$WORK/backup-truncated.tar.gz" \
  --work-dir "$WORK/restore-truncated" --master-key "$key" --json
# 预期：退出码 1，stderr 含 "check that --backup is a certwarden archive"

# 位翻转
cp "$backup" "$WORK/backup-bitflip.tar.gz"
printf '\377' | dd of="$WORK/backup-bitflip.tar.gz" bs=1 seek=20 conv=notrunc status=none
"$BIN" restore-drill --backup "$WORK/backup-bitflip.tar.gz" \
  --work-dir "$WORK/restore-bitflip" --master-key "$key" --json
# 预期：退出码 1

# 解压超限
"$BIN" restore-drill --backup "$backup" --max-bytes 1024 \
  --work-dir "$WORK/restore-max-bytes" --master-key "$key" --json
# 预期：退出码 1，stderr 含 "archive expands beyond 1024 bytes"

# 坏归档覆盖现有库：校验和必须不变
cp -a "$WORK/seed/data" "$WORK/live"
before=$(sha256sum "$WORK/live/certwarden.db" | awk '{print $1}')
"$BIN" restore --backup "$WORK/backup-bitflip.tar.gz" --data-dir "$WORK/live" \
  --master-key "$key" --force --json
after=$(sha256sum "$WORK/live/certwarden.db" | awk '{print $1}')
[ "$before" = "$after" ]
ls "$WORK"/live/certwarden.db.pre-restore-* 2>/dev/null && echo "unexpected preserved copy" && exit 1

# 完好归档替换现有库
"$BIN" restore --backup "$backup" --data-dir "$WORK/live" \
  --master-key "$key" --force --json | jq -e '.verify.ok == true'
ls "$WORK"/live/certwarden.db.pre-restore-*
```

## 3.3 定时/cron 运行

发布前的一次性演练可以手工执行；生产环境还需要**定期**证明坏备份仍会被拒绝。安装器会
安装包装脚本 `/usr/local/sbin/certwarden-backup-corruption-drill.sh`、底层演练脚本
`/usr/local/sbin/certwarden-backup-corruption.sh` 和
`/etc/certwarden/backup-corruption.env`。包装脚本适合直接交给 cron：

```cron
# /etc/cron.d/certwarden-backup-corruption
SHELL=/bin/sh
PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
MAILTO=root

17 4 1 * * root . /etc/certwarden/backup-corruption.env; \
  /usr/local/sbin/certwarden-backup-corruption-drill.sh \
  >>/var/log/certwarden-backup-corruption.log 2>&1 || \
  echo "certwarden-backup-corruption-drill failed; see /var/log/certwarden-backup-corruption.log" >&2
```

完整模板见
[`../deploy/examples/cron.d/certwarden-backup-corruption`](../deploy/examples/cron.d/certwarden-backup-corruption)
与 [`../deploy/examples/backup-corruption.env.example`](../deploy/examples/backup-corruption.env.example)。

判读规则与手工演练一致，但增加了 cron 需要的边界：

- `flock` 防重入；同一时刻只允许一个演练。
- `DRILL_TIMEOUT`（默认 1800 秒）超时即失败；不要用 `timeout` 之外的包装再套一层，
  以免丢失退出码。
- 报告写入 `REPORT_DIR/backup-corruption-<UTC>-<pid>.json`；只有退出码 0 且报告含
  `"ok": true` 才算成功。
- 失败时保留 `DRILL_ROOT/run-*`、`drill.err` 和报告，cron 的非零退出应由 `MAILTO`
  或监控接住；成功后才按 `RETENTION_RUNS` 清理旧证据。
- 该任务只证明**坏归档不会破坏现有库**，不替代 `certwarden-restore-drill.timer`
  对“最新真实备份可恢复”的验证；两者应同时保留。

仓库内可用 `make backup-corruption-drill-cron` 在临时目录复跑包装脚本，确认锁、
超时、报告判据与清理逻辑未回归。

## 3.4 失败上报链路（端到端演练）

cron 失败不能只依赖日志：包装脚本的非零退出必须能转成可路由的告警。推荐链路：

```text
cron / systemd timer
  -> certwarden-backup-corruption-drill.sh   （flock、超时、报告判据）
  -> FAILURE_WEBHOOK_URL 和/或 FAILURE_HOOK  （drill.failed 告警）
  -> 值班 webhook / Alertmanager / 邮件
  -> cron MAILTO 或 systemd OnFailure 兜底
```

在 `/etc/certwarden/backup-corruption.env` 中配置（模板见
[`../deploy/examples/backup-corruption.env.example`](../deploy/examples/backup-corruption.env.example)）：

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `FAILURE_WEBHOOK_URL` | 空 | 失败时 POST 一条 JSON；需要 `curl` |
| `FAILURE_WEBHOOK_TIMEOUT` | `10` | 单次 POST 超时（秒） |
| `FAILURE_HOOK` | 空 | 失败时执行命令；stdin 是同一 JSON |

payload 复用现有告警契约 `certwarden.alert/v1`，`type=drill.failed`、
`severity=critical`，并带 `error`、`exit_code`、`report`、`artifacts`、`log`、
`host` 字段，可直接接到现有 webhook/SMTP/Alertmanager 通道；不包含私钥、token 或
备份内容。使用本地 pager/agent 时可用：

```bash
# /etc/certwarden/backup-corruption.env
FAILURE_HOOK='/usr/local/sbin/my-pager --source certwarden-drill'
```

`FAILURE_HOOK` 同时收到 `DRILL_FAILURE_REASON`、`DRILL_FAILURE_EXIT`、
`DRILL_FAILURE_REPORT`、`DRILL_FAILURE_ARTIFACTS` 环境变量。

上报语义：

- **只有失败才上报**；成功路径不触发 webhook 或 hook。
- 上报失败本身只打印 warning，不改变非零退出，避免告警通道故障掩盖演练失败。
- 失败现场（`DRILL_ROOT/run-*`、`drill.err`、报告）仍然保留；先取证再清理。
- 重复告警交给现有 webhook `min_interval` 或 Alertmanager 抑制，不要在包装脚本里
  自行长时间静默。
- `MAILTO` / `OnFailure` 是兜底而不是主通道；如果 webhook 与 mail 都接通，收到
  `drill.failed` 后按 §5 处置即可，不要重复开工单。

仓库内可端到端复跑整条上报链路，不需要真实 cron、SMTP 或 root：

```bash
make backup-corruption-drill-failure

# 保留现场并输出 JSON 摘要
deploy/tests/backup-corruption-cron-failure.sh --keep --json
```

脚本会启动本地 HTTP sink，用故意失败的 drill 验证：非零退出、webhook 收到
`drill.failed`、`FAILURE_HOOK` 收到同一 payload、`run-*/drill.err` 保留；随后用真实
drill 验证成功路径不发送失败上报。若告警只在 cron 主机上出现，先在目标主机用同一
env 文件手工跑一次包装脚本，确认 `FAILURE_WEBHOOK_URL`/`FAILURE_HOOK` 可达，再依赖
调度器。

## 4. 预期输出与判读

成功时脚本最后打印：

```text
backup corruption drill: OK
  work dir: /tmp/cw-backup-corruption/run-<UTC>-<pid>
  backup:   .../seed/certwarden-backup.tar.gz
  report:   .../report.json
```

`report.json` 的 `scenarios[]` 必须全部是 `pass`，`ok: true`，`failures: 0`。
每个场景（包括场景 1 的完好备份基线和场景 6 的 `restore --force`）都会写
`*.exit`/`*.err`；归档拒绝必须退出 1，退出 2（用法错误）或 128+（信号/崩溃）
不会被当作“安全拒绝”。失败时脚本退出码为 1，并保留工作目录；先看对应场景的
`*.err`/`*.exit`：

| 现象 | 含义 | 处理 |
|---|---|---|
| `truncated`/`bitflip` 退出码 0 | `restore` 没有校验归档完整性 | 视为安全回归，停止发布并查 `internal/recovery` |
| 失败目标出现 `certwarden.db` | 坏归档在校验前激活了数据库 | 立即停止发布，按 P0 处理 |
| `force-corrupt-preserved` 失败 | 坏归档改动了现有库 | 从 `.pre-restore-*` 或上一份备份恢复，保留现场 |
| `max-bytes` 未报 `expands beyond` | 解压上限失效 | 检查 `--max-bytes` 接线与 `recovery.Extract` |
| `intact-restore` 失败 | 种子/备份链本身有问题 | 先跑 `deploy/recovery-drill.sh` 与 `make product-drill` |
| `force-intact-backup` 失败 | 覆盖恢复未保留旧库 | 检查 `recovery.Restore` 的 `.pre-restore-*` 逻辑 |

## 5. 恢复与验证

1. 确认坏归档的来源（磁盘满、传输截断、备份任务被 kill、存储静默损坏），
   修复原因后重新生成备份；
2. 用最近一份**通过恢复演练**的备份执行恢复；
3. `warden-server verify --data-dir ... --master-key ...` 退出码 0；
4. `warden-server check --json`、`/metrics` 的
   `certwarden_certificate_expiry_seconds` 与看板 `status.json` 回到预期；
5. 重新跑 `make restore-drill`（或定时 timer）和本演练，确认新备份既能恢复、
   坏副本仍会被拒绝。

## 6. 与定时恢复演练的关系

| 演练 | 验证方向 | 频率 |
| --- | --- | --- |
| `deploy/scripts/certwarden-restore-drill.sh`（`certwarden-restore-drill.timer`） | 最新备份**能**恢复 | 按 timer（建议每日/每周） |
| `scripts/drill-backup-corruption.sh`（本页） | 坏备份**不能**破坏现有库 | 发布前、恢复逻辑变更后、每季度 |

两者都使用隔离目录和本地 CA；定时任务负责持续证明备份可用，本演练负责证明失败路径
安全。任何一方失败都应在下一次发布前处理。

## 7. 证据记录

按 [`RUNBOOK.md` §6.6](RUNBOOK.md#66-演练记录模板) 记录，并附：

- `report.json`（或 `--json` 的 stdout）；
- 每个失败场景的 `*.exit`、`*.err`；
- 如经 cron 触发，附 `drill.failed` payload、cron 日志与 `FAILURE_HOOK` 记录；
- 场景 5 的前后 `sha256sum` 与 `.pre-restore-*` 列表；
- `warden-server version` 与 `VERSION`；
- 如为真实故障复现，附备份文件大小、`gzip -t` 结果和存储侧事件。
