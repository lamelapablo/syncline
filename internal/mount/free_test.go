package mount

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/lamelapablo/syncline/internal/cache"
	"github.com/lamelapablo/syncline/internal/state"
)

func TestFree(t *testing.T) {
	const all = "one two three pending "
	for _, tt := range []struct {
		path string
		want Freed
		left string // what stays cached
		err  error
	}{
		{path: "/Docs/one.txt", want: Freed{Files: 1, Bytes: 3}, left: "two three pending "},
		{path: "/Docs", want: Freed{Files: 2, Bytes: 6}, left: "three pending "},
		{path: "/", want: Freed{Files: 3, Bytes: 11, Busy: 1}, left: "pending "},
		{path: "", want: Freed{Files: 3, Bytes: 11, Busy: 1}, left: "pending "},
		{path: "/online.txt", left: all},
		{path: "/pending.txt", want: Freed{Busy: 1}, left: all},
		{path: "/Docs/nope", left: all, err: state.ErrNotFound},
	} {
		t.Run(tt.path, func(t *testing.T) {
			ctx := context.Background()
			st, err := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = st.Close() })
			for _, it := range []state.Item{
				{ID: "root", IsFolder: true},
				{ID: "docs", ParentID: "root", Name: "Docs", IsFolder: true},
				{ID: "sub", ParentID: "docs", Name: "Sub", IsFolder: true},
				{ID: "one", ParentID: "docs", Name: "one.txt", CTag: "v"},
				{ID: "two", ParentID: "sub", Name: "two.txt", CTag: "v"},
				{ID: "three", ParentID: "root", Name: "three.txt", CTag: "v"},
				{ID: "pending", ParentID: "root", Name: "pending.txt", CTag: "v"},
				{ID: "online", ParentID: "root", Name: "online.txt", CTag: "v"},
			} {
				if err := st.PutItem(ctx, it); err != nil {
					t.Fatal(err)
				}
			}
			ids := []string{"one", "two", "three", "pending"}
			remote := &fakeRemote{contents: map[string]string{}}
			c := cache.New(t.TempDir(), remote)
			for _, id := range ids {
				remote.contents[id] = id
				if _, err := c.Get(ctx, id, "v"); err != nil {
					t.Fatal(err)
				}
			}
			if err := st.MarkPending(ctx, "pending", "v", time.Now()); err != nil {
				t.Fatal(err)
			}

			got, err := (&Service{State: st, Cache: c}).Free(ctx, tt.path)
			if got != tt.want || !errors.Is(err, tt.err) {
				t.Errorf("Free() = %+v, %v; want %+v, %v", got, err, tt.want, tt.err)
			}
			left := ""
			for _, id := range ids {
				if c.Has(id, "v") {
					left += id + " "
				}
			}
			if left != tt.left {
				t.Errorf("still cached: %q, want %q", left, tt.left)
			}
		})
	}
}
