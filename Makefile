# SPDX-FileCopyrightText: 2026 Ahmed Mughram
# SPDX-License-Identifier: GPL-3.0-only

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo unknown)
STATICCHECK_VERSION = v0.8.2
HELPERS = internal/guest/bin/harbour-guest-linux-arm64 internal/guest/bin/harbour-guest-linux-amd64

.PHONY: build helpers test test-vm test-service test-parts speed check lint readme-logo clean

build: helpers
	go build -trimpath -ldflags '-X main.version=$(VERSION)' -o bin/harbour ./cmd/harbour

helpers: $(HELPERS)

internal/guest/bin/harbour-guest-linux-%: $(wildcard cmd/harbour-guest/*.go internal/nearby/*.go internal/pick/*.go) go.mod
	CGO_ENABLED=0 GOOS=linux GOARCH=$* go build -trimpath -ldflags '-s -w' -o $@ ./cmd/harbour-guest

test: helpers
	go test -race ./...

# These tests start real virtual machines. They need a Mac and an internet
# connection for the first download.
test-vm: helpers
	HARBOUR_VM_TESTS=1 go test -count=1 -p 1 ./internal/engine ./internal/run ./cmd/harbour -run VM -v

# These tests set up real background services on this Mac, with names and folders
# of their own, and remove them again. One of them downloads a small image and
# records which sites the service contacts.
test-service: helpers
	HARBOUR_SERVICE_TESTS=1 go test -count=1 ./cmd/harbour -run 'System|StopEnds' -v

# These tests run each part in the folder "parts" and each example of harbour init
# in real virtual machines. They download more than 1 GB.
test-parts: helpers
	HARBOUR_VM_TESTS=1 HARBOUR_PARTS_TESTS=1 go test -count=1 -timeout 40m ./internal/run -run 'MaintainedParts|Drafts' -v

# This measures whole runs in real virtual machines. With OLD, a commit or branch,
# that build and the current one take turns. With BUDGET=1, it fails if a run is
# slower than docs/performance.md allows. Close other programs first.
speed: OLD_FOLDER = $(or $(TMPDIR:/=),/tmp)/harbour-speed-old
speed: build
ifdef OLD
	rm -rf $(OLD_FOLDER) && mkdir -p $(OLD_FOLDER)
	git archive $(OLD) | tar -x -C $(OLD_FOLDER)
	$(MAKE) -C $(OLD_FOLDER) build VERSION=old
endif
	HARBOUR_SPEED="$(if $(OLD),$(OLD_FOLDER)/bin/harbour) $(CURDIR)/bin/harbour" HARBOUR_SPEED_BUDGET=$(BUDGET) HARBOUR_SPEED_ROUNDS=$(ROUNDS) \
		go test -count=1 -timeout 60m ./cmd/harbour -run 'TestSpeed$$' -v

check: helpers
	test -z "$$(gofmt -l cmd internal)"
	go vet ./...
	GOOS=linux go vet ./...
	$(call logo,#1B0B4D) | cmp - assets/readme/logo-light.svg
	$(call logo,#E8EDFF) | cmp - assets/readme/logo-dark.svg

# This is separate from "check", because it downloads the checking tool.
lint: helpers
	go run honnef.co/go/tools/cmd/staticcheck@$(STATICCHECK_VERSION) -checks all ./...

# GitHub cannot color a picture in the README, so it needs a copy of the name
# for each of its themes. The anchor in it is blue in both.
logo = sed -e 's/class="anchor"/fill="\#466EFF"/' -e 's/fill="currentColor"/fill="$(1)"/' assets/brand/wordmark.svg

readme-logo:
	mkdir -p assets/readme
	$(call logo,#1B0B4D) > assets/readme/logo-light.svg
	$(call logo,#E8EDFF) > assets/readme/logo-dark.svg

clean:
	rm -rf bin $(HELPERS)
