package cli

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/lamelapablo/syncline/internal/config"
)

// Settings keeps the user's settings. config.File implements it.
type Settings interface {
	Load() (config.Config, error)
	Save(c config.Config) error
}

func (a *App) runLimit(ctx context.Context, args []string) int {
	settings, err := a.Settings.Load()
	if err != nil {
		return a.fail(ctx, "limit", err)
	}
	now := "" // for the message, if it changes
	if len(args) > 0 {
		text := strings.Join(args, " ")
		limit, ok := parseSize(text)
		if !ok && text != "none" {
			fmt.Fprintln(a.Stderr, "limit: say a size such as 20GB or 500MB, or none")
			return ExitUsage
		}
		settings.CacheLimit = limit
		if err := a.Settings.Save(settings); err != nil {
			return a.fail(ctx, "limit", err)
		}
		now = " now"
	}

	used, err := a.CacheUsed()
	if err != nil {
		return a.fail(ctx, "limit", err)
	}
	limit := settings.CacheLimit
	fmt.Fprintf(a.Stdout, "Downloaded files take up %s. ", humanSize(used))
	if limit == 0 {
		fmt.Fprintf(a.Stdout, "There is no limit%s.\n", now)
		return ExitOK
	}
	fmt.Fprintf(a.Stdout, "The limit is%s %s.\n", now, humanSize(limit))
	if used > limit {
		fmt.Fprintln(a.Stdout, "Within a minute or so, those used longest ago will be only on OneDrive, except what is always kept.")
	}
	return ExitOK
}

// parseSize reads a size such as "20GB" or "1.5 g", with binary units like
// humanSize. The unit is required. ok is false if text is not a size of at
// least one byte.
func parseSize(text string) (size int64, ok bool) {
	text = strings.ToUpper(strings.TrimSpace(text))
	text = strings.TrimSuffix(strings.TrimSuffix(text, "B"), "I") // GB and GiB are the same here
	if text == "" {
		return 0, false
	}
	unit := strings.IndexByte("KMGT", text[len(text)-1])
	if unit < 0 {
		return 0, false
	}
	number, err := strconv.ParseFloat(strings.TrimSpace(text[:len(text)-1]), 64)
	bytes := number * math.Pow(1024, float64(unit+1))
	// Written so that NaN, which is not comparable, fails too.
	if err != nil || !(bytes >= 1 && bytes < math.MaxInt64) {
		return 0, false
	}
	return int64(bytes), true
}
