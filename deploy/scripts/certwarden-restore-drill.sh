#!/usr/bin/env bash
# Restore the newest backup into a temporary directory and verify certificate
# usability. A non-zero exit or a report without "ok": true is a hard failure.
#
# Environment (see deploy/examples/restore-drill.env.example):
#   BACKUP_DIR, STAGING_DIR, REPORT_DIR, RETENTION_DAYS, MASTER_KEY,
#   WARDEN_SERVER_BIN, AGE_IDENTITY_FILE, ALLOW_EXPIRED, LOCK_FILE
set -euo pipefail
umask 077

BACKUP_DIR=${BACKUP_DIR:-/var/backups/certwarden}
STAGING_DIR=${STAGING_DIR:-/var/backups/certwarden-staging}
REPORT_DIR=${REPORT_DIR:-/var/backups/certwarden/drills}
RETENTION_DAYS=${RETENTION_DAYS:-400}
MASTER_KEY=${MASTER_KEY:-/etc/certwarden/master.key}
WARDEN_SERVER_BIN=${WARDEN_SERVER_BIN:-/usr/local/bin/warden-server}
AGE_IDENTITY_FILE=${AGE_IDENTITY_FILE:-}
ALLOW_EXPIRED=${ALLOW_EXPIRED:-0}
LOCK_FILE=${LOCK_FILE:-/run/lock/certwarden-drill.lock}

die() {
  echo "certwarden-restore-drill: $*" >&2
  exit 1
}

[ -x "$WARDEN_SERVER_BIN" ] || die "warden-server binary not executable: $WARDEN_SERVER_BIN"
[ -r "$MASTER_KEY" ] || die "master key is not readable: $MASTER_KEY"
[ -d "$BACKUP_DIR" ] || die "backup directory not found: $BACKUP_DIR"
command -v flock >/dev/null 2>&1 || die "flock is required"

install -d -m 0700 "$STAGING_DIR" "$REPORT_DIR"
exec 9>"$LOCK_FILE"
flock -n 9 || die "another restore drill is already running"

ARCHIVE=""
if [ -n "$AGE_IDENTITY_FILE" ]; then
  command -v age >/dev/null 2>&1 || die "age is required when AGE_IDENTITY_FILE is set"
  LATEST_AGE=$(find "$BACKUP_DIR" -maxdepth 1 -type f -name 'certwarden-*.tar.gz.age' | sort | tail -n 1)
  if [ -n "$LATEST_AGE" ]; then
    ARCHIVE="$STAGING_DIR/drill-$(date -u +%Y%m%dT%H%M%SZ).tar.gz"
    trap 'rm -f "$ARCHIVE"' EXIT
    age -d -i "$AGE_IDENTITY_FILE" -o "$ARCHIVE" "$LATEST_AGE"
  fi
fi

if [ -z "$ARCHIVE" ]; then
  ARCHIVE=$(find "$BACKUP_DIR" -maxdepth 1 -type f -name 'certwarden-*.tar.gz' | sort | tail -n 1)
fi
[ -n "$ARCHIVE" ] || die "no backup archive found in $BACKUP_DIR (set AGE_IDENTITY_FILE for encrypted backups)"

STAMP=$(date -u +%Y%m%dT%H%M%SZ)
REPORT="$REPORT_DIR/drill-$STAMP.json"
TMP="$REPORT.tmp"
ARGS=(restore-drill --backup "$ARCHIVE" --master-key "$MASTER_KEY" --json)
if [ "$ALLOW_EXPIRED" = "1" ]; then
  ARGS+=(--allow-expired)
fi

set +e
"$WARDEN_SERVER_BIN" "${ARGS[@]}" >"$TMP"
STATUS=$?
set -e
mv "$TMP" "$REPORT"
chmod 0600 "$REPORT"

if [ "$STATUS" -ne 0 ] || ! grep -q '"ok": true' "$REPORT"; then
  echo "certwarden-restore-drill: FAILED (exit $STATUS); report: $REPORT" >&2
  exit 1
fi

find "$REPORT_DIR" -type f -name 'drill-*.json' -mtime +"$RETENTION_DAYS" -delete
echo "certwarden-restore-drill: OK; report: $REPORT; archive: $(basename "$ARCHIVE")"
