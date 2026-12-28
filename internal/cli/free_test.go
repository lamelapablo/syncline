package cli

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/lamelapablo/syncline/internal/ipc"
	"github.com/lamelapablo/syncline/internal/mount"
	"github.com/lamelapablo/syncline/internal/state"
)

func TestFree(t *testing.T) {
	t.Chdir("/")
	const root = "/home/ada/OneDrive"
	tests := []struct {
		name       string
		args       []string
		freed      mount.Freed
		err        error
		wantPaths  []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{
			name: "one file", args: []string{root + "/film.mkv"}, freed: mount.Freed{Files: 1, Bytes: 3 << 20},
			wantPaths: []string{"/film.mkv"}, wantStdout: root + "/film.mkv: freed 3.0 MB (1 file)\n",
		},
		{
			name: "relative path to a folder", args: []string{"home/ada/OneDrive/Año 1/"}, freed: mount.Freed{Files: 2, Bytes: 5, Busy: 1},
			wantPaths:  []string{"/Año 1"},
			wantStdout: "home/ada/OneDrive/Año 1/: freed 5 B (2 files)\nKept 1 still being downloaded or uploaded.\n",
		},
		{
			name: "everything, already online", args: []string{root},
			wantPaths: []string{"/"}, wantStdout: root + ": nothing to free\n",
		},
		{
			name: "outside", args: []string{"/home/ada/OneDrive2/x", root + "/a"}, freed: mount.Freed{Files: 1, Bytes: 1},
			wantPaths: []string{"/a"}, wantCode: ExitError,
			wantStdout: root + "/a: freed 1 B (1 file)\n",
			wantStderr: "free: /home/ada/OneDrive2/x: not inside " + root + "\n",
		},
		{
			name: "missing", args: []string{root + "/x"}, err: state.ErrNotFound, wantPaths: []string{"/x"},
			wantCode: ExitError, wantStderr: "free: " + root + "/x: no such file or folder\n",
		},
		{
			name: "not running", args: []string{root + "/x", root + "/y"}, err: ipc.ErrNotRunning, wantPaths: []string{"/x"},
			wantCode:   ExitError,
			wantStderr: "free: Syncline is not running; start it with 'syncline service install' or 'syncline mount'\n",
		},
		{
			name: "failure", args: []string{root + "/x"}, err: errors.New("no bus"), wantPaths: []string{"/x"},
			wantCode: ExitError, wantStderr: "free: no bus\n",
		},
		{name: "no arguments", wantCode: ExitUsage, wantStderr: "free: say which files or folders\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			var paths []string
			app := &App{Stdout: &stdout, Stderr: &stderr, SyncRoot: root,
				Free: func(_ context.Context, path string) (mount.Freed, error) {
					paths = append(paths, path)
					return tt.freed, tt.err
				}}
			if code := app.Run(context.Background(), append([]string{"free"}, tt.args...)); code != tt.wantCode {
				t.Errorf("exit code = %d, want %d", code, tt.wantCode)
			}
			if !slices.Equal(paths, tt.wantPaths) {
				t.Errorf("freed %q, want %q", paths, tt.wantPaths)
			}
			if stdout.String() != tt.wantStdout || stderr.String() != tt.wantStderr {
				t.Errorf("stdout =\n%s\nstderr = %s\nwant\n%s\n%s", &stdout, &stderr, tt.wantStdout, tt.wantStderr)
			}
		})
	}
}

func TestFreeNotify(t *testing.T) {
	const root = "/home/ada/OneDrive"
	tests := []struct {
		name     string
		args     []string
		freed    mount.Freed
		err      error
		want     string // summary and body
		wantCode int
	}{
		{"one", []string{root + "/a"}, mount.Freed{Files: 1, Bytes: 3 << 20}, nil,
			"Freed 3.0 MB|1 file is now only on OneDrive.", ExitOK},
		{"several", []string{root + "/a", root + "/b"}, mount.Freed{Files: 2, Bytes: 5, Busy: 1}, nil,
			"Freed 10 B|4 files are now only on OneDrive. Kept 2 still being downloaded or uploaded.", ExitOK},
		{"nothing", []string{root + "/a"}, mount.Freed{}, nil,
			"Nothing to free|Nothing there takes up space on this computer.", ExitOK},
		{"only busy", []string{root + "/a"}, mount.Freed{Busy: 1}, nil,
			"Nothing to free|Kept 1 still being downloaded or uploaded.", ExitOK},
		{"outside", []string{"/etc"}, mount.Freed{}, nil,
			"Could not free up space|/etc: not inside " + root, ExitError},
		{"partly outside", []string{"/etc", root + "/a"}, mount.Freed{Files: 1, Bytes: 1}, nil,
			"Freed 1 B|1 file is now only on OneDrive. /etc: not inside " + root, ExitError},
		{"not running", []string{root + "/a"}, mount.Freed{}, ipc.ErrNotRunning,
			"Could not free up space|Syncline is not running; start it with 'syncline service install' or 'syncline mount'", ExitError},
		{"failure", []string{root + "/a"}, mount.Freed{}, errors.New("no bus"),
			"Could not free up space|no bus", ExitError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			got := ""
			app := &App{Stdout: &stdout, Stderr: &stderr, SyncRoot: root,
				Free: func(context.Context, string) (mount.Freed, error) { return tt.freed, tt.err },
				Notify: func(_ context.Context, summary, body string) error {
					got += summary + "|" + body
					return nil
				}}
			code := app.Run(context.Background(), append([]string{"free", "--notify"}, tt.args...))
			if got != tt.want || code != tt.wantCode {
				t.Errorf("notified %q, exit code %d; want %q, %d", got, code, tt.want, tt.wantCode)
			}
		})
	}

	var stdout, stderr bytes.Buffer
	app := &App{Stdout: &stdout, Stderr: &stderr, SyncRoot: root,
		Free:   func(context.Context, string) (mount.Freed, error) { return mount.Freed{}, nil },
		Notify: func(context.Context, string, string) error { return errors.New("no desktop") }}
	if code := app.Run(context.Background(), []string{"free", "--notify", root}); code != ExitError || stderr.String() != "free: no desktop\n" {
		t.Errorf("without a desktop: exit code %d, stderr %q; want the failure", code, &stderr)
	}
}
