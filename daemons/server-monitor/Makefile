VERSION ?= $(shell date +%Y-%m-%d.%H.%M)
LINUX_AMD64_BINARY ?= build/server-monitor-linux-amd64
LDFLAGS := -ldflags "-X github.com/jaewoook/server-monitor/internal/version.BuildVersion=$(VERSION)"

.PHONY: build build-linux-amd64 test

build:
	go build $(LDFLAGS) -o server-monitor ./cmd/server-monitor

build-linux-amd64:
	mkdir -p "$(dir $(LINUX_AMD64_BINARY))"
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build $(LDFLAGS) -o "$(LINUX_AMD64_BINARY)" ./cmd/server-monitor

test:
	go test -race -count=1 ./...
