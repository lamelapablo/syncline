// Command syncline is a two-way OneDrive sync client for Linux.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/lamelapablo/syncline/internal/auth"
	"github.com/lamelapablo/syncline/internal/cli"
	"github.com/lamelapablo/syncline/internal/graph"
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

	tokenPath, err := auth.DefaultTokenPath()
	if err != nil {
		fmt.Fprintf(os.Stderr, "syncline: %v\n", err)
		return cli.ExitError
	}

	authClient := auth.NewClient()
	store := auth.NewFileStore(tokenPath)

	app := &cli.App{
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		Auth:   authClient,
		Tokens: store,
		Graph:  graph.NewClient(auth.NewTokenSource(authClient, store)),
	}
	return app.Run(ctx, os.Args[1:])
}
