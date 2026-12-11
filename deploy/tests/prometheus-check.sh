#!/usr/bin/env bash
# Validate the Prometheus alert rules with promtool.
#
# Uses, in order: $PROMTOOL, a promtool already in PATH, or a pinned Prometheus
# release downloaded into a temporary directory. Network access is only needed
# for the last case.
set -euo pipefail

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
rules=${1:-"$repo/deploy/prometheus/certwarden.rules.yaml"}
version=${PROMETHEUS_VERSION:-3.17.0}
version=${version#v}

[ -f "$rules" ] || {
	echo "prometheus-check: rules file not found: $rules" >&2
	exit 1
}

tmp=""
cleanup() {
	if [ -n "$tmp" ]; then
		rm -rf "$tmp"
	fi
}
trap cleanup EXIT

promtool=${PROMTOOL:-}
if [ -z "$promtool" ] && command -v promtool >/dev/null 2>&1; then
	promtool=$(command -v promtool)
fi

if [ -z "$promtool" ]; then
	case "$(uname -s)" in
	Linux) os=linux ;;
	Darwin) os=darwin ;;
	*)
		echo "prometheus-check: unsupported OS $(uname -s); set PROMTOOL explicitly" >&2
		exit 1
		;;
	esac
	case "$(uname -m)" in
	x86_64 | amd64) arch=amd64 ;;
	aarch64 | arm64) arch=arm64 ;;
	*)
		echo "prometheus-check: unsupported architecture $(uname -m); set PROMTOOL explicitly" >&2
		exit 1
		;;
	esac
	tmp=$(mktemp -d)
	url="https://github.com/prometheus/prometheus/releases/download/v${version}/prometheus-${version}.${os}-${arch}.tar.gz"
	echo "prometheus-check: downloading promtool ${version} (${os}/${arch})" >&2
	command -v curl >/dev/null 2>&1 || {
		echo "prometheus-check: curl is required to download promtool" >&2
		exit 1
	}
	curl -fsSL "$url" -o "$tmp/prometheus.tar.gz"
	tar -xzf "$tmp/prometheus.tar.gz" -C "$tmp" --strip-components=1 \
		"prometheus-${version}.${os}-${arch}/promtool"
	promtool="$tmp/promtool"
fi

echo "prometheus-check: $("$promtool" --version | head -n 1)"
"$promtool" check rules "$rules"
echo "prometheus-check: OK"
