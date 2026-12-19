GO ?= go
# VERSION is the single source of truth for build/release versions. Override
# explicitly with `make VERSION=vX.Y.Z ...` for one-off builds.
VERSION ?= $(shell cat VERSION 2>/dev/null || git describe --tags --always --dirty 2>/dev/null || echo dev)
BIN_DIR ?= bin
LDFLAGS ?= -s -w -X main.version=$(VERSION)

.PHONY: agent alert-escalation-drill alert-scenarios audit-drill dashboard-drill alert-selftest alert-threshold-drill all backup-corruption-drill backup-corruption-drill-cron bench bench-agent-lifecycle bench-alerts bench-issue bench-multica bench-reconcile bench-rotation bench-storm build check clean clean-install-smoke cli-ux-smoke cross-check deploy-check docker e2e-acceptance fmt fmt-check ga-acceptance install-test lint monitoring-integration openapi-snapshot-update ops-drill ops-drill-walkthrough ops-regression p8-acceptance pebble-integration post-install-acceptance post-merge-regression pre-release-check product-drill prometheus-check prometheus-verify race recovery-drill release release-platforms release-preflight release-verify rollback-drill rotation-drill security-scan server test tools verify-deployment vet

all: check build

build: server agent

server:
	@mkdir -p $(BIN_DIR)
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/warden-server ./cmd/warden-server

agent:
	@mkdir -p $(BIN_DIR)
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/warden-agent ./cmd/warden-agent

test:
	$(GO) test -count=1 ./...

race:
	$(GO) test -race -count=1 ./...

vet:
	$(GO) vet ./...

fmt:
	gofmt -w $$(find . -name '*.go' -not -path './.git/*')

fmt-check:
	@out="$$(gofmt -l $$(find . -name '*.go' -not -path './.git/*'))"; \
	if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi

check: fmt-check vet test

# Pinned static-analysis and security tooling. Tools are installed into the
# git-ignored bin/tools directory so local runs and CI use identical versions.
STATICCHECK_VERSION ?= v0.8.2
GOSEC_VERSION ?= v2.30.0
GOVULNCHECK_VERSION ?= v1.11.0
TOOLS_BIN ?= $(CURDIR)/bin/tools

tools: $(TOOLS_BIN)/staticcheck $(TOOLS_BIN)/gosec $(TOOLS_BIN)/govulncheck

$(TOOLS_BIN)/staticcheck:
	@mkdir -p $(TOOLS_BIN)
	GOBIN=$(TOOLS_BIN) $(GO) install honnef.co/go/tools/cmd/staticcheck@$(STATICCHECK_VERSION)

$(TOOLS_BIN)/gosec:
	@mkdir -p $(TOOLS_BIN)
	GOBIN=$(TOOLS_BIN) $(GO) install github.com/securego/gosec/v2/cmd/gosec@$(GOSEC_VERSION)

$(TOOLS_BIN)/govulncheck:
	@mkdir -p $(TOOLS_BIN)
	GOBIN=$(TOOLS_BIN) $(GO) install golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION)

# Static analysis. Suppressions in the tree must carry both a rule ID and a
# justification (enforced by the security target below).
lint: $(TOOLS_BIN)/staticcheck
	$(TOOLS_BIN)/staticcheck ./...

# gosec covers code-level security findings; govulncheck covers known
# vulnerabilities in the standard library and module graph. Both must be clean.
security-scan: $(TOOLS_BIN)/gosec $(TOOLS_BIN)/govulncheck
	$(TOOLS_BIN)/gosec -quiet -nosec-require-justification -nosec-require-rules ./...
	$(TOOLS_BIN)/govulncheck ./...

# Fast local release gate: VERSION/CHANGELOG, required assets, shell scripts,
# worktree hygiene, tracked secrets, versioned builds, and the Go test suite.
# PRE_RELEASE_FLAGS="--allow-dirty" is useful while preparing the release commit;
# PRE_RELEASE_FLAGS="--skip-tests" performs the metadata-only checks.
PRE_RELEASE_FLAGS ?=
pre-release-check:
	@GO="$(GO)" VERSION="$(VERSION)" bash deploy/pre-release-check.sh $(PRE_RELEASE_FLAGS)

# Fast release preflight drill: release metadata, acceptance-report indexing in
# CHANGELOG.md and RELEASE-CHECKLIST.md, required assets, metadata-only
# pre-release-check, alert-threshold-drill, and docs-consistency. Writes
# dist/release-preflight-<UTC>/release-preflight.{json,md}.
RELEASE_PREFLIGHT_REPORT_DIR ?=
RELEASE_PREFLIGHT_FLAGS ?=
release-preflight:
	@set -eu; \
		args=""; \
		[ -n "$(RELEASE_PREFLIGHT_REPORT_DIR)" ] && args="$$args --report-dir $(RELEASE_PREFLIGHT_REPORT_DIR)"; \
		GO="$(GO)" bash deploy/tests/release-preflight.sh $$args $(RELEASE_PREFLIGHT_FLAGS)

# Runnable upgrade/rollback drill on a staged install: v1 -> v2 with
# pre-upgrade backup -> rollback -> failed upgrade auto-rollback -> rollback
# --to v2, with JSON/Markdown report. Needs no root, network, or systemd.
ROLLBACK_DRILL_REPORT_DIR ?=
ROLLBACK_DRILL_FLAGS ?=
rollback-drill:
	@set -eu; \
		args=""; \
		[ -n "$(ROLLBACK_DRILL_REPORT_DIR)" ] && args="$$args --report-dir $(ROLLBACK_DRILL_REPORT_DIR)"; \
		GO="$(GO)" bash deploy/tests/rollback-drill.sh $$args $(ROLLBACK_DRILL_FLAGS)

# Cross-platform gate: build and vet the agent (and the rest of the module) for
# Windows and Android, then compile every test binary for both targets. CI runs
# the Windows tests natively; Android tests execute in Termux.
cross-check:
	@set -eu; \
	for target in windows/amd64 android/arm64; do \
		os=$${target%/*}; arch=$${target#*/}; \
		echo "cross-check: build $$os/$$arch"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch $(GO) build ./...; \
		echo "cross-check: vet $$os/$$arch"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch $(GO) vet ./...; \
		out="$$(mktemp -d)"; \
		for pkg in $$(CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch $(GO) list ./...); do \
			name=$$(printf '%s' "$$pkg" | tr '/.' '__'); \
			CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch $(GO) test -c -o "$$out/$$name.test" "$$pkg"; \
		done; \
		rm -rf "$$out"; \
	done
	@echo "cross-check: OK (windows/amd64, android/arm64)"

# Control-plane benchmarks. These are intentionally not part of CI: absolute
# numbers depend on the host disk (fsync latency), so run them on an idle
# machine and compare like-for-like. Override BENCH_COUNT=3 for stability.
BENCH_COUNT ?= 1
BENCH_STORE_TIME ?= 20x
BENCH_SAVE_TIME ?= 20x
BENCH_RENEW_TIME ?= 60x
BENCH_TICK_TIME ?= 10x
# One iteration rotates every certificate in the batch (100/500/1000), so 1x is
# intentional here. A 1000-certificate batch is fsync-bound and takes tens of
# seconds; run with BENCH_COUNT=3 and compare medians.
BENCH_ROTATION_TIME ?= 1x
BENCH_ROTATION_COUNT ?= 3
# Issuance/batch benchmarks are one full 100-certificate batch per iteration.
BENCH_ISSUE_TIME ?= 1x
BENCH_ISSUE_COUNT ?= 3
# Storm benchmarks: one full 500/1000-cert burst per iteration.
BENCH_STORM_TIME ?= 1x
BENCH_STORM_COUNT ?= 3
# Multi-CA / multi-cert concurrent rotation: one full rotation batch per iteration.
BENCH_MULTICA_TIME ?= 1x
BENCH_MULTICA_COUNT ?= 3
# Alert lifecycle API (create/ack/silence/resolve): one batch per iteration
# (50 or 500 workers × 10 operations), so 1x is intentional.
BENCH_ALERT_TIME ?= 1x
BENCH_ALERT_COUNT ?= 3
# Alert expiry reconciliation (scheduler tick): one pass per iteration over
# 100/500/1000 firing certificates. steady is read-only; kept/left write two
# or three rows per certificate. Seeding is excluded from the timer.
BENCH_RECONCILE_TIME ?= 1x
BENCH_RECONCILE_COUNT ?= 3
# Agent lifecycle telemetry: 100/1000/10000 agents, in-memory projection plus
# Prometheus text rendering. 50 iterations per size keeps the run short while
# still exercising whole-family replacement and label sorting.
BENCH_AGENT_TIME ?= 50x
BENCH_AGENT_COUNT ?= 3

bench:
	$(GO) test ./internal/store    -run '^$$' -bench . -benchtime=$(BENCH_STORE_TIME) -count=$(BENCH_COUNT)
	$(GO) test ./internal/certrepo -run '^$$' -bench . -benchtime=$(BENCH_SAVE_TIME) -count=$(BENCH_COUNT)
	$(GO) test ./internal/renewal  -run '^$$' -bench 'BenchmarkConcurrentRenewal' -benchtime=$(BENCH_RENEW_TIME) -count=$(BENCH_COUNT)
	$(GO) test ./internal/renewal  -run '^$$' -bench 'BenchmarkSchedulerTick'     -benchtime=$(BENCH_TICK_TIME) -count=$(BENCH_COUNT)

# Multi-CA rotation scale benchmark (p19 rotation path). Kept out of `make bench`
# because it is deliberately I/O heavy and not part of the release smoke run.
bench-rotation:
	$(GO) test ./internal/drill -run '^$$' -bench 'BenchmarkMultiCARotationScale' -benchtime=$(BENCH_ROTATION_TIME) -count=$(BENCH_ROTATION_COUNT)

# Issuance throughput at 100-way concurrency plus one 100-cert renewal batch.
# Run on an idle machine: both are fsync-bound and the absolute numbers depend on
# the host disk.
bench-issue:
	$(GO) test ./internal/certrepo -run '^$$' -bench 'BenchmarkConcurrentIssuance100' -benchtime=$(BENCH_ISSUE_TIME) -count=$(BENCH_ISSUE_COUNT)
	$(GO) test ./internal/renewal  -run '^$$' -bench 'BenchmarkBatchRenewal100'      -benchtime=$(BENCH_ISSUE_TIME) -count=$(BENCH_ISSUE_COUNT)

# Scale iteration: production ProcessDue up to 64-way concurrency, a full
# 500/1000-cert renewal burst, and a 3-CA rotation storm. Deliberately I/O
# heavy; run on an idle machine and compare medians, not best runs.
bench-storm:
	$(GO) test ./internal/renewal -run '^$$' -bench 'BenchmarkBatchRenewalHighConcurrency' -benchtime=$(BENCH_STORM_TIME) -count=$(BENCH_STORM_COUNT)
	$(GO) test ./internal/renewal -run '^$$' -bench 'BenchmarkRenewalStorm'                -benchtime=$(BENCH_STORM_TIME) -count=$(BENCH_STORM_COUNT)
	$(GO) test ./internal/drill   -run '^$$' -bench 'BenchmarkRotationStorm'               -benchtime=$(BENCH_STORM_TIME) -count=$(BENCH_STORM_COUNT)

# Multi-CA / multi-cert concurrent rotation: 1/3/5/8 CA pools at 500 certs,
# 250/1000/2000 certs at a 3-CA pool, and the 100/500/1000 production tiers.
# Deliberately I/O heavy; run on an idle machine and compare medians, not best
# runs.
bench-multica:
	$(GO) test ./internal/drill -run '^$$' -bench 'BenchmarkMultiCARotationConcurrent|BenchmarkMultiCertRotationScale|BenchmarkMultiCertRotationTiers' -benchtime=$(BENCH_MULTICA_TIME) -count=$(BENCH_MULTICA_COUNT)

# Alert lifecycle API (create/ack/silence/resolve) at 50/500-way concurrency,
# backed by the production SQLite StateStore. Reports p50/p95 per operation.
bench-alerts:
	$(GO) test ./internal/store -run '^$$' -bench 'BenchmarkAlertLifecycleSQLite' -benchtime=$(BENCH_ALERT_TIME) -count=$(BENCH_ALERT_COUNT)

# Alert expiry reconciliation at 100/500/1000 firing certificates. steady is a
# read-only tick; kept (tier moved to 7d) resolves two rows per certificate and
# left (certificate out of the window, recovery) resolves three. kept/left are
# SQLite-write bound, so compare medians on an idle machine.
bench-reconcile:
	$(GO) test ./internal/store -run '^$$' -bench 'BenchmarkAlertReconcileExpiry' -benchtime=$(BENCH_RECONCILE_TIME) -count=$(BENCH_RECONCILE_COUNT)

# Agent lifecycle telemetry: serve's inventory projection (agent status and
# last-seen gauges) and the /metrics text exposition at 100/1000/10000 agents.
# In-memory CPU work, so unlike renewal/storage benchmarks this is stable on a
# loaded host; compare medians and allocs/op across sizes.
bench-agent-lifecycle:
	$(GO) test ./internal/inventory -run '^$$' -bench 'BenchmarkAgentLifecycleProjection' -benchtime=$(BENCH_AGENT_TIME) -count=$(BENCH_AGENT_COUNT) -benchmem
	$(GO) test ./internal/telemetry -run '^$$' -bench 'BenchmarkAgentLifecycleExposition' -benchtime=$(BENCH_AGENT_TIME) -count=$(BENCH_AGENT_COUNT) -benchmem

# CLI UX smoke: help text, suggestions, actionable hints, exit codes, quiet,
# color, and stdout/JSON separation. Builds both binaries in a temp directory.
cli-ux-smoke:
	@GO="$(GO)" VERSION="$(VERSION)" bash deploy/tests/cli-ux-smoke.sh

install-test:
	bash deploy/tests/install-smoke.sh

product-drill:
	bash deploy/drill.sh

alert-scenarios:
	@GO="$(GO)" bash deploy/tests/alert-scenarios.sh

# Runnable alert threshold drill: boundary-day check buckets, rules-file
# derivation/override, Prometheus/Alertmanager contracts, invalid threshold
# rejection, and the docs/alert-thresholds.md matrix.
alert-threshold-drill:
	@GO="$(GO)" bash deploy/tests/alert-thresholds.sh

# Runnable on-call alert escalation drill: real warden-server CLI against an
# isolated SQLite data dir (ack, silence/unsilence, escaped-key resolve,
# guardrails), with JSON/Markdown report. Needs no root, network, or systemd.
ALERT_ESCALATION_REPORT_DIR ?=
ALERT_ESCALATION_FLAGS ?=
alert-escalation-drill:
	@set -eu; \
		args=""; \
		[ -n "$(ALERT_ESCALATION_REPORT_DIR)" ] && args="$$args --report-dir $(ALERT_ESCALATION_REPORT_DIR)"; \
		GO="$(GO)" bash deploy/tests/alert-escalation-drill.sh $$args $(ALERT_ESCALATION_FLAGS)

# Runnable audit retention drill: real warden-server audit CLI against an
# isolated SQLite fixture (default/relative/all filters, inclusive/exclusive
# bounds, text clipping, JSONL export checksum/permissions/atomic replace,
# prune dry-run and --apply, guardrails), with JSON/Markdown report. Needs no
# root, network, or systemd.
AUDIT_DRILL_REPORT_DIR ?=
AUDIT_DRILL_FLAGS ?=
audit-drill:
	@set -eu; \
		args=""; \
		[ -n "$(AUDIT_DRILL_REPORT_DIR)" ] && args="$$args --report-dir $(AUDIT_DRILL_REPORT_DIR)"; \
		GO="$(GO)" bash deploy/tests/audit-drill.sh $$args $(AUDIT_DRILL_FLAGS)

# Runnable dashboard drill: real warden-server dashboard CLI against an
# isolated SQLite fixture (states, ordering, days_left, renewals, drift,
# atomic 4-file publish, custom thresholds, guardrails), with JSON/Markdown
# report. Needs no root, network, or systemd.
DASHBOARD_DRILL_REPORT_DIR ?=
DASHBOARD_DRILL_FLAGS ?=
dashboard-drill:
	@set -eu; \
		args=""; \
		[ -n "$(DASHBOARD_DRILL_REPORT_DIR)" ] && args="$$args --report-dir $(DASHBOARD_DRILL_REPORT_DIR)"; \
		GO="$(GO)" bash deploy/tests/dashboard-drill.sh $$args $(DASHBOARD_DRILL_FLAGS)

# Alert lifecycle end-to-end: real SQLite state, config templates, HTTP
# webhook delivery, acknowledgement, silence, escalation, recovery, repeat and
# prune. Runs the baseline chain plus the p38 scenario matrix (ack/restart,
# silence/recovery, renewal recovery, cross-tier supersede). The tests build
# the same lifecycle stack serve uses.
alert-lifecycle-e2e:
	$(GO) test -count=1 -run 'TestLifecycle' -v ./internal/alerts

# Post-GA operations regression: alert lifecycle + telemetry/document
# contracts + the alert/rotation drill, with one JSON/Markdown report. The
# benchmark smoke is skipped by default for routine runs; pass
# OPS_REGRESSION_FLAGS=--bench to include it, or --skip-drill for a fast
# lifecycle/docs-only check. See docs/RUNBOOK.md §3.2.
OPS_REGRESSION_PROFILE ?= quick
OPS_REGRESSION_FLAGS ?=
ops-regression:
	@GO="$(GO)" OPS_REGRESSION_PROFILE="$(OPS_REGRESSION_PROFILE)" \
		bash deploy/tests/post-ga-ops-regression.sh $(OPS_REGRESSION_FLAGS)

# P46 integrated regression: alert lifecycle + dashboard/telemetry + p45
# renewal security hardening against real SQLite and HTTP webhooks.
post-merge-regression:
	$(GO) test -count=1 -run '^TestPostMerge' -v ./internal/integration

# OpenAPI route/response contract plus operator docs and release checklist
# consistency (the deploy/tests package owns the documentation gates).
docs-consistency:
	$(GO) test -count=1 ./internal/api ./deploy/tests

recovery-drill:
	@GO="$(GO)" bash deploy/recovery-drill.sh $(RECOVERY_DRILL_FLAGS)

# Opt-in real-ACME integration test against a local Pebble container. Requires
# Docker; no public CA, DNS credentials, or outbound ACME traffic.
pebble-integration:
	@GO="$(GO)" bash deploy/tests/pebble-integration.sh $(PEBBLE_INTEGRATION_FLAGS)

# P8 acceptance: version contract + local-CA lifecycle + alerting + release
# bundle/checksum + staged install. No root, systemd, DNS, or public ACME.
p8-acceptance:
	@GO="$(GO)" VERSION="$(VERSION)" bash deploy/tests/p8-acceptance.sh $(P8_ACCEPTANCE_FLAGS)

# P10 one-command end-to-end acceptance: install -> issue -> renew -> backup ->
# recovery drill -> verify, with JSON/Markdown report.
E2E_REPORT_DIR ?=
E2E_ACCEPTANCE_FLAGS ?=
e2e-acceptance:
	@GO="$(GO)" VERSION="$(VERSION)" E2E_REPORT_DIR="$(E2E_REPORT_DIR)" \
		bash deploy/e2e-acceptance.sh $(E2E_ACCEPTANCE_FLAGS)

# Final Prometheus metrics/alert-rule validation (contract tests + promtool).
prometheus-verify:
	@GO="$(GO)" bash deploy/tests/prometheus-verify.sh

prometheus-check: prometheus-verify

# Install the release bundle in a sanitized env -i environment.
CLEAN_INSTALL_KEEP ?= 0
clean-install-smoke:
	@GO="$(GO)" VERSION="$(VERSION)" CLEAN_INSTALL_KEEP="$(CLEAN_INSTALL_KEEP)" \
		bash deploy/tests/clean-install-smoke.sh

# Install a release bundle into an isolated root, then run the shipped
# post-install acceptance: issue -> renew -> backup -> restore -> verify.
POST_INSTALL_ACCEPTANCE_FLAGS ?=
post-install-acceptance:
	@GO="$(GO)" VERSION="$(VERSION)" bash deploy/tests/post-install-acceptance.sh $(POST_INSTALL_ACCEPTANCE_FLAGS)

RELEASE_OUT ?= dist
RELEASE_TARGETS ?= linux/amd64 linux/arm64
RELEASE_FLAGS ?=

release:
	@GO="$(GO)" bash deploy/release.sh --version "$(VERSION)" --out "$(RELEASE_OUT)" \
		--targets "$(RELEASE_TARGETS)" $(RELEASE_FLAGS)

# Verify a built release directory before publishing/uploading it. This checks
# checksums, top-level and per-bundle manifests, bundle contents, executable
# bits, host-architecture binary versions, and rendered configs/secrets.
RELEASE_VERIFY_DIR ?= $(RELEASE_OUT)
RELEASE_VERIFY_FLAGS ?=
release-verify:
	@VERSION="$(VERSION)" bash deploy/verify-release.sh --dir "$(RELEASE_VERIFY_DIR)" \
		--version "$(VERSION)" $(RELEASE_VERIFY_FLAGS)

# Linux server bundles plus Windows and Android agent bundles.
RELEASE_PLATFORM_TARGETS ?= linux/amd64 linux/arm64 windows/amd64 android/arm64
release-platforms:
	@GO="$(GO)" bash deploy/release.sh --version "$(VERSION)" --out "$(RELEASE_OUT)" \
		--targets "$(RELEASE_PLATFORM_TARGETS)" $(RELEASE_FLAGS)

prometheus-check:
	bash deploy/tests/prometheus-check.sh

# Full deploy gate: installer smoke -> install/drill lifecycle -> Prometheus rules.
deploy-check: install-test product-drill prometheus-check

# Self-test the three-tier alert rules plus the webhook payload/delivery paths.
# Set ALERT_SELFTEST_STRICT=1 to require promtool.
alert-selftest:
	@GO="$(GO)" bash deploy/tests/alert-selftest.sh $(ALERT_SELFTEST_FLAGS)

docker:
	docker build --build-arg VERSION=$(VERSION) -t certwarden:$(VERSION) .

clean:
	rm -rf $(BIN_DIR)

ga-acceptance: lint security-scan alert-lifecycle-e2e docs-consistency rotation-drill monitoring-integration verify-deployment

monitoring-integration:
	@GO="$(GO)" bash deploy/tests/monitoring-integration.sh $(MONITORING_INTEGRATION_FLAGS)

rotation-drill:
	@GO="$(GO)" VERSION="$(VERSION)" bash deploy/rotation-drill.sh $(ROTATION_DRILL_FLAGS)

# One-command operational drill: alert/rotation-chain evidence, a parallel
# rotation storm, and a scaled BenchmarkRotationStorm smoke. Defaults to the
# quick profile; set OPS_DRILL_PROFILE=full for 32 workers x 3 rounds and a
# 500-certificate benchmark smoke. Extra flags pass through OPS_DRILL_FLAGS.
OPS_DRILL_PROFILE ?= quick
OPS_DRILL_FLAGS ?=
ops-drill:
	@GO="$(GO)" VERSION="$(VERSION)" OPS_DRILL_PROFILE="$(OPS_DRILL_PROFILE)" \
		bash deploy/ops-drill.sh $(OPS_DRILL_FLAGS)

# Repeatable desktop walkthrough for the ops drill SOP (RUNBOOK §6.7): runs the
# quick / --skip-bench / bench-only / failure matrix, validates report
# semantics, and writes docs/acceptance/p30-ops-drill-walkthrough.md.
WALKTHROUGH_OUT ?=
WALKTHROUGH_FLAGS ?=
ops-drill-walkthrough:
	@GO="$(GO)" WALKTHROUGH_OUT="$(WALKTHROUGH_OUT)" \
		bash scripts/ops-drill-walkthrough.sh $(WALKTHROUGH_FLAGS)

# Failure drill for damaged backups (RUNBOOK §6.8): truncation, bit flips and
# over-limit archives must be rejected before the live database is replaced.
BACKUP_CORRUPTION_FLAGS ?=
backup-corruption-drill:
	@GO="$(GO)" bash scripts/drill-backup-corruption.sh $(BACKUP_CORRUPTION_FLAGS)

# Cron/systemd wrapper smoke: runs the scheduled backup-corruption drill into a
# temporary tree, exercising the lock, timeout, report check and pruning paths.
BACKUP_CORRUPTION_CRON_ROOT ?= $(CURDIR)/bin/backup-corruption-cron
backup-corruption-drill-cron: server
	@set -eu; \
		root="$(BACKUP_CORRUPTION_CRON_ROOT)"; \
		rm -rf "$$root"; \
		DRILL_ROOT="$$root" REPORT_DIR="$$root/reports" \
		LOCK_FILE="$$root/certwarden-backup-corruption.lock" \
		WARDEN_SERVER_BIN="$(CURDIR)/$(BIN_DIR)/warden-server" \
		DRILL_SCRIPT="$(CURDIR)/scripts/drill-backup-corruption.sh" \
		bash deploy/scripts/certwarden-backup-corruption-drill.sh

# Regenerate the OpenAPI contract snapshot after reviewing the docs/openapi.yaml
# diff. The test in internal/api is the anti-drift gate; this target is the
# explicit, reviewable escape hatch.
openapi-snapshot-update:
	@$(GO) test ./internal/api -run '^TestOpenAPIContractSnapshot$$' -update

verify-deployment:
	@GO="$(GO)" VERSION="$(VERSION)" bash deploy/verify-deployment.sh $(VERIFY_DEPLOYMENT_FLAGS)
