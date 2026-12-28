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

type fakeMenu struct {
	err   error
	calls []string
}

func (f *fakeMenu) Install() error {
	f.calls = append(f.calls, "install")
	return f.err
}

func (f *fakeMenu) Uninstall() error {
	f.calls = append(f.calls, "uninstall")
	return f.err
}

// Dolphin's menu comes and goes with the service.
func TestServiceMenu(t *testing.T) {
	for _, tt := range []struct {
		name       string
		action     string
		err        error // of the service
		menuErr    error
		wantCalls  string
		wantCode   int
		wantStderr string
	}{
		{"install", "install", nil, nil, "install", ExitOK, ""},
		{"service does not start yet", "install", systemd.ErrNotStarted, nil, "install", ExitError, "journalctl"},
		{"service not installed", "install", systemd.ErrTemporary, nil, "", ExitError, "go install"},
		{"uninstall", "uninstall", nil, nil, "uninstall", ExitOK, ""},
		{"menu fails", "install", nil, errors.New("disk full"), "install", ExitOK, "Dolphin's menu: disk full"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			menu := &fakeMenu{err: tt.menuErr}
			app := &App{Stdout: &stdout, Stderr: &stderr, Background: &fakeBackground{err: tt.err}, Menu: menu}
			code := app.Run(context.Background(), []string{"service", tt.action})
			if got := strings.Join(menu.calls, ","); got != tt.wantCalls || code != tt.wantCode {
				t.Errorf("menu calls %q, exit code %d; want %q, %d", got, code, tt.wantCalls, tt.wantCode)
			}
			if !strings.Contains(stderr.String(), tt.wantStderr) || tt.wantStderr == "" && stderr.Len() > 0 {
				t.Errorf("stderr = %q, want %q", &stderr, tt.wantStderr)
			}
		})
	}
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
			app := &App{Stdout: &stdout, Stderr: &stderr, SyncRoot: "/home/ada/OneDrive", Background: bg, Menu: &fakeMenu{}}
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
