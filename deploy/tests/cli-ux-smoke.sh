#!/usr/bin/env bash
# End-to-end smoke test for the certwarden CLI presentation layer.
#
# It builds both binaries, then checks exit codes, help text, suggestions,
# actionable hints, quiet output, color switches, and JSON/stdout separation.
# No root, systemd, DNS, or public ACME is required.
set -euo pipefail

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
go=${GO:-go}
version=${VERSION:-}
if [ -z "$version" ] && [ -f "$repo/VERSION" ]; then
	version=$(tr -d '[:space:]' <"$repo/VERSION")
fi
[ -n "$version" ] || version=dev

tmp=$(mktemp -d "${TMPDIR:-/tmp}/certwarden-cli-ux.XXXXXX")
trap 'rm -rf "$tmp"' EXIT

export CERTWARDEN_TRACE=off

pass() { printf 'cli-ux: ok: %s\n' "$*"; }
fail() {
	printf 'cli-ux: FAIL: %s\n' "$*" >&2
	exit 1
}

printf 'cli-ux: building warden-server and warden-agent\n'
(
	cd "$repo"
	CGO_ENABLED=0 "$go" build -trimpath -ldflags "-X main.version=$version" \
		-o "$tmp/warden-server" ./cmd/warden-server
	CGO_ENABLED=0 "$go" build -trimpath -ldflags "-X main.version=$version" \
		-o "$tmp/warden-agent" ./cmd/warden-agent
)
server=$tmp/warden-server
agent=$tmp/warden-agent

run() {
	local out=$1 err=$2
	shift 2
	set +e
	"$@" >"$out" 2>"$err"
	local code=$?
	set -e
	return "$code"
}

expect_exit() {
	local want=$1 label=$2
	shift 2
	set +e
	"$@" >"$tmp/out" 2>"$tmp/err"
	local got=$?
	set -e
	if [ "$got" -ne "$want" ]; then
		fail "$label: exit $got, want $want (stderr: $(tr '\n' ' ' <"$tmp/err"))"
	fi
	pass "$label"
}

expect_ok() {
	local label=$1
	shift
	if ! run "$tmp/out" "$tmp/err" "$@"; then
		fail "$label: command failed (stderr: $(tr '\n' ' ' <"$tmp/err"))"
	fi
	pass "$label"
}

contains() {
	local file=$1 needle=$2 label=$3
	grep -Fq -- "$needle" "$file" || fail "$label: missing '$needle' in $file"
	pass "$label"
}

not_contains() {
	local file=$1 needle=$2 label=$3
	if grep -Fq -- "$needle" "$file"; then
		fail "$label: unexpected '$needle' in $file"
	fi
	pass "$label"
}

# Root help and version.
expect_ok "server help exits 0" "$server" help
contains "$tmp/out" "Core commands:" "server help has grouped commands"
contains "$tmp/out" "backup" "server help lists backup"
contains "$tmp/out" "restore-drill" "server help lists restore-drill"
contains "$tmp/out" "Exit codes:" "server help documents exit codes"
contains "$tmp/out" "--quiet" "server help documents quiet"
contains "$tmp/out" "--no-color" "server help documents color control"

expect_ok "server --version exits 0" "$server" --version
contains "$tmp/out" "warden-server $version" "server version flag matches VERSION"

# Command help with flags and examples.
expect_ok "server help backup exits 0" "$server" help backup
contains "$tmp/out" "warden-server backup" "backup help identifies the command"
contains "$tmp/out" "--out FILE" "backup help shows usage"
contains "$tmp/out" "Examples:" "backup help has examples"
contains "$tmp/out" "-out string" "backup help shows flags"

expect_ok "server backup -h exits 0" "$server" backup -h
contains "$tmp/out" "Options:" "backup -h shows options"

# Actionable usage errors: exit 2, one error line, one hint, no help dump.
expect_exit 2 "unknown command exits 2" "$server" verfy
contains "$tmp/err" 'did you mean "verify"?' "unknown command suggests verify"
contains "$tmp/err" "hint:" "unknown command has a hint"
not_contains "$tmp/out" "Usage:" "unknown command keeps stdout clean"

expect_exit 2 "missing --out exits 2" "$server" backup
contains "$tmp/err" "--out is required" "missing --out is explained"
contains "$tmp/err" "hint:" "missing --out has a hint"
not_contains "$tmp/out" "Usage:" "missing --out keeps stdout clean"

expect_exit 2 "unknown flag exits 2" "$server" backup --bogus
contains "$tmp/err" "flag provided but not defined" "unknown flag is reported"
contains "$tmp/err" "help backup" "unknown flag points at command help"
not_contains "$tmp/out" "Usage:" "unknown flag keeps stdout clean"

# Quiet progress and clean results.
expect_ok "quiet migrate exits 0" "$server" --quiet migrate --data-dir "$tmp/data"
contains "$tmp/out" "migrated " "quiet migrate still prints the result"
if [ -s "$tmp/err" ]; then
	fail "quiet migrate wrote progress to stderr: $(cat "$tmp/err")"
fi
pass "quiet migrate suppresses progress"

# JSON on stdout, nothing else.
expect_ok "alert-test dry-run exits 0" "$server" alert-test --dry-run --domain ux.example
contains "$tmp/out" '"primary_domain": "ux.example"' "dry-run emits the JSON payload"
contains "$tmp/out" '"schema"' "dry-run payload has a schema field"
if [ -s "$tmp/err" ]; then
	fail "alert-test dry-run wrote to stderr: $(cat "$tmp/err")"
fi
pass "dry-run keeps stderr clean"
if command -v python3 >/dev/null 2>&1; then
	python3 -m json.tool <"$tmp/out" >/dev/null || fail "alert-test dry-run stdout is not valid JSON"
	pass "dry-run stdout is valid JSON"
fi

# Color controls.
if ! env CERTWARDEN_COLOR=always "$server" help >"$tmp/color.out" 2>"$tmp/color.err"; then
	fail "colored help exits non-zero: $(cat "$tmp/color.err")"
fi
if ! grep -Fq $'\033[' "$tmp/color.out"; then
	fail "CERTWARDEN_COLOR=always did not emit ANSI color"
fi
pass "CERTWARDEN_COLOR=always emits color"

if env -u CERTWARDEN_COLOR NO_COLOR=1 "$server" help >"$tmp/plain.out" 2>"$tmp/plain.err"; then
	if grep -Fq $'\033[' "$tmp/plain.out"; then
		fail "NO_COLOR=1 still emitted ANSI color"
	fi
	pass "NO_COLOR=1 disables color"
else
	fail "help with NO_COLOR=1 exits non-zero"
fi

# Agent binary: grouped help, implemented command help, suggestion, and config error.
expect_ok "agent help exits 0" "$agent" help
contains "$tmp/out" "Agent lifecycle:" "agent help groups lifecycle commands"
contains "$tmp/out" "Exit codes:" "agent help documents exit codes"

expect_ok "agent help run exits 0" "$agent" help run
contains "$tmp/out" "run the agent loop" "agent run help describes the implemented loop"
contains "$tmp/out" "-config string" "agent run help shows config flag"

expect_exit 2 "agent typo exits 2" "$agent" rnu
contains "$tmp/err" 'did you mean "run"?' "agent typo suggests run"
contains "$tmp/err" "hint:" "agent typo has a hint"

expect_exit 1 "agent run with missing config exits 1" "$agent" run --config "$tmp/missing-agent.yaml"
contains "$tmp/err" "no such file or directory" "agent run reports the missing config"
contains "$tmp/err" "error:" "agent run uses the standard error prefix"

printf 'cli-ux: all checks passed\n'
