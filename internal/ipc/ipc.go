// Package ipc lets other programs, such as the CLI and a future tray icon, ask
// the running Syncline what it is doing. It uses the user's D-Bus.
package ipc

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/lamelapablo/syncline/internal/edits"
	"github.com/lamelapablo/syncline/internal/mount"
)

// How to find Syncline on the bus. The 1 is the version of the interface: once
// Syncline has releases, an incompatible one gets a 2, so that old programs do
// not misread it.
const (
	busName       = "io.github.lamelapablo.Syncline1"
	objectPath    = dbus.ObjectPath("/io/github/lamelapablo/Syncline1")
	interfaceName = busName
)

// answerTimeout limits how long the service takes to answer.
const answerTimeout = 5 * time.Second

// ErrNotRunning means no Syncline answers on the bus.
var ErrNotRunning = errors.New("syncline is not running")

// StatusFunc returns what Syncline is doing.
type StatusFunc func(ctx context.Context) (mount.Status, error)

// Bus is a D-Bus. Its zero value is the user's.
type Bus struct {
	Address string // empty for the user's bus
}

func (b Bus) connect(ctx context.Context) (*dbus.Conn, error) {
	var conn *dbus.Conn
	var err error
	if b.Address == "" {
		conn, err = dbus.ConnectSessionBus(dbus.WithContext(ctx))
	} else {
		conn, err = dbus.Connect(b.Address, dbus.WithContext(ctx))
	}
	if err != nil {
		return nil, fmt.Errorf("connecting to D-Bus: %w", err)
	}
	return conn, nil
}

// Serve answers other programs in the background, using status, until stop is
// called.
func (b Bus) Serve(status StatusFunc) (stop func() error, err error) {
	conn, err := b.connect(context.Background())
	if err != nil {
		return nil, err
	}
	// Export before taking the name: whoever sees the name can call at once.
	if err := conn.Export(service{status}, objectPath, interfaceName); err != nil {
		return nil, errors.Join(fmt.Errorf("offering the status on D-Bus: %w", err), conn.Close())
	}
	reply, err := conn.RequestName(busName, dbus.NameFlagDoNotQueue)
	if err == nil && reply != dbus.RequestNameReplyPrimaryOwner {
		err = errors.New("another Syncline has the name")
	}
	if err != nil {
		return nil, errors.Join(fmt.Errorf("taking the name on D-Bus: %w", err), conn.Close())
	}
	return conn.Close, nil
}

// service has the methods that D-Bus offers: all the exported ones.
type service struct {
	status StatusFunc
}

// Status returns the uploads and the downloads under way, as name, bytes done
// and size, and the names of the files that wait to be uploaded.
func (s service) Status() (uploading, downloading []edits.Transfer, waiting []string, _ *dbus.Error) {
	ctx, cancel := context.WithTimeout(context.Background(), answerTimeout)
	defer cancel()
	st, err := s.status(ctx)
	if err != nil {
		return nil, nil, nil, dbus.MakeFailedError(err)
	}
	return st.Uploading, st.Downloading, st.Waiting, nil
}

// Status asks the running Syncline what it is doing.
func (b Bus) Status(ctx context.Context) (mount.Status, error) {
	conn, err := b.connect(ctx)
	if err != nil {
		return mount.Status{}, err
	}
	defer func() { _ = conn.Close() }() // the answer is what matters

	var st mount.Status
	err = conn.Object(busName, objectPath).
		CallWithContext(ctx, interfaceName+".Status", dbus.FlagNoAutoStart).
		Store(&st.Uploading, &st.Downloading, &st.Waiting)
	var busErr dbus.Error
	if errors.As(err, &busErr) &&
		(busErr.Name == "org.freedesktop.DBus.Error.ServiceUnknown" || busErr.Name == "org.freedesktop.DBus.Error.NameHasNoOwner") {
		return mount.Status{}, ErrNotRunning
	}
	if err != nil {
		return mount.Status{}, fmt.Errorf("asking Syncline: %w", err)
	}
	return st, nil
}
