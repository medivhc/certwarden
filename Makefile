GO ?= go
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
BIN_DIR ?= bin
LDFLAGS ?= -s -w -X main.version=$(VERSION)

.PHONY: all build server agent test race vet fmt fmt-check check install-test product-drill prometheus-check deploy-check docker clean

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

prometheus-check:
	bash deploy/tests/prometheus-check.sh

# Full deploy gate: installer smoke -> install/drill lifecycle -> Prometheus rules.
deploy-check: install-test product-drill prometheus-check

docker:
	docker build --build-arg VERSION=$(VERSION) -t certwarden:$(VERSION) .

clean:
	rm -rf $(BIN_DIR)
