#!/usr/bin/env bash
# Runnable alert-threshold drill for certwarden.
#
# Verifies the documented expiry/renewal/service thresholds against the real
# binaries and rule files:
#   1. boundary-day check buckets for default 14/3, rules-derived 30/7, and
#      explicit --warn-days/--critical-days overrides;
#   2. Prometheus rule/tier contracts and docs/alert-thresholds.md;
#   3. check against a migrated empty data dir with the bundled rules file;
#   4. invalid rule file and critical>warn flags are rejected;
#   5. alert-test dry-run expiry payload matches schema/severity/days_left.
#
# No root, systemd, DNS, network, or public ACME access is required.
#
# Usage: deploy/tests/alert-thresholds.sh
# Environment:
#   GO                         Go toolchain (default: go)
#   ALERT_THRESHOLDS_BINARY    reuse a prebuilt warden-server binary
#   ALERT_THRESHOLDS_KEEP=1    keep the temporary work directory
set -euo pipefail

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
go=${GO:-go}
keep=${ALERT_THRESHOLDS_KEEP:-0}
binary=${ALERT_THRESHOLDS_BINARY:-}

tmp=$(mktemp -d "${TMPDIR:-/tmp}/certwarden-alert-thresholds.XXXXXX")
trap 'if [ "$keep" = 1 ]; then echo "alert-thresholds: artifacts kept in $tmp" >&2; else rm -rf "$tmp"; fi' EXIT

say() { printf 'alert-thresholds: %s\n' "$*" >&2; }
pass() { printf '  - ok: %s\n' "$*" >&2; }
fail() {
	printf 'alert-thresholds: FAILED: %s\n' "$*" >&2
	exit 1
}

command -v "$go" >/dev/null 2>&1 || fail "Go toolchain not found: $go"
command -v python3 >/dev/null 2>&1 || fail "python3 is required"
[ -f "$repo/go.mod" ] || fail "cannot find repository root at $repo"

if [ -z "$binary" ]; then
	say "building warden-server"
	(cd "$repo" && CGO_ENABLED=0 "$go" build -trimpath -o "$tmp/warden-server" ./cmd/warden-server)
	binary="$tmp/warden-server"
else
	[ -x "$binary" ] || fail "ALERT_THRESHOLDS_BINARY is not executable: $binary"
	say "using prebuilt warden-server: $binary"
fi

say "step 1/5: boundary-day check and EvaluateExpiry drill"
(
	cd "$repo"
	"$go" test ./cmd/warden-server -run '^TestP61AlertThresholdDrill$' -count=1 -v
)
pass "30/14/7/3/1d boundaries match default, rules-derived, and override buckets"

say "step 2/5: Prometheus tier/rule contracts and threshold docs"
(
	cd "$repo"
	"$go" test ./deploy/prometheus -count=1 -run \
		'TestAlertTierMatrix|TestAlertRulesReferenceKnownMetricsAndLabels|TestAlertRuleMetadataAndRunbooks'
	"$go" test ./deploy/tests -count=1 -run '^TestP61AlertThresholdsContract$' -v
)
pass "rule ladder, Prometheus thresholds, Alertmanager routes, and docs agree"

say "step 3/5: check against migrated empty data dir with bundled rules"
mkdir -p "$tmp/data"
"$binary" migrate --data-dir "$tmp/data" >"$tmp/migrate.log" 2>&1 ||
	fail "migrate failed: $(cat "$tmp/migrate.log")"
"$binary" check --data-dir "$tmp/data" \
	--rules-file "$repo/deploy/examples/alert-rules.yaml" \
	--json --disk-min-free 1 --disk-warn-free 2 >"$tmp/check.json" 2>"$tmp/check.err" ||
	fail "check on migrated empty data dir failed: $(cat "$tmp/check.err")"
python3 - "$tmp/check.json" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1]))
assert doc["ok"] is True, doc
assert doc["summary"]["certificates"]["total"] == 0, doc
assert any(c["name"] == "database" and c["status"] == "pass" for c in doc["checks"]), doc
PY
pass "check accepted bundled alert-rules.yaml and reported a healthy empty database"

say "step 4/5: invalid thresholds are rejected"
cat >"$tmp/bad-rules.yaml" <<'YAML'
rules:
  - name: expiring-bad
    days_before: 5
    severity: page
YAML
if "$binary" check --data-dir "$tmp/data" --rules-file "$tmp/bad-rules.yaml" \
	--json --disk-min-free 1 --disk-warn-free 2 >/dev/null 2>"$tmp/bad-rules.err"; then
	fail "check accepted a rule with an unknown severity"
fi
grep -q 'severity' "$tmp/bad-rules.err" ||
	fail "invalid rule error did not mention severity: $(cat "$tmp/bad-rules.err")"
if "$binary" check --data-dir "$tmp/data" --warn-days 3 --critical-days 7 \
	--json --disk-min-free 1 --disk-warn-free 2 >/dev/null 2>"$tmp/bad-order.err"; then
	fail "check accepted --warn-days 3 --critical-days 7"
fi
grep -q 'critical-days' "$tmp/bad-order.err" ||
	fail "invalid threshold order error did not mention critical-days: $(cat "$tmp/bad-order.err")"
pass "unknown severity and critical>warn both returned non-zero"

say "step 5/5: alert-test dry-run expiry payload"
"$binary" alert-test --dry-run --scenario expiry --domain drill.example >"$tmp/expiry.json" ||
	fail "alert-test --dry-run --scenario expiry failed"
python3 - "$tmp/expiry.json" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1]))
assert doc["schema"] == "certwarden.alert/v1", doc
assert doc["type"] == "certificate.expiring", doc
assert doc["severity"] == "warning", doc
assert doc["rule"] == "expiring-14d", doc
assert doc["days_left"] == 14, doc
assert doc["primary_domain"] == "drill.example", doc
assert "PRIVATE KEY" not in json.dumps(doc), doc
PY
pass "expiry scenario preserves 14d warning payload contract"

say "all checks passed"
