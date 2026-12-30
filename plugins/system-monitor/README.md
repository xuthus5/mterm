# mterm System Monitor plugin

Official read-only system metrics plugin for the current terminal session. In
an SSH session it asks mterm's host to run its fixed read-only Linux probe over
the live SSH transport that owns that pane; in a local shell session it uses the
in-plugin cross-platform collector. It is built as an independent Go module and
`.mterm-plugin` package and is never linked into the main `mterm` executable.

The plugin renders a compact monitoring dashboard in the session dock: golden
signal tiles for CPU, memory, worst disk mount and network throughput, 60-sample
CPU/load/memory/network charts, per-core load bars, colored disk and interface
lists, and a filterable top-process table. Semantic tones and a resource
pressure banner highlight saturation and interface errors. It shows these
metrics for the active SSH session without substituting local metrics when the
remote probe fails or the session is disconnected. The local collector uses
`gopsutil`; the plugin itself never accepts a command from a remote response,
never reads process command lines or environments, never writes telemetry and
never persists sample history.

Samples run only while the declarative dock panel is visible. History is kept
in memory for at most 60 points per series and is released when the plugin
process exits.

Build locally from the repository root:

```sh
go run ./cmd/mterm-plugin-pack package \
  --module-dir plugins/system-monitor \
  --binary mterm-plugin-system-monitor \
  --target linux-amd64 \
  --key-file "$HOME/.config/mygo/plugin-keys/mterm-official-plugin.key" \
  --output dist/plugins/official/linux-amd64/mterm-plugin-system-monitor.mterm-plugin
```
