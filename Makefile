BINARY ?= coder
VERSION ?= dev

.PHONY: all build test lint fmt clean install tidy
all: test build

build:
	mkdir -p bin
	go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o bin/$(BINARY) ./cmd/coder

test:
	go test ./...

fmt:
	gofmt -w $$(find . -name '*.go' -not -path './vendor/*')

lint:
	go vet ./...

tidy:
	go mod tidy

install:
	go install ./cmd/coder

clean:
	rm -rf bin dist
