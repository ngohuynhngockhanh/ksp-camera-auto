BINARY      := kspcam
HUB_BINARY   := inut-bida-hub
AGENT_BINARY := inut-bida-agent
PKG          := ./cmd/kspcam
HUB_PKG      := ./cmd/inut-bida-hub
AGENT_PKG    := ./cmd/inut-bida-agent
DIST        := dist
VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)

export PATH := /home/ksp/inut-rk3528-browswer/wpebuild/godl/go/bin:$(PATH)
GO ?= $(shell which go 2>/dev/null || echo /home/ksp/inut-rk3528-browswer/wpebuild/godl/go/bin/go)
export CGO_ENABLED=0

.PHONY: all build build-obf run test tidy vet fmt clean build-all \
        build-amd64 build-arm32 build-arm64 docs docs-check

all: build

build:
	@mkdir -p bin
	CGO_ENABLED=0 $(GO) build -ldflags '$(LDFLAGS)' -o $(BINARY) $(PKG)
	CGO_ENABLED=0 $(GO) build -ldflags '$(LDFLAGS)' -o bin/$(BINARY) $(PKG)
	CGO_ENABLED=0 $(GO) build -ldflags '$(LDFLAGS)' -o $(HUB_BINARY) $(HUB_PKG)
	CGO_ENABLED=0 $(GO) build -ldflags '$(LDFLAGS)' -o bin/$(HUB_BINARY) $(HUB_PKG)
	CGO_ENABLED=0 $(GO) build -ldflags '$(LDFLAGS)' -o bin/$(AGENT_BINARY) $(AGENT_PKG)

build-obf:
	@test -d tools/fe-obf/node_modules || npm --prefix tools/fe-obf install --no-audit --no-fund
	node tools/fe-obf/build-fe-obf.mjs
	@mkdir -p bin
	CGO_ENABLED=0 $(GO) build -tags prod_obf -trimpath -ldflags="-s -w -X main.version=$(VERSION)" -o $(BINARY) $(PKG)
	CGO_ENABLED=0 $(GO) build -tags prod_obf -trimpath -ldflags="-s -w -X main.version=$(VERSION)" -o bin/$(BINARY) $(PKG)
	CGO_ENABLED=0 $(GO) build -tags prod_obf -trimpath -ldflags="-s -w -X main.version=$(VERSION)" -o $(HUB_BINARY) $(HUB_PKG)
	CGO_ENABLED=0 $(GO) build -tags prod_obf -trimpath -ldflags="-s -w -X main.version=$(VERSION)" -o bin/$(HUB_BINARY) $(HUB_PKG)
	CGO_ENABLED=0 $(GO) build -tags prod_obf -trimpath -ldflags="-s -w -X main.version=$(VERSION)" -o bin/$(AGENT_BINARY) $(AGENT_PKG)
run: build
	./$(BINARY) --config config.yaml

test:
	$(GO) test ./...

vet:
	$(GO) vet ./...

fmt:
	$(GO) fmt ./...

tidy:
	$(GO) mod tidy

# Cross builds — all static (CGO disabled), single self-contained binary each.
build-all: build-amd64 build-arm32 build-arm64

build-amd64:
	@mkdir -p $(DIST)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(GO) build -ldflags '$(LDFLAGS)' -o $(DIST)/$(BINARY)-linux-amd64 $(PKG)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(GO) build -ldflags '$(LDFLAGS)' -o $(DIST)/$(HUB_BINARY)-linux-amd64 $(HUB_PKG)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(GO) build -ldflags '$(LDFLAGS)' -o $(DIST)/$(AGENT_BINARY)-linux-amd64 $(AGENT_PKG)
build-arm32:
	GOOS=linux GOARCH=arm GOARM=7 $(GO) build -ldflags '$(LDFLAGS)' -o $(DIST)/$(BINARY)-linux-armv7 $(PKG)
	GOOS=linux GOARCH=arm GOARM=7 $(GO) build -ldflags '$(LDFLAGS)' -o $(DIST)/$(AGENT_BINARY)-linux-armv7 $(AGENT_PKG)

build-arm64:
	GOOS=linux GOARCH=arm64 $(GO) build -ldflags '$(LDFLAGS)' -o $(DIST)/$(BINARY)-linux-arm64 $(PKG)
	GOOS=linux GOARCH=arm64 $(GO) build -ldflags '$(LDFLAGS)' -o $(DIST)/$(AGENT_BINARY)-linux-arm64 $(AGENT_PKG)
# Sync latest compiled binaries to Ansible controller on 172.16.5.180
sync-ansible: build-all
	scp $(DIST)/$(BINARY)-linux-arm64 root@172.16.5.180:/build/armbian-build/ansible/playbook/roles/app_ksp_bida/files/kspcam
	scp $(DIST)/$(BINARY)-linux-arm64 root@172.16.5.180:/build/armbian-build/ansible/playbook/roles/app_ksp_bida/files/kspcam-linux-arm64
	scp $(DIST)/$(BINARY)-linux-armv7 root@172.16.5.180:/build/armbian-build/ansible/playbook/roles/app_ksp_bida/files/kspcam-armhf
	scp $(DIST)/$(AGENT_BINARY)-linux-arm64 $(DIST)/$(AGENT_BINARY)-linux-armv7 $(DIST)/$(AGENT_BINARY)-linux-amd64 root@172.16.5.180:/build/armbian-build/ansible/playbook/roles/app_ksp_bida/files/
	@echo ">>> Successfully synced binaries to Ansible controller (172.16.5.180)."

# Optional Hikvision SDK (8000) build. Requires the HCNetSDK: set HIKSDK to the
# SDK dir containing incEn/ and lib/. Produces a cgo binary (not static, amd64).
# At runtime set KSPCAM_HIKSDK_PATH=$(HIKSDK)/lib. The SDK is never committed.
build-hiksdk:
	@test -n "$(HIKSDK)" || (echo "set HIKSDK=/path/to/HCNetSDK dir (with incEn/ and lib/)"; exit 1)
	CGO_ENABLED=1 \
	CGO_CPPFLAGS="-I$(HIKSDK)/incEn" \
	CGO_LDFLAGS="-L$(HIKSDK)/lib -lhcnetsdk -Wl,-rpath,$(HIKSDK)/lib" \
	$(GO) build -tags hiksdk -ldflags '$(LDFLAGS)' -o $(BINARY)-hiksdk $(PKG)

# Help bundle: docs/help/*.md -> web/static/help/help-index.json (committed,
# embedded via go:embed). docs-check fails if a route/tab has no help article.
docs:
	$(GO) run ./tools/docgen

docs-check:
	$(GO) run ./tools/docgen -check

clean:
	rm -f $(BINARY) $(HUB_BINARY) $(BINARY)-hiksdk
	rm -rf $(DIST) bin
