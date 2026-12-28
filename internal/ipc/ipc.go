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
	"github.com/lamelapablo/syncline/internal/state"
)

// How to find Syncline on the bus. The 1 is the version of the interface: once
// Syncline has releases, an incompatible one gets a 2, so that old programs do
// not misread it.
const (
	busName       = "io.github.lamelapablo.Syncline1"
	objectPath    = dbus.ObjectPath("/io/github/lamelapablo/Syncline1")
	interfaceName = busName
)

// How long the service may take to answer.
const (
	answerTimeout = 5 * time.Second
	walkTimeout   = time.Minute // it may go through the whole drive
)

// The D-Bus names of state.ErrNotFound and mount.ErrNoSpace.
const (
	errNotFound = interfaceName + ".Error.NotFound"
	errNoSpace  = interfaceName + ".Error.NoSpace"
)

// ErrNotRunning means no Syncline answers on the bus.
var ErrNotRunning = errors.New("syncline is not running")

// Service is what other programs can ask for. *mount.Service implements it.
type Service interface {
	Status(ctx context.Context) (mount.Status, error)
	Free(ctx context.Context, path string) (mount.Freed, error)
	Keep(ctx context.Context, path string) (mount.Kept, error)
	Files(ctx context.Context, path string) (map[string]mount.FileState, error)
}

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

// Serve passes the requests of other programs on to service, in the background,
// until the server is closed.
func (b Bus) Serve(service Service) (*Server, error) {
	conn, err := b.connect(context.Background())
	if err != nil {
		return nil, err
	}
	// Export before taking the name: whoever sees the name can call at once.
	if err := conn.Export(exported{service}, objectPath, interfaceName); err != nil {
		return nil, errors.Join(fmt.Errorf("offering the service on D-Bus: %w", err), conn.Close())
	}
	reply, err := conn.RequestName(busName, dbus.NameFlagDoNotQueue)
	if err == nil && reply != dbus.RequestNameReplyPrimaryOwner {
		err = errors.New("another Syncline has the name")
	}
	if err != nil {
		return nil, errors.Join(fmt.Errorf("taking the name on D-Bus: %w", err), conn.Close())
	}
	return &Server{conn: conn}, nil
}

// Server is a service on the bus.
type Server struct {
	conn *dbus.Conn
}

// Close takes the service off the bus.
func (s *Server) Close() error { return s.conn.Close() }

// FilesChanged tells the programs that show the state of files, such as
// Dolphin's plugin, that it changed in these folders.
func (s *Server) FilesChanged(folders []string) error {
	return s.conn.Emit(objectPath, interfaceName+".FilesChanged", folders)
}

// exported has the methods that D-Bus offers: all the exported ones.
type exported struct {
	service Service
}

// Status returns the uploads and the downloads under way, as name, bytes done
// and size, and the names of the files that wait to be uploaded.
func (e exported) Status() (uploading, downloading []edits.Transfer, waiting []string, _ *dbus.Error) {
	ctx, cancel := context.WithTimeout(context.Background(), answerTimeout)
	defer cancel()
	st, err := e.service.Status(ctx)
	if err != nil {
		return nil, nil, nil, dbus.MakeFailedError(err)
	}
	return st.Uploading, st.Downloading, st.Waiting, nil
}

// Free deletes the downloaded content of what is at path on the drive. It
// returns how many files that were, their size in bytes, and how many files
// were left alone because they are being transferred.
func (e exported) Free(path string) (files, bytes, busy int64, _ *dbus.Error) {
	ctx, cancel := context.WithTimeout(context.Background(), walkTimeout)
	defer cancel()
	freed, err := e.service.Free(ctx, path)
	if err != nil {
		return 0, 0, 0, toBus(err)
	}
	return freed.Files, freed.Bytes, freed.Busy, nil
}

// Keep marks what is at path on the drive as always kept on this computer. It
// returns how many files that is, how many of them will be downloaded now, and
// the size of these in bytes.
func (e exported) Keep(path string) (files, missing, bytes int64, _ *dbus.Error) {
	ctx, cancel := context.WithTimeout(context.Background(), walkTimeout)
	defer cancel()
	kept, err := e.service.Keep(ctx, path)
	if err != nil {
		return 0, 0, 0, toBus(err)
	}
	return kept.Files, kept.Missing, kept.Bytes, nil
}

// Files returns the state of what is in the folder at path on the drive, by
// name: "online", "local", "always" or "syncing". The signal FilesChanged, with a list of
// folders, says when to ask again.
func (e exported) Files(path string) (map[string]mount.FileState, *dbus.Error) {
	ctx, cancel := context.WithTimeout(context.Background(), answerTimeout)
	defer cancel()
	files, err := e.service.Files(ctx, path)
	if err != nil {
		return nil, toBus(err)
	}
	return files, nil
}

// toBus converts err to an error that call understands.
func toBus(err error) *dbus.Error {
	if errors.Is(err, state.ErrNotFound) {
		return dbus.NewError(errNotFound, []any{err.Error()})
	}
	if errors.Is(err, mount.ErrNoSpace) {
		return dbus.NewError(errNoSpace, []any{err.Error()})
	}
	return dbus.MakeFailedError(err)
}

// Status asks the running Syncline what it is doing.
func (b Bus) Status(ctx context.Context) (mount.Status, error) {
	var st mount.Status
	err := b.call(ctx, "Status", nil, &st.Uploading, &st.Downloading, &st.Waiting)
	return st, err
}

// Free asks the running Syncline to delete the downloaded content of a file or
// folder; see mount.Service.Free.
func (b Bus) Free(ctx context.Context, path string) (mount.Freed, error) {
	var f mount.Freed
	err := b.call(ctx, "Free", []any{path}, &f.Files, &f.Bytes, &f.Busy)
	return f, err
}

// Keep asks the running Syncline to always keep a file or folder on this
// computer; see mount.Service.Keep.
func (b Bus) Keep(ctx context.Context, path string) (mount.Kept, error) {
	var k mount.Kept
	err := b.call(ctx, "Keep", []any{path}, &k.Files, &k.Missing, &k.Bytes)
	return k, err
}

// call calls a method of the running Syncline and stores what it returns in
// results.
func (b Bus) call(ctx context.Context, method string, args []any, results ...any) error {
	conn, err := b.connect(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }() // the answer is what matters

	err = conn.Object(busName, objectPath).
		CallWithContext(ctx, interfaceName+"."+method, dbus.FlagNoAutoStart, args...).
		Store(results...)
	var busErr dbus.Error
	if errors.As(err, &busErr) {
		switch busErr.Name {
		case "org.freedesktop.DBus.Error.ServiceUnknown", "org.freedesktop.DBus.Error.NameHasNoOwner":
			return ErrNotRunning
		case errNotFound:
			return state.ErrNotFound
		case errNoSpace:
			return mount.ErrNoSpace
		}
	}
	if err != nil {
		return fmt.Errorf("asking Syncline: %w", err)
	}
	return nil
}
