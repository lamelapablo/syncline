package fusefs

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/hanwen/go-fuse/v2/fuse"
	"github.com/lamelapablo/syncline/internal/edits"
	"github.com/lamelapablo/syncline/internal/state"
)

// An upload can finish between reading an item from the state and describing
// it. The size must not be the one from before the file had any content.
func TestFillAttrWithOutdatedItem(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := state.Open(ctx, filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	outdated := state.Item{ID: "a", ParentID: "root", Name: "a.txt"}
	uploaded := outdated
	uploaded.Size, uploaded.CTag = 5, "v1"
	for _, it := range []state.Item{{ID: "root", IsFolder: true}, uploaded} {
		if err := store.PutItem(ctx, it); err != nil {
			t.Fatal(err)
		}
	}
	e, err := edits.Open(ctx, edits.Config{Dir: filepath.Join(dir, "edits"), State: store})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()

	var attr fuse.Attr
	(&FS{State: store, Edits: e}).fillAttr(ctx, outdated, &attr)
	if attr.Size != 5 {
		t.Errorf("Size = %d, want 5", attr.Size)
	}
}
