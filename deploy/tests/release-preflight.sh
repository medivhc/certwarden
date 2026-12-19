#!/usr/bin/env bash
# Fast release preflight for certwarden.
#
# This drill is the operator-facing companion to deploy/pre-release-check.sh
# and RELEASE-CHECKLIST.md. It validates that the release metadata, acceptance
# report index, required assets/docs, and the p61 alert-threshold drill all
# agree before a release candidate is handed to the full build/test gate.
#
# It never touches production data, needs no root, and does not access public
# ACME/DNS or the network.
#
# Usage:
#   deploy/tests/release-preflight.sh [--report-dir DIR] [--skip-gates] [--json]
#
# Steps:
#   metadata              VERSION, CHANGELOG, openapi.yaml, release notes
#   acceptance-index      every docs/acceptance/*.md indexed in CHANGELOG and checklist
#   release-assets        required release docs/scripts exist and are executable
#   pre-release-metadata  deploy/pre-release-check.sh --skip-tests --allow-dirty --json
#   alert-threshold-drill make alert-threshold-drill
#   docs-consistency      make docs-consistency
#
# Environment: GO, TMPDIR.
set -euo pipefail

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
go=${GO:-go}
report_dir=${RELEASE_PREFLIGHT_REPORT_DIR:-}
skip_gates=0
json_stdout=0

say() { printf 'release-preflight: %s\n' "$*" >&2; }
detail() { printf '  - %s\n' "$*" >&2; }

usage() {
	cat <<EOF
usage: ${0##*/} [options]

options:
  --report-dir DIR   write release-preflight.json/.md and logs to DIR
  --skip-gates       skip alert-threshold-drill and docs-consistency
  --json             print the JSON report to stdout
  -h, --help         show this help

environment:
  GO, TMPDIR, RELEASE_PREFLIGHT_REPORT_DIR

checks:
  release metadata, acceptance report indexing in CHANGELOG.md and
  RELEASE-CHECKLIST.md, required release assets, pre-release-check metadata,
  make alert-threshold-drill, and make docs-consistency.
EOF
}

while [ $# -gt 0 ]; do
	case "$1" in
	--report-dir) report_dir=${2:?}; shift 2 ;;
	--skip-gates) skip_gates=1; shift ;;
	--json) json_stdout=1; shift ;;
	-h | --help) usage; exit 0 ;;
	*) say "unknown option: $1 (try --help)"; exit 2 ;;
	esac
done

stamp=$(date -u +%Y%m%dT%H%M%SZ)
if [ -z "$report_dir" ]; then
	report_dir="$repo/dist/release-preflight-$stamp"
fi
mkdir -p "$report_dir/logs"
report_dir=$(cd "$report_dir" && pwd)
json_report="$report_dir/release-preflight.json"
md_report="$report_dir/release-preflight.md"
logs="$report_dir/logs"

step_names=()
step_statuses=()
step_details=()
step_durations=()
step_logs=()
failures=0
warnings=0

record() {
	local name=$1 status=$2 text=$3 duration=$4 logfile=$5
	step_names+=("$name")
	step_statuses+=("$status")
	step_details+=("$text")
	step_durations+=("$duration")
	step_logs+=("$logfile")
	case "$status" in
	pass) printf '[PASS] %s: %s\n' "$name" "$text" >&2 ;;
	warn)
		printf '[WARN] %s: %s\n' "$name" "$text" >&2
		warnings=$((warnings + 1))
		;;
	skip) printf '[SKIP] %s: %s\n' "$name" "$text" >&2 ;;
	fail)
		printf '[FAIL] %s: %s\n' "$name" "$text" >&2
		failures=$((failures + 1))
		;;
	esac
}

run_check() {
	local name=$1
	shift
	local log="$logs/${name//[^A-Za-z0-9_.-]/_}.log"
	local started ended duration status
	started=$(date +%s%3N)
	set +e
	"$@" >"$log" 2>&1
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
	printf '%s' "$1" | sed 's/\\/\\\\/g; s/"/\\"/g; s/	/\\t/g'
}

read_version() {
	tr -d '[:space:]' <"$repo/VERSION" 2>/dev/null || true
}

check_metadata() {
	local version openapi_version
	[ -s "$repo/VERSION" ] || { echo "missing or empty VERSION"; return 1; }
	version=$(read_version)
	[[ "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$ ]] ||
		{ echo "VERSION is not semver: $version"; return 1; }
	echo "VERSION=$version"
	grep -Fq "## [$version]" "$repo/CHANGELOG.md" ||
		{ echo "CHANGELOG.md missing '## [$version]'"; return 1; }
	echo "CHANGELOG has '## [$version]'"
	openapi_version=$(sed -n 's/^  version:[[:space:]]*//p' "$repo/docs/openapi.yaml" | head -n 1 | tr -d '"' | tr -d "'" | tr -d '[:space:]')
	[ "$openapi_version" = "$version" ] ||
		{ echo "docs/openapi.yaml info.version='$openapi_version' wants '$version'"; return 1; }
	echo "openapi info.version=$openapi_version"
	grep -Fq "$version" "$repo/docs/RELEASE-NOTES-GA.md" ||
		{ echo "docs/RELEASE-NOTES-GA.md does not mention $version"; return 1; }
	echo "release notes mention $version"
}

check_acceptance_index() {
	local report name missing=0 count=0
	for report in "$repo"/docs/acceptance/*.md; do
		[ -e "$report" ] || continue
		count=$((count + 1))
		name=$(basename "$report")
		if ! grep -Fq "$name" "$repo/CHANGELOG.md"; then
			echo "CHANGELOG.md does not reference $name"
			missing=1
		fi
		if ! grep -Fq "$name" "$repo/RELEASE-CHECKLIST.md"; then
			echo "RELEASE-CHECKLIST.md does not reference $name"
			missing=1
		fi
	done
	if [ "$count" -lt 32 ]; then
		echo "only $count acceptance reports found; expected at least 32"
		return 1
	fi
	[ "$missing" -eq 0 ] || return 1
	echo "indexed $count acceptance reports in CHANGELOG.md and RELEASE-CHECKLIST.md"
}

check_release_assets() {
	local required=(
		README.md
		CHANGELOG.md
		RELEASE-CHECKLIST.md
		VERSION
		docs/RELEASE.md
		docs/RELEASE-NOTES-GA.md
		docs/RUNBOOK.md
		docs/alert-thresholds.md
		docs/benchmarks.md
		docs/openapi.yaml
		deploy/pre-release-check.sh
		deploy/release.sh
		deploy/verify-release.sh
		deploy/tests/alert-thresholds.sh
		deploy/tests/release-preflight.sh
	)
	local missing=() file
	for file in "${required[@]}"; do
		[ -e "$repo/$file" ] || missing+=("$file")
	done
	if [ ${#missing[@]} -gt 0 ]; then
		echo "missing release assets: ${missing[*]}"
		return 1
	fi
	for file in deploy/pre-release-check.sh deploy/release.sh deploy/verify-release.sh \
		deploy/tests/alert-thresholds.sh deploy/tests/release-preflight.sh; do
		[ -x "$repo/$file" ] || { echo "not executable: $file"; return 1; }
	done
	echo "${#required[@]} required release assets present and scripts executable"
}

check_pre_release_metadata() {
	local version
	version=$(read_version)
	GO="$go" VERSION="$version" bash "$repo/deploy/pre-release-check.sh" \
		--skip-tests --allow-dirty --json >"$report_dir/pre-release-check.json"
	python3 - "$report_dir/pre-release-check.json" <<'PY'
import json, sys
path = sys.argv[1]
doc = json.load(open(path, encoding="utf-8"))
assert doc.get("kind") == "pre-release-check", doc
assert doc.get("ok") is True, doc
names = {c.get("name") for c in doc.get("checks", [])}
for want in ("VERSION", "CHANGELOG", "openapi-version", "assets", "scripts-executable", "scripts-syntax", "tracked-secrets"):
    assert want in names, (want, sorted(names))
print(f"pre-release-check ok=True checks={len(doc.get('checks', []))}")
PY
}

check_alert_threshold_drill() {
	make -C "$repo" GO="$go" alert-threshold-drill
}

check_docs_consistency() {
	make -C "$repo" GO="$go" docs-consistency
}

cd "$repo"
run_check "metadata" check_metadata
run_check "acceptance-index" check_acceptance_index
run_check "release-assets" check_release_assets
run_check "pre-release-metadata" check_pre_release_metadata
if [ "$skip_gates" = 1 ]; then
	record "alert-threshold-drill" skip "skipped by --skip-gates" 0 ""
	record "docs-consistency" skip "skipped by --skip-gates" 0 ""
else
	run_check "alert-threshold-drill" check_alert_threshold_drill
	run_check "docs-consistency" check_docs_consistency
fi

version=$(read_version)
commit=$(git -C "$repo" rev-parse --short=12 HEAD 2>/dev/null || echo packaged)
generated_at=$(date -u +%Y-%m-%dT%H:%M:%SZ)
ok=true
[ "$failures" -eq 0 ] || ok=false

{
	printf '{\n'
	printf '  "product": "certwarden",\n'
	printf '  "kind": "release-preflight",\n'
	printf '  "version": "%s",\n' "$(json_escape "$version")"
	printf '  "commit": "%s",\n' "$(json_escape "$commit")"
	printf '  "generated_at": "%s",\n' "$generated_at"
	printf '  "ok": %s,\n' "$ok"
	printf '  "failures": %d,\n' "$failures"
	printf '  "warnings": %d,\n' "$warnings"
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
	printf '# certwarden release preflight\n\n'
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
	say "result: $([ "$ok" = true ] && echo PASS || echo FAIL) (${#step_names[@]} steps, $failures failed, $warnings warned)"
	say "report: $json_report"
	say "markdown: $md_report"
fi

[ "$ok" = true ]
