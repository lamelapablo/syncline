// Command syncline is a two-way OneDrive sync client for Linux.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/lamelapablo/syncline/internal/auth"
	"github.com/lamelapablo/syncline/internal/cache"
	"github.com/lamelapablo/syncline/internal/cli"
	"github.com/lamelapablo/syncline/internal/engine"
	"github.com/lamelapablo/syncline/internal/graph"
	"github.com/lamelapablo/syncline/internal/meta"
	"github.com/lamelapablo/syncline/internal/mount"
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
		Mount:    newMount(graphClient, syncRoot),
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

// newMount returns a function that opens the state and the content cache and
// runs the files-on-demand service on syncRoot until its context ends.
func newMount(client *graph.Client, syncRoot string) cli.MountFunc {
	return func(ctx context.Context, ready func()) (err error) {
		statePath, err := state.DefaultPath()
		if err != nil {
			return err
		}
		store, err := state.Open(ctx, statePath)
		if err != nil {
			return err
		}
		defer func() {
			if cerr := store.Close(); cerr != nil && err == nil {
				err = fmt.Errorf("closing state: %w", cerr)
			}
		}()

		cacheDir, err := cache.DefaultDir()
		if err != nil {
			return err
		}

		svc := &mount.Service{
			Dir:       syncRoot,
			State:     store,
			Refresher: &meta.Refresher{Remote: client, State: store},
			Cache:     cache.New(cacheDir, client),
			Logger:    slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn})),
			OnReady:   ready,
		}
		return svc.Run(ctx)
	}
}
