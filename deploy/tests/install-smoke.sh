#!/usr/bin/env bash
# End-to-end smoke test for deploy/install.sh using CERTWARDEN_ROOT staging.
# No root, systemd, Caddy, or network access is required.
set -euo pipefail

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
go=${GO:-go}
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

bin=$tmp/bin
mkdir -p "$bin"
echo "building test binaries"
CGO_ENABLED=0 "$go" build -trimpath -ldflags "-s -w -X main.version=v1" -o "$bin/warden-server" "$repo/cmd/warden-server"
CGO_ENABLED=0 "$go" build -trimpath -ldflags "-s -w -X main.version=v2" -o "$bin/warden-server-v2" "$repo/cmd/warden-server"

stage=$tmp/root
run() { CERTWARDEN_ROOT=$stage "$repo/deploy/install.sh" "$@"; }

echo "== install (staging) =="
run install --binary "$bin/warden-server" --domain test.example.com --no-start

test -f "$stage/etc/systemd/system/certwarden-server.service"
test -f "$stage/etc/caddy/certwarden.caddy"
grep -Fq "import /etc/caddy/certwarden.caddy" "$stage/etc/caddy/Caddyfile"
test "$(cat "$stage/etc/certwarden/master.key" | wc -c)" -gt 0

echo "== doctor =="
run doctor

echo "== upgrade =="
run upgrade --binary "$bin/warden-server-v2"
test "$("$stage/usr/local/bin/warden-server" version | awk '{print $2}')" = "v2"

echo "== rollback =="
run rollback
test "$("$stage/usr/local/bin/warden-server" version | awk '{print $2}')" = "v1"

echo "== failed upgrade auto-rolls back =="
cat >"$tmp/broken-server" <<'EOF'
#!/bin/sh
if [ "${1:-}" = version ]; then
  echo "warden-server broken"
  exit 0
fi
echo "simulated verify failure" >&2
exit 1
EOF
chmod +x "$tmp/broken-server"
if run upgrade --binary "$tmp/broken-server"; then
  echo "upgrade unexpectedly succeeded" >&2
  exit 1
fi
test "$("$stage/usr/local/bin/warden-server" version | awk '{print $2}')" = "v1"

echo "== dry-run does not write =="
dry=$tmp/dry
CERTWARDEN_ROOT=$dry "$repo/deploy/install.sh" install \
  --binary "$bin/warden-server" --domain test.example.com --no-start --dry-run >/dev/null 2>&1
test ! -e "$dry/etc/certwarden/master.key"

echo "install.sh smoke test: OK"
