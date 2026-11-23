// Command syncline is a two-way OneDrive sync client for Linux.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/lamelapablo/syncline/internal/auth"
	"github.com/lamelapablo/syncline/internal/cli"
	"github.com/lamelapablo/syncline/internal/engine"
	"github.com/lamelapablo/syncline/internal/graph"
	"github.com/lamelapablo/syncline/internal/state"
	"github.com/lamelapablo/syncline/internal/trash"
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

	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "syncline: %v\n", err)
		return cli.ExitError
	}
	syncRoot := filepath.Join(home, "OneDrive")

	authClient := auth.NewClient()
	tokens := auth.NewFileStore(tokenPath)
	graphClient := graph.NewClient(auth.NewTokenSource(authClient, tokens))

	app := &cli.App{
		Stdout:   os.Stdout,
		Stderr:   os.Stderr,
		Auth:     authClient,
		Tokens:   tokens,
		Graph:    graphClient,
		Pull:     newPull(graphClient, syncRoot),
		SyncRoot: syncRoot,
	}
	return app.Run(ctx, os.Args[1:])
}

// newPull returns a function that opens the sync state, pulls into syncRoot
// and closes the state again.
func newPull(remote engine.Remote, syncRoot string) cli.PullFunc {
	return func(ctx context.Context) (sum engine.Summary, err error) {
		statePath, err := state.DefaultPath()
		if err != nil {
			return sum, err
		}
		store, err := state.Open(ctx, statePath)
		if err != nil {
			return sum, err
		}
		defer func() {
			if cerr := store.Close(); cerr != nil && err == nil {
				err = fmt.Errorf("closing state: %w", cerr)
			}
		}()

		homeTrash, err := trash.Home()
		if err != nil {
			return sum, err
		}

		e := &engine.Engine{Remote: remote, State: store, Trash: homeTrash, Root: syncRoot}
		return e.Pull(ctx)
	}
}
