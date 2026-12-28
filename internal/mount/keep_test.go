package mount

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/lamelapablo/syncline/internal/graph"
	"github.com/lamelapablo/syncline/internal/state"
)

func TestKeep(t *testing.T) {
	ctx := context.Background()
	s := newFilesService(t)
	s.FreeSpace = func() (int64, error) { return 10 << 30, nil }
	keep := func(path string, want Kept) {
		t.Helper()
		if got, err := s.Keep(ctx, path); err != nil || got != want {
			t.Errorf("Keep(%s) = %+v, %v; want %+v", path, got, err, want)
		}
	}
	check := func(path string, want map[string]FileState) {
		t.Helper()
		if got, err := s.Files(ctx, path); err != nil || !maps.Equal(got, want) {
			t.Errorf("Files(%s) = %v, %v; want %v", path, got, err, want)
		}
	}

	keep("/Mixed", Kept{Files: 2, Missing: 1})
	keep("/Empty", Kept{})
	keep("/local.txt", Kept{Files: 1})
	// What is not here yet is on its way.
	check("/", map[string]FileState{"online.txt": Online, "local.txt": Always, "Empty": Always, "Mixed": Syncing, "Local": Local})
	check("/Mixed", map[string]FileState{"local.txt": Always, "online.txt": Syncing})

	s.downloadKept(ctx)
	check("/Mixed", map[string]FileState{"local.txt": Always, "online.txt": Always})
	check("/", map[string]FileState{"online.txt": Online, "local.txt": Always, "Empty": Always, "Mixed": Always, "Local": Local})

	// Freeing one file of a kept folder leaves the rest of it kept.
	if _, err := s.Free(ctx, "/Mixed/online.txt"); err != nil {
		t.Fatal(err)
	}
	s.downloadKept(ctx)
	check("/Mixed", map[string]FileState{"local.txt": Always, "online.txt": Online})
	check("/", map[string]FileState{"online.txt": Online, "local.txt": Always, "Empty": Always, "Mixed": Online, "Local": Local})

	if _, err := s.Keep(ctx, "/nope"); !errors.Is(err, state.ErrNotFound) {
		t.Errorf("Keep(missing) error = %v, want %v", err, state.ErrNotFound)
	}
}

func TestKeepWithoutSpace(t *testing.T) {
	ctx := context.Background()
	s := newFilesService(t)
	s.FreeSpace = func() (int64, error) { return minFreeSpace + 99, nil }
	big := state.Item{ID: "online", ParentID: "root", Name: "online.txt", CTag: "v", Size: 100}
	if err := s.State.PutItem(ctx, big); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Keep(ctx, "/online.txt"); !errors.Is(err, ErrNoSpace) {
		t.Errorf("Keep() error = %v, want %v", err, ErrNoSpace)
	}
	if got, err := s.Files(ctx, "/"); err != nil || got["online.txt"] != Online {
		t.Errorf("Files() = %v, %v; want it left as it was", got, err)
	}

	// It fit when it was chosen, but grew on OneDrive.
	big.Size = 99
	if err := s.State.PutItem(ctx, big); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Keep(ctx, "/online.txt"); err != nil {
		t.Fatal(err)
	}
	big.Size = 100
	if err := s.State.PutItem(ctx, big); err != nil {
		t.Fatal(err)
	}
	s.downloadKept(ctx)
	if s.Cache.Has("online", "v") {
		t.Error("it was downloaded, leaving too little free space")
	}
}

// A file that is not on OneDrive yet cannot be downloaded, and need not be.
func TestKeepPending(t *testing.T) {
	ctx := context.Background()
	s := newFilesService(t)
	if err := s.State.MarkPending(ctx, "online", "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Keep(ctx, "/online.txt"); err != nil || got != (Kept{Files: 1}) {
		t.Errorf("Keep() = %+v, %v; want nothing to download", got, err)
	}
	s.downloadKept(ctx)
	if s.Cache.Has("online", "v") {
		t.Error("a file with a change to upload was downloaded")
	}
}

func TestKeepReportsFolders(t *testing.T) {
	ctx := context.Background()
	s := newFilesService(t)
	w := &filesWatcher{s: s}
	if _, err := w.changed(ctx); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func() error{
		func() error { _, err := s.Keep(ctx, "/Local"); return err }, // it was here already
		func() error { _, err := s.Free(ctx, "/Local"); return err },
	} {
		if err := change(); err != nil {
			t.Fatal(err)
		}
		got, err := w.changed(ctx)
		slices.Sort(got)
		if want := []string{"/", "/Local", "/Local/Sub"}; err != nil || !slices.Equal(got, want) {
			t.Errorf("changed() = %v, %v; want %v", got, err, want)
		}
	}
}

func TestRunKeepsFilesUpToDate(t *testing.T) {
	requireFUSE(t)
	remote := &fakeRemote{}
	ts := newTestService(t, remote)
	set := func(ctag, content string, more ...graph.DriveItem) {
		remote.set(graph.DeltaResult{
			Items:     append([]graph.DriveItem{rootItem(), fileItem("a", "a.txt", ctag, 1)}, more...),
			DeltaLink: "link",
		}, map[string]string{"a": content, "b": "new"})
	}
	set("v1", "1")
	ts.svc.CacheLimit = func() (int64, error) { return 1, nil } // kept files do not count
	ts.start(t)
	if _, err := ts.svc.Keep(context.Background(), "/"); err != nil {
		t.Fatal(err)
	}
	here := func(id, ctag string) {
		t.Helper()
		eventually(t, func() error {
			if !ts.cache.Has(id, ctag) {
				return fmt.Errorf("%s %s is not downloaded", id, ctag)
			}
			return nil
		})
	}
	here("a", "v1")
	set("v2", "2", fileItem("b", "b.txt", "v1", 3)) // edited, and another one added
	here("a", "v2")
	here("b", "v1")
	time.Sleep(100 * time.Millisecond) // several rounds of the limit
	if !ts.cache.Has("a", "v2") || !ts.cache.Has("b", "v1") {
		t.Error("the limit freed a file that is always kept")
	}
}
