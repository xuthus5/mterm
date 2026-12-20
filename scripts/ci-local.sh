#!/bin/sh
# Reproduces the Linux amd64 gate from a clean checkout. GitHub Actions runs
# this plus the six-target build matrix (Linux/Windows/macOS x amd64/arm64).
set -eu

cd "$(dirname "$0")/.."

if git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
	go mod tidy
	git diff --exit-code -- go.mod go.sum
else
	echo "ci-local: git metadata unavailable; skipping tidy diff check" >&2
	go mod tidy
fi

test -z "$(gofmt -l $(find . -path ./third_party -prune -o -name '*.go' -print))"
sh scripts/check-architecture.sh
go vet ./...
go test ./...
go test -race ./...
go build ./...
go tool mygo build -platform linux/amd64
sh scripts/release-manifest.sh dist/linux-amd64
(cd dist/linux-amd64 && sha256sum -c SHA256SUMS)
