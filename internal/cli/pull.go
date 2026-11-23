package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/lamelapablo/syncline/internal/engine"
)

// PullFunc runs one pull. main builds it so that the state database is only
// opened when a pull actually happens.
type PullFunc func(ctx context.Context) (engine.Summary, error)

func (a *App) runPull(ctx context.Context, args []string) int {
	if len(args) > 0 {
		fmt.Fprintln(a.Stderr, "pull: too many arguments")
		return ExitUsage
	}

	sum, err := a.Pull(ctx)

	// Errors with nothing counted as failed stopped the pull as a whole
	// (not signed in, network down): report them like any command does.
	if err != nil && sum.Failed == 0 {
		return a.fail(ctx, "pull", err)
	}

	if sum == (engine.Summary{}) {
		fmt.Fprintf(a.Stdout, "%s is up to date.\n", a.SyncRoot)
		return ExitOK
	}
	fmt.Fprintf(a.Stdout, "Synced %s\n", a.SyncRoot)
	fmt.Fprintf(a.Stdout, "  folders created  %d\n", sum.Folders)
	fmt.Fprintf(a.Stdout, "  downloaded       %d\n", sum.Downloaded)
	fmt.Fprintf(a.Stdout, "  moved            %d\n", sum.Moved)
	fmt.Fprintf(a.Stdout, "  trashed          %d\n", sum.Trashed)

	if sum.Failed > 0 {
		fmt.Fprintf(a.Stderr, "pull: %d items failed and will be retried on the next pull:\n", sum.Failed)
		// errors.Join puts one error per line.
		for _, line := range strings.Split(err.Error(), "\n") {
			fmt.Fprintf(a.Stderr, "  %s\n", line)
		}
		return ExitError
	}
	return ExitOK
}
