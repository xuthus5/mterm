#!/bin/sh
# Prints the release version for CI: a tag (without leading v) when building a
# tag, otherwise the version in mygo.json.
set -eu

if [ "${GITHUB_REF_TYPE:-}" = "tag" ] && [ -n "${GITHUB_REF_NAME:-}" ]; then
	version=${GITHUB_REF_NAME#v}
else
	root=$(CDPATH= cd -- "$(dirname "$0")/../.." && pwd)
	version=$(sed -n 's/.*"version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$root/mygo.json" | head -n 1)
fi

[ -n "$version" ] || { echo "could not resolve version" >&2; exit 1; }
printf '%s\n' "$version"
