// Package systemd runs Syncline in the background as a systemd user service.
package systemd

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const unitName = "syncline.service"

var (
	// ErrTemporary means the program is one that `go run` built, which is
	// deleted when it ends.
	ErrTemporary = errors.New("this program is temporary")
	// ErrNotStarted means the service was installed but did not start.
	ErrNotStarted = errors.New("the service did not start")
	// ErrNotInstalled means there is no service to remove.
	ErrNotInstalled = errors.New("not installed")
)

// Installer adds the service to the user's systemd, and removes it. It needs
// no administrator rights.
type Installer struct {
	UnitDir   string // where systemd looks for the user's units
	Exe       string // absolute path of the syncline program
	Systemctl func(ctx context.Context, args ...string) error
}

// DefaultUnitDir returns $XDG_CONFIG_HOME/systemd/user, usually
// ~/.config/systemd/user.
func DefaultUnitDir() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("finding the systemd directory: %w", err)
	}
	return filepath.Join(dir, "systemd", "user"), nil
}

// Systemctl runs `systemctl --user` with args.
func Systemctl(ctx context.Context, args ...string) error {
	out, err := exec.CommandContext(ctx, "systemctl", append([]string{"--user"}, args...)...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemctl %s: %w: %s", args[0], err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Install makes the service start with the user's session, and starts it now.
// It returns once OneDrive is mounted. If the service exists, it is updated
// and restarted.
func (in *Installer) Install(ctx context.Context) error {
	// `go run` builds programs in a directory such as /tmp/go-build123.
	if strings.Contains(in.Exe, "/go-build") {
		return ErrTemporary
	}
	if err := os.MkdirAll(in.UnitDir, 0o755); err != nil {
		return fmt.Errorf("installing the service: %w", err)
	}
	if err := os.WriteFile(in.unitPath(), []byte(unit(in.Exe)), 0o644); err != nil {
		return fmt.Errorf("installing the service: %w", err)
	}
	if err := in.Systemctl(ctx, "daemon-reload"); err != nil {
		return err
	}
	if err := in.Systemctl(ctx, "enable", unitName); err != nil {
		return err
	}
	// restart also starts a service that is stopped.
	if err := in.Systemctl(ctx, "restart", unitName); err != nil {
		return fmt.Errorf("%w: %w", ErrNotStarted, err)
	}
	return nil
}

// Uninstall stops the service, which unmounts OneDrive, and removes it.
func (in *Installer) Uninstall(ctx context.Context) error {
	if _, err := os.Stat(in.unitPath()); errors.Is(err, os.ErrNotExist) {
		return ErrNotInstalled
	}
	if err := in.Systemctl(ctx, "disable", "--now", unitName); err != nil {
		return err
	}
	if err := os.Remove(in.unitPath()); err != nil {
		return fmt.Errorf("removing the service: %w", err)
	}
	return in.Systemctl(ctx, "daemon-reload")
}

func (in *Installer) unitPath() string { return filepath.Join(in.UnitDir, unitName) }

// unit returns the service's definition.
//
// Type=notify: it counts as started once it says so, see NotifyReady. The
// first start reads the whole drive, hence the long limit. Stopping may
// upload the last changes, for up to 30 seconds.
func unit(exe string) string {
	quoted := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`).Replace(exe)
	return `# Written by "syncline service install".
[Unit]
Description=Syncline, OneDrive files on demand
StartLimitIntervalSec=0

[Service]
Type=notify
ExecStart="` + quoted + `" mount
Restart=on-failure
RestartSec=30
TimeoutStartSec=15min
TimeoutStopSec=60

[Install]
WantedBy=default.target
`
}

// NotifyReady tells systemd that the service is ready. socket is the value of
// NOTIFY_SOCKET, which systemd sets; if it is empty, nothing happens.
func NotifyReady(socket string) error {
	if socket == "" {
		return nil
	}
	conn, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: socket, Net: "unixgram"})
	if err != nil {
		return fmt.Errorf("notifying systemd: %w", err)
	}
	_, err = conn.Write([]byte("READY=1"))
	if err := errors.Join(err, conn.Close()); err != nil {
		return fmt.Errorf("notifying systemd: %w", err)
	}
	return nil
}
