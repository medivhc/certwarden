#!/usr/bin/env bash
# Pre-release self-check for a certwarden source checkout.
#
# This is the fast, local companion to RELEASE-CHECKLIST.md and
# deploy/release.sh. It verifies the metadata, scripts, examples, build, and
# test gates that must be green before cutting a release. It never touches
# production data, needs no root, and does not access public ACME/DNS.
#
# Usage:
#   deploy/pre-release-check.sh [--version V] [--allow-dirty]
#                               [--skip-tests] [--json]
#
# Environment: GO, VERSION, TMPDIR.
set -euo pipefail

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
go=${GO:-go}
version=${VERSION:-}
allow_dirty=0
skip_tests=0
json_stdout=0

say() { printf 'pre-release-check: %s\n' "$*" >&2; }
detail() { printf '  - %s\n' "$*" >&2; }

usage() {
	cat <<EOF
usage: ${0##*/} [options]

options:
  --version V      require VERSION (and the build) to use this version
  --allow-dirty    allow uncommitted changes in the working tree
  --skip-tests     skip build, gofmt, vet, and go test (metadata/scripts only)
  --json           print a single JSON report to stdout
  -h, --help       show this help

environment:
  GO, VERSION, TMPDIR

checks:
  VERSION/CHANGELOG consistency, required release assets, executable scripts,
  shell syntax, clean worktree, tracked secrets, example configs, versioned
  builds, gofmt, go vet, and go test.
EOF
}

while [ $# -gt 0 ]; do
	case "$1" in
	--version) version=${2:?}; shift 2 ;;
	--allow-dirty) allow_dirty=1; shift ;;
	--skip-tests) skip_tests=1; shift ;;
	--json) json_stdout=1; shift ;;
	-h | --help) usage; exit 0 ;;
	*) say "unknown option: $1 (try --help)"; exit 2 ;;
	esac
done

workdir=$(mktemp -d "${TMPDIR:-/tmp}/certwarden-pre-release.XXXXXX")
cleanup=1
trap 'if [ "$cleanup" = 1 ]; then rm -rf "$workdir"; fi' EXIT

check_names=()
check_statuses=()
check_details=()
failures=0
warnings=0

record() {
	local name=$1 status=$2 text=$3
	check_names+=("$name")
	check_statuses+=("$status")
	check_details+=("$text")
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

pass() { record "$1" pass "$2"; }
warn() { record "$1" warn "$2"; }
skip() { record "$1" skip "$2"; }
fail() { record "$1" fail "$2"; }

# run_check runs one gate with output captured to a log. On failure the log is
# kept and its tail is printed so the operator can act without rerunning.
run_check() {
	local name=$1
	shift
	local log="$workdir/${name//[^A-Za-z0-9_.-]/_}.log"
	if "$@" >"$log" 2>&1; then
		pass "$name" "ok"
	else
		cleanup=0
		fail "$name" "failed; log: $log"
		tail -n 25 "$log" >&2 || true
	fi
}

json_escape() {
	printf '%s' "$1" | sed 's/\\/\\\\/g; s/"/\\"/g; s/	/\\t/g'
}

# --- version and changelog -------------------------------------------------

file_version=""
if [ -f "$repo/VERSION" ]; then
	file_version=$(tr -d '[:space:]' <"$repo/VERSION")
fi
if [ -z "$version" ]; then
	version=$file_version
fi

if [ -z "$file_version" ]; then
	fail "VERSION" "missing or empty VERSION file"
elif [ -z "$version" ]; then
	fail "VERSION" "version is empty"
elif [[ ! "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$ ]]; then
	fail "VERSION" "not semver: $version"
elif [ "$version" != "$file_version" ]; then
	fail "VERSION" "--version $version does not match VERSION file $file_version"
else
	pass "VERSION" "$version"
fi

if [ -n "$version" ] && grep -Fq "## [$version]" "$repo/CHANGELOG.md" 2>/dev/null; then
	pass "CHANGELOG" "found '## [$version]'"
else
	fail "CHANGELOG" "missing '## [$version]' section in CHANGELOG.md"
fi

# docs/openapi.yaml ships in every bundle; keep its info.version tied to VERSION
# so the published API contract cannot lag a release bump.
openapi_file="$repo/docs/openapi.yaml"
if [ -f "$openapi_file" ]; then
	openapi_version=$(sed -n 's/^  version:[[:space:]]*//p' "$openapi_file" | head -n 1 | tr -d '"' | tr -d "'" | tr -d '[:space:]')
	if [ -n "$version" ] && [ "$openapi_version" = "$version" ]; then
		pass "openapi-version" "info.version $openapi_version matches VERSION"
	else
		fail "openapi-version" "docs/openapi.yaml info.version = '${openapi_version}' but VERSION is '${version}'"
	fi
else
	fail "openapi-version" "missing docs/openapi.yaml"
fi

# --- repository assets -----------------------------------------------------

required=(
	README.md
	CHANGELOG.md
	RELEASE-CHECKLIST.md
	Makefile
	VERSION
	docs/RELEASE.md
	docs/RUNBOOK.md
	docs/QUICKSTART.md
	deploy/install.sh
	deploy/release.sh
	deploy/pre-release-check.sh
	deploy/verify-release.sh
	deploy/examples/server.yaml
	deploy/examples/agent.yaml
)
missing=()
for file in "${required[@]}"; do
	[ -e "$repo/$file" ] || missing+=("$file")
done
if [ ${#missing[@]} -eq 0 ]; then
	pass "assets" "${#required[@]} required files present"
else
	fail "assets" "missing: ${missing[*]}"
fi

# --- scripts ---------------------------------------------------------------

missing_exec=()
while IFS= read -r -d '' script; do
	[ -x "$script" ] || missing_exec+=("${script#"$repo"/}")
done < <(find "$repo/deploy" "$repo/scripts" -type f -name '*.sh' -print0)
if [ ${#missing_exec[@]} -eq 0 ]; then
	pass "scripts-executable" "all deploy/*.sh and scripts/*.sh files are executable"
else
	fail "scripts-executable" "not executable: ${missing_exec[*]}"
fi

check_shell_syntax() {
	local script failed=0
	while IFS= read -r -d '' script; do
		if ! bash -n "$script"; then
			printf 'syntax error: %s\n' "${script#"$repo"/}"
			failed=1
		fi
	done < <(find "$repo/deploy" "$repo/scripts" -type f -name '*.sh' -print0)
	return "$failed"
}
run_check "scripts-syntax" check_shell_syntax

# --- git hygiene -----------------------------------------------------------

if git -C "$repo" rev-parse --git-dir >/dev/null 2>&1; then
	status=$(git -C "$repo" status --porcelain --untracked-files=normal)
	if [ -z "$status" ]; then
		pass "git-clean" "working tree is clean"
	elif [ "$allow_dirty" = 1 ]; then
		warn "git-clean" "working tree is dirty (allowed by --allow-dirty)"
		printf '%s\n' "$status" >&2
	else
		fail "git-clean" "working tree is dirty; commit or pass --allow-dirty"
		printf '%s\n' "$status" >&2
	fi

	tracked_secrets=$(git -C "$repo" ls-files -- deploy/secrets deploy/server.yaml deploy/agent.yaml |
		grep -v '^deploy/secrets/README.md$' || true)
	if [ -z "$tracked_secrets" ]; then
		pass "tracked-secrets" "no rendered configs or secret files are tracked"
	else
		fail "tracked-secrets" "tracked secret/config files: $(printf '%s ' $tracked_secrets)"
	fi
else
	skip "git-clean" "not a git checkout"
	skip "tracked-secrets" "not a git checkout"
fi

# --- build and tests -------------------------------------------------------

if [ "$skip_tests" = 1 ]; then
	skip "build" "skipped by --skip-tests"
	skip "gofmt" "skipped by --skip-tests"
	skip "vet" "skipped by --skip-tests"
	skip "test" "skipped by --skip-tests"
else
	if ! command -v make >/dev/null 2>&1; then
		fail "build" "make is required for the full check"
		skip "gofmt" "make is missing"
		skip "vet" "make is missing"
		skip "test" "make is missing"
	else
		check_build() {
			make -C "$repo" GO="$go" BIN_DIR="$workdir/bin" VERSION="$version" build
			local got_server got_agent
			got_server=$("$workdir/bin/warden-server" version)
			got_agent=$("$workdir/bin/warden-agent" version)
			[ "$got_server" = "warden-server $version" ] ||
				{ printf 'server version = %s, want warden-server %s\n' "$got_server" "$version"; return 1; }
			[ "$got_agent" = "warden-agent $version" ] ||
				{ printf 'agent version = %s, want warden-agent %s\n' "$got_agent" "$version"; return 1; }
		}
		run_check "build" check_build
		run_check "gofmt" make -C "$repo" GO="$go" fmt-check
		run_check "vet" make -C "$repo" GO="$go" vet
		run_check "test" make -C "$repo" GO="$go" test
	fi
fi

# --- report ----------------------------------------------------------------

ok=true
[ "$failures" -eq 0 ] || ok=false
commit=$(git -C "$repo" rev-parse --short=12 HEAD 2>/dev/null || echo packaged)

if [ "$json_stdout" = 1 ]; then
	printf '{\n'
	printf '  "product": "certwarden",\n'
	printf '  "kind": "pre-release-check",\n'
	printf '  "version": "%s",\n' "$(json_escape "$version")"
	printf '  "commit": "%s",\n' "$(json_escape "$commit")"
	printf '  "generated_at": "%s",\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)"
	printf '  "ok": %s,\n' "$ok"
	printf '  "failures": %d,\n' "$failures"
	printf '  "warnings": %d,\n' "$warnings"
	printf '  "checks": [\n'
	for i in "${!check_names[@]}"; do
		[ "$i" -gt 0 ] && printf ',\n'
		printf '    {"name": "%s", "status": "%s", "detail": "%s"}' \
			"$(json_escape "${check_names[$i]}")" \
			"$(json_escape "${check_statuses[$i]}")" \
			"$(json_escape "${check_details[$i]}")"
	done
	printf '\n  ]\n'
	printf '}\n'
else
	say "result: $([ "$ok" = true ] && echo PASS || echo FAIL) " \
		"(${#check_names[@]} checks, $failures failed, $warnings warned)"
	[ "$ok" = true ] || say "fix the [FAIL] items above before running make release"
fi

[ "$ok" = true ]
