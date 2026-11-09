// Package cli implements the syncline command-line frontend: it parses
// arguments, dispatches commands and writes all terminal output.
package cli

import (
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

// Run executes the command described by args (without the program name),
// writing normal output to stdout and diagnostics to stderr. It returns the
// process exit code.
func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usageText)
		return ExitUsage
	}

	switch cmd, rest := args[0], args[1:]; cmd {
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usageText)
		return ExitOK
	case "login", "whoami":
		fmt.Fprintf(stderr, "%s: not implemented\n", cmd)
		return ExitError
	case "ls":
		return runLs(rest, stderr)
	default:
		fmt.Fprintf(stderr, "unknown command: %s\n\n%s", cmd, usageText)
		return ExitUsage
	}
}

func runLs(args []string, stderr io.Writer) int {
	if len(args) > 1 {
		fmt.Fprintln(stderr, "ls: too many arguments")
		return ExitUsage
	}

	path := "/"
	if len(args) == 1 {
		path = args[0]
	}
	fmt.Fprintf(stderr, "ls %s: not implemented\n", path)
	return ExitError
}
