# mterm Kubernetes plugin

Official read-only Kubernetes operations example plugin. It is an independent
Go module and `.mterm-plugin` package using `k8s.io/client-go`; none of the
Kubernetes dependencies are linked into the main `mterm` executable.

P0 is strictly read-only: overview, nodes, deployments, statefulsets,
daemonsets, jobs, cronjobs, pods, services, ingresses, events, resource
details and explicitly requested bounded Pod logs.

The user must enter an explicit kubeconfig path. The plugin never scans the
home directory, never copies kubeconfig content into bbolt/state, never
requests Kubernetes Secrets, never reads Pod environment variables or mounts,
and never logs authorization headers or tokens.

Build locally from the repository root:

```sh
go run ./cmd/mterm-plugin-pack package \
  --module-dir plugins/k8s \
  --binary mterm-plugin-k8s \
  --target linux-amd64 \
  --key-file "$HOME/.config/mygo/plugin-keys/mterm-official-plugin.key" \
  --output dist/plugins/official/linux-amd64/mterm-plugin-k8s.mterm-plugin
```
