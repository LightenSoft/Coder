BINARY ?= coder
ENGINE_BINARY ?= coder-engine
VERSION ?= dev

.PHONY: all build build-cli build-engine test test-race lint fmt clean install install-cli install-engine tidy
all: test build

build: build-cli build-engine

build-cli:
	mkdir -p bin
	go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o bin/$(BINARY) ./cmd/coder

build-engine:
	mkdir -p bin
	go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o bin/$(ENGINE_BINARY) ./cmd/coder-engine

test:
	go test ./...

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
