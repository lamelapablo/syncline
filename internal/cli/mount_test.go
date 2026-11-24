package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/lamelapablo/syncline/internal/auth"
	"github.com/lamelapablo/syncline/internal/mount"
)

func TestMount(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		run        func(ready func()) error
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{
			name: "mounts until stopped",
			run: func(ready func()) error {
				ready()
				return nil // Ctrl+C: the service unmounted cleanly
			},
			wantCode: ExitOK,
			wantStdout: "Reading OneDrive...\n" +
				"OneDrive is mounted on /home/ada/OneDrive. Press Ctrl+C to unmount.\n" +
				"Unmounted.\n",
		},
		{
			name: "folder not empty",
			run: func(ready func()) error {
				return fmt.Errorf("/home/ada/OneDrive: %w", mount.ErrFolderNotEmpty)
			},
			wantCode:   ExitError,
			wantStdout: "Reading OneDrive...\n",
			wantStderr: "mount: /home/ada/OneDrive: folder is not empty\n" +
				"Move its contents elsewhere, or remove the folder, and try again.\n",
		},
		{
			name: "not signed in",
			run: func(ready func()) error {
				return fmt.Errorf("reading the drive: %w", auth.ErrNoToken)
			},
			wantCode:   ExitError,
			wantStdout: "Reading OneDrive...\n",
			wantStderr: "mount: not signed in; run 'syncline login' first\n",
		},
		{
			name: "fails while mounted",
			run: func(ready func()) error {
				ready()
				return errors.New("the filesystem was unmounted from outside")
			},
			wantCode: ExitError,
			wantStdout: "Reading OneDrive...\n" +
				"OneDrive is mounted on /home/ada/OneDrive. Press Ctrl+C to unmount.\n",
			wantStderr: "mount: the filesystem was unmounted from outside\n",
		},
		{
			name:       "rejects arguments",
			args:       []string{"extra"},
			wantCode:   ExitUsage,
			wantStderr: "mount: too many arguments\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			app := &App{
				Stdout:   &stdout,
				Stderr:   &stderr,
				SyncRoot: "/home/ada/OneDrive",
				Mount: func(ctx context.Context, ready func()) error {
					return tt.run(ready)
				},
			}

			code := app.Run(context.Background(), append([]string{"mount"}, tt.args...))

			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d", code, tt.wantCode)
			}
			if got := stdout.String(); got != tt.wantStdout {
				t.Errorf("stdout =\n%s\nwant\n%s", got, tt.wantStdout)
			}
			if got := stderr.String(); got != tt.wantStderr {
				t.Errorf("stderr =\n%s\nwant\n%s", got, tt.wantStderr)
			}
		})
	}
}
