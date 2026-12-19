#!/usr/bin/env bash
# Runnable upgrade/rollback drill for certwarden.
#
# Builds two versioned warden-server binaries in an isolated CERTWARDEN_ROOT
# staging tree and exercises the full release rollback contract:
#   install v1 -> upgrade v2 (pre-upgrade backup) -> rollback to v1 ->
#   failed upgrade auto-rollback -> explicit rollback --to v2 -> post checks.
#
# It needs no root, systemd, Caddy, network, production data, or public ACME.
# Results are written as JSON and Markdown under the report directory.
#
# Usage:
#   deploy/tests/rollback-drill.sh [--report-dir DIR] [--json]
#
# Environment: GO, TMPDIR, ROLLBACK_DRILL_REPORT_DIR.
set -euo pipefail

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
go=${GO:-go}
report_dir=${ROLLBACK_DRILL_REPORT_DIR:-}
json_stdout=0

say() { printf 'rollback-drill: %s\n' "$*" >&2; }
detail() { printf '  - %s\n' "$*" >&2; }

usage() {
	cat <<EOF
usage: ${0##*/} [options]

options:
  --report-dir DIR   write rollback-drill.json/.md and logs to DIR
  --json             print the JSON report to stdout
  -h, --help         show this help

environment:
  GO, TMPDIR, ROLLBACK_DRILL_REPORT_DIR

steps:
  build-binaries, install-v1, upgrade-v2, rollback-v1,
  failed-upgrade-auto-rollback, rollback-to-v2, post-checks.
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
	report_dir="$repo/dist/rollback-drill-$stamp"
fi
mkdir -p "$report_dir/logs"
report_dir=$(cd "$report_dir" && pwd)
json_report="$report_dir/rollback-drill.json"
md_report="$report_dir/rollback-drill.md"
logs="$report_dir/logs"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
bin="$tmp/bin"
stage="$tmp/root"
mkdir -p "$bin"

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

install_run() { CERTWARDEN_ROOT="$stage" "$repo/deploy/install.sh" "$@"; }
server_version() { "$stage/usr/local/bin/warden-server" version 2>/dev/null | awk 'NR==1 {print $2}'; }
marker() { head -n 1 "$stage/usr/local/lib/certwarden/$1"; }
assert_version() {
	local want=$1 got
	got=$(server_version)
	[ "$got" = "$want" ] || { echo "warden-server version=$got want $want"; return 1; }
	echo "version=$got"
}
assert_marker() {
	local file=$1 want=$2 got
	got=$(marker "$file")
	[ -n "$got" ] || { echo "missing marker $file"; return 1; }
	case "$got" in
	*"$want"*) echo "$file=$got" ;;
	*) echo "$file=$got want *$want*"; return 1 ;;
	esac
}

check_build_binaries() {
	CGO_ENABLED=0 "$go" build -trimpath -ldflags "-s -w -X main.version=v1" \
		-o "$bin/warden-server" "$repo/cmd/warden-server"
	CGO_ENABLED=0 "$go" build -trimpath -ldflags "-s -w -X main.version=v2" \
		-o "$bin/warden-server-v2" "$repo/cmd/warden-server"
	cat >"$tmp/broken-server" <<'EOF'
#!/bin/sh
if [ "${1:-}" = version ]; then
  echo "warden-server broken"
  exit 0
fi
echo "simulated verify failure" >&2
exit 1
EOF
	chmod +x "$tmp/broken-server"
	"$bin/warden-server" version
	"$bin/warden-server-v2" version
	echo "broken binary prepared"
}

check_install_v1() {
	install_run install --binary "$bin/warden-server" --domain rollback.example.com --no-start
	assert_version v1
	test -f "$stage/etc/certwarden/master.key"
	test -s "$stage/etc/certwarden/master.key"
	test -f "$stage/var/lib/certwarden/certwarden.db"
	sha256sum "$stage/etc/certwarden/master.key" >"$tmp/master-key.sha256"
	cat "$tmp/master-key.sha256"
	assert_marker warden-server.current warden-server-v1
}

check_upgrade_v2() {
	install_run upgrade --binary "$bin/warden-server-v2"
	assert_version v2
	assert_marker warden-server.current warden-server-v2
	assert_marker warden-server.previous warden-server-v1
	local backup
	backup=$(find "$stage/var/backups/certwarden" -maxdepth 1 -type f -name 'pre-upgrade-*.tar.gz' | sort | tail -n 1)
	[ -n "$backup" ] || { echo "missing pre-upgrade backup"; return 1; }
	[ -s "$backup" ] || { echo "empty pre-upgrade backup: $backup"; return 1; }
	tar -tzf "$backup" >/dev/null
	echo "pre-upgrade backup=$backup"
	install_run doctor
}

check_rollback_v1() {
	install_run rollback
	assert_version v1
	assert_marker warden-server.current warden-server-v1
	assert_marker warden-server.previous warden-server-v2
}

check_failed_upgrade_auto_rollback() {
	if install_run upgrade --binary "$tmp/broken-server"; then
		echo "upgrade unexpectedly succeeded with broken binary"
		return 1
	fi
	assert_version v1
	assert_marker warden-server.current warden-server-v1
	echo "broken upgrade rejected and v1 restored"
}

check_rollback_to_v2() {
	install_run rollback --to v2
	assert_version v2
	assert_marker warden-server.current warden-server-v2
	install_run doctor
}

check_post_checks() {
	install_run doctor >"$logs/post-doctor.out"
	grep -Fq '[PASS] rollback version' "$logs/post-doctor.out"
	sha256sum -c "$tmp/master-key.sha256"
	test -f "$stage/var/lib/certwarden/certwarden.db"
	"$stage/usr/local/bin/warden-server" verify \
		--data-dir "$stage/var/lib/certwarden" \
		--master-key "$stage/etc/certwarden/master.key"
	echo "doctor PASS, master key unchanged, data dir verifies"
}

checks=(
	"build-binaries:check_build_binaries"
	"install-v1:check_install_v1"
	"upgrade-v2:check_upgrade_v2"
	"rollback-v1:check_rollback_v1"
	"failed-upgrade-auto-rollback:check_failed_upgrade_auto_rollback"
	"rollback-to-v2:check_rollback_to_v2"
	"post-checks:check_post_checks"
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
	printf '  "kind": "rollback-drill",\n'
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
	printf '# certwarden rollback drill\n\n'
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
