#!/usr/bin/env bash
# Backup-corruption failure drill.
#
# Proves that a damaged or oversized backup archive is rejected *before* the
# live database is replaced, then proves the intact archive still restores and
# verifies. Uses a local-CA seed run, so no public ACME, DNS, root, systemd or
# production data are involved.
#
# Usage:
#   scripts/drill-backup-corruption.sh [--work-dir DIR] [--keep] [--json]
#                                      [--domain NAME] [--binary PATH]
#
# Environment: GO, BACKUP_CORRUPTION_WORK_DIR, BACKUP_CORRUPTION_KEEP,
# BACKUP_CORRUPTION_DOMAIN, BACKUP_CORRUPTION_MAX_BYTES, WARDEN_SERVER_BIN.
set -euo pipefail
umask 077

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
go=${GO:-go}
work=${BACKUP_CORRUPTION_WORK_DIR:-}
keep=${BACKUP_CORRUPTION_KEEP:-0}
json=0
domain=${BACKUP_CORRUPTION_DOMAIN:-drill.certwarden.internal}
max_bytes=${BACKUP_CORRUPTION_MAX_BYTES:-1024}
binary=${WARDEN_SERVER_BIN:-}

say() { printf 'backup-corruption-drill: %s\n' "$*" >&2; }
die() {
	printf 'backup-corruption-drill: error: %s\n' "$*" >&2
	exit 1
}

usage() {
	cat <<EOF
usage: ${0##*/} [options]

options:
  --work-dir DIR    keep artifacts in DIR (a new run-<UTC>-<pid>/ per invocation;
                    default: temporary, removed on success)
  --keep            keep an automatically created work directory
  --json            write a machine-readable report to stdout
  --domain NAME     seed certificate name (default: drill.certwarden.internal)
  --binary PATH     use an existing warden-server binary (default: build bin/warden-server)
  -h, --help        show this help

environment:
  GO, WARDEN_SERVER_BIN, BACKUP_CORRUPTION_WORK_DIR, BACKUP_CORRUPTION_KEEP,
  BACKUP_CORRUPTION_DOMAIN, BACKUP_CORRUPTION_MAX_BYTES

scenarios:
  1. intact backup -> restore-drill succeeds
  2. truncated archive -> rejected, target has no certwarden.db
  3. bit-flipped archive -> rejected, target has no certwarden.db
  4. archive over --max-bytes -> rejected with the expansion guard
  5. restore --force with a corrupt archive -> existing live DB is unchanged
  6. intact backup -> restore --force succeeds and keeps the old DB as .pre-restore-*
EOF
}

while [ $# -gt 0 ]; do
	case "$1" in
	--work-dir) work=${2:?}; shift 2 ;;
	--keep) keep=1; shift ;;
	--json) json=1; shift ;;
	--domain) domain=${2:?}; shift 2 ;;
	--binary) binary=${2:?}; shift 2 ;;
	-h | --help) usage; exit 0 ;;
	*) die "unknown option: $1 (try --help)" ;;
	esac
done

[ -n "$domain" ] || die "--domain must not be empty"
[ "$max_bytes" -ge 1 ] 2>/dev/null || die "BACKUP_CORRUPTION_MAX_BYTES must be a positive integer"
command -v sha256sum >/dev/null 2>&1 || die "sha256sum is required"

if [ -z "$binary" ]; then
	if [ -d "$repo/cmd/warden-server" ] && command -v "$go" >/dev/null 2>&1; then
		binary="$repo/bin/warden-server"
		mkdir -p "$repo/bin"
		say "building $binary"
		(
			cd "$repo"
			CGO_ENABLED=0 "$go" build -trimpath \
				-ldflags "-s -w -X main.version=backup-corruption-drill" \
				-o "$binary" ./cmd/warden-server
		)
	elif command -v warden-server >/dev/null 2>&1; then
		binary=$(command -v warden-server)
		say "using installed $binary"
	else
		die "no warden-server binary found; pass --binary or set WARDEN_SERVER_BIN"
	fi
fi
[ -x "$binary" ] || die "warden-server binary not executable: $binary"

auto_temp=0
if [ -z "$work" ]; then
	work=$(mktemp -d)
	auto_temp=1
else
	mkdir -p "$work"
fi
work=$(cd "$work" && pwd)

cleanup() {
	local status=$?
	if [ "$auto_temp" = 1 ] && [ "$keep" = 0 ]; then
		if [ "$status" -eq 0 ]; then
			rm -rf "$work"
		else
			printf 'backup-corruption-drill: failed; keeping work directory %s\n' "$work" >&2
		fi
	fi
}
trap cleanup EXIT

stamp="$(date -u +%Y%m%dT%H%M%SZ)-$$"
run="$work/run-$stamp"
seed="$run/seed"
mkdir -p "$run"

say "seeding a local-CA data directory and backup"
"$binary" drill --work-dir "$seed" --domain "$domain" --keep --json >"$run/seed.json"
grep -Eq '"ok"[[:space:]]*:[[:space:]]*true' "$run/seed.json" ||
	die "seed drill is not ok: $run/seed.json"

seed_data="$seed/data"
backup="$seed/certwarden-backup.tar.gz"
master_key="$seed/master.key"
[ -d "$seed_data" ] || die "seed drill did not create $seed_data"
[ -f "$backup" ] || die "seed drill did not create $backup"
[ -r "$master_key" ] || die "seed drill did not create a readable master key"

failures=0
scenarios=()
statuses=()
details=()

record() {
	scenarios+=("$1")
	statuses+=("$2")
	details+=("$3")
	printf '  [%s] %s: %s\n' "$2" "$1" "$3" >&2
}

assert_ok_json() {
	local file=$1
	grep -Eq '"ok"[[:space:]]*:[[:space:]]*true' "$file"
}

# run_expected_failure NAME FRAGMENT COMMAND...
# Runs COMMAND, requires a non-zero exit, and optionally requires FRAGMENT in
# stdout+stderr. Output is always captured under $run.
run_expected_failure() {
	local name=$1 fragment=$2
	shift 2
	local out="$run/$name.out" err="$run/$name.err"
	set +e
	"$@" >"$out" 2>"$err"
	local status=$?
	set -e
	printf '%s\n' "$status" >"$run/$name.exit"
	if [ "$status" -eq 0 ]; then
		record "$name" fail "expected a non-zero exit, command succeeded"
		failures=$((failures + 1))
		return 0
	fi
	if [ "$status" -ne 1 ]; then
		# Operational CLI errors exit 1; 2 means a usage error and 128+ means a
		# signal or panic. Those must not be mistaken for a safe rejection.
		record "$name" fail "expected exit 1 for a rejected archive, got $status"
		failures=$((failures + 1))
		return 0
	fi
	if [ -n "$fragment" ] && ! grep -Fq -- "$fragment" "$out" "$err"; then
		record "$name" fail "exit $status, but output does not contain \"$fragment\""
		failures=$((failures + 1))
		return 0
	fi
	record "$name" pass "rejected with exit $status"
}

assert_no_live_db() {
	local dir=$1 name=$2
	if [ -e "$dir/certwarden.db" ] || [ -e "$dir/snapshot.db" ]; then
		record "$name" fail "failed restore activated a database in $dir"
		failures=$((failures + 1))
		return 1
	fi
	return 0
}

say "scenario 1/6: intact backup restores and verifies"
set +e
"$binary" restore-drill --backup "$backup" --work-dir "$run/restore-ok" \
	--master-key "$master_key" --json >"$run/restore-ok.json" 2>"$run/restore-ok.err"
status=$?
set -e
printf '%s\n' "$status" >"$run/restore-ok.exit"
if [ "$status" -eq 0 ] && assert_ok_json "$run/restore-ok.json"; then
	record "intact-restore" pass "restore-drill report ok"
else
	record "intact-restore" fail "restore-drill exit $status; report is not ok"
	failures=$((failures + 1))
fi

say "scenario 2/6: truncated archive is rejected"
head -c 512 "$backup" >"$run/backup-truncated.tar.gz"
run_expected_failure "truncated" "check that --backup is a certwarden archive" \
	"$binary" restore-drill --backup "$run/backup-truncated.tar.gz" \
	--work-dir "$run/restore-truncated" --master-key "$master_key" --json
assert_no_live_db "$run/restore-truncated" "truncated" || true

say "scenario 3/6: bit-flipped archive is rejected"
cp "$backup" "$run/backup-bitflip.tar.gz"
printf '\377' | dd of="$run/backup-bitflip.tar.gz" bs=1 seek=20 conv=notrunc status=none
run_expected_failure "bitflip" "check that --backup is a certwarden archive" \
	"$binary" restore-drill --backup "$run/backup-bitflip.tar.gz" \
	--work-dir "$run/restore-bitflip" --master-key "$master_key" --json
assert_no_live_db "$run/restore-bitflip" "bitflip" || true

say "scenario 4/6: archive over --max-bytes hits the expansion guard"
run_expected_failure "max-bytes" "expands beyond" \
	"$binary" restore-drill --backup "$backup" --max-bytes "$max_bytes" \
	--work-dir "$run/restore-max-bytes" --master-key "$master_key" --json
assert_no_live_db "$run/restore-max-bytes" "max-bytes" || true

say "scenario 5/6: corrupt archive cannot replace a live database"
cp -a "$seed_data" "$run/live"
live_db="$run/live/certwarden.db"
[ -f "$live_db" ] || die "seed data has no live database at $live_db"
before=$(sha256sum "$live_db" | awk '{print $1}')
run_expected_failure "force-corrupt" "check that --backup is a certwarden archive" \
	"$binary" restore --backup "$run/backup-bitflip.tar.gz" --data-dir "$run/live" \
	--master-key "$master_key" --force --json
after=$(sha256sum "$live_db" | awk '{print $1}')
if [ "$before" != "$after" ]; then
	record "force-corrupt-preserved" fail "live database changed after a rejected restore"
	failures=$((failures + 1))
elif compgen -G "$run/live/certwarden.db.pre-restore-*" >/dev/null; then
	record "force-corrupt-preserved" fail "a .pre-restore-* copy was created for a rejected archive"
	failures=$((failures + 1))
else
	record "force-corrupt-preserved" pass "live database checksum unchanged ($before)"
fi

say "scenario 6/6: intact backup replaces the live database and preserves the old copy"
set +e
"$binary" restore --backup "$backup" --data-dir "$run/live" \
	--master-key "$master_key" --force --json >"$run/restore-force-ok.json" 2>"$run/restore-force-ok.err"
status=$?
set -e
printf '%s\n' "$status" >"$run/restore-force-ok.exit"
if [ "$status" -eq 0 ] && assert_ok_json "$run/restore-force-ok.json"; then
	record "force-intact" pass "restore --force report ok"
else
	record "force-intact" fail "restore --force exit $status; report is not ok"
	failures=$((failures + 1))
fi
if compgen -G "$run/live/certwarden.db.pre-restore-*" >/dev/null; then
	record "force-intact-backup" pass "old database kept as .pre-restore-*"
else
	record "force-intact-backup" fail "old database was not preserved as .pre-restore-*"
	failures=$((failures + 1))
fi

json_escape() {
	printf '%s' "$1" | sed 's/\\/\\\\/g; s/"/\\"/g'
}

report="$run/report.json"
{
	printf '{\n'
	printf '  "ok": %s,\n' "$([ "$failures" -eq 0 ] && printf true || printf false)"
	printf '  "work_dir": "%s",\n' "$(json_escape "$run")"
	printf '  "backup": "%s",\n' "$(json_escape "$backup")"
	printf '  "master_key": "%s",\n' "$(json_escape "$master_key")"
	printf '  "max_bytes": %s,\n' "$max_bytes"
	printf '  "scenarios": [\n'
	for i in "${!scenarios[@]}"; do
		comma=","
		[ "$i" -eq $((${#scenarios[@]} - 1)) ] && comma=""
		printf '    {"name": "%s", "status": "%s", "detail": "%s"}%s\n' \
			"$(json_escape "${scenarios[$i]}")" \
			"$(json_escape "${statuses[$i]}")" \
			"$(json_escape "${details[$i]}")" "$comma"
	done
	printf '  ],\n'
	printf '  "failures": %s\n' "$failures"
	printf '}\n'
} >"$report"

if [ "$json" = 1 ]; then
	cat "$report"
else
	printf 'backup corruption drill: '
	if [ "$failures" -eq 0 ]; then
		printf 'OK\n'
	else
		printf 'FAILED (%s checks)\n' "$failures"
	fi
	printf '  work dir: %s\n' "$run"
	printf '  backup:   %s\n' "$backup"
	printf '  report:   %s\n' "$report"
	if [ "$auto_temp" = 1 ] && [ "$keep" = 0 ] && [ "$failures" -eq 0 ]; then
		printf '  note: temporary work directory will be removed; use --keep to inspect it\n'
	fi
fi

if [ "$failures" -ne 0 ]; then
	exit 1
fi
