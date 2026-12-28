package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/lamelapablo/syncline/internal/mount"
)

func (a *App) runFree(ctx context.Context, args []string) int {
	var total mount.Freed
	return a.onPaths(ctx, "free", args, func(arg, onDrive string) error {
		freed, err := a.Free(ctx, onDrive)
		if err != nil {
			return err
		}
		total.Files += freed.Files
		total.Bytes += freed.Bytes
		total.Busy += freed.Busy
		if freed.Files == 0 {
			fmt.Fprintf(a.Stdout, "%s: nothing to free\n", arg)
		} else {
			fmt.Fprintf(a.Stdout, "%s: freed %s (%s)\n", arg, humanSize(freed.Bytes), countFiles(freed.Files))
		}
		if freed.Busy > 0 {
			fmt.Fprintln(a.Stdout, keptText(freed.Busy))
		}
		return nil
	}, func(_ int, problems []string) (summary, details string) {
		return freeSummary(total, problems), freeDetails(total, problems)
	})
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
