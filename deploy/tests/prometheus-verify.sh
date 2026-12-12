#!/usr/bin/env bash
# Final Prometheus metrics/alert-rule validation for the P10 release gate.
#
# Always runs the deterministic Go contract tests (metric names/labels, alert
# selectors, runbook links, documentation coverage). When promtool is available
# it additionally parses the rule file with the real Prometheus parser.
set -euo pipefail

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
go=${GO:-go}

say() { printf 'prometheus-verify: %s\n' "$*" >&2; }

say "running metric/rule contract tests"
(cd "$repo" && "$go" test -count=1 ./deploy/prometheus ./internal/telemetry ./internal/alerts)

rules="$repo/deploy/prometheus/certwarden.rules.yaml"
[ -f "$rules" ] || {
	printf 'prometheus-verify: missing %s\n' "$rules" >&2
	exit 1
}

alerts=$(grep -c '^ *- alert:' "$rules" || true)
say "rule file contains ${alerts:-0} alert rules"

if command -v promtool >/dev/null 2>&1; then
	say "validating rule syntax with promtool"
	promtool check rules "$rules"
else
	say "promtool not found; deterministic Go contract tests are the required gate"
	say "install promtool (Prometheus CLI) to add parser-level validation"
fi

say "OK"
