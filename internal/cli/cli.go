// Package cli implements the syncline command-line frontend: it parses
// arguments, dispatches commands and writes all terminal output.
package cli

import (
	"context"
	"fmt"
	"io"
)

// Exit codes returned by Run.
const (
	ExitOK    = 0 // success
	ExitError = 1 // the command ran and failed
	ExitUsage = 2 // the command line was invalid
)

const usageText = `Usage: syncline <command> [arguments]

Commands:
  login        sign in to your Microsoft account
  whoami       show the signed-in account
  ls [path]    list files in a OneDrive folder (default: /)
  help         show this help
`

// App is the command-line frontend. Its fields are the dependencies the
// commands need, so tests can replace each of them.
type App struct {
	Stdout io.Writer // normal output
	Stderr io.Writer // diagnostics, errors and usage on failure

	Auth   Authenticator // used by login
	Tokens TokenSaver    // used by login
}

// Run executes the command described by args (without the program name)
// and returns the process exit code. Canceling ctx (for example on Ctrl+C)
// stops long-running commands.
func (a *App) Run(ctx context.Context, args []string) int {
	if len(args) == 0 {
		fmt.Fprint(a.Stderr, usageText)
		return ExitUsage
	}

	switch cmd, rest := args[0], args[1:]; cmd {
	case "help", "-h", "--help":
		fmt.Fprint(a.Stdout, usageText)
		return ExitOK
	case "login":
		return a.runLogin(ctx, rest)
	case "whoami":
		fmt.Fprintf(a.Stderr, "%s: not implemented\n", cmd)
		return ExitError
	case "ls":
		return a.runLs(rest)
	default:
		fmt.Fprintf(a.Stderr, "unknown command: %s\n\n%s", cmd, usageText)
		return ExitUsage
	}
}

func (a *App) runLs(args []string) int {
	if len(args) > 1 {
		fmt.Fprintln(a.Stderr, "ls: too many arguments")
		return ExitUsage
	}

	path := "/"
	if len(args) == 1 {
		path = args[0]
	}
	fmt.Fprintf(a.Stderr, "ls %s: not implemented\n", path)
	return ExitError
}
