#!/usr/bin/env bash
# Alerting self-test for certwarden.
#
# Verifies the monitoring stack without touching production data:
#   1. Go contract tests: metric/label schema, L1/L2/L3 tier matrix, docs and
#      runbook links;
#   2. official Prometheus rule syntax via promtool (when installed);
#   3. synthetic webhook payloads for info/warning/critical;
#   4. optional live delivery of all three tiers to a local receiver;
#   5. the unreachable-webhook failure path.
#
# Usage:
#   deploy/tests/alert-selftest.sh [--strict] [--keep]
#
# Environment:
#   GO                      Go toolchain (default: go)
#   ALERT_SELFTEST_STRICT   1 = missing promtool is a failure
#   ALERT_SELFTEST_KEEP     1 = same as --keep
#
# Exit codes: 0 ok, 1 self-test failure, 2 usage error.
set -euo pipefail

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
go=${GO:-go}
strict=${ALERT_SELFTEST_STRICT:-0}
keep=${ALERT_SELFTEST_KEEP:-0}

say() { printf 'alert-selftest: %s\n' "$*" >&2; }
log() { printf '  - %s\n' "$*" >&2; }
fail() {
	printf 'alert-selftest: FAILED: %s\n' "$*" >&2
	exit 1
}

usage() {
	cat <<EOF
usage: ${0##*/} [options]

options:
  --strict   treat a missing promtool as a failure
  --keep     keep the temporary work directory
  -h, --help show this help

environment:
  GO                     Go toolchain (default: go)
  ALERT_SELFTEST_STRICT  1 = same as --strict
  ALERT_SELFTEST_KEEP    1 = same as --keep
EOF
}

while [ $# -gt 0 ]; do
	case "$1" in
	--strict) strict=1; shift ;;
	--keep) keep=1; shift ;;
	-h | --help) usage; exit 0 ;;
	*) usage >&2; fail "unknown option: $1" ;;
	esac
done

command -v "$go" >/dev/null 2>&1 || fail "Go toolchain not found: $go"
[ -f "$repo/deploy/prometheus/certwarden.rules.yaml" ] ||
	fail "missing deploy/prometheus/certwarden.rules.yaml"

tmp=$(mktemp -d)
cleanup() {
	local status=$?
	if [ "$keep" = 0 ]; then
		if [ "$status" -eq 0 ]; then
			rm -rf "$tmp"
		else
			printf 'alert-selftest: failed; keeping work directory %s\n' "$tmp" >&2
		fi
	fi
}
trap cleanup EXIT

say "repo=$repo work=$tmp strict=$strict"

# ------------------------------------------------------- 1. rule contract
say "step 1/5: rule schema, tier matrix, docs, and runbook contracts"
(
	cd "$repo"
	"$go" test ./deploy/prometheus -count=1 -run \
		'TestAlertRulesParseAndCoverCoreSignals|TestTelemetryMatchesRuleSchema|TestAlertRulesReferenceKnownMetricsAndLabels|TestAlertRuleMetadataAndRunbooks|TestAlertTierMatrix|TestREADMEScenarioDocCoversEveryRule'
)
log "Go contract tests passed"

# --------------------------------------------------------- 2. promtool
say "step 2/5: Prometheus rule syntax"
if command -v promtool >/dev/null 2>&1; then
	promtool check rules "$repo/deploy/prometheus/certwarden.rules.yaml"
	log "promtool check rules passed"
else
	if [ "$strict" = 1 ]; then
		fail "promtool not found and --strict was requested"
	fi
	say "promtool not found; skipping official syntax check (Go contract tests still passed)"
	log "install prometheus/promtool or run with --strict in CI to require it"
fi

# --------------------------------------------------------- 3. payloads
say "step 3/5: synthetic info/warning/critical payloads"
mkdir -p "$tmp/bin"
(
	cd "$repo"
	CGO_ENABLED=0 "$go" build -trimpath -o "$tmp/bin/warden-server" ./cmd/warden-server
)
for severity in info warning critical; do
	"$tmp/bin/warden-server" alert-test \
		--dry-run --severity "$severity" --days-left 5 \
		--domain alert-selftest.example >"$tmp/alert-$severity.json"
	grep -Eq '"schema": ?"certwarden.alert/v1"' "$tmp/alert-$severity.json" ||
		fail "dry-run payload for $severity has no schema"
	grep -Eq "\"severity\": ?\"$severity\"" "$tmp/alert-$severity.json" ||
		fail "dry-run payload does not preserve severity=$severity"
	grep -Eq '"days_left": ?5' "$tmp/alert-$severity.json" ||
		fail "dry-run payload for $severity has no days_left"
	grep -Eq '"type": ?"renewal.failed"' "$tmp/alert-$severity.json" ||
		fail "dry-run payload for $severity has the wrong type"
	log "$severity payload OK"
done

# ----------------------------------------------------------- 4. delivery
say "step 4/5: live delivery of all three tiers"
if command -v python3 >/dev/null 2>&1; then
	port_file="$tmp/receiver.port"
	body_file="$tmp/receiver.body"
	python3 - "$port_file" "$body_file" <<'PY' &
import sys
from http.server import BaseHTTPRequestHandler, HTTPServer

port_file, body_file = sys.argv[1], sys.argv[2]

class Handler(BaseHTTPRequestHandler):
    def do_POST(self):
        n = int(self.headers.get("Content-Length", 0))
        body = self.rfile.read(n)
        with open(body_file, "ab") as fh:
            fh.write(body + b"\n")
        self.send_response(204)
        self.end_headers()

    def log_message(self, *args):
        pass

srv = HTTPServer(("127.0.0.1", 0), Handler)
with open(port_file, "w") as fh:
    fh.write(str(srv.server_address[1]))
srv.serve_forever()
PY
	receiver=$!
	for _ in $(seq 1 50); do
		[ -s "$port_file" ] && break
		sleep 0.1
	done
	if [ ! -s "$port_file" ]; then
		kill "$receiver" 2>/dev/null || true
		wait "$receiver" 2>/dev/null || true
		fail "local alert receiver did not start"
	fi
	port=$(cat "$port_file")
	for severity in info warning critical; do
		"$tmp/bin/warden-server" alert-test \
			--url "http://127.0.0.1:$port/hook" \
			--header 'Authorization: Bearer alert-selftest' \
			--severity "$severity" --days-left 5 \
			--domain alert-selftest.example >/dev/null
	done
	kill "$receiver" 2>/dev/null || true
	wait "$receiver" 2>/dev/null || true
	[ -s "$body_file" ] || fail "local receiver got no alert bodies"
	delivered=$(grep -c '"schema": *"certwarden.alert/v1"' "$body_file" || true)
	[ "$delivered" -eq 3 ] ||
		fail "local receiver got $delivered/3 alerts"
	for severity in info warning critical; do
		grep -Eq "\"severity\": ?\"$severity\"" "$body_file" ||
			fail "local receiver did not get severity=$severity"
	done
	log "live webhook delivered info, warning, and critical"
else
	say "python3 not found; skipping local receiver (Go alert tests still cover delivery)"
	(
		cd "$repo"
		"$go" test ./internal/alerts ./cmd/warden-server -count=1
	)
	log "Go webhook delivery tests passed"
fi

# ---------------------------------------------------------- 5. failure path
say "step 5/5: unreachable webhook must fail"
if "$tmp/bin/warden-server" alert-test --url http://127.0.0.1:9/hook \
	--max-retries 0 --timeout 1s >/dev/null 2>&1; then
	fail "alert-test unexpectedly succeeded against an unreachable webhook"
fi
log "unreachable webhook returned non-zero"

say "PASS: alert rules, tiers, payloads, and delivery paths are healthy"
