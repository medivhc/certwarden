#!/usr/bin/env bash
# Build versioned, checksummed certwarden release bundles.
#
# Usage:
#   deploy/release.sh [--version v1.2.3] [--out dist]
#                     [--targets "linux/amd64 linux/arm64 windows/amd64 android/arm64"]
#                     [--skip-tests] [--allow-dirty] [--no-source]
#
# The version defaults to the repository VERSION file, then to `git describe`.
#
# Produces, under the output directory:
#   certwarden-<version>-<os>-<arch>.tar.gz   binary + deploy assets + docs
#   certwarden-<version>-source.tar.gz        git archive of HEAD (clean tree only)
#   SHA256SUMS                                checksums for every archive
#   MANIFEST.json                             version/commit/build metadata and hashes
#
# The binary bundles keep the repository layout so they can be installed with:
#   tar -xzf certwarden-<version>-linux-amd64.tar.gz
#   cd certwarden-<version>-linux-amd64
#   sudo deploy/install.sh install --domain warden.example.com --binary bin/warden-server
set -euo pipefail

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
out=${RELEASE_OUT:-$repo/dist}
targets=${RELEASE_TARGETS:-"linux/amd64 linux/arm64"}
version=${VERSION:-}
go=${GO:-go}
allow_dirty=0
skip_tests=0
with_source=1

say() { printf 'release: %s\n' "$*" >&2; }
die() {
	printf 'release: error: %s\n' "$*" >&2
	exit 1
}

usage() {
	cat <<EOF
usage: ${0##*/} --version VERSION [options]

options:
  --version VERSION   release version, e.g. v1.2.3 or v1.2.3-rc.1
                      (default: repository VERSION file, then git describe)
  --out DIR           output directory (default: $repo/dist)
  --targets LIST      space-separated GOOS/GOARCH pairs
                      (default: "linux/amd64 linux/arm64")
                      linux/darwin bundles contain server+agent; windows/android
                      bundles are agent-only (the server stays on Linux)
  --skip-tests        skip "go test ./..." before packaging
  --allow-dirty       allow packaging a working tree with uncommitted changes
  --no-source         do not create the source archive
  -h, --help          show this help
EOF
}

while [ $# -gt 0 ]; do
	case "$1" in
	--version) version=${2:?}; shift 2 ;;
	--out) out=${2:?}; shift 2 ;;
	--targets) targets=${2:?}; shift 2 ;;
	--skip-tests) skip_tests=1; shift ;;
	--allow-dirty) allow_dirty=1; shift ;;
	--no-source) with_source=0; shift ;;
	-h | --help) usage; exit 0 ;;
	*) die "unknown option: $1 (try --help)" ;;
	esac
done

[ -n "$version" ] || [ ! -f "$repo/VERSION" ] || version=$(tr -d '[:space:]' <"$repo/VERSION")
[ -n "$version" ] || version=$(git -C "$repo" describe --tags --always --dirty 2>/dev/null || echo dev)
case "$version" in
"" | *[!A-Za-z0-9._+-]*) die "invalid version '$version' (use letters, digits, '.', '_', '+', '-')" ;;
esac

# When packaging the repository's canonical version, require a matching
# CHANGELOG entry so release notes and binaries cannot drift apart.
if [ -f "$repo/VERSION" ] && [ -f "$repo/CHANGELOG.md" ]; then
	canonical=$(tr -d '[:space:]' <"$repo/VERSION")
	if [ -n "$canonical" ] && [ "$version" = "$canonical" ]; then
		grep -Fq "## [$version]" "$repo/CHANGELOG.md" ||
			die "CHANGELOG.md has no '## [$version]' section for the canonical VERSION"
	fi
fi

[ -n "$targets" ] || die "at least one --targets entry is required"

command -v "$go" >/dev/null 2>&1 || die "go toolchain not found: $go"
command -v tar >/dev/null 2>&1 || die "tar is required"
hash_file() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | awk '{print $1}'
	elif command -v shasum >/dev/null 2>&1; then
		shasum -a 256 "$1" | awk '{print $1}'
	else
		die "sha256sum or shasum is required"
	fi
}

[ -d "$repo" ] || die "repository not found: $repo"
mkdir -p "$out"
out=$(cd "$out" && pwd)

dirty=0
# Use `git rev-parse` instead of testing for $repo/.git: linked worktrees use a
# .git file, not a directory, and must still be checked for dirty files before
# packaging or creating a source archive.
if git -C "$repo" rev-parse --git-dir >/dev/null 2>&1; then
	status=$(git -C "$repo" status --porcelain --untracked-files=normal)
	[ -n "$status" ] && dirty=1
fi
if [ "$dirty" = 1 ] && [ "$allow_dirty" = 0 ]; then
	die "working tree is dirty; commit the changes or pass --allow-dirty"
fi

commit=$(git -C "$repo" rev-parse --short=12 HEAD 2>/dev/null || echo unknown)
built_at=$(date -u +%Y-%m-%dT%H:%M:%SZ)
go_version=$("$go" version | awk '{print $3}')
dirty_json=false
[ "$dirty" = 1 ] && dirty_json=true

if [ "$skip_tests" = 0 ]; then
	say "running go test ./..."
	(cd "$repo" && "$go" test ./...)
fi

staging="$out/.release-staging-$$"
trap 'rm -rf "$staging"' EXIT
mkdir -p "$staging"

# Remove only artifacts from a previous run of the same version.
rm -f "$out/certwarden-$version-"*.tar.gz "$out/SHA256SUMS" "$out/MANIFEST.json"

names=()
hashes=()
sizes=()

copy_payload() {
	local root=$1
	mkdir -p "$root/bin" "$root/docs"
	cp "$repo/README.md" "$root/"
	for file in go.mod go.sum Dockerfile .dockerignore LICENSE LICENSE.md CHANGELOG.md RELEASE-CHECKLIST.md; do
		[ -f "$repo/$file" ] && cp "$repo/$file" "$root/"
	done
	cp -a "$repo/deploy" "$root/deploy"
	# The backup-corruption drill lives in scripts/ during development but is
	# installed by deploy/install.sh, so the release bundle must carry it.
	mkdir -p "$root/scripts"
	cp "$repo/scripts/drill-backup-corruption.sh" "$root/scripts/"
	# Never ship local secrets or rendered configs from a developer checkout.
	rm -rf "$root/deploy/secrets"
	mkdir -p "$root/deploy/secrets"
	cp "$repo/deploy/secrets/README.md" "$root/deploy/secrets/README.md"
	rm -f "$root/deploy/server.yaml" "$root/deploy/agent.yaml"
	rm -rf "$root/deploy/agent-output"
	if [ -d "$repo/dashboard" ]; then
		cp -a "$repo/dashboard" "$root/dashboard"
	fi
	for file in "$repo"/docs/*; do
		if [ -f "$file" ]; then
			cp "$file" "$root/docs/"
		fi
	done
	find "$root" -type f -name '*.sh' -exec chmod 0755 {} +
	printf '%s\n' "$version" >"$root/VERSION"
}

for target in $targets; do
	case "$target" in
	*/*) ;;
	*) die "target must be GOOS/GOARCH, got '$target'" ;;
	esac
	os=${target%/*}
	arch=${target#*/}
	case "$os" in linux | darwin | windows | android) ;;
	*) die "unsupported GOOS '$os' (supported: linux, darwin, windows, android)" ;;
	esac
	case "$arch" in amd64 | arm64) ;;
	*) die "unsupported GOARCH '$arch' (supported: amd64, arm64)" ;;
	esac

	pkg="certwarden-$version-$os-$arch"
	root="$staging/$pkg"
	say "building $pkg"
	copy_payload "$root"
	agent_bin="$root/bin/warden-agent"
	[ "$os" = "windows" ] && agent_bin="$root/bin/warden-agent.exe"
	(
		cd "$repo"
		case "$os" in
		linux | darwin)
			CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" "$go" build -trimpath \
				-ldflags "-s -w -X main.version=$version" \
				-o "$root/bin/warden-server" ./cmd/warden-server
			;;
		esac
		CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" "$go" build -trimpath \
			-ldflags "-s -w -X main.version=$version" \
			-o "$agent_bin" ./cmd/warden-agent
	)

	cat >"$root/MANIFEST.json" <<EOF
{
  "product": "certwarden",
  "version": "$version",
  "commit": "$commit",
  "target": "$os/$arch",
  "built_at": "$built_at",
  "go_version": "$go_version",
  "dirty": $dirty_json
}
EOF

	archive="$pkg.tar.gz"
	if tar --version 2>/dev/null | grep -q 'GNU tar'; then
		epoch=$(git -C "$repo" log -1 --format=%ct 2>/dev/null || date +%s)
		tar --sort=name --mtime="@$epoch" --owner=0 --group=0 --numeric-owner \
			-czf "$out/$archive" -C "$staging" "$pkg"
	else
		tar -czf "$out/$archive" -C "$staging" "$pkg"
	fi
	names+=("$archive")
	hashes+=("$(hash_file "$out/$archive")")
	sizes+=("$(wc -c <"$out/$archive" | tr -d ' ')")
done

if [ "$with_source" = 1 ]; then
	if ! git -C "$repo" rev-parse --git-dir >/dev/null 2>&1; then
		say "skipping source archive because this is not a git checkout"
	elif [ "$dirty" = 1 ]; then
		say "skipping source archive because the working tree is dirty"
	else
		archive="certwarden-$version-source.tar.gz"
		say "creating $archive"
		git -C "$repo" archive --format=tar.gz \
			--prefix="certwarden-$version-source/" \
			-o "$out/$archive" HEAD
		names+=("$archive")
		hashes+=("$(hash_file "$out/$archive")")
		sizes+=("$(wc -c <"$out/$archive" | tr -d ' ')")
	fi
fi

: >"$out/SHA256SUMS"
for i in "${!names[@]}"; do
	printf '%s  %s\n' "${hashes[$i]}" "${names[$i]}" >>"$out/SHA256SUMS"
done

{
	printf '{\n'
	printf '  "product": "certwarden",\n'
	printf '  "version": "%s",\n' "$version"
	printf '  "commit": "%s",\n' "$commit"
	printf '  "built_at": "%s",\n' "$built_at"
	printf '  "go_version": "%s",\n' "$go_version"
	printf '  "dirty": %s,\n' "$dirty_json"
	printf '  "artifacts": [\n'
	for i in "${!names[@]}"; do
		[ "$i" -gt 0 ] && printf ',\n'
		printf '    {"name": "%s", "sha256": "%s", "bytes": %s}' \
			"${names[$i]}" "${hashes[$i]}" "${sizes[$i]}"
	done
	printf '\n  ]\n}\n'
} >"$out/MANIFEST.json"

say "version $version (commit $commit, dirty=$dirty_json)"
for i in "${!names[@]}"; do
	printf '  %s  %s (%s bytes)\n' "${hashes[$i]}" "${names[$i]}" "${sizes[$i]}" >&2
done
say "wrote $out/SHA256SUMS and $out/MANIFEST.json"
