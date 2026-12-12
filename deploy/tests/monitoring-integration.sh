#!/usr/bin/env bash
# Monitoring/alerting integration check for certwarden.
#
#   1. Go contract tests: Prometheus scrape/rule wiring, Alertmanager tier
#      routes, compose services, receiver Dockerfile.
#   2. Build and start the reference receiver.
#   3. Deliver info/warning/critical certwarden alerts through the real
#      warden-server alert-test sender and assert the payloads arrive.
#   4. POST an Alertmanager webhook-v4 payload and assert it is accepted.
#   5. Optional: amtool check-config, promtool check rules, docker compose config.
#
# The required path is deterministic and needs no containers, network, or
# public DNS. Set MONITORING_STACK=1 to additionally boot the compose stack.
set -euo pipefail

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
go=${GO:-go}
port=${MONITORING_RECEIVER_PORT:-19091}
tmp=$(mktemp -d)
keep=${MONITORING_KEEP:-0}
receiver_pid=

say() { printf 'monitoring-integration: %s\n' "$*" >&2; }
log() { printf '  - %s\n' "$*" >&2; }
fail() {
	printf 'monitoring-integration: FAILED: %s\n' "$*" >&2
	exit 1
}

cleanup() {
	local status=$?
	if [ -n "$receiver_pid" ]; then
		kill "$receiver_pid" 2>/dev/null || true
		wait "$receiver_pid" 2>/dev/null || true
	fi
	if [ "$status" -eq 0 ] && [ "$keep" = 0 ]; then
		rm -rf "$tmp"
	else
		printf 'monitoring-integration: artifacts kept at %s\n' "$tmp" >&2
	fi
}
trap cleanup EXIT

say "step 1/5: configuration contract"
(
	cd "$repo"
	"$go" test -count=1 ./deploy/monitoring ./deploy/monitoring/receiver
)

say "step 2/5: build and start reference receiver on 127.0.0.1:$port"
mkdir -p "$tmp/bin" "$tmp/received"
(
	cd "$repo"
	CGO_ENABLED=0 "$go" build -trimpath -o "$tmp/bin/receiver" ./deploy/monitoring/receiver
	CGO_ENABLED=0 VERSION="$(tr -d '[:space:]' <VERSION)" "$go" build -trimpath \
		-ldflags "-s -w -X main.version=$(tr -d '[:space:]' <VERSION)" \
		-o "$tmp/bin/warden-server" ./cmd/warden-server
)
"$tmp/bin/receiver" -listen "127.0.0.1:$port" -out "$tmp/received" >"$tmp/receiver.log" 2>&1 &
receiver_pid=$!
ready=0
for _ in $(seq 1 50); do
	if curl -fsS "http://127.0.0.1:$port/healthz" >/dev/null 2>&1; then
		ready=1
		break
	fi
	sleep 0.1
done
[ "$ready" = 1 ] || fail "receiver did not become healthy; see $tmp/receiver.log"
log "receiver healthy"

say "step 3/5: certwarden alert delivery (info/warning/critical)"
for severity in info warning critical; do
	"$tmp/bin/warden-server" alert-test \
		--url "http://127.0.0.1:$port/hook" \
		--severity "$severity" --days-left 5 \
		--domain monitoring-integration.example >/dev/null
done
delivered=$(grep -l '"schema"' "$tmp"/received/*.json 2>/dev/null | wc -l | tr -d ' ')
[ "$delivered" -eq 3 ] || fail "receiver got $delivered/3 certwarden alerts"
for severity in info warning critical; do
	grep -q "\"severity\": *\"$severity\"" "$tmp"/received/*.json ||
		fail "receiver did not get severity=$severity"
done
log "three severity levels delivered"

say "step 4/5: Alertmanager webhook-v4 payload"
cat >"$tmp/alertmanager.json" <<'JSON'
{
  "version": "4",
  "groupKey": "{}:{alertname=\"CertwardenServerDown\"}",
  "status": "firing",
  "receiver": "certwarden-oncall",
  "alerts": [
    {"status": "firing", "labels": {"alertname": "CertwardenServerDown", "service": "certwarden", "tier": "L3", "scenario": "service-unavailable"}},
    {"status": "firing", "labels": {"alertname": "CertwardenRenewalFailure", "service": "certwarden", "tier": "L2", "scenario": "renewal-failure"}}
  ]
}
JSON
curl -fsS -X POST -H 'Content-Type: application/json' \
	--data @"$tmp/alertmanager.json" "http://127.0.0.1:$port/alerts" >"$tmp/alertmanager-response.json"
grep -q '"kind":"alertmanager"' "$tmp/alertmanager-response.json" ||
	fail "receiver did not classify the Alertmanager payload"
grep -q '"alerts":2' "$tmp/alertmanager-response.json" ||
	fail "receiver did not count two Alertmanager alerts"
grep -q '"tier": *"L3"' "$tmp"/received/*.json ||
	fail "stored Alertmanager payload is missing tier=L3"
log "Alertmanager v4 payload accepted"

say "step 5/5: optional tooling"
if command -v amtool >/dev/null 2>&1; then
	(cd "$repo" && amtool check-config deploy/monitoring/alertmanager.yml)
	log "amtool check-config passed"
else
	log "amtool not found; Go route contract tests are the required gate"
fi
if command -v promtool >/dev/null 2>&1; then
	(cd "$repo" && promtool check rules deploy/prometheus/certwarden.rules.yaml)
	log "promtool check rules passed"
else
	log "promtool not found; skipping rule syntax check"
fi
if [ "${MONITORING_STACK:-0}" = 1 ]; then
	command -v docker >/dev/null 2>&1 || fail "MONITORING_STACK=1 requires docker"
	(cd "$repo" && docker compose -f deploy/monitoring/compose.yaml up -d --build)
	(cd "$repo" && docker compose -f deploy/monitoring/compose.yaml ps)
	say "compose stack started; use 'docker compose -f deploy/monitoring/compose.yaml down' to stop"
elif command -v docker >/dev/null 2>&1; then
	(cd "$repo" && docker compose -f deploy/monitoring/compose.yaml config >/dev/null) &&
		log "docker compose config passed" ||
		log "docker compose config failed (stack remains optional)"
else
	log "docker not found; compose stack not validated"
fi

say "OK — monitoring config, receiver, and alert delivery are healthy"
