package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/lamelapablo/syncline/internal/edits"
	"github.com/lamelapablo/syncline/internal/ipc"
	"github.com/lamelapablo/syncline/internal/mount"
)

func TestStatus(t *testing.T) {
	many := make([]string, 12)
	for i := range many {
		many[i] = fmt.Sprintf("f%02d", i)
	}
	tests := []struct {
		name       string
		args       []string
		status     mount.Status
		err        error
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{name: "nothing to do", wantStdout: "OneDrive is mounted on /home/ada/OneDrive.\nEverything is uploaded.\n"},
		{
			name: "uploading and waiting",
			status: mount.Status{
				Uploading: []edits.Transfer{
					{Name: "big.iso", Done: 141557760, Size: 314572800},
					{Name: "empty", Size: 0},
				},
				Waiting: []string{"a.txt", "b.txt"},
			},
			wantStdout: "OneDrive is mounted on /home/ada/OneDrive.\n" +
				"Uploading:\n" +
				"   45 %  big.iso (135.0 MB of 300.0 MB)\n" +
				"    0 %  empty (0 B of 0 B)\n" +
				"Waiting to be uploaded: 2\n" +
				"  a.txt\n" +
				"  b.txt\n",
		},
		{
			name:   "downloading",
			status: mount.Status{Downloading: []edits.Transfer{{Name: "film.mkv", Done: 1 << 20, Size: 4 << 20}}},
			wantStdout: "OneDrive is mounted on /home/ada/OneDrive.\n" +
				"Downloading:\n" +
				"   25 %  film.mkv (1.0 MB of 4.0 MB)\n" +
				"Everything is uploaded.\n",
		},
		{
			name:   "many waiting",
			status: mount.Status{Waiting: many},
			wantStdout: "OneDrive is mounted on /home/ada/OneDrive.\n" +
				"Waiting to be uploaded: 12\n" +
				"  f00\n  f01\n  f02\n  f03\n  f04\n  f05\n  f06\n  f07\n  f08\n  f09\n  and 2 more\n",
		},
		{
			name: "not running", err: ipc.ErrNotRunning, wantCode: ExitError,
			wantStderr: "status: Syncline is not running; start it with 'syncline service install' or 'syncline mount'\n",
		},
		{name: "failure", err: errors.New("no bus"), wantCode: ExitError, wantStderr: "status: no bus\n"},
		{name: "arguments", args: []string{"x"}, wantCode: ExitUsage, wantStderr: "status: too many arguments\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			app := &App{Stdout: &stdout, Stderr: &stderr, SyncRoot: "/home/ada/OneDrive",
				Status: func(context.Context) (mount.Status, error) { return tt.status, tt.err }}
			if code := app.Run(context.Background(), append([]string{"status"}, tt.args...)); code != tt.wantCode {
				t.Errorf("exit code = %d, want %d", code, tt.wantCode)
			}
			if stdout.String() != tt.wantStdout || stderr.String() != tt.wantStderr {
				t.Errorf("stdout =\n%s\nstderr = %s\nwant\n%s\n%s", &stdout, &stderr, tt.wantStdout, tt.wantStderr)
			}
		})
	}
}
