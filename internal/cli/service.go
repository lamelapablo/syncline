package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/lamelapablo/syncline/internal/systemd"
)

// Background installs and removes the background service.
// *systemd.Installer implements it.
type Background interface {
	Install(ctx context.Context) error
	Uninstall(ctx context.Context) error
}

// Menu adds Syncline to the file manager's context menu, and removes it.
// *desktop.Menu implements it.
type Menu interface {
	Install() error
	Uninstall() error
}

func (a *App) runService(ctx context.Context, args []string) int {
	action := ""
	if len(args) == 1 {
		action = args[0]
	}
	var err, menuErr error
	switch action {
	case "install":
		fmt.Fprintln(a.Stdout, "Starting the service...")
		err = a.Background.Install(ctx)
		if err == nil || errors.Is(err, systemd.ErrNotStarted) {
			menuErr = a.Menu.Install()
		}
	case "uninstall":
		if err = a.Background.Uninstall(ctx); err == nil {
			menuErr = a.Menu.Uninstall()
		}
	default:
		fmt.Fprintln(a.Stderr, "service: say install or uninstall")
		return ExitUsage
	}
	if menuErr != nil {
		// The service matters more, and is not affected.
		fmt.Fprintf(a.Stderr, "service: could not update Dolphin's menu: %v\n", menuErr)
	}

	switch {
	case errors.Is(err, systemd.ErrTemporary):
		fmt.Fprint(a.Stderr, "service: 'go run' builds a temporary program, which cannot be a service. Run:\n"+
			"  go install ./cmd/syncline && \"$(go env GOPATH)/bin/syncline\" service install\n")
		return ExitError
	case errors.Is(err, systemd.ErrNotStarted):
		fmt.Fprintf(a.Stderr, "service: %v\nIt is installed and will keep trying. To see why it fails: journalctl --user -u syncline -n 20\n", err)
		return ExitError
	case err != nil:
		return a.fail(ctx, "service", err)
	case action == "install":
		fmt.Fprintf(a.Stdout, "OneDrive is mounted on %s, and will be whenever you log in.\n", a.SyncRoot)
	default:
		fmt.Fprintln(a.Stdout, "The service was stopped and removed.")
	}
	return ExitOK
}
