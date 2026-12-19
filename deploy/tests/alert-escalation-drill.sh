#!/usr/bin/env bash
# Runnable on-call alert escalation drill for certwarden.
#
# Exercises the operator-facing `warden-server alerts` CLI from
# docs/runbook-alert-escalation.md against an isolated SQLite data directory:
#   build binary -> migrate + seed firing alerts -> list -> warden-server
#   alerts ack -> silence/unsilence -> resolve by escaped key -> guardrail
#   failures -> final persisted state.
#
# It needs no root, systemd, network, production data, or public ACME.
# Results are written as JSON and Markdown under the report directory.
#
# Usage:
#   deploy/tests/alert-escalation-drill.sh [--report-dir DIR] [--json]
#
# Environment: GO, TMPDIR, ALERT_ESCALATION_REPORT_DIR.
set -euo pipefail

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
go=${GO:-go}
report_dir=${ALERT_ESCALATION_REPORT_DIR:-}
json_stdout=0

say() { printf 'alert-escalation-drill: %s\n' "$*" >&2; }
detail() { printf '  - %s\n' "$*" >&2; }

usage() {
	cat <<EOF
usage: ${0##*/} [options]

options:
  --report-dir DIR   write alert-escalation-drill.json/.md and logs to DIR
  --json             print the JSON report to stdout
  -h, --help         show this help

environment:
  GO, TMPDIR, ALERT_ESCALATION_REPORT_DIR

steps:
  build-binary, seed-alerts, list-firing, ack-alert, silence-window,
  resolve-by-key, guardrails, final-state.
EOF
}

while [ $# -gt 0 ]; do
	case "$1" in
	--report-dir) report_dir=${2:?}; shift 2 ;;
	--json) json_stdout=1; shift ;;
	-h | --help) usage; exit 0 ;;
	*) say "unknown option: $1 (try --help)"; exit 2 ;;
	esac
done

stamp=$(date -u +%Y%m%dT%H%M%SZ)
if [ -z "$report_dir" ]; then
	report_dir="$repo/dist/alert-escalation-drill-$stamp"
fi
mkdir -p "$report_dir/logs"
report_dir=$(cd "$report_dir" && pwd)
json_report="$report_dir/alert-escalation-drill.json"
md_report="$report_dir/alert-escalation-drill.md"
logs="$report_dir/logs"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
bin="$tmp/bin"
data="$tmp/data"
mkdir -p "$bin" "$data"

step_names=()
step_statuses=()
step_details=()
step_durations=()
step_logs=()
failures=0

record() {
	local name=$1 status=$2 text=$3 duration=$4 logfile=$5
	step_names+=("$name")
	step_statuses+=("$status")
	step_details+=("$text")
	step_durations+=("$duration")
	step_logs+=("$logfile")
	case "$status" in
	pass) printf '[PASS] %s: %s\n' "$name" "$text" >&2 ;;
	skip) printf '[SKIP] %s: %s\n' "$name" "$text" >&2 ;;
	fail)
		printf '[FAIL] %s: %s\n' "$name" "$text" >&2
		failures=$((failures + 1))
		;;
	esac
}

run_step() {
	local name=$1 fn=$2
	shift 2
	local log="$logs/$name.log"
	local started ended duration status
	started=$(date +%s%3N)
	set +e
	"$fn" "$@" >"$log" 2>&1
	status=$?
	set -e
	ended=$(date +%s%3N)
	duration=$((ended - started))
	if [ "$status" -eq 0 ]; then
		record "$name" pass "ok (${duration} ms)" "$duration" "$log"
	else
		record "$name" fail "exit=$status (${duration} ms); log: $log" "$duration" "$log"
		tail -n 25 "$log" >&2 || true
	fi
}

json_escape() {
	printf '%s' "$1" | sed 's/\\/\\\\/g; s/"/\\"/g; s/\t/\\t/g'
}

check_build_binary() {
	command -v "$go" >/dev/null 2>&1 || { echo "Go toolchain not found: $go"; return 1; }
	command -v python3 >/dev/null 2>&1 || { echo "python3 is required"; return 1; }
	CGO_ENABLED=0 "$go" build -trimpath -ldflags "-s -w -X main.version=drill" \
		-o "$bin/warden-server" "$repo/cmd/warden-server"
	"$bin/warden-server" version
}

check_seed_alerts() {
	"$bin/warden-server" migrate --data-dir "$data"
	python3 - "$data/certwarden.db" <<'PY'
import datetime
import json
import sqlite3
import sys

db = sys.argv[1]
now = datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
rows = [
    ("certificate.expiring", "cert_ops64", "expiring-14d", "ops.example", "warning"),
    ("certificate.expiring", "cert_ops64", "expiring-7d", "ops.example", "critical"),
    ("renewal.failed", "cert_renew", "renewal.failed", "renew.example", "error"),
]
con = sqlite3.connect(db)
for typ, cert, rule, domain, severity in rows:
    key = typ + "\x00" + cert + "\x00" + rule
    event = json.dumps({
        "schema": "certwarden.alert/v1",
        "type": typ,
        "severity": severity,
        "certificate_id": cert,
        "primary_domain": domain,
        "rule": rule,
    }, separators=(",", ":"))
    con.execute(
        """INSERT INTO alert_state
           (key, type, certificate_id, rule, primary_domain, severity, status,
            first_seen_at, last_seen_at, notify_count, updated_at, event_json)
           VALUES (?, ?, ?, ?, ?, ?, 'firing', ?, ?, 1, ?, ?)""",
        (key, typ, cert, rule, domain, severity, now, now, now, event),
    )
con.commit()
count = con.execute("SELECT COUNT(*) FROM alert_state WHERE status = 'firing'").fetchone()[0]
assert count == 3, count
print(f"seeded {count} firing alerts in {db}")
PY
}

alerts_json() {
	local name=$1
	shift
	"$bin/warden-server" alerts "$@" --data-dir "$data" --json >"$tmp/$name.json" 2>"$tmp/$name.err"
}

check_list_firing() {
	alerts_json list-firing list --status firing
	python3 - "$tmp/list-firing.json" <<'PY'
import json
import sys

doc = json.load(open(sys.argv[1]))
assert doc["count"] == 3, doc
got = {(a["type"], a["certificate_id"], a["rule"], a["severity"], a["status"]) for a in doc["alerts"]}
want = {
    ("certificate.expiring", "cert_ops64", "expiring-14d", "warning", "firing"),
    ("certificate.expiring", "cert_ops64", "expiring-7d", "critical", "firing"),
    ("renewal.failed", "cert_renew", "renewal.failed", "error", "firing"),
}
assert got == want, (got, want)
PY
	"$bin/warden-server" alerts list --data-dir "$data" --status firing >"$tmp/list-firing.txt"
	cat "$tmp/list-firing.txt"
	grep -Fq 'certificate.expiring\x00cert_ops64\x00expiring-14d' "$tmp/list-firing.txt"
	python3 - "$tmp/list-firing.txt" <<'PY'
import sys

data = open(sys.argv[1], "rb").read()
assert b"\x00" not in data, "alerts list text output contains a raw NUL byte"
PY
	echo "3 firing alerts listed; escaped keys printed for copy/paste"
}

check_ack_alert() {
	alerts_json ack ack --certificate cert_ops64 --by oncall --note 'OPS-64 investigating'
	python3 - "$tmp/ack.json" <<'PY'
import json
import sys

doc = json.load(open(sys.argv[1]))
assert doc["acknowledged"] == 2, doc
PY
	alerts_json ack-list list --status acknowledged
	python3 - "$tmp/ack-list.json" <<'PY'
import json
import sys

doc = json.load(open(sys.argv[1]))
assert doc["count"] == 2, doc
for alert in doc["alerts"]:
    assert alert["certificate_id"] == "cert_ops64", alert
    assert alert["status"] == "acknowledged", alert
    assert alert["ack_by"] == "oncall", alert
    assert alert["ack_note"] == "OPS-64 investigating", alert
    assert alert.get("ack_at"), alert
PY
	alerts_json firing-after-ack list --status firing
	python3 - "$tmp/firing-after-ack.json" <<'PY'
import json
import sys

doc = json.load(open(sys.argv[1]))
assert doc["count"] == 1, doc
assert doc["alerts"][0]["certificate_id"] == "cert_renew", doc
PY
	echo "acknowledged both cert_ops64 tiers; cert_renew remains firing"
}

check_silence_window() {
	alerts_json silence silence --certificate cert_ops64 --for 2h \
		--by oncall --note 'OPS-64 maintenance'
	local silence_id
	silence_id=$(python3 - "$tmp/silence.json" <<'PY'
import json
import sys

doc = json.load(open(sys.argv[1]))
assert doc["id"].startswith("sil_"), doc
assert doc["match"]["certificate_id"] == "cert_ops64", doc
assert doc["created_by"] == "oncall", doc
assert doc["note"] == "OPS-64 maintenance", doc
assert doc["until"] > doc["created_at"], doc
print(doc["id"])
PY
)
	alerts_json silences silences
	python3 - "$tmp/silences.json" "$silence_id" <<'PY'
import json
import sys

doc = json.load(open(sys.argv[1]))
assert doc["count"] == 1, doc
assert doc["silences"][0]["id"] == sys.argv[2], doc
PY
	alerts_json unsilence unsilence --id "$silence_id"
	python3 - "$tmp/unsilence.json" "$silence_id" <<'PY'
import json
import sys

doc = json.load(open(sys.argv[1]))
assert doc["removed"] == sys.argv[2], doc
PY
	alerts_json silences-after silences
	python3 - "$tmp/silences-after.json" <<'PY'
import json
import sys

doc = json.load(open(sys.argv[1]))
assert doc["count"] == 0, doc
PY
	echo "silence $silence_id created, listed, and removed"
}

check_resolve_by_key() {
	alerts_json resolve resolve \
		--key 'certificate.expiring\x00cert_ops64\x00expiring-7d' \
		--reason 'renewed by drill'
	python3 - "$tmp/resolve.json" <<'PY'
import json
import sys

doc = json.load(open(sys.argv[1]))
assert doc["resolved"] == 1, doc
PY
	alerts_json resolved list --status resolved
	python3 - "$tmp/resolved.json" <<'PY'
import json
import sys

doc = json.load(open(sys.argv[1]))
assert doc["count"] == 1, doc
alert = doc["alerts"][0]
assert alert["certificate_id"] == "cert_ops64", alert
assert alert["rule"] == "expiring-7d", alert
assert alert["status"] == "resolved", alert
assert alert["resolve_reason"] == "renewed by drill", alert
assert alert.get("resolved_at"), alert
PY
	alerts_json acknowledged-after-resolve list --status acknowledged
	python3 - "$tmp/acknowledged-after-resolve.json" <<'PY'
import json
import sys

doc = json.load(open(sys.argv[1]))
assert doc["count"] == 1, doc
assert doc["alerts"][0]["rule"] == "expiring-14d", doc
PY
	echo "resolved only the expiring-7d tier by escaped key; acknowledged 14d tier kept"
}

expect_fail() {
	local name=$1
	shift
	if "$bin/warden-server" alerts "$@" --data-dir "$data" --json >"$tmp/$name.out" 2>"$tmp/$name.err"; then
		echo "expected failure but command succeeded: alerts $*"
		return 1
	fi
	[ -s "$tmp/$name.err" ] || { echo "failure produced no stderr: alerts $*"; return 1; }
	echo "rejected as expected: alerts $*"
}

check_guardrails() {
	expect_fail ack-no-filter ack
	expect_fail silence-no-filter silence
	expect_fail resolve-missing resolve --certificate cert_missing
	expect_fail unsilence-missing unsilence --id sil_missing
	expect_fail bad-status list --status bogus
	grep -Fq 'refusing to acknowledge every alert' "$tmp/ack-no-filter.err"
	grep -Fq 'refusing to silence every alert' "$tmp/silence-no-filter.err"
	grep -Fq 'alert not found' "$tmp/resolve-missing.err"
	alerts_json silences-guardrail silences
	python3 - "$tmp/silences-guardrail.json" <<'PY'
import json
import sys

doc = json.load(open(sys.argv[1]))
assert doc["count"] == 0, doc
PY
	echo "empty filters, missing records, and invalid status all failed closed"
}

check_final_state() {
	alerts_json final-firing list --status firing
	alerts_json final-ack list --status acknowledged
	alerts_json final-resolved list --status resolved
	alerts_json final-all list
	python3 - "$tmp/final-firing.json" "$tmp/final-ack.json" "$tmp/final-resolved.json" "$tmp/final-all.json" <<'PY'
import json
import sys

firing = json.load(open(sys.argv[1]))
acked = json.load(open(sys.argv[2]))
resolved = json.load(open(sys.argv[3]))
all_records = json.load(open(sys.argv[4]))
assert firing["count"] == 1, firing
assert firing["alerts"][0]["certificate_id"] == "cert_renew", firing
assert acked["count"] == 1, acked
assert acked["alerts"][0]["rule"] == "expiring-14d", acked
assert acked["alerts"][0]["ack_by"] == "oncall", acked
assert resolved["count"] == 1, resolved
assert resolved["alerts"][0]["rule"] == "expiring-7d", resolved
assert resolved["alerts"][0]["resolve_reason"] == "renewed by drill", resolved
assert all_records["count"] == 3, all_records
PY
	echo "persisted state: 1 firing, 1 acknowledged, 1 resolved across CLI restarts"
}

checks=(
	"build-binary:check_build_binary"
	"seed-alerts:check_seed_alerts"
	"list-firing:check_list_firing"
	"ack-alert:check_ack_alert"
	"silence-window:check_silence_window"
	"resolve-by-key:check_resolve_by_key"
	"guardrails:check_guardrails"
	"final-state:check_final_state"
)
index=0
while [ "$index" -lt "${#checks[@]}" ]; do
	entry=${checks[$index]}
	name=${entry%%:*}
	fn=${entry#*:}
	run_step "$name" "$fn"
	if [ "${step_statuses[$((index))]}" = fail ]; then
		index=$((index + 1))
		while [ "$index" -lt "${#checks[@]}" ]; do
			rest=${checks[$index]}
			record "${rest%%:*}" skip "skipped after earlier failure" 0 ""
			index=$((index + 1))
		done
		break
	fi
	index=$((index + 1))
done

version=$(tr -d '[:space:]' <"$repo/VERSION" 2>/dev/null || true)
commit=$(git -C "$repo" rev-parse --short=12 HEAD 2>/dev/null || echo packaged)
generated_at=$(date -u +%Y-%m-%dT%H:%M:%SZ)
ok=true
[ "$failures" -eq 0 ] || ok=false

{
	printf '{\n'
	printf '  "product": "certwarden",\n'
	printf '  "kind": "alert-escalation-drill",\n'
	printf '  "version": "%s",\n' "$(json_escape "$version")"
	printf '  "commit": "%s",\n' "$(json_escape "$commit")"
	printf '  "generated_at": "%s",\n' "$generated_at"
	printf '  "ok": %s,\n' "$ok"
	printf '  "failures": %d,\n' "$failures"
	printf '  "report_dir": "%s",\n' "$(json_escape "$report_dir")"
	printf '  "steps": [\n'
	for i in "${!step_names[@]}"; do
		[ "$i" -gt 0 ] && printf ',\n'
		printf '    {"name": "%s", "status": "%s", "duration_ms": %s, "detail": "%s", "log": "%s"}' \
			"$(json_escape "${step_names[$i]}")" \
			"$(json_escape "${step_statuses[$i]}")" \
			"${step_durations[$i]}" \
			"$(json_escape "${step_details[$i]}")" \
			"$(json_escape "${step_logs[$i]}")"
	done
	printf '\n  ]\n'
	printf '}\n'
} >"$json_report"

{
	printf '# certwarden alert escalation drill\n\n'
	printf -- '- version: `%s`\n' "$version"
	printf -- '- commit: `%s`\n' "$commit"
	printf -- '- generated_at: `%s`\n' "$generated_at"
	printf -- '- ok: `%s`\n' "$ok"
	printf -- '- failures: %d\n\n' "$failures"
	printf '| step | status | duration_ms | detail |\n'
	printf '|---|---|---:|---|\n'
	for i in "${!step_names[@]}"; do
		printf '| %s | %s | %s | %s |\n' \
			"${step_names[$i]}" "${step_statuses[$i]}" "${step_durations[$i]}" \
			"${step_details[$i]//|/\\|}"
	done
} >"$md_report"

if [ "$json_stdout" = 1 ]; then
	cat "$json_report"
else
	say "result: $([ "$ok" = true ] && echo PASS || echo FAIL) (${#step_names[@]} steps, $failures failed)"
	say "report: $json_report"
	say "markdown: $md_report"
fi

[ "$ok" = true ]
