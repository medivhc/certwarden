#!/usr/bin/env bash
# One-command operational drill for the alert/rotation chain and rotation storm.
#
# It combines the p25 alert/rotation-chain SOP (RUNBOOK §6.5) with the p26
# rotation-storm benchmark (docs/benchmarks.md) into a repeatable gate:
#
#   1. alert-chain: failed drill leaves drill.result ok=false at error level;
#      successful 3-CA drill leaves ok=true at info level and a valid JSON
#      report; all alert-test presets and the 12-alert storm reach a local
#      receiver, and the unreachable-webhook path fails closed.
#   2. rotation-storm: N workers rotate M rounds each through the real renewal
#      scheduler across a 3-CA pool, with one simulated primary-CA outage.
#   3. bench-smoke: one -benchtime=1x run of BenchmarkRotationStorm, scaled to
#      the selected profile, so the p26 benchmark stays runnable.
#
# No root, systemd, DNS, public ACME, or outbound network access is required.
# All work happens in isolated temporary directories; production data is never
# touched.
#
# Usage:
#   deploy/ops-drill.sh [--profile quick|full] [--workers N] [--renewals N]
#                       [--ca-pool N] [--fail-ca-round N]
#                       [--bench-certs N] [--bench-workers N]
#                       [--binary PATH] [--work-dir DIR] [--report-dir DIR]
#                       [--skip-alert] [--skip-rotation] [--skip-bench]
#                       [--keep] [--json]
#
# Environment: GO, VERSION, OPS_DRILL_PROFILE, OPS_DRILL_WORKERS,
# OPS_DRILL_RENEWALS, OPS_DRILL_CA_POOL, OPS_DRILL_FAIL_CA_ROUND,
# OPS_DRILL_BENCH_CERTS, OPS_DRILL_BENCH_WORKERS, OPS_DRILL_BINARY,
# OPS_DRILL_WORK_DIR, OPS_DRILL_REPORT_DIR, OPS_DRILL_KEEP, OPS_DRILL_JSON,
# OPS_DRILL_SKIP_ALERT, OPS_DRILL_SKIP_ROTATION, OPS_DRILL_SKIP_BENCH.
set -euo pipefail

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
go=${GO:-go}
version=${VERSION:-}

profile=${OPS_DRILL_PROFILE:-quick}
workers=${OPS_DRILL_WORKERS:-}
renewals=${OPS_DRILL_RENEWALS:-}
ca_pool=${OPS_DRILL_CA_POOL:-}
fail_ca_round=${OPS_DRILL_FAIL_CA_ROUND:-}
bench_certs=${OPS_DRILL_BENCH_CERTS:-}
bench_workers=${OPS_DRILL_BENCH_WORKERS:-}
binary=${OPS_DRILL_BINARY:-}
work=${OPS_DRILL_WORK_DIR:-}
report_dir=${OPS_DRILL_REPORT_DIR:-}
keep=${OPS_DRILL_KEEP:-0}
json_stdout=${OPS_DRILL_JSON:-0}
skip_alert=${OPS_DRILL_SKIP_ALERT:-0}
skip_rotation=${OPS_DRILL_SKIP_ROTATION:-0}
skip_bench=${OPS_DRILL_SKIP_BENCH:-0}

say() { printf 'ops-drill: %s\n' "$*" >&2; }
log() { printf '  - %s\n' "$*" >&2; }
die() {
	printf 'ops-drill: FAILED: %s\n' "$*" >&2
	exit 1
}

usage() {
	cat <<EOF
usage: ${0##*/} [options]

Runs the alert/rotation-chain drill, a parallel rotation storm, and a scaled
BenchmarkRotationStorm smoke in isolated directories.

options:
  --profile P        quick (16 workers x 2 rounds, 200-cert bench smoke) or
                     full (32 workers x 3 rounds, 500-cert bench smoke)
                     (default: quick)
  --workers N        rotation-storm workers (default: 16 quick / 32 full)
  --renewals N       forced renewal rounds per worker (default: 2 quick / 3 full)
  --ca-pool N        CAs rotated across rounds (default: 3)
  --fail-ca-round N  simulate one primary-CA failure in round N
                     (default: 2 when --ca-pool >= 2)
  --bench-certs N    BenchmarkRotationStorm certificate count
                     (default: 200 quick / 500 full)
  --bench-workers N  BenchmarkRotationStorm worker count
                     (default: 16 quick / 32 full)
  --binary PATH      prebuilt warden-server (default: build into the work dir)
  --work-dir DIR     keep drill artifacts in DIR
  --report-dir DIR   write ops-drill.json/.md to DIR
                     (default: $repo/dist/ops-drill-<UTC>-<pid>)
  --skip-alert       skip the alert/rotation-chain step
  --skip-rotation    skip the rotation-storm step
  --skip-bench       skip the BenchmarkRotationStorm smoke
  --keep             keep an automatically created work directory on success
  --json             print the JSON report to stdout
  -h, --help         show this help

environment:
  GO, VERSION, OPS_DRILL_PROFILE, OPS_DRILL_WORKERS, OPS_DRILL_RENEWALS,
  OPS_DRILL_CA_POOL, OPS_DRILL_FAIL_CA_ROUND, OPS_DRILL_BENCH_CERTS,
  OPS_DRILL_BENCH_WORKERS, OPS_DRILL_BINARY, OPS_DRILL_WORK_DIR,
  OPS_DRILL_REPORT_DIR, OPS_DRILL_KEEP, OPS_DRILL_JSON,
  OPS_DRILL_SKIP_ALERT, OPS_DRILL_SKIP_ROTATION, OPS_DRILL_SKIP_BENCH
EOF
}

while [ $# -gt 0 ]; do
	case "$1" in
	--profile) profile=${2:?}; shift 2 ;;
	--workers) workers=${2:?}; shift 2 ;;
	--renewals) renewals=${2:?}; shift 2 ;;
	--ca-pool) ca_pool=${2:?}; shift 2 ;;
	--fail-ca-round) fail_ca_round=${2:?}; shift 2 ;;
	--bench-certs) bench_certs=${2:?}; shift 2 ;;
	--bench-workers) bench_workers=${2:?}; shift 2 ;;
	--binary) binary=${2:?}; shift 2 ;;
	--work-dir) work=${2:?}; shift 2 ;;
	--report-dir) report_dir=${2:?}; shift 2 ;;
	--skip-alert) skip_alert=1; shift ;;
	--skip-rotation) skip_rotation=1; shift ;;
	--skip-bench) skip_bench=1; shift ;;
	--keep) keep=1; shift ;;
	--json) json_stdout=1; shift ;;
	-h | --help) usage; exit 0 ;;
	*) die "unknown option: $1 (try --help)" ;;
	esac
done

case "$profile" in
quick)
	[ -n "$workers" ] || workers=16
	[ -n "$renewals" ] || renewals=2
	[ -n "$ca_pool" ] || ca_pool=3
	[ -n "$bench_certs" ] || bench_certs=200
	[ -n "$bench_workers" ] || bench_workers=16
	;;
full)
	[ -n "$workers" ] || workers=32
	[ -n "$renewals" ] || renewals=3
	[ -n "$ca_pool" ] || ca_pool=3
	[ -n "$bench_certs" ] || bench_certs=500
	[ -n "$bench_workers" ] || bench_workers=32
	;;
*) die "--profile must be quick or full" ;;
esac

case "$workers" in '' | *[!0-9]*) die "--workers must be a positive integer" ;; esac
case "$renewals" in '' | *[!0-9]*) die "--renewals must be a positive integer" ;; esac
case "$ca_pool" in '' | *[!0-9]*) die "--ca-pool must be a positive integer" ;; esac
case "$bench_certs" in '' | *[!0-9]*) die "--bench-certs must be a positive integer" ;; esac
case "$bench_workers" in '' | *[!0-9]*) die "--bench-workers must be a positive integer" ;; esac
[ "$workers" -ge 1 ] || die "--workers must be >= 1"
[ "$renewals" -ge 1 ] || die "--renewals must be >= 1"
[ "$ca_pool" -ge 1 ] || die "--ca-pool must be >= 1"
[ "$bench_certs" -ge 1 ] || die "--bench-certs must be >= 1"
[ "$bench_workers" -ge 1 ] || die "--bench-workers must be >= 1"

case "$fail_ca_round" in
'' )
	if [ "$ca_pool" -ge 2 ]; then
		if [ "$renewals" -ge 2 ]; then
			fail_ca_round=2
		else
			fail_ca_round=1
		fi
	else
		fail_ca_round=0
	fi
	;;
*[!0-9]*) die "--fail-ca-round must be a non-negative integer" ;;
esac
if [ "$fail_ca_round" -gt 0 ]; then
	[ "$ca_pool" -ge 2 ] || die "--fail-ca-round requires --ca-pool >= 2"
	[ "$fail_ca_round" -le "$renewals" ] || die "--fail-ca-round must not exceed --renewals"
fi

command -v python3 >/dev/null 2>&1 || die "python3 is required"
[ -f "$repo/go.mod" ] || die "cannot find repository root at $repo"

if [ -z "$version" ]; then
	[ -f "$repo/VERSION" ] || die "missing VERSION file"
	version=$(tr -d '[:space:]' <"$repo/VERSION")
fi

# Include the PID so two invocations started in the same UTC second (CI retry,
# cron catch-up, or a shell loop) get distinct default report directories.
stamp="$(date -u +%Y%m%dT%H%M%SZ)-$$"
if [ -z "$report_dir" ]; then
	report_dir="$repo/dist/ops-drill-$stamp"
fi
mkdir -p "$report_dir"
report_dir=$(cd "$report_dir" && pwd)
json_report="$report_dir/ops-drill.json"
md_report="$report_dir/ops-drill.md"

if [ -z "$work" ]; then
	work=$(mktemp -d "${TMPDIR:-/tmp}/certwarden-ops-drill.XXXXXX")
	auto_work=1
else
	mkdir -p "$work"
	auto_work=0
fi
work=$(cd "$work" && pwd)

started_at=$(date -u +%Y-%m-%dT%H:%M:%SZ)
started_ms=$(date +%s%N 2>/dev/null || true)
case "$started_ms" in
*[!0-9]* | "") started_ms=$(($(date +%s) * 1000)) ;;
*) started_ms=$((started_ms / 1000000)) ;;
esac

ok=true
finalized=0
step_names=()
step_status=()
step_detail=()

json_escape() {
	printf '%s' "$1" | tr '\n' ' ' | sed 's/\\/\\\\/g; s/"/\\"/g; s/	/\\t/g'
}

record_step() {
	step_names+=("$1")
	step_status+=("$2")
	step_detail+=("$3")
	if [ "$2" = failed ]; then
		ok=false
	fi
}

finish() {
	[ "$finalized" = 0 ] || return 0
	finalized=1
	local end_ms duration_ms finished_at verdict i sep
	end_ms=$(date +%s%N 2>/dev/null || true)
	case "$end_ms" in
	*[!0-9]* | "") end_ms=$(($(date +%s) * 1000)) ;;
	*) end_ms=$((end_ms / 1000000)) ;;
	esac
	duration_ms=$((end_ms - started_ms))
	finished_at=$(date -u +%Y-%m-%dT%H:%M:%SZ)
	[ "$ok" = true ] && verdict=PASS || verdict=FAIL

	{
		printf '{\n'
		printf '  "product": "certwarden",\n'
		printf '  "kind": "ops-drill",\n'
		printf '  "version": "%s",\n' "$(json_escape "$version")"
		printf '  "profile": "%s",\n' "$(json_escape "$profile")"
		printf '  "started_at": "%s",\n' "$started_at"
		printf '  "finished_at": "%s",\n' "$finished_at"
		printf '  "duration_ms": %s,\n' "$duration_ms"
		printf '  "ok": %s,\n' "$ok"
		printf '  "work_dir": "%s",\n' "$(json_escape "$work")"
		printf '  "report_dir": "%s",\n' "$(json_escape "$report_dir")"
		printf '  "config": {"workers": %s, "renewals": %s, "ca_pool": %s, "fail_ca_round": %s, "bench_certs": %s, "bench_workers": %s},\n' \
			"$workers" "$renewals" "$ca_pool" "$fail_ca_round" "$bench_certs" "$bench_workers"
		printf '  "steps": [\n'
		sep=""
		for i in "${!step_names[@]}"; do
			printf '%s    {"name": "%s", "status": "%s", "detail": "%s"}' "$sep" \
				"$(json_escape "${step_names[$i]}")" "${step_status[$i]}" "$(json_escape "${step_detail[$i]}")"
			sep=$',\n'
		done
		printf '\n  ],\n'
		printf '  "artifacts": {"report": "%s", "alert": "%s", "rotation": "%s", "bench": "%s"}\n' \
			"$(json_escape "$json_report")" "$(json_escape "$report_dir/alert")" \
			"$(json_escape "$report_dir/rotation/rotation-report.json")" \
			"$(json_escape "$report_dir/bench-storm.log")"
		printf '}\n'
	} >"$json_report"

	{
		printf '# certwarden ops drill\n\n'
		printf -- '- version: `%s`\n' "$version"
		printf -- '- profile: `%s`\n' "$profile"
		printf -- '- result: **%s**\n' "$verdict"
		printf -- '- started: `%s`\n' "$started_at"
		printf -- '- finished: `%s`\n' "$finished_at"
		printf -- '- duration: %s ms\n' "$duration_ms"
		printf -- '- work dir: `%s`\n\n' "$work"
		printf '| step | status | detail |\n|---|---|---|\n'
		for i in "${!step_names[@]}"; do
			printf '| %s | %s | %s |\n' "${step_names[$i]}" "${step_status[$i]}" "${step_detail[$i]}"
		done
		printf '\nConfiguration: `workers=%s renewals=%s ca_pool=%s fail_ca_round=%s bench_certs=%s bench_workers=%s`.\n' \
			"$workers" "$renewals" "$ca_pool" "$fail_ca_round" "$bench_certs" "$bench_workers"
	} >"$md_report"

	if [ "$json_stdout" = 1 ]; then
		cat "$json_report"
	else
		say "result=$verdict duration=${duration_ms}ms report=$report_dir"
		for i in "${!step_names[@]}"; do
			log "${step_names[$i]}: ${step_status[$i]} — ${step_detail[$i]}"
		done
	fi
}

fail_step() {
	local name=$1 detail=$2
	record_step "$name" failed "$detail"
	finish
	exit 1
}

cleanup() {
	local status=$?
	[ "$finalized" = 1 ] || finish || true
	if [ "$status" -ne 0 ] || [ "$keep" = 1 ] || [ "$auto_work" = 0 ]; then
		printf 'ops-drill: artifacts kept at %s\n' "$work" >&2
	elif [ "$auto_work" = 1 ]; then
		rm -rf "$work"
	fi
	printf 'ops-drill: report at %s\n' "$report_dir" >&2
}
trap cleanup EXIT

say "version=$version profile=$profile workers=$workers renewals=$renewals ca-pool=$ca_pool fail-ca-round=$fail_ca_round bench=$bench_certs/$bench_workers"
say "work=$work report=$report_dir"

if [ -z "$binary" ]; then
	mkdir -p "$work/bin"
	say "building warden-server"
	if ! (cd "$repo" && CGO_ENABLED=0 "$go" build -trimpath \
		-ldflags "-s -w -X main.version=$version" -o "$work/bin/warden-server" ./cmd/warden-server); then
		fail_step build "build warden-server"
	fi
	binary="$work/bin/warden-server"
fi
[ -x "$binary" ] || fail_step build "warden-server is not executable: $binary"

# ---------------------------------------------------------------- alert chain
if [ "$skip_alert" = 1 ]; then
	record_step alert-chain skipped "disabled by --skip-alert"
else
	alert_dir="$report_dir/alert"
	mkdir -p "$alert_dir/broken" "$alert_dir/trace-fail" "$alert_dir/trace-ok"
	: >"$alert_dir/broken/data"
	fail_json="$alert_dir/drill-fail.json"
	fail_err="$alert_dir/drill-fail.err"
	ok_json="$alert_dir/drill-ok.json"
	ok_err="$alert_dir/drill-ok.err"

	say "step 1/3: alert/rotation-chain evidence"
	if env CERTWARDEN_TRACE_DIR="$alert_dir/trace-fail" "$binary" drill \
		--work-dir "$alert_dir/broken" --json >"$fail_json" 2>"$fail_err"; then
		fail_step alert-chain "failure-path drill unexpectedly succeeded (see $fail_err)"
	fi
	if ! python3 - "$fail_json" "$alert_dir/trace-fail" <<'PY'
import glob, json, os, sys
report_path, trace_dir = sys.argv[1], sys.argv[2]
report = json.load(open(report_path))
assert report["ok"] is False, report
failed = [s for s in report.get("steps", []) if s.get("status") == "failed"]
assert failed, report
assert failed[0]["name"] == "migrate", failed
events = []
for path in glob.glob(os.path.join(trace_dir, "*.ndjson")):
    with open(path) as fh:
        events.extend(json.loads(line) for line in fh if line.strip())
matches = [e for e in events if e.get("event") == "drill.result"]
assert matches, "no drill.result trace event"
assert matches[-1]["level"] == "error", matches[-1]
assert matches[-1]["kv"].get("ok") is False, matches[-1]
PY
	then
		fail_step alert-chain "failure-path drill evidence is missing or invalid"
	fi
	log "failed drill: ok=false, migrate failed, drill.result level=error"

	if ! env CERTWARDEN_TRACE_DIR="$alert_dir/trace-ok" "$binary" drill \
		--work-dir "$alert_dir/ok" --domain ops-drill.certwarden.internal \
		--renewals 2 --ca-pool 3 --fail-ca-round 2 --json >"$ok_json" 2>"$ok_err"; then
		fail_step alert-chain "success-path 3-CA drill failed (see $ok_err)"
	fi
	if ! python3 - "$ok_json" "$alert_dir/trace-ok" <<'PY'
import glob, json, os, re, sys
report_path, trace_dir = sys.argv[1], sys.argv[2]
report = json.load(open(report_path))
assert report["ok"] is True, report
assert report["renewals"] == 2, report
assert report["ca_pool_size"] == 3, report
assert report["ca_rotations"] >= 1, report
assert report["ca_fallbacks"] == 1, report
assert report["initial_version"] == 1 and report["renewed_version"] == 3, report
def ts(value):
    match = re.match(r"^(\d{4})-(\d\d)-(\d\d)T(\d\d):(\d\d):(\d\d)(?:\.\d+)?(?:Z|\+00:00)$", value)
    assert match, value
    return tuple(int(part) for part in match.groups())
assert ts(report["initial_not_after"]) < ts(report["simulated_at"]), report
assert ts(report["simulated_at"]) < ts(report["renewed_not_after"]), report
events = []
for path in glob.glob(os.path.join(trace_dir, "*.ndjson")):
    with open(path) as fh:
        events.extend(json.loads(line) for line in fh if line.strip())
matches = [e for e in events if e.get("event") == "drill.result"]
assert matches, "no drill.result trace event"
assert matches[-1]["level"] == "info", matches[-1]
assert matches[-1]["kv"].get("ok") is True, matches[-1]
PY
	then
		fail_step alert-chain "success-path drill report or trace is invalid"
	fi
	log "successful drill: ok=true, 2 renewals, 3 CA pool, 1 fallback, expiry extended"

	# Reuse the prebuilt binary so the alert matrix does not rebuild it.
	if ! env ALERT_SCENARIOS_BINARY="$binary" bash "$repo/deploy/tests/alert-scenarios.sh" \
		>"$alert_dir/alert-scenarios.log" 2>&1; then
		fail_step alert-chain "alert-scenarios failed (see $alert_dir/alert-scenarios.log)"
	fi
	if ! grep -q 'alert-scenarios: all alert-test scenarios passed' "$alert_dir/alert-scenarios.log"; then
		fail_step alert-chain "alert-scenarios did not report success"
	fi
	log "alert matrix: all presets, 12-alert storm, and failure path passed"
	record_step alert-chain ok "drill fail/success trace + all alert-test presets and storm"
fi

# -------------------------------------------------------------- rotation storm
if [ "$skip_rotation" = 1 ]; then
	record_step rotation-storm skipped "disabled by --skip-rotation"
else
	rot_dir="$report_dir/rotation"
	mkdir -p "$rot_dir"
	say "step 2/3: rotation storm (${workers} workers x ${renewals} rounds, ${ca_pool} CAs)"
	if ! env ROTATION_DRILL_BINARY="$binary" ROTATION_DRILL_REPORT_DIR="$rot_dir" \
		bash "$repo/deploy/rotation-drill.sh" --workers "$workers" --renewals "$renewals" \
		--ca-pool "$ca_pool" --fail-ca-round "$fail_ca_round" --json \
		>"$rot_dir/stdout.json" 2>"$rot_dir/rotation.log"; then
		fail_step rotation-storm "rotation-drill failed (see $rot_dir/rotation.log)"
	fi
	if ! python3 - "$rot_dir/rotation-report.json" "$workers" "$renewals" "$ca_pool" <<'PY'
import json, sys
path, workers, renewals, ca_pool = sys.argv[1], int(sys.argv[2]), int(sys.argv[3]), int(sys.argv[4])
report = json.load(open(path))
assert report["ok"] is True, report
assert report["workers"] == workers, report
assert report["renewals_per_worker"] == renewals, report
assert report["ca_pool"] == ca_pool, report
assert report["total_rotations"] == workers * renewals, report
assert report["expiry_simulated"] is True, report
results = report.get("results", [])
assert len(results) == workers, report
assert all(r["status"] == "ok" for r in results), results
PY
	then
		fail_step rotation-storm "rotation report is missing or inconsistent"
	fi
	log "rotation storm passed: $((workers * renewals)) rotations, expiry simulation verified"
	record_step rotation-storm ok "${workers} workers x ${renewals} rounds; $((workers * renewals)) rotations"
fi

# ---------------------------------------------------------------- bench smoke
if [ "$skip_bench" = 1 ]; then
	record_step bench-smoke skipped "disabled by --skip-bench"
else
	say "step 3/3: BenchmarkRotationStorm smoke (${bench_certs} certs / ${bench_workers} workers)"
	bench_log="$report_dir/bench-storm.log"
	bench_pattern="^BenchmarkRotationStorm\$/certs=${bench_certs}/workers=${bench_workers}\$"
	if ! (cd "$repo" && "$go" test ./internal/drill -run '^$' \
		-bench "$bench_pattern" -benchtime=1x -count=1) >"$bench_log" 2>&1; then
		fail_step bench-smoke "BenchmarkRotationStorm smoke failed (see $bench_log)"
	fi
	if ! grep -q '^PASS' "$bench_log"; then
		fail_step bench-smoke "BenchmarkRotationStorm smoke did not report PASS"
	fi
	bench_line=$(grep '^BenchmarkRotationStorm' "$bench_log" | head -1 || true)
	[ -n "$bench_line" ] || fail_step bench-smoke "BenchmarkRotationStorm produced no metrics"
	bench_summary=$(printf '%s\n' "$bench_line" | awk '{rate="?"; p95="?"; for (i=1; i<=NF; i++) {if ($i == "rotations/s") rate=$(i-1); if ($i == "p95-ms") p95=$(i-1)} printf "%s rotations/s, p95 %s ms", rate, p95}')
	log "benchmark smoke passed: $bench_line"
	record_step bench-smoke ok "${bench_certs} certs / ${bench_workers} workers; ${bench_summary}"
fi

finish
