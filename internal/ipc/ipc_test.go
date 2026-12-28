package ipc

import (
	"bufio"
	"context"
	"errors"
	"os/exec"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lamelapablo/syncline/internal/edits"
	"github.com/lamelapablo/syncline/internal/mount"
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
	stop, err := bus.Serve(func(context.Context) (mount.Status, error) {
		a := next.Load()
		return a.status, a.err
	})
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
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if _, err := bus.Status(ctx); !errors.Is(err, ErrNotRunning) {
		t.Errorf("Status() after stopping: error = %v, want %v", err, ErrNotRunning)
	}
}
