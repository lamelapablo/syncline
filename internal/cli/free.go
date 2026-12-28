package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/lamelapablo/syncline/internal/ipc"
	"github.com/lamelapablo/syncline/internal/state"
)

func (a *App) runFree(ctx context.Context, args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(a.Stderr, "free: say which files or folders")
		return ExitUsage
	}
	code := ExitOK
	var busy int64
	for _, arg := range args {
		path, err := a.drivePath(arg)
		if err != nil {
			fmt.Fprintf(a.Stderr, "free: %s: %v\n", arg, err)
			code = ExitError
			continue
		}
		freed, err := a.Free(ctx, path)
		switch {
		case errors.Is(err, ipc.ErrNotRunning):
			return a.notRunning("free")
		case errors.Is(err, state.ErrNotFound):
			fmt.Fprintf(a.Stderr, "free: %s: no such file or folder\n", arg)
			code = ExitError
			continue
		case err != nil:
			return a.fail(ctx, "free", err)
		}
		busy += freed.Busy
		switch freed.Files {
		case 0:
			fmt.Fprintf(a.Stdout, "%s: nothing to free\n", arg)
		case 1:
			fmt.Fprintf(a.Stdout, "%s: freed %s (1 file)\n", arg, humanSize(freed.Bytes))
		default:
			fmt.Fprintf(a.Stdout, "%s: freed %s (%d files)\n", arg, humanSize(freed.Bytes), freed.Files)
		}
	}
	if busy > 0 {
		fmt.Fprintf(a.Stdout, "Kept %d still being downloaded or uploaded.\n", busy)
	}
	return code
}

// drivePath converts the path of something in the sync folder to its path on
// the drive.
func (a *App) drivePath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(a.SyncRoot, abs)
	if err != nil || !filepath.IsLocal(rel) {
		return "", fmt.Errorf("not inside %s", a.SyncRoot)
	}
	return filepath.Join("/", rel), nil
}

func (a *App) notRunning(cmd string) int {
	fmt.Fprintf(a.Stderr, "%s: Syncline is not running; start it with 'syncline service install' or 'syncline mount'\n", cmd)
	return ExitError
}
