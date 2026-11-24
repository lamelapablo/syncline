package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/lamelapablo/syncline/internal/mount"
)

// MountFunc mounts OneDrive and serves it until ctx is canceled. It calls
// ready once the filesystem is mounted. main builds it.
type MountFunc func(ctx context.Context, ready func()) error

func (a *App) runMount(ctx context.Context, args []string) int {
	if len(args) > 0 {
		fmt.Fprintln(a.Stderr, "mount: too many arguments")
		return ExitUsage
	}

	fmt.Fprintln(a.Stdout, "Reading OneDrive...")
	err := a.Mount(ctx, func() {
		fmt.Fprintf(a.Stdout, "OneDrive is mounted on %s. Press Ctrl+C to unmount.\n", a.SyncRoot)
	})

	switch {
	case err == nil:
		fmt.Fprintln(a.Stdout, "Unmounted.")
		return ExitOK
	case errors.Is(err, mount.ErrFolderNotEmpty):
		fmt.Fprintf(a.Stderr, "mount: %v\nMove its contents elsewhere, or remove the folder, and try again.\n", err)
		return ExitError
	case ctx.Err() != nil:
		// Stopping was requested but unmounting failed (for example, a
		// program still has a file open): show why, not just "canceled".
		fmt.Fprintf(a.Stderr, "mount: %v\n", err)
		return ExitError
	default:
		return a.fail(ctx, "mount", err)
	}
}
