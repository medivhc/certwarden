#!/usr/bin/env bash
# certwarden installer: systemd units, Caddy reverse proxy, permissions,
# versioned binaries, one-command upgrade/rollback, and a post-install doctor.
#
#   sudo deploy/install.sh install --domain warden.example.com
#   sudo deploy/install.sh upgrade --binary bin/warden-server
#   sudo deploy/install.sh rollback
#   sudo deploy/install.sh doctor
#
# Set CERTWARDEN_ROOT to stage the file layout under another directory (used by
# tests); systemd, user, and Caddy actions are skipped in that mode.
set -euo pipefail

prog=${0##*/}
repo_dir=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
root=${CERTWARDEN_ROOT:-}
root=${root%/}

# Defaults (override with flags or environment).
prefix=${PREFIX:-/usr/local}
bin_dir="$prefix/bin"
sbin_dir="$prefix/sbin"
lib_dir="$prefix/lib/certwarden"
versions_dir="$lib_dir/versions"
config_dir=${CONFIG_DIR:-/etc/certwarden}
data_dir=${DATA_DIR:-/var/lib/certwarden}
key_file=${KEY_FILE:-$config_dir/master.key}
server_config=${SERVER_CONFIG:-$config_dir/server.yaml}
agent_config=${AGENT_CONFIG:-$config_dir/agent.yaml}
backup_dir=${BACKUP_DIR:-/var/backups/certwarden}
staging_dir=${STAGING_DIR:-/var/backups/certwarden-staging}
systemd_dir=${SYSTEMD_DIR:-/etc/systemd/system}
ops_drill_dir=${OPS_DRILL_DIR:-/var/lib/certwarden-ops-drill}
ops_drill_env="$config_dir/ops-drill.env"
caddyfile=${CADDYFILE:-/etc/caddy/Caddyfile}
caddy_snippet=${CADDY_SNIPPET:-/etc/caddy/certwarden.caddy}

opt_server_binary=""
opt_agent_binary=""
opt_domain=""
opt_email=""
opt_caddy=1
opt_systemd=1
opt_start=1
opt_force=0
opt_dry_run=0
opt_keep=3
opt_to=""
opt_health_url=""
opt_skip_service_check=0
opt_ops_drill_timer=0

say() { printf '%s: %s\n' "$prog" "$*"; }
warn() { printf '%s: warning: %s\n' "$prog" "$*" >&2; }
die() { printf '%s: error: %s\n' "$prog" "$*" >&2; exit 1; }

# p maps a target path into the staging root, if one is configured.
p() { printf '%s%s' "$root" "$1"; }

run() {
	if [ "$opt_dry_run" = 1 ]; then
		{
			printf '+'
			printf ' %q' "$@"
			printf '\n'
		} >&2
		return 0
	fi
	"$@"
}

have() { command -v "$1" >/dev/null 2>&1; }

need_tools() {
	local tool
	for tool in install sha256sum realpath find sed awk; do
		have "$tool" || die "required tool missing: $tool"
	done
}

need_root() {
	if [ -n "$root" ] || [ "$opt_dry_run" = 1 ]; then
		return 0
	fi
	[ "$(id -u)" -eq 0 ] || die "must run as root (or set CERTWARDEN_ROOT for staging)"
}

usage() {
	cat <<EOF
usage: $prog <install|upgrade|rollback|doctor> [options]

commands:
  install    install binaries, config, master key, systemd units, Caddy snippet
  upgrade    switch to a new warden-server binary with backup and auto-rollback
  rollback   switch back to the previous (or --to) installed version
  doctor     verify installation artifacts and run warden-server doctor

options:
  --binary PATH          warden-server binary (default: <repo>/bin/warden-server)
  --agent-binary PATH    also install warden-agent
  --domain DOMAIN        public hostname for the Caddy snippet and public_url
  --email ADDRESS        optional ACME account e-mail for the Caddy snippet
  --no-caddy             do not write the Caddy snippet
  --no-systemd           do not install units or touch systemd
  --with-ops-drill-timer install and enable the monthly alert/rotation drill timer
                         (requires a source checkout at REPO_DIR in ops-drill.env)
  --no-start             enable units but do not start services
  --force                overwrite an existing server.yaml / agent.yaml
  --keep N               number of old binary versions to retain (default 3)
  --to VERSION           rollback target (version or version-file name)
  --health-url URL       post-upgrade HTTP health check
  --skip-service-check   do not require the unit to be active after upgrade
  --prefix DIR           install prefix (default /usr/local)
  --data-dir DIR         data directory (default /var/lib/certwarden)
  --backup-dir DIR       backup directory (default /var/backups/certwarden)
  --caddyfile PATH       Caddyfile to import the snippet from
  --dry-run              print actions without changing the system
  -h, --help             show this help
EOF
}

parse_flags() {
	while [ $# -gt 0 ]; do
		case "$1" in
		--binary) opt_server_binary=${2:?}; shift 2 ;;
		--agent-binary) opt_agent_binary=${2:?}; shift 2 ;;
		--domain) opt_domain=${2:?}; shift 2 ;;
		--email) opt_email=${2:?}; shift 2 ;;
		--no-caddy) opt_caddy=0; shift ;;
		--no-systemd) opt_systemd=0; shift ;;
		--with-ops-drill-timer) opt_ops_drill_timer=1; shift ;;
		--no-start) opt_start=0; shift ;;
		--force) opt_force=1; shift ;;
		--keep) opt_keep=${2:?}; shift 2 ;;
		--to) opt_to=${2:?}; shift 2 ;;
		--health-url) opt_health_url=${2:?}; shift 2 ;;
		--skip-service-check) opt_skip_service_check=1; shift ;;
		--prefix) prefix=$2; shift 2; bin_dir="$prefix/bin"; sbin_dir="$prefix/sbin"; lib_dir="$prefix/lib/certwarden"; versions_dir="$lib_dir/versions" ;;
		--data-dir) data_dir=$2; shift 2 ;;
		--backup-dir) backup_dir=$2; shift 2 ;;
		--caddyfile) caddyfile=$2; shift 2 ;;
		--dry-run) opt_dry_run=1; shift ;;
		-h|--help) usage; exit 0 ;;
		*) die "unknown option: $1 (try --help)" ;;
		esac
	done
}

# install_file copies src to dst with mode/owner, creating parent directories.
install_file() {
	local src=$1 dst=$2 mode=$3 owner=${4:-}
	run mkdir -p "$(dirname "$(p "$dst")")"
	if [ -n "$owner" ] && [ -z "$root" ]; then
		run install -m "$mode" -o "${owner%%:*}" -g "${owner##*:}" "$src" "$(p "$dst")"
	else
		run install -m "$mode" "$src" "$(p "$dst")"
	fi
}

# write_file reads content from stdin and writes it atomically-ish with mode.
write_file() {
	local dst=$1 mode=$2 owner=${3:-}
	if [ "$opt_dry_run" = 1 ]; then
		say "would write $dst ($mode)"
		cat >/dev/null
		return 0
	fi
	mkdir -p "$(dirname "$(p "$dst")")"
	local tmp
	tmp=$(mktemp)
	cat >"$tmp"
	install -m "$mode" "$tmp" "$(p "$dst")"
	rm -f "$tmp"
	if [ -n "$owner" ] && [ -z "$root" ]; then
		chown "$owner" "$(p "$dst")"
	fi
}

write_marker() {
	local name=$1 value=$2
	run install -d -m 0755 "$(p "$lib_dir")"
	if [ "$opt_dry_run" = 1 ]; then
		say "would record $name = $value"
		return 0
	fi
	printf '%s\n' "$value" >"$(p "$lib_dir/$name")"
}

# marker_value prints a recorded binary path (default: NAME.current).
marker_value() {
	local name=$1 file
	case "$name" in
	*.current|*.previous) ;;
	*) name="$name.current" ;;
	esac
	file=$(p "$lib_dir/$name")
	if [ -f "$file" ]; then
		head -n 1 "$file"
	fi
}

binary_version() { "$1" version 2>/dev/null | awk 'NR==1 {print $2}'; }

# deploy_version installs src as an immutable versioned file and prints the
# target path (without the staging root).
deploy_version() {
	local src=$1 name=$2 ver sum base target
	ver=$(binary_version "$src")
	[ -n "$ver" ] || die "cannot read version from $src"
	sum=$(sha256sum "$src" | cut -c1-12)
	base="${name}-${ver}-${sum}"
	target="$versions_dir/$base"
	install_file "$src" "$target" 0755 root:root
	printf '%s' "$target"
}

# link_binary points the public path at a versioned file using a relative
# symlink so the layout stays valid inside CERTWARDEN_ROOT.
link_binary() {
	local name=$1 target=$2 rel
	rel=$(realpath -m --relative-to="$(p "$bin_dir")" "$(p "$target")")
	run install -d -m 0755 "$(p "$bin_dir")"
	run ln -sfn "$rel" "$(p "$bin_dir/$name")"
}

resolve_target() {
	local name=$1 want=$2 explicit=$3
	if [ -n "$explicit" ]; then
		if [ -f "$(p "$versions_dir/$explicit")" ]; then
			printf '%s' "$versions_dir/$explicit"
			return 0
		fi
		local match
		match=$(find "$(p "$versions_dir")" -maxdepth 1 -type f -name "$name-$explicit*" | sort | tail -n 1)
		[ -n "$match" ] || die "no installed $name version matches '$explicit'"
		printf '%s' "${match#"$root"}"
		return 0
	fi
	marker_value "$name.previous"
}

create_user() {
	[ -z "$root" ] || return 0
	if [ "$opt_dry_run" = 1 ]; then
		return 0
	fi
	getent group certwarden >/dev/null 2>&1 || run groupadd --system certwarden
	id certwarden >/dev/null 2>&1 || run useradd --system --gid certwarden \
		--home-dir "$data_dir" --shell /usr/sbin/nologin certwarden
}

make_dirs() {
	local dirs=(
		"$config_dir:0750:root:certwarden"
		"$config_dir/secrets:0700:root:root"
		"$data_dir:0750:certwarden:certwarden"
		"$backup_dir:0700:root:root"
		"$staging_dir:0700:root:root"
		"$lib_dir:0755:root:root"
		"$versions_dir:0755:root:root"
		"$sbin_dir:0755:root:root"
	)
	if [ -n "$opt_agent_binary" ]; then
		dirs+=("$config_dir/certs:0755:root:root" "/var/lib/certwarden-agent:0700:root:root")
	fi
	local entry dir mode owner
	for entry in "${dirs[@]}"; do
		IFS=: read -r dir mode owner <<<"$entry"
		if [ -n "$root" ] || [ "$opt_dry_run" = 1 ]; then
			run install -d -m "$mode" "$(p "$dir")"
		else
			run install -d -m "$mode" -o "${owner%%:*}" -g "${owner##*:}" "$(p "$dir")"
		fi
	done
}

install_master_key() {
	if [ -f "$(p "$key_file")" ]; then
		run chmod 0600 "$(p "$key_file")"
		if [ -z "$root" ] && [ "$opt_dry_run" = 0 ]; then
			chown root:root "$(p "$key_file")"
		fi
		say "keeping existing master key $key_file"
		return 0
	fi
	say "generating a new master key at $key_file"
	if [ "$opt_dry_run" = 1 ]; then
		say "would generate 32 random bytes (base64) into $key_file"
		return 0
	fi
	(umask 077; head -c 32 /dev/urandom | base64 >"$(p "$key_file")")
	chmod 0600 "$(p "$key_file")"
	if [ -z "$root" ]; then
		chown root:root "$(p "$key_file")"
	fi
}

render_server_config() {
	local src="$repo_dir/deploy/examples/server.yaml" tmp listen
	[ -f "$src" ] || die "missing $src"
	tmp=$(mktemp)
	cp "$src" "$tmp"
	listen="0.0.0.0:8443"
	if [ "$opt_caddy" = 1 ]; then
		listen="127.0.0.1:8443"
	fi
	sed -i \
		-e "s|listen: \"0.0.0.0:8443\"|listen: \"$listen\"|" \
		-e "s|public_url: \"https://warden.example.com\"|public_url: \"https://${opt_domain:-warden.example.com}\"|" \
		-e "s|data_dir: \"/var/lib/certwarden\"|data_dir: \"$data_dir\"|" \
		-e "s|admin_socket: \"/var/lib/certwarden/admin.sock\"|admin_socket: \"$data_dir/admin.sock\"|" \
		-e "s|dir: \"/var/lib/certwarden/dashboard\"|dir: \"$data_dir/dashboard\"|" \
		"$tmp"
	install_file "$tmp" "$server_config" 0640 root:certwarden
	rm -f "$tmp"
}

render_agent_config() {
	local src="$repo_dir/deploy/examples/agent.yaml" tmp
	[ -f "$src" ] || die "missing $src"
	tmp=$(mktemp)
	cp "$src" "$tmp"
	if [ -n "$opt_domain" ]; then
		sed -i \
			-e "s|server_url: \"https://warden.example.com:8443\"|server_url: \"https://$opt_domain\"|" \
			-e "s|server_name: \"warden.example.com\"|server_name: \"$opt_domain\"|" \
			"$tmp"
	fi
	install_file "$tmp" "$agent_config" 0640 root:root
	rm -f "$tmp"
}

backup_existing() {
	local file=$1
	[ -f "$(p "$file")" ] || return 0
	local stamp
	stamp=$(date -u +%Y%m%dT%H%M%SZ)
	run cp -a "$(p "$file")" "$(p "$file").bak.$stamp"
	say "backed up $file to $file.bak.$stamp"
}

install_configs() {
	if [ -f "$(p "$server_config")" ] && [ "$opt_force" = 0 ]; then
		say "keeping existing $server_config (use --force to overwrite)"
	else
		if [ -f "$(p "$server_config")" ]; then
			backup_existing "$server_config"
		fi
		render_server_config
	fi
	if [ -n "$opt_agent_binary" ]; then
		if [ -f "$(p "$agent_config")" ] && [ "$opt_force" = 0 ]; then
			say "keeping existing $agent_config (use --force to overwrite)"
		else
			if [ -f "$(p "$agent_config")" ]; then
				backup_existing "$agent_config"
			fi
			render_agent_config
		fi
	fi
}

install_env_files() {
	local backup_env="$config_dir/backup.env" drill_env="$config_dir/restore-drill.env" lifecycle_env="$config_dir/drill.env" corruption_env="$config_dir/backup-corruption.env"
	if [ ! -f "$(p "$backup_env")" ]; then
		{
			printf 'DATA_DIR=%s\n' "$data_dir"
			printf 'STAGING_DIR=%s\n' "$staging_dir"
			printf 'BACKUP_DIR=%s\n' "$backup_dir"
			printf 'RETENTION_DAYS=400\n'
			printf 'WARDEN_SERVER_BIN=%s/warden-server\n' "$bin_dir"
			printf 'AGE_RECIPIENT_FILE=%s/backup-recipient.txt\n' "$config_dir"
			printf 'ALLOW_UNENCRYPTED=0\n'
		} | write_file "$backup_env" 0600 root:root
	else
		say "keeping existing $backup_env"
	fi
	if [ ! -f "$(p "$drill_env")" ]; then
		{
			printf 'BACKUP_DIR=%s\n' "$backup_dir"
			printf 'STAGING_DIR=%s\n' "$staging_dir"
			printf 'REPORT_DIR=%s/drills\n' "$backup_dir"
			printf 'RETENTION_DAYS=400\n'
			printf 'MASTER_KEY=%s\n' "$key_file"
			printf 'WARDEN_SERVER_BIN=%s/warden-server\n' "$bin_dir"
			printf 'ALLOW_EXPIRED=0\n'
		} | write_file "$drill_env" 0600 root:root
	else
		say "keeping existing $drill_env"
	fi
	if [ ! -f "$(p "$lifecycle_env")" ]; then
		{
			printf 'DRILL_ROOT=%s-drill\n' "$data_dir"
			printf 'REPORT_DIR=%s-drill/reports\n' "$data_dir"
			printf 'RETENTION_RUNS=8\n'
			printf 'WARDEN_SERVER_BIN=%s/warden-server\n' "$bin_dir"
			printf 'DRILL_DOMAIN=drill.certwarden.internal\n'
			printf 'LOCK_FILE=/run/lock/certwarden-drill.lock\n'
		} | write_file "$lifecycle_env" 0600 root:root
	else
		say "keeping existing $lifecycle_env"
	fi
	if [ ! -f "$(p "$corruption_env")" ]; then
		{
			printf 'DRILL_ROOT=%s-backup-corruption\n' "$data_dir"
			printf 'REPORT_DIR=%s-backup-corruption/reports\n' "$data_dir"
			printf 'RETENTION_RUNS=8\n'
			printf 'WARDEN_SERVER_BIN=%s/warden-server\n' "$bin_dir"
			printf 'DRILL_DOMAIN=drill.certwarden.internal\n'
			printf 'MAX_BYTES=1024\n'
			printf 'LOCK_FILE=/run/lock/certwarden-backup-corruption.lock\n'
			printf 'DRILL_SCRIPT=%s/certwarden-backup-corruption.sh\n' "$sbin_dir"
			printf 'DRILL_TIMEOUT=1800\n'
		} | write_file "$corruption_env" 0600 root:root
	else
		say "keeping existing $corruption_env"
	fi
	if [ "$opt_ops_drill_timer" = 1 ]; then
		if [ ! -f "$(p "$ops_drill_env")" ]; then
			{
				printf 'REPO_DIR=%s\n' "$repo_dir"
				printf 'REPORT_DIR=%s/reports\n' "$ops_drill_dir"
				printf 'RETENTION_RUNS=8\n'
				printf 'PROFILE=quick\n'
				printf 'SKIP_BENCH=1\n'
				printf 'WARDEN_SERVER_BIN=%s/warden-server\n' "$bin_dir"
				printf 'GO=go\n'
				printf 'LOCK_FILE=/run/lock/certwarden-ops-drill.lock\n'
			} | write_file "$ops_drill_env" 0600 root:root
		else
			say "keeping existing $ops_drill_env"
		fi
	fi
}

install_scripts() {
	install_file "$repo_dir/deploy/scripts/certwarden-backup.sh" "$sbin_dir/certwarden-backup.sh" 0750 root:root
	install_file "$repo_dir/deploy/scripts/certwarden-restore-drill.sh" "$sbin_dir/certwarden-restore-drill.sh" 0750 root:root
	install_file "$repo_dir/deploy/scripts/certwarden-drill.sh" "$sbin_dir/certwarden-drill.sh" 0750 root:root
	install_file "$repo_dir/scripts/drill-backup-corruption.sh" "$sbin_dir/certwarden-backup-corruption.sh" 0750 root:root
	install_file "$repo_dir/deploy/scripts/certwarden-backup-corruption-drill.sh" "$sbin_dir/certwarden-backup-corruption-drill.sh" 0750 root:root
	if [ "$opt_ops_drill_timer" = 1 ]; then
		install_file "$repo_dir/deploy/scripts/certwarden-ops-drill.sh" "$sbin_dir/certwarden-ops-drill.sh" 0750 root:root
	fi
}

install_unit() {
	local src=$1 dst tmp
	src="$repo_dir/deploy/systemd/$1"
	dst="$systemd_dir/$1"
	[ -f "$src" ] || die "missing $src"
	if [ "$prefix" != "/usr/local" ]; then
		tmp=$(mktemp)
		sed "s|/usr/local|$prefix|g" "$src" >"$tmp"
		install_file "$tmp" "$dst" 0644 root:root
		rm -f "$tmp"
	else
		install_file "$src" "$dst" 0644 root:root
	fi
}

install_units() {
	[ "$opt_systemd" = 1 ] || return 0
	install_unit certwarden-server.service
	install_unit certwarden-backup.service
	install_unit certwarden-backup.timer
	install_unit certwarden-restore-drill.service
	install_unit certwarden-restore-drill.timer
	install_unit certwarden-drill.service
	install_unit certwarden-drill.timer
	if [ "$opt_ops_drill_timer" = 1 ]; then
		install_unit certwarden-ops-drill.service
		install_unit certwarden-ops-drill.timer
	fi
	if [ -n "$opt_agent_binary" ]; then
		install_unit certwarden-agent.service
	fi
	if [ -z "$root" ] && [ "$opt_dry_run" = 0 ] && have systemctl; then
		run systemctl daemon-reload
	fi
}

enable_units() {
	[ "$opt_systemd" = 1 ] || return 0
	if [ -n "$root" ]; then
		say "staged units under $systemd_dir; systemctl skipped (CERTWARDEN_ROOT)"
		return 0
	fi
	have systemctl || { warn "systemctl not found; units were installed but not enabled"; return 0; }
	local units=(certwarden-server.service certwarden-backup.timer certwarden-restore-drill.timer certwarden-drill.timer)
	if [ "$opt_ops_drill_timer" = 1 ]; then
		units+=(certwarden-ops-drill.timer)
	fi
	if [ -n "$opt_agent_binary" ]; then
		units+=(certwarden-agent.service)
	fi
	local unit
	for unit in "${units[@]}"; do
		if [ "$opt_start" = 1 ]; then
			run systemctl enable --now "$unit" || warn "failed to enable/start $unit"
		else
			run systemctl enable "$unit" || warn "failed to enable $unit"
		fi
	done
	if [ "$opt_start" = 1 ] && ! systemctl is-active --quiet certwarden-server.service; then
		warn "certwarden-server.service is not active; run '$prog doctor' after fixing the service"
	fi
}

install_caddy() {
	[ "$opt_caddy" = 1 ] || return 0
	if [ -z "$opt_domain" ]; then
		warn "no --domain supplied; skipping Caddy configuration"
		return 0
	fi
	local src="$repo_dir/deploy/caddy/certwarden.caddy" tmp backup="" created=0
	[ -f "$src" ] || die "missing $src"
	tmp=$(mktemp)
	awk -v domain="$opt_domain" -v email="$opt_email" '
		/__TLS_EMAIL__/ {
			if (email != "") {
				print "\ttls {"
				print "\t\temail " email
				print "\t}"
			}
			next
		}
		{ gsub(/__DOMAIN__/, domain); print }
	' "$src" >"$tmp"
	install_file "$tmp" "$caddy_snippet" 0644 root:root
	rm -f "$tmp"

	if [ ! -f "$(p "$caddyfile")" ]; then
		created=1
		{
			printf '# certwarden managed include\n'
			printf 'import %s\n' "$caddy_snippet"
		} | write_file "$caddyfile" 0644 root:root
	elif ! grep -Fxq "import $caddy_snippet" "$(p "$caddyfile")"; then
		backup="$(p "$caddyfile").certwarden.bak.$(date -u +%Y%m%dT%H%M%SZ)"
		run cp -a "$(p "$caddyfile")" "$backup"
		if [ "$opt_dry_run" = 1 ]; then
			say "would add 'import $caddy_snippet' to $caddyfile"
		else
			printf '\n# certwarden managed include\nimport %s\n' "$caddy_snippet" >>"$(p "$caddyfile")"
		fi
	fi

	if [ -n "$root" ] || [ "$opt_dry_run" = 1 ]; then
		say "Caddy validate/reload skipped (staging or dry-run)"
		return 0
	fi
	if have caddy; then
		if ! run caddy validate --config "$caddyfile" --adapter caddyfile >/dev/null 2>&1; then
			if [ "$created" = 1 ]; then
				rm -f "$(p "$caddyfile")"
			elif [ -n "$backup" ]; then
				cp -a "$backup" "$(p "$caddyfile")"
			fi
			die "caddy validate failed; Caddyfile restored"
		fi
		if have systemctl && systemctl is-active --quiet caddy; then
			run systemctl reload caddy || warn "failed to reload caddy"
		else
			say "caddy is installed but not active; start it when ready"
		fi
	else
		warn "caddy binary not found; snippet installed at $caddy_snippet"
	fi
}

prune_versions() {
	local name=$1 current previous file keep=0
	current=$(basename "$(marker_value "$name")" 2>/dev/null || true)
	previous=$(basename "$(marker_value "$name.previous")" 2>/dev/null || true)
	[ -d "$(p "$versions_dir")" ] || return 0
	while IFS= read -r file; do
		[ -n "$file" ] || continue
		if [ "$file" = "$current" ] || [ "$file" = "$previous" ]; then
			continue
		fi
		keep=$((keep + 1))
		if [ "$keep" -gt "$opt_keep" ]; then
			run rm -f "$(p "$versions_dir/$file")"
		fi
	done < <(find "$(p "$versions_dir")" -maxdepth 1 -type f -name "$name-*" -printf '%T@ %f\n' | sort -rn | awk '{print $2}')
}

run_as_certwarden() {
	if [ -z "$root" ] && [ "$opt_dry_run" = 0 ] && [ "$(id -u)" -eq 0 ] && id certwarden >/dev/null 2>&1; then
		run runuser -u certwarden -- "$@"
	else
		run "$@"
	fi
}

restart_server() {
	if [ -n "$root" ] || [ "$opt_dry_run" = 1 ] || ! have systemctl; then
		say "systemctl restart skipped (staging, dry-run, or no systemd)"
		return 0
	fi
	run systemctl restart certwarden-server.service
}

server_active() {
	if [ -n "$root" ] || [ "$opt_dry_run" = 1 ] || ! have systemctl; then
		return 1
	fi
	systemctl is-active --quiet certwarden-server.service
}

# gate_binary verifies that a newly deployed binary can read the live data
# directory. It is the hard gate before an upgrade is accepted.
gate_binary() {
	local bin=$1
	local verify_args=(verify --data-dir "$(p "$data_dir")")
	if [ -f "$(p "$key_file")" ]; then
		verify_args+=(--master-key "$(p "$key_file")")
	fi
	if [ -f "$(p "$data_dir/certwarden.db")" ]; then
		if ! run "$(p "$bin")" "${verify_args[@]}" >/dev/null; then
			return 1
		fi
	else
		warn "database not initialized; skipping verify gate"
	fi
	if [ -n "$opt_health_url" ]; then
		local i
		for i in 1 2 3 4 5; do
			if have curl && curl -fsS --max-time 3 "$opt_health_url" >/dev/null 2>&1; then
				return 0
			fi
			sleep 2
		done
		warn "health check failed: $opt_health_url"
		return 1
	fi
	return 0
}

install_binaries() {
	local target current
	target=$(deploy_version "$opt_server_binary" warden-server)
	current=$(marker_value warden-server || true)
	if [ -n "$current" ] && [ "$current" != "$target" ]; then
		write_marker warden-server.previous "$current"
	fi
	write_marker warden-server.current "$target"
	link_binary warden-server "$target"
	say "installed warden-server $(binary_version "$opt_server_binary") at $target"

	if [ -n "$opt_agent_binary" ]; then
		target=$(deploy_version "$opt_agent_binary" warden-agent)
		current=$(marker_value warden-agent || true)
		if [ -n "$current" ] && [ "$current" != "$target" ]; then
			write_marker warden-agent.previous "$current"
		fi
		write_marker warden-agent.current "$target"
		link_binary warden-agent "$target"
		say "installed warden-agent $(binary_version "$opt_agent_binary") at $target"
	fi
}

cmd_install() {
	need_root
	need_tools
	[ -n "$opt_server_binary" ] || opt_server_binary="$repo_dir/bin/warden-server"
	[ -x "$opt_server_binary" ] || die "warden-server binary not executable: $opt_server_binary (run make build)"
	if [ -n "$opt_agent_binary" ]; then
		[ -x "$opt_agent_binary" ] || die "warden-agent binary not executable: $opt_agent_binary"
	fi
	create_user
	make_dirs
	install_master_key
	install_configs
	install_binaries
	install_scripts
	install_env_files
	install_units
	install_caddy
	if [ -z "$opt_domain" ]; then
		warn "no --domain supplied; server.yaml still contains the placeholder public_url"
	fi
	run_as_certwarden "$(p "$bin_dir/warden-server")" migrate --data-dir "$(p "$data_dir")"
	enable_units
	say "install complete; run '$prog doctor' to validate"
}

cmd_upgrade() {
	need_root
	need_tools
	[ -n "$opt_server_binary" ] || opt_server_binary="$repo_dir/bin/warden-server"
	[ -x "$opt_server_binary" ] || die "new warden-server binary not executable: $opt_server_binary"
	local current target new_sum cur_sum
	current=$(marker_value warden-server || true)
	[ -n "$current" ] || die "no installed warden-server; run '$prog install' first"
	[ -x "$(p "$current")" ] || die "current binary missing: $current"
	new_sum=$(sha256sum "$opt_server_binary" | cut -c1-12)
	cur_sum=$(sha256sum "$(p "$current")" | cut -c1-12)
	if [ "$new_sum" = "$cur_sum" ]; then
		say "binary is already current ($(basename "$current"))"
		return 0
	fi

	if [ -n "$opt_health_url" ]; then
		have curl || die "--health-url requires curl"
	fi
	if [ -f "$(p "$data_dir/certwarden.db")" ]; then
		local backup="$backup_dir/pre-upgrade-$(date -u +%Y%m%dT%H%M%SZ).tar.gz"
		run install -d -m 0700 "$(p "$backup_dir")"
		say "creating pre-upgrade backup $backup"
		# Run as root: the backup directory is 0700 root:root and the master
		# key is intentionally unreadable by the service account.
		run "$(p "$current")" backup --data-dir "$(p "$data_dir")" --out "$(p "$backup")"
	fi

	target=$(deploy_version "$opt_server_binary" warden-server)
	write_marker warden-server.previous "$current"
	write_marker warden-server.current "$target"
	link_binary warden-server "$target"
	say "switched warden-server to $(basename "$target")"

	local was_active=0
	if server_active; then
		was_active=1
	fi
	if ! restart_server; then
		rollback_to "$current" "service restart failed"
		return 1
	fi
	if ! gate_binary "$target"; then
		rollback_to "$current" "post-upgrade verify failed"
		return 1
	fi
	if [ "$was_active" = 1 ] && [ "$opt_skip_service_check" = 0 ]; then
		local i
		for i in 1 2 3 4 5; do
			if server_active; then
				break
			fi
			sleep 1
		done
		if ! server_active; then
			rollback_to "$current" "service did not become active"
			return 1
		fi
	fi
	prune_versions warden-server
	say "upgrade complete: $(basename "$current") -> $(basename "$target")"
}

rollback_to() {
	local target=$1 reason=$2 current
	current=$(marker_value warden-server || true)
	warn "rolling back to $(basename "$target"): $reason"
	write_marker warden-server.previous "${current:-$target}"
	write_marker warden-server.current "$target"
	link_binary warden-server "$target"
	if ! restart_server; then
		warn "service restart failed during rollback; inspect 'systemctl status certwarden-server'"
	fi
	if ! gate_binary "$target"; then
		warn "rollback target failed verify; manual intervention required"
	fi
}

cmd_rollback() {
	need_root
	need_tools
	local target
	target=$(resolve_target warden-server "$opt_to" "$opt_to")
	[ -n "$target" ] || die "no previous version recorded; use --to VERSION"
	[ -x "$(p "$target")" ] || die "rollback binary missing: $target"
	local current
	current=$(marker_value warden-server || true)
	write_marker warden-server.previous "${current:-$target}"
	write_marker warden-server.current "$target"
	link_binary warden-server "$target"
	say "switched warden-server to $(basename "$target")"
	restart_server || die "service restart failed; inspect 'systemctl status certwarden-server'"
	gate_binary "$target" || die "rollback target failed verify"
	prune_versions warden-server
	say "rollback complete"
}

cmd_doctor() {
	local fails=0 warns=0 server_bin="$bin_dir/warden-server"
	pass() { printf '  [PASS] %s\n' "$*"; }
	warn_check() { printf '  [WARN] %s\n' "$*"; warns=$((warns + 1)); }
	fail_check() { printf '  [FAIL] %s\n' "$*"; fails=$((fails + 1)); }

	printf '%s: doctor\n' "$prog"

	if [ -x "$(p "$server_bin")" ]; then
		pass "binary $server_bin ($("$(p "$server_bin")" version 2>/dev/null | awk '{print $2}'))"
	else
		fail_check "binary missing or not executable: $server_bin"
	fi

	local current previous
	current=$(marker_value warden-server || true)
	previous=$(marker_value warden-server.previous || true)
	if [ -n "$current" ] && [ -x "$(p "$current")" ]; then
		pass "current version $(basename "$current")"
	else
		fail_check "current version marker is missing or stale"
	fi
	if [ -n "$previous" ] && [ -x "$(p "$previous")" ]; then
		pass "rollback version $(basename "$previous")"
	else
		warn_check "no rollback version recorded yet"
	fi

	local dir
	for dir in "$config_dir" "$data_dir" "$backup_dir"; do
		if [ ! -d "$(p "$dir")" ]; then
			fail_check "directory missing: $dir"
			continue
		fi
		local mode
		mode=$(stat -c '%a' "$(p "$dir")")
		local num=$((8#$mode))
		if [ $((num & 8#002)) -ne 0 ]; then
			fail_check "$dir is world-writable ($mode)"
		elif [ $((num & 8#020)) -ne 0 ] && [ "$dir" != "$data_dir" ]; then
			warn_check "$dir is group-writable ($mode)"
		else
			pass "$dir permissions $mode"
		fi
		if [ -z "$root" ] && [ "$dir" = "$data_dir" ]; then
			if id certwarden >/dev/null 2>&1 && runuser -u certwarden -- test -w "$data_dir" 2>/dev/null; then
				pass "certwarden can write $data_dir"
			else
				fail_check "certwarden cannot write $data_dir"
			fi
		fi
	done

	if [ -f "$(p "$key_file")" ]; then
		local kmode
		kmode=$(stat -c '%a' "$(p "$key_file")")
		local knum=$((8#$kmode))
		if [ $((knum & 8#077)) -ne 0 ]; then
			warn_check "master key permissions $kmode (recommend 0600)"
		else
			pass "master key permissions $kmode"
		fi
	else
		fail_check "master key missing: $key_file"
	fi

	if [ -f "$(p "$server_config")" ]; then
		pass "config $server_config"
	else
		fail_check "config missing: $server_config"
	fi

	local unit
	for unit in certwarden-server.service certwarden-backup.service certwarden-backup.timer certwarden-restore-drill.service certwarden-restore-drill.timer; do
		if [ -f "$(p "$systemd_dir/$unit")" ]; then
			pass "unit $unit"
		else
			fail_check "unit missing: $systemd_dir/$unit"
		fi
	done
	if [ "$opt_ops_drill_timer" = 1 ]; then
		for unit in certwarden-ops-drill.service certwarden-ops-drill.timer; do
			if [ -f "$(p "$systemd_dir/$unit")" ]; then
				pass "unit $unit"
			else
				fail_check "unit missing: $systemd_dir/$unit"
			fi
		done
		if [ -x "$(p "$sbin_dir/certwarden-ops-drill.sh")" ]; then
			pass "script $sbin_dir/certwarden-ops-drill.sh"
		else
			fail_check "script missing or not executable: $sbin_dir/certwarden-ops-drill.sh"
		fi
	fi

	local script
	for script in "$sbin_dir/certwarden-backup.sh" "$sbin_dir/certwarden-restore-drill.sh" \
		"$sbin_dir/certwarden-backup-corruption.sh" "$sbin_dir/certwarden-backup-corruption-drill.sh"; do
		if [ -x "$(p "$script")" ]; then
			pass "script $script"
		else
			fail_check "script missing or not executable: $script"
		fi
	done

	if [ -z "$root" ] && have systemctl; then
		if systemctl is-enabled --quiet certwarden-backup.timer 2>/dev/null; then
			pass "certwarden-backup.timer enabled"
		else
			warn_check "certwarden-backup.timer is not enabled"
		fi
		if systemctl is-enabled --quiet certwarden-restore-drill.timer 2>/dev/null; then
			pass "certwarden-restore-drill.timer enabled"
		else
			warn_check "certwarden-restore-drill.timer is not enabled"
		fi
		if systemctl is-active --quiet certwarden-server.service 2>/dev/null; then
			pass "certwarden-server.service active"
		else
			warn_check "certwarden-server.service is not active"
		fi
	fi

	if [ -f "$(p "$caddy_snippet")" ]; then
		if grep -Fq "import $caddy_snippet" "$(p "$caddyfile")" 2>/dev/null; then
			pass "Caddy imports $caddy_snippet"
		else
			warn_check "Caddyfile does not import $caddy_snippet"
		fi
		if [ -z "$root" ] && have caddy; then
			if caddy validate --config "$caddyfile" --adapter caddyfile >/dev/null 2>&1; then
				pass "caddy validate"
			else
				fail_check "caddy validate failed"
			fi
		fi
	else
		warn_check "Caddy snippet not installed: $caddy_snippet"
	fi

	if [ -d "$(p "$data_dir")" ]; then
		local free_mb
		free_mb=$(df -Pm "$(p "$data_dir")" 2>/dev/null | awk 'NR==2 {print $4}')
		if [ -n "${free_mb:-}" ]; then
			if [ "$free_mb" -lt 512 ]; then
				fail_check "only ${free_mb} MiB free on $data_dir"
			elif [ "$free_mb" -lt 2048 ]; then
				warn_check "${free_mb} MiB free on $data_dir (recommend 2 GiB)"
			else
				pass "${free_mb} MiB free on $data_dir"
			fi
		fi
	fi

	if [ -x "$(p "$server_bin")" ] && [ "$opt_dry_run" = 0 ]; then
		local args=(doctor --data-dir "$(p "$data_dir")" --master-key "$(p "$key_file")" --backup-dir "$(p "$backup_dir")")
		if [ -f "$(p "$server_config")" ]; then
			args+=(--config "$(p "$server_config")")
		fi
		if "$(p "$server_bin")" "${args[@]}"; then
			pass "warden-server doctor"
		else
			fail_check "warden-server doctor reported problems"
		fi
	fi

	printf '%s: %d failure(s), %d warning(s)\n' "$prog" "$fails" "$warns"
	[ "$fails" -eq 0 ]
}

main() {
	[ $# -gt 0 ] || { usage; exit 2; }
	local cmd=$1
	shift
	case "$cmd" in
	-h|--help|help) usage; exit 0 ;;
	install|upgrade|rollback|doctor) ;;
	*) die "unknown command: $cmd (try --help)" ;;
	esac
	parse_flags "$@"
	need_root
	case "$cmd" in
	install) cmd_install ;;
	upgrade) cmd_upgrade ;;
	rollback) cmd_rollback ;;
	doctor) cmd_doctor ;;
	esac
}

main "$@"
