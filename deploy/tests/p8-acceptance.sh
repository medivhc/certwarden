#!/usr/bin/env bash
# P8 release-readiness acceptance test.
#
# Verifies the P8 deliverables end to end without root, systemd, DNS, or public
# ACME access:
#   1. VERSION / CHANGELOG / docs / Makefile contract;
#   2. both binaries report the unified version;
#   3. local-CA lifecycle drill: issue -> store -> renew -> backup -> restore -> verify;
#   4. alert payload and real webhook delivery (local receiver), plus failure path;
#   5. versioned release bundle + SHA256SUMS + MANIFEST + staged install/doctor.
#
# Usage:
#   deploy/tests/p8-acceptance.sh [--keep] [--skip-release]
#
# Environment: GO, VERSION, P8_KEEP.
set -euo pipefail

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
go=${GO:-go}
version=${VERSION:-}
keep=${P8_KEEP:-0}
skip_release=0

say() { printf 'p8-acceptance: %s\n' "$*" >&2; }
log() { printf '  - %s\n' "$*" >&2; }
fail() {
	printf 'p8-acceptance: FAILED: %s\n' "$*" >&2
	exit 1
}

usage() {
	cat <<EOF
usage: ${0##*/} [options]

options:
  --keep          keep the temporary work directory on success
  --skip-release  skip the release bundle/staged-install checks
  -h, --help      show this help

environment:
  GO        Go toolchain (default: go)
  VERSION   override the VERSION file
  P8_KEEP   1 = same as --keep
EOF
}

while [ $# -gt 0 ]; do
	case "$1" in
	--keep) keep=1; shift ;;
	--skip-release) skip_release=1; shift ;;
	-h | --help) usage; exit 0 ;;
	*) fail "unknown option: $1 (try --help)" ;;
	esac
done

if [ -z "$version" ]; then
	[ -f "$repo/VERSION" ] || fail "missing VERSION file"
	version=$(tr -d '[:space:]' <"$repo/VERSION")
fi
[ -n "$version" ] || fail "VERSION is empty"
printf '%s' "$version" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$' ||
	fail "VERSION '$version' is not vMAJOR.MINOR.PATCH"

tmp=$(mktemp -d)
cleanup() {
	local status=$?
	if [ "$keep" = 0 ]; then
		if [ "$status" -eq 0 ]; then
			rm -rf "$tmp"
		else
			printf 'p8-acceptance: failed; keeping work directory %s\n' "$tmp" >&2
		fi
	fi
}
trap cleanup EXIT

say "version=$version work=$tmp"
commit=$(git -C "$repo" rev-parse --short=12 HEAD 2>/dev/null || echo packaged)
log "commit=$commit"

# ---------------------------------------------------------------- 1. contract
say "step 1/5: release metadata contract"
grep -Fq "## [$version]" "$repo/CHANGELOG.md" ||
	fail "CHANGELOG.md has no '## [$version]' section"
grep -Fq '## 7. 端到端上线验收演练（P8 检查单）' "$repo/docs/DEPLOY.md" ||
	fail "docs/DEPLOY.md is missing the P8 acceptance checklist"
for term in 'ACME' '存储' '续期' '告警' 'make p8-acceptance'; do
	grep -Fq "$term" "$repo/docs/DEPLOY.md" ||
		fail "docs/DEPLOY.md checklist is missing '$term'"
done
grep -Fq 'p8-acceptance:' "$repo/Makefile" ||
	fail "Makefile has no p8-acceptance target"
grep -Fq 'cat VERSION' "$repo/Makefile" ||
	fail "Makefile does not read VERSION"
grep -Fq 'CHANGELOG.md' "$repo/deploy/release.sh" ||
	fail "release.sh does not ship CHANGELOG.md"
log "VERSION, CHANGELOG, Makefile, release.sh, and DEPLOY.md agree"

# ------------------------------------------------------------------- 2. build
say "step 2/5: build and unified version output"
mkdir -p "$tmp/bin"
(
	cd "$repo"
	CGO_ENABLED=0 "$go" build -trimpath -ldflags "-s -w -X main.version=$version" \
		-o "$tmp/bin/warden-server" ./cmd/warden-server
	CGO_ENABLED=0 "$go" build -trimpath -ldflags "-s -w -X main.version=$version" \
		-o "$tmp/bin/warden-agent" ./cmd/warden-agent
)
server_version=$("$tmp/bin/warden-server" version)
agent_version=$("$tmp/bin/warden-agent" version)
[ "$server_version" = "warden-server $version" ] ||
	fail "warden-server version = '$server_version', want 'warden-server $version'"
[ "$agent_version" = "warden-agent $version" ] ||
	fail "warden-agent version = '$agent_version', want 'warden-agent $version'"
log "$server_version / $agent_version"

# ------------------------------------------------------- 3. lifecycle drill
say "step 3/5: local-CA issue -> store -> renew -> backup -> restore -> verify"
"$tmp/bin/warden-server" drill \
	--work-dir "$tmp/drill" \
	--domain p8-acceptance.example \
	--json >"$tmp/drill.json"
grep -q '"ok": true' "$tmp/drill.json" || fail "drill report is not ok"
initial=$(sed -n 's/.*"initial_version": \([0-9][0-9]*\).*/\1/p' "$tmp/drill.json" | head -1)
renewed=$(sed -n 's/.*"renewed_version": \([0-9][0-9]*\).*/\1/p' "$tmp/drill.json" | head -1)
[ -n "$initial" ] && [ -n "$renewed" ] || fail "drill report has no version numbers"
[ "$renewed" -eq $((initial + 1)) ] ||
	fail "renewal did not rotate: initial=$initial renewed=$renewed"
[ -z "$(find "$tmp/drill" -name 'privkey.pem' -print -quit)" ] ||
	fail "drill wrote a plaintext privkey.pem"
[ -n "$(find "$tmp/drill" -name 'privkey.pem.enc' -print -quit)" ] ||
	fail "drill wrote no encrypted private key"
backup="$tmp/drill/certwarden-backup.tar.gz"
[ -f "$backup" ] || fail "drill did not create $backup"
"$tmp/bin/warden-server" restore-drill \
	--backup "$backup" \
	--master-key "$tmp/drill/master.key" \
	--json >"$tmp/restore-drill.json"
grep -q '"ok": true' "$tmp/restore-drill.json" || fail "restore-drill report is not ok"
log "rotation v$initial -> v$renewed, encrypted key OK, restore-drill OK"

# --------------------------------------------------------------- 4. alerts
say "step 4/5: alert payload, live delivery, and failure path"
"$tmp/bin/warden-server" alert-test --dry-run --severity critical --days-left 5 \
	--domain p8-acceptance.example >"$tmp/alert.json"
for want in '"schema": ?"certwarden.alert/v1"' '"type": ?"renewal.failed"' '"days_left": ?5'; do
	grep -Eq "$want" "$tmp/alert.json" || fail "alert payload is missing $want"
done
log "dry-run payload schema/type/days_left OK"

"$tmp/bin/warden-server" alert-test --list-scenarios >"$tmp/scenarios.txt"
for scenario in renewal ca-disconnect disk-full clock-skew renewal-storm; do
	grep -q "^$scenario " "$tmp/scenarios.txt" || fail "--list-scenarios is missing $scenario"
	"$tmp/bin/warden-server" alert-test --dry-run --scenario "$scenario" \
		--domain p8-acceptance.example >"$tmp/alert-$scenario.json"
	grep -Eq '"type": ?"renewal.failed"' "$tmp/alert-$scenario.json" ||
		fail "scenario $scenario did not produce renewal.failed"
done
log "fault-scenario presets OK"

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
            fh.write(body)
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
		fail "local alert receiver did not start"
	fi
	port=$(cat "$port_file")
	"$tmp/bin/warden-server" alert-test \
		--url "http://127.0.0.1:$port/hook" \
		--header 'Authorization: Bearer p8-acceptance' \
		--severity critical --days-left 5 --domain p8-acceptance.example
	"$tmp/bin/warden-server" alert-test \
		--url "http://127.0.0.1:$port/hook" \
		--scenario renewal-storm --repeat 5 --concurrency 2 \
		--max-retries 0 --timeout 2s --domain p8-acceptance.example
	kill "$receiver" 2>/dev/null || true
	wait "$receiver" 2>/dev/null || true
	[ -s "$body_file" ] || fail "local receiver got no alert body"
	grep -Eq '"schema": ?"certwarden.alert/v1"' "$body_file" ||
		fail "live alert body has no schema"
	grep -Fq 'p8-acceptance.example' "$body_file" ||
		fail "live alert body has no domain"
	got=$(grep -oE '"schema": ?"certwarden.alert/v1"' "$body_file" | wc -l)
	[ "$got" -ge 6 ] || fail "storm batch delivered $got bodies, want at least 6"
	log "live webhook and storm batch delivered and decoded"
else
	say "python3 not found; using Go alert tests for delivery coverage"
	(cd "$repo" && "$go" test ./cmd/warden-server ./internal/alerts)
fi

if "$tmp/bin/warden-server" alert-test --url http://127.0.0.1:9/hook \
	--max-retries 1 --timeout 1s >/dev/null 2>&1; then
	fail "alert-test unexpectedly succeeded against an unreachable webhook"
fi
log "unreachable webhook returns non-zero"

# ------------------------------------------------------- 5. release bundle
if [ "$skip_release" = 1 ]; then
	say "step 5/5: release bundle skipped (--skip-release)"
else
	say "step 5/5: release bundle, checksums, and staged install"
	dist="$tmp/dist"
	"$repo/deploy/release.sh" \
		--version "$version" \
		--out "$dist" \
		--targets linux/amd64 \
		--skip-tests \
		--no-source \
		--allow-dirty
	"$repo/deploy/verify-release.sh" \
		--dir "$dist" \
		--version "$version" \
		--targets linux/amd64 \
		--allow-dirty
	log "release checksums, manifests, contents, and binary versions verified"
	if command -v sha256sum >/dev/null 2>&1; then
		(cd "$dist" && sha256sum -c SHA256SUMS)
	elif command -v shasum >/dev/null 2>&1; then
		(cd "$dist" && shasum -a 256 -c SHA256SUMS)
	else
		fail "sha256sum or shasum is required"
	fi
	grep -Fq "\"version\": \"$version\"" "$dist/MANIFEST.json" ||
		fail "release MANIFEST.json has the wrong version"

	bundle="$dist/certwarden-$version-linux-amd64.tar.gz"
	[ -f "$bundle" ] || fail "release bundle missing: $bundle"
	mkdir -p "$tmp/unpack"
	tar -xzf "$bundle" -C "$tmp/unpack"
	pkg="$tmp/unpack/certwarden-$version-linux-amd64"
	[ "$(tr -d '[:space:]' <"$pkg/VERSION")" = "$version" ] ||
		fail "bundle VERSION does not match $version"
	[ -f "$pkg/CHANGELOG.md" ] || fail "bundle is missing CHANGELOG.md"
	[ -x "$pkg/bin/warden-server" ] || fail "bundle is missing bin/warden-server"
	[ -x "$pkg/bin/warden-agent" ] || fail "bundle is missing bin/warden-agent"
	[ "$("$pkg/bin/warden-server" version)" = "warden-server $version" ] ||
		fail "bundle warden-server reports the wrong version"
	[ "$("$pkg/bin/warden-agent" version)" = "warden-agent $version" ] ||
		fail "bundle warden-agent reports the wrong version"

	root="$tmp/root"
	CERTWARDEN_ROOT="$root" "$pkg/deploy/install.sh" install \
		--binary "$pkg/bin/warden-server" \
		--domain p8.example.com \
		--no-start
	CERTWARDEN_ROOT="$root" "$pkg/deploy/install.sh" doctor
	log "bundle checksum, contents, versions, staged install, and doctor OK"
fi

say "OK — version $version passed P8 acceptance"
