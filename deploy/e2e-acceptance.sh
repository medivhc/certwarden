#!/usr/bin/env bash
# One-command P10 end-to-end acceptance.
#
# Runs the complete release-critical path without root, systemd, DNS, or public
# ACME access:
#
#   build -> install -> doctor -> issue -> renew -> backup -> restore-drill
#         -> verify -> alert payload -> metrics assertions
#
# A JSON and Markdown report is always written to --report-dir (default:
# dist/e2e-<UTC>). The temporary work directory is removed on success unless
# --keep is set; on failure it is kept for inspection.
#
# Usage:
#   deploy/e2e-acceptance.sh [--work-dir DIR] [--report-dir DIR]
#                            [--domain NAME] [--keep] [--json]
#
# Environment: GO, VERSION, E2E_DOMAIN, E2E_WORK_DIR, E2E_REPORT_DIR, E2E_KEEP.
set -euo pipefail

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
go=${GO:-go}
version=${VERSION:-}
domain=${E2E_DOMAIN:-e2e.certwarden.internal}
work=${E2E_WORK_DIR:-}
report_dir=${E2E_REPORT_DIR:-}
keep=${E2E_KEEP:-0}
json_stdout=0

say() { printf 'e2e-acceptance: %s\n' "$*" >&2; }
log() { printf '  - %s\n' "$*" >&2; }
die() {
	printf 'e2e-acceptance: FAILED: %s\n' "$*" >&2
	exit 1
}

usage() {
	cat <<EOF
usage: ${0##*/} [options]

options:
  --work-dir DIR    keep build/install/drill artifacts in DIR
  --report-dir DIR  write e2e-report.json and e2e-report.md to DIR
                    (default: $repo/dist/e2e-<UTC>)
  --domain NAME     certificate name used by the local-CA drill
                    (default: e2e.certwarden.internal)
  --keep            keep an automatically created work directory on success
  --json            print the JSON report to stdout instead of a summary
  -h, --help        show this help

environment:
  GO, VERSION, E2E_DOMAIN, E2E_WORK_DIR, E2E_REPORT_DIR, E2E_KEEP
EOF
}

while [ $# -gt 0 ]; do
	case "$1" in
	--work-dir) work=${2:?}; shift 2 ;;
	--report-dir) report_dir=${2:?}; shift 2 ;;
	--domain) domain=${2:?}; shift 2 ;;
	--keep) keep=1; shift ;;
	--json) json_stdout=1; shift ;;
	-h | --help) usage; exit 0 ;;
	*) die "unknown option: $1 (try --help)" ;;
	esac
done

[ -n "$domain" ] || die "--domain must not be empty"
if [ -z "$version" ]; then
	[ -f "$repo/VERSION" ] || die "missing VERSION file"
	version=$(tr -d '[:space:]' <"$repo/VERSION")
fi
[ -n "$version" ] || die "VERSION is empty"

stamp=$(date -u +%Y%m%dT%H%M%SZ)
if [ -z "$report_dir" ]; then
	report_dir="$repo/dist/e2e-$stamp"
fi
mkdir -p "$report_dir"
report_dir=$(cd "$report_dir" && pwd)

auto_work=0
if [ -z "$work" ]; then
	work=$(mktemp -d)
	auto_work=1
else
	mkdir -p "$work"
fi
work=$(cd "$work" && pwd)

json_report="$report_dir/e2e-report.json"
md_report="$report_dir/e2e-report.md"

started_at=$(date -u +%Y-%m-%dT%H:%M:%SZ)
commit=$(git -C "$repo" rev-parse --short=12 HEAD 2>/dev/null || echo packaged)
server_bin="$work/bin/warden-server"
agent_bin="$work/bin/warden-agent"

now_ms() {
	local n
	n=$(date +%s%N 2>/dev/null || true)
	case "$n" in
	*[!0-9]* | "") echo $(($(date +%s) * 1000)) ;;
	*) echo $((n / 1000000)) ;;
	esac
}

json_escape() {
	printf '%s' "$1" | sed 's/\\/\\\\/g; s/"/\\"/g; s/	/\\t/g'
}

step_names=()
step_statuses=()
step_details=()
step_durations=()
current_step=""
step_started=0
step_open=0
report_done=0
run_failed=0

append_step() {
	step_names+=("$1")
	step_statuses+=("$2")
	step_details+=("$3")
	step_durations+=("$4")
}

begin_step() {
	current_step=$1
	step_started=$(now_ms)
	step_open=1
	say "==> $1"
}

finish_step() {
	local status=$1 detail=$2 duration
	duration=$(($(now_ms) - step_started))
	append_step "$current_step" "$status" "$detail" "$duration"
	step_open=0
	printf '  [%s] %s\n' "$status" "$detail" >&2
}

fail_step() {
	run_failed=1
	finish_step failed "$1"
	exit 1
}

write_report() {
	local i ok status
	ok=true
	[ "$run_failed" = 0 ] || ok=false
	for status in "${step_statuses[@]}"; do
		[ "$status" = "ok" ] || ok=false
	done

	{
		printf '{\n'
		printf '  "product": "certwarden",\n'
		printf '  "kind": "p10-e2e-acceptance",\n'
		printf '  "version": "%s",\n' "$(json_escape "$version")"
		printf '  "commit": "%s",\n' "$(json_escape "$commit")"
		printf '  "domain": "%s",\n' "$(json_escape "$domain")"
		printf '  "started_at": "%s",\n' "$started_at"
		printf '  "finished_at": "%s",\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)"
		printf '  "ok": %s,\n' "$ok"
		printf '  "work_dir": "%s",\n' "$(json_escape "$work")"
		printf '  "report_dir": "%s",\n' "$(json_escape "$report_dir")"
		printf '  "steps": [\n'
		for i in "${!step_names[@]}"; do
			[ "$i" -gt 0 ] && printf ',\n'
			printf '    {"name": "%s", "status": "%s", "duration_ms": %s, "detail": "%s"}' \
				"$(json_escape "${step_names[$i]}")" \
				"$(json_escape "${step_statuses[$i]}")" \
				"${step_durations[$i]}" \
				"$(json_escape "${step_details[$i]}")"
		done
		printf '\n  ],\n'
		printf '  "artifacts": {\n'
		printf '    "install_root": "%s",\n' "$(json_escape "$work/stage")"
		printf '    "drill_report": "%s",\n' "$(json_escape "$work/drill.json")"
		printf '    "backup": "%s",\n' "$(json_escape "$work/backup/certwarden.tar.gz")"
		printf '    "restore_report": "%s",\n' "$(json_escape "$work/restore-drill.json")"
		printf '    "verify_report": "%s"\n' "$(json_escape "$work/verify.json")"
		printf '  }\n'
		printf '}\n'
	} >"$json_report.tmp"
	mv "$json_report.tmp" "$json_report"

	{
		printf '# certwarden P10 E2E acceptance report\n\n'
		printf -- '- version: `%s`\n' "$version"
		printf -- '- commit: `%s`\n' "$commit"
		printf -- '- domain: `%s`\n' "$domain"
		printf -- '- started: `%s`\n' "$started_at"
		printf -- '- finished: `%s`\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)"
		printf -- '- result: **%s**\n\n' "$([ "$ok" = true ] && echo PASS || echo FAIL)"
		printf '| step | status | duration | detail |\n'
		printf '|---|---|---|---|\n'
		for i in "${!step_names[@]}"; do
			printf '| %s | %s | %sms | %s |\n' \
				"${step_names[$i]}" "${step_statuses[$i]}" "${step_durations[$i]}" "${step_details[$i]}"
		done
		printf '\nArtifacts: `%s`\n' "$work"
	} >"$md_report"
	report_done=1
}

cleanup() {
	local status=$?
	if [ "$status" -ne 0 ]; then
		run_failed=1
	fi
	if [ "$report_done" = 0 ]; then
		if [ "$status" -ne 0 ] && [ "$step_open" = 1 ]; then
			finish_step failed "unexpected failure (exit $status)" || true
		elif [ "$status" -ne 0 ]; then
			if [ "${#step_statuses[@]}" -eq 0 ] || [ "${step_statuses[${#step_statuses[@]}-1]}" != "failed" ]; then
				append_step "run" failed "unexpected failure (exit $status)" 0
			fi
		fi
		write_report || true
	fi
	if [ "$status" -ne 0 ]; then
		printf 'e2e-acceptance: failed; artifacts kept at %s\n' "$work" >&2
		printf 'e2e-acceptance: report: %s\n' "$md_report" >&2
	elif [ "$auto_work" = 1 ] && [ "$keep" = 0 ]; then
		rm -rf "$work"
	fi
	exit "$status"
}
trap cleanup EXIT

say "version=$version commit=$commit"
say "work=$work report=$report_dir"

# ---------------------------------------------------------------- build
begin_step "build"
mkdir -p "$work/bin"
if ! (
	cd "$repo"
	CGO_ENABLED=0 "$go" build -trimpath -ldflags "-s -w -X main.version=$version" \
		-o "$server_bin" ./cmd/warden-server &&
	CGO_ENABLED=0 "$go" build -trimpath -ldflags "-s -w -X main.version=$version" \
		-o "$agent_bin" ./cmd/warden-agent
) >"$work/build.log" 2>&1; then
	cat "$work/build.log" >&2
	fail_step "build failed"
fi
server_version=$("$server_bin" version)
agent_version=$("$agent_bin" version)
[ "$server_version" = "warden-server $version" ] ||
	fail_step "warden-server version = '$server_version'"
[ "$agent_version" = "warden-agent $version" ] ||
	fail_step "warden-agent version = '$agent_version'"
finish_step ok "$server_version / $agent_version"

# -------------------------------------------------------------- install
begin_step "install"
stage="$work/stage"
if ! CERTWARDEN_ROOT="$stage" "$repo/deploy/install.sh" install \
	--binary "$server_bin" --domain "$domain" --no-start \
	>"$work/install.log" 2>&1; then
	cat "$work/install.log" >&2
	fail_step "install.sh install failed"
fi
if ! CERTWARDEN_ROOT="$stage" "$repo/deploy/install.sh" doctor \
	>"$work/doctor.log" 2>&1; then
	cat "$work/doctor.log" >&2
	fail_step "install.sh doctor failed"
fi
installed_version=$("$stage/usr/local/bin/warden-server" version)
[ "$installed_version" = "warden-server $version" ] ||
	fail_step "installed binary reports '$installed_version'"
finish_step ok "staged install + doctor + $installed_version"

# ------------------------------------------------------- issue + renew
begin_step "issue-renew"
if ! "$server_bin" drill --work-dir "$work/drill" --domain "$domain" --keep --json \
	>"$work/drill.json" 2>"$work/drill.err"; then
	cat "$work/drill.err" >&2
	[ -s "$work/drill.json" ] && cat "$work/drill.json" >&2
	fail_step "drill failed"
fi
grep -q '"ok": true' "$work/drill.json" || fail_step "drill report is not ok"
initial=$(sed -n 's/.*"initial_version": \([0-9][0-9]*\).*/\1/p' "$work/drill.json" | head -1)
renewed=$(sed -n 's/.*"renewed_version": \([0-9][0-9]*\).*/\1/p' "$work/drill.json" | head -1)
data_dir=$(sed -n 's/.*"data_dir": "\([^"]*\)".*/\1/p' "$work/drill.json" | head -1)
master_key=$(sed -n 's/.*"master_key_path": "\([^"]*\)".*/\1/p' "$work/drill.json" | head -1)
[ -n "$initial" ] && [ -n "$renewed" ] || fail_step "drill report has no version numbers"
[ "$renewed" -eq $((initial + 1)) ] ||
	fail_step "renewal did not rotate: initial=$initial renewed=$renewed"
[ -n "$data_dir" ] && [ -d "$data_dir" ] || fail_step "drill data_dir is missing"
[ -n "$master_key" ] && [ -r "$master_key" ] || fail_step "drill master key is missing"
[ -z "$(find "$work/drill" -name 'privkey.pem' -print -quit)" ] ||
	fail_step "drill wrote a plaintext privkey.pem"
[ -n "$(find "$work/drill" -name 'privkey.pem.enc' -print -quit)" ] ||
	fail_step "drill wrote no encrypted private key"
grep -q '"name": "metrics"' "$work/drill.json" ||
	fail_step "drill report is missing the metrics step"
finish_step ok "drill v$initial -> v$renewed; encrypted key; metrics asserted"

# -------------------------------------------------------------- backup
begin_step "backup"
backup="$work/backup/certwarden.tar.gz"
mkdir -p "$work/backup"
if ! "$server_bin" backup --data-dir "$data_dir" --out "$backup" \
	>"$work/backup.log" 2>&1; then
	cat "$work/backup.log" >&2
	fail_step "backup failed"
fi
[ -f "$backup" ] || fail_step "backup archive was not created"
finish_step ok "backup $(wc -c <"$backup" | tr -d ' ') bytes"

# ------------------------------------------------------ recovery drill
begin_step "recovery-drill"
if ! "$server_bin" restore-drill --backup "$backup" \
	--work-dir "$work/recovery" --master-key "$master_key" --json \
	>"$work/restore-drill.json" 2>"$work/restore-drill.err"; then
	cat "$work/restore-drill.err" >&2
	fail_step "restore-drill failed"
fi
grep -q '"ok": true' "$work/restore-drill.json" ||
	fail_step "restore-drill report is not ok"
finish_step ok "restored and verified backup in a second directory"

# -------------------------------------------------------------- verify
begin_step "verify"
if ! "$server_bin" verify --data-dir "$work/recovery" --master-key "$master_key" --json \
	>"$work/verify.json" 2>"$work/verify.err"; then
	cat "$work/verify.err" >&2
	fail_step "verify on restored data failed"
fi
grep -q '"ok": true' "$work/verify.json" ||
	fail_step "verify report is not ok"
finish_step ok "independent verify on restored data"

# --------------------------------------------------------------- alert
begin_step "alert"
if ! "$server_bin" alert-test --dry-run --severity critical --days-left 5 \
	--domain "$domain" >"$work/alert.json" 2>"$work/alert.err"; then
	cat "$work/alert.err" >&2
	fail_step "alert-test --dry-run failed"
fi
grep -Eq '"schema": ?"certwarden.alert/v1"' "$work/alert.json" ||
	fail_step "alert payload has no schema"
grep -Eq '"type": ?"renewal.failed"' "$work/alert.json" ||
	fail_step "alert payload has no renewal.failed type"
finish_step ok "alert payload schema/type verified (dry-run)"

write_report

if [ "$json_stdout" = 1 ]; then
	cat "$json_report"
else
	printf 'e2e-acceptance: OK — %s\n' "$version"
	printf '  report: %s\n' "$md_report"
	printf '  json:   %s\n' "$json_report"
	if [ "$auto_work" = 1 ] && [ "$keep" = 0 ]; then
		printf '  work:   removed (use --keep to inspect)\n'
	elif [ "$auto_work" = 1 ] || [ "$keep" = 1 ]; then
		printf '  work:   %s\n' "$work"
	fi
fi
exit 0
