package cache

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestTrim(t *testing.T) {
	ctx := context.Background()
	date := time.Date(2020, 7, 25, 21, 18, 0, 0, time.UTC)
	for _, tt := range []struct {
		name  string
		limit int64
		freed int64
		left  []string
		keep  map[string]bool
	}{
		{"fits", 15, 0, []string{"a", "adopted", "b"}, nil},
		{"a little too much", 14, 5, []string{"a", "adopted"}, nil}, // b was used longest ago
		{"much too much", 9, 10, []string{"adopted"}, nil},
		{"kept ones stay and do not count", 5, 5, []string{"adopted", "b"}, map[string]bool{"b": true}},
		{"the last one used stays", 1, 10, []string{"adopted"}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
			c := newTestCache(t, &fakeRemote{contents: map[string]string{"a": "aaaaa", "b": "bbbbb"}})
			c.Now = func() time.Time { now = now.Add(time.Minute); return now }
			src := filepath.Join(t.TempDir(), "src")
			if err := os.WriteFile(src, []byte("ccccc"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(src, date, date); err != nil {
				t.Fatal(err)
			}
			for _, id := range []string{"a", "b", "a"} { // using a again makes b the oldest
				if _, err := c.Get(ctx, id, "v"); err != nil {
					t.Fatal(err)
				}
			}
			if err := c.Adopt("adopted", "v", src); err != nil {
				t.Fatal(err)
			}
			c.TakeChanged()

			ids := []string{"a", "b", "adopted", "never cached"}
			if used, err := c.Used(); used != 15 || err != nil {
				t.Errorf("Used() = %d, %v; want 15", used, err)
			}
			if freed, err := c.Trim(tt.limit, ids, tt.keep); freed != tt.freed || err != nil {
				t.Errorf("Trim() = %d, %v; want %d", freed, err, tt.freed)
			}
			var left, gone []string
			for _, id := range []string{"a", "adopted", "b"} {
				if c.Has(id, "v") {
					left = append(left, id)
				} else {
					gone = append(gone, id)
				}
			}
			if !slices.Equal(left, tt.left) {
				t.Errorf("left = %v, want %v", left, tt.left)
			}
			changed := c.TakeChanged()
			slices.Sort(changed)
			if !slices.Equal(changed, gone) {
				t.Errorf("TakeChanged() = %v, want %v", changed, gone)
			}
			if info, err := os.Stat(c.contentPath("adopted", "v")); err != nil || !info.ModTime().Equal(date) {
				t.Errorf("adopted: %v, %v; want its date kept", info, err)
			}
		})
	}
}

// What belongs to no file, such as leftovers of a killed run, goes first.
func TestTrimLeftovers(t *testing.T) {
	ctx := context.Background()
	c := newTestCache(t, &fakeRemote{contents: map[string]string{"a": "aaaaa", "forgotten": "fffff"}})
	path, err := c.Get(ctx, "a", "v")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Get(ctx, "forgotten", "v"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), tempPrefix+"x"), []byte("123"), 0o600); err != nil {
		t.Fatal(err)
	}
	if freed, err := c.Trim(5, []string{"a"}, nil); freed != 8 || err != nil || !c.Has("a", "v") {
		t.Errorf("Trim() = %d, %v; want the 8 left over bytes gone and a kept", freed, err)
	}
	if used, err := c.Used(); used != 5 || err != nil {
		t.Errorf("Used() = %d, %v; want 5", used, err)
	}
}

func TestTrimLeavesDownloadsAlone(t *testing.T) {
	var c *Cache
	c = New(filepath.Join(t.TempDir(), "cache"), halfway{func() error {
		if freed, err := c.Trim(1, []string{"a"}, nil); freed != 0 || err != nil {
			t.Errorf("Trim() during a download = %d, %v; want nothing", freed, err)
		}
		return nil
	}})
	if used, err := c.Used(); used != 0 || err != nil {
		t.Errorf("Used() without a folder = %d, %v; want 0", used, err)
	}
	if _, err := c.Get(context.Background(), "a", "v"); err != nil {
		t.Errorf("Get() error = %v, want the download to finish", err)
	}
}
