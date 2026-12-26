package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/lamelapablo/syncline/internal/ipc"
)

// maxListed limits how many waiting files are named.
const maxListed = 10

func (a *App) runStatus(ctx context.Context, args []string) int {
	if len(args) > 0 {
		fmt.Fprintln(a.Stderr, "status: too many arguments")
		return ExitUsage
	}
	s, err := a.Status(ctx)
	if errors.Is(err, ipc.ErrNotRunning) {
		fmt.Fprintln(a.Stderr, "status: Syncline is not running; start it with 'syncline service install' or 'syncline mount'")
		return ExitError
	}
	if err != nil {
		return a.fail(ctx, "status", err)
	}

	fmt.Fprintf(a.Stdout, "OneDrive is mounted on %s.\n", a.SyncRoot)
	if len(s.Uploading) == 0 && len(s.Waiting) == 0 {
		fmt.Fprintln(a.Stdout, "Everything is uploaded.")
		return ExitOK
	}
	if len(s.Uploading) > 0 {
		fmt.Fprintln(a.Stdout, "Uploading:")
		for _, t := range s.Uploading {
			percent := int64(0)
			if t.Size > 0 {
				percent = 100 * t.Sent / t.Size
			}
			fmt.Fprintf(a.Stdout, "  %3d %%  %s (%s of %s)\n", percent, t.Name, humanSize(t.Sent), humanSize(t.Size))
		}
	}
	if len(s.Waiting) > 0 {
		fmt.Fprintf(a.Stdout, "Waiting to be uploaded: %d\n", len(s.Waiting))
		for _, name := range s.Waiting[:min(maxListed, len(s.Waiting))] {
			fmt.Fprintf(a.Stdout, "  %s\n", name)
		}
		if more := len(s.Waiting) - maxListed; more > 0 {
			fmt.Fprintf(a.Stdout, "  and %d more\n", more)
		}
	}
	return ExitOK
}
