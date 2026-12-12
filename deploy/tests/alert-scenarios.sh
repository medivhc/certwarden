#!/usr/bin/env bash
# Smoke-test every `alert-test --scenario` preset and the storm delivery path.
#
# The script builds (or reuses a prebuilt) warden-server, validates each
# dry-run payload, then sends the presets and a concurrent batch to a local
# receiver. It does not need root, systemd, DNS, or a public ACME endpoint.
#
# Usage: deploy/tests/alert-scenarios.sh
# Environment: GO, ALERT_SCENARIOS_BINARY, ALERT_SCENARIOS_KEEP.
set -euo pipefail

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
go=${GO:-go}
keep=${ALERT_SCENARIOS_KEEP:-0}
binary=${ALERT_SCENARIOS_BINARY:-}

tmp=$(mktemp -d "${TMPDIR:-/tmp}/certwarden-alert-scenarios.XXXXXX")
trap 'if [ "$keep" = 1 ]; then echo "alert-scenarios: artifacts kept in $tmp" >&2; else rm -rf "$tmp"; fi' EXIT

say() { printf 'alert-scenarios: %s\n' "$*" >&2; }
pass() { printf '  - ok: %s\n' "$*" >&2; }
fail() {
	printf 'alert-scenarios: FAILED: %s\n' "$*" >&2
	exit 1
}

command -v python3 >/dev/null 2>&1 || fail "python3 is required"
[ -f "$repo/go.mod" ] || fail "cannot find repository root at $repo"

if [ -z "$binary" ]; then
	say "building warden-server"
	(cd "$repo" && CGO_ENABLED=0 "$go" build -trimpath -o "$tmp/warden-server" ./cmd/warden-server)
	binary="$tmp/warden-server"
else
	[ -x "$binary" ] || fail "ALERT_SCENARIOS_BINARY is not executable: $binary"
	say "using prebuilt warden-server: $binary"
fi

scenarios="renewal expiry ca-disconnect disk-full clock-skew renewal-storm"
for scenario in $scenarios; do
	out="$tmp/$scenario.json"
	"$binary" alert-test --dry-run --scenario "$scenario" \
		--domain drill.example >"$out"
	python3 - "$scenario" "$out" <<'PY'
import json, sys
scenario, path = sys.argv[1], sys.argv[2]
doc = json.load(open(path))
assert doc["schema"] == "certwarden.alert/v1", doc
assert doc["primary_domain"] == "drill.example", doc
assert doc["title"], doc
assert doc["message"], doc
assert "PRIVATE KEY" not in json.dumps(doc), doc
if scenario == "expiry":
    assert doc["type"] == "certificate.expiring", doc
    assert doc["severity"] == "warning", doc
    assert doc["rule"] == "expiring-14d", doc
    assert doc["days_left"] == 14, doc
else:
    assert doc["type"] == "renewal.failed", doc
    assert doc["error"], doc
if scenario == "renewal":
    assert doc["severity"] == "error", doc
    assert doc["days_left"] == 5, doc
elif scenario == "ca-disconnect":
    assert doc["severity"] == "critical", doc
    assert "connection timed out" in doc["error"], doc
elif scenario == "disk-full":
    assert doc["severity"] == "critical", doc
    assert "no space left on device" in doc["error"], doc
elif scenario == "clock-skew":
    assert doc["severity"] == "error", doc
    assert "badNonce" in doc["error"], doc
elif scenario == "renewal-storm":
    assert doc["severity"] == "error", doc
    assert "rate limited" in doc["error"], doc
PY
	pass "dry-run payload: $scenario"
done

"$binary" alert-test --list-scenarios >"$tmp/scenarios.txt"
for scenario in $scenarios; do
	grep -q "^$scenario " "$tmp/scenarios.txt" || fail "--list-scenarios is missing $scenario"
done
pass "--list-scenarios lists every preset"

say "starting local receiver"
port_file="$tmp/receiver.port"
body_file="$tmp/receiver.ndjson"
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
trap 'kill "$receiver" 2>/dev/null || true; if [ "$keep" = 1 ]; then echo "alert-scenarios: artifacts kept in $tmp" >&2; else rm -rf "$tmp"; fi' EXIT
for _ in $(seq 1 50); do
	[ -s "$port_file" ] && break
	sleep 0.1
done
[ -s "$port_file" ] || fail "local receiver did not start"
url="http://127.0.0.1:$(cat "$port_file")/hook"

for scenario in $scenarios; do
	"$binary" alert-test --url "$url" --scenario "$scenario" \
		--max-retries 0 --timeout 2s --domain drill.example >/dev/null
done
pass "delivered all presets to the local receiver"

"$binary" alert-test --url "$url" --scenario renewal-storm \
	--repeat 12 --concurrency 4 --max-retries 0 --timeout 2s \
	--domain drill.example >/dev/null
python3 - "$body_file" <<'PY'
import json, sys
rows = [json.loads(line) for line in open(sys.argv[1]) if line.strip()]
assert len(rows) == 18, f"received {len(rows)} alerts, want 18"
storm = [r for r in rows if r["certificate_id"].startswith("cert_alerttest-")]
assert len(storm) == 12, f"storm delivered {len(storm)} alerts"
ids = {r["certificate_id"] for r in storm}
assert len(ids) == 12, f"storm ids are not unique: {ids}"
assert all(r["type"] == "renewal.failed" for r in storm), "unexpected storm event type"
assert {r["type"] for r in rows} <= {"renewal.failed", "certificate.expiring"}, "unexpected event type"
PY
pass "concurrent storm delivered 12 unique alerts"

if "$binary" alert-test --url http://127.0.0.1:9/hook \
	--scenario ca-disconnect --max-retries 0 --timeout 1s >/dev/null 2>&1; then
	fail "ca-disconnect scenario unexpectedly succeeded against an unreachable webhook"
fi
pass "failure path returns non-zero"

say "all alert-test scenarios passed"
