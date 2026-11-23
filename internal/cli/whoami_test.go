package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/lamelapablo/syncline/internal/auth"
	"github.com/lamelapablo/syncline/internal/graph"
)

// fakeGraph is a GraphAPI that returns canned results.
type fakeGraph struct {
	user graph.User
	err  error // returned by Me

	children   []graph.DriveItem
	listErr    error  // returned by ListChildren
	listedPath string // the path ListChildren received
}

func (f *fakeGraph) Me(ctx context.Context) (graph.User, error) {
	return f.user, f.err
}

func (f *fakeGraph) ListChildren(ctx context.Context, path string) ([]graph.DriveItem, error) {
	f.listedPath = path
	return f.children, f.listErr
}

func TestWhoami(t *testing.T) {
	tests := []struct {
		name       string
		graph      *fakeGraph
		args       []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{
			name:       "shows the signed-in user",
			graph:      &fakeGraph{user: graph.User{DisplayName: "Ada Lovelace", UserPrincipalName: "ada@example.com"}},
			wantCode:   ExitOK,
			wantStdout: "Signed in as Ada Lovelace (ada@example.com)\n",
		},
		{
			name:       "not signed in",
			graph:      &fakeGraph{err: fmt.Errorf("getting access token: %w", auth.ErrNoToken)},
			wantCode:   ExitError,
			wantStderr: "whoami: not signed in; run 'syncline login' first\n",
		},
		{
			name:       "session no longer valid",
			graph:      &fakeGraph{err: fmt.Errorf("getting access token: %w", auth.ErrSignInRequired)},
			wantCode:   ExitError,
			wantStderr: "whoami: your session has expired; run 'syncline login' again\n",
		},
		{
			name:       "other errors are shown as they are",
			graph:      &fakeGraph{err: errors.New("graph: HTTP 502")},
			wantCode:   ExitError,
			wantStderr: "whoami: graph: HTTP 502\n",
		},
		{
			name:       "rejects arguments",
			graph:      &fakeGraph{},
			args:       []string{"extra"},
			wantCode:   ExitUsage,
			wantStderr: "whoami: too many arguments\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			app := &App{Stdout: &stdout, Stderr: &stderr, Graph: tt.graph}

			code := app.Run(context.Background(), append([]string{"whoami"}, tt.args...))

			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d", code, tt.wantCode)
			}
			if got := stdout.String(); got != tt.wantStdout {
				t.Errorf("stdout = %q, want %q", got, tt.wantStdout)
			}
			if got := stderr.String(); got != tt.wantStderr {
				t.Errorf("stderr = %q, want %q", got, tt.wantStderr)
			}
		})
	}
}

func TestWhoamiCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var stdout, stderr bytes.Buffer
	app := &App{Stdout: &stdout, Stderr: &stderr, Graph: &fakeGraph{err: context.Canceled}}

	code := app.Run(ctx, []string{"whoami"})

	if code != ExitError {
		t.Errorf("exit code = %d, want %d", code, ExitError)
	}
	if got, want := stderr.String(), "whoami: canceled\n"; got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
}
