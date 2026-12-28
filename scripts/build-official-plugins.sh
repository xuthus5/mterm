#!/bin/sh
# Builds, signs and indexes the independent official plugin packages.
# Required environment variables:
#   MTERM_OFFICIAL_PLUGIN_PRIVATE_KEY  base64 Ed25519 official publisher key
#   MTERM_OFFICIAL_MARKET_PRIVATE_KEY  base64 Ed25519 official market key
# Usage: scripts/build-official-plugins.sh [targets|all] [output-dir] [resources-root] [asset-base-url]
set -eu

cd "$(dirname "$0")/.."
targets=${1:-all}
output=${2:-dist/official-plugins}
resources=${3:-resources}
asset_base=${4:-https://github.com/xuthus5/mterm/releases/latest/download}

test -n "${MTERM_OFFICIAL_PLUGIN_PRIVATE_KEY:-}" || {
	echo "build-official-plugins: MTERM_OFFICIAL_PLUGIN_PRIVATE_KEY is required" >&2
	exit 1
}
test -n "${MTERM_OFFICIAL_MARKET_PRIVATE_KEY:-}" || {
	echo "build-official-plugins: MTERM_OFFICIAL_MARKET_PRIVATE_KEY is required" >&2
	exit 1
}

go run ./cmd/mterm-plugin-pack \
	-targets "${targets}" \
	-output "${output}" \
	-resources "${resources}" \
	-asset-base-url "${asset_base}"
