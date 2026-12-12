#!/usr/bin/env bash
# Post-install acceptance for an installed certwarden server.
#
# Verifies the installed binary/version and (optionally) the installer doctor,
# then runs a self-contained local-CA lifecycle smoke:
#
#   issue -> renew -> backup -> restore-drill -> verify
#
# No root, systemd, DNS, public ACME, or network access is required when the
# binary and data directory are writable. The script writes a JSON and Markdown
# report so the result can be archived with the release.
#
# Usage:
#   sudo deploy/post-install-acceptance.sh --install-root / --expected-version v1.0.0
#   deploy/post-install-acceptance.sh --binary ./bin/warden-server --skip-doctor
#
# Options:
#   --binary PATH             installed warden-server (default: <install-root>/usr/local/bin/warden-server
#                             or /usr/local/bin/warden-server)
#   --install-root DIR        installation prefix created by deploy/install.sh
#   --expected-version VER    required version, e.g. v1.0.0 (default: VERSION file next to this script)
#   --work-dir DIR            keep lifecycle artifacts in DIR (default: fresh temp directory)
#   --report-dir DIR          report output directory (default: <repo>/dist/post-install-<UTC>)
#   --domain NAME             certificate name used by the local-CA drill
#   --data-dir DIR            data directory passed to doctor (default: binary default)
#   --master-key FILE         master key passed to doctor (default: binary default)
#   --config FILE             server.yaml passed to doctor (default: binary default)
#   --skip-doctor             skip the doctor step (not recommended outside CI)
#   --keep                    keep an automatically created work directory on success
#   --json                    print the JSON report to stdout instead of a summary
#   -h, --help                show this help
#
# Environment: GO is not required; VERSION, POST_INSTALL_REPORT_DIR and
# POST_INSTALL_KEEP are accepted as defaults.
set -euo pipefail

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
binary=${POST_INSTALL_BINARY:-}
install_root=${CERTWARDEN_ROOT:-}
expected=${POST_INSTALL_EXPECTED_VERSION:-}
work=${POST_INSTALL_WORK_DIR:-}
report_dir=${POST_INSTALL_REPORT_DIR:-}
domain=${POST_INSTALL_DOMAIN:-post-install.certwarden.internal}
data_dir=${POST_INSTALL_DATA_DIR:-}
master_key=${POST_INSTALL_MASTER_KEY:-}
config=${POST_INSTALL_CONFIG:-}
skip_doctor=0
keep=${POST_INSTALL_KEEP:-0}
json_stdout=0

say() { printf 'post-install-acceptance: %s\n' "$*" >&2; }
log() { printf '  - %s\n' "$*" >&2; }
die() {
	printf 'post-install-acceptance: FAILED: %s\n' "$*" >&2
	exit 1
}

usage() {
	cat <<EOF
usage: ${0##*/} [options]

options:
  --binary PATH             installed warden-server (default: <install-root>/usr/local/bin/warden-server)
  --install-root DIR        installation prefix created by deploy/install.sh
  --expected-version VER    required version, e.g. v1.0.0 (default: VERSION file)
  --work-dir DIR            keep lifecycle artifacts in DIR
  --report-dir DIR          report directory (default: $repo/dist/post-install-<UTC>)
  --domain NAME             certificate name used by the local-CA drill
  --data-dir DIR            data directory passed to doctor
  --master-key FILE         master key passed to doctor
  --config FILE             server.yaml passed to doctor
  --skip-doctor             skip the doctor step
  --keep                    keep an automatically created work directory on success
  --json                    print the JSON report to stdout
  -h, --help                show this help

environment: VERSION, CERTWARDEN_ROOT, POST_INSTALL_REPORT_DIR, POST_INSTALL_KEEP
EOF
}

while [ $# -gt 0 ]; do
	case "$1" in
	--binary) binary=${2:?}; shift 2 ;;
	--install-root) install_root=${2:?}; shift 2 ;;
	--expected-version) expected=${2:?}; shift 2 ;;
	--work-dir) work=${2:?}; shift 2 ;;
	--report-dir) report_dir=${2:?}; shift 2 ;;
	--domain) domain=${2:?}; shift 2 ;;
	--data-dir) data_dir=${2:?}; shift 2 ;;
	--master-key) master_key=${2:?}; shift 2 ;;
	--config) config=${2:?}; shift 2 ;;
	--skip-doctor) skip_doctor=1; shift ;;
	--keep) keep=1; shift ;;
	--json) json_stdout=1; shift ;;
	-h | --help) usage; exit 0 ;;
	*) die "unknown option: $1 (try --help)" ;;
	esac
done

[ -n "$domain" ] || die "--domain must not be empty"
if [ -z "$binary" ]; then
	if [ -n "$install_root" ]; then
		binary="$install_root/usr/local/bin/warden-server"
	else
		binary=/usr/local/bin/warden-server
	fi
fi
[ -x "$binary" ] || die "warden-server is not executable: $binary (pass --binary)"

if [ -z "$expected" ] && [ -r "$repo/VERSION" ]; then
	expected=$(tr -d '[:space:]' <"$repo/VERSION")
fi

got=$("$binary" version)
got=${got#warden-server }
[ -n "$got" ] || die "could not read warden-server version"
if [ -n "$expected" ] && [ "$got" != "$expected" ]; then
	die "installed version is '$got', expected '$expected'"
fi
expected=$got

stamp=$(date -u +%Y%m%dT%H%M%SZ)
if [ -z "$report_dir" ]; then
	report_dir="$repo/dist/post-install-$stamp"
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

json_report="$report_dir/post-install-report.json"
md_report="$report_dir/post-install-report.md"
started_at=$(date -u +%Y-%m-%dT%H:%M:%SZ)

now_ms() {
	local n
	n=$(date +%s%N 2>/dev/null || true)
	case "$n" in
	*[!0-9]* | "") echo $(($(date +%s) * 1000)) ;;
	*) echo $((n / 1000000)) ;;
	esac
}

json_escape() {
	printf '%s' "$1" | sed 's/\\/\\\\/g; s/"/\\"/g; s/\t/\\t/g'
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
		printf '  "kind": "post-install-acceptance",\n'
		printf '  "version": "%s",\n' "$(json_escape "$expected")"
		printf '  "binary": "%s",\n' "$(json_escape "$binary")"
		printf '  "install_root": "%s",\n' "$(json_escape "$install_root")"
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
		printf '    "drill_report": "%s",\n' "$(json_escape "$work/drill.json")"
		printf '    "backup": "%s",\n' "$(json_escape "$work/backup/certwarden.tar.gz")"
		printf '    "restore_report": "%s",\n' "$(json_escape "$work/restore-drill.json")"
		printf '    "verify_report": "%s"\n' "$(json_escape "$work/verify.json")"
		printf '  }\n'
		printf '}\n'
	} >"$json_report.tmp"
	mv "$json_report.tmp" "$json_report"

	{
		printf '# certwarden post-install acceptance report\n\n'
		printf -- '- version: `%s`\n' "$expected"
		printf -- '- binary: `%s`\n' "$binary"
		printf -- '- install root: `%s`\n' "${install_root:-host default}"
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
		printf 'post-install-acceptance: failed; artifacts kept at %s\n' "$work" >&2
		printf 'post-install-acceptance: report: %s\n' "$md_report" >&2
	elif [ "$auto_work" = 1 ] && [ "$keep" = 0 ]; then
		rm -rf "$work"
	fi
	exit "$status"
}
trap cleanup EXIT

say "binary=$binary version=$expected install_root=${install_root:-host default}"
say "work=$work report=$report_dir"

# ----------------------------------------------------------- preflight
begin_step "preflight"
version_output=$("$binary" version)
[ "$version_output" = "warden-server $expected" ] ||
	fail_step "version output is '$version_output'"
finish_step ok "$version_output"

# -------------------------------------------------------------- doctor
if [ "$skip_doctor" = 1 ]; then
	begin_step "doctor"
	finish_step ok "skipped by --skip-doctor"
else
	begin_step "doctor"
	if [ -n "$install_root" ] && [ -x "$repo/deploy/install.sh" ]; then
		if ! CERTWARDEN_ROOT="$install_root" "$repo/deploy/install.sh" doctor \
			>"$work/doctor.log" 2>&1; then
			cat "$work/doctor.log" >&2
			fail_step "install.sh doctor failed"
		fi
		finish_step ok "install.sh doctor under $install_root"
	else
		doctor_args=()
		if [ -n "$data_dir" ]; then doctor_args+=(--data-dir "$data_dir"); fi
		if [ -n "$master_key" ]; then doctor_args+=(--master-key "$master_key"); fi
		if [ -n "$config" ]; then doctor_args+=(--config "$config"); fi
		if ! "$binary" doctor "${doctor_args[@]}" >"$work/doctor.log" 2>&1; then
			cat "$work/doctor.log" >&2
			fail_step "warden-server doctor failed"
		fi
		finish_step ok "warden-server doctor"
	fi
fi

# ------------------------------------------------------- issue + renew
begin_step "issue-renew"
if ! "$binary" drill --work-dir "$work/drill" --domain "$domain" --keep --json \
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
finish_step ok "drill v$initial -> v$renewed; encrypted key"

# -------------------------------------------------------------- backup
begin_step "backup"
backup="$work/backup/certwarden.tar.gz"
mkdir -p "$work/backup"
if ! "$binary" backup --data-dir "$data_dir" --out "$backup" \
	>"$work/backup.log" 2>&1; then
	cat "$work/backup.log" >&2
	fail_step "backup failed"
fi
[ -f "$backup" ] || fail_step "backup archive was not created"
finish_step ok "backup $(wc -c <"$backup" | tr -d ' ') bytes"

# ------------------------------------------------------ recovery smoke
begin_step "recovery"
if ! "$binary" restore-drill --backup "$backup" \
	--work-dir "$work/restore" --master-key "$master_key" --json \
	>"$work/restore-drill.json" 2>"$work/restore-drill.err"; then
	cat "$work/restore-drill.err" >&2
	fail_step "restore-drill failed"
fi
grep -q '"ok": true' "$work/restore-drill.json" ||
	fail_step "restore-drill report is not ok"
finish_step ok "restored and verified backup in a second directory"

# -------------------------------------------------------------- verify
begin_step "verify"
if ! "$binary" verify --data-dir "$work/restore" --master-key "$master_key" --json \
	>"$work/verify.json" 2>"$work/verify.err"; then
	cat "$work/verify.err" >&2
	fail_step "verify on restored data failed"
fi
grep -q '"ok": true' "$work/verify.json" || fail_step "verify report is not ok"
finish_step ok "independent verify on restored data"

write_report

if [ "$json_stdout" = 1 ]; then
	cat "$json_report"
else
	printf 'post-install-acceptance: OK — %s\n' "$expected"
	printf '  report: %s\n' "$md_report"
	printf '  json:   %s\n' "$json_report"
	if [ "$auto_work" = 1 ] && [ "$keep" = 0 ]; then
		printf '  work:   removed (use --keep to inspect)\n'
	elif [ "$auto_work" = 1 ] || [ "$keep" = 1 ]; then
		printf '  work:   %s\n' "$work"
	fi
fi
exit 0
