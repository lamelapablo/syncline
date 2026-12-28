package cli

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/lamelapablo/syncline/internal/ipc"
	"github.com/lamelapablo/syncline/internal/mount"
	"github.com/lamelapablo/syncline/internal/state"
)

func TestKeep(t *testing.T) {
	const root = "/home/ada/OneDrive"
	const notRunning = "Syncline is not running; start it with 'syncline service install' or 'syncline mount'"
	const noSpace = "not enough free space on this computer"
	tests := []struct {
		name       string
		args       []string
		kept       mount.Kept
		err        error
		wantCode   int
		wantStdout string
		wantStderr string
		wantNotice string // summary and body
	}{
		{name: "to download", args: []string{root + "/a", root + "/b"}, kept: mount.Kept{Files: 5, Missing: 2, Bytes: 3 << 20},
			wantStdout: root + "/a: always on this computer; downloading 3.0 MB (2 files)\n" +
				root + "/b: always on this computer; downloading 3.0 MB (2 files)\n",
			wantNotice: "Always on this computer|Downloading 6.0 MB (4 files)."},
		{name: "already here", args: []string{root + "/a"}, kept: mount.Kept{Files: 1},
			wantStdout: root + "/a: always on this computer\n",
			wantNotice: "Always on this computer|Everything there is already downloaded."},
		{name: "partly outside", args: []string{"/etc", root + "/a"}, kept: mount.Kept{Files: 1, Missing: 1, Bytes: 5}, wantCode: ExitError,
			wantStdout: root + "/a: always on this computer; downloading 5 B (1 file)\n",
			wantStderr: "keep: /etc: not inside " + root + "\n",
			wantNotice: "Always on this computer|Downloading 5 B (1 file). /etc: not inside " + root},
		{name: "missing", args: []string{root + "/x"}, err: state.ErrNotFound, wantCode: ExitError,
			wantStderr: "keep: " + root + "/x: no such file or folder\n",
			wantNotice: "Could not keep it on this computer|" + root + "/x: no such file or folder"},
		{name: "no space", args: []string{root + "/x"}, err: mount.ErrNoSpace, wantCode: ExitError,
			wantStderr: "keep: " + root + "/x: " + noSpace + "\n",
			wantNotice: "Could not keep it on this computer|" + root + "/x: " + noSpace},
		{name: "not running", args: []string{root + "/x", root + "/y"}, err: ipc.ErrNotRunning, wantCode: ExitError,
			wantStderr: "keep: " + notRunning + "\n",
			wantNotice: "Could not keep it on this computer|" + notRunning},
		{name: "failure", args: []string{root + "/x"}, err: errors.New("no bus"), wantCode: ExitError,
			wantStderr: "keep: no bus\n", wantNotice: "Could not keep it on this computer|no bus"},
		{name: "no arguments", wantCode: ExitUsage, wantStderr: "keep: say which files or folders\n"},
	}
	for _, tt := range tests {
		for _, notify := range []bool{false, true} {
			t.Run(tt.name, func(t *testing.T) {
				var stdout, stderr bytes.Buffer
				notice := ""
				app := &App{Stdout: &stdout, Stderr: &stderr, SyncRoot: root,
					Keep: func(context.Context, string) (mount.Kept, error) { return tt.kept, tt.err },
					Notify: func(_ context.Context, summary, body string) error {
						notice += summary + "|" + body
						return nil
					}}
				args, wantNotice := []string{"keep"}, ""
				if notify {
					args, wantNotice = append(args, "--notify"), tt.wantNotice
				}
				if code := app.Run(context.Background(), append(args, tt.args...)); code != tt.wantCode {
					t.Errorf("exit code = %d, want %d", code, tt.wantCode)
				}
				if stdout.String() != tt.wantStdout || stderr.String() != tt.wantStderr {
					t.Errorf("stdout =\n%s\nstderr = %s\nwant\n%s\n%s", &stdout, &stderr, tt.wantStdout, tt.wantStderr)
				}
				if notice != wantNotice {
					t.Errorf("notified %q, want %q", notice, wantNotice)
				}
			})
		}
	}
}
