BINARY      := kspcam
HUB_BINARY   := inut-bida-hub
AGENT_BINARY := inut-bida-agent
PKG          := ./cmd/kspcam
HUB_PKG      := ./cmd/inut-bida-hub
AGENT_PKG    := ./cmd/inut-bida-agent
DIST        := dist
NODE        ?= $(shell command -v node 2>/dev/null || echo /home/ksp/.nvm/versions/node/v24.18.1/bin/node)
OBF_MARKER  := LicenseRef-iNut-JSC-Proprietary
VERSION     := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS     := -s -w -X main.version=$(VERSION)

export PATH := /home/ksp/inut-rk3528-browswer/wpebuild/godl/go/bin:$(PATH)
GO ?= $(shell which go 2>/dev/null || echo /home/ksp/inut-rk3528-browswer/wpebuild/godl/go/bin/go)
export CGO_ENABLED=0

.PHONY: all fe-obf build build-dev build-obf run test test-obf vet fmt tidy clean build-all \
        build-amd64 build-arm32 build-arm64 verify-prod-obf sync-ansible docs docs-check

all: build

fe-obf:
	@test -d tools/fe-obf/node_modules || npm --prefix tools/fe-obf install --no-audit --no-fund
	$(NODE) tools/fe-obf/build-fe-obf.mjs

build: build-obf

build-dev:
	@mkdir -p bin
	CGO_ENABLED=0 $(GO) build -ldflags '$(LDFLAGS)' -o $(BINARY) $(PKG)
	CGO_ENABLED=0 $(GO) build -ldflags '$(LDFLAGS)' -o bin/$(BINARY) $(PKG)
	CGO_ENABLED=0 $(GO) build -ldflags '$(LDFLAGS)' -o $(HUB_BINARY) $(HUB_PKG)
	CGO_ENABLED=0 $(GO) build -ldflags '$(LDFLAGS)' -o bin/$(HUB_BINARY) $(HUB_PKG)
	CGO_ENABLED=0 $(GO) build -ldflags '$(LDFLAGS)' -o bin/$(AGENT_BINARY) $(AGENT_PKG)

build-obf: fe-obf
	@mkdir -p bin
	CGO_ENABLED=0 $(GO) build -tags prod_obf -trimpath -ldflags '$(LDFLAGS)' -o $(BINARY) $(PKG)
	CGO_ENABLED=0 $(GO) build -tags prod_obf -trimpath -ldflags '$(LDFLAGS)' -o bin/$(BINARY) $(PKG)
	CGO_ENABLED=0 $(GO) build -tags prod_obf -trimpath -ldflags '$(LDFLAGS)' -o $(HUB_BINARY) $(HUB_PKG)
	CGO_ENABLED=0 $(GO) build -tags prod_obf -trimpath -ldflags '$(LDFLAGS)' -o bin/$(HUB_BINARY) $(HUB_PKG)
	CGO_ENABLED=0 $(GO) build -tags prod_obf -trimpath -ldflags '$(LDFLAGS)' -o bin/$(AGENT_BINARY) $(AGENT_PKG)
	@for f in $(BINARY) bin/$(BINARY) $(HUB_BINARY) bin/$(HUB_BINARY); do \
		grep -aq "$(OBF_MARKER)" "$$f" || { echo "ERROR: $$f missing prod_obf marker $(OBF_MARKER)"; exit 1; }; \
	done
run: build-dev
	./$(BINARY) --config config.yaml

test:
	$(GO) test ./...

test-obf: fe-obf
	CGO_ENABLED=0 $(GO) test -tags prod_obf -count=1 ./internal/ipprotect/... ./internal/livehub/... ./internal/server/... ./web/... ./internal/bidahub/...

vet:
	$(GO) vet ./...

fmt:
	$(GO) fmt ./...

tidy:
	$(GO) mod tidy

# Cross builds — all static (CGO disabled), always prod_obf for fleet/release safety.
build-all: fe-obf build-amd64 build-arm32 build-arm64 verify-prod-obf

build-amd64: fe-obf
	@mkdir -p $(DIST)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(GO) build -tags prod_obf -trimpath -ldflags '$(LDFLAGS)' -o $(DIST)/$(BINARY)-linux-amd64 $(PKG)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(GO) build -tags prod_obf -trimpath -ldflags '$(LDFLAGS)' -o $(DIST)/$(HUB_BINARY)-linux-amd64 $(HUB_PKG)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(GO) build -tags prod_obf -trimpath -ldflags '$(LDFLAGS)' -o $(DIST)/$(AGENT_BINARY)-linux-amd64 $(AGENT_PKG)

build-arm32: fe-obf
	@mkdir -p $(DIST)
	CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 $(GO) build -tags prod_obf -trimpath -ldflags '$(LDFLAGS)' -o $(DIST)/$(BINARY)-linux-armv7 $(PKG)
	CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 $(GO) build -tags prod_obf -trimpath -ldflags '$(LDFLAGS)' -o $(DIST)/$(AGENT_BINARY)-linux-armv7 $(AGENT_PKG)

build-arm64: fe-obf
	@mkdir -p $(DIST)
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 $(GO) build -tags prod_obf -trimpath -ldflags '$(LDFLAGS)' -o $(DIST)/$(BINARY)-linux-arm64 $(PKG)
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 $(GO) build -tags prod_obf -trimpath -ldflags '$(LDFLAGS)' -o $(DIST)/$(AGENT_BINARY)-linux-arm64 $(AGENT_PKG)

verify-prod-obf:
	@for f in $(DIST)/$(BINARY)-linux-amd64 $(DIST)/$(BINARY)-linux-arm64 $(DIST)/$(BINARY)-linux-armv7 $(DIST)/$(HUB_BINARY)-linux-amd64; do \
		test -f "$$f" || { echo "ERROR: missing release binary $$f"; exit 1; }; \
		grep -aq "$(OBF_MARKER)" "$$f" || { echo "ERROR: $$f was NOT built with -tags prod_obf (missing $(OBF_MARKER))"; exit 1; }; \
	done
	@echo ">>> Verified prod_obf marker ($(OBF_MARKER)) in all release binaries."

# Sync latest verified prod_obf binaries to Ansible controller on 172.16.5.180
sync-ansible: build-all verify-prod-obf
	scp $(DIST)/$(BINARY)-linux-arm64 root@172.16.5.180:/build/armbian-build/ansible/playbook/roles/app_ksp_bida/files/kspcam
	scp $(DIST)/$(BINARY)-linux-arm64 root@172.16.5.180:/build/armbian-build/ansible/playbook/roles/app_ksp_bida/files/kspcam-linux-arm64
	scp $(DIST)/$(BINARY)-linux-armv7 root@172.16.5.180:/build/armbian-build/ansible/playbook/roles/app_ksp_bida/files/kspcam-armhf
	scp $(DIST)/$(BINARY)-linux-armv7 root@172.16.5.180:/build/armbian-build/ansible/playbook/roles/app_ksp_bida/files/kspcam-linux-armv7
	scp $(DIST)/$(BINARY)-linux-amd64 root@172.16.5.180:/build/armbian-build/ansible/playbook/roles/app_ksp_bida/files/kspcam-linux-amd64
	scp $(DIST)/$(AGENT_BINARY)-linux-arm64 $(DIST)/$(AGENT_BINARY)-linux-armv7 $(DIST)/$(AGENT_BINARY)-linux-amd64 root@172.16.5.180:/build/armbian-build/ansible/playbook/roles/app_ksp_bida/files/
	ssh root@172.16.5.180 'for f in /build/armbian-build/ansible/playbook/roles/app_ksp_bida/files/kspcam /build/armbian-build/ansible/playbook/roles/app_ksp_bida/files/kspcam-linux-arm64 /build/armbian-build/ansible/playbook/roles/app_ksp_bida/files/kspcam-armhf /build/armbian-build/ansible/playbook/roles/app_ksp_bida/files/kspcam-linux-armv7 /build/armbian-build/ansible/playbook/roles/app_ksp_bida/files/kspcam-linux-amd64; do grep -aq "$(OBF_MARKER)" "$$f" || exit 1; done'
	@echo ">>> Successfully synced & verified prod_obf binaries on Ansible controller (172.16.5.180)."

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
