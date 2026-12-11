#!/usr/bin/env bash
# Create an encrypted certwarden backup.
#
# Environment (see deploy/examples/backup.env.example):
#   DATA_DIR, STAGING_DIR, BACKUP_DIR, RETENTION_DAYS,
#   WARDEN_SERVER_BIN, AGE_RECIPIENT_FILE, ALLOW_UNENCRYPTED, LOCK_FILE
set -euo pipefail
umask 077

DATA_DIR=${DATA_DIR:-/var/lib/certwarden}
STAGING_DIR=${STAGING_DIR:-/var/backups/certwarden-staging}
BACKUP_DIR=${BACKUP_DIR:-/var/backups/certwarden}
RETENTION_DAYS=${RETENTION_DAYS:-400}
WARDEN_SERVER_BIN=${WARDEN_SERVER_BIN:-/usr/local/bin/warden-server}
AGE_RECIPIENT_FILE=${AGE_RECIPIENT_FILE:-}
ALLOW_UNENCRYPTED=${ALLOW_UNENCRYPTED:-0}
LOCK_FILE=${LOCK_FILE:-/run/lock/certwarden-backup.lock}

die() {
  echo "certwarden-backup: $*" >&2
  exit 1
}

[ -x "$WARDEN_SERVER_BIN" ] || die "warden-server binary not executable: $WARDEN_SERVER_BIN"
[ -d "$DATA_DIR" ] || die "data directory not found: $DATA_DIR"
command -v flock >/dev/null 2>&1 || die "flock is required"

install -d -m 0700 "$STAGING_DIR" "$BACKUP_DIR"
exec 9>"$LOCK_FILE"
flock -n 9 || die "another backup is already running"

STAMP=$(date -u +%Y%m%dT%H%M%SZ)
ARCHIVE="$STAGING_DIR/certwarden-$STAMP.tar.gz"
DEST=""
OK=0
trap 'rm -f "$ARCHIVE"; if [ "$OK" != 1 ] && [ -n "$DEST" ]; then rm -f "$DEST"; fi' EXIT

"$WARDEN_SERVER_BIN" backup --data-dir "$DATA_DIR" --out "$ARCHIVE"

if [ -n "$AGE_RECIPIENT_FILE" ]; then
  command -v age >/dev/null 2>&1 || die "age is required when AGE_RECIPIENT_FILE is set"
  [ -r "$AGE_RECIPIENT_FILE" ] || die "age recipient file is not readable: $AGE_RECIPIENT_FILE"
  DEST="$BACKUP_DIR/certwarden-$STAMP.tar.gz.age"
  age -R "$AGE_RECIPIENT_FILE" -o "$DEST" "$ARCHIVE"
  chmod 0600 "$DEST"
elif [ "$ALLOW_UNENCRYPTED" = "1" ]; then
  DEST="$BACKUP_DIR/certwarden-$STAMP.tar.gz"
  install -m 0600 "$ARCHIVE" "$DEST"
else
  die "refusing to store an unencrypted backup; set AGE_RECIPIENT_FILE or ALLOW_UNENCRYPTED=1"
fi

OK=1
find "$BACKUP_DIR" -type f \
  \( -name 'certwarden-*.tar.gz' -o -name 'certwarden-*.tar.gz.age' \) \
  -mtime +"$RETENTION_DAYS" -delete

echo "certwarden-backup: wrote $DEST"
