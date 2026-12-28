package ipc

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/lamelapablo/syncline/internal/edits"
	"github.com/lamelapablo/syncline/internal/mount"
	"github.com/lamelapablo/syncline/internal/state"
)

// startBus runs a private D-Bus, so the tests never touch the user's.
func startBus(t *testing.T) (address string) {
	t.Helper()
	if _, err := exec.LookPath("dbus-daemon"); err != nil {
		t.Skip("needs dbus-daemon")
	}
	cmd := exec.Command("dbus-daemon", "--session", "--nofork", "--print-address=1",
		"--address=unix:dir="+t.TempDir())
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait() // reports the kill
	})
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(line)
}

// fakeService answers with its functions.
type fakeService struct {
	status func() (mount.Status, error)
	free   func(path string) (mount.Freed, error)
	files  func(path string) (map[string]mount.FileState, error)
	keep   func(path string) (mount.Kept, error)
}

func (f fakeService) Keep(_ context.Context, path string) (mount.Kept, error) { return f.keep(path) }

func (f fakeService) Files(_ context.Context, path string) (map[string]mount.FileState, error) {
	return f.files(path)
}

func (f fakeService) Status(context.Context) (mount.Status, error) { return f.status() }

func (f fakeService) Free(_ context.Context, path string) (mount.Freed, error) { return f.free(path) }

func TestFree(t *testing.T) {
	bus := Bus{Address: startBus(t)}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := bus.Free(ctx, "/x"); !errors.Is(err, ErrNotRunning) {
		t.Errorf("Free() without a service: error = %v, want %v", err, ErrNotRunning)
	}

	want := mount.Freed{Files: 2, Bytes: 5 << 30, Busy: 1}
	server, err := bus.Serve(fakeService{free: func(path string) (mount.Freed, error) {
		switch path {
		case "/Año 1":
			return want, nil
		case "/missing":
			return mount.Freed{}, fmt.Errorf("finding it: %w", state.ErrNotFound)
		}
		return mount.Freed{}, errors.New("disk on fire")
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = server.Close() }()
	if got, err := bus.Free(ctx, "/Año 1"); err != nil || got != want {
		t.Errorf("Free() = %+v, %v; want %+v", got, err, want)
	}
	if _, err := bus.Free(ctx, "/missing"); !errors.Is(err, state.ErrNotFound) {
		t.Errorf("Free(missing) error = %v, want %v", err, state.ErrNotFound)
	}
	if _, err := bus.Free(ctx, "/bad"); err == nil || !strings.Contains(err.Error(), "disk on fire") {
		t.Errorf("Free(bad) error = %v, want the service's", err)
	}
}

func TestKeep(t *testing.T) {
	bus := Bus{Address: startBus(t)}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	want := mount.Kept{Files: 3, Missing: 2, Bytes: 5 << 30}
	server, err := bus.Serve(fakeService{keep: func(path string) (mount.Kept, error) {
		switch path {
		case "/Año 1":
			return want, nil
		case "/missing":
			return mount.Kept{}, state.ErrNotFound
		}
		return mount.Kept{}, fmt.Errorf("keeping it: %w", mount.ErrNoSpace)
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = server.Close() }()
	if got, err := bus.Keep(ctx, "/Año 1"); err != nil || got != want {
		t.Errorf("Keep() = %+v, %v; want %+v", got, err, want)
	}
	for path, want := range map[string]error{"/missing": state.ErrNotFound, "/huge": mount.ErrNoSpace} {
		if _, err := bus.Keep(ctx, path); !errors.Is(err, want) {
			t.Errorf("Keep(%s) error = %v, want %v", path, err, want)
		}
	}
}

func TestStatus(t *testing.T) {
	bus := Bus{Address: startBus(t)}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	if _, err := bus.Status(ctx); !errors.Is(err, ErrNotRunning) {
		t.Errorf("Status() without a service: error = %v, want %v", err, ErrNotRunning)
	}

	// The service answers in other goroutines, hence the atomic.
	type answer struct {
		status mount.Status
		err    error
	}
	var next atomic.Pointer[answer]
	server, err := bus.Serve(fakeService{status: func() (mount.Status, error) {
		a := next.Load()
		return a.status, a.err
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []mount.Status{
		{},
		{Uploading: []edits.Transfer{{Name: "Año.iso", Done: 5 << 30, Size: 6 << 30}},
			Downloading: []edits.Transfer{{Name: "b.iso", Done: 1, Size: 2}}, Waiting: []string{"a", "b"}},
	} {
		next.Store(&answer{status: want})
		got, err := bus.Status(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Uploading) != len(want.Uploading) || len(got.Waiting) != len(want.Waiting) ||
			len(want.Uploading) > 0 && !reflect.DeepEqual(got, want) {
			t.Errorf("Status() = %+v, want %+v", got, want)
		}
	}
	next.Store(&answer{err: errors.New("disk on fire")})
	if _, err := bus.Status(ctx); err == nil || !strings.Contains(err.Error(), "disk on fire") {
		t.Errorf("Status() error = %v, want the service's", err)
	}

	if _, err := bus.Serve(nil); err == nil {
		t.Error("a second Serve() succeeded, want an error")
	}
	if err := server.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := bus.Status(ctx); !errors.Is(err, ErrNotRunning) {
		t.Errorf("Status() after stopping: error = %v, want %v", err, ErrNotRunning)
	}
}

// Dolphin's plugin is not written in Go, so this checks what goes over the bus.
func TestFiles(t *testing.T) {
	bus := Bus{Address: startBus(t)}
	server, err := bus.Serve(fakeService{files: func(path string) (map[string]mount.FileState, error) {
		if path != "/Año 1" {
			return nil, state.ErrNotFound
		}
		return map[string]mount.FileState{"a": mount.Online, "b": mount.Syncing}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = server.Close() }()

	conn, err := dbus.Connect(bus.Address)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	object := conn.Object("io.github.lamelapablo.Syncline1", "/io/github/lamelapablo/Syncline1")
	var got map[string]string
	if err := object.Call("io.github.lamelapablo.Syncline1.Files", 0, "/Año 1").Store(&got); err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{"a": "online", "b": "syncing"}; !maps.Equal(got, want) {
		t.Errorf("Files() = %v, want %v", got, want)
	}
	var busErr dbus.Error
	if err := object.Call("io.github.lamelapablo.Syncline1.Files", 0, "/x").Err; !errors.As(err, &busErr) ||
		busErr.Name != "io.github.lamelapablo.Syncline1.Error.NotFound" {
		t.Errorf("Files(missing) error = %v, want NotFound", err)
	}

	if err := conn.AddMatchSignal(dbus.WithMatchInterface("io.github.lamelapablo.Syncline1")); err != nil {
		t.Fatal(err)
	}
	signals := make(chan *dbus.Signal, 1)
	conn.Signal(signals)
	if err := server.FilesChanged([]string{"/", "/Año 1"}); err != nil {
		t.Fatal(err)
	}
	select {
	case s := <-signals:
		if s.Name != "io.github.lamelapablo.Syncline1.FilesChanged" || !reflect.DeepEqual(s.Body, []any{[]string{"/", "/Año 1"}}) {
			t.Errorf("signal = %s %v, want FilesChanged with the folders", s.Name, s.Body)
		}
	case <-time.After(10 * time.Second):
		t.Error("the signal did not arrive")
	}
}
