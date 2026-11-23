package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/lamelapablo/syncline/internal/graph"
)

func (a *App) runLs(ctx context.Context, args []string) int {
	if len(args) > 1 {
		fmt.Fprintln(a.Stderr, "ls: too many arguments")
		return ExitUsage
	}
	path := "/"
	if len(args) == 1 {
		path = args[0]
	}

	items, err := a.Graph.ListChildren(ctx, path)
	if err != nil {
		var apiErr *graph.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
			fmt.Fprintf(a.Stderr, "ls: %s: no such folder\n", path)
			return ExitError
		}
		return a.fail(ctx, "ls", err)
	}

	sortItems(items)
	loc := a.location()
	for _, item := range items {
		size, name := "-", item.Name+"/"
		if !item.IsFolder() {
			size, name = humanSize(item.Size), item.Name
		}
		fmt.Fprintf(a.Stdout, "%s  %9s  %s\n",
			item.LastModified.In(loc).Format("2006-01-02 15:04"), size, name)
	}
	return ExitOK
}

// sortItems orders items with folders first, then by name, ignoring case.
func sortItems(items []graph.DriveItem) {
	slices.SortFunc(items, func(x, y graph.DriveItem) int {
		if x.IsFolder() != y.IsFolder() {
			if x.IsFolder() {
				return -1
			}
			return 1
		}
		return cmp.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name))
	})
}

// humanSize formats a byte count with binary units (1 KB = 1024 bytes), as
// file managers usually do.
func humanSize(n int64) string {
	const (
		unit     = 1024
		prefixes = "KMGT" // kilo, mega, giga, tera
	)
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	value, i := float64(n)/unit, 0
	for value >= unit && i < len(prefixes)-1 {
		value /= unit
		i++
	}
	return fmt.Sprintf("%.1f %cB", value, prefixes[i])
}

// location returns the time zone for displaying times.
func (a *App) location() *time.Location {
	if a.Location != nil {
		return a.Location
	}
	return time.Local
}
