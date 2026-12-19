#!/usr/bin/env bash
# Runnable audit retention drill for certwarden.
#
# Exercises the operator-facing `warden-server audit` CLI from docs/CLI.md §10
# against an isolated SQLite data directory seeded with a deterministic audit
# history:
#   build binary -> migrate + seed -> query filters -> boundary queries +
#   text rendering -> JSONL archive export (sha256/permissions/atomic replace)
#   -> prune dry-run -> prune --apply (exclusive cutoff, idempotent) ->
#   guardrail failures -> final persisted state.
#
# It needs no root, systemd, network, production data, or public ACME.
# Results are written as JSON and Markdown under the report directory.
#
# Usage:
#   deploy/tests/audit-drill.sh [--report-dir DIR] [--json]
#
# Environment: GO, TMPDIR, AUDIT_DRILL_REPORT_DIR.
set -euo pipefail

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
go=${GO:-go}
report_dir=${AUDIT_DRILL_REPORT_DIR:-}
json_stdout=0

say() { printf 'audit-drill: %s\n' "$*" >&2; }
detail() { printf '  - %s\n' "$*" >&2; }

usage() {
	cat <<EOF
usage: ${0##*/} [options]

options:
  --report-dir DIR   write audit-drill.json/.md and logs to DIR
  --json             print the JSON report to stdout
  -h, --help         show this help

environment:
  GO, TMPDIR, AUDIT_DRILL_REPORT_DIR

steps:
  build-binary, seed-audit, query-filters, query-bounds, export-archive,
  prune-dryrun, prune-apply, guardrails, final-state.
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
	report_dir="$repo/dist/audit-drill-$stamp"
fi
mkdir -p "$report_dir/logs"
report_dir=$(cd "$report_dir" && pwd)
json_report="$report_dir/audit-drill.json"
md_report="$report_dir/audit-drill.md"
logs="$report_dir/logs"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
bin="$tmp/bin"
data="$tmp/data"
archive="$tmp/archive"
meta="$tmp/fixture.json"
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

check_seed_audit() {
	"$bin/warden-server" migrate --data-dir "$data"
	python3 - "$data/certwarden.db" "$meta" <<'PY'
import datetime
import json
import sqlite3
import sys

db, meta_path = sys.argv[1], sys.argv[2]
now = datetime.datetime.now(datetime.timezone.utc).replace(microsecond=0)
cutoff = now - datetime.timedelta(days=90)
old_at = cutoff - datetime.timedelta(days=1)
after_cutoff = cutoff + datetime.timedelta(seconds=1)
long_detail = '{"note":"' + ("x" * 300) + '"}'

def ts(value):
    return value.strftime("%Y-%m-%dT%H:%M:%SZ")

rows = [
    (ts(old_at), "alice", "agent.create", "agt_old", '{"name":"old-node"}', "req-old"),
    (ts(cutoff), "bob", "certificate.revoke", "cert_edge", '{"reason":"compromised"}', "req-edge"),
    (ts(now - datetime.timedelta(days=5)), "alice", "order.create", "ord_1",
     '{"names":["a.example"],"order":"ord_1"}', "req-a"),
    (ts(now - datetime.timedelta(days=2)), "bob", "order.create", "ord_2", "{}", ""),
    (ts(now - datetime.timedelta(hours=2)), "alice", "agent.revoke", "agt_now",
     '{"reason":"retired"}', "req-now"),
    (ts(now - datetime.timedelta(minutes=5)), "alice", "provider.upsert", "cf_edge",
     long_detail, "req-up"),
]
con = sqlite3.connect(db)
con.executemany(
    """INSERT INTO audit_log(at, actor, action, target, detail_json, request_id)
       VALUES (?, ?, ?, ?, ?, ?)""",
    rows,
)
con.commit()
count = con.execute("SELECT COUNT(*) FROM audit_log").fetchone()[0]
assert count == 6, count
json.dump({
    "now": ts(now),
    "cutoff": ts(cutoff),
    "old_at": ts(old_at),
    "after_cutoff": ts(after_cutoff),
    "future": ts(now + datetime.timedelta(days=1)),
    "long_detail": long_detail,
}, open(meta_path, "w"))
print("seeded isolated SQLite audit_log with", count, "entries across 90d boundary")
PY
}

check_query_filters() {
	"$bin/warden-server" audit --data-dir "$data" --json >"$tmp/q-default.json"
	"$bin/warden-server" audit --data-dir "$data" --since 7d --json >"$tmp/q-7d.json"
	"$bin/warden-server" audit --data-dir "$data" --since all --json >"$tmp/q-all.json"
	"$bin/warden-server" audit --data-dir "$data" --since all --action order.create --json >"$tmp/q-action.json"
	"$bin/warden-server" audit --data-dir "$data" --since all --actor alice --json >"$tmp/q-actor.json"
	"$bin/warden-server" audit --data-dir "$data" --since all --target agt_old --json >"$tmp/q-target.json"
	"$bin/warden-server" audit --data-dir "$data" --since 7d --action order.create --actor bob --json >"$tmp/q-combined.json"
	"$bin/warden-server" audit --data-dir "$data" --since all --limit 2 --json >"$tmp/q-limit.json"
	"$bin/warden-server" audit --data-dir "$data" --since all --action no.such.action --json >"$tmp/q-empty.json"
	python3 - "$meta" "$tmp" "$data/certwarden.db" <<'PY'
import json
import os
import sys

meta = json.load(open(sys.argv[1]))
tmp = sys.argv[2]
db = os.path.join(sys.argv[3])

def load(name):
    return json.load(open(os.path.join(tmp, name)))

def ids(doc):
    return [e["id"] for e in doc["entries"]]

default = load("q-default.json")
assert default["database"] == db, default["database"]
assert default["count"] == 2 and ids(default) == [6, 5], default
assert default.get("since"), default
assert "until" not in default, default

checks = {
    "q-7d.json": ([6, 5, 4, 3], None),
    "q-all.json": ([6, 5, 4, 3, 2, 1], None),
    "q-action.json": ([4, 3], "order.create"),
    "q-actor.json": ([6, 5, 3, 1], None),
    "q-target.json": ([1], None),
    "q-combined.json": ([4], "order.create"),
    "q-limit.json": ([6, 5], None),
}
for name, (want, action) in checks.items():
    doc = load(name)
    assert doc["count"] == len(doc["entries"]), (name, doc["count"])
    assert ids(doc) == want, (name, ids(doc), want)
    if action is not None:
        assert all(e["action"] == action for e in doc["entries"]), name

actor = load("q-actor.json")
assert all(e["actor"] == "alice" for e in actor["entries"]), actor
assert actor["entries"][0]["target"] == "cf_edge", actor["entries"][0]
assert actor["entries"][0]["detail_json"] == meta["long_detail"], "detail not preserved in JSON"
assert actor["entries"][-1]["request_id"] == "req-old", actor["entries"][-1]
all_doc = load("q-all.json")
by_id = {e["id"]: e for e in all_doc["entries"]}
assert by_id[4]["detail_json"] == "{}", by_id[4]
assert "request_id" not in by_id[4], by_id[4]
assert by_id[2]["at"].startswith(meta["cutoff"][:19]), (by_id[2]["at"], meta["cutoff"])
empty = load("q-empty.json")
assert empty["count"] == 0 and empty["entries"] == [], empty
print("default/7d/all/action/actor/target/combined/limit/empty filters and JSON fields match")
PY
}

check_query_bounds() {
	"$bin/warden-server" audit --data-dir "$data" --since "$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["cutoff"])' "$meta")" --json >"$tmp/b-since.json"
	"$bin/warden-server" audit --data-dir "$data" --since all --until "$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["cutoff"])' "$meta")" --json >"$tmp/b-until.json"
	"$bin/warden-server" audit --data-dir "$data" --since all --until "$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["after_cutoff"])' "$meta")" --json >"$tmp/b-after.json"
	"$bin/warden-server" audit --data-dir "$data" >"$tmp/b-text.txt" 2>&1
	"$bin/warden-server" audit --data-dir "$data" --since all --action no.such.action >"$tmp/b-empty.txt" 2>&1
	python3 - "$meta" "$tmp" "$data/certwarden.db" <<'PY'
import json
import os
import sys

meta = json.load(open(sys.argv[1]))
tmp = sys.argv[2]
db = os.path.join(sys.argv[3])

def load(name):
    return json.load(open(os.path.join(tmp, name)))

def ids(doc):
    return [e["id"] for e in doc["entries"]]

since = load("b-since.json")
assert since["since"] == meta["cutoff"], since["since"]
assert since["count"] == 5 and ids(since) == [6, 5, 4, 3, 2], since
assert "until" not in since, since

until = load("b-until.json")
assert until["until"] == meta["cutoff"], until["until"]
assert until["count"] == 1 and ids(until) == [1], until

after = load("b-after.json")
assert after["until"] == meta["after_cutoff"], after["until"]
assert after["count"] == 2 and ids(after) == [2, 1], after

text = open(os.path.join(tmp, "b-text.txt"), encoding="utf-8").read()
assert "audit log: 2 entries" in text, text
assert "database: " + db in text, text
assert "provider.upsert" in text and "cf_edge" in text and "request=req-up" in text, text
expected_clip = meta["long_detail"][:240] + "..."
assert expected_clip in text, "text report missing clipped long detail"
assert meta["long_detail"] not in text, "text report did not clip long detail"
empty_text = open(os.path.join(tmp, "b-empty.txt"), encoding="utf-8").read()
assert "audit log: 0 entries" in empty_text and "no audit entries matched the filters" in empty_text, empty_text
print("inclusive since, exclusive until, text clipping, and empty-match text are pinned")
PY
}

check_export_archive() {
	if [ -e "$archive" ]; then
		echo "archive directory unexpectedly exists before export: $archive"
		return 1
	fi
	"$bin/warden-server" audit export --data-dir "$data" --out "$archive/all.jsonl" --json >"$tmp/exp-full.json"
	"$bin/warden-server" audit export --data-dir "$data" --out "$archive/alice.jsonl" --actor alice --since "$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["cutoff"])' "$meta")" --json >"$tmp/exp-alice.json"
	python3 - "$meta" "$tmp" "$data/certwarden.db" "$archive" <<'PY'
import hashlib
import json
import os
import stat
import sys

meta = json.load(open(sys.argv[1]))
tmp, db, archive = sys.argv[2], sys.argv[3], sys.argv[4]

def parse_archive(path):
    raw = open(path, "rb").read()
    assert raw.endswith(b"\n"), path
    return raw, [json.loads(line) for line in raw.splitlines()]

def check_report(report_path, archive_path, want_count, want_since=None):
    report = json.load(open(report_path))
    raw, entries = parse_archive(archive_path)
    assert os.path.realpath(report["out"]) == os.path.realpath(archive_path), report["out"]
    assert report["database"] == db, report["database"]
    assert report["format"] == "jsonl", report
    assert report["count"] == want_count == len(entries), (report, len(entries))
    assert report["bytes"] == len(raw), (report["bytes"], len(raw))
    assert report["sha256"] == hashlib.sha256(raw).hexdigest(), report["sha256"]
    assert "until" not in report, report
    if want_since is None:
        assert "since" not in report, report
    else:
        assert report.get("since") == want_since, (report.get("since"), want_since)
    return entries

entries = check_report(os.path.join(tmp, "exp-full.json"),
                       os.path.join(archive, "all.jsonl"), 6)
assert stat.S_IMODE(os.stat(archive).st_mode) == 0o700, oct(os.stat(archive).st_mode)
assert stat.S_IMODE(os.stat(os.path.join(archive, "all.jsonl")).st_mode) == 0o600
assert [e["id"] for e in entries] == [1, 2, 3, 4, 5, 6], "export is not chronological"
assert [e["actor"] for e in entries] == ["alice", "bob", "alice", "bob", "alice", "alice"]
assert entries[0]["target"] == "agt_old" and entries[0]["detail_json"] == '{"name":"old-node"}'
assert entries[1]["action"] == "certificate.revoke" and entries[1]["at"].startswith(meta["cutoff"][:19])
assert entries[3]["detail_json"] == "{}" and "request_id" not in entries[3]
assert entries[5]["detail_json"] == meta["long_detail"]
assert entries[5]["request_id"] == "req-up"

alice = check_report(os.path.join(tmp, "exp-alice.json"),
                     os.path.join(archive, "alice.jsonl"), 3, want_since=meta["cutoff"])
assert [e["id"] for e in alice] == [3, 5, 6], [e["id"] for e in alice]
assert all(e["actor"] == "alice" for e in alice), "actor filter leaked"
assert stat.S_IMODE(os.stat(os.path.join(archive, "alice.jsonl")).st_mode) == 0o600
assert sorted(os.listdir(archive)) == ["alice.jsonl", "all.jsonl"], os.listdir(archive)
assert not [n for n in os.listdir(archive) if n.startswith(".") or "audit-export" in n]
print("JSONL archives match sha256/bytes/permissions/order and filtered export fields")
PY
	"$bin/warden-server" audit export --data-dir "$data" --out "$archive/alice.jsonl" --action order.create --json >"$tmp/exp-replace.json"
	python3 - "$tmp" "$data/certwarden.db" "$archive" <<'PY'
import hashlib
import json
import os
import stat
import sys

tmp, db, archive = sys.argv[1], sys.argv[2], sys.argv[3]
report = json.load(open(os.path.join(tmp, "exp-replace.json")))
path = os.path.join(archive, "alice.jsonl")
raw = open(path, "rb").read()
entries = [json.loads(line) for line in raw.splitlines()]
assert report["database"] == db and report["format"] == "jsonl", report
assert report["count"] == 2 == len(entries), (report, len(entries))
assert report["bytes"] == len(raw), (report["bytes"], len(raw))
assert report["sha256"] == hashlib.sha256(raw).hexdigest(), report["sha256"]
assert "since" not in report and "until" not in report, report
assert [e["id"] for e in entries] == [3, 4], [e["id"] for e in entries]
assert all(e["action"] == "order.create" for e in entries), entries
assert stat.S_IMODE(os.stat(path).st_mode) == 0o600
assert sorted(os.listdir(archive)) == ["alice.jsonl", "all.jsonl"], os.listdir(archive)
assert not [n for n in os.listdir(archive) if n.startswith(".") or "audit-export" in n]
print("atomic re-export replaced alice.jsonl with 2 order.create entries and left no temp files")
PY
}

check_prune_dryrun() {
	cutoff=$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["cutoff"])' "$meta")
	"$bin/warden-server" audit prune --data-dir "$data" --older-than "$cutoff" --json >"$tmp/prune-dry.json"
	"$bin/warden-server" audit --data-dir "$data" --since all --json >"$tmp/after-dry.json"
	python3 - "$meta" "$tmp" "$data/certwarden.db" <<'PY'
import json
import os
import sys

meta = json.load(open(sys.argv[1]))
tmp, db = sys.argv[2], os.path.join(sys.argv[3])
dry = json.load(open(os.path.join(tmp, "prune-dry.json")))
assert dry["database"] == db, dry
assert dry["dry_run"] is True, dry
assert dry["before"] == meta["cutoff"], dry
assert dry["older_than"] == meta["cutoff"], dry
assert dry["matched"] == 1 and dry["deleted"] == 0, dry
after = json.load(open(os.path.join(tmp, "after-dry.json")))
assert after["count"] == 6, "dry-run changed the audit table"
print("dry-run reports matched=1 deleted=0 and leaves all 6 rows intact")
PY
}

check_prune_apply() {
	cutoff=$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["cutoff"])' "$meta")
	"$bin/warden-server" audit prune --data-dir "$data" --older-than "$cutoff" --apply --json >"$tmp/prune-apply.json"
	"$bin/warden-server" audit --data-dir "$data" --since all --json >"$tmp/after-apply.json"
	"$bin/warden-server" audit prune --data-dir "$data" --older-than "$cutoff" --apply --json >"$tmp/prune-again.json"
	"$bin/warden-server" audit export --data-dir "$data" --out "$archive/post-prune.jsonl" --json >"$tmp/exp-post.json"
	python3 - "$meta" "$tmp" "$data/certwarden.db" "$archive" <<'PY'
import hashlib
import json
import os
import sys

meta = json.load(open(sys.argv[1]))
tmp, db, archive = sys.argv[2], os.path.join(sys.argv[3]), sys.argv[4]
apply = json.load(open(os.path.join(tmp, "prune-apply.json")))
assert apply["database"] == db and apply["dry_run"] is False, apply
assert apply["matched"] == 1 and apply["deleted"] == 1, apply
assert apply["before"] == meta["cutoff"] and apply["older_than"] == meta["cutoff"], apply
after = json.load(open(os.path.join(tmp, "after-apply.json")))
assert after["count"] == 5, after
assert [e["id"] for e in after["entries"]] == [6, 5, 4, 3, 2], after
assert all(e["id"] != 1 for e in after["entries"])
boundary = [e for e in after["entries"] if e["id"] == 2]
assert boundary and boundary[0]["target"] == "cert_edge", "exclusive cutoff deleted the boundary row"
again = json.load(open(os.path.join(tmp, "prune-again.json")))
assert again["dry_run"] is False and again["matched"] == 0 and again["deleted"] == 0, again
assert json.load(open(os.path.join(tmp, "after-apply.json")))["count"] == 5
post_report = json.load(open(os.path.join(tmp, "exp-post.json")))
post_path = os.path.join(archive, "post-prune.jsonl")
raw = open(post_path, "rb").read()
post_entries = [json.loads(line) for line in raw.splitlines()]
assert post_report["count"] == 5 == len(post_entries), post_report
assert post_report["bytes"] == len(raw), post_report
assert post_report["sha256"] == hashlib.sha256(raw).hexdigest(), post_report
assert [e["id"] for e in post_entries] == [2, 3, 4, 5, 6], post_entries
assert sorted(os.listdir(archive)) == ["alice.jsonl", "all.jsonl", "post-prune.jsonl"], os.listdir(archive)
print("apply deleted only the 1 pre-cutoff row, preserved boundary row 2, and is idempotent")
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
		echo "guardrail output missing $pattern for: $*"
		cat "$tmp/guard.out"
		return 1
	fi
}

check_guardrails() {
	expect_fail "invalid --since" audit --data-dir "$data" --since nope
	expect_fail "--limit must be between 1 and 1000" audit --data-dir "$data" --limit 0
	expect_fail "--limit must be between 1 and 1000" audit --data-dir "$data" --limit 1001
	expect_fail "empty time range" audit --data-dir "$data" --since "$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["now"])' "$meta")" --until "$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["cutoff"])' "$meta")"
	expect_fail "run migrate or serve once" audit --data-dir "$data" --db "$tmp/missing.db"
	expect_fail "unknown subcommand" audit frobnicate --data-dir "$data"
	expect_fail "unexpected arguments: [extra]" audit --data-dir "$data" extra
	expect_fail "--out is required" audit export --data-dir "$data"
	expect_fail "flag provided but not defined" audit export --data-dir "$data" --out "$tmp/archive/limit.jsonl" --limit 2
	expect_fail "empty time range" audit export --data-dir "$data" --out "$tmp/archive/bad-range.jsonl" --since "$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["now"])' "$meta")" --until "$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["cutoff"])' "$meta")"
	expect_fail "run migrate or serve once" audit export --data-dir "$data" --db "$tmp/missing.db" --out "$archive/alice.jsonl"
	expect_fail "--older-than is required" audit prune --data-dir "$data"
	expect_fail "duration must be positive" audit prune --data-dir "$data" --older-than 0s
	expect_fail "is not a positive duration" audit prune --data-dir "$data" --older-than -1d
	expect_fail "is not a finite retention window" audit prune --data-dir "$data" --older-than all
	expect_fail "timestamp must be in the past" audit prune --data-dir "$data" --older-than "$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["future"])' "$meta")"
	expect_fail "unexpected arguments: [extra]" audit prune --data-dir "$data" --older-than 30d extra
	echo "invalid query/export/prune flags, ranges, missing DB, and bad retention values rejected"
}

check_final_state() {
	"$bin/warden-server" audit --data-dir "$data" --since all --json >"$tmp/final-audit.json"
	python3 - "$tmp" "$data/certwarden.db" "$archive" <<'PY'
import hashlib
import json
import os
import stat
import sys

tmp, db, archive = sys.argv[1], sys.argv[2], sys.argv[3]
doc = json.load(open(os.path.join(tmp, "final-audit.json")))
assert doc["database"] == db and doc["count"] == 5, doc
assert [e["id"] for e in doc["entries"]] == [6, 5, 4, 3, 2], doc
assert [e["target"] for e in doc["entries"]] == ["cf_edge", "agt_now", "ord_2", "ord_1", "cert_edge"]
assert sorted(os.listdir(archive)) == ["alice.jsonl", "all.jsonl", "post-prune.jsonl"], os.listdir(archive)
assert not [n for n in os.listdir(archive) if n.startswith(".") or "audit-export" in n]

alice_raw = open(os.path.join(archive, "alice.jsonl"), "rb").read()
alice_entries = [json.loads(line) for line in alice_raw.splitlines()]
assert [e["id"] for e in alice_entries] == [3, 4], "failed export clobbered the existing archive"
assert len(alice_raw.splitlines()) == 2
all_raw = open(os.path.join(archive, "all.jsonl"), "rb").read()
assert [json.loads(line)["id"] for line in all_raw.splitlines()] == [1, 2, 3, 4, 5, 6]
post_raw = open(os.path.join(archive, "post-prune.jsonl"), "rb").read()
assert [json.loads(line)["id"] for line in post_raw.splitlines()] == [2, 3, 4, 5, 6]
for name in ("alice.jsonl", "all.jsonl", "post-prune.jsonl"):
    path = os.path.join(archive, name)
    assert stat.S_IMODE(os.stat(path).st_mode) == 0o600, (name, oct(os.stat(path).st_mode))
    assert os.path.getsize(path) > 0, name
print("final audit table has 5 rows; pre/post-prune archives and failed-export target are intact")
PY
}

checks=(
	"build-binary:check_build_binary"
	"seed-audit:check_seed_audit"
	"query-filters:check_query_filters"
	"query-bounds:check_query_bounds"
	"export-archive:check_export_archive"
	"prune-dryrun:check_prune_dryrun"
	"prune-apply:check_prune_apply"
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
	printf '  "kind": "audit-drill",\n'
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
	printf '# certwarden audit drill\n\n'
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
