#!/usr/bin/env bash
# Scheduled backup-corruption drill wrapper.
#
# Wraps scripts/drill-backup-corruption.sh with the properties a cron job needs:
# a re-entrancy lock, a hard timeout, a bounded report history, and a non-zero
# exit whenever the drill report is missing or not "ok": true. It never reads or
# writes the production data directory; the drill seeds its own local CA under
# DRILL_ROOT.
#
# Usage:
#   deploy/scripts/certwarden-backup-corruption-drill.sh
#
# Environment (see deploy/examples/backup-corruption.env.example):
#   DRILL_ROOT, REPORT_DIR, RETENTION_RUNS, WARDEN_SERVER_BIN, DRILL_DOMAIN,
#   MAX_BYTES, LOCK_FILE, DRILL_SCRIPT, DRILL_TIMEOUT
set -euo pipefail
umask 077

DRILL_ROOT=${DRILL_ROOT:-/var/lib/certwarden-backup-corruption}
REPORT_DIR=${REPORT_DIR:-$DRILL_ROOT/reports}
RETENTION_RUNS=${RETENTION_RUNS:-8}
WARDEN_SERVER_BIN=${WARDEN_SERVER_BIN:-/usr/local/bin/warden-server}
DRILL_DOMAIN=${DRILL_DOMAIN:-drill.certwarden.internal}
MAX_BYTES=${MAX_BYTES:-1024}
LOCK_FILE=${LOCK_FILE:-/run/lock/certwarden-backup-corruption.lock}
DRILL_TIMEOUT=${DRILL_TIMEOUT:-1800}
DRILL_SCRIPT=${DRILL_SCRIPT:-}

die() {
  echo "certwarden-backup-corruption-drill: $*" >&2
  exit 1
}

[ -x "$WARDEN_SERVER_BIN" ] || die "warden-server binary not executable: $WARDEN_SERVER_BIN"
[ "$RETENTION_RUNS" -ge 1 ] 2>/dev/null || die "RETENTION_RUNS must be a positive integer"
[ "$MAX_BYTES" -ge 1 ] 2>/dev/null || die "MAX_BYTES must be a positive integer"
[ "$DRILL_TIMEOUT" -ge 1 ] 2>/dev/null || die "DRILL_TIMEOUT must be a positive integer"
command -v flock >/dev/null 2>&1 || die "flock is required"
command -v timeout >/dev/null 2>&1 || die "timeout is required"

if [ -z "$DRILL_SCRIPT" ]; then
  if [ -x /usr/local/sbin/certwarden-backup-corruption.sh ]; then
    DRILL_SCRIPT=/usr/local/sbin/certwarden-backup-corruption.sh
  else
    repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
    DRILL_SCRIPT="$repo/scripts/drill-backup-corruption.sh"
  fi
fi
[ -x "$DRILL_SCRIPT" ] || die "backup-corruption drill script not executable: $DRILL_SCRIPT"

install -d -m 0700 "$DRILL_ROOT" "$REPORT_DIR"
exec 9>"$LOCK_FILE"
flock -n 9 || die "another backup-corruption drill is already running"

stamp="$(date -u +%Y%m%dT%H%M%SZ)-$$"
run_dir="$DRILL_ROOT/run-$stamp"
report="$REPORT_DIR/backup-corruption-$stamp.json"
tmp="$report.tmp"
install -d -m 0700 "$run_dir"

set +e
BACKUP_CORRUPTION_MAX_BYTES="$MAX_BYTES" timeout --signal=TERM --kill-after=30 "$DRILL_TIMEOUT" \
  "$DRILL_SCRIPT" --json --work-dir "$run_dir" --binary "$WARDEN_SERVER_BIN" \
  --domain "$DRILL_DOMAIN" >"$tmp" 2>"$run_dir/drill.err"
status=$?
set -e

if [ -s "$tmp" ]; then
  mv "$tmp" "$report"
  chmod 0600 "$report"
else
  rm -f "$tmp"
fi

if [ "$status" -ne 0 ] || [ ! -s "$report" ] || ! grep -Eq '"ok"[[:space:]]*:[[:space:]]*true' "$report"; then
  echo "certwarden-backup-corruption-drill: FAILED (exit $status); report: ${report:-none}; artifacts: $run_dir" >&2
  if [ -s "$run_dir/drill.err" ]; then
    tail -n 20 "$run_dir/drill.err" >&2
  fi
  exit 1
fi

# Keep the newest N reports and wrapper run directories. Pruning happens only
# after a successful run, so a failure never deletes the evidence operators
# need to investigate it.
prune() {
  local keep=$1
  shift
  # shellcheck disable=SC2012 -- generated names never contain spaces or globs.
  ls -1dt "$@" 2>/dev/null | tail -n +"$((keep + 1))" | while IFS= read -r path; do
    rm -rf -- "$path"
  done
}
prune "$RETENTION_RUNS" "$DRILL_ROOT"/run-*
prune "$RETENTION_RUNS" "$REPORT_DIR"/backup-corruption-*.json

echo "certwarden-backup-corruption-drill: OK; report: $report; artifacts: $run_dir"
