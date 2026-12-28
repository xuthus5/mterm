#!/bin/sh
# Enforces runtime-plugin isolation and the public SDK boundary.
set -eu

cd "$(dirname "$0")/.."
failed=0
report() {
	echo "plugin boundary violation: $1" >&2
	failed=1
}

# 1. The public plugin API must depend only on the Go standard library.
api_deps=$(go list -f '{{join .Deps "\n"}}' ./pkg/pluginapi/v1)
printf '%s\n' "$api_deps" | while IFS= read -r dep; do
	case "$dep" in
	mterm/*|github.com/*|k8s.io/*|go.etcd.io/*|golang.org/*)
		echo "plugin boundary violation: pkg/pluginapi/v1 depends on $dep" >&2
		exit 91
		;;
	esac
done || failed=1
if printf '%s\n' "$api_deps" | grep -q '^plugin$'; then
	report "pkg/pluginapi/v1 imports Go plugin.Open support"
fi

# 2. The main application must not link official plugins or their heavy
#    optional backends.
main_deps=$(go list -deps ./cmd/mterm)
if printf '%s\n' "$main_deps" | grep -Eq '^(mterm/plugins/|k8s\.io/|github\.com/shirou/gopsutil/|plugin$)'; then
	printf '%s\n' "$main_deps" | grep -E '^(mterm/plugins/|k8s\.io/|github\.com/shirou/gopsutil/|plugin$)' >&2
	report "cmd/mterm links a plugin runtime or forbidden backend dependency"
fi
if go list -f '{{.ImportPath}}|{{join .Imports " "}}' ./internal/domain/... ./internal/application/... |
	grep -Eq '\|(.* )?(net/http|os/exec)( |$)'; then
	report "domain/application imports HTTP or subprocess packages owned by infrastructure"
fi
if grep -Eq '^[[:space:]]*(require|replace)[[:space:]]+.*(k8s\.io/|github\.com/shirou/gopsutil)' go.mod; then
	report "root go.mod declares Kubernetes or system-metrics dependencies"
fi
if grep -R -n --include='*.go' --exclude-dir=third_party --exclude-dir=plugins 'mygo\.Use' cmd/mterm internal/application internal/domain internal/infrastructure/plugins 2>/dev/null; then
	report "runtime plugin code or core layers use MyGo compile-time plugins"
fi
if grep -R -n --include='*.go' --exclude-dir=third_party --exclude-dir=plugins '\bplugin\.Open\b' . 2>/dev/null; then
	report "Go plugin.Open is used instead of an independent runtime process"
fi

# 3. Official modules may import only the public SDK, their own module, and
#    explicit third-party runtime dependencies. They must never import mterm's
#    internal packages, bbolt, MyGo, or SFTP adapters.
for module in plugins/k8s plugins/system-monitor; do
	[ -f "$module/go.mod" ] || { report "$module/go.mod is missing"; continue; }
	list=$(cd "$module" && go list -f '{{.ImportPath}}|{{join .Imports " "}}' ./...)
	printf '%s\n' "$list" | while IFS='|' read -r pkg imports; do
		for imp in $imports; do
			case "$imp" in
			mterm/internal*|go.etcd.io/bbolt*|github.com/egoist/mygo*|github.com/pkg/sftp*)
				echo "plugin boundary violation: $pkg imports $imp" >&2
				exit 92
				;;
			esac
		done
	done || failed=1
done

if [ "$failed" -ne 0 ]; then
	exit 1
fi
echo "plugin boundaries OK"
