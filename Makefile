# SPDX-FileCopyrightText: 2026 Ahmed Mughram
# SPDX-License-Identifier: GPL-3.0-only

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo unknown)
HELPERS = internal/guest/bin/harbour-guest-linux-arm64 internal/guest/bin/harbour-guest-linux-amd64

.PHONY: build helpers test test-vm check clean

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

check: helpers
	test -z "$$(gofmt -l cmd internal)"
	go vet ./...
	GOOS=linux go vet ./...

clean:
	rm -rf bin $(HELPERS)
