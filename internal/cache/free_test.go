package cache

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestFree(t *testing.T) {
	ctx := context.Background()
	remote := &fakeRemote{contents: map[string]string{"a": "hello", "b": "other"}}
	c := newTestCache(t, remote)
	path, err := c.Get(ctx, "a", "v1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Get(ctx, "b", "v1"); err != nil {
		t.Fatal(err)
	}
	// Left by a run that was killed while downloading.
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), tempPrefix+"x"), []byte("123"), 0o600); err != nil {
		t.Fatal(err)
	}
	if n, err := c.Free("a"); n != 8 || err != nil {
		t.Errorf("Free(a) = %d, %v; want its 5 bytes and the 3 left over", n, err)
	}
	if c.Has("a", "v1") || !c.Has("b", "v1") {
		t.Error("want a gone and b kept")
	}
	if n, err := c.Free("a"); n != 0 || err != nil {
		t.Errorf("Free(a) again = %d, %v; want nothing to do", n, err)
	}
}

func TestFreeLeavesDownloadsAlone(t *testing.T) {
	var c *Cache
	c = New(filepath.Join(t.TempDir(), "cache"), halfway{func() error {
		if n, err := c.Free("a"); n != 0 || !errors.Is(err, ErrDownloading) {
			t.Errorf("Free() during a download = %d, %v; want %v", n, err, ErrDownloading)
		}
		return nil
	}})
	if _, err := c.Get(context.Background(), "a", "v1"); err != nil {
		t.Errorf("Get() error = %v, want the download to finish", err)
	}
}
