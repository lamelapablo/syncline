package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/lamelapablo/syncline/internal/ipc"
	"github.com/lamelapablo/syncline/internal/mount"
	"github.com/lamelapablo/syncline/internal/state"
)

// onPaths runs a command that does something with each of the paths in args,
// which are in the sync folder. do gets the path as given and as it is on the
// drive.
//
// If args start with --notify, the result is also shown as a notification: the
// menu of the file manager has no terminal. notice returns its text, given how
// many paths went well and what happened with the others.
func (a *App) onPaths(ctx context.Context, cmd string, args []string,
	do func(arg, onDrive string) error,
	notice func(done int, problems []string) (summary, details string),
) int {
	notify := len(args) > 0 && args[0] == "--notify"
	if notify {
		args = args[1:]
	}
	if len(args) == 0 {
		fmt.Fprintln(a.Stderr, cmd+": say which files or folders")
		return ExitUsage
	}

	done := 0
	var problems []string
	for _, arg := range args {
		problem, stop := a.onPath(arg, do)
		if problem == "" {
			done++
			continue
		}
		problems = append(problems, problem)
		fmt.Fprintln(a.Stderr, cmd+": "+problem)
		if stop {
			break
		}
	}
	if notify {
		summary, details := notice(done, problems)
		if err := a.Notify(ctx, summary, details); err != nil {
			return a.fail(ctx, cmd, err)
		}
	}
	if len(problems) > 0 {
		return ExitError
	}
	return ExitOK
}

// onPath calls do for one path. It returns what went wrong, or "", and whether
// the other paths would fail as well.
func (a *App) onPath(arg string, do func(arg, onDrive string) error) (problem string, stop bool) {
	onDrive, err := a.drivePath(arg)
	if err != nil {
		return arg + ": " + err.Error(), false
	}
	switch err := do(arg, onDrive); {
	case err == nil:
		return "", false
	case errors.Is(err, state.ErrNotFound):
		return arg + ": no such file or folder", false
	case errors.Is(err, mount.ErrNoSpace):
		return arg + ": " + mount.ErrNoSpace.Error(), false
	case errors.Is(err, ipc.ErrNotRunning):
		return notRunningText, true
	default:
		return err.Error(), true
	}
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

// notRunningText says what to do when the service does not answer.
const notRunningText = "Syncline is not running; start it with 'syncline service install' or 'syncline mount'"
