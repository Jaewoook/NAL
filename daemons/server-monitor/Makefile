VERSION ?= $(shell date +%Y-%m-%d.%H.%M)
LINUX_AMD64_BINARY ?= build/server-monitor-linux-amd64
MACOS_BUNDLE_ID ?= com.nal.server-monitor
MACOS_CODESIGN_IDENTITY ?= -
MACOS_INFO_PLIST ?= darwin/Info.plist
HOST_OS := $(shell uname -s)
TARGET_GOOS := $(if $(GOOS),$(GOOS),$(shell go env GOOS))
BASE_LDFLAGS := -X github.com/jaewoook/server-monitor/internal/version.BuildVersion=$(VERSION)
LDFLAGS := -ldflags "$(BASE_LDFLAGS)"

.PHONY: build build-linux-amd64 test

build:
ifeq ($(HOST_OS)_$(TARGET_GOOS),Darwin_darwin)
	@set -eu; \
	tmpdir="$$(mktemp -d /tmp/server-monitor-build.XXXXXX)"; \
	tmpbin="server-monitor.tmp.$$$$"; \
	plist="$$tmpdir/Info.plist"; \
	trap 'rm -rf "$$tmpdir" "$$tmpbin"' EXIT; \
	cp "$(MACOS_INFO_PLIST)" "$$plist"; \
	plutil -replace CFBundleIdentifier -string "$(MACOS_BUNDLE_ID)" "$$plist"; \
	plutil -replace CFBundleVersion -string "$(VERSION)" "$$plist"; \
	plutil -replace CFBundleShortVersionString -string "$(VERSION)" "$$plist"; \
	plutil -lint "$$plist" >/dev/null; \
	CGO_ENABLED=1 go build -ldflags "$(BASE_LDFLAGS) -linkmode=external -extldflags '-Wl,-sectcreate,__TEXT,__info_plist,$$plist'" -o "$$tmpbin" ./cmd/server-monitor; \
	codesign --force --sign "$(MACOS_CODESIGN_IDENTITY)" --identifier "$(MACOS_BUNDLE_ID)" "$$tmpbin"; \
	mv -f "$$tmpbin" server-monitor
else
	go build $(LDFLAGS) -o server-monitor ./cmd/server-monitor
endif

build-linux-amd64:
	mkdir -p "$(dir $(LINUX_AMD64_BINARY))"
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build $(LDFLAGS) -o "$(LINUX_AMD64_BINARY)" ./cmd/server-monitor

test:
	go test -race -count=1 ./...
