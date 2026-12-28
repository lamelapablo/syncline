package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/lamelapablo/syncline/internal/ipc"
	"github.com/lamelapablo/syncline/internal/mount"
	"github.com/lamelapablo/syncline/internal/state"
)

func (a *App) runFree(ctx context.Context, args []string) int {
	// The menu of the file manager has no terminal to show the result.
	notify := len(args) > 0 && args[0] == "--notify"
	if notify {
		args = args[1:]
	}
	if len(args) == 0 {
		fmt.Fprintln(a.Stderr, "free: say which files or folders")
		return ExitUsage
	}

	var total mount.Freed
	var problems []string
	for _, arg := range args {
		freed, err := a.freeOne(ctx, arg)
		if err != nil {
			problem := err.Error()
			if errors.Is(err, ipc.ErrNotRunning) {
				problem = notRunningText
			}
			problems = append(problems, problem)
			fmt.Fprintln(a.Stderr, "free: "+problem)
			var bad *pathError
			if !errors.As(err, &bad) {
				break // the others would fail as well
			}
			continue
		}
		total.Files += freed.Files
		total.Bytes += freed.Bytes
		total.Busy += freed.Busy
		if freed.Files == 0 {
			fmt.Fprintf(a.Stdout, "%s: nothing to free\n", arg)
		} else {
			fmt.Fprintf(a.Stdout, "%s: freed %s (%s)\n", arg, humanSize(freed.Bytes), countFiles(freed.Files))
		}
	}
	if total.Busy > 0 {
		fmt.Fprintln(a.Stdout, keptText(total.Busy))
	}
	if notify {
		if err := a.Notify(ctx, freeSummary(total, problems), freeDetails(total, problems)); err != nil {
			return a.fail(ctx, "free", err)
		}
	}
	if len(problems) > 0 {
		return ExitError
	}
	return ExitOK
}

// pathError means that one path cannot be freed, whatever happens to others.
type pathError struct{ path, problem string }

func (e *pathError) Error() string { return e.path + ": " + e.problem }

// freeOne frees what is at path in the sync folder.
func (a *App) freeOne(ctx context.Context, path string) (mount.Freed, error) {
	onDrive, err := a.drivePath(path)
	if err != nil {
		return mount.Freed{}, &pathError{path, err.Error()}
	}
	freed, err := a.Free(ctx, onDrive)
	if errors.Is(err, state.ErrNotFound) {
		return mount.Freed{}, &pathError{path, "no such file or folder"}
	}
	return freed, err
}

func freeSummary(total mount.Freed, problems []string) string {
	switch {
	case total.Files > 0:
		return "Freed " + humanSize(total.Bytes)
	case len(problems) > 0:
		return "Could not free up space"
	default:
		return "Nothing to free"
	}
}

func freeDetails(total mount.Freed, problems []string) string {
	var details []string
	if total.Files == 1 {
		details = append(details, "1 file is now only on OneDrive.")
	} else if total.Files > 1 {
		details = append(details, fmt.Sprintf("%d files are now only on OneDrive.", total.Files))
	}
	if total.Busy > 0 {
		details = append(details, keptText(total.Busy))
	}
	if len(problems) > 0 {
		details = append(details, problems[0]) // a notification has little room
	}
	if len(details) == 0 {
		return "Nothing there takes up space on this computer."
	}
	return strings.Join(details, " ")
}

func countFiles(n int64) string {
	if n == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", n)
}

func keptText(n int64) string {
	return fmt.Sprintf("Kept %d still being downloaded or uploaded.", n)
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
