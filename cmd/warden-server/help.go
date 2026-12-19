package main

import (
	"flag"

	"github.com/medivhc/certwarden/internal/cliui"
)

var reservedServerCommands = []string{
	"keys", "dns", "domain", "agent", "issue", "order", "cert",
}

type commandSpec struct {
	summary     string
	usage       []string
	description []string
	examples    []cliui.Example
	notes       []string
}

var serverCommandSpecs = map[string]commandSpec{
	"serve": {
		summary: "run the HTTP server and distribution API",
		usage:   []string{"warden-server serve [--config FILE] [--master-key FILE]"},
		description: []string{
			"Start the central API server: agent enrollment and certificate distribution",
			"over the network, plus the admin API on a local Unix socket.",
			"When acme.cas is configured, serve also registers ACME accounts, runs",
			"the order worker, and schedules renewals. Without acme.cas it serves",
			"pre-issued certificates only.",
		},
		examples: []cliui.Example{{
			Comment: "start with the packaged configuration",
			Command: "warden-server serve --config /etc/certwarden/server.yaml",
		}},
		notes: []string{"Systemd unit and reverse-proxy setup are documented in docs/DEPLOY.md."},
	},
	"migrate": {
		summary: "create or upgrade the SQLite schema",
		usage:   []string{"warden-server migrate [--data-dir DIR] [--db PATH]"},
		description: []string{
			"Open the certwarden database and apply any pending schema migrations.",
			"The command is idempotent; running it again on an up-to-date database is safe.",
		},
		examples: []cliui.Example{{
			Comment: "migrate the production data directory",
			Command: "sudo -u certwarden warden-server migrate --data-dir /var/lib/certwarden",
		}},
	},
	"version": {
		summary: "print the build version",
		usage:   []string{"warden-server version", "warden-server --version"},
		description: []string{
			"Print the version injected at build time with -ldflags.",
		},
		examples: []cliui.Example{{Command: "warden-server version"}},
	},
	"help": {
		summary: "show help for a command",
		usage:   []string{"warden-server help [command]"},
		description: []string{
			"Print the command overview, or the full usage, flags, and examples for one command.",
		},
		examples: []cliui.Example{
			{Command: "warden-server help"},
			{Command: "warden-server help backup"},
		},
	},
	"backup": {
		summary: "create a consistent backup archive",
		usage:   []string{"warden-server backup --out FILE [--data-dir DIR] [--db PATH]"},
		description: []string{
			"Capture a consistent SQLite snapshot together with certificate versions,",
			"ACME account material, and token signing keys.",
			"The master key is intentionally excluded and must be backed up separately.",
		},
		examples: []cliui.Example{{
			Comment: "write a timestamped archive as the service user",
			Command: "sudo -u certwarden warden-server backup \\\n" +
				"  --data-dir /var/lib/certwarden \\\n" +
				"  --out /var/backups/certwarden/certwarden-$(date -u +%Y%m%dT%H%M%SZ).tar.gz",
		}},
		notes: []string{"Progress is written to stderr; the result summary is written to stdout."},
	},
	"verify": {
		summary: "verify database, certificate, and key integrity",
		usage: []string{
			"warden-server verify [--data-dir DIR] [--master-key FILE] [--json]",
			"                       [--skip-key-check] [--allow-expired]",
		},
		description: []string{
			"Check SQLite integrity, schema version, certificate fingerprints and SANs,",
			"private-key decryption, fullchain signatures, and certificate validity.",
			"Any hard failure exits non-zero.",
		},
		examples: []cliui.Example{
			{
				Comment: "full production check",
				Command: "warden-server verify --data-dir /var/lib/certwarden \\\n" +
					"  --master-key /etc/certwarden/master.key",
			},
			{
				Comment: "inspect machine-readable per-certificate detail",
				Command: "warden-server verify --data-dir /var/lib/certwarden \\\n" +
					"  --master-key /etc/certwarden/master.key --json",
			},
		},
		notes: []string{
			"--master-key is required for a real check; --skip-key-check is diagnostic only.",
			"--allow-expired downgrades expired certificates to warnings.",
		},
	},
	"restore": {
		summary: "restore an archive into a data directory",
		usage: []string{
			"warden-server restore --backup FILE --data-dir DIR [--master-key FILE]",
			"                      [--force] [--skip-path-rewrite] [--allow-expired]",
			"                      [--max-bytes N] [--json] [--verify=true|false]",
		},
		description: []string{
			"Safely extract a certwarden backup, validate its manifest and checksums,",
			"activate the database, rewrite absolute paths, and verify the restored state.",
		},
		examples: []cliui.Example{{
			Comment: "restore during an upgrade rollback",
			Command: "sudo warden-server restore \\\n" +
				"  --backup /var/backups/certwarden/pre-upgrade.tar.gz \\\n" +
				"  --data-dir /var/lib/certwarden \\\n" +
				"  --master-key /etc/certwarden/master.key --force",
		}},
		notes: []string{
			"A damaged archive is rejected before the live database is replaced.",
			"Without --master-key the private-key check is skipped with a warning.",
		},
	},
	"restore-drill": {
		summary: "restore into a temporary directory and verify it",
		usage: []string{
			"warden-server restore-drill --backup FILE [--work-dir DIR] [--master-key FILE]",
			"                            [--keep] [--skip-key-check] [--allow-expired]",
			"                            [--max-bytes N] [--json]",
		},
		description: []string{
			"Rehearse a production restore without touching the live data directory.",
			"The restored certificate state is verified with the supplied master key.",
		},
		examples: []cliui.Example{
			{
				Comment: "temporary directory, cleaned up on success",
				Command: "warden-server restore-drill --backup /backup/certwarden.tar.gz \\\n" +
					"  --master-key /etc/certwarden/master.key",
			},
			{
				Comment: "keep artifacts for inspection",
				Command: "warden-server restore-drill --backup /backup/certwarden.tar.gz \\\n" +
					"  --master-key /etc/certwarden/master.key \\\n" +
					"  --work-dir /var/tmp/cw-restore --keep",
			},
		},
		notes: []string{"Only a directory created by this command is removed automatically."},
	},
	"doctor": {
		summary: "run post-install self-checks",
		usage: []string{
			"warden-server doctor [--data-dir DIR] [--master-key FILE] [--config FILE]",
			"                     [--backup-dir DIR] [--allow-expired] [--json]",
			"                     [--disk-min-free SIZE] [--disk-warn-free SIZE]",
		},
		description: []string{
			"Check permissions, master-key loading, database and certificate usability,",
			"configuration sanity, backup recency, and free disk space.",
			"Disk thresholds default to 512MiB (FAIL) and 2GiB (WARN); override them",
			"with --disk-min-free/--disk-warn-free on small or CI hosts.",
			"Use it after install, after an upgrade, and during on-call triage.",
		},
		examples: []cliui.Example{{
			Comment: "check a production installation",
			Command: "sudo warden-server doctor \\\n" +
				"  --data-dir /var/lib/certwarden \\\n" +
				"  --master-key /etc/certwarden/master.key \\\n" +
				"  --config /etc/certwarden/server.yaml",
		}},
		notes: []string{"[FAIL] rows cause exit code 1; [WARN] rows are advisory."},
	},
	"check": {
		summary: "summarize certificate, renewal, and agent health",
		usage: []string{
			"warden-server check [--data-dir DIR] [--db PATH] [--json]",
			"                    [--rules-file PATH] [--warn-days N] [--critical-days N]",
			"                    [--renewal-window DURATION]",
			"                    [--stale-agent DURATION] [--overdue-grace DURATION]",
			"                    [--disk-min-free SIZE] [--disk-warn-free SIZE]",
			"                    [--backup-dir DIR] [--backup-max-age DURATION]",
		},
		description: []string{
			"Read the SQLite data directory and print an on-call health report: database",
			"integrity, certificate expiry buckets, recent renewal results, overdue",
			"renewals, stale agents, free disk space, and optionally backup archive",
			"freshness.",
			"Unlike doctor, check needs no master key or backup directory by default and does not",
			"write application data; it is the read-only companion for daily inspection",
			"and incident triage.",
		},
		examples: []cliui.Example{
			{Comment: "daily inspection with default thresholds", Command: "sudo warden-server check --data-dir /var/lib/certwarden"},
			{
				Comment: "machine-readable report for a monitoring sidecar",
				Command: "sudo warden-server check --data-dir /var/lib/certwarden --json",
			},
			{
				Comment: "reuse the reviewed server alert ladder",
				Command: "sudo warden-server check --data-dir /var/lib/certwarden --rules-file /etc/certwarden/alert-rules.yaml",
			},
			{
				Comment: "tighter expiry window before a release freeze",
				Command: "sudo warden-server check --warn-days 30 --critical-days 7",
			},
			{
				Comment: "include backup archive recency in the daily inspection",
				Command: "sudo warden-server check --data-dir /var/lib/certwarden \\\n" +
					"  --backup-dir /var/backups/certwarden --backup-max-age 48h",
			},
		},
		notes: []string{
			"[FAIL] rows cause exit code 1; [WARN] rows are advisory.",
			"Thresholds default to the 14d/3d Prometheus ladder.",
			"--rules-file reads the same YAML as alerts.rules_file: the widest non-critical tier becomes --warn-days and the widest critical tier becomes --critical-days; explicit flags win.",
			"--backup-dir enables an advisory backups check (newest .tar.gz/.tar.gz.age vs --backup-max-age, default 48h); missing or stale archives WARN only.",
		},
	},
	"dashboard": {
		summary: "render the static certificate expiry dashboard",
		usage: []string{
			"warden-server dashboard --out DIR [--data-dir DIR] [--db PATH]",
			"                     [--warning DURATION] [--critical DURATION] [--json]",
		},
		description: []string{
			"Build the read-only certificate snapshot from SQLite and write the embedded",
			"page assets (index.html, styles.css, app.js, status.json) to --out. The same",
			"builder runs inside serve when dashboard.enabled is true, so a manual render",
			"is a safe pre-flight check for the published page.",
		},
		examples: []cliui.Example{
			{Comment: "render into a local page directory", Command: "sudo warden-server dashboard --out /srv/nexus/certwarden-dashboard/certwarden"},
			{
				Comment: "print only the JSON snapshot",
				Command: "sudo warden-server dashboard --data-dir /var/lib/certwarden --json",
			},
			{
				Comment: "tighten the visual warning boundary",
				Command: "sudo warden-server dashboard --out ./dashboard --warning 336h --critical 72h",
			},
		},
		notes: []string{
			"--out is written atomically (temporary file + rename); status.json is published last.",
			"serve refreshes the page every dashboard.refresh_interval and exposes POST /v1/admin/dashboard/publish for an immediate rebuild.",
		},
	},
	"drill": {
		summary: "run the offline issue -> renew -> backup -> restore drill",
		usage: []string{
			"warden-server drill [--work-dir DIR] [--domain NAME] [--renewals N]",
			"                    [--ca-pool N] [--fail-ca-round N] [--keep] [--json]",
		},
		description: []string{
			"Exercise the real storage, renewal, backup, restore, and verification code",
			"with a local temporary CA. No public ACME, DNS credentials, or production",
			"data directory is involved.",
		},
		examples: []cliui.Example{
			{Comment: "temporary work directory, cleaned up on success", Command: "warden-server drill"},
			{
				Comment: "keep artifacts for inspection",
				Command: "warden-server drill --work-dir /var/tmp/certwarden-drill --keep",
			},
			{Comment: "machine-readable report", Command: "warden-server drill --json"},
		},
		notes: []string{
			"Progress lines go to stderr; --json keeps stdout as a single JSON document.",
			"An explicit --work-dir is never deleted automatically.",
		},
	},
	"alert-test": {
		summary: "send one synthetic webhook alert",
		usage: []string{
			"warden-server alert-test (--url URL | --dry-run) [--header 'Name: value']...",
			"                           [--scenario NAME] [--list-scenarios]",
			"                           [--repeat N] [--concurrency M]",
			"                           [--type T] [--severity S] [--title T] [--message M]",
			"                           [--cert-id ID] [--domain D] [--renewal-id ID]",
			"                           [--trigger T] [--error E] [--days-left N]",
			"                           [--timeout DURATION] [--max-retries N]",
			"                           [--retry-delay DURATION]",
		},
		description: []string{
			"Send a synthetic renewal-failed event so webhook credentials, network paths,",
			"and receiver formatting can be validated before a real incident.",
		},
		examples: []cliui.Example{
			{Comment: "print the exact JSON payload without sending", Command: "warden-server alert-test --dry-run"},
			{
				Comment: "send to a webhook with a bearer token",
				Command: "warden-server alert-test \\\n" +
					"  --url https://ntfy.example.com/certwarden \\\n" +
					"  --header 'Authorization: Bearer tk_...' \\\n" +
					"  --domain warden.example.com --days-left 5",
			},
		},
		notes: []string{"--header may be repeated; use --dry-run to validate the payload first."},
	},
	"audit": {
		summary: "inspect, export, or prune the append-only admin audit log",
		usage: []string{
			"warden-server audit [--data-dir DIR] [--db PATH]",
			"                    [--since DURATION|TIME] [--until DURATION|TIME]",
			"                    [--action A] [--actor A] [--target T] [--limit N] [--json]",
			"warden-server audit export --out FILE [--data-dir DIR] [--db PATH]",
			"                    [--since DURATION|TIME] [--until DURATION|TIME]",
			"                    [--action A] [--actor A] [--target T] [--json]",
			"warden-server audit prune --older-than DURATION|TIME [--apply]",
			"                    [--data-dir DIR] [--db PATH] [--json]",
		},
		description: []string{
			"Read administrative actions recorded by the serve admin API directly from",
			"SQLite. No running serve process is required, so the log remains available",
			"on stopped or freshly restored hosts.",
			"export writes every matching entry as JSON Lines in chronological order with",
			"a SHA-256 checksum; prune defaults to a dry-run and only deletes with --apply.",
		},
		examples: []cliui.Example{
			{Comment: "show the last day of admin activity", Command: "warden-server audit --since 24h"},
			{
				Comment: "inspect agent changes for one target as JSON",
				Command: "warden-server audit --since 7d --action agent.revoke --target agt_... --json",
			},
			{
				Comment: "archive matching entries before retention cleanup",
				Command: "warden-server audit export --out /var/backups/certwarden/audit.jsonl --since all --json",
			},
			{
				Comment: "preview and apply retention older than 90 days",
				Command: "warden-server audit prune --older-than 90d --apply --json",
			},
		},
		notes: []string{
			"Durations are relative to now and accept a day suffix (24h, 7d); 'all' removes the lower bound.",
			"Times use RFC3339; --since is inclusive and --until is exclusive.",
			"export ignores the list limit and writes oldest entries first; prune keeps entries at the cutoff.",
			"prune --older-than requires a positive duration or past RFC3339 timestamp and is dry-run without --apply.",
		},
	},
	"alerts": {
		summary: "list, acknowledge, silence, and resolve alerts",
		usage: []string{
			"warden-server alerts list [--status STATE] [filters] [--limit N] [--json]",
			"warden-server alerts ack (--key KEY | filters) [--by NAME] [--note TEXT]",
			"warden-server alerts silence (filters) [--for 2h | --until RFC3339] [--by NAME] [--note TEXT]",
			"warden-server alerts silences [--json]",
			"warden-server alerts unsilence --id ID",
			"warden-server alerts resolve (--key KEY | filters) [--reason TEXT]",
		},
		description: []string{
			"Manage the durable alert lifecycle in the certwarden database. Commands",
			"operate on the same rows as a running serve process, so an acknowledgement",
			"or silence takes effect without restarting the service.",
			"Filters: --type, --certificate, --rule, --domain, --severity.",
		},
		examples: []cliui.Example{
			{Command: "warden-server alerts list --status firing"},
			{Command: "warden-server alerts ack --certificate cert_... --by oncall --note 'renewal ticket OPS-42'"},
			{Command: "warden-server alerts silence --certificate cert_... --for 2h --note 'planned DNS maintenance'"},
			{Command: "warden-server alerts silences --json"},
		},
		notes: []string{
			"Acknowledgement suppresses repeats until the alert resolves or escalates in severity.",
			"Recovery notifications are always sent, even for acknowledged or silenced alerts.",
			"silence requires at least one filter and an end time in the future.",
		},
	},
}

func serverRootHelp(v string) cliui.Root {
	return cliui.Root{
		Binary:  prog,
		Version: v,
		Tagline: "Central certificate issuance, distribution, and renewal service.",
		Sections: []cliui.Section{
			{
				Title: "Core commands",
				Commands: []cliui.Command{
					{Name: "serve", Summary: "run the HTTP server and distribution API"},
					{Name: "migrate", Summary: "create or upgrade the SQLite schema"},
					{Name: "version", Summary: "print the build version"},
					{Name: "help", Summary: "show help for a command"},
				},
			},
			{
				Title: "Certificate lifecycle",
				Commands: []cliui.Command{
					{Name: "drill", Summary: "offline issue -> renew -> backup -> restore drill"},
					{Name: "verify", Summary: "verify database, certificates, and keys"},
					{Name: "doctor", Summary: "run post-install self-checks"},
				},
			},
			{
				Title: "Backup and recovery",
				Commands: []cliui.Command{
					{Name: "backup", Summary: "create a consistent backup archive"},
					{Name: "restore", Summary: "restore an archive into a data directory"},
					{Name: "restore-drill", Summary: "restore into a temporary directory and verify"},
				},
			},
			{
				Title: "Operations",
				Commands: []cliui.Command{
					{Name: "alert-test", Summary: "send one synthetic webhook alert"},
					{Name: "alerts", Summary: "list, acknowledge, silence, and resolve alerts"},
					{Name: "audit", Summary: "inspect the append-only admin audit log"},
					{Name: "check", Summary: "summarize certificate, renewal, and agent health"},
					{Name: "dashboard", Summary: "render the static expiry dashboard"},
				},
			},
			{
				Title: "Reserved commands (not implemented)",
				Commands: []cliui.Command{
					{Name: "keys", Summary: "manage signing keys", Skeleton: true},
					{Name: "dns", Summary: "manage DNS providers", Skeleton: true},
					{Name: "domain", Summary: "manage domains", Skeleton: true},
					{Name: "agent", Summary: "manage enrolled agents", Skeleton: true},
					{Name: "issue", Summary: "issue a certificate", Skeleton: true},
					{Name: "order", Summary: "inspect ACME orders", Skeleton: true},
					{Name: "cert", Summary: "inspect certificates", Skeleton: true},
				},
			},
		},
		Footer: []string{
			"-q, --quiet       suppress progress messages on stderr",
			"    --no-color    disable color output (also honors NO_COLOR)",
			"    --color MODE  auto, always, or never (or CERTWARDEN_COLOR=MODE)",
		},
		TrailerTitle: "Exit codes",
		Trailer: []string{
			"0  success",
			"1  command or check failure",
			"2  usage error (unknown command, missing flag, extra argument)",
		},
	}
}

func serverCommandHelp(name string, fs *flag.FlagSet) cliui.CommandHelp {
	spec, ok := serverCommandSpecs[name]
	if !ok {
		spec = commandSpec{
			summary: "run " + name,
			usage:   []string{prog + " " + name + " [options]"},
		}
	}
	return cliui.CommandHelp{
		Binary:      prog,
		Name:        name,
		Summary:     spec.summary,
		Usage:       spec.usage,
		Description: spec.description,
		Examples:    spec.examples,
		Notes:       spec.notes,
		Flags:       fs,
	}
}

func reservedCommandHelp(name string) cliui.CommandHelp {
	for _, reserved := range reservedServerCommands {
		if reserved == name {
			return cliui.CommandHelp{
				Binary:  prog,
				Name:    name,
				Summary: "reserved command (not implemented)",
				Usage:   []string{prog + " " + name + " [options]"},
				Description: []string{
					"This command is reserved for a future release and currently returns",
					"'not implemented'. Do not depend on it in automation.",
				},
				Notes: []string{"See docs/CLI.md for the list of implemented commands."},
			}
		}
	}
	return cliui.CommandHelp{Binary: prog, Name: name, Summary: "reserved command"}
}

func isReservedCommand(name string) bool {
	for _, reserved := range reservedServerCommands {
		if reserved == name {
			return true
		}
	}
	return false
}

func isKnownCommand(name string) bool {
	if name == "help" || name == "version" || name == "serve" {
		return true
	}
	if name == "migrate" || name == "backup" || name == "verify" || name == "restore" ||
		name == "restore-drill" || name == "alert-test" || name == "doctor" || name == "drill" ||
		name == "audit" || name == "alerts" || name == "check" || name == "dashboard" {
		return true
	}
	return isReservedCommand(name)
}

func serverCommandNames() []string {
	return []string{
		"alert-test", "alerts", "audit", "backup", "cert", "check", "dashboard", "dns", "doctor", "domain",
		"drill", "help", "issue", "keys", "migrate", "order", "restore", "restore-drill",
		"serve", "verify", "version", "agent",
	}
}
