#!/bin/sh
# Reproduces the Linux amd64 gate from a clean checkout. GitHub Actions runs
# this plus the six-target build matrix (Linux/Windows/macOS x amd64/arm64).
set -eu

cd "$(dirname "$0")/.."

if git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
	go mod tidy
	git diff --exit-code -- go.mod go.sum
	(cd plugins/system-monitor && go mod tidy && git diff --exit-code -- go.mod go.sum)
	(cd plugins/k8s && go mod tidy && git diff --exit-code -- go.mod go.sum)
else
	echo "ci-local: git metadata unavailable; skipping tidy diff check" >&2
	go mod tidy
	(cd plugins/system-monitor && go mod tidy)
	(cd plugins/k8s && go mod tidy)
fi

test -z "$(gofmt -l $(find . -path ./third_party -prune -o -name '*.go' -print))"
sh scripts/check-architecture.sh
sh scripts/check-plugin-boundaries.sh
go vet ./...
(cd plugins/system-monitor && go vet ./...)
(cd plugins/k8s && go vet ./...)
go test ./...
(cd plugins/system-monitor && go test ./...)
(cd plugins/k8s && go test ./...)
go test -race ./...
(cd plugins/system-monitor && go test -race ./...)
(cd plugins/k8s && go test -race ./...)
go build ./...

# Verify both official modules build without cgo for every supported target.
for target in linux/amd64 linux/arm64 windows/amd64 windows/arm64 darwin/amd64 darwin/arm64; do
	goos=${target%/*}
	goarch=${target#*/}
	out=$(mktemp -d)
	(cd plugins/system-monitor && CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
		go build -trimpath -buildvcs=false -o "$out/mterm-plugin-system-monitor" ./cmd/mterm-plugin-system-monitor)
	(cd plugins/k8s && CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
		go build -trimpath -buildvcs=false -o "$out/mterm-plugin-k8s" ./cmd/mterm-plugin-k8s)
	rm -rf "$out"
done

go tool mygo build -platform linux/amd64
sh scripts/release-manifest.sh dist/linux-amd64
(cd dist/linux-amd64 && sha256sum -c SHA256SUMS)
