#!/usr/bin/env sh
# Install warden-agent into Termux from a source checkout or a prebuilt binary.
#
#   ./deploy/termux/install-agent.sh                 # build android/arm64 locally
#   ./deploy/termux/install-agent.sh /path/to/agent  # install an existing binary
#
# See docs/PLATFORMS.md §4.
set -eu

repo=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
prefix=${PREFIX:-"$HOME/.certwarden"}
binary=${1:-}

if [ -z "$binary" ]; then
	command -v go >/dev/null 2>&1 || {
		echo "install-agent: go not found; pass a prebuilt warden-agent path" >&2
		exit 1
	}
	binary=$(mktemp "${TMPDIR:-/tmp}/warden-agent.XXXXXX")
	trap 'rm -f "$binary"' EXIT
	echo "install-agent: building android/arm64 agent" >&2
	(
		cd "$repo"
		CGO_ENABLED=0 GOOS=android GOARCH=arm64 go build -trimpath -o "$binary" ./cmd/warden-agent
	)
fi

[ -f "$binary" ] || {
	echo "install-agent: binary not found: $binary" >&2
	exit 1
}

config="$prefix/etc/certwarden/agent.yaml"
mkdir -p "$prefix/bin" "$prefix/etc/certwarden" "$prefix/var/lib/certwarden-agent"
install -m 0755 "$binary" "$prefix/bin/warden-agent"

if [ ! -f "$config" ]; then
	install -m 0644 "$repo/deploy/termux/agent.example.yaml" "$config"
	echo "install-agent: wrote example config $config; edit server_url before enrolling" >&2
fi

echo "install-agent: installed $prefix/bin/warden-agent" >&2
echo "next: warden-agent enroll --config $config --token <token>" >&2
echo "      warden-agent doctor --config $config" >&2
