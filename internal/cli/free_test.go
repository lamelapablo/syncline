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
