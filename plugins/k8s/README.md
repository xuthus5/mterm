# mterm Kubernetes plugin

Official read-only Kubernetes operations plugin. In an SSH session it queries
the remote cluster through mterm's host-side, fixed read-only `kubectl`
whitelist using the live SSH transport of that pane and the remote user's
kubeconfig. In a local shell session it uses `k8s.io/client-go` with an
explicitly selected local kubeconfig. It is an independent Go module and
`.mterm-plugin` package; none of the Kubernetes dependencies are linked into
the main `mterm` executable.

P0 is strictly read-only: overview, nodes, deployments, statefulsets,
daemonsets, jobs, cronjobs, pods, services, ingresses, events, resource
details and explicitly requested bounded Pod logs.

For a local shell the user must enter an explicit kubeconfig path; the plugin
never scans the home directory or copies kubeconfig content into bbolt/state.
For an SSH session the remote host must provide `kubectl` and the remote user's
kubeconfig; the plugin never falls back to the local kubeconfig. The host and
plugin never request Kubernetes Secrets or write resources, never expose Pod
environment variables or mounts, and never log authorization headers or tokens.

Build locally from the repository root:

```sh
go run ./cmd/mterm-plugin-pack package \
  --module-dir plugins/k8s \
  --binary mterm-plugin-k8s \
  --target linux-amd64 \
  --key-file "$HOME/.config/mygo/plugin-keys/mterm-official-plugin.key" \
  --output dist/plugins/official/linux-amd64/mterm-plugin-k8s.mterm-plugin
```
