BINARY ?= coder
ENGINE_BINARY ?= coder-engine
VERSION ?= dev

.PHONY: all build build-cli build-engine build-engine-sidecar build-engine-sidecar-matrix test test-protocol-fuzz test-race lint fmt clean install install-cli install-engine tidy
all: test build

build: build-cli build-engine

build-cli:
	mkdir -p bin
	go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o bin/$(BINARY) ./cmd/coder

build-engine:
	mkdir -p bin
	go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o bin/$(ENGINE_BINARY) ./cmd/coder-engine

# Build an externalBin-compatible sidecar for one explicit supported target.
# Example: make build-engine-sidecar GOOS=darwin GOARCH=arm64 SIDECAR_TARGET_TRIPLE=aarch64-apple-darwin
SIDECAR_DIR ?= ../Coder-IDE/desktop/src-tauri/binaries
SIDECAR_EXT = $(if $(filter windows,$(GOOS)),.exe,)

build-engine-sidecar:
	@test -n "$(GOOS)" -a -n "$(GOARCH)" -a -n "$(SIDECAR_TARGET_TRIPLE)" || (echo "GOOS, GOARCH and SIDECAR_TARGET_TRIPLE are required" >&2; exit 2)
	mkdir -p "$(SIDECAR_DIR)"
	CGO_ENABLED=0 GOOS=$(GOOS) GOARCH=$(GOARCH) go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o "$(SIDECAR_DIR)/$(ENGINE_BINARY)-$(SIDECAR_TARGET_TRIPLE)$(SIDECAR_EXT)" ./cmd/coder-engine

# Reproducibly cross-build the three initially declared desktop sidecars.
build-engine-sidecar-matrix:
	$(MAKE) build-engine-sidecar GOOS=darwin GOARCH=arm64 SIDECAR_TARGET_TRIPLE=aarch64-apple-darwin SIDECAR_DIR="$(SIDECAR_DIR)"
	$(MAKE) build-engine-sidecar GOOS=windows GOARCH=amd64 SIDECAR_TARGET_TRIPLE=x86_64-pc-windows-msvc SIDECAR_DIR="$(SIDECAR_DIR)"
	$(MAKE) build-engine-sidecar GOOS=linux GOARCH=amd64 SIDECAR_TARGET_TRIPLE=x86_64-unknown-linux-gnu SIDECAR_DIR="$(SIDECAR_DIR)"

test:
	go test ./...

# Run bounded coverage-guided fuzz sessions for protocol schema and NDJSON framing.
# Double the dollar sign so GNU Make passes a literal $ to the shell.
test-protocol-fuzz:
	go test -run='^$$' -fuzz=FuzzDecodeMessage -fuzztime=30s ./internal/protocol
	go test -run='^$$' -fuzz=FuzzReadMessageFrames -fuzztime=30s ./internal/protocol

test-race:
	go test -race ./internal/engine ./internal/session ./internal/activity ./internal/runtime

fmt:
	gofmt -w $$(find . -name '*.go' -not -path './vendor/*')

lint:
	go vet ./...

tidy:
	go mod tidy

install: install-cli install-engine

install-cli:
	go install ./cmd/coder

install-engine:
	go install ./cmd/coder-engine

clean:
	rm -rf bin dist
