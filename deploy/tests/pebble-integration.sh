#!/usr/bin/env bash
# Run the real-ACME integration test against a local Pebble instance.
#
# This script starts ghcr.io/letsencrypt/pebble with host networking, points
# the certwarden issuer at its directory endpoint, and runs the opt-in
# TestPebbleRealACME test. Docker is required; no public network or DNS
# credentials are used beyond pulling the Pebble image.
#
# Usage:
#   deploy/tests/pebble-integration.sh [--keep]
#
# Environment: GO, PEBBLE_IMAGE, PEBBLE_DOMAIN.
set -euo pipefail

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
go=${GO:-go}
image=${PEBBLE_IMAGE:-ghcr.io/letsencrypt/pebble:latest}
domain=${PEBBLE_DOMAIN:-localhost}
keep=0
for arg in "$@"; do
	case "$arg" in
	--keep) keep=1 ;;
	-h | --help)
		sed -n '2,12p' "$0"
		exit 0
		;;
	*)
		echo "pebble-integration: unknown option: $arg" >&2
		exit 2
		;;
	esac
done

command -v docker >/dev/null || {
	echo "pebble-integration: docker is required" >&2
	exit 1
}

read -r dir_port mgmt_port http_port <<<"$(python3 - <<'PY'
import socket
ports = []
while len(ports) < 3:
    s = socket.socket()
    s.bind(("127.0.0.1", 0))
    port = s.getsockname()[1]
    s.close()
    if port not in ports and port != 5001:
        ports.append(port)
print(*ports)
PY
)"
name="certwarden-pebble-$$"
work=$(mktemp -d)

cleanup() {
	docker rm -f "$name" >/dev/null 2>&1 || true
	if [ "$keep" = "1" ]; then
		echo "pebble-integration: kept $work" >&2
	else
		rm -rf "$work"
	fi
}
trap cleanup EXIT

echo "pebble-integration: pulling $image" >&2
docker pull -q "$image" >/dev/null

# Pebble's image ships a TLS certificate for localhost. Copy its minica root so
# the test client can verify Pebble's HTTPS endpoint.
extract="certwarden-pebble-extract-$$"
docker create --name "$extract" "$image" >/dev/null
docker cp "$extract:/test/certs/pebble.minica.pem" "$work/minica.pem"
docker rm "$extract" >/dev/null

cat >"$work/pebble-config.json" <<JSON
{
  "pebble": {
    "listenAddress": "0.0.0.0:${dir_port}",
    "managementListenAddress": "0.0.0.0:${mgmt_port}",
    "certificate": "test/certs/localhost/cert.pem",
    "privateKey": "test/certs/localhost/key.pem",
    "httpPort": ${http_port},
    "tlsPort": 5001,
    "ocspResponderURL": "",
    "externalAccountBindingRequired": false,
    "domainBlocklist": ["blocked-domain.example"],
    "retryAfter": {"authz": 1, "order": 1},
    "keyAlgorithm": "ecdsa",
    "profiles": {
      "default": {"description": "default", "validityPeriod": 7776000},
      "shortlived": {"description": "short", "validityPeriod": 518400}
    }
  }
}
JSON

docker run -d --name "$name" --network host \
	-v "$work/pebble-config.json:/test/config/pebble-config.json:ro" \
	"$image" -config /test/config/pebble-config.json -strict=false >/dev/null

ready=0
for _ in $(seq 1 100); do
	if curl -fsk "https://localhost:${dir_port}/dir" >/dev/null 2>&1; then
		ready=1
		break
	fi
	sleep 0.1
done
if [ "$ready" != "1" ]; then
	echo "pebble-integration: Pebble did not become ready" >&2
	docker logs "$name" >&2 || true
	exit 1
fi

: >"$work/roots.pem"
for i in 0 1 2; do
	if curl -fsk "https://localhost:${mgmt_port}/roots/${i}" -o "$work/root-${i}.pem" 2>/dev/null; then
		cat "$work/root-${i}.pem" >>"$work/roots.pem"
	fi
done
if [ ! -s "$work/roots.pem" ]; then
	echo "pebble-integration: could not fetch Pebble roots" >&2
	docker logs "$name" >&2 || true
	exit 1
fi

echo "pebble-integration: Pebble ready (directory=https://localhost:${dir_port}/dir, httpPort=${http_port})" >&2
set +e
(
	cd "$repo"
	CERTWARDEN_PEBBLE_DIRECTORY="https://localhost:${dir_port}/dir" \
		CERTWARDEN_PEBBLE_ROOT="$work/roots.pem" \
		CERTWARDEN_PEBBLE_MINICA="$work/minica.pem" \
		CERTWARDEN_PEBBLE_HTTP_PORT="$http_port" \
		CERTWARDEN_PEBBLE_DOMAIN="$domain" \
		CGO_ENABLED=0 "$go" test ./cmd/warden-server -run TestPebbleRealACME -count=1 -v
)
status=$?
set -e
if [ "$status" != "0" ]; then
	echo "pebble-integration: test failed; Pebble log follows" >&2
	docker logs "$name" >&2 || true
fi
exit "$status"
