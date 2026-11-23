package cli

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/lamelapablo/syncline/internal/auth"
	"github.com/lamelapablo/syncline/internal/graph"
)

func TestLs(t *testing.T) {
	modified := time.Date(2026, 11, 20, 14, 3, 0, 0, time.UTC)
	folder := func(name string) graph.DriveItem {
		return graph.DriveItem{Name: name, LastModified: modified, Folder: &graph.Folder{}}
	}
	file := func(name string, size int64) graph.DriveItem {
		return graph.DriveItem{Name: name, Size: size, LastModified: modified, File: &graph.File{}}
	}

	tests := []struct {
		name       string
		args       []string
		graph      *fakeGraph
		wantPath   string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{
			name: "folders first, then files, each sorted by name",
			graph: &fakeGraph{children: []graph.DriveItem{
				file("zeta.txt", 1536),
				folder("Docs"),
				file("beta.pdf", 512),
				folder("alpha"),
			}},
			wantPath: "/",
			wantCode: ExitOK,
			wantStdout: "" +
				"2026-11-20 14:03          -  alpha/\n" +
				"2026-11-20 14:03          -  Docs/\n" +
				"2026-11-20 14:03      512 B  beta.pdf\n" +
				"2026-11-20 14:03     1.5 KB  zeta.txt\n",
		},
		{
			name:     "lists the given path",
			args:     []string{"Documents/Work"},
			graph:    &fakeGraph{},
			wantPath: "Documents/Work",
			wantCode: ExitOK,
		},
		{
			name: "folder not found",
			args: []string{"Nope"},
			graph: &fakeGraph{listErr: fmt.Errorf("listing: %w",
				&graph.APIError{StatusCode: http.StatusNotFound, Code: "itemNotFound"})},
			wantPath:   "Nope",
			wantCode:   ExitError,
			wantStderr: "ls: Nope: no such folder\n",
		},
		{
			name:       "not signed in",
			graph:      &fakeGraph{listErr: fmt.Errorf("getting access token: %w", auth.ErrNoToken)},
			wantPath:   "/",
			wantCode:   ExitError,
			wantStderr: "ls: not signed in; run 'syncline login' first\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			app := &App{Stdout: &stdout, Stderr: &stderr, Graph: tt.graph, Location: time.UTC}

			code := app.Run(context.Background(), append([]string{"ls"}, tt.args...))

			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d", code, tt.wantCode)
			}
			if tt.graph.listedPath != tt.wantPath {
				t.Errorf("listed path = %q, want %q", tt.graph.listedPath, tt.wantPath)
			}
			if got := stdout.String(); got != tt.wantStdout {
				t.Errorf("stdout =\n%s\nwant\n%s", got, tt.wantStdout)
			}
			if got := stderr.String(); got != tt.wantStderr {
				t.Errorf("stderr = %q, want %q", got, tt.wantStderr)
			}
		})
	}
}

func TestHumanSize(t *testing.T) {
	tests := []struct {
		bytes int64
		want  string
	}{
		{0, "0 B"},
		{1023, "1023 B"},
		{1024, "1.0 KB"},
		{1536, "1.5 KB"},
		{1024 * 1024, "1.0 MB"},
		{5 * 1024 * 1024 * 1024, "5.0 GB"},
		{3 * 1024 * 1024 * 1024 * 1024, "3.0 TB"},
	}

	for _, tt := range tests {
		if got := humanSize(tt.bytes); got != tt.want {
			t.Errorf("humanSize(%d) = %q, want %q", tt.bytes, got, tt.want)
		}
	}
}
