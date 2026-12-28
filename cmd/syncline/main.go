// Command syncline is a two-way OneDrive sync client for Linux.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"syscall"

	"github.com/lamelapablo/syncline/internal/auth"
	"github.com/lamelapablo/syncline/internal/cache"
	"github.com/lamelapablo/syncline/internal/cli"
	"github.com/lamelapablo/syncline/internal/config"
	"github.com/lamelapablo/syncline/internal/desktop"
	"github.com/lamelapablo/syncline/internal/edits"
	"github.com/lamelapablo/syncline/internal/graph"
	"github.com/lamelapablo/syncline/internal/ipc"
	"github.com/lamelapablo/syncline/internal/meta"
	"github.com/lamelapablo/syncline/internal/mount"
	"github.com/lamelapablo/syncline/internal/state"
	"github.com/lamelapablo/syncline/internal/systemd"
)

// version is set by packages, which build without the Git repository:
//
//	go build -ldflags "-X main.version=v1.2.3"
var version string

func main() {
	os.Exit(run())
}

// run is separate from main so its deferred calls execute before os.Exit,
// which would otherwise skip them.
func run() int {
	// Cancel the context on Ctrl+C and the like so commands can stop cleanly.
	ctx, stop := signal.NotifyContext(context.Background(), stopSignals()...)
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

	unitDir, err := systemd.DefaultUnitDir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "syncline: %v\n", err)
		return cli.ExitError
	}
	menuDir, err := desktop.DefaultMenuDir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "syncline: %v\n", err)
		return cli.ExitError
	}
	configPath, err := config.DefaultPath()
	if err != nil {
		fmt.Fprintf(os.Stderr, "syncline: %v\n", err)
		return cli.ExitError
	}
	settings := config.File{Path: configPath}
	cacheDir, err := cache.DefaultDir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "syncline: %v\n", err)
		return cli.ExitError
	}
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintf(os.Stderr, "syncline: %v\n", err)
		return cli.ExitError
	}

	authClient := auth.NewClient()
	tokens := auth.NewFileStore(tokenPath)
	graphClient := graph.NewClient(auth.NewTokenSource(authClient, tokens))

	buildInfo, _ := debug.ReadBuildInfo() // nil if there is none
	app := &cli.App{
		Stdout:   os.Stdout,
		Stderr:   os.Stderr,
		Auth:     authClient,
		Tokens:   tokens,
		Graph:    graphClient,
		Mount:    newMount(graphClient, syncRoot, cacheDir, settings),
		Version:  versionOf(version, buildInfo),
		SyncRoot: syncRoot,

		Background: &systemd.Installer{UnitDir: unitDir, Exe: exe, Systemctl: systemd.Systemctl},
		Menu:       &desktop.Menu{Dir: menuDir, Exe: exe},
		Settings:   settings,
		CacheUsed:  cache.New(cacheDir, graphClient).Used,
		Notify:     (&desktop.Notifier{Busctl: desktop.Busctl}).Notice,
		Status:     ipc.Bus{}.Status,
		Free:       ipc.Bus{}.Free,
		Keep:       ipc.Bus{}.Keep,
	}
	return app.Run(ctx, os.Args[1:])
}

// versionOf returns the version set when linking or else the one that Go
// records, which it takes from the Git tag and commit.
func versionOf(linked string, info *debug.BuildInfo) string {
	if linked != "" {
		return linked
	}
	if info != nil && info.Main.Version != "" {
		return info.Main.Version
	}
	return "unknown"
}

// stopSignals returns the signals that end the program cleanly: Ctrl+C,
// systemd or kill (SIGTERM), and closing the terminal (SIGHUP). Asking for a
// signal undoes ignoring it, so SIGHUP is left out if nohup ignored it.
func stopSignals() []os.Signal {
	signals := []os.Signal{os.Interrupt, syscall.SIGTERM}
	if !signal.Ignored(syscall.SIGHUP) {
		signals = append(signals, syscall.SIGHUP)
	}
	return signals
}

// newMount returns a function that opens the state and the content cache and
// runs the files-on-demand service on syncRoot until its context ends.
func newMount(client *graph.Client, syncRoot, cacheDir string, settings config.File) cli.MountFunc {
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
			CacheLimit: func() (int64, error) {
				c, err := settings.Load()
				return c.CacheLimit, err
			},
			Uploader: &edits.Uploader{Edits: localEdits, Remote: client, Delay: edits.DefaultDelay},
			Notifier: &desktop.Notifier{Busctl: desktop.Busctl},
			Logger:   logger,
		}
		var server *ipc.Server // nil without a D-Bus
		svc.OnReady = func() {
			ready()
			if started, err := (ipc.Bus{}).Serve(svc); err != nil {
				logger.Warn("'syncline status', 'free' and 'keep', and the icons in Dolphin will not work", "err", err)
			} else {
				server = started
				svc.OnFilesChanged = func(folders []string) {
					_ = server.FilesChanged(folders) // fails only if the bus is gone
				}
			}
			if err := systemd.NotifyReady(os.Getenv("NOTIFY_SOCKET")); err != nil {
				logger.Warn("systemd does not know that the service is ready", "err", err)
			}
		}
		defer func() {
			if server != nil {
				_ = server.Close() // the bus notices anyway when we end
			}
		}()
		return svc.Run(ctx)
	}
}
