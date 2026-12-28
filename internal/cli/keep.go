package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/lamelapablo/syncline/internal/mount"
)

func (a *App) runKeep(ctx context.Context, args []string) int {
	var total mount.Kept
	return a.onPaths(ctx, "keep", args, func(arg, onDrive string) error {
		kept, err := a.Keep(ctx, onDrive)
		if err != nil {
			return err
		}
		total.Files += kept.Files
		total.Missing += kept.Missing
		total.Bytes += kept.Bytes
		fmt.Fprintf(a.Stdout, "%s: always on this computer", arg)
		if kept.Missing > 0 {
			fmt.Fprintf(a.Stdout, "; downloading %s (%s)", humanSize(kept.Bytes), countFiles(kept.Missing))
		}
		fmt.Fprintln(a.Stdout)
		return nil
	}, func(done int, problems []string) (summary, details string) {
		if done == 0 {
			return "Could not keep it on this computer", problems[0]
		}
		text := []string{"Everything there is already downloaded."}
		if total.Missing > 0 {
			text[0] = fmt.Sprintf("Downloading %s (%s).", humanSize(total.Bytes), countFiles(total.Missing))
		}
		if len(problems) > 0 {
			text = append(text, problems[0]) // a notification has little room
		}
		return "Always on this computer", strings.Join(text, " ")
	})
}
