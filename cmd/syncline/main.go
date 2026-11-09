// Command syncline is a two-way OneDrive sync client for Linux.
package main

import (
	"os"

	"github.com/lamelapablo/syncline/internal/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:], os.Stdout, os.Stderr))
}
