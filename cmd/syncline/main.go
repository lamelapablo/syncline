// Command syncline is a two-way OneDrive sync client for Linux.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/lamelapablo/syncline/internal/cli"
)

func main() {
	os.Exit(run())
}

// run is separate from main so its deferred calls execute before os.Exit,
// which would otherwise skip them.
func run() int {
	// Cancel the context on Ctrl+C or SIGTERM so commands can stop cleanly.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	app := &cli.App{
		Stdout: os.Stdout,
		Stderr: os.Stderr,
	}
	return app.Run(ctx, os.Args[1:])
}
