#!/usr/bin/env bash
# Verify a certwarden release output directory before publishing it.
#
# This is the companion to deploy/release.sh and deploy/pre-release-check.sh.
# It validates the checksums, top-level and per-bundle MANIFEST.json files,
# bundle contents, executable bits, binary versions on the host platform, and
# the absence of rendered configs/secrets. It never needs root, network, or a
# production data directory.
#
# Usage:
#   deploy/verify-release.sh [--dir DIST] [--version V]
#                            [--targets "linux/amd64 linux/arm64"]
#                            [--require-source] [--allow-dirty]
#                            [--skip-binaries] [--json] [--keep]
#
# Exit status is non-zero when any check fails.
set -euo pipefail

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
version=${VERSION:-}
dir=${RELEASE_OUT:-dist}
targets_expect=""
require_source=0
allow_dirty=0
skip_binaries=0
json_stdout=0
keep=0

say() { printf 'verify-release: %s\n' "$*" >&2; }
detail() { printf '  - %s\n' "$*" >&2; }

usage() {
	cat <<EOF
usage: ${0##*/} [options]

options:
  --dir DIR          release output directory (default: dist)
  --version V        expected version (default: repository VERSION file)
  --targets LIST     exact required GOOS/GOARCH bundles, space-separated
                     e.g. "linux/amd64 linux/arm64"
  --require-source   require the source archive
  --allow-dirty      allow MANIFEST "dirty": true (local verification only)
  --skip-binaries    do not execute host-matching binaries
  --json             print a single JSON report to stdout
  --keep             keep the extraction directory
  -h, --help         show this help

environment:
  VERSION, RELEASE_OUT, TMPDIR

checks:
  SHA256SUMS, top-level and per-bundle MANIFEST.json, archive safety,
  VERSION/CHANGELOG, required assets, executable bits, binary versions on the
  host platform, and rendered configs/secrets.

notes:
  The CHANGELOG heading is required only when --version matches the repository
  VERSION file (temporary CI versions such as ci-<sha> are exempt, matching
  deploy/release.sh). Foreign-architecture binaries are inspected but not run.
EOF
}

while [ $# -gt 0 ]; do
	case "$1" in
	--dir) dir=${2:?}; shift 2 ;;
	--version) version=${2:?}; shift 2 ;;
	--targets) targets_expect=${2:?}; shift 2 ;;
	--require-source) require_source=1; shift ;;
	--allow-dirty) allow_dirty=1; shift ;;
	--skip-binaries) skip_binaries=1; shift ;;
	--json) json_stdout=1; shift ;;
	--keep) keep=1; shift ;;
	-h | --help) usage; exit 0 ;;
	*) say "unknown option: $1 (try --help)"; exit 2 ;;
	esac
done

case "$dir" in
/*) ;;
*) dir="$repo/$dir" ;;
esac
if [ -d "$dir" ]; then
	dist=$(cd "$dir" && pwd)
else
	dist=$dir
fi

file_version=""
if [ -f "$repo/VERSION" ]; then
	file_version=$(tr -d '[:space:]' <"$repo/VERSION")
fi
if [ -z "$version" ]; then
	version=$file_version
fi
if [ -z "$version" ]; then
	say "error: no --version and no VERSION file; cannot verify artifacts"
	exit 2
fi
if [[ ! "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$ ]]; then
	say "error: version '$version' is not vMAJOR.MINOR.PATCH"
	exit 2
fi

require_changelog=0
if [ -n "$file_version" ] && [ "$version" = "$file_version" ]; then
	require_changelog=1
fi

if [ -n "$targets_expect" ]; then
	for target in $targets_expect; do
		if [[ ! "$target" =~ ^(linux|darwin|windows|android)/(amd64|arm64)$ ]]; then
			say "error: invalid --targets entry '$target' (want GOOS/GOARCH)"
			exit 2
		fi
	done
fi

workdir=$(mktemp -d "${TMPDIR:-/tmp}/certwarden-release-verify.XXXXXX")
cleanup() {
	local status=$?
	if [ "$status" -eq 0 ] && [ "$keep" = 0 ]; then
		rm -rf "$workdir"
	else
		printf 'verify-release: work directory kept: %s\n' "$workdir" >&2
	fi
}
trap cleanup EXIT

check_names=()
check_statuses=()
check_details=()
failures=0
warnings=0

record() {
	local name=$1 status=$2 text=$3
	check_names+=("$name")
	check_statuses+=("$status")
	check_details+=("$text")
	case "$status" in
	pass) printf '[PASS] %s: %s\n' "$name" "$text" >&2 ;;
	warn)
		printf '[WARN] %s: %s\n' "$name" "$text" >&2
		warnings=$((warnings + 1))
		;;
	skip) printf '[SKIP] %s: %s\n' "$name" "$text" >&2 ;;
	fail) printf '[FAIL] %s: %s\n' "$name" "$text" >&2 ;;
	esac
}

pass() { record "$1" pass "$2"; }
warn() { record "$1" warn "$2"; }
skip() { record "$1" skip "$2"; }
fail() {
	record "$1" fail "$2"
	failures=$((failures + 1))
}

run_check() {
	local name=$1
	shift
	local log="$workdir/${name//[^A-Za-z0-9_.-]/_}.log"
	if "$@" >"$log" 2>&1; then
		pass "$name" "ok"
	else
		fail "$name" "failed; log: $log"
		tail -n 40 "$log" >&2 || true
	fi
}

json_escape() {
	printf '%s' "$1" | sed 's/\\/\\\\/g; s/"/\\"/g; s/	/\\t/g'
}

# --- small helpers ---------------------------------------------------------

hash_file() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | awk '{print $1}'
	elif command -v shasum >/dev/null 2>&1; then
		shasum -a 256 "$1" | awk '{print $1}'
	else
		echo "sha256sum or shasum is required" >&2
		return 1
	fi
}

json_string() {
	local file=$1 key=$2
	sed -n "s/^[[:space:]]*\"$key\":[[:space:]]*\"\([^\"]*\)\".*/\1/p" "$file" | head -n 1
}

json_bool() {
	local file=$1 key=$2
	sed -n "s/^[[:space:]]*\"$key\":[[:space:]]*\(true\|false\).*/\1/p" "$file" | head -n 1
}

# release.sh writes one artifact object per line in this exact shape.
json_artifacts() {
	sed -n 's/^[[:space:]]*{"name": "\([^"]*\)", "sha256": "\([^"]*\)", "bytes": \([0-9][0-9]*\)}.*/\1 \2 \3/p' "$1"
}

host_os=unknown
host_arch=unknown
case "$(uname -s 2>/dev/null || true)" in
Linux) host_os=linux ;;
Darwin) host_os=darwin ;;
esac
case "$(uname -m 2>/dev/null || true)" in
x86_64 | amd64) host_arch=amd64 ;;
aarch64 | arm64) host_arch=arm64 ;;
esac

actual_archives() {
	local file=$1
	: >"$file"
	local f
	for f in "$dist"/certwarden-*.tar.gz; do
		[ -e "$f" ] || continue
		basename "$f" >>"$file"
	done
	sort -o "$file" "$file"
}

# --- checks ----------------------------------------------------------------

check_checksums() {
	local sums="$dist/SHA256SUMS"
	local listed="$workdir/checksums.listed"
	local actual="$workdir/checksums.actual"
	local line hash name rest got errors=0
	: >"$listed"

	while IFS= read -r line || [ -n "$line" ]; do
		[ -n "$line" ] || continue
		read -r hash name rest <<<"$line"
		if [ -n "${rest:-}" ]; then
			printf 'unsupported checksum line (spaces in name?): %s\n' "$line"
			errors=$((errors + 1))
			continue
		fi
		if [ ${#hash} -ne 64 ] || [[ "$hash" == *[!0-9a-fA-F]* ]]; then
			printf 'bad sha256 for %s: %s\n' "$name" "$hash"
			errors=$((errors + 1))
			continue
		fi
		case "$name" in
		*.tar.gz) ;;
		*)
			printf 'unexpected checksum entry: %s\n' "$name"
			errors=$((errors + 1))
			continue
			;;
		esac
		case "$name" in
		*/* | .* | ..*)
			printf 'unsafe checksum path: %s\n' "$name"
			errors=$((errors + 1))
			continue
			;;
		esac
		if [ ! -f "$dist/$name" ]; then
			printf 'checksum entry has no file: %s\n' "$name"
			errors=$((errors + 1))
			continue
		fi
		got=$(hash_file "$dist/$name") || {
			errors=$((errors + 1))
			continue
		}
		if [ "$got" != "$hash" ]; then
			printf 'checksum mismatch: %s\n' "$name"
			errors=$((errors + 1))
		fi
		printf '%s\n' "$name" >>"$listed"
	done <"$sums"

	local dup
	dup=$(sort "$listed" | uniq -d)
	if [ -n "$dup" ]; then
		printf 'duplicate checksum entries: %s\n' "$dup"
		errors=$((errors + 1))
	fi

	actual_archives "$actual"
	local missing extra
	missing=$(comm -23 "$actual" <(sort "$listed"))
	extra=$(comm -13 "$actual" <(sort "$listed"))
	if [ -n "$missing" ]; then
		printf 'archives missing from SHA256SUMS: %s\n' "$missing"
		errors=$((errors + 1))
	fi
	if [ -n "$extra" ]; then
		printf 'SHA256SUMS entries without an archive: %s\n' "$extra"
		errors=$((errors + 1))
	fi

	[ "$errors" -eq 0 ] || return 1
	printf 'verified %s checksum entries\n' "$(wc -l <"$listed" | tr -d ' ')"
}

check_manifest() {
	local manifest="$dist/MANIFEST.json"
	local errors=0
	local product version_field commit_field built_at go_version dirty_field

	product=$(json_string "$manifest" product)
	version_field=$(json_string "$manifest" version)
	commit_field=$(json_string "$manifest" commit)
	built_at=$(json_string "$manifest" built_at)
	go_version=$(json_string "$manifest" go_version)
	dirty_field=$(json_bool "$manifest" dirty)

	[ "$product" = "certwarden" ] || {
		printf 'product = %s, want certwarden\n' "$product"
		errors=$((errors + 1))
	}
	[ "$version_field" = "$version" ] || {
		printf 'version = %s, want %s\n' "$version_field" "$version"
		errors=$((errors + 1))
	}
	[ -n "$commit_field" ] || {
		printf 'commit is empty\n'
		errors=$((errors + 1))
	}
	[ -n "$built_at" ] || {
		printf 'built_at is empty\n'
		errors=$((errors + 1))
	}
	case "$go_version" in
	go*) ;;
	*)
		printf 'go_version = %s, want a go version\n' "$go_version"
		errors=$((errors + 1))
		;;
	esac
	if [ "$dirty_field" != "false" ] && [ "$dirty_field" != "true" ]; then
		printf 'dirty is not a JSON boolean\n'
		errors=$((errors + 1))
	elif [ "$dirty_field" = "true" ] && [ "$allow_dirty" = 0 ]; then
		printf 'MANIFEST dirty=true; rebuild from a clean tree or pass --allow-dirty for local checks\n'
		errors=$((errors + 1))
	fi
	if [ -n "$head_commit" ] && [ -n "$commit_field" ]; then
		case "$commit_field" in
		"$head_commit"*) ;;
		*)
			printf 'manifest commit %s does not match HEAD %s\n' "$commit_field" "$head_commit"
			errors=$((errors + 1))
			;;
		esac
	fi

	if command -v python3 >/dev/null 2>&1; then
		python3 -m json.tool "$manifest" >/dev/null || {
			printf 'MANIFEST.json is not valid JSON\n'
			errors=$((errors + 1))
		}
	fi

	local artifacts="$workdir/manifest.artifacts"
	json_artifacts "$manifest" >"$artifacts"
	if [ ! -s "$artifacts" ]; then
		printf 'MANIFEST.json has no artifacts\n'
		errors=$((errors + 1))
	fi

	local name sha bytes got size
	while read -r name sha bytes; do
		[ -n "$name" ] || continue
		if [ ! -f "$dist/$name" ]; then
			printf 'manifest artifact has no file: %s\n' "$name"
			errors=$((errors + 1))
			continue
		fi
		got=$(hash_file "$dist/$name") || {
			errors=$((errors + 1))
			continue
		}
		[ "$got" = "$sha" ] || {
			printf 'manifest sha256 mismatch: %s\n' "$name"
			errors=$((errors + 1))
		}
		size=$(wc -c <"$dist/$name" | tr -d ' ')
		[ "$size" = "$bytes" ] || {
			printf 'manifest size mismatch: %s (%s != %s)\n' "$name" "$size" "$bytes"
			errors=$((errors + 1))
		}
	done <"$artifacts"

	local actual="$workdir/manifest.actual"
	actual_archives "$actual"
	local manifest_names="$workdir/manifest.names"
	awk '{print $1}' "$artifacts" | sort -u >"$manifest_names"
	local missing extra
	missing=$(comm -23 "$actual" "$manifest_names")
	extra=$(comm -13 "$actual" "$manifest_names")
	if [ -n "$missing" ]; then
		printf 'archives missing from MANIFEST.json: %s\n' "$missing"
		errors=$((errors + 1))
	fi
	if [ -n "$extra" ]; then
		printf 'MANIFEST.json entries without an archive: %s\n' "$extra"
		errors=$((errors + 1))
	fi

	manifest_commit=$commit_field
	manifest_dirty=$dirty_field

	[ "$errors" -eq 0 ] || return 1
	printf 'version=%s commit=%s artifacts=%s\n' "$version_field" "$commit_field" "$(wc -l <"$artifacts" | tr -d ' ')"
}

check_targets() {
	local derived="$workdir/targets.derived"
	local f base rest os arch
	: >"$derived"
	for f in "$dist"/certwarden-*.tar.gz; do
		[ -e "$f" ] || continue
		base=$(basename "$f")
		case "$base" in
		"certwarden-$version-source.tar.gz") continue ;;
		certwarden-"$version"-*.tar.gz) ;;
		*)
			printf 'archive does not match version %s: %s\n' "$version" "$base"
			return 1
			;;
		esac
		rest=${base#"certwarden-$version-"}
		rest=${rest%.tar.gz}
		os=${rest%%-*}
		arch=${rest##*-}
		case "$os" in
		linux | darwin | windows | android) ;;
		*)
			printf 'unsupported OS in archive name: %s\n' "$base"
			return 1
			;;
		esac
		case "$arch" in
		amd64 | arm64) ;;
		*)
			printf 'unsupported architecture in archive name: %s\n' "$base"
			return 1
			;;
		esac
		printf '%s/%s\n' "$os" "$arch" >>"$derived"
	done
	sort -u -o "$derived" "$derived"

	if [ ! -s "$derived" ]; then
		printf 'no binary bundles found in %s\n' "$dist"
		return 1
	fi

	if [ -n "$targets_expect" ]; then
		local expected="$workdir/targets.expected" target
		: >"$expected"
		for target in $targets_expect; do
			printf '%s\n' "$target" >>"$expected"
		done
		sort -u -o "$expected" "$expected"
		local missing extra
		missing=$(comm -23 "$expected" "$derived")
		extra=$(comm -13 "$expected" "$derived")
		if [ -n "$missing" ]; then
			printf 'missing required bundles: %s\n' "$missing"
			return 1
		fi
		if [ -n "$extra" ]; then
			printf 'unexpected bundles: %s\n' "$extra"
			return 1
		fi
	fi

	printf 'bundles: %s\n' "$(paste -sd, "$derived")"
}

check_bundle() {
	local archive=$1
	local base pkgname rest os arch errors=0
	base=$(basename "$archive")
	rest=${base#"certwarden-$version-"}
	rest=${rest%.tar.gz}
	os=${rest%%-*}
	arch=${rest##*-}
	pkgname="certwarden-$version-$os-$arch"

	local listing="$workdir/listing.$base"
	if ! tar -tzf "$archive" >"$listing"; then
		printf 'cannot list archive: %s\n' "$base"
		return 1
	fi
	if grep -Eq '(^/|(^|/)\.\.(/|$))' "$listing"; then
		printf 'unsafe archive entry (absolute or ..) in %s\n' "$base"
		errors=$((errors + 1))
	fi
	local tops top
	tops=$(sed -E 's#^\./##; s#/.*##' "$listing" | sed '/^$/d' | sort -u)
	if [ "$(printf '%s\n' "$tops" | grep -c .)" -ne 1 ]; then
		printf 'archive must contain exactly one top-level directory: %s\n' "$base"
		return 1
	fi
	top=$(printf '%s\n' "$tops" | head -n 1)
	if [ "$top" != "$pkgname" ]; then
		printf 'top-level directory = %s, want %s\n' "$top" "$pkgname"
		errors=$((errors + 1))
	fi

	local xdir="$workdir/unpack/$base"
	mkdir -p "$xdir"
	if ! tar -xzf "$archive" -C "$xdir"; then
		printf 'cannot extract archive: %s\n' "$base"
		return 1
	fi
	local pkg="$xdir/$top"
	if [ ! -d "$pkg" ]; then
		printf 'extracted package directory missing: %s\n' "$pkg"
		return 1
	fi

	local required=(
		VERSION
		README.md
		CHANGELOG.md
		RELEASE-CHECKLIST.md
		go.mod
		go.sum
		MANIFEST.json
		deploy/install.sh
		deploy/release.sh
		deploy/pre-release-check.sh
		deploy/verify-release.sh
		docs/RELEASE.md
		docs/RUNBOOK.md
		docs/openapi.yaml
	)
	local file
	for file in "${required[@]}"; do
		[ -f "$pkg/$file" ] || {
			printf 'bundle missing %s\n' "$file"
			errors=$((errors + 1))
		}
	done

	if [ -f "$pkg/VERSION" ]; then
		local got_version
		got_version=$(tr -d '[:space:]' <"$pkg/VERSION")
		[ "$got_version" = "$version" ] || {
			printf 'bundle VERSION = %s, want %s\n' "$got_version" "$version"
			errors=$((errors + 1))
		}
	fi
	# docs/openapi.yaml ships with the bundle; its info.version is the product
	# release version, so a stale contract cannot be published silently.
	if [ "$require_changelog" = 1 ] && [ -f "$pkg/docs/openapi.yaml" ]; then
		local got_openapi
		got_openapi=$(sed -n 's/^  version:[[:space:]]*//p' "$pkg/docs/openapi.yaml" | head -n 1 | tr -d '"' | tr -d "'" | tr -d '[:space:]')
		[ "$got_openapi" = "$version" ] || {
			printf 'bundle docs/openapi.yaml info.version = %s, want %s\n' "$got_openapi" "$version"
			errors=$((errors + 1))
		}
	fi
	if [ "$require_changelog" = 1 ] && [ -f "$pkg/CHANGELOG.md" ]; then
		grep -Fq "## [$version]" "$pkg/CHANGELOG.md" || {
			printf 'bundle CHANGELOG has no %s section\n' "$version"
			errors=$((errors + 1))
		}
	fi

	local pm="$pkg/MANIFEST.json"
	if [ -f "$pm" ]; then
		[ "$(json_string "$pm" product)" = "certwarden" ] || {
			printf 'bundle MANIFEST product mismatch\n'
			errors=$((errors + 1))
		}
		[ "$(json_string "$pm" version)" = "$version" ] || {
			printf 'bundle MANIFEST version mismatch\n'
			errors=$((errors + 1))
		}
		[ "$(json_string "$pm" target)" = "$os/$arch" ] || {
			printf 'bundle MANIFEST target = %s, want %s/%s\n' "$(json_string "$pm" target)" "$os" "$arch"
			errors=$((errors + 1))
		}
		if [ -n "${manifest_commit:-}" ] && [ "$(json_string "$pm" commit)" != "$manifest_commit" ]; then
			printf 'bundle MANIFEST commit differs from top-level MANIFEST\n'
			errors=$((errors + 1))
		fi
		if [ -n "${manifest_dirty:-}" ] && [ "$(json_bool "$pm" dirty)" != "$manifest_dirty" ]; then
			printf 'bundle MANIFEST dirty differs from top-level MANIFEST\n'
			errors=$((errors + 1))
		fi
		if command -v python3 >/dev/null 2>&1; then
			python3 -m json.tool "$pm" >/dev/null || {
				printf 'bundle MANIFEST.json is not valid JSON\n'
				errors=$((errors + 1))
			}
		fi
	fi

	local server="$pkg/bin/warden-server"
	local agent="$pkg/bin/warden-agent"
	[ "$os" = "windows" ] && agent="$pkg/bin/warden-agent.exe"
	case "$os" in
	linux | darwin)
		if [ ! -x "$server" ]; then
			printf 'bundle missing executable bin/warden-server\n'
			errors=$((errors + 1))
		fi
		;;
	*)
		if [ -e "$server" ]; then
			printf 'bundle unexpectedly contains bin/warden-server for %s\n' "$os"
			errors=$((errors + 1))
		fi
		;;
	esac
	if [ "$os" = "windows" ]; then
		[ -f "$agent" ] || {
			printf 'bundle missing bin/warden-agent.exe\n'
			errors=$((errors + 1))
		}
	else
		[ -x "$agent" ] || {
			printf 'bundle missing executable bin/warden-agent\n'
			errors=$((errors + 1))
		}
	fi

	local script
	for script in "$pkg"/deploy/*.sh; do
		[ -e "$script" ] || continue
		[ -x "$script" ] || {
			printf 'bundle script is not executable: %s\n' "${script#"$pkg"/}"
			errors=$((errors + 1))
		}
	done

	local forbidden
	for forbidden in .git deploy/server.yaml deploy/agent.yaml deploy/agent-output; do
		[ ! -e "$pkg/$forbidden" ] || {
			printf 'bundle contains forbidden path: %s\n' "$forbidden"
			errors=$((errors + 1))
		}
	done
	if [ -d "$pkg/deploy/secrets" ]; then
		local leaked
		leaked=$(find "$pkg/deploy/secrets" -mindepth 1 -maxdepth 1 ! -name README.md -print -quit)
		[ -z "$leaked" ] || {
			printf 'bundle contains secret material: %s\n' "${leaked#"$pkg"/}"
			errors=$((errors + 1))
		}
	else
		printf 'bundle missing deploy/secrets/README.md\n'
		errors=$((errors + 1))
	fi

	if [ "$skip_binaries" = 0 ] && [ "$host_os" = "$os" ] && [ "$host_arch" = "$arch" ]; then
		local got
		if ! got=$("$server" version 2>&1); then
			printf 'cannot run bin/warden-server version\n'
			errors=$((errors + 1))
		elif [ "$got" != "warden-server $version" ]; then
			printf 'bin/warden-server version = %s, want warden-server %s\n' "$got" "$version"
			errors=$((errors + 1))
		fi
		if ! got=$("$agent" version 2>&1); then
			printf 'cannot run bin/warden-agent version\n'
			errors=$((errors + 1))
		elif [ "$got" != "warden-agent $version" ]; then
			printf 'bin/warden-agent version = %s, want warden-agent %s\n' "$got" "$version"
			errors=$((errors + 1))
		fi
	fi

	[ "$errors" -eq 0 ] || return 1
	printf '%s contents and metadata ok\n' "$pkgname"
}

check_source() {
	local archive="$dist/certwarden-$version-source.tar.gz"
	local base errors=0
	base=$(basename "$archive")
	if [ ! -f "$archive" ]; then
		printf 'missing source archive: %s\n' "$base"
		return 1
	fi

	local listing="$workdir/listing.$base"
	if ! tar -tzf "$archive" >"$listing"; then
		printf 'cannot list source archive: %s\n' "$base"
		return 1
	fi
	if grep -Eq '(^/|(^|/)\.\.(/|$))' "$listing"; then
		printf 'unsafe source archive entry (absolute or ..)\n'
		errors=$((errors + 1))
	fi
	local tops top
	tops=$(sed -E 's#^\./##; s#/.*##' "$listing" | sed '/^$/d' | sort -u)
	if [ "$(printf '%s\n' "$tops" | grep -c .)" -ne 1 ]; then
		printf 'source archive must contain exactly one top-level directory\n'
		return 1
	fi
	top=$(printf '%s\n' "$tops" | head -n 1)
	if [ "$top" != "certwarden-$version-source" ]; then
		printf 'source top-level directory = %s, want certwarden-%s-source\n' "$top" "$version"
		errors=$((errors + 1))
	fi

	local xdir="$workdir/source"
	mkdir -p "$xdir"
	if ! tar -xzf "$archive" -C "$xdir"; then
		printf 'cannot extract source archive\n'
		return 1
	fi
	local pkg="$xdir/$top"
	local required=(
		VERSION
		CHANGELOG.md
		go.mod
		deploy/release.sh
		deploy/verify-release.sh
		cmd/warden-server
		cmd/warden-agent
	)
	local file
	for file in "${required[@]}"; do
		[ -e "$pkg/$file" ] || {
			printf 'source archive missing %s\n' "$file"
			errors=$((errors + 1))
		}
	done

	if [ -f "$pkg/VERSION" ]; then
		local got_version
		got_version=$(tr -d '[:space:]' <"$pkg/VERSION")
		[ "$got_version" = "$version" ] || {
			printf 'source VERSION = %s, want %s\n' "$got_version" "$version"
			errors=$((errors + 1))
		}
	fi
	if [ "$require_changelog" = 1 ] && [ -f "$pkg/docs/openapi.yaml" ]; then
		local got_openapi
		got_openapi=$(sed -n 's/^  version:[[:space:]]*//p' "$pkg/docs/openapi.yaml" | head -n 1 | tr -d '"' | tr -d "'" | tr -d '[:space:]')
		[ "$got_openapi" = "$version" ] || {
			printf 'source docs/openapi.yaml info.version = %s, want %s\n' "$got_openapi" "$version"
			errors=$((errors + 1))
		}
	fi
	if [ "$require_changelog" = 1 ] && [ -f "$pkg/CHANGELOG.md" ]; then
		grep -Fq "## [$version]" "$pkg/CHANGELOG.md" || {
			printf 'source CHANGELOG has no %s section\n' "$version"
			errors=$((errors + 1))
		}
	fi

	[ "$errors" -eq 0 ] || return 1
	printf 'source archive ok\n'
}

# --- run -------------------------------------------------------------------

head_commit=$(git -C "$repo" rev-parse --short=12 HEAD 2>/dev/null || true)
manifest_commit=""
manifest_dirty=""

if [ ! -d "$dist" ]; then
	fail "dist" "release directory not found: $dist"
else
	pass "dist" "$dist"

	if [ ! -f "$dist/SHA256SUMS" ]; then
		fail "checksums" "missing $dist/SHA256SUMS"
	else
		run_check "checksums" check_checksums
	fi

	if [ ! -f "$dist/MANIFEST.json" ]; then
		fail "manifest" "missing $dist/MANIFEST.json"
	else
		if [ -n "$head_commit" ]; then
			pass "commit" "HEAD $head_commit"
		else
			skip "commit" "not a git checkout; manifest commit not cross-checked"
		fi
		run_check "manifest" check_manifest
		run_check "targets" check_targets

		for archive in "$dist"/certwarden-*.tar.gz; do
			[ -e "$archive" ] || continue
			base=$(basename "$archive")
			case "$base" in
			"certwarden-$version-source.tar.gz") continue ;;
			certwarden-"$version"-*.tar.gz)
				rest=${base#"certwarden-$version-"}
				rest=${rest%.tar.gz}
				run_check "bundle-${rest}" check_bundle "$archive"
				;;
			*)
				# check_targets reports version/name mismatches; do not try to
				# extract an archive that does not belong to this release.
				;;
			esac
		done

		source_archive="$dist/certwarden-$version-source.tar.gz"
		if [ -f "$source_archive" ]; then
			run_check "source" check_source
		elif [ "$require_source" = 1 ]; then
			fail "source" "missing $source_archive (required by --require-source)"
		else
			skip "source" "source archive not present (pass --require-source to require it)"
		fi
	fi
fi

# --- report ----------------------------------------------------------------

ok=true
[ "$failures" -eq 0 ] || ok=false
commit=${manifest_commit:-${head_commit:-unknown}}

if [ "$json_stdout" = 1 ]; then
	printf '{\n'
	printf '  "product": "certwarden",\n'
	printf '  "kind": "release-verify",\n'
	printf '  "version": "%s",\n' "$(json_escape "$version")"
	printf '  "commit": "%s",\n' "$(json_escape "$commit")"
	printf '  "dir": "%s",\n' "$(json_escape "$dist")"
	printf '  "generated_at": "%s",\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)"
	printf '  "ok": %s,\n' "$ok"
	printf '  "failures": %d,\n' "$failures"
	printf '  "warnings": %d,\n' "$warnings"
	printf '  "checks": [\n'
	for i in "${!check_names[@]}"; do
		[ "$i" -gt 0 ] && printf ',\n'
		printf '    {"name": "%s", "status": "%s", "detail": "%s"}' \
			"$(json_escape "${check_names[$i]}")" \
			"$(json_escape "${check_statuses[$i]}")" \
			"$(json_escape "${check_details[$i]}")"
	done
	printf '\n  ]\n'
	printf '}\n'
else
	say "result: $([ "$ok" = true ] && echo PASS || echo FAIL) " \
		"(${#check_names[@]} checks, $failures failed, $warnings warned)"
	[ "$ok" = true ] || say "fix the [FAIL] items above before publishing the release"
fi

[ "$ok" = true ]
