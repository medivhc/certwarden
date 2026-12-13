#!/usr/bin/env bash
# End-to-end rehearsal of the scheduled backup-corruption drill failure path.
#
# Proves the chain operators rely on after p47:
#
#   cron/systemd -> certwarden-backup-corruption-drill.sh -> drill failure
#     -> non-zero exit + retained evidence
#     -> FAILURE_WEBHOOK_URL (certwarden.alert/v1) and/or FAILURE_HOOK
#
# The script starts a local HTTP sink, runs the wrapper once with a deliberately
# broken drill (failure path) and once with the real local-CA drill (success
# path), then asserts that only the failure path reports. No production data,
# public ACME, root, systemd, or mail transport is touched.
#
# Usage:
#   deploy/tests/backup-corruption-cron-failure.sh [--keep] [--json]
#
# Environment:
#   WARDEN_SERVER_BIN   built server binary (default: <repo>/bin/warden-server)
#   BACKUP_CORRUPTION_FAILURE_KEEP  1 = keep the temporary work directory
set -euo pipefail

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
keep=${BACKUP_CORRUPTION_FAILURE_KEEP:-0}
json_stdout=0

say() { printf 'backup-corruption-cron-failure: %s\n' "$*" >&2; }
log() { printf '  - %s\n' "$*" >&2; }
fail() {
	printf 'backup-corruption-cron-failure: FAILED: %s\n' "$*" >&2
	exit 1
}

usage() {
	cat <<EOF
usage: ${0##*/} [--keep] [--json]

Runs the cron drill failure-reporting rehearsal.

options:
  --keep   keep the temporary work directory
  --json   print a compact JSON summary to stdout
  -h, --help
EOF
}

while [ $# -gt 0 ]; do
	case "$1" in
	--keep) keep=1; shift ;;
	--json) json_stdout=1; shift ;;
	-h | --help) usage; exit 0 ;;
	*) usage >&2; fail "unknown option: $1" ;;
	esac
done

wrapper="$repo/deploy/scripts/certwarden-backup-corruption-drill.sh"
drill="$repo/scripts/drill-backup-corruption.sh"
bin=${WARDEN_SERVER_BIN:-$repo/bin/warden-server}

[ -x "$wrapper" ] || fail "wrapper is not executable: $wrapper"
[ -x "$drill" ] || fail "drill is not executable: $drill"
[ -x "$bin" ] || fail "warden-server binary not executable: $bin (run 'make server')"
for tool in python3 curl flock timeout; do
	command -v "$tool" >/dev/null 2>&1 || fail "missing required tool: $tool"
done

tmp=$(mktemp -d)
receiver=
cleanup() {
	local status=$?
	[ -n "$receiver" ] && kill "$receiver" 2>/dev/null || true
	[ -n "$receiver" ] && wait "$receiver" 2>/dev/null || true
	if [ "$keep" = 0 ] && [ "$status" -eq 0 ]; then
		rm -rf "$tmp"
	else
		printf 'backup-corruption-cron-failure: keeping work directory %s\n' "$tmp" >&2
	fi
}
trap cleanup EXIT

# --------------------------------------------------------------- receiver
port_file="$tmp/receiver.port"
body_file="$tmp/receiver.body"
python3 - "$port_file" "$body_file" <<'PY' &
import sys
from http.server import BaseHTTPRequestHandler, HTTPServer

port_file, body_file = sys.argv[1], sys.argv[2]

class Handler(BaseHTTPRequestHandler):
    def do_POST(self):
        n = int(self.headers.get("Content-Length", 0))
        body = self.rfile.read(n)
        with open(body_file, "ab") as fh:
            fh.write(body + b"\n")
        self.send_response(204)
        self.end_headers()

    def log_message(self, *args):
        pass

srv = HTTPServer(("127.0.0.1", 0), Handler)
with open(port_file, "w") as fh:
    fh.write(str(srv.server_address[1]))
srv.serve_forever()
PY
receiver=$!
for _ in $(seq 1 50); do
	[ -s "$port_file" ] && break
	sleep 0.1
done
[ -s "$port_file" ] || fail "local webhook receiver did not start"
port=$(cat "$port_file")
hook_url="http://127.0.0.1:$port/hook"

# --------------------------------------------------------- failure path
say "step 1/2: deliberately broken drill reports through webhook and hook"
fail_root="$tmp/failure"
mkdir -p "$fail_root"
fake_drill="$tmp/failing-drill.sh"
cat >"$fake_drill" <<'SH'
#!/usr/bin/env bash
printf '{"ok": false, "failures": 1}\n'
exit 1
SH
chmod +x "$fake_drill"
hook_file="$tmp/hook.json"
set +e
DRILL_ROOT="$fail_root" REPORT_DIR="$fail_root/reports" \
	LOCK_FILE="$fail_root/drill.lock" WARDEN_SERVER_BIN="$bin" \
	DRILL_SCRIPT="$fake_drill" FAILURE_WEBHOOK_URL="$hook_url" \
	FAILURE_HOOK="cat > $hook_file" \
	bash "$wrapper" >"$tmp/failure.out" 2>"$tmp/failure.err"
failure_rc=$?
set -e
[ "$failure_rc" -ne 0 ] || fail "broken drill exited 0; failure path did not report"
grep -q 'FAILED' "$tmp/failure.err" || fail "failure output does not say FAILED"
[ -s "$body_file" ] || fail "FAILURE_WEBHOOK_URL received no payload"
[ -s "$hook_file" ] || fail "FAILURE_HOOK did not receive a payload"
grep -Eq '"schema": *"certwarden.alert/v1"' "$body_file" || fail "webhook payload schema is wrong"
grep -Eq '"type": *"drill.failed"' "$body_file" || fail "webhook payload type is wrong"
grep -Eq '"severity": *"critical"' "$body_file" || fail "webhook payload severity is wrong"
grep -Eq '"exit_code": *1' "$body_file" || fail "webhook payload exit_code is wrong"
grep -Eq '"report": *"[^"]*backup-corruption-[^"]*\.json"' "$body_file" || fail "webhook payload has no report path"
grep -Eq '"artifacts": *"[^"]*run-' "$body_file" || fail "webhook payload has no artifacts path"
grep -Eq '"drill": *"backup-corruption"' "$body_file" || fail "webhook payload drill name is wrong"
cmp -s "$body_file" <(printf '%s\n' "$(cat "$hook_file")") || fail "webhook and FAILURE_HOOK payloads differ"
run_dir=$(sed -n 's/.*artifacts: \([^ ]*\).*/\1/p' "$tmp/failure.err" | tail -n 1)
[ -n "$run_dir" ] && [ -f "$run_dir/drill.err" ] || fail "failure evidence (drill.err) was not retained"
log "exit=$failure_rc webhook+hook delivered; evidence=$run_dir"

# --------------------------------------------------------- success path
say "step 2/2: real drill succeeds without sending a failure report"
success_root="$tmp/success"
mkdir -p "$success_root"
before=$(wc -l <"$body_file")
set +e
DRILL_ROOT="$success_root" REPORT_DIR="$success_root/reports" \
	LOCK_FILE="$success_root/drill.lock" WARDEN_SERVER_BIN="$bin" \
	DRILL_SCRIPT="$drill" FAILURE_WEBHOOK_URL="$hook_url" \
	FAILURE_HOOK="cat > $tmp/success-hook.json" \
	bash "$wrapper" >"$tmp/success.out" 2>"$tmp/success.err"
success_rc=$?
set -e
[ "$success_rc" -eq 0 ] || fail "real drill failed: $(tail -n 3 "$tmp/success.err" | tr '\n' ' ')"
after=$(wc -l <"$body_file")
[ "$after" -eq "$before" ] || fail "success path reported a failure ($before -> $after webhook payloads)"
[ ! -e "$tmp/success-hook.json" ] || fail "success path invoked FAILURE_HOOK"
grep -q 'certwarden-backup-corruption-drill: OK' "$tmp/success.out" || fail "success summary missing"
report=$(sed -n 's/.*report: \([^;]*\);.*/\1/p' "$tmp/success.out")
[ -n "$report" ] && [ -s "$report" ] || fail "success report missing"
grep -Eq '"ok": *true' "$report" || fail "success report is not ok: true"
log "exit=0 no failure notification; report=$report"

summary="PASS: failure path reports via webhook+hook and keeps evidence; success path stays quiet"
say "$summary"
if [ "$json_stdout" = 1 ]; then
	python3 - "$failure_rc" "$run_dir" "$report" <<'PY'
import json
import sys
print(json.dumps({
    "ok": True,
    "failure_exit": int(sys.argv[1]),
    "failure_artifacts": sys.argv[2],
    "success_report": sys.argv[3],
    "failure_reported": True,
    "success_reported": False,
}, sort_keys=True))
PY
fi
