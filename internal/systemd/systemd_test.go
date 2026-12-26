package systemd

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var ctx = context.Background()

// newTestInstaller returns an installer that records the systemctl calls.
func newTestInstaller(t *testing.T) (*Installer, *[]string) {
	t.Helper()
	var calls []string
	return &Installer{
		UnitDir: filepath.Join(t.TempDir(), "systemd", "user"),
		Exe:     "/home/ada/go/bin/syncline",
		Systemctl: func(_ context.Context, args ...string) error {
			calls = append(calls, strings.Join(args, " "))
			return nil
		},
	}, &calls
}

func TestInstall(t *testing.T) {
	in, calls := newTestInstaller(t)
	for range 2 { // the second time is an update
		*calls = nil
		if err := in.Install(ctx); err != nil {
			t.Fatal(err)
		}
		want := []string{"daemon-reload", "enable syncline.service", "restart syncline.service"}
		if !slices.Equal(*calls, want) {
			t.Errorf("systemctl calls = %q, want %q", *calls, want)
		}
	}
	unit, err := os.ReadFile(filepath.Join(in.UnitDir, "syncline.service"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		"Type=notify",
		`ExecStart="/home/ada/go/bin/syncline" mount`,
		"Restart=on-failure",
		"WantedBy=default.target",
	} {
		if !slices.Contains(strings.Split(string(unit), "\n"), line) {
			t.Errorf("the unit has no line %q:\n%s", line, unit)
		}
	}
}

func TestInstallQuotesPath(t *testing.T) {
	in, _ := newTestInstaller(t)
	in.Exe = `/home/a b/100%/"x"\syncline`
	if err := in.Install(ctx); err != nil {
		t.Fatal(err)
	}
	unit, err := os.ReadFile(filepath.Join(in.UnitDir, "syncline.service"))
	if want := `ExecStart="/home/a b/100%%/\"x\"\\syncline" mount`; err != nil || !strings.Contains(string(unit), want) {
		t.Errorf("unit = %s, %v; want %s", unit, err, want)
	}
}

func TestInstallRefusesTemporaryProgram(t *testing.T) {
	in, calls := newTestInstaller(t)
	in.Exe = "/tmp/go-build3789826813/b001/exe/syncline"
	if err := in.Install(ctx); !errors.Is(err, ErrTemporary) {
		t.Errorf("Install() error = %v, want %v", err, ErrTemporary)
	}
	if _, err := os.Stat(in.UnitDir); err == nil || len(*calls) > 0 {
		t.Errorf("something was installed; systemctl calls = %q", *calls)
	}
}

func TestInstallReportsFailedStart(t *testing.T) {
	in, _ := newTestInstaller(t)
	failed := errors.New("job failed")
	in.Systemctl = func(_ context.Context, args ...string) error {
		if args[0] == "restart" {
			return failed
		}
		return nil
	}
	if err := in.Install(ctx); !errors.Is(err, ErrNotStarted) || !errors.Is(err, failed) {
		t.Errorf("Install() error = %v, want %v and the reason", err, ErrNotStarted)
	}
}

func TestUninstall(t *testing.T) {
	in, calls := newTestInstaller(t)
	if err := in.Uninstall(ctx); !errors.Is(err, ErrNotInstalled) {
		t.Errorf("Uninstall() error = %v, want %v", err, ErrNotInstalled)
	}
	if err := in.Install(ctx); err != nil {
		t.Fatal(err)
	}
	*calls = nil
	if err := in.Uninstall(ctx); err != nil {
		t.Fatal(err)
	}
	want := []string{"disable --now syncline.service", "daemon-reload"}
	if !slices.Equal(*calls, want) {
		t.Errorf("systemctl calls = %q, want %q", *calls, want)
	}
	if _, err := os.Stat(filepath.Join(in.UnitDir, "syncline.service")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the unit is still there: %v", err)
	}
}

func TestNotifyReady(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notify")
	conn, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if err := NotifyReady(path); err != nil {
		t.Fatal(err)
	}
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 64)
	n, err := conn.Read(buf)
	if err != nil || string(buf[:n]) != "READY=1" {
		t.Errorf("received %q, %v; want READY=1", buf[:n], err)
	}
	if err := NotifyReady(""); err != nil {
		t.Errorf("NotifyReady() without systemd: %v, want nil", err)
	}
}
