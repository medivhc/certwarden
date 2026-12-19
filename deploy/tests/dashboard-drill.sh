#!/usr/bin/env bash
# Runnable dashboard publish/reconciliation drill for certwarden.
#
# Exercises the operator-facing `warden-server dashboard` CLI against an
# isolated SQLite data directory seeded with certificates spanning every
# derived state and agent drift:
#   build binary -> migrate + seed -> JSON snapshot invariants -> publish
#   static assets -> custom thresholds -> guardrail failures -> republish
#   final state.
#
# It needs no root, systemd, network, production data, or public ACME.
# Results are written as JSON and Markdown under the report directory.
#
# Usage:
#   deploy/tests/dashboard-drill.sh [--report-dir DIR] [--json]
#
# Environment: GO, TMPDIR, DASHBOARD_DRILL_REPORT_DIR.
set -euo pipefail

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
go=${GO:-go}
report_dir=${DASHBOARD_DRILL_REPORT_DIR:-}
json_stdout=0

say() { printf 'dashboard-drill: %s\n' "$*" >&2; }
detail() { printf '  - %s\n' "$*" >&2; }

usage() {
	cat <<EOF
usage: ${0##*/} [options]

options:
  --report-dir DIR   write dashboard-drill.json/.md and logs to DIR
  --json             print the JSON report to stdout
  -h, --help         show this help

environment:
  GO, TMPDIR, DASHBOARD_DRILL_REPORT_DIR

steps:
  build-binary, seed-dashboard, snapshot-json, publish-directory,
  custom-thresholds, guardrails, final-state.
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
	report_dir="$repo/dist/dashboard-drill-$stamp"
fi
mkdir -p "$report_dir/logs"
report_dir=$(cd "$report_dir" && pwd)
json_report="$report_dir/dashboard-drill.json"
md_report="$report_dir/dashboard-drill.md"
logs="$report_dir/logs"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
bin="$tmp/bin"
data="$tmp/data"
out="$tmp/dashboard"
custom="$tmp/dashboard-custom"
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

check_seed_dashboard() {
	"$bin/warden-server" migrate --data-dir "$data"
	python3 - "$data/certwarden.db" <<'PY'
import datetime
import sqlite3
import sys

db = sys.argv[1]
now = datetime.datetime.now(datetime.timezone.utc).replace(microsecond=0)

def ts(delta):
    return (now + delta).strftime("%Y-%m-%dT%H:%M:%SZ")

con = sqlite3.connect(db)
certs = [
    ("cert_ok", "ok.example", "2024-01-01T00:00:00Z", 90, "active", 2, "sha256:ok-current", None),
    ("cert_warn", "warn.example", "2024-01-01T00:00:00Z", 20, "active", 1, "sha256:warn", None),
    ("cert_crit", "crit.example", "2024-01-01T00:00:00Z", 3, "active", 1, "sha256:crit", None),
    ("cert_expired_active", "expired.example", "2024-01-01T00:00:00Z", -1, "active", 1, "sha256:expired-active", None),
    ("cert_stored_expired", "stored-expired.example", "2024-01-01T00:00:00Z", 15, "expired", 1, "sha256:stored-expired", None),
    ("cert_revoked", "revoked.example", "2024-01-01T00:00:00Z", -4, "revoked", 3, "sha256:revoked", ts(datetime.timedelta(days=-1))),
]
for cid, domain, not_before, days, status, version, fp, revoked in certs:
    con.execute(
        """INSERT INTO certificates
           (id, primary_domain, key_type, issuer, serial, fingerprint_sha256,
            not_before, not_after, status, current_version, created_at, updated_at, revoked_at)
           VALUES (?, ?, 'ecdsa-p256', 'Drill CA', ?, ?, ?, ?, ?, ?, ?, ?, ?)""",
        (cid, domain, "serial-" + cid, fp, not_before,
         ts(datetime.timedelta(days=days)), status, version, ts(datetime.timedelta(days=-100)),
         ts(datetime.timedelta(hours=-1)), revoked),
    )

con.executemany(
    "INSERT INTO certificate_names(certificate_id, name, is_wildcard) VALUES (?, ?, 0)",
    [("cert_ok", "ok.example"), ("cert_ok", "www.ok.example")],
)

agents = [
    ("agt_alpha", "edge-a", "active", "v1.5.0", ts(datetime.timedelta(days=-100)),
     ts(datetime.timedelta(minutes=-2)), None),
    ("agt_beta", "edge-b", "active", "v1.4.0", ts(datetime.timedelta(days=-90)),
     ts(datetime.timedelta(hours=-1)), None),
    ("agt_old", "edge-old", "revoked", "v1.0.0", ts(datetime.timedelta(days=-120)),
     ts(datetime.timedelta(days=-30)), ts(datetime.timedelta(days=-5))),
]
for aid, name, status, version, created, last_seen, revoked in agents:
    con.execute(
        """INSERT INTO agents
           (id, name, signing_public_key, encryption_public_key, status, version,
            created_at, last_seen_at, revoked_at)
           VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)""",
        (aid, name, "ed25519:" + aid, "x25519:" + aid, status, version, created, last_seen, revoked),
    )

reports = [
    ("agt_alpha", "cert_ok", 2, "sha256:ok-current", "ok", "", -2),
    ("agt_beta", "cert_ok", 1, "sha256:ok-stale", "failed", "reload failed: permission denied", -60),
    ("agt_alpha", "cert_warn", 1, "sha256:warn", "skipped", "", -3),
    ("agt_alpha", "cert_crit", 2, "sha256:crit", "failed", "reload failed: timeout", -4),
    ("agt_beta", "cert_crit", 2, "sha256:crit-stale", "failed", "reload failed: timeout", -90),
]
for aid, cid, version, fp, status, err, minutes in reports:
    con.execute(
        """INSERT INTO agent_cert_reports
           (agent_id, certificate_id, version, fingerprint_sha256, installed_at,
            last_seen_at, reload_status, reload_error)
           VALUES (?, ?, ?, ?, ?, ?, ?, ?)""",
        (aid, cid, version, fp, ts(datetime.timedelta(days=-1)),
         ts(datetime.timedelta(minutes=minutes)), status, err),
    )

renewals = [
    ("ren_old", "cert_ok", "scheduler", "failed", -30, -30, -30, "old renewal failure", -30),
    ("ren_new", "cert_ok", "scheduler", "succeeded", -1, -1, -1, "", -1),
    ("ren_warn", "cert_warn", "ari", "scheduled", 0, None, None, "", 0),
]
for rid, cid, trigger, status, sched_d, start_d, finish_d, err, created_d in renewals:
    con.execute(
        """INSERT INTO renewals
           (id, certificate_id, trigger, status, scheduled_at, started_at,
            finished_at, error, created_at)
           VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)""",
        (
            rid, cid, trigger, status,
            ts(datetime.timedelta(days=sched_d, hours=1)),
            None if start_d is None else ts(datetime.timedelta(days=start_d)),
            None if finish_d is None else ts(datetime.timedelta(days=finish_d, minutes=5)),
            err,
            ts(datetime.timedelta(days=created_d, hours=2)),
        ),
    )

con.commit()
counts = {
    "certificates": con.execute("SELECT COUNT(*) FROM certificates").fetchone()[0],
    "agents": con.execute("SELECT COUNT(*) FROM agents").fetchone()[0],
    "reports": con.execute("SELECT COUNT(*) FROM agent_cert_reports").fetchone()[0],
    "renewals": con.execute("SELECT COUNT(*) FROM renewals").fetchone()[0],
}
assert counts == {"certificates": 6, "agents": 3, "reports": 5, "renewals": 3}, counts
print("seeded isolated SQLite fixture:", counts)
PY
}

check_snapshot_json() {
	"$bin/warden-server" dashboard --data-dir "$data" --json >"$tmp/snapshot.json"
	python3 - "$tmp/snapshot.json" <<'PY'
import datetime
import json
import math
import re
import sys

def parse_ts(value):
    value = value.replace("Z", "+00:00")
    return datetime.datetime.fromisoformat(re.sub(r"(\.\d{6})\d+", r"\1", value))

doc = json.load(open(sys.argv[1]))
assert doc["summary"] == {
    "total": 6, "ok": 1, "warning": 1, "critical": 1,
    "expired": 2, "revoked": 1, "drift": 2,
}, doc["summary"]
now = parse_ts(doc["generated_at"])
certs = doc["certificates"]
assert [c["id"] for c in certs] == [
    "cert_revoked", "cert_expired_active", "cert_crit",
    "cert_stored_expired", "cert_warn", "cert_ok",
], [c["id"] for c in certs]
by_id = {c["id"]: c for c in certs}
expected_states = {
    "cert_ok": "ok", "cert_warn": "warning", "cert_crit": "critical",
    "cert_expired_active": "expired", "cert_stored_expired": "expired",
    "cert_revoked": "revoked",
}
for cid, state in expected_states.items():
    assert by_id[cid]["state"] == state, (cid, by_id[cid]["state"], state)
    not_after = parse_ts(by_id[cid]["not_after"])
    expected_days = max(0, math.ceil((not_after - now).total_seconds() / 86400))
    assert by_id[cid]["days_left"] == expected_days, (
        cid, by_id[cid]["days_left"], expected_days,
    )
assert by_id["cert_ok"]["names"] == ["ok.example", "www.ok.example"], by_id["cert_ok"]["names"]
assert by_id["cert_warn"]["names"] == ["warn.example"], by_id["cert_warn"]["names"]
assert by_id["cert_ok"]["last_renewal"]["id"] == "ren_new", by_id["cert_ok"]["last_renewal"]
assert by_id["cert_ok"]["last_renewal"]["status"] == "succeeded"
assert by_id["cert_warn"]["last_renewal"]["id"] == "ren_warn"
assert "error" not in by_id["cert_warn"]["last_renewal"]
assert "last_renewal" not in by_id["cert_crit"], by_id["cert_crit"]

ok_agents = by_id["cert_ok"]["agents"]
assert [a["agent_name"] for a in ok_agents] == ["edge-a", "edge-b"], ok_agents
assert [a["drift"] for a in ok_agents] == [False, True], ok_agents
assert ok_agents[1]["reload_status"] == "failed"
assert ok_agents[1]["reload_error"] == "reload failed: permission denied"
crit_agents = by_id["cert_crit"]["agents"]
assert [a["drift"] for a in crit_agents] == [True, True], crit_agents

agents = doc["agents"]
assert [a["name"] for a in agents] == ["edge-a", "edge-b", "edge-old"], agents
assert [a["installed_certificates"] for a in agents] == [3, 2, 0], agents
assert agents[0]["last_reload_status"] == "ok", agents[0]
assert agents[1]["last_reload_status"] == "failed", agents[1]
assert agents[2]["last_reload_status"] == "", agents[2]
print("snapshot summary, ordering, states, days_left, renewals, drift, and agents match")
PY
}

check_publish_directory() {
	"$bin/warden-server" dashboard --data-dir "$data" --out "$out"
	python3 - "$out" "$tmp/snapshot.json" <<'PY'
import json
import os
import stat
import sys

out, snapshot_path = sys.argv[1], sys.argv[2]
entries = sorted(os.listdir(out))
assert entries == ["app.js", "index.html", "status.json", "styles.css"], entries
for name in entries:
    path = os.path.join(out, name)
    assert os.path.isfile(path), path
    assert os.path.getsize(path) > 0, (name, os.path.getsize(path))
    assert not name.startswith(".") and ".tmp-" not in name, name
assert stat.S_IMODE(os.stat(os.path.join(out, "status.json")).st_mode) == 0o644

index = open(os.path.join(out, "index.html"), encoding="utf-8").read()
for needle in ("styles.css", "app.js", "status.json"):
    assert needle in index, "index.html does not reference " + needle

published = json.load(open(os.path.join(out, "status.json"), encoding="utf-8"))
snapshot = json.load(open(snapshot_path, encoding="utf-8"))
for key in ("summary", "agents"):
    assert published[key] == snapshot[key], (key, published[key], snapshot[key])
assert [(c["id"], c["state"], c["days_left"]) for c in published["certificates"]] == [
    (c["id"], c["state"], c["days_left"]) for c in snapshot["certificates"]
], "published status.json certificates differ from --json snapshot"
print("published 4 assets atomically with matching status.json and no temp files")
PY
}

check_custom_thresholds() {
	"$bin/warden-server" dashboard --data-dir "$data" --out "$custom" \
		--warning 336h --critical 72h
	python3 - "$custom" <<'PY'
import json
import os
import sys

out = sys.argv[1]
assert sorted(os.listdir(out)) == ["app.js", "index.html", "status.json", "styles.css"]
doc = json.load(open(os.path.join(out, "status.json"), encoding="utf-8"))
assert doc["summary"] == {
    "total": 6, "ok": 2, "warning": 0, "critical": 1,
    "expired": 2, "revoked": 1, "drift": 2,
}, doc["summary"]
states = {c["id"]: c["state"] for c in doc["certificates"]}
assert states["cert_warn"] == "ok", states
assert states["cert_crit"] == "critical", states
print("336h/72h thresholds reclassified warning -> ok without changing lifecycle states")
PY
}

expect_fail() {
	local pattern=$1
	shift
	if "$bin/warden-server" "$@" >"$tmp/guard.out" 2>&1; then
		echo "guardrail unexpectedly succeeded: $*"
		return 1
	fi
	if ! grep -qF -- "$pattern" "$tmp/guard.out"; then
		echo "guardrail output missing $pattern:"
		cat "$tmp/guard.out"
		return 1
	fi
}

check_guardrails() {
	expect_fail "nothing to do" dashboard --data-dir "$data"
	expect_fail "must be greater than zero" dashboard --data-dir "$data" --json --warning 0s
	expect_fail "must not exceed" dashboard --data-dir "$data" --json --warning 24h --critical 48h
	expect_fail "not readable" dashboard --db "$tmp/missing.db" --json
	expect_fail "unexpected argument" dashboard --data-dir "$data" --json extra
	expect_fail "could not open" dashboard --data-dir "$data" --json --warning nope
	echo "nothing-to-do, non-positive, critical>warning, missing DB, extra args, invalid duration rejected"
}

check_final_state() {
	"$bin/warden-server" dashboard --data-dir "$data" --out "$out"
	"$bin/warden-server" dashboard --data-dir "$data" --json >"$tmp/final-snapshot.json"
	python3 - "$out" "$tmp/final-snapshot.json" <<'PY'
import datetime
import json
import os
import re
import stat
import sys

def parse_ts(value):
    value = value.replace("Z", "+00:00")
    return datetime.datetime.fromisoformat(re.sub(r"(\.\d{6})\d+", r"\1", value))

out, snapshot_path = sys.argv[1], sys.argv[2]
entries = sorted(os.listdir(out))
assert entries == ["app.js", "index.html", "status.json", "styles.css"], entries
assert not [n for n in entries if n.startswith(".") or ".tmp-" in n], entries
assert stat.S_IMODE(os.stat(os.path.join(out, "status.json")).st_mode) == 0o644
published = json.load(open(os.path.join(out, "status.json"), encoding="utf-8"))
fresh = json.load(open(snapshot_path, encoding="utf-8"))
assert published["summary"] == fresh["summary"], (
    published["summary"], fresh["summary"],
)
assert [(c["id"], c["state"]) for c in published["certificates"]] == [
    (c["id"], c["state"]) for c in fresh["certificates"]
], "republished page state changed unexpectedly"
published_at = parse_ts(published["generated_at"])
fresh_at = parse_ts(fresh["generated_at"])
assert published_at <= fresh_at, (published_at, fresh_at)
print("republished status.json matches a fresh snapshot and leaves no temp files")
PY
}

checks=(
	"build-binary:check_build_binary"
	"seed-dashboard:check_seed_dashboard"
	"snapshot-json:check_snapshot_json"
	"publish-directory:check_publish_directory"
	"custom-thresholds:check_custom_thresholds"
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
	printf '  "kind": "dashboard-drill",\n'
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
	printf '# certwarden dashboard drill\n\n'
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
