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
	"github.com/lamelapablo/syncline/internal/edits"
	"github.com/lamelapablo/syncline/internal/graph"
	"github.com/lamelapablo/syncline/internal/meta"
	"github.com/lamelapablo/syncline/internal/mount"
	"github.com/lamelapablo/syncline/internal/state"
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
		Mount:    newMount(graphClient, syncRoot),
		SyncRoot: syncRoot,
	}
	return app.Run(ctx, os.Args[1:])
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

		logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
		contents := cache.New(cacheDir, client)
		localEdits, err := edits.Open(ctx, edits.Config{
			Dir:    edits.DefaultDir(statePath),
			State:  store,
			Cache:  contents,
			Remote: client,
			Logger: logger,
		})
		if err != nil {
			return err
		}
		defer func() {
			if cerr := localEdits.Close(); cerr != nil && err == nil {
				err = fmt.Errorf("closing edits: %w", cerr)
			}
		}()

		svc := &mount.Service{
			Dir:       syncRoot,
			State:     store,
			Refresher: &meta.Refresher{Remote: client, State: store},
			Cache:     contents,
			Uploader:  &edits.Uploader{Edits: localEdits, Remote: client, Delay: edits.DefaultDelay},
			Logger:    logger,
			OnReady:   ready,
		}
		return svc.Run(ctx)
	}
}
