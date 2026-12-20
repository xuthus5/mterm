#!/bin/sh
# Enforces mterm's dependency direction:
# presentation -> application -> domain
# infrastructure -> application/domain ports (never presentation)
set -eu

cd "$(dirname "$0")/.."
tmp=$(mktemp)
trap 'rm -f "$tmp"' EXIT

go list -f '{{.ImportPath}}|{{join .Imports " "}}' ./... >"$tmp"

failed=0
report() {
	echo "architecture violation: $1" >&2
	failed=1
}

while IFS='|' read -r pkg imports; do
	for imp in $imports; do
		case "$pkg" in
		mterm/internal/domain|mterm/internal/domain/*)
			case "$imp" in
			mterm/internal/application*|mterm/internal/infrastructure*|mterm/internal/presentation*|mterm/internal/platform*|github.com/egoist/mygo*|go.etcd.io/bbolt*|github.com/pkg/sftp*)
				report "domain package $pkg imports $imp"
				;;
			esac
			;;
		mterm/internal/application|mterm/internal/application/*)
			case "$imp" in
			mterm/internal/infrastructure*|mterm/internal/presentation*|mterm/internal/platform*|github.com/egoist/mygo*|go.etcd.io/bbolt*|github.com/pkg/sftp*)
				report "application package $pkg imports $imp"
				;;
			esac
			;;
		mterm/internal/presentation|mterm/internal/presentation/*)
			case "$imp" in
			mterm/internal/infrastructure*|mterm/internal/store*|github.com/pkg/sftp*|go.etcd.io/bbolt*)
				report "presentation package $pkg imports $imp"
				;;
			esac
			;;
		mterm/internal/infrastructure|mterm/internal/infrastructure/*)
			case "$imp" in
			mterm/internal/presentation*) report "infrastructure package $pkg imports $imp" ;;
			esac
			;;
		esac
		if [ "$imp" = "go.etcd.io/bbolt" ] && [ "$pkg" != "mterm/internal/infrastructure/store/bbolt" ]; then
			report "$pkg imports go.etcd.io/bbolt directly"
		fi
	done
done <"$tmp"

if [ "$failed" -ne 0 ]; then
	exit 1
fi
echo "architecture boundaries OK"
