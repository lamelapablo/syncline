// Package cli implements the syncline command-line frontend: it parses
// arguments, dispatches commands and writes all terminal output.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/lamelapablo/syncline/internal/auth"
	"github.com/lamelapablo/syncline/internal/graph"
	"github.com/lamelapablo/syncline/internal/mount"
)

// Exit codes returned by Run.
const (
	ExitOK    = 0 // success
	ExitError = 1 // the command ran and failed
	ExitUsage = 2 // the command line was invalid
)

const usageText = `Usage: syncline <command> [arguments]

Commands:
  login        sign in to your Microsoft account
  whoami       show the signed-in account
  ls [path]    list files in a OneDrive folder (default: /)
  mount        show OneDrive in ~/OneDrive, downloading files when opened
  status       show what is being uploaded and downloaded
  free [--notify] <path>...
               delete the downloaded copy of files or folders in
               ~/OneDrive, keeping them on OneDrive; with --notify,
               show the result as a desktop notification
  keep [--notify] <path>...
               download files or folders in ~/OneDrive and always keep them
               on this computer, up to date; "free" undoes it
  limit [size | none]
               show or set how much space downloaded files may take up,
               for example 20GB; beyond it, those used longest ago are
               freed; those always kept do not count
  service install | uninstall
               keep it mounted in the background, from login, and
               add entries to Dolphin's menu
  version      show the version
  help         show this help
`

// GraphAPI is the part of Microsoft Graph the CLI uses.
// *graph.Client implements it.
type GraphAPI interface {
	Me(ctx context.Context) (graph.User, error)
	ListChildren(ctx context.Context, path string) ([]graph.DriveItem, error)
}

// App is the command-line frontend. Its fields are the dependencies the
// commands need, so tests can replace each of them.
type App struct {
	Stdout io.Writer // normal output
	Stderr io.Writer // diagnostics, errors and usage on failure

	Auth   Authenticator // used by login
	Tokens TokenSaver    // used by login
	Graph  GraphAPI      // used by whoami and ls
	Mount  MountFunc     // used by mount

	Background Background // used by service
	Menu       Menu       // used by service

	Settings  Settings              // used by limit
	CacheUsed func() (int64, error) // used by limit

	// Notify shows a desktop notification. Used by free and keep.
	Notify func(ctx context.Context, summary, body string) error

	// Requests to the running service.
	Status func(ctx context.Context) (mount.Status, error)             // used by status
	Free   func(ctx context.Context, path string) (mount.Freed, error) // used by free
	Keep   func(ctx context.Context, path string) (mount.Kept, error)  // used by keep

	Version  string // of this program
	SyncRoot string // local sync folder, shown in messages

	Location *time.Location // time zone for displayed times; time.Local if nil
}

// Run executes the command described by args (without the program name)
// and returns the process exit code. Canceling ctx (for example on Ctrl+C)
// stops long-running commands.
func (a *App) Run(ctx context.Context, args []string) int {
	if len(args) == 0 {
		fmt.Fprint(a.Stderr, usageText)
		return ExitUsage
	}

	switch cmd, rest := args[0], args[1:]; cmd {
	case "help", "-h", "--help":
		fmt.Fprint(a.Stdout, usageText)
		return ExitOK
	case "version", "--version":
		fmt.Fprintln(a.Stdout, "syncline "+a.Version)
		return ExitOK
	case "login":
		return a.runLogin(ctx, rest)
	case "whoami":
		return a.runWhoami(ctx, rest)
	case "mount":
		return a.runMount(ctx, rest)
	case "status":
		return a.runStatus(ctx, rest)
	case "free":
		return a.runFree(ctx, rest)
	case "keep":
		return a.runKeep(ctx, rest)
	case "limit":
		return a.runLimit(ctx, rest)
	case "service":
		return a.runService(ctx, rest)
	case "ls":
		return a.runLs(ctx, rest)
	default:
		fmt.Fprintf(a.Stderr, "unknown command: %s\n\n%s", cmd, usageText)
		return ExitUsage
	}
}

// fail reports err for the command cmd in a way the user can act on, and
// returns the exit code for a failed command.
func (a *App) fail(ctx context.Context, cmd string, err error) int {
	switch {
	case ctx.Err() != nil:
		// An interrupted request produces a long HTTP error that merely ends
		// in "context canceled"; say plainly what happened.
		fmt.Fprintf(a.Stderr, "%s: canceled\n", cmd)
	case errors.Is(err, auth.ErrNoToken):
		fmt.Fprintf(a.Stderr, "%s: not signed in; run 'syncline login' first\n", cmd)
	case errors.Is(err, auth.ErrSignInRequired):
		fmt.Fprintf(a.Stderr, "%s: your session has expired; run 'syncline login' again\n", cmd)
	default:
		fmt.Fprintf(a.Stderr, "%s: %v\n", cmd, err)
	}
	return ExitError
}
