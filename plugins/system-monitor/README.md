# mterm System Monitor plugin

Official read-only example plugin for local host metrics. It is built as an
independent Go module and `.mterm-plugin` package; it is never linked into the
main `mterm` executable.

The plugin reads CPU, memory, swap, uptime, load average, disks, network
counters and process summaries through the cross-platform pure-Go `gopsutil`
library. It never calls shell commands, never reads process command lines or
environments, never writes telemetry and never persists sample history.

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
