// Command vikunja-agent-mcp-updater upgrades, rolls back, and checks a Podman
// Quadlet installation of vikunja-agent-mcp using verified GHCR attestations.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/mikomiel/vikunja-agent-mcp/internal/updater"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := updater.Run(ctx, os.Args[1:], updater.Config{
		Env:    os.LookupEnv,
		Stdin:  os.Stdin,
		Stdout: os.Stdout,
		Stderr: os.Stderr,
	}); err != nil {
		fmt.Fprintln(os.Stderr, updater.Name+":", err)
		os.Exit(1)
	}
}
