#!/bin/sh
# Optional integration smoke test for the standalone Kubernetes plugin.
# Requires: kind, kubectl, go and python3. Creates and deletes its own kind cluster.
set -eu

cd "$(dirname "$0")/.."
for cmd in kind kubectl go python3; do
	command -v "$cmd" >/dev/null 2>&1 || { echo "plugin-k8s-kind-smoke: missing $cmd" >&2; exit 2; }
done

cluster="mterm-plugin-smoke-$$"
tmp=$(mktemp -d)
cleanup() {
	kind delete cluster --name "$cluster" >/dev/null 2>&1 || true
	rm -rf "$tmp"
}
trap cleanup EXIT INT TERM

kind create cluster --name "$cluster" --wait 180s >/dev/null
kind get kubeconfig --name "$cluster" >"$tmp/kubeconfig"
(cd plugins/k8s && CGO_ENABLED=0 go build -trimpath -buildvcs=false -o "$tmp/mterm-plugin-k8s" ./cmd/mterm-plugin-k8s)
context=$(KUBECONFIG="$tmp/kubeconfig" kubectl config current-context)

python3 - "$tmp/mterm-plugin-k8s" "$tmp/kubeconfig" "$context" <<'PY'
import json, os, subprocess, sys, time

binary, kubeconfig, context = sys.argv[1:4]
proc = subprocess.Popen([binary], stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, bufsize=1)
next_id = 0

def send(method, params=None, notification=False):
    global next_id
    message = {"jsonrpc": "2.0", "method": method}
    if not notification:
        next_id += 1
        message["id"] = next_id
    if params is not None:
        message["params"] = params
    proc.stdin.write(json.dumps(message, separators=(",", ":")) + "\n")
    proc.stdin.flush()
    return next_id

def read_response(request_id, timeout=40):
    deadline = time.time() + timeout
    while time.time() < deadline:
        line = proc.stdout.readline()
        if not line:
            err = proc.stderr.read()
            raise SystemExit(f"plugin exited before response {request_id}: {err}")
        try:
            message = json.loads(line)
        except json.JSONDecodeError:
            raise SystemExit(f"invalid plugin frame: {line!r}")
        if message.get("id") == request_id:
            if "error" in message:
                raise SystemExit(f"plugin RPC error: {message['error']}")
            return message.get("result", {})
    raise SystemExit(f"timed out waiting for response {request_id}")

manifest = json.load(open("plugins/k8s/manifest.json", encoding="utf-8"))
config = {"kubeconfigPath": kubeconfig, "context": context, "namespace": "default", "refreshIntervalSeconds": 15}
init_id = send("plugin.initialize", {
    "apiVersion": "mterm.plugin/v1", "hostVersion": "0.0.1",
    "pluginId": manifest["id"], "pluginVersion": manifest["version"], "target": "linux-amd64",
    "locale": "en-US", "permissions": manifest["permissions"], "config": config,
    "declaredEntries": manifest["entries"], "hostMethods": [],
})
init = read_response(init_id)
assert init.get("healthy") is True and init.get("apiVersion") == "mterm.plugin/v1", init
send("plugin.initialized", {}, notification=True)

def open_view():
    req = send("plugin.ui.call", {
        "action": "open", "entryId": "kubernetes", "session": {"key": "kind-smoke"},
    })
    return read_response(req)

response = open_view()
view = response.get("view", {})
text = json.dumps(view)
assert view.get("type") == "page", view
assert "Setup required" not in text and "Kubeconfig required" not in text, text
assert "Nodes" in text and "Pods" in text, text
assert "Cluster overview" in text and '"type": "tabs"' in text, text[:1000]
assert context in text, (context, text[:500])
assert "\"tone\":\"danger\"" not in text, text[:1000]
# A second refresh exercises the live API client after the first overview load.
reload_id = send("plugin.ui.call", {
    "action": "event", "entryId": "kubernetes",
    "value": {"kind": "refresh", "eventId": "kind-refresh-1"},
})
reloaded = read_response(reload_id)
assert reloaded.get("view", {}).get("type") == "page", reloaded
shutdown_id = send("plugin.shutdown", {})
read_response(shutdown_id)
proc.wait(timeout=15)
if proc.returncode != 0:
    raise SystemExit(f"plugin exited with {proc.returncode}: {proc.stderr.read()}")
print("plugin-k8s-kind-smoke: overview and refresh verified")
PY
