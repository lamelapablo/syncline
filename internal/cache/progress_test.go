package cache

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"testing"
)

// halfway calls hook between the two halves of every download.
type halfway struct{ hook func() error }

func (h halfway) Download(_ context.Context, _ string, w io.Writer) (int64, error) {
	if _, err := io.WriteString(w, "12345"); err != nil {
		return 0, err
	}
	if err := h.hook(); err != nil {
		return 5, err
	}
	_, err := io.WriteString(w, "67890")
	return 10, err
}

func TestDownloads(t *testing.T) {
	for _, tt := range []struct {
		name string
		fail error
	}{{"finished", nil}, {"failed", errors.New("offline")}} {
		t.Run(tt.name, func(t *testing.T) {
			var c *Cache
			var during []Download
			c = New(filepath.Join(t.TempDir(), "cache"), halfway{func() error {
				during = c.Downloads()
				return tt.fail
			}})
			if _, err := c.Get(context.Background(), "a", "v1"); !errors.Is(err, tt.fail) {
				t.Fatalf("Get() error = %v, want %v", err, tt.fail)
			}
			if want := []Download{{ID: "a", Received: 5}}; !slices.Equal(during, want) {
				t.Errorf("Downloads() halfway = %+v, want %+v", during, want)
			}
			if got := c.Downloads(); len(got) != 0 {
				t.Errorf("Downloads() at the end = %+v, want none", got)
			}
		})
	}
}
