GO ?= $(if $(wildcard .tools/go/bin/go),$(realpath .tools/go/bin/go),go)

.PHONY: build test check
build:
	mkdir -p bin
	@set -eu; \
	mkdir bin/.build-lock || { printf '%s\n' 'Openwe build is already running (bin/.build-lock).' >&2; exit 1; }; \
	trap 'rmdir bin/.build-lock' EXIT; \
	patch=2; \
	if [ -f bin/.next-build ]; then read -r patch < bin/.next-build; fi; \
	version=0.1.$$patch; \
	$(GO) build -p 1 -trimpath -ldflags "-X openwe/internal/ui.AppVersion=$$version" -o bin/openwe ./cmd/openwe; \
	printf '%s\n' "$$((patch + 1))" > bin/.next-build.tmp; \
	mv bin/.next-build.tmp bin/.next-build; \
	printf 'Openwe build %s\n' "$$version"

test:
	$(GO) test -race -p 1 ./...

check:
	$(GO) vet ./...

.PHONY: release-binary
release-binary:
	$(GO) build -p 1 -trimpath -ldflags "-w -X openwe/internal/ui.AppVersion=$(VERSION) -X openwe/internal/release.Repository=$(REPOSITORY) -X openwe/internal/release.PublicKeyBase64=$(PUBLIC_KEY)" -o "$(RELEASE_BINARY)" ./cmd/openwe

VERSION ?= $(shell cat bin/.next-build 2>/dev/null | awk '{if ($$1 > 2) print "0.1." $$1 - 1}')
VERSION := $(or $(VERSION),0.1.2)
LINUX_ARCH ?= amd64

.PHONY: windows-cli windows-installer windows-bootstrap windows-qa linux-cli
windows-cli:
	mkdir -p bin
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 $(GO) build -p 2 -trimpath -ldflags "-w -X openwe/internal/ui.AppVersion=$(VERSION)" -o bin/openwe-windows-amd64.exe ./cmd/openwe

windows-installer: windows-cli
	mkdir -p bin/windows/login
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 $(GO) build -trimpath -ldflags "-s -w -H windowsgui" -o bin/windows/login/Openwe.exe ./packaging/windows/login
	$(GO) run ./packaging/windows -openwe bin/openwe-windows-amd64.exe -login bin/windows/login/Openwe.exe -xray "$(XRAY_ARCHIVE)" -out "bin/install-Openwe-$(VERSION)-windows-amd64.cmd"

windows-bootstrap:
	$(GO) run ./packaging/windows -release-base "$(WINDOWS_RELEASE_URL)" -bundle "bin/install-Openwe-$(VERSION)-windows-amd64.cmd" -out bin/install.cmd

windows-qa:
	mkdir -p bin
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 $(GO) test -c -trimpath -ldflags "-w" -o bin/openwe-qa-windows-amd64.exe ./internal/core/tun/windows

linux-cli:
	mkdir -p bin
	GOOS=linux GOARCH=$(LINUX_ARCH) CGO_ENABLED=0 $(GO) build -p 2 -trimpath -ldflags "-w -X openwe/internal/ui.AppVersion=$(VERSION)" -o bin/openwe-linux-$(LINUX_ARCH) ./cmd/openwe
