#!/usr/bin/env bash
# One-command product drill: stage an install, then run the offline
# issue -> renew -> backup -> restore -> verify lifecycle with the installed
# binary. No root, systemd, Caddy, DNS, or public ACME access is required.
#
#   deploy/drill.sh                 # temporary stage, cleaned up on success
#   deploy/drill.sh --stage /tmp/x  # keep the staged install for inspection
#   deploy/drill.sh --json          # machine-readable drill report
#
# Each run writes drill artifacts to <stage>/var/lib/certwarden-drill/run-<UTC>-<pid>,
# so reusing --stage is safe and never replays a previous run's data.
set -euo pipefail

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
go=${GO:-go}
# Include the PID so two invocations started in the same UTC second (CI retry,
# cron catch-up, or a shell loop) cannot share a run directory.
stamp="$(date -u +%Y%m%dT%H%M%SZ)-$$"

stage=""
binary=""
domain="drill.example.com"
keep=0
json=0

usage() {
	cat <<EOF
usage: ${0##*/} [options]

options:
  --stage DIR      staging root (default: a temporary directory); each run
                   adds a fresh var/lib/certwarden-drill/run-<UTC>-<pid> directory
  --binary PATH    warden-server binary (default: build bin/warden-server)
  --domain DOMAIN  install domain used for the staged configuration
  --json           write the drill report as JSON
  --keep           keep an automatically created staging root
  -h, --help       show this help
EOF
}

while [ $# -gt 0 ]; do
	case "$1" in
	--stage) stage=${2:?}; shift 2 ;;
	--binary) binary=${2:?}; shift 2 ;;
	--domain) domain=${2:?}; shift 2 ;;
	--json) json=1; shift ;;
	--keep) keep=1; shift ;;
	-h | --help) usage; exit 0 ;;
	*) echo "${0##*/}: unknown option: $1 (try --help)" >&2; exit 2 ;;
	esac
done

auto_stage=0
if [ -z "$stage" ]; then
	stage=$(mktemp -d)
	auto_stage=1
else
	mkdir -p "$stage"
fi
stage=$(cd "$stage" && pwd)
cleanup() {
	local status=$?
	if [ "$auto_stage" = 1 ] && [ "$keep" = 0 ]; then
		if [ "$status" -eq 0 ]; then
			rm -rf "$stage"
		else
			echo "drill: failed; keeping stage at $stage" >&2
		fi
	fi
}
trap cleanup EXIT

log() { echo "drill: $*" >&2; }
# In --json mode keep stdout machine-readable by sending installer output to stderr.
run_step() {
	if [ "$json" = 1 ]; then
		"$@" >&2
	else
		"$@"
	fi
}

if [ -z "$binary" ]; then
	mkdir -p "$repo/bin"
	log "building $repo/bin/warden-server"
	(
		cd "$repo"
		CGO_ENABLED=0 "$go" build -trimpath \
			-ldflags "-s -w -X main.version=drill-$(date -u +%Y%m%d%H%M%S)" \
			-o "$repo/bin/warden-server" ./cmd/warden-server
	)
	binary=$repo/bin/warden-server
fi
[ -x "$binary" ] || {
	echo "drill: binary is not executable: $binary" >&2
	exit 1
}

log "staging install under $stage"
run_step env CERTWARDEN_ROOT=$stage "$repo/deploy/install.sh" install \
	--binary "$binary" --domain "$domain" --no-start

log "post-install doctor"
run_step env CERTWARDEN_ROOT=$stage "$repo/deploy/install.sh" doctor

drill_dir="$stage/var/lib/certwarden-drill/run-$stamp"
drill_args=(drill --work-dir "$drill_dir")
if [ "$json" = 1 ]; then
	drill_args+=(--json)
fi
log "issue -> renew -> backup -> restore -> verify"
"$stage/usr/local/bin/warden-server" "${drill_args[@]}"

log "passed"
echo "  stage:            $stage" >&2
echo "  drill artifacts:  $drill_dir" >&2
if [ "$auto_stage" = 1 ] && [ "$keep" = 0 ]; then
	echo "  note: temporary stage removed; use --keep or --stage DIR to inspect it" >&2
fi
