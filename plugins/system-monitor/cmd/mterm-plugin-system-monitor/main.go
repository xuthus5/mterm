// Command mterm-plugin-system-monitor is the standalone System Monitor plugin.
package main

import (
	"os"

	"mterm/plugins/system-monitor/internal/collector"
	pluginimpl "mterm/plugins/system-monitor/internal/plugin"
)

func main() {
	os.Exit(run())
}

func run() int {
	service := pluginimpl.NewService(collector.NewGopsutilCollector())
	defer service.Close()
	return serveRPC(service, os.Stdin, os.Stdout)
}
