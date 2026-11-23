package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/lamelapablo/syncline/internal/auth"
	"github.com/lamelapablo/syncline/internal/engine"
)

func TestPull(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		summary    engine.Summary
		err        error
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{
			name:     "reports what changed",
			summary:  engine.Summary{Folders: 1, Downloaded: 2, Moved: 3, Trashed: 4},
			wantCode: ExitOK,
			wantStdout: "Synced /home/ada/OneDrive\n" +
				"  folders created  1\n" +
				"  downloaded       2\n" +
				"  moved            3\n" +
				"  trashed          4\n",
		},
		{
			name:       "nothing changed",
			wantCode:   ExitOK,
			wantStdout: "/home/ada/OneDrive is up to date.\n",
		},
		{
			name:    "some items failed",
			summary: engine.Summary{Downloaded: 1, Failed: 2},
			err: errors.Join(
				errors.New("downloading a.txt: network unreachable"),
				errors.New(`refusing unsafe file name ".."`),
			),
			wantCode: ExitError,
			wantStdout: "Synced /home/ada/OneDrive\n" +
				"  folders created  0\n" +
				"  downloaded       1\n" +
				"  moved            0\n" +
				"  trashed          0\n",
			wantStderr: "pull: 2 items failed and will be retried on the next pull:\n" +
				"  downloading a.txt: network unreachable\n" +
				"  refusing unsafe file name \"..\"\n",
		},
		{
			name:       "not signed in",
			err:        fmt.Errorf("reading drive changes: %w", auth.ErrNoToken),
			wantCode:   ExitError,
			wantStderr: "pull: not signed in; run 'syncline login' first\n",
		},
		{
			name:       "rejects arguments",
			args:       []string{"extra"},
			wantCode:   ExitUsage,
			wantStderr: "pull: too many arguments\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			app := &App{
				Stdout:   &stdout,
				Stderr:   &stderr,
				SyncRoot: "/home/ada/OneDrive",
				Pull: func(ctx context.Context) (engine.Summary, error) {
					return tt.summary, tt.err
				},
			}

			code := app.Run(context.Background(), append([]string{"pull"}, tt.args...))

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
