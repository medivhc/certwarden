#!/usr/bin/env bash
# P10 clean-environment install smoke test.
#
# Builds a real linux/amd64 release bundle, verifies its checksums, extracts it
# outside the repository, and installs it with a sanitized environment
# (`env -i`) into an isolated CERTWARDEN_ROOT. No repository source, Go
# toolchain, root, systemd, Caddy, DNS, or network access is used after the
# bundle is built.
set -euo pipefail

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
go=${GO:-go}
version=${VERSION:-}
domain=${CLEAN_INSTALL_DOMAIN:-clean.example.com}
tmp=$(mktemp -d)
keep=${CLEAN_INSTALL_KEEP:-0}

say() { printf 'clean-install-smoke: %s\n' "$*" >&2; }
fail() {
	printf 'clean-install-smoke: FAILED: %s\n' "$*" >&2
	exit 1
}

cleanup() {
	local status=$?
	if [ "$status" -eq 0 ] && [ "$keep" = 0 ]; then
		rm -rf "$tmp"
	elif [ "$status" -ne 0 ] || [ "$keep" = 1 ]; then
		printf 'clean-install-smoke: artifacts kept at %s\n' "$tmp" >&2
	fi
}
trap cleanup EXIT

if [ -z "$version" ]; then
	[ -f "$repo/VERSION" ] || fail "missing VERSION"
	version=$(tr -d '[:space:]' <"$repo/VERSION")
fi
[ -n "$version" ] || fail "VERSION is empty"

say "building release bundle for $version"
dist="$tmp/dist"
"$repo/deploy/release.sh" \
	--version "$version" \
	--out "$dist" \
	--targets linux/amd64 \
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

bundle="$dist/certwarden-$version-linux-amd64.tar.gz"
[ -f "$bundle" ] || fail "missing bundle $bundle"
mkdir -p "$tmp/unpack"
tar -xzf "$bundle" -C "$tmp/unpack"
pkg="$tmp/unpack/certwarden-$version-linux-amd64"

[ "$(tr -d '[:space:]' <"$pkg/VERSION")" = "$version" ] || fail "bundle VERSION mismatch"
[ -f "$pkg/CHANGELOG.md" ] || fail "bundle is missing CHANGELOG.md"
[ -f "$pkg/RELEASE-CHECKLIST.md" ] || fail "bundle is missing RELEASE-CHECKLIST.md"
[ -x "$pkg/bin/warden-server" ] || fail "bundle is missing bin/warden-server"
[ -x "$pkg/bin/warden-agent" ] || fail "bundle is missing bin/warden-agent"
[ ! -e "$pkg/.git" ] || fail "bundle unexpectedly contains .git"
[ ! -e "$pkg/deploy/server.yaml" ] || fail "bundle contains rendered server.yaml"
[ ! -e "$pkg/deploy/agent.yaml" ] || fail "bundle contains rendered agent.yaml"
[ ! -e "$pkg/deploy/secrets/master.key" ] || fail "bundle contains a master key"

# Run the extracted bundle with no repository checkout visible, no Go toolchain,
# and a dedicated HOME. This catches accidental source-tree or host-env deps.
stage="$tmp/root"
home="$tmp/home"
mkdir -p "$home"
clean_env=(env -i HOME="$home" PATH="/usr/local/bin:/usr/bin:/bin" TERM=dumb LANG=C)

say "installing from extracted bundle with env -i"
"${clean_env[@]}" CERTWARDEN_ROOT="$stage" "$pkg/deploy/install.sh" install \
	--binary "$pkg/bin/warden-server" --domain "$domain" --no-start
"${clean_env[@]}" CERTWARDEN_ROOT="$stage" "$pkg/deploy/install.sh" doctor

got=$("${clean_env[@]}" "$stage/usr/local/bin/warden-server" version)
[ "$got" = "warden-server $version" ] || fail "installed server reports '$got'"
agent_got=$("${clean_env[@]}" "$pkg/bin/warden-agent" version)
[ "$agent_got" = "warden-agent $version" ] || fail "bundled agent reports '$agent_got'"

"${clean_env[@]}" "$stage/usr/local/bin/warden-server" doctor \
	--data-dir "$stage/var/lib/certwarden" \
	--master-key "$stage/etc/certwarden/master.key" \
	--config "$stage/etc/certwarden/server.yaml"

say "OK — $version installed and passed doctor in a sanitized environment"
