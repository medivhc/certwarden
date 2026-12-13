#!/usr/bin/env bash
# Certificate rotation drill.
#
# Runs several isolated workers in parallel. Each worker issues one local-CA
# certificate and then forces N renewal rounds through the real renewal
# scheduler, so every round writes an immutable version, re-encrypts the private
# key, and feeds the renewal metrics counter.
#
# By default each worker rotates across a two-CA pool and simulates one primary
# CA outage, so the drill covers multi-CA rotation and fallback as well as the
# single-CA renewal path.
#
#   build -> N workers (issue -> rotate x R) -> assertions -> JSON/Markdown report
#
# Each invocation writes to a fresh run-<UTC>-<pid> directory under --work-dir
# (or a temporary root), so rerunning with the same paths is safe: previous
# worker data and certificates are never replayed, even within the same second.
#
# No root, systemd, DNS, public ACME, or network access is required.
#
# Usage:
#   deploy/rotation-drill.sh [--workers 4] [--renewals 3] [--ca-pool 2]
#                            [--fail-ca-round 2] [--domain-prefix NAME]
#                            [--work-dir DIR] [--report-dir DIR]
#                            [--keep] [--json] [--dry-run]
#
# Environment: GO, VERSION, ROTATION_DRILL_WORKERS, ROTATION_DRILL_RENEWALS,
# ROTATION_DRILL_CA_POOL, ROTATION_DRILL_FAIL_CA_ROUND,
# ROTATION_DRILL_DOMAIN_PREFIX, ROTATION_DRILL_WORK_DIR,
# ROTATION_DRILL_REPORT_DIR, ROTATION_DRILL_KEEP, ROTATION_DRILL_BINARY,
# ROTATION_DRILL_DRY_RUN.
set -euo pipefail

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
go=${GO:-go}
version=${VERSION:-}
workers=${ROTATION_DRILL_WORKERS:-4}
renewals=${ROTATION_DRILL_RENEWALS:-3}
ca_pool=${ROTATION_DRILL_CA_POOL:-2}
fail_ca_round=${ROTATION_DRILL_FAIL_CA_ROUND:-}
domain_prefix=${ROTATION_DRILL_DOMAIN_PREFIX:-rotation.certwarden.internal}
binary=${ROTATION_DRILL_BINARY:-}
work=${ROTATION_DRILL_WORK_DIR:-}
report_dir=${ROTATION_DRILL_REPORT_DIR:-}
keep=${ROTATION_DRILL_KEEP:-0}
dry_run=${ROTATION_DRILL_DRY_RUN:-0}
json_stdout=0

say() { printf 'rotation-drill: %s\n' "$*" >&2; }
log() { printf '  - %s\n' "$*" >&2; }
die() {
	printf 'rotation-drill: FAILED: %s\n' "$*" >&2
	exit 1
}

usage() {
	cat <<EOF
usage: ${0##*/} [options]

options:
  --workers N        number of concurrent rotation workers (default: 4)
  --renewals N       forced renewal rounds per worker (default: 3)
  --ca-pool N        ephemeral CAs rotated across rounds (default: 2)
  --fail-ca-round N  make round N's primary CA fail once to exercise
                     fallback (default: highest round <= 2 when --ca-pool >= 2)
  --domain-prefix S  certificate name prefix; worker i uses S-<i>
                     (default: rotation.certwarden.internal)
  --binary PATH      prebuilt warden-server (default: build from source)
  --work-dir DIR     keep drill artifacts under DIR; each run uses a new
                     run-<UTC>-<pid> subdirectory so reruns are idempotent
  --report-dir DIR   write rotation-report.json/.md to DIR
                     (default: $repo/dist/rotation-<UTC>-<pid>)
  --keep             keep an automatically created work directory on success
  --json             print the JSON report to stdout
  --dry-run          run the full pipeline in throwaway directories and discard
                     every artifact; never writes --work-dir/--report-dir
  -h, --help         show this help

environment:
  GO, VERSION, ROTATION_DRILL_WORKERS, ROTATION_DRILL_RENEWALS,
  ROTATION_DRILL_CA_POOL, ROTATION_DRILL_FAIL_CA_ROUND,
  ROTATION_DRILL_DOMAIN_PREFIX, ROTATION_DRILL_BINARY,
  ROTATION_DRILL_WORK_DIR, ROTATION_DRILL_REPORT_DIR, ROTATION_DRILL_KEEP,
  ROTATION_DRILL_DRY_RUN
EOF
}

while [ $# -gt 0 ]; do
	case "$1" in
	--workers) workers=${2:?}; shift 2 ;;
	--renewals) renewals=${2:?}; shift 2 ;;
	--ca-pool) ca_pool=${2:?}; shift 2 ;;
	--fail-ca-round) fail_ca_round=${2:?}; shift 2 ;;
	--domain-prefix) domain_prefix=${2:?}; shift 2 ;;
	--binary) binary=${2:?}; shift 2 ;;
	--work-dir) work=${2:?}; shift 2 ;;
	--report-dir) report_dir=${2:?}; shift 2 ;;
	--keep) keep=1; shift ;;
	--json) json_stdout=1; shift ;;
	--dry-run) dry_run=1; shift ;;
	-h | --help) usage; exit 0 ;;
	*) die "unknown option: $1 (try --help)" ;;
	esac
done

case "$workers" in
'' | *[!0-9]*) die "--workers must be a positive integer" ;;
esac
case "$renewals" in
'' | *[!0-9]*) die "--renewals must be a positive integer" ;;
esac
case "$ca_pool" in
'' | *[!0-9]*) die "--ca-pool must be a positive integer" ;;
esac
[ "$workers" -ge 1 ] || die "--workers must be >= 1"
[ "$renewals" -ge 1 ] || die "--renewals must be >= 1"
[ "$ca_pool" -ge 1 ] || die "--ca-pool must be >= 1"
case "$fail_ca_round" in
'' ) ;; # derived from the CA pool and renewal count below
*[!0-9]*) die "--fail-ca-round must be a non-negative integer" ;;
esac
if [ -z "$fail_ca_round" ]; then
	if [ "$ca_pool" -ge 2 ]; then
		# Exercise fallback by default, but keep it inside the renewal window.
		if [ "$renewals" -ge 2 ]; then
			fail_ca_round=2
		else
			fail_ca_round=1
		fi
	else
		fail_ca_round=0
	fi
fi
if [ "$fail_ca_round" -gt 0 ]; then
	[ "$ca_pool" -ge 2 ] || die "--fail-ca-round requires --ca-pool >= 2"
	[ "$fail_ca_round" -le "$renewals" ] || die "--fail-ca-round must not exceed --renewals"
fi
[ -n "$domain_prefix" ] || die "--domain-prefix must not be empty"

if [ "$dry_run" = 1 ]; then
	keep=0
	auto_work=1
	[ -z "$work" ] || say "dry-run: ignoring --work-dir $work"
	[ -z "$report_dir" ] || say "dry-run: ignoring --report-dir $report_dir"
	work_root=$(mktemp -d)
	work="$work_root"
	report_dir="$work/report"
fi

if [ -z "$version" ]; then
	[ -f "$repo/VERSION" ] || die "missing VERSION file"
	version=$(tr -d '[:space:]' <"$repo/VERSION")
fi

# Include the PID so two invocations started in the same UTC second (CI retry,
# cron catch-up, or a shell loop) cannot share a run directory.
stamp="$(date -u +%Y%m%dT%H%M%SZ)-$$"
if [ -z "$report_dir" ]; then
	report_dir="$repo/dist/rotation-$stamp"
fi
mkdir -p "$report_dir"
report_dir=$(cd "$report_dir" && pwd)

if [ "$dry_run" = 1 ]; then
	work=$(cd "$work" && pwd)
	work_root="$work"
else
	auto_work=0
	if [ -z "$work" ]; then
		work_root=$(mktemp -d)
		auto_work=1
	else
		mkdir -p "$work"
		work_root=$(cd "$work" && pwd)
	fi
	# Every invocation gets its own run directory so reusing --work-dir cannot
	# replay a previous worker's data/ or half-written certificate state.
	work="$work_root/run-$stamp"
	mkdir -p "$work"
fi

json_report="$report_dir/rotation-report.json"
md_report="$report_dir/rotation-report.md"
started_at=$(date -u +%Y-%m-%dT%H:%M:%SZ)

json_escape() {
	printf '%s' "$1" | sed 's/\\/\\\\/g; s/"/\\"/g; s/	/\\t/g'
}

json_string() {
	local key=$1 file=$2
	sed -n "s/.*\"$key\": \"\\([^\"]*\\)\".*/\\1/p" "$file" | head -1
}

now_ms() {
	local n
	n=$(date +%s%N 2>/dev/null || true)
	case "$n" in
	*[!0-9]* | "") echo $(($(date +%s) * 1000)) ;;
	*) echo $((n / 1000000)) ;;
	esac
}

started_ms=$(now_ms)

cleanup() {
	local status=$?
	if [ "$dry_run" = 1 ]; then
		rm -rf "$work_root"
		printf 'rotation-drill: dry-run artifacts discarded\n' >&2
	elif [ "$status" -ne 0 ] || [ "$keep" = 1 ] || [ "$auto_work" = 0 ]; then
		printf 'rotation-drill: artifacts kept at %s\n' "$work" >&2
	elif [ "$auto_work" = 1 ]; then
		rm -rf "$work_root"
	fi
}
trap cleanup EXIT

say "version=$version workers=$workers renewals=$renewals ca-pool=$ca_pool fail-ca-round=$fail_ca_round dry-run=$dry_run"
say "work=$work report=$report_dir"

if [ -z "$binary" ]; then
	mkdir -p "$work/bin"
	say "building warden-server"
	if ! (cd "$repo" && GO="$go" CGO_ENABLED=0 "$go" build -trimpath \
		-ldflags "-s -w -X main.version=$version" -o "$work/bin/warden-server" ./cmd/warden-server); then
		die "build warden-server"
	fi
	binary="$work/bin/warden-server"
fi
[ -x "$binary" ] || die "warden-server is not executable: $binary"

pids=()
worker_names=()
for i in $(seq 1 "$workers"); do
	domain=$(printf '%s-%02d' "$domain_prefix" "$i")
	# Keep the domain a valid single-label suffix: replace spaces defensively.
	domain=${domain// /-}
	dir="$work/worker-$i"
	mkdir -p "$dir"
	worker_names+=("$domain")
	say "worker $i: $domain"
	(
		"$binary" drill --work-dir "$dir" --domain "$domain" \
			--renewals "$renewals" --ca-pool "$ca_pool" --fail-ca-round "$fail_ca_round" \
			--keep --json >"$dir/report.json" 2>"$dir/report.err"
	) &
	pids+=("$!")
done

failures=0
for idx in "${!pids[@]}"; do
	if ! wait "${pids[$idx]}"; then
		failures=$((failures + 1))
		log "worker $((idx + 1)) failed; see $work/worker-$((idx + 1))/report.err"
	fi
done

worker_json=()
ok=true
total_rotations=0
all_expiry_simulated=true
for i in $(seq 1 "$workers"); do
	dir="$work/worker-$i"
	report="$dir/report.json"
	domain=${worker_names[$((i - 1))]}
	status=ok
	detail=""
	initial=""
	final=""
	rounds=""
	initial_not_after=""
	renewed_not_after=""
	simulated_at=""
	renew_before_hours=""
	ca_pool_size=""
	ca_rotations=""
	ca_fallbacks=""
	encrypted_keys=0
	expiry_simulated=false
	if [ ! -s "$report" ]; then
		status=failed
		detail="missing JSON report"
	elif ! grep -q '"ok": true' "$report"; then
		status=failed
		detail="drill report is not ok"
	fi
	if [ "$status" = ok ]; then
		initial=$(sed -n 's/.*"initial_version": \([0-9][0-9]*\).*/\1/p' "$report" | head -1)
		final=$(sed -n 's/.*"renewed_version": \([0-9][0-9]*\).*/\1/p' "$report" | head -1)
		rounds=$(sed -n 's/.*"renewals": \([0-9][0-9]*\).*/\1/p' "$report" | head -1)
		initial_not_after=$(json_string initial_not_after "$report")
		renewed_not_after=$(json_string renewed_not_after "$report")
		simulated_at=$(json_string simulated_at "$report")
		renew_before_hours=$(sed -n 's/.*"renew_before_hours": \([0-9][0-9]*\).*/\1/p' "$report" | head -1)
		ca_pool_size=$(sed -n 's/.*"ca_pool_size": \([0-9][0-9]*\).*/\1/p' "$report" | head -1)
		ca_rotations=$(sed -n 's/.*"ca_rotations": \([0-9][0-9]*\).*/\1/p' "$report" | head -1)
		ca_fallbacks=$(sed -n 's/.*"ca_fallbacks": \([0-9][0-9]*\).*/\1/p' "$report" | head -1)
		encrypted_keys=$(find "$dir" -name 'privkey.pem.enc' | wc -l | tr -d ' ')
		if [ -z "$initial" ] || [ -z "$final" ] || [ -z "$rounds" ]; then
			status=failed
			detail="report is missing version fields"
		elif [ -z "$initial_not_after" ] || [ -z "$renewed_not_after" ] || [ -z "$simulated_at" ] || [ -z "$renew_before_hours" ]; then
			status=failed
			detail="report is missing expiry simulation fields"
		elif [ -z "$ca_pool_size" ] || [ -z "$ca_rotations" ] || [ -z "$ca_fallbacks" ]; then
			status=failed
			detail="report is missing CA rotation fields"
		elif [ "$rounds" -ne "$renewals" ]; then
			status=failed
			detail="renewals=$rounds, want $renewals"
		elif [ "$final" -ne $((initial + renewals)) ]; then
			status=failed
			detail="version $initial -> $final, want $((initial + renewals))"
		elif [ "$ca_pool_size" -ne "$ca_pool" ]; then
			status=failed
			detail="CA pool=$ca_pool_size, want $ca_pool"
		elif [ "$ca_pool" -ge 2 ] && [ "$ca_rotations" -lt 1 ] && [ "$ca_fallbacks" -lt 1 ]; then
			status=failed
			detail="no CA rotation or fallback recorded across $ca_pool authorities"
		elif [ "$ca_fallbacks" -ne $([ "$fail_ca_round" -gt 0 ] && echo 1 || echo 0) ]; then
			status=failed
			detail="CA fallbacks=$ca_fallbacks, want $([ "$fail_ca_round" -gt 0 ] && echo 1 || echo 0)"
		elif [[ ! "$renewed_not_after" > "$initial_not_after" ]]; then
			status=failed
			detail="NotAfter did not move forward: $initial_not_after -> $renewed_not_after"
		elif [[ ! "$simulated_at" < "$renewed_not_after" ]]; then
			status=failed
			detail="simulated clock $simulated_at is not before renewed NotAfter $renewed_not_after"
		elif [ "$encrypted_keys" -lt 2 ]; then
			status=failed
			detail="encrypted private keys=$encrypted_keys, want at least 2 retained versions"
		elif [ -n "$(find "$dir" -name 'privkey.pem' -print -quit)" ]; then
			status=failed
			detail="plaintext privkey.pem written"
		else
			total_rotations=$((total_rotations + rounds))
			expiry_simulated=true
			detail="v$initial -> v$final ($rounds rounds), CA pool $ca_pool_size ($ca_rotations rotations, $ca_fallbacks fallbacks), NotAfter extended, $encrypted_keys encrypted key(s)"
		fi
	fi
	[ "$status" = ok ] || ok=false
	[ "$expiry_simulated" = true ] || all_expiry_simulated=false
	worker_status+=("$status")
	worker_json+=("{\"worker\": $i, \"domain\": \"$(json_escape "$domain")\", \"status\": \"$status\", \"initial_version\": ${initial:-0}, \"renewed_version\": ${final:-0}, \"renewals\": ${rounds:-0}, \"ca_pool_size\": ${ca_pool_size:-0}, \"ca_rotations\": ${ca_rotations:-0}, \"ca_fallbacks\": ${ca_fallbacks:-0}, \"encrypted_keys\": ${encrypted_keys:-0}, \"expiry_simulated\": $expiry_simulated, \"initial_not_after\": \"$(json_escape "$initial_not_after")\", \"renewed_not_after\": \"$(json_escape "$renewed_not_after")\", \"simulated_at\": \"$(json_escape "$simulated_at")\", \"renew_before_hours\": ${renew_before_hours:-0}, \"detail\": \"$(json_escape "$detail")\"}")
done
[ "$failures" -eq 0 ] || ok=false
finished_at=$(date -u +%Y-%m-%dT%H:%M:%SZ)
duration_ms=$(( $(now_ms) - started_ms ))

{
	printf '{\n'
	printf '  "product": "certwarden",\n'
	printf '  "kind": "rotation-drill",\n'
	printf '  "version": "%s",\n' "$(json_escape "$version")"
	printf '  "started_at": "%s",\n' "$started_at"
	printf '  "finished_at": "%s",\n' "$finished_at"
	printf '  "duration_ms": %s,\n' "$duration_ms"
	printf '  "workers": %s,\n' "$workers"
	printf '  "renewals_per_worker": %s,\n' "$renewals"
	printf '  "ca_pool": %s,\n' "$ca_pool"
	printf '  "fail_ca_round": %s,\n' "$fail_ca_round"
	printf '  "dry_run": %s,\n' "$([ "$dry_run" = 1 ] && echo true || echo false)"
	printf '  "total_rotations": %s,\n' "$total_rotations"
	printf '  "expiry_simulated": %s,\n' "$all_expiry_simulated"
	printf '  "ok": %s,\n' "$ok"
	printf '  "work_dir": "%s",\n' "$(json_escape "$work")"
	printf '  "report_dir": "%s",\n' "$(json_escape "$report_dir")"
	printf '  "results": [\n'
	for i in "${!worker_json[@]}"; do
		[ "$i" -gt 0 ] && printf ',\n'
		printf '    %s' "${worker_json[$i]}"
	done
	printf '\n  ]\n'
	printf '}\n'
} >"$json_report.tmp"
mv "$json_report.tmp" "$json_report"

{
	printf '# certwarden certificate rotation drill\n\n'
	printf -- '- version: `%s`\n' "$version"
	printf -- '- workers: %s\n' "$workers"
	printf -- '- renewals per worker: %s\n' "$renewals"
	printf -- '- CA pool per worker: %s (simulated outage round: %s)\n' "$ca_pool" "$fail_ca_round"
	printf -- '- total rotations: %s\n' "$total_rotations"
	printf -- '- expiry simulation: **%s**\n' "$([ "$all_expiry_simulated" = true ] && echo PASS || echo FAIL)"
	printf -- '- dry run: **%s**\n' "$([ "$dry_run" = 1 ] && echo yes || echo no)"
	printf -- '- started: `%s`\n' "$started_at"
	printf -- '- finished: `%s`\n' "$finished_at"
	printf -- '- result: **%s**\n\n' "$([ "$ok" = true ] && echo PASS || echo FAIL)"
	printf '| worker | domain | status | version | renewals | CA pool (rotations/fallbacks) | simulated at | NotAfter (initial -> renewed) | detail |\n'
	printf '|---|---|---|---|---|---|---|---|---|\n'
	for i in $(seq 1 "$workers"); do
		dir="$work/worker-$i"
		domain=${worker_names[$((i - 1))]}
		initial=""
		final=""
		rounds=""
		initial_not_after=""
		renewed_not_after=""
		simulated_at=""
		ca_pool_size=""
		ca_rotations=""
		ca_fallbacks=""
		if [ -s "$dir/report.json" ]; then
			initial=$(sed -n 's/.*"initial_version": \([0-9][0-9]*\).*/\1/p' "$dir/report.json" | head -1)
			final=$(sed -n 's/.*"renewed_version": \([0-9][0-9]*\).*/\1/p' "$dir/report.json" | head -1)
			rounds=$(sed -n 's/.*"renewals": \([0-9][0-9]*\).*/\1/p' "$dir/report.json" | head -1)
			initial_not_after=$(json_string initial_not_after "$dir/report.json")
			renewed_not_after=$(json_string renewed_not_after "$dir/report.json")
			simulated_at=$(json_string simulated_at "$dir/report.json")
			ca_pool_size=$(sed -n 's/.*"ca_pool_size": \([0-9][0-9]*\).*/\1/p' "$dir/report.json" | head -1)
			ca_rotations=$(sed -n 's/.*"ca_rotations": \([0-9][0-9]*\).*/\1/p' "$dir/report.json" | head -1)
			ca_fallbacks=$(sed -n 's/.*"ca_fallbacks": \([0-9][0-9]*\).*/\1/p' "$dir/report.json" | head -1)
		fi
		printf '| %s | `%s` | %s | %s -> %s | %s | %s (%s/%s) | %s | %s -> %s | %s |\n' \
			"$i" "$domain" "${worker_status[$((i - 1))]:-unknown}" \
			"${initial:-?}" "${final:-?}" "${rounds:-?}" \
			"${ca_pool_size:-?}" "${ca_rotations:-?}" "${ca_fallbacks:-?}" \
			"${simulated_at:-?}" "${initial_not_after:-?}" "${renewed_not_after:-?}" \
			"$([ -s "$dir/report.err" ] && head -c 120 "$dir/report.err" | tr '\n' ' ' || echo '-')"
	done
	if [ "$dry_run" = 1 ]; then
		printf '\nDry run: all artifacts were written to disposable directories and removed.\n'
	else
		printf '\nArtifacts: `%s`\n' "$work"
	fi
} >"$md_report"

if [ "$json_stdout" = 1 ]; then
	cat "$json_report"
else
	if [ "$ok" = true ]; then
		printf 'rotation-drill: OK — %s (%s workers x %s rounds, %s CA(s), fallback round %s)\n' "$version" "$workers" "$renewals" "$ca_pool" "$fail_ca_round"
	else
		printf 'rotation-drill: FAILED — %s\n' "$version"
	fi
	if [ "$dry_run" = 1 ]; then
		printf '  dry-run: full pipeline ran; artifacts discarded\n'
	else
		printf '  report: %s\n' "$md_report"
		printf '  json:   %s\n' "$json_report"
		[ "$auto_work" = 1 ] && [ "$keep" = 0 ] || printf '  work:   %s\n' "$work"
	fi
fi
[ "$ok" = true ]
