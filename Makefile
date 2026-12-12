GO ?= go
# VERSION is the single source of truth for build/release versions. Override
# explicitly with `make VERSION=vX.Y.Z ...` for one-off builds.
VERSION ?= $(shell cat VERSION 2>/dev/null || git describe --tags --always --dirty 2>/dev/null || echo dev)
BIN_DIR ?= bin
LDFLAGS ?= -s -w -X main.version=$(VERSION)

.PHONY: all build server agent test race vet fmt fmt-check check install-test product-drill recovery-drill release p8-acceptance prometheus-check alert-selftest docker clean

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

install-test:
	bash deploy/tests/install-smoke.sh

product-drill:
	bash deploy/drill.sh

recovery-drill:
	@GO="$(GO)" bash deploy/recovery-drill.sh $(RECOVERY_DRILL_FLAGS)

# P8 acceptance: version contract + local-CA lifecycle + alerting + release
# bundle/checksum + staged install. No root, systemd, DNS, or public ACME.
p8-acceptance:
	@GO="$(GO)" VERSION="$(VERSION)" bash deploy/tests/p8-acceptance.sh $(P8_ACCEPTANCE_FLAGS)

RELEASE_OUT ?= dist
RELEASE_TARGETS ?= linux/amd64 linux/arm64
RELEASE_FLAGS ?=

release:
	@GO="$(GO)" bash deploy/release.sh --version "$(VERSION)" --out "$(RELEASE_OUT)" \
		--targets "$(RELEASE_TARGETS)" $(RELEASE_FLAGS)

prometheus-check:
	@if command -v promtool >/dev/null 2>&1; then \
		promtool check rules deploy/prometheus/certwarden.rules.yaml; \
	else \
		echo "promtool not found; skipping promtool check"; \
	fi

# Self-test the three-tier alert rules plus the webhook payload/delivery paths.
# Set ALERT_SELFTEST_STRICT=1 to require promtool.
alert-selftest:
	@GO="$(GO)" bash deploy/tests/alert-selftest.sh $(ALERT_SELFTEST_FLAGS)

docker:
	docker build --build-arg VERSION=$(VERSION) -t certwarden:$(VERSION) .

clean:
	rm -rf $(BIN_DIR)
