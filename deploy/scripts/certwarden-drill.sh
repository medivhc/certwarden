#!/usr/bin/env bash
# Run the installed offline lifecycle drill (issue -> renew -> backup ->
# restore -> verify) on a schedule and keep a bounded history of JSON reports.
#
# Environment (see deploy/examples/drill.env.example):
#   DRILL_ROOT, REPORT_DIR, RETENTION_RUNS, WARDEN_SERVER_BIN, DRILL_DOMAIN,
#   LOCK_FILE
set -euo pipefail
umask 077

DRILL_ROOT=${DRILL_ROOT:-/var/lib/certwarden-drill}
REPORT_DIR=${REPORT_DIR:-$DRILL_ROOT/reports}
RETENTION_RUNS=${RETENTION_RUNS:-8}
WARDEN_SERVER_BIN=${WARDEN_SERVER_BIN:-/usr/local/bin/warden-server}
DRILL_DOMAIN=${DRILL_DOMAIN:-drill.certwarden.internal}
LOCK_FILE=${LOCK_FILE:-/run/lock/certwarden-drill.lock}

die() {
  echo "certwarden-drill: $*" >&2
  exit 1
}

[ -x "$WARDEN_SERVER_BIN" ] || die "warden-server binary not executable: $WARDEN_SERVER_BIN"
command -v flock >/dev/null 2>&1 || die "flock is required"
[ "$RETENTION_RUNS" -ge 1 ] 2>/dev/null || die "RETENTION_RUNS must be a positive integer"

install -d -m 0700 "$DRILL_ROOT" "$REPORT_DIR"
exec 9>"$LOCK_FILE"
flock -n 9 || die "another lifecycle drill is already running"

stamp="$(date -u +%Y%m%dT%H%M%SZ)-$$"
run_dir="$DRILL_ROOT/run-$stamp"
report="$REPORT_DIR/drill-$stamp.json"
tmp="$report.tmp"
install -d -m 0700 "$run_dir"

set +e
"$WARDEN_SERVER_BIN" drill --work-dir "$run_dir" --domain "$DRILL_DOMAIN" --json >"$tmp"
status=$?
set -e
mv "$tmp" "$report"
chmod 0600 "$report"

if [ "$status" -ne 0 ] || ! grep -q '"ok": true' "$report"; then
  echo "certwarden-drill: FAILED (exit $status); report: $report; artifacts: $run_dir" >&2
  exit 1
fi

# Keep the newest N reports and run directories; older entries are removed after
# a successful run so a failure never deletes the evidence operators need.
prune() {
  local keep=$1
  shift
  # shellcheck disable=SC2012 -- generated names never contain spaces or globs.
  ls -1dt "$@" 2>/dev/null | tail -n +"$((keep + 1))" | while IFS= read -r path; do
    rm -rf -- "$path"
  done
}
prune "$RETENTION_RUNS" "$DRILL_ROOT"/run-*
prune "$RETENTION_RUNS" "$REPORT_DIR"/drill-*.json

echo "certwarden-drill: OK; report: $report; artifacts: $run_dir"
