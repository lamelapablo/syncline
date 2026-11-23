package cli

import (
	"context"
	"fmt"
)

func (a *App) runWhoami(ctx context.Context, args []string) int {
	if len(args) > 0 {
		fmt.Fprintln(a.Stderr, "whoami: too many arguments")
		return ExitUsage
	}

	user, err := a.Graph.Me(ctx)
	if err != nil {
		return a.fail(ctx, "whoami", err)
	}
	fmt.Fprintf(a.Stdout, "Signed in as %s (%s)\n", user.DisplayName, user.UserPrincipalName)
	return ExitOK
}
