VERSION ?= $(shell date +%Y-%m-%d.%H.%M)
AGENT_BINARY ?= security-hub
AGENT_LINUX_AMD64_BINARY ?= build/security-hub-agent-linux-amd64
LDFLAGS := -ldflags "-X github.com/jaewoook/security-hub/internal/version.BuildVersion=$(VERSION)"

.PHONY: all build frontend daemon agent agent-linux-amd64 test

all: build

build: frontend daemon

frontend:
	cd frontend && ([ -d node_modules ] || yarn install --frozen-lockfile) && yarn build

daemon:
	@if [ ! -f internal/web/static/index.html ]; then \
		echo "Error: frontend bundle not found in internal/web/static/. Run 'make build' (Hub) or 'make agent' (Agent-only)." >&2; \
		exit 1; \
	fi
	go build $(LDFLAGS) -o security-hub ./cmd/security-hub

agent:
	go build -tags agent $(LDFLAGS) -o "$(AGENT_BINARY)" ./cmd/security-hub

agent-linux-amd64:
	mkdir -p "$(dir $(AGENT_LINUX_AMD64_BINARY))"
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -tags agent $(LDFLAGS) -o "$(AGENT_LINUX_AMD64_BINARY)" ./cmd/security-hub

test: frontend
	go test -race -count=1 ./...
