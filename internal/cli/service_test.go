package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/lamelapablo/syncline/internal/systemd"
)

type fakeBackground struct {
	err   error
	calls []string
}

func (f *fakeBackground) Install(context.Context) error {
	f.calls = append(f.calls, "install")
	return f.err
}

func (f *fakeBackground) Uninstall(context.Context) error {
	f.calls = append(f.calls, "uninstall")
	return f.err
}

func TestService(t *testing.T) {
	tests := []struct {
		name       string
		args       string
		err        error
		wantCode   int
		wantCall   string
		wantStdout string // a part of it
		wantStderr string // a part of it
	}{
		{"install", "install", nil, ExitOK, "install", "/home/ada/OneDrive", ""},
		{"uninstall", "uninstall", nil, ExitOK, "uninstall", "removed", ""},
		{"from go run", "install", systemd.ErrTemporary, ExitError, "install", "", "go install ./cmd/syncline"},
		{"does not start", "install", fmt.Errorf("%w: job failed", systemd.ErrNotStarted), ExitError, "install", "", "journalctl --user -u syncline"},
		{"not installed", "uninstall", systemd.ErrNotInstalled, ExitError, "uninstall", "", "service: not installed"},
		{"other failure", "install", errors.New("disk full"), ExitError, "install", "", "service: disk full"},
		{"no action", "", nil, ExitUsage, "", "", "install or uninstall"},
		{"unknown action", "start", nil, ExitUsage, "", "", "install or uninstall"},
		{"too many", "install now", nil, ExitUsage, "", "", "install or uninstall"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			bg := &fakeBackground{err: tt.err}
			app := &App{Stdout: &stdout, Stderr: &stderr, SyncRoot: "/home/ada/OneDrive", Background: bg}
			code := app.Run(context.Background(), append([]string{"service"}, strings.Fields(tt.args)...))
			if code != tt.wantCode || strings.Join(bg.calls, ",") != tt.wantCall {
				t.Errorf("exit code %d, calls %q; want %d and %q", code, bg.calls, tt.wantCode, tt.wantCall)
			}
			if !strings.Contains(stdout.String(), tt.wantStdout) || !strings.Contains(stderr.String(), tt.wantStderr) {
				t.Errorf("stdout = %q, stderr = %q; want %q and %q", &stdout, &stderr, tt.wantStdout, tt.wantStderr)
			}
		})
	}
}
