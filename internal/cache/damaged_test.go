package cache

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/lamelapablo/syncline/internal/graph"
)

// unreliable sends a different content each time. Only "good" has the hash that
// OneDrive announced.
type unreliable struct {
	arrives []string
	calls   int
}

func (u *unreliable) Download(_ context.Context, _ string, w io.Writer) (int64, error) {
	content := u.arrives[u.calls]
	u.calls++
	n, err := io.WriteString(w, content)
	if err == nil && content != "good" {
		err = &graph.DamagedError{Got: "hash of " + content, Want: "hash of good"}
	}
	return int64(n), err
}

func TestGetDownloadsDamagedContentAgain(t *testing.T) {
	tests := []struct {
		name    string
		arrives []string
		want    string // empty if Get must fail
	}{
		{"good at once", []string{"good"}, "good"},
		{"damaged once", []string{"a longer bad one", "good"}, "good"},
		{"damaged twice", []string{"bad", "worse", "good"}, "good"},
		{"always damaged", []string{"bad", "worse", "worst"}, ""},
		// Then nothing was damaged on the way: it is what OneDrive has.
		{"always the same", []string{"odd", "odd"}, "odd"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			remote := &unreliable{arrives: tt.arrives}
			c := New(t.TempDir(), remote)
			path, err := c.Get(t.Context(), "a", "v1")
			if remote.calls != len(tt.arrives) {
				t.Errorf("downloads = %d, want %d", remote.calls, len(tt.arrives))
			}
			if tt.want == "" {
				var damaged *graph.DamagedError
				if !errors.As(err, &damaged) || c.Has("a", "v1") {
					t.Errorf("Get() error = %v, cached = %t; want a DamagedError and nothing cached", err, c.Has("a", "v1"))
				}
				return
			}
			if err != nil {
				t.Fatalf("Get() error = %v", err)
			}
			if got := readFile(t, path); got != tt.want {
				t.Errorf("content = %q, want %q", got, tt.want)
			}
		})
	}
}
