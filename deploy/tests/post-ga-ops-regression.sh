#!/usr/bin/env bash
# Post-GA operations regression.
#
# One command for the recurring after-GA check that ties together the three
# operational surfaces:
#
#   1. alert lifecycle: real SQLite state, webhook delivery, ack/silence,
#      escalation, recovery, repeat and prune (internal/alerts);
#   2. telemetry/docs contract: catalog, Prometheus rules, operator docs and
#      the p49/p50 documentation/wiring tests;
#   3. drill automation: the alert/rotation-chain drill and rotation storm
#      through deploy/ops-drill.sh, with an optional benchmark smoke.
#
# The command writes a JSON and Markdown report with per-step duration, exit
# code and log path. It never touches production data, needs no root, and
# fails closed when any step or report assertion fails.
#
# Usage:
#   deploy/tests/post-ga-ops-regression.sh [--profile quick|full]
#                                         [--report-dir DIR] [--skip-bench]
#                                         [--bench] [--skip-drill] [--json]
#
# Environment: GO, OPS_REGRESSION_PROFILE, OPS_REGRESSION_REPORT_DIR,
# OPS_REGRESSION_SKIP_BENCH (default 1), OPS_REGRESSION_SKIP_DRILL,
# OPS_REGRESSION_JSON. OPS_DRILL_* variables are forwarded to ops-drill.sh.
set -euo pipefail
umask 077

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
go=${GO:-go}
profile=${OPS_REGRESSION_PROFILE:-quick}
report_dir=${OPS_REGRESSION_REPORT_DIR:-}
skip_bench=${OPS_REGRESSION_SKIP_BENCH:-1}
skip_drill=${OPS_REGRESSION_SKIP_DRILL:-0}
json_stdout=${OPS_REGRESSION_JSON:-0}

say() { printf 'post-ga-ops-regression: %s\n' "$*" >&2; }
log() { printf '  - %s\n' "$*" >&2; }
die() {
	printf 'post-ga-ops-regression: FAILED: %s\n' "$*" >&2
	exit 1
}
usage() {
	cat <<EOF
usage: ${0##*/} [options]

Runs the after-GA operations regression: alert lifecycle, telemetry/document
contracts, and the alert/rotation drill.

options:
  --profile P     ops-drill profile: quick (default) or full
  --report-dir D  write the JSON/Markdown report and logs to D
  --skip-bench    skip the rotation-storm benchmark smoke (default)
  --bench         include the rotation-storm benchmark smoke
  --skip-drill    skip the ops-drill step (alert lifecycle + telemetry only)
  --json          print the JSON report to stdout
  -h, --help      show this help

environment:
  GO, OPS_REGRESSION_PROFILE, OPS_REGRESSION_REPORT_DIR,
  OPS_REGRESSION_SKIP_BENCH (default 1), OPS_REGRESSION_SKIP_DRILL,
  OPS_REGRESSION_JSON; OPS_DRILL_* is forwarded to deploy/ops-drill.sh.
EOF
}

while [ $# -gt 0 ]; do
	case "$1" in
	--profile) profile=${2:?}; shift 2 ;;
	--report-dir) report_dir=${2:?}; shift 2 ;;
	--skip-bench) skip_bench=1; shift ;;
	--bench) skip_bench=0; shift ;;
	--skip-drill) skip_drill=1; shift ;;
	--json) json_stdout=1; shift ;;
	-h | --help) usage; exit 0 ;;
	*) die "unknown option: $1 (try --help)" ;;
	esac
done

case "$profile" in
quick | full) ;;
*) die "--profile must be quick or full" ;;
esac

cd "$repo"

stamp="$(date -u +%Y%m%dT%H%M%SZ)-$$"
if [ -z "$report_dir" ]; then
	report_dir="$repo/dist/ops-regression-$stamp"
fi
mkdir -p "$report_dir"
report_dir=$(cd "$report_dir" && pwd)
logs="$report_dir/logs"
mkdir -p "$logs"
json_report="$report_dir/ops-regression.json"
md_report="$report_dir/ops-regression.md"
started_at=$(date -u +%Y-%m-%dT%H:%M:%SZ)
started_ms=$(date +%s%3N)

step_names=()
step_commands=()
step_status=()
step_details=()
step_logs=()
step_durations=()
ok=true

record() {
	local name=$1 command=$2 status=$3 duration=$4 detail=$5 logfile=$6
	step_names+=("$name")
	step_commands+=("$command")
	step_status+=("$status")
	step_durations+=("$duration")
	step_details+=("$detail")
	step_logs+=("$logfile")
	if [ "$status" = "failed" ]; then
		ok=false
	fi
	log "$name: $status (${duration} ms) ${detail}"
}

run_step() {
	local name=$1 command=$2 logfile=$3
	local begun ended duration status detail
	begun=$(date +%s%3N)
	log "$name: $command"
	set +e
	bash -c "$command" >"$logfile" 2>&1
	status=$?
	set -e
	ended=$(date +%s%3N)
	duration=$((ended - begun))
	if [ "$status" -eq 0 ]; then
		record "$name" "$command" passed "$duration" "" "$logfile"
	else
		record "$name" "$command" failed "$duration" "exit=$status" "$logfile"
	fi
}

json_escape() {
	printf '%s' "$1" | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g' -e 's/\t/\\t/g'
}

# 1. Alert lifecycle: baseline chain plus the p38 ack/silence/recovery matrix.
run_step "alert-lifecycle" \
	"$go test -count=1 -run 'TestLifecycle' ./internal/alerts" \
	"$logs/alert-lifecycle.log"

# 2. Telemetry catalog, Prometheus rules, and the p49/p50 documentation and
#    wiring contracts.
run_step "telemetry-contract" \
	"$go test -count=1 ./internal/telemetry ./deploy/prometheus ./deploy/tests" \
	"$logs/telemetry-contract.log"

# 3. Drill automation: alert/rotation-chain plus rotation storm.
if [ "$skip_drill" = 1 ]; then
	record "drill-automation" "deploy/ops-drill.sh --profile $profile" skipped 0 "skipped by --skip-drill" ""
else
	drill_flags=(--profile "$profile" --report-dir "$report_dir/ops-drill")
	if [ "$skip_bench" = 1 ]; then
		drill_flags+=(--skip-bench)
	fi
	drill_command="bash deploy/ops-drill.sh ${drill_flags[*]}"
	run_step "drill-automation" "$drill_command" "$logs/drill-automation.log"
	if [ "${step_status[${#step_status[@]} - 1]}" = "passed" ]; then
		if ! python3 - "$report_dir/ops-drill/ops-drill.json" <<'PY'
import json
import sys

with open(sys.argv[1]) as fh:
    report = json.load(fh)
assert report.get("ok") is True, report
PY
		then
			record "drill-report" "assert ops-drill.json ok=true" failed 0 "report missing or not ok" "$logs/drill-automation.log"
		fi
	fi
fi

ended_at=$(date -u +%Y-%m-%dT%H:%M:%SZ)
duration_ms=$(($(date +%s%3N) - started_ms))
[ "$ok" = true ] && verdict=PASS || verdict=FAIL

{
	printf '{\n'
	printf '  "generated_at": "%s",\n' "$(json_escape "$ended_at")"
	printf '  "ok": %s,\n' "$ok"
	printf '  "profile": "%s",\n' "$(json_escape "$profile")"
	printf '  "duration_ms": %s,\n' "$duration_ms"
	printf '  "report_dir": "%s",\n' "$(json_escape "$report_dir")"
	printf '  "steps": [\n'
	for i in "${!step_names[@]}"; do
		comma=","
		[ "$i" -eq $((${#step_names[@]} - 1)) ] && comma=""
		printf '    {"name": "%s", "command": "%s", "status": "%s", "duration_ms": %s, "detail": "%s", "log": "%s"}%s\n' \
			"$(json_escape "${step_names[$i]}")" \
			"$(json_escape "${step_commands[$i]}")" \
			"$(json_escape "${step_status[$i]}")" \
			"${step_durations[$i]}" \
			"$(json_escape "${step_details[$i]}")" \
			"$(json_escape "${step_logs[$i]}")" \
			"$comma"
	done
	printf '  ]\n'
	printf '}\n'
} >"$json_report"

{
	printf '# Post-GA operations regression\n\n'
	printf -- '- Generated: `%s`\n' "$ended_at"
	printf -- '- Profile: `%s`\n' "$profile"
	printf -- '- Verdict: **%s**\n' "$verdict"
	printf -- '- Duration: %s ms\n' "$duration_ms"
	printf -- '- Report: `%s`\n\n' "$report_dir"
	printf '| Step | Status | Duration | Detail | Log |\n'
	printf '| --- | --- | ---: | --- | --- |\n'
	for i in "${!step_names[@]}"; do
		printf '| %s | %s | %s ms | %s | `%s` |\n' \
			"${step_names[$i]}" "${step_status[$i]}" "${step_durations[$i]}" \
			"${step_details[$i]:-}" "${step_logs[$i]:-}"
	done
	printf '\nSee `docs/RUNBOOK.md` §3.2 for the operating procedure and `docs/TELEMETRY.md`\n'
	printf 'for the metric families checked by the telemetry step.\n'
} >"$md_report"

if [ "$json_stdout" = 1 ]; then
	cat "$json_report"
else
	say "result=$verdict duration=${duration_ms}ms report=$report_dir"
fi

if [ "$ok" != true ]; then
	say "one or more steps failed; inspect $logs and $md_report"
	exit 1
fi
say "all steps passed"
