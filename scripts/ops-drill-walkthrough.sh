#!/usr/bin/env bash
# Repeatable desktop walkthrough for the ops drill SOP (docs/RUNBOOK.md §6.7).
#
# The RUNBOOK tells operators to run a small matrix of deploy/ops-drill.sh
# modes before a release: the quick profile, --skip-bench, and bench-only.
# Historically those steps were re-run by hand ("桌面复跑") and the report
# semantics were checked manually. This script makes the walkthrough
# repeatable and writes a markdown execution record:
#
#   1. docs/CLI      RUNBOOK §6.5/§6.6/§6.7, drill.md, Makefile, README
#   2. quick         all three steps ok, --keep retains the work dir
#   3. skip-bench    bench-smoke=skipped, overall ok=true, work dir cleaned
#   4. bench-only    alert-chain/rotation-storm=skipped, bench-smoke=ok
#   5. failure       non-executable binary -> report ok=false, work kept
#
# It uses reduced worker/cert counts by default so the walkthrough stays fast.
# The alert-chain step is fixed at 3 CAs x 2 renewals by ops-drill.sh; the
# reduced rotation/bench numbers are therefore a workflow check, not a
# capacity result.
#
# Usage:
#   scripts/ops-drill-walkthrough.sh
#   scripts/ops-drill-walkthrough.sh --out /tmp/walkthrough.md --keep
#
# Environment:
#   GO                 Go binary (default: go)
#   WALKTHROUGH_OUT    markdown record path
#                      (default: docs/acceptance/p30-ops-drill-walkthrough.md)
#   WALKTHROUGH_KEEP   1 = keep the temporary reports/work dirs
set -euo pipefail

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
go=${GO:-go}
out=${WALKTHROUGH_OUT:-"$repo/docs/acceptance/p30-ops-drill-walkthrough.md"}
keep=${WALKTHROUGH_KEEP:-0}

say() { printf 'ops-drill-walkthrough: %s\n' "$*" >&2; }
log() { printf '  - %s\n' "$*" >&2; }
die() {
	printf 'ops-drill-walkthrough: FAILED: %s\n' "$*" >&2
	exit 1
}

usage() {
	cat <<EOF
usage: ${0##*/} [--out FILE] [--keep] [--json]

Runs the ops drill desktop walkthrough matrix and writes a markdown record.

options:
  --out FILE   markdown record path (default:
               $repo/docs/acceptance/p30-ops-drill-walkthrough.md)
  --keep       keep the temporary report/work directories
  --json       print a compact JSON summary to stdout
  -h, --help   show this help

environment:
  GO, WALKTHROUGH_OUT, WALKTHROUGH_KEEP
EOF
}

json_stdout=0
while [ $# -gt 0 ]; do
	case "$1" in
	--out) out=${2:?}; shift 2 ;;
	--keep) keep=1; shift ;;
	--json) json_stdout=1; shift ;;
	-h | --help) usage; exit 0 ;;
	*) die "unknown option: $1 (try --help)" ;;
	esac
done

for tool in "$go" python3 git; do
	command -v "$tool" >/dev/null 2>&1 || die "missing required tool: $tool"
done
[ -f "$repo/go.mod" ] || die "cannot find repository root at $repo"
[ -x "$repo/deploy/ops-drill.sh" ] || die "deploy/ops-drill.sh is not executable"
mkdir -p "$(dirname "$out")"
out=$(cd "$(dirname "$out")" && pwd)/$(basename "$out")

tmp=$(mktemp -d "${TMPDIR:-/tmp}/certwarden-ops-walkthrough.XXXXXX")
keep_dir=0
[ "$keep" = 1 ] && keep_dir=1
cleanup() {
	local status=$?
	if [ "$keep_dir" = 1 ] || [ "$status" -ne 0 ]; then
		printf 'ops-drill-walkthrough: artifacts kept at %s\n' "$tmp" >&2
	else
		rm -rf "$tmp"
	fi
	exit "$status"
}
trap cleanup EXIT INT TERM

version=$(tr -d '[:space:]' <"$repo/VERSION")
commit=$(git -C "$repo" rev-parse HEAD)
branch=$(git -C "$repo" rev-parse --abbrev-ref HEAD)
started_at=$(date -u +%Y-%m-%dT%H:%M:%SZ)
go_version=$("$go" version 2>/dev/null | head -1 || true)
uname_srm=$(uname -srm 2>/dev/null || true)

step_names=()
step_status=()
step_detail=()
step_logs=()
failed=0

record() {
	local status=$1 name=$2 detail=$3 logfile=${4:-}
	step_names+=("$name")
	step_status+=("$status")
	step_detail+=("$detail")
	step_logs+=("$logfile")
	[ "$status" = PASS ] || failed=1
	printf 'ops-drill-walkthrough: %-4s %-18s %s\n' "$status" "$name" "$detail" >&2
}

# json_summary <report> prints "profile=... ok=... steps=name:status,...".
json_summary() {
	python3 - "$1" <<'PY'
import json
import sys

with open(sys.argv[1], encoding="utf-8") as fh:
    report = json.load(fh)
steps = ", ".join(f'{s["name"]}:{s["status"]}' for s in report.get("steps", []))
print(f'profile={report.get("profile")} ok={str(report.get("ok")).lower()} '
      f'duration={report.get("duration_ms")}ms steps=[{steps}]')
PY
}

# run_mode <name> <report-dir> <work-dir|-> <expected-steps> -- <ops-drill args...>
run_mode() {
	local name=$1 report=$2 work=$3 expected=$4
	shift 4
	local logfile="$tmp/$name.log"
	local args=(--report-dir "$report" --workers 2 --renewals 1 --ca-pool 2 \
		--fail-ca-round 1 --bench-certs 200 --bench-workers 16)
	if [ "$work" != "-" ]; then
		args+=(--work-dir "$work")
	fi
	log "==> $name"
	if ! "$repo/deploy/ops-drill.sh" "${args[@]}" "$@" >"$logfile" 2>&1; then
		record FAIL "$name" "ops-drill exited non-zero (see $logfile)" "$logfile"
		return 1
	fi
	if ! python3 - "$report/ops-drill.json" "$expected" <<'PY'
import json
import sys

path, expected = sys.argv[1], sys.argv[2]
with open(path, encoding="utf-8") as fh:
    report = json.load(fh)
if report.get("product") != "certwarden" or report.get("kind") != "ops-drill":
    raise SystemExit(f"unexpected product/kind: {report.get('product')}/{report.get('kind')}")
if report.get("profile") != "quick" or report.get("ok") is not True:
    raise SystemExit(f"profile/ok mismatch: {report.get('profile')}/{report.get('ok')}")
steps = {s["name"]: s["status"] for s in report.get("steps", [])}
want = {}
for item in expected.split(","):
    name, status = item.split("=", 1)
    want[name] = status
if steps != want:
    raise SystemExit(f"step statuses {steps} != {want}")
if report.get("config") != {
    "workers": 2, "renewals": 1, "ca_pool": 2, "fail_ca_round": 1,
    "bench_certs": 200, "bench_workers": 16,
}:
    raise SystemExit(f"unexpected config: {report.get('config')}")
if not report.get("report_dir") or not report.get("work_dir"):
    raise SystemExit("report is missing report_dir/work_dir")
PY
	then
		record FAIL "$name" "report contract check failed (see $logfile)" "$logfile"
		return 1
	fi
	record PASS "$name" "$(json_summary "$report/ops-drill.json")" "$logfile"
}

# ---- 1. documentation and CLI surface --------------------------------------
docs_log="$tmp/docs.log"
docs_ok=1
check_doc() {
	local file=$1 needle=$2
	if ! grep -Fq "$needle" "$repo/$file"; then
		printf 'missing in %s: %s\n' "$file" "$needle" >>"$docs_log"
		docs_ok=0
	fi
}
check_doc docs/RUNBOOK.md '### 6.5 告警/轮换链路失效'
check_doc docs/RUNBOOK.md '### 6.6 演练记录模板'
check_doc docs/RUNBOOK.md '### 6.7 演练 SOP（一键）'
check_doc docs/RUNBOOK.md 'ops-drill.json'
check_doc docs/RUNBOOK.md 'skipped'
check_doc docs/RUNBOOK.md '200/16'
check_doc docs/RUNBOOK.md 'make ops-drill'
check_doc docs/drill.md 'ops-drill'
check_doc deploy/README.md 'ops-drill'
check_doc Makefile 'ops-drill:'
check_doc README.md 'make ops-drill'
if ! "$repo/deploy/ops-drill.sh" --help >"$tmp/ops-drill-help.txt" 2>&1; then
	printf 'deploy/ops-drill.sh --help failed\n' >>"$docs_log"
	docs_ok=0
fi
for flag in --skip-alert --skip-rotation --skip-bench --report-dir --keep; do
	if ! grep -Fq -- "$flag" "$tmp/ops-drill-help.txt"; then
		printf 'ops-drill --help is missing %s\n' "$flag" >>"$docs_log"
		docs_ok=0
	fi
done
if [ "$docs_ok" = 1 ]; then
	record PASS docs-and-cli "RUNBOOK §6.5–§6.7, drill/deploy/README, Makefile and --help" "$tmp/ops-drill-help.txt"
else
	record FAIL docs-and-cli "missing documentation or CLI surface (see $docs_log)" "$docs_log"
fi

# ---- 2. quick profile with --keep -----------------------------------------
quick_report="$tmp/quick"
quick_work="$tmp/quick-work"
quick_ok=1
run_mode quick "$quick_report" "$quick_work" \
	'alert-chain=ok,rotation-storm=ok,bench-smoke=ok' --keep || quick_ok=0
if [ "$quick_ok" = 1 ]; then
	if [ ! -d "$quick_work" ]; then
		record FAIL quick-artifacts "successful --keep run did not retain $quick_work" "$tmp/quick.log"
	elif [ ! -f "$quick_report/ops-drill.md" ] || [ ! -f "$quick_report/alert/drill-ok.json" ] \
		|| [ ! -f "$quick_report/rotation/rotation-report.json" ] \
		|| [ ! -f "$quick_report/bench-storm.log" ]; then
		record FAIL quick-artifacts "successful run is missing report artifacts" "$tmp/quick.log"
	else
		record PASS quick-artifacts "--keep retained work dir; JSON/MD/alert/rotation/bench artifacts present"
	fi
fi

# ---- 3. skip-bench: skipped step is not a failure --------------------------
skip_report="$tmp/skip-bench"
skip_ok=1
run_mode skip-bench "$skip_report" - \
	'alert-chain=ok,rotation-storm=ok,bench-smoke=skipped' --skip-bench || skip_ok=0
if [ "$skip_ok" = 1 ]; then
	skip_work=$(python3 - "$skip_report/ops-drill.json" <<'PY'
import json
import sys
with open(sys.argv[1], encoding="utf-8") as fh:
    print(json.load(fh)["work_dir"])
PY
)
	if [ -e "$skip_work" ]; then
		record FAIL skip-bench-cleanup "successful auto-work dir was not cleaned: $skip_work" "$tmp/skip-bench.log"
	else
		record PASS skip-bench-cleanup "skipped bench-smoke did not fail the run; auto work dir cleaned"
	fi
fi

# ---- 4. bench-only: skipped alert/rotation are explicit --------------------
bench_report="$tmp/bench-only"
run_mode bench-only "$bench_report" - \
	'alert-chain=skipped,rotation-storm=skipped,bench-smoke=ok' \
	--skip-alert --skip-rotation || true

# ---- 5. failure path keeps evidence ---------------------------------------
fail_report="$tmp/failure"
fail_log="$tmp/failure.log"
log "==> failure-path"
set +e
"$repo/deploy/ops-drill.sh" --report-dir "$fail_report" --skip-rotation --skip-bench \
	--binary "$tmp/definitely-not-executable" >"$fail_log" 2>&1
fail_rc=$?
set -e
if [ "$fail_rc" -eq 0 ]; then
	record FAIL failure-path "non-executable binary unexpectedly exited 0" "$fail_log"
elif ! python3 - "$fail_report/ops-drill.json" <<'PY'
import json
import sys

with open(sys.argv[1], encoding="utf-8") as fh:
    report = json.load(fh)
if report.get("ok") is not False:
    raise SystemExit(f"ok = {report.get('ok')}, want false")
steps = {s["name"]: s["status"] for s in report.get("steps", [])}
if steps != {"build": "failed"}:
    raise SystemExit(f"step statuses {steps}, want build=failed")
if not report.get("work_dir"):
    raise SystemExit("failure report has no work_dir")
PY
then
	record FAIL failure-path "failure report contract check failed (see $fail_log)" "$fail_log"
else
	fail_work=$(python3 - "$fail_report/ops-drill.json" <<'PY'
import json
import sys
with open(sys.argv[1], encoding="utf-8") as fh:
    print(json.load(fh)["work_dir"])
PY
)
	if [ ! -d "$fail_work" ]; then
		record FAIL failure-path "failure did not retain the work dir: $fail_work" "$fail_log"
	else
		record PASS failure-path "non-zero exit, report ok=false, build failed, work dir retained"
	fi
fi

# ---- 6. write the markdown execution record -------------------------------
finished_at=$(date -u +%Y-%m-%dT%H:%M:%SZ)
verdict=PASS
[ "$failed" = 0 ] || verdict=FAIL

{
	printf '# P30 ops drill 桌面走查执行记录\n\n'
	printf -- '- **分支**：`%s`\n' "$branch"
	printf -- '- **提交**：`%s`\n' "$commit"
	printf -- '- **版本**：`%s`\n' "$version"
	printf -- '- **开始**：`%s`\n' "$started_at"
	printf -- '- **结束**：`%s`\n' "$finished_at"
	printf -- '- **环境**：`%s`；`%s`\n' "$uname_srm" "$go_version"
	printf -- '- **结论**：**%s**\n\n' "$verdict"
	printf '本记录由 `scripts/ops-drill-walkthrough.sh` 生成，覆盖 [`RUNBOOK.md` §6.7](../RUNBOOK.md#67-演练-sop一键) 的桌面走查矩阵。\n\n'
	printf '> 本次使用缩小参数：`workers=2 renewals=1 ca_pool=2 fail_ca_round=1 bench_certs=200 bench_workers=16`。\n'
	printf '> `alert-chain` 由 `deploy/ops-drill.sh` 固定为 3 CA x 2 轮；缩小参数只作用于\n'
	printf '> rotation-storm 与 bench-smoke，因此本记录只验证流程与报告契约，不作为容量结论。\n\n'

	printf '## 1. 走查步骤\n\n'
	printf '| 步骤 | 结果 | 证据 |\n|---|---|---|\n'
	for i in "${!step_names[@]}"; do
		printf '| `%s` | **%s** | %s |\n' "${step_names[$i]}" "${step_status[$i]}" "${step_detail[$i]}"
	done
	printf '\n'

	printf '## 2. ops-drill 报告摘要\n\n'
	printf '| 模式 | profile / ok / 耗时 | 步骤状态 |\n|---|---|---|\n'
	for pair in \
		"quick:$tmp/quick/ops-drill.json" \
		"skip-bench:$tmp/skip-bench/ops-drill.json" \
		"bench-only:$tmp/bench-only/ops-drill.json" \
		"failure:$tmp/failure/ops-drill.json"; do
		name=${pair%%:*}
		path=${pair#*:}
		if [ -f "$path" ]; then
			python3 - "$name" "$path" <<'PY'
import json
import sys
name, path = sys.argv[1], sys.argv[2]
with open(path, encoding="utf-8") as fh:
    report = json.load(fh)
steps = ", ".join(f'{s["name"]}={s["status"]}' for s in report.get("steps", []))
print(f'| {name} | {report.get("profile")} / {str(report.get("ok")).lower()} / '
      f'{report.get("duration_ms")}ms | {steps} |')
PY
		else
			printf '| %s | report missing | - |\n' "$name"
		fi
	done
	printf '\n'

	printf '## 3. 文档与 CLI 契约\n\n'
	if [ "$docs_ok" = 1 ]; then
		printf -- '- RUNBOOK §6.5/§6.6/§6.7、`docs/drill.md`、`deploy/README.md`、`Makefile`、`README.md` 均存在 ops drill 入口。\n'
		printf -- '- `deploy/ops-drill.sh --help` 暴露 `--skip-alert`/`--skip-rotation`/`--skip-bench`/`--report-dir`/`--keep`。\n'
	else
		printf -- '- **失败**：文档或 CLI 契约缺少入口，详见 `%s`。\n' "$docs_log"
	fi
	printf '\n'

	printf '## 4. 发现与说明\n\n'
	if [ "$failed" = 0 ]; then
		printf -- '- 未发现阻塞问题；显式 `--skip-*` 的步骤在报告中为 `skipped`，不计为失败。\n'
	else
		printf -- '- **存在失败步骤**，见第 1 节；失败现场保留在 `%s`。\n' "$tmp"
	fi
	printf -- '- 成功时自动 work dir 会清理；`--keep` 或失败时会保留现场，符合 RUNBOOK §6.7。\n'
	printf -- '- **已记录边界**：bench-smoke 的 cert/worker 组合必须匹配 `BenchmarkRotationStorm` 的\n'
	printf '  200/16、500/32、500/64、1000/64；其他组合会报 `produced no metrics`，不是数据面回归。\n'
	printf -- '- 本走查不修改生产数据、不需要 root、systemd、DNS 或公网 ACME。\n\n'

	printf '## 5. 复现\n\n'
	printf '```bash\n'
	printf 'export PATH=/usr/local/go/bin:$PATH GOTOOLCHAIN=go1.26.12\n'
	printf 'scripts/ops-drill-walkthrough.sh\n'
	printf '# 保留临时报告：\n'
	printf 'scripts/ops-drill-walkthrough.sh --keep --out /tmp/p30-ops-drill-walkthrough.md\n'
	printf '```\n'
} >"$out"

if [ "$json_stdout" = 1 ]; then
	python3 - "$out" "$verdict" "$failed" <<'PY'
import json
import sys
path, verdict, failed = sys.argv[1], sys.argv[2], int(sys.argv[3])
print(json.dumps({"ok": failed == 0, "verdict": verdict, "record": path}, ensure_ascii=False))
PY
else
	say "result=$verdict record=$out"
fi
[ "$failed" = 0 ] || exit 1
