// Command mterm-plugin-system-monitor is the standalone System Monitor plugin.
package main

import (
	"os"

	pluginapi "mterm/pkg/pluginapi/v1"

	"mterm/plugins/system-monitor/internal/collector"
	pluginimpl "mterm/plugins/system-monitor/internal/plugin"
)

func main() {
	os.Exit(run())
}

func run() int {
	host := pluginapi.NewHostClient(os.Stdout)
	defer host.Close(nil)
	service := pluginimpl.NewServiceWithRemote(collector.NewGopsutilCollector(), pluginimpl.NewHostRemoteSampler(host))
	defer service.Close()
	return serveRPCWithHost(service, os.Stdin, host)
}
