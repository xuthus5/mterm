// Command mterm-mcp is the stdio MCP bridge for a running mterm instance. It
// never opens mterm.db or performs SSH/SFTP itself.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"mterm/internal/localipc"
	"mterm/internal/mcpbridge"
)

var version = "dev"

func main() {
	defaultPath, _ := localipc.DefaultPath()
	ipcFile := flag.String("ipc-file", defaultPath, "path to mterm's protected mcp-ipc.json descriptor")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	bridge := mcpbridge.New(mcpbridge.Config{
		IPCFile: *ipcFile,
		Stderr:  os.Stderr,
	})
	if err := bridge.Run(ctx, os.Stdin, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "mterm-mcp: %v\n", err)
		os.Exit(1)
	}
}
