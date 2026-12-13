#!/usr/bin/env bash
# Scheduled post-GA alert/rotation drill for a certwarden source checkout.
#
# Wraps deploy/ops-drill.sh the same way certwarden-drill.sh wraps the installed
# lifecycle drill: a non-blocking lock, one isolated report directory per run,
# a bounded history, and a fail-closed check on ops-drill.json.
#
# The drill never reads the production data directory and never contacts a
# public ACME CA; it builds (or uses) warden-server, runs the alert/rotation
# chain in a temp dir, and records the evidence under REPORT_DIR.
#
# Environment (see deploy/examples/ops-drill.env.example):
#   REPO_DIR           source checkout containing deploy/ops-drill.sh
#   REPORT_DIR         report root
#   RETENTION_RUNS     number of successful/failed run directories to keep
#   PROFILE            quick (default) or full
#   SKIP_BENCH         1 (default) skips BenchmarkRotationStorm, 0 includes it
#   WARDEN_SERVER_BIN  optional installed binary; skips the go build
#   GO                 go toolchain (default: go)
#   LOCK_FILE          flock file
set -euo pipefail
umask 077

REPO_DIR=${REPO_DIR:-/opt/certwarden}
REPORT_DIR=${REPORT_DIR:-/var/lib/certwarden-ops-drill/reports}
RETENTION_RUNS=${RETENTION_RUNS:-8}
PROFILE=${PROFILE:-quick}
SKIP_BENCH=${SKIP_BENCH:-1}
WARDEN_SERVER_BIN=${WARDEN_SERVER_BIN:-}
GO=${GO:-go}
LOCK_FILE=${LOCK_FILE:-/run/lock/certwarden-ops-drill.lock}

die() {
	echo "certwarden-ops-drill: $*" >&2
	exit 1
}

case "$PROFILE" in
quick | full) ;;
*) die "PROFILE must be quick or full, got: $PROFILE" ;;
esac
case "$SKIP_BENCH" in
0 | 1) ;;
*) die "SKIP_BENCH must be 0 or 1, got: $SKIP_BENCH" ;;
esac
[ "$RETENTION_RUNS" -ge 1 ] 2>/dev/null || die "RETENTION_RUNS must be a positive integer"
[ -f "$REPO_DIR/deploy/ops-drill.sh" ] || die "ops-drill.sh not found under REPO_DIR=$REPO_DIR"
command -v flock >/dev/null 2>&1 || die "flock is required"

install -d -m 0700 "$REPORT_DIR"
exec 9>"$LOCK_FILE"
flock -n 9 || die "another alert/rotation drill is already running"

stamp="$(date -u +%Y%m%dT%H%M%SZ)-$$"
run_dir="$REPORT_DIR/run-$stamp"
report="$run_dir/ops-drill.json"
install -d -m 0700 "$run_dir"

args=(--profile "$PROFILE" --report-dir "$run_dir")
if [ "$SKIP_BENCH" = 1 ]; then
	args+=(--skip-bench)
fi
if [ -n "$WARDEN_SERVER_BIN" ]; then
	args+=(--binary "$WARDEN_SERVER_BIN")
fi

started_ms=$(date +%s%3N)
set +e
(
	cd "$REPO_DIR"
	GO="$GO" bash deploy/ops-drill.sh "${args[@]}"
) >"$run_dir/run.log" 2>&1
status=$?
set -e
duration_ms=$(($(date +%s%3N) - started_ms))

if [ "$status" -ne 0 ] || [ ! -f "$report" ] || ! grep -q '"ok": true' "$report"; then
	echo "certwarden-ops-drill: FAILED (exit $status, ${duration_ms}ms); report: $run_dir" >&2
	tail -n 20 "$run_dir/run.log" >&2 || true
	exit 1
fi

# A stable entry point for monitoring and manual inspection. The symlink points
# at the newest *successful* run because failures exit before this line.
ln -sfn "$run_dir" "$REPORT_DIR/latest"

# Keep the newest N run directories; failures keep their evidence because they
# exit above, before pruning. Generated names contain no spaces or globs.
prune() {
	local keep=$1
	shift
	# shellcheck disable=SC2012
	ls -1dt "$@" 2>/dev/null | tail -n +"$((keep + 1))" | while IFS= read -r path; do
		[ -L "$path" ] && continue
		rm -rf -- "$path"
	done
}
prune "$RETENTION_RUNS" "$REPORT_DIR"/run-*

echo "certwarden-ops-drill: OK; profile=$PROFILE duration=${duration_ms}ms report=$run_dir"
