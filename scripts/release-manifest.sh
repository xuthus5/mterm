#!/bin/sh
# Writes SHA256SUMS and release-manifest.json for a MyGo product directory.
set -eu

dir=${1:-dist/linux-amd64}
version=${2:-${RELEASE_VERSION:-}}
[ -d "$dir" ] || { echo "release-manifest: no directory $dir" >&2; exit 2; }

script_dir=$(CDPATH= cd -- "$(dirname "$0")" && pwd)
repo_root=$(dirname "$script_dir")
platform=$(basename "$dir")

if [ -z "$version" ]; then
	version=$(sed -n 's/^[[:space:]]*"version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$repo_root/mygo.json" 2>/dev/null | head -n 1)
fi
[ -n "$version" ] || version=unknown

hash_file() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$@"
	else
		shasum -a 256 "$@"
	fi
}

cd "$dir"
find . -maxdepth 1 -type f ! -name SHA256SUMS ! -name release-manifest.json |
	sed 's#^\./##' | sort | while IFS= read -r f; do
	hash_file "$f"
done >SHA256SUMS

{
	printf '{\n  "name": "mterm",\n  "version": "%s",\n  "platform": "%s",\n  "files": [\n' "$version" "$platform"
	first=1
	while IFS= read -r line; do
		sum=${line%%  *}
		name=${line#*  }
		[ "$name" = "SHA256SUMS" ] && continue
		[ "$name" = "release-manifest.json" ] && continue
		[ "$first" = 1 ] || printf ',\n'
		first=0
		printf '    {"name": "%s", "sha256": "%s"}' "$name" "$sum"
	done <SHA256SUMS
	printf '\n  ],\n  "dependencies": {\n'
	case "$platform" in
	linux-*)
		printf '    "libghostty-vt": "runtime .so, bundled in this directory",\n'
		printf '    "gtk4": ">=4.14 at runtime",\n'
		printf '    "webkitgtk": "not required: mterm uses MyGo native UI"\n'
		;;
	windows-*)
		printf '    "libghostty-vt": "runtime ghostty-vt.dll, bundled in this directory",\n'
		printf '    "windows": "Windows 10 or later"\n'
		;;
	darwin-*)
		printf '    "libghostty-vt": "runtime libghostty-vt.dylib, bundled in the app bundle",\n'
		printf '    "macos": ">=13 at runtime"\n'
		;;
	*)
		printf '    "libghostty-vt": "bundled runtime library"\n'
		;;
	esac
	printf '  }\n}\n'
} >release-manifest.json

hash_file release-manifest.json >>SHA256SUMS
printf 'release-manifest: wrote %s/SHA256SUMS and release-manifest.json\n' "$dir"
