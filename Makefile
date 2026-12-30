# SPDX-FileCopyrightText: 2026 Ahmed Mughram
# SPDX-License-Identifier: GPL-3.0-only

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo unknown)
HELPERS = internal/guest/bin/harbour-guest-linux-arm64 internal/guest/bin/harbour-guest-linux-amd64

.PHONY: build helpers test test-vm test-service check readme-logo clean

build: helpers
	go build -trimpath -ldflags '-X main.version=$(VERSION)' -o bin/harbour ./cmd/harbour

helpers: $(HELPERS)

internal/guest/bin/harbour-guest-linux-%: $(wildcard cmd/harbour-guest/*.go) go.mod
	CGO_ENABLED=0 GOOS=linux GOARCH=$* go build -trimpath -ldflags '-s -w' -o $@ ./cmd/harbour-guest

test: helpers
	go test -race ./...

# These tests start real virtual machines. They need a Mac and an internet
# connection for the first download.
test-vm: helpers
	HARBOUR_VM_TESTS=1 go test -count=1 ./internal/run -run VM -v

# These tests set up real background services on this Mac, with names and folders
# of their own, and remove them again.
test-service: helpers
	HARBOUR_SERVICE_TESTS=1 go test -count=1 ./cmd/harbour -run 'System|StopEnds' -v

check: helpers
	test -z "$$(gofmt -l cmd internal)"
	go vet ./...
	GOOS=linux go vet ./...
	$(call logo,#1F3DFF,#1B0B4D) | cmp - assets/readme/logo-light.svg
	$(call logo,#1F3DFF,#E8EDFF) | cmp - assets/readme/logo-dark.svg

# GitHub cannot color a picture in the README, so it needs a copy of the logo
# for each of its themes. The colors are those of the icon and of the name.
logo = sed -e 's/class="iconmark" fill="currentColor"/fill="$(1)"/' -e 's/class="wordmark" fill="currentColor"/fill="$(2)"/' assets/brand/brandmark.svg

readme-logo:
	mkdir -p assets/readme
	$(call logo,#1F3DFF,#1B0B4D) > assets/readme/logo-light.svg
	$(call logo,#1F3DFF,#E8EDFF) > assets/readme/logo-dark.svg

clean:
	rm -rf bin $(HELPERS)
