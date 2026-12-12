#!/usr/bin/env bash
# One-command deployment verification for a certwarden host or release bundle.
#
#   build -> installer -> doctor -> issue/rotate -> serve -> health/metrics
#         -> admin API -> agent enroll/sync -> alert delivery -> graceful stop
#
# Everything runs in an isolated CERTWARDEN_ROOT with a local CA. No root,
# systemd, DNS, public ACME, or network access is required. A JSON and Markdown
# report is always written so the result can be archived with a release.
#
# Usage:
#   deploy/verify-deployment.sh [--work-dir DIR] [--report-dir DIR]
#                               [--domain NAME] [--renewals N] [--keep] [--json]
#                               [--skip-agent] [--skip-alerts]
#
# Environment: GO, VERSION, VERIFY_DEPLOY_WORK_DIR, VERIFY_DEPLOY_REPORT_DIR,
# VERIFY_DEPLOY_DOMAIN, VERIFY_DEPLOY_RENEWALS, VERIFY_DEPLOY_KEEP.
set -euo pipefail

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
go=${GO:-go}
version=${VERSION:-}
domain=${VERIFY_DEPLOY_DOMAIN:-deploy.certwarden.internal}
renewals=${VERIFY_DEPLOY_RENEWALS:-2}
work=${VERIFY_DEPLOY_WORK_DIR:-}
report_dir=${VERIFY_DEPLOY_REPORT_DIR:-}
keep=${VERIFY_DEPLOY_KEEP:-0}
skip_agent=${VERIFY_DEPLOY_SKIP_AGENT:-0}
skip_alerts=${VERIFY_DEPLOY_SKIP_ALERTS:-0}
json_stdout=0

say() { printf 'verify-deployment: %s\n' "$*" >&2; }
log() { printf '  - %s\n' "$*" >&2; }
die() {
	printf 'verify-deployment: FAILED: %s\n' "$*" >&2
	exit 1
}

usage() {
	cat <<EOF
usage: ${0##*/} [options]

options:
  --work-dir DIR    keep build/install/serve artifacts in DIR
  --report-dir DIR  write deploy-report.json/.md to DIR
                    (default: $repo/dist/deploy-<UTC>)
  --domain NAME     certificate name used by the local-CA drill
  --renewals N      forced rotation rounds before serving (default: 2)
  --skip-agent      do not exercise agent enroll/sync
  --skip-alerts     do not start the receiver or send a test alert
  --keep            keep an automatically created work directory on success
  --json            print the JSON report to stdout
  -h, --help        show this help

environment:
  GO, VERSION, VERIFY_DEPLOY_WORK_DIR, VERIFY_DEPLOY_REPORT_DIR,
  VERIFY_DEPLOY_DOMAIN, VERIFY_DEPLOY_RENEWALS, VERIFY_DEPLOY_KEEP,
  VERIFY_DEPLOY_SKIP_AGENT, VERIFY_DEPLOY_SKIP_ALERTS
EOF
}

while [ $# -gt 0 ]; do
	case "$1" in
	--work-dir) work=${2:?}; shift 2 ;;
	--report-dir) report_dir=${2:?}; shift 2 ;;
	--domain) domain=${2:?}; shift 2 ;;
	--renewals) renewals=${2:?}; shift 2 ;;
	--skip-agent) skip_agent=1; shift ;;
	--skip-alerts) skip_alerts=1; shift ;;
	--keep) keep=1; shift ;;
	--json) json_stdout=1; shift ;;
	-h | --help) usage; exit 0 ;;
	*) die "unknown option: $1 (try --help)" ;;
	esac
done

case "$renewals" in
'' | *[!0-9]*) die "--renewals must be a positive integer" ;;
esac
[ "$renewals" -ge 1 ] || die "--renewals must be >= 1"
[ -n "$domain" ] || die "--domain must not be empty"

if [ -z "$version" ]; then
	[ -f "$repo/VERSION" ] || die "missing VERSION file"
	version=$(tr -d '[:space:]' <"$repo/VERSION")
fi

stamp=$(date -u +%Y%m%dT%H%M%SZ)
if [ -z "$report_dir" ]; then
	report_dir="$repo/dist/deploy-$stamp"
fi
mkdir -p "$report_dir"
report_dir=$(cd "$report_dir" && pwd)

auto_work=0
if [ -z "$work" ]; then
	work=$(mktemp -d)
	auto_work=1
else
	mkdir -p "$work"
fi
work=$(cd "$work" && pwd)

json_report="$report_dir/deploy-report.json"
md_report="$report_dir/deploy-report.md"
started_at=$(date -u +%Y-%m-%dT%H:%M:%SZ)

now_ms() {
	local n
	n=$(date +%s%N 2>/dev/null || true)
	case "$n" in
	*[!0-9]* | "") echo $(($(date +%s) * 1000)) ;;
	*) echo $((n / 1000000)) ;;
	esac
}

json_escape() {
	printf '%s' "$1" | sed 's/\\/\\\\/g; s/"/\\"/g; s/	/\\t/g'
}

free_port() {
	local fallback=$1
	if command -v python3 >/dev/null 2>&1; then
		python3 - <<'PY' 2>/dev/null || echo "$fallback"
import socket
s = socket.socket()
s.bind(("127.0.0.1", 0))
print(s.getsockname()[1])
s.close()
PY
	else
		echo "$fallback"
	fi
}

server_pid=""
receiver_pid=""
stage=""
data_dir=""
master_key=""
cert_id=""
renewed_version=""
agent_token=""
agent_id=""
server_port=""
receiver_port=""
admin_socket=""
drill_report=""

step_names=()
step_statuses=()
step_details=()
step_durations=()
current_step=""
step_started=0
step_open=0
report_done=0
run_failed=0

append_step() {
	step_names+=("$1")
	step_statuses+=("$2")
	step_details+=("$3")
	step_durations+=("$4")
}
begin_step() {
	current_step=$1
	step_started=$(now_ms)
	step_open=1
	say "==> $1"
}
finish_step() {
	local status=$1 detail=$2 duration
	duration=$(($(now_ms) - step_started))
	append_step "$current_step" "$status" "$detail" "$duration"
	step_open=0
	printf '  [%s] %s\n' "$status" "$detail" >&2
}
fail_step() {
	run_failed=1
	finish_step failed "$1"
	exit 1
}

cleanup() {
	local status=$?
	if [ "$status" -ne 0 ]; then
		run_failed=1
	fi
	if [ -n "$server_pid" ] && kill -0 "$server_pid" 2>/dev/null; then
		kill -TERM "$server_pid" 2>/dev/null || true
		wait "$server_pid" 2>/dev/null || true
	fi
	if [ -n "$receiver_pid" ] && kill -0 "$receiver_pid" 2>/dev/null; then
		kill "$receiver_pid" 2>/dev/null || true
		wait "$receiver_pid" 2>/dev/null || true
	fi
	if [ "$report_done" = 0 ]; then
		if [ "$status" -ne 0 ] && [ "$step_open" = 1 ]; then
			finish_step failed "unexpected failure (exit $status)" || true
		elif [ "$status" -ne 0 ] && [ "${#step_statuses[@]}" -gt 0 ] &&
			[ "${step_statuses[${#step_statuses[@]}-1]}" != "failed" ]; then
			append_step "run" failed "unexpected failure (exit $status)" 0
		fi
		write_report || true
	fi
	if [ "$status" -ne 0 ]; then
		printf 'verify-deployment: failed; artifacts kept at %s\n' "$work" >&2
		printf 'verify-deployment: report: %s\n' "$md_report" >&2
	elif [ "$auto_work" = 1 ] && [ "$keep" = 0 ]; then
		rm -rf "$work"
	fi
	exit "$status"
}
trap cleanup EXIT

write_report() {
	local i ok=true status
	for status in "${step_statuses[@]}"; do
		[ "$status" = "ok" ] || ok=false
	done
	[ "$run_failed" = 0 ] || ok=false

	{
		printf '{\n'
		printf '  "product": "certwarden",\n'
		printf '  "kind": "deploy-verification",\n'
		printf '  "version": "%s",\n' "$(json_escape "$version")"
		printf '  "domain": "%s",\n' "$(json_escape "$domain")"
		printf '  "renewals": %s,\n' "$renewals"
		printf '  "started_at": "%s",\n' "$started_at"
		printf '  "finished_at": "%s",\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)"
		printf '  "ok": %s,\n' "$ok"
		printf '  "work_dir": "%s",\n' "$(json_escape "$work")"
		printf '  "report_dir": "%s",\n' "$(json_escape "$report_dir")"
		printf '  "server_port": %s,\n' "${server_port:-0}"
		printf '  "certificate_id": "%s",\n' "$(json_escape "$cert_id")"
		printf '  "renewed_version": %s,\n' "${renewed_version:-0}"
		printf '  "steps": [\n'
		for i in "${!step_names[@]}"; do
			[ "$i" -gt 0 ] && printf ',\n'
			printf '    {"name": "%s", "status": "%s", "duration_ms": %s, "detail": "%s"}' \
				"$(json_escape "${step_names[$i]}")" \
				"$(json_escape "${step_statuses[$i]}")" \
				"${step_durations[$i]}" \
				"$(json_escape "${step_details[$i]}")"
		done
		printf '\n  ],\n'
		printf '  "artifacts": {\n'
		printf '    "drill_report": "%s",\n' "$(json_escape "$drill_report")"
		printf '    "server_log": "%s",\n' "$(json_escape "$work/serve.log")"
		printf '    "install_log": "%s",\n' "$(json_escape "$work/install.log")"
		printf '    "doctor_log": "%s"\n' "$(json_escape "$work/doctor.log")"
		printf '  }\n'
		printf '}\n'
	} >"$json_report.tmp"
	mv "$json_report.tmp" "$json_report"

	{
		printf '# certwarden deployment verification report\n\n'
		printf -- '- version: `%s`\n' "$version"
		printf -- '- domain: `%s`\n' "$domain"
		printf -- '- rotations: %s\n' "$renewals"
		printf -- '- started: `%s`\n' "$started_at"
		printf -- '- finished: `%s`\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)"
		printf -- '- result: **%s**\n\n' "$([ "$ok" = true ] && echo PASS || echo FAIL)"
		printf '| step | status | duration | detail |\n'
		printf '|---|---|---|---|\n'
		for i in "${!step_names[@]}"; do
			printf '| %s | %s | %sms | %s |\n' \
				"${step_names[$i]}" "${step_statuses[$i]}" "${step_durations[$i]}" "${step_details[$i]}"
		done
		printf '\nArtifacts: `%s`\n' "$work"
	} >"$md_report"
	report_done=1
}

say "version=$version domain=$domain rotations=$renewals"
say "work=$work report=$report_dir"

# ------------------------------------------------------------------ build
begin_step "build"
mkdir -p "$work/bin"
server_bin="$work/bin/warden-server"
agent_bin="$work/bin/warden-agent"
if ! (cd "$repo" && CGO_ENABLED=0 "$go" build -trimpath \
	-ldflags "-s -w -X main.version=$version" -o "$server_bin" ./cmd/warden-server) ||
	! (cd "$repo" && CGO_ENABLED=0 "$go" build -trimpath \
		-ldflags "-s -w -X main.version=$version" -o "$agent_bin" ./cmd/warden-agent); then
	fail_step "build binaries"
fi
[ "$("$server_bin" version)" = "warden-server $version" ] || fail_step "server version mismatch"
[ "$("$agent_bin" version)" = "warden-agent $version" ] || fail_step "agent version mismatch"
finish_step ok "$version server + agent"

# ---------------------------------------------------------------- install
begin_step "install"
stage="$work/root"
if ! CERTWARDEN_ROOT="$stage" "$repo/deploy/install.sh" install \
	--binary "$server_bin" --agent-binary "$agent_bin" \
	--domain "$domain" --no-start >"$work/install.log" 2>&1; then
	cat "$work/install.log" >&2
	fail_step "install.sh install failed"
fi
if ! CERTWARDEN_ROOT="$stage" "$repo/deploy/install.sh" doctor >"$work/doctor.log" 2>&1; then
	cat "$work/doctor.log" >&2
	fail_step "install.sh doctor failed"
fi
installed_server="$stage/usr/local/bin/warden-server"
installed_agent="$stage/usr/local/bin/warden-agent"
[ -x "$installed_server" ] && [ -x "$installed_agent" ] || fail_step "installed binaries are missing"
[ "$("$installed_server" version)" = "warden-server $version" ] || fail_step "installed server version mismatch"
[ "$("$installed_agent" version)" = "warden-agent $version" ] || fail_step "installed agent version mismatch"
finish_step ok "staged install + doctor + installed binaries"

# ----------------------------------------------------------- issue/rotate
begin_step "issue-rotate"
drill_report="$work/drill.json"
if ! "$installed_server" drill --work-dir "$work/drill" --domain "$domain" \
	--renewals "$renewals" --keep --json >"$drill_report" 2>"$work/drill.err"; then
	cat "$work/drill.err" >&2
	[ -s "$drill_report" ] && cat "$drill_report" >&2
	fail_step "drill failed"
fi
grep -q '"ok": true' "$drill_report" || fail_step "drill report is not ok"
data_dir=$(sed -n 's/.*"data_dir": "\([^"]*\)".*/\1/p' "$drill_report" | head -1)
master_key=$(sed -n 's/.*"master_key_path": "\([^"]*\)".*/\1/p' "$drill_report" | head -1)
cert_id=$(sed -n 's/.*"certificate_id": "\([^"]*\)".*/\1/p' "$drill_report" | head -1)
renewed_version=$(sed -n 's/.*"renewed_version": \([0-9][0-9]*\).*/\1/p' "$drill_report" | head -1)
initial_version=$(sed -n 's/.*"initial_version": \([0-9][0-9]*\).*/\1/p' "$drill_report" | head -1)
[ -n "$data_dir" ] && [ -d "$data_dir" ] || fail_step "drill data dir is missing"
[ -n "$master_key" ] && [ -r "$master_key" ] || fail_step "drill master key is missing"
[ -n "$cert_id" ] && [ -n "$renewed_version" ] || fail_step "drill report has no certificate"
[ "$renewed_version" -eq $((initial_version + renewals)) ] ||
	fail_step "rotation $initial_version -> $renewed_version, want $((initial_version + renewals))"
finish_step ok "v$initial_version -> v$renewed_version ($renewals rounds)"

# ------------------------------------------------------------------ serve
begin_step "serve"
server_port=$(free_port 18443)
admin_socket="$work/admin.sock"
cat >"$work/server.yaml" <<YAML
listen: "127.0.0.1:$server_port"
public_url: "http://127.0.0.1:$server_port"
data_dir: "$data_dir"
admin_socket: "$admin_socket"
tls:
  min_version: "1.3"
distribution:
  token_ttl: "15m"
  refresh_ttl: "720h"
  enroll_ttl: "24h"
  encrypt_bundles: true
  request_signature_skew: "120s"
alerts:
  webhook_url: ""
YAML
if [ "$skip_alerts" = 0 ]; then
	receiver_port=$(free_port 19092)
	mkdir -p "$work/receiver"
	(cd "$repo" && CGO_ENABLED=0 "$go" build -trimpath -o "$work/bin/receiver" ./deploy/monitoring/receiver)
	"$work/bin/receiver" -listen "127.0.0.1:$receiver_port" -out "$work/receiver" >"$work/receiver.log" 2>&1 &
	receiver_pid=$!
fi
"$installed_server" serve --config "$work/server.yaml" --master-key "$master_key" \
	>"$work/serve.log" 2>&1 &
server_pid=$!
ready=0
for _ in $(seq 1 100); do
	if [ -S "$admin_socket" ] && curl -fsS "http://127.0.0.1:$server_port/healthz" >/dev/null 2>&1; then
		ready=1
		break
	fi
	if ! kill -0 "$server_pid" 2>/dev/null; then
		cat "$work/serve.log" >&2
		fail_step "serve exited before becoming healthy"
	fi
	sleep 0.1
done
[ "$ready" = 1 ] || fail_step "serve did not become healthy"
finish_step ok "listen 127.0.0.1:$server_port; admin socket ready"

# -------------------------------------------------------------- endpoints
begin_step "health-metrics"
curl -fsS "http://127.0.0.1:$server_port/healthz" >"$work/healthz.json" || fail_step "GET /healthz"
curl -fsS "http://127.0.0.1:$server_port/readyz" >"$work/readyz.json" || fail_step "GET /readyz"
curl -fsS "http://127.0.0.1:$server_port/metrics" >"$work/metrics.txt" || fail_step "GET /metrics"
grep -q 'certwarden_http_requests_total' "$work/metrics.txt" || fail_step "metrics are missing HTTP counters"
curl -fsS --unix-socket "$admin_socket" "http://localhost/v1/admin/status" >"$work/admin-status.json" ||
	fail_step "GET /v1/admin/status"
grep -q '"certificates": *1' "$work/admin-status.json" || fail_step "admin status does not report the drilled certificate"
finish_step ok "healthz/readyz/metrics/admin status"

# ------------------------------------------------------------------ agent
if [ "$skip_agent" = 1 ]; then
	begin_step "agent"
	finish_step ok "skipped by --skip-agent"
else
	begin_step "agent"
	agent_json="$work/agent.json"
	curl -fsS --unix-socket "$admin_socket" \
		-H 'Content-Type: application/json' \
		-d "{\"name\":\"deploy-verify-node\",\"grants\":[\"$domain\",\"www.$domain\"]}" \
		"http://localhost/v1/admin/agents" >"$agent_json" || fail_step "create agent"
	agent_token=$(sed -n 's/.*"enroll_token":"\([^"]*\)".*/\1/p' "$agent_json")
	agent_id=$(sed -n 's/.*"agent_id":"\([^"]*\)".*/\1/p' "$agent_json")
	[ -n "$agent_token" ] && [ -n "$agent_id" ] || fail_step "admin response has no enroll token"
	cat >"$work/agent.yaml" <<YAML
server_url: "http://127.0.0.1:$server_port"
agent_name: "deploy-verify-node"
state_dir: "$work/agent-state"
output_dir: "$work/agent-certs"
check_interval: "6h"
jitter: "10m"
renew_before: "720h"
http_timeout: "30s"
files:
  key_mode: "0600"
  cert_mode: "0644"
  owner: ""
  keep_versions: 2
YAML
	"$installed_agent" enroll --config "$work/agent.yaml" --token "$agent_token" \
		>"$work/agent-enroll.log" 2>&1 || {
		cat "$work/agent-enroll.log" >&2
		fail_step "agent enroll failed"
	}
	"$installed_agent" once --config "$work/agent.yaml" >"$work/agent-once.log" 2>&1 || {
		cat "$work/agent-once.log" >&2
		fail_step "agent once failed"
	}
	if ! "$installed_agent" status --config "$work/agent.yaml" >"$work/agent-status.json" 2>"$work/agent-status.err"; then
		cat "$work/agent-status.err" >&2
		fail_step "agent status failed"
	fi
	grep -q '"version": *'"$renewed_version" "$work/agent-status.json" ||
		fail_step "agent did not install certificate version $renewed_version"
	privkey=$(find "$work/agent-certs" -name privkey.pem -print -quit)
	[ -n "$privkey" ] && [ -f "$privkey" ] || fail_step "agent did not write privkey.pem"
	mode=$(stat -c '%a' "$privkey" 2>/dev/null || stat -f '%Lp' "$privkey" 2>/dev/null || echo "")
	[ "$mode" = "600" ] || fail_step "agent privkey mode is $mode, want 600"
	if ! "$installed_agent" doctor --config "$work/agent.yaml" >"$work/agent-doctor.log" 2>&1; then
		cat "$work/agent-doctor.log" >&2
		fail_step "agent doctor failed"
	fi
	finish_step ok "enrolled $agent_id; v$renewed_version installed; privkey 0600"
fi

# ----------------------------------------------------------------- alerts
if [ "$skip_alerts" = 1 ]; then
	begin_step "alerts"
	finish_step ok "skipped by --skip-alerts"
else
	begin_step "alerts"
	ready=0
	for _ in $(seq 1 50); do
		if curl -fsS "http://127.0.0.1:$receiver_port/healthz" >/dev/null 2>&1; then
			ready=1
			break
		fi
		sleep 0.1
	done
	[ "$ready" = 1 ] || fail_step "alert receiver did not become healthy"
	"$installed_server" alert-test --url "http://127.0.0.1:$receiver_port/hook" \
		--severity critical --days-left 5 --domain "$domain" >"$work/alert-test.log" 2>&1 ||
		fail_step "alert-test delivery failed"
	stored=$(find "$work/receiver" -name 'alert-*.json' | wc -l | tr -d ' ')
	[ "$stored" -ge 1 ] || fail_step "receiver stored no alert payload"
	grep -q '"severity": *"critical"' "$work"/receiver/*.json || fail_step "receiver payload has no critical severity"
	finish_step ok "critical alert delivered to local receiver"
fi

# --------------------------------------------------------------- shutdown
begin_step "shutdown"
kill -TERM "$server_pid" 2>/dev/null || true
if ! wait "$server_pid" 2>/dev/null; then
	:
fi
server_pid=""
if [ -S "$admin_socket" ]; then
	fail_step "admin socket was not removed on shutdown"
fi
finish_step ok "graceful SIGTERM; socket removed"

write_report

if [ "$json_stdout" = 1 ]; then
	cat "$json_report"
else
	printf 'verify-deployment: OK — %s\n' "$version"
	printf '  report: %s\n' "$md_report"
	printf '  json:   %s\n' "$json_report"
	if [ "$auto_work" = 1 ] && [ "$keep" = 0 ]; then
		printf '  work:   removed (use --keep to inspect)\n'
	else
		printf '  work:   %s\n' "$work"
	fi
fi
exit 0
