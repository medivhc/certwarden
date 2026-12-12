#!/usr/bin/env bash
# Exercise the shipped post-install acceptance script against a real bundle.
#
#   build bundle -> verify checksums -> extract -> install into isolated root
#   -> deploy/post-install-acceptance.sh (issue -> renew -> backup -> restore -> verify)
#
# The report is written under dist/post-install-<UTC>/ so CI can upload it.
set -euo pipefail

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
go=${GO:-go}
version=${VERSION:-}
domain=${POST_INSTALL_DOMAIN:-post-install.certwarden.internal}
tmp=$(mktemp -d)
keep=${POST_INSTALL_KEEP:-0}

say() { printf 'post-install-smoke: %s\n' "$*" >&2; }
fail() {
	printf 'post-install-smoke: FAILED: %s\n' "$*" >&2
	exit 1
}

cleanup() {
	local status=$?
	if [ "$status" -eq 0 ] && [ "$keep" = 0 ]; then
		rm -rf "$tmp"
	elif [ "$status" -ne 0 ] || [ "$keep" = 1 ]; then
		printf 'post-install-smoke: artifacts kept at %s\n' "$tmp" >&2
	fi
}
trap cleanup EXIT

if [ -z "$version" ]; then
	[ -f "$repo/VERSION" ] || fail "missing VERSION"
	version=$(tr -d '[:space:]' <"$repo/VERSION")
fi
[ -n "$version" ] || fail "VERSION is empty"

target="$("$go" env GOOS)/$("$go" env GOARCH)"
case "$target" in
linux/amd64 | linux/arm64 | darwin/amd64 | darwin/arm64) ;;
*) fail "unsupported host target $target" ;;
esac

say "building $version for $target"
dist="$tmp/dist"
"$repo/deploy/release.sh" \
	--version "$version" \
	--out "$dist" \
	--targets "$target" \
	--skip-tests \
	--no-source \
	--allow-dirty

if command -v sha256sum >/dev/null 2>&1; then
	(cd "$dist" && sha256sum -c SHA256SUMS)
elif command -v shasum >/dev/null 2>&1; then
	(cd "$dist" && shasum -a 256 -c SHA256SUMS)
else
	fail "sha256sum or shasum is required"
fi

bundle="$dist/certwarden-$version-${target%/*}-${target#*/}.tar.gz"
[ -f "$bundle" ] || fail "missing bundle $bundle"
mkdir -p "$tmp/unpack"
tar -xzf "$bundle" -C "$tmp/unpack"
pkg="$tmp/unpack/certwarden-$version-${target%/*}-${target#*/}"

[ "$(tr -d '[:space:]' <"$pkg/VERSION")" = "$version" ] || fail "bundle VERSION mismatch"
[ -x "$pkg/deploy/post-install-acceptance.sh" ] || fail "bundle is missing deploy/post-install-acceptance.sh"

stage="$tmp/root"
say "installing into $stage"
CERTWARDEN_ROOT="$stage" "$pkg/deploy/install.sh" install \
	--binary "$pkg/bin/warden-server" --domain "$domain" --no-start
CERTWARDEN_ROOT="$stage" "$pkg/deploy/install.sh" doctor

stamp=$(date -u +%Y%m%dT%H%M%SZ)
report="$repo/dist/post-install-$stamp"
mkdir -p "$report"

say "running shipped post-install acceptance"
"$pkg/deploy/post-install-acceptance.sh" \
	--binary "$stage/usr/local/bin/warden-server" \
	--install-root "$stage" \
	--expected-version "$version" \
	--work-dir "$tmp/acceptance-work" \
	--report-dir "$report" \
	--domain "$domain"

[ -f "$report/post-install-report.json" ] || fail "missing JSON report"
[ -f "$report/post-install-report.md" ] || fail "missing Markdown report"
grep -q '"ok": true' "$report/post-install-report.json" || fail "report is not ok"

say "OK — $version post-install acceptance passed"
say "report: $report/post-install-report.md"
