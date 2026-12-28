package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout string // substring expected in stdout; empty means stdout must be empty
		wantStderr string // substring expected in stderr; empty means stderr must be empty
	}{
		{
			name:       "no command prints usage and fails",
			args:       nil,
			wantCode:   ExitUsage,
			wantStderr: "Usage: syncline",
		},
		{
			name:       "unknown command is reported",
			args:       []string{"foo"},
			wantCode:   ExitUsage,
			wantStderr: "unknown command: foo",
		},
		{
			name:       "help prints usage to stdout",
			args:       []string{"help"},
			wantCode:   ExitOK,
			wantStdout: "Usage: syncline",
		},
		{
			name:       "-h is an alias for help",
			args:       []string{"-h"},
			wantCode:   ExitOK,
			wantStdout: "Usage: syncline",
		},
		{
			name:       "--help is an alias for help",
			args:       []string{"--help"},
			wantCode:   ExitOK,
			wantStdout: "Usage: syncline",
		},
		{
			name:       "ls rejects more than one path",
			args:       []string{"ls", "a", "b"},
			wantCode:   ExitUsage,
			wantStderr: "ls: too many arguments",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer

			app := &App{Stdout: &stdout, Stderr: &stderr}

			code := app.Run(context.Background(), tt.args)

			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d", code, tt.wantCode)
			}
			checkOutput(t, "stdout", stdout.String(), tt.wantStdout)
			checkOutput(t, "stderr", stderr.String(), tt.wantStderr)
		})
	}
}

// checkOutput fails the test if got does not contain want, or if want is
// empty and got is not.
func checkOutput(t *testing.T, stream, got, want string) {
	t.Helper()
	if want == "" {
		if got != "" {
			t.Errorf("%s = %q, want empty", stream, got)
		}
		return
	}
	if !strings.Contains(got, want) {
		t.Errorf("%s = %q, want it to contain %q", stream, got, want)
	}
}

func TestVersion(t *testing.T) {
	for _, arg := range []string{"version", "--version"} {
		var stdout, stderr bytes.Buffer
		app := &App{Stdout: &stdout, Stderr: &stderr, Version: "v1.2.3"}
		if code := app.Run(context.Background(), []string{arg}); code != ExitOK || stdout.String() != "syncline v1.2.3\n" {
			t.Errorf("%s: exit code %d, stdout %q; want the version", arg, code, &stdout)
		}
	}
}
