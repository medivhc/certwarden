#!/usr/bin/env bash
# Replay the recovery drill described by cmd/warden-server/recovery_drill_test.go
# as one command:
#
#   1. seed an isolated data directory with a locally issued certificate;
#   2. create a real backup archive;
#   3. restore it into a second directory with "restore-drill";
#   4. verify the restored database, private key, SAN, chain, and validity.
#
# The seed phase uses the local-CA `warden-server drill`; no public ACME, DNS
# credentials, root, systemd, or production data are involved. Every invocation
# creates seed-<UTC>-<pid>/ and restored-<UTC>-<pid>/ under --work-dir, so
# repeating the drill with the same directory does not reuse a previous seed,
# even when two invocations start in the same second.
set -euo pipefail

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
go=${GO:-go}
work=${RECOVERY_DRILL_WORK_DIR:-}
keep=${RECOVERY_DRILL_KEEP:-0}
json=0
domain=${RECOVERY_DRILL_DOMAIN:-drill.certwarden.internal}
binary=${WARDEN_SERVER_BIN:-}

say() { printf 'recovery-drill: %s\n' "$*" >&2; }
die() {
	printf 'recovery-drill: error: %s\n' "$*" >&2
	exit 1
}

usage() {
	cat <<EOF
usage: ${0##*/} [options]

options:
  --work-dir DIR    keep artifacts in DIR (a new seed-<UTC>-<pid>/restored-<UTC>-<pid>
                    pair per invocation; default: temporary, removed on success)
  --keep            keep an automatically created work directory
  --json            write a machine-readable report to stdout
  --domain NAME     seed certificate name (default: drill.certwarden.internal)
  --binary PATH     use an existing warden-server binary (default: build bin/warden-server)
  -h, --help        show this help

Environment: GO, WARDEN_SERVER_BIN, RECOVERY_DRILL_WORK_DIR,
RECOVERY_DRILL_KEEP, RECOVERY_DRILL_DOMAIN.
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

if [ -z "$binary" ]; then
	if [ -d "$repo/cmd/warden-server" ] && command -v "$go" >/dev/null 2>&1; then
		binary="$repo/bin/warden-server"
		mkdir -p "$repo/bin"
		say "building $binary"
		(
			cd "$repo"
			CGO_ENABLED=0 "$go" build -trimpath \
				-ldflags "-s -w -X main.version=recovery-drill" \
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
			printf 'recovery-drill: failed; keeping work directory %s\n' "$work" >&2
		fi
	fi
}
trap cleanup EXIT

# Include the PID so two invocations started in the same UTC second (CI retry,
# cron catch-up, or a shell loop) cannot share seed/restored directories.
stamp="$(date -u +%Y%m%dT%H%M%SZ)-$$"
seed_dir="$work/seed-$stamp"
restore_dir="$work/restored-$stamp"

say "seeding data with a local CA"
seed_args=(drill --work-dir "$seed_dir" --domain "$domain" --keep)
if [ "$json" = 1 ]; then
	"$binary" "${seed_args[@]}" --json >"$work/seed-drill.json"
else
	"$binary" "${seed_args[@]}"
fi

backup="$seed_dir/certwarden-backup.tar.gz"
master_key="$seed_dir/master.key"
[ -f "$backup" ] || die "seed run did not create $backup"
[ -r "$master_key" ] || die "seed run did not create a readable master key"

say "replaying backup -> restore-drill -> verify"
"$binary" restore-drill \
	--backup "$backup" \
	--work-dir "$restore_dir" \
	--master-key "$master_key" \
	--json >"$work/restore-drill.json"
if ! grep -Eq '"ok"[[:space:]]*:[[:space:]]*true' "$work/restore-drill.json"; then
	die "restore-drill report is not ok: $work/restore-drill.json"
fi

"$binary" verify \
	--data-dir "$restore_dir" \
	--master-key "$master_key" \
	--json >"$work/verify.json"
if ! grep -Eq '"ok"[[:space:]]*:[[:space:]]*true' "$work/verify.json"; then
	die "verify report is not ok: $work/verify.json"
fi

json_escape() {
	printf '%s' "$1" | sed 's/\\/\\\\/g; s/"/\\"/g'
}

if [ "$json" = 1 ]; then
	printf '{\n'
	printf '  "ok": true,\n'
	printf '  "work_dir": "%s",\n' "$(json_escape "$work")"
	printf '  "seed_backup": "%s",\n' "$(json_escape "$backup")"
	printf '  "master_key": "%s",\n' "$(json_escape "$master_key")"
	printf '  "restore_dir": "%s",\n' "$(json_escape "$restore_dir")"
	printf '  "seed_drill": '
	cat "$work/seed-drill.json"
	printf ',\n  "restore_drill": '
	cat "$work/restore-drill.json"
	printf ',\n  "verify": '
	cat "$work/verify.json"
	printf '\n}\n'
else
	printf 'recovery drill: OK\n'
	printf '  work dir:     %s\n' "$work"
	printf '  seed backup:  %s\n' "$backup"
	printf '  restored:     %s\n' "$restore_dir"
	printf '  reports:      %s, %s\n' "$work/restore-drill.json" "$work/verify.json"
	if [ "$auto_temp" = 1 ] && [ "$keep" = 0 ]; then
		printf '  note: temporary work directory will be removed; use --keep to inspect it\n'
	fi
fi
