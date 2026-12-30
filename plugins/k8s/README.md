# mterm Kubernetes plugin

Official read-only Kubernetes operations plugin. In an SSH session it queries
the remote cluster through mterm's host-side, fixed read-only `kubectl`
whitelist using the live SSH transport of that pane and the remote user's
kubeconfig. In a local shell session it uses `k8s.io/client-go` with an
explicitly selected local kubeconfig. It is an independent Go module and
`.mterm-plugin` package; none of the Kubernetes dependencies are linked into
the main `mterm` executable.

Cluster access remains strictly read-only. The dock renders a compact
monitoring view with semantic Overview cards (Nodes, Pods, Workloads, Warning
events), a Needs attention list, tabbed resource navigation, and structured
rows with a right-hand action column. Every resource type has a planned
summary, search/health filter/sort controls and bounded 20-item paging over the
fetched subset. Details show quick facts, conditions, labels/annotations,
containers, owners and related events.

Pod actions add a terminal workflow without mutating the cluster:
`Enter`, `Logs` and `Describe in terminal` only insert a fully qualified
`kubectl` command (`--context`, `-n`, `-c`, plus `--kubeconfig` for local
custom paths) into the current session terminal through bracketed paste and
focus it. Nothing is submitted until the user presses Enter. Multi-container
Pods open a container chooser first; inline log preview remains bounded to
100 lines / 32 KiB per container. Workloads, Services and Nodes can drill down
to related Pods using validated label or `spec.nodeName` selectors.

For a local shell the user must enter an explicit kubeconfig path; the plugin
never scans the home directory or copies kubeconfig content into bbolt/state.
For an SSH session the remote host must provide `kubectl` and the remote user's
kubeconfig; the plugin never falls back to the local kubeconfig. The host and
plugin never request Kubernetes Secrets or write resources, never expose Pod
environment variables or mounts, and never log authorization headers or tokens.
Terminal insertion is additionally gated by `session:terminal-insert`, requires
the originating plugin session/pane, rejects control characters, newlines,
oversized text and full-screen terminals, and does not auto-submit commands.

Build locally from the repository root:

```sh
go run ./cmd/mterm-plugin-pack package \
  --module-dir plugins/k8s \
  --binary mterm-plugin-k8s \
  --target linux-amd64 \
  --key-file "$HOME/.config/mygo/plugin-keys/mterm-official-plugin.key" \
  --output dist/plugins/official/linux-amd64/mterm-plugin-k8s.mterm-plugin
```
