package mount

import (
	"context"
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/lamelapablo/syncline/internal/cache"
	"github.com/lamelapablo/syncline/internal/graph"
	"github.com/lamelapablo/syncline/internal/state"
)

// newFilesService returns a service with this drive, where the files called
// local are downloaded:
//
//	/online.txt  /local.txt
//	/Empty/  /Mixed/{local,online}.txt  /Local/Sub/local.txt
func newFilesService(t *testing.T) *Service {
	t.Helper()
	ctx := context.Background()
	st, err := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	c := cache.New(t.TempDir(), &fakeRemote{})
	for _, it := range []state.Item{
		{ID: "root", IsFolder: true},
		{ID: "online", ParentID: "root", Name: "online.txt", CTag: "v"},
		{ID: "local", ParentID: "root", Name: "local.txt", CTag: "v"},
		{ID: "empty", ParentID: "root", Name: "Empty", IsFolder: true},
		{ID: "mixed", ParentID: "root", Name: "Mixed", IsFolder: true},
		{ID: "mixed-local", ParentID: "mixed", Name: "local.txt", CTag: "v"},
		{ID: "mixed-online", ParentID: "mixed", Name: "online.txt", CTag: "v"},
		{ID: "folder", ParentID: "root", Name: "Local", IsFolder: true},
		{ID: "sub", ParentID: "folder", Name: "Sub", IsFolder: true},
		{ID: "sub-local", ParentID: "sub", Name: "local.txt", CTag: "v"},
	} {
		if err := st.PutItem(ctx, it); err != nil {
			t.Fatal(err)
		}
		if it.Name == "local.txt" {
			if _, err := c.Get(ctx, it.ID, it.CTag); err != nil {
				t.Fatal(err)
			}
		}
	}
	return &Service{State: st, Cache: c}
}

func TestFiles(t *testing.T) {
	ctx := context.Background()
	s := newFilesService(t)
	check := func(path string, want map[string]FileState) {
		t.Helper()
		if got, err := s.Files(ctx, path); err != nil || !maps.Equal(got, want) {
			t.Errorf("Files(%s) = %v, %v; want %v", path, got, err, want)
		}
	}
	root := map[string]FileState{"online.txt": Online, "local.txt": Local, "Empty": Online, "Mixed": Online, "Local": Local}
	check("/", root)
	check("/Mixed", map[string]FileState{"local.txt": Local, "online.txt": Online})
	check("/Empty", map[string]FileState{})

	// A new version on OneDrive makes the downloaded one useless.
	if err := s.State.PutItem(ctx, state.Item{ID: "local", ParentID: "root", Name: "local.txt", CTag: "v2"}); err != nil {
		t.Fatal(err)
	}
	root["local.txt"] = Online
	check("/", root)

	// A change deep inside shows on every folder above it.
	if err := s.State.MarkPending(ctx, "sub-local", "v", time.Now()); err != nil {
		t.Fatal(err)
	}
	root["Local"] = Syncing
	check("/", root)
	check("/Local", map[string]FileState{"Sub": Syncing})
	check("/Local/Sub", map[string]FileState{"local.txt": Syncing})

	// Editors' lock files are never uploaded, so they do not wait for it.
	if err := s.State.PutItem(ctx, state.Item{ID: "local-swp", ParentID: "empty", Name: ".a.swp"}); err != nil {
		t.Fatal(err)
	}
	if err := s.State.MarkPending(ctx, "local-swp", "", time.Now()); err != nil {
		t.Fatal(err)
	}
	check("/Empty", map[string]FileState{".a.swp": Local})
	root["Empty"] = Local // no longer empty
	check("/", root)

	for _, path := range []string{"/nope", "/online.txt"} {
		if _, err := s.Files(ctx, path); !errors.Is(err, state.ErrNotFound) {
			t.Errorf("Files(%s) error = %v, want %v", path, err, state.ErrNotFound)
		}
	}
}

func TestFilesWhileDownloading(t *testing.T) {
	ctx := context.Background()
	s := newFilesService(t)
	remote := pausedRemote{paused: make(chan struct{}), resume: make(chan struct{})}
	s.Cache.Remote = remote
	done := make(chan error, 1)
	go func() { _, err := s.Cache.Get(ctx, "mixed-online", "v"); done <- err }()
	<-remote.paused
	got, err := s.Files(ctx, "/")
	if err != nil || got["Mixed"] != Syncing {
		t.Errorf("Files() = %v, %v; want Mixed syncing", got, err)
	}
	close(remote.resume)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got, err := s.Files(ctx, "/"); err != nil || got["Mixed"] != Local {
		t.Errorf("Files() = %v, %v; want Mixed local after the download", got, err)
	}
}

func TestFilesChanged(t *testing.T) {
	ctx := context.Background()
	s := newFilesService(t)
	w := &filesWatcher{s: s}
	check := func(when string, want ...string) {
		t.Helper()
		got, err := w.changed(ctx)
		slices.Sort(got)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: changed() = %v, %v; want %v", when, got, err, want)
		}
	}
	if _, err := w.changed(ctx); err != nil { // what newFilesService downloaded
		t.Fatal(err)
	}
	check("at rest")
	if err := s.State.MarkPending(ctx, "sub-local", "v", time.Now()); err != nil {
		t.Fatal(err)
	}
	check("after saving", "/", "/Local", "/Local/Sub")
	check("still waiting")
	if err := s.State.DropPending(ctx, "sub-local"); err != nil {
		t.Fatal(err)
	}
	check("after uploading", "/", "/Local", "/Local/Sub")
	if _, err := s.Free(ctx, "/local.txt"); err != nil {
		t.Fatal(err)
	}
	check("after freeing", "/")
	if _, err := s.Cache.Get(ctx, "deleted meanwhile", "v"); err != nil {
		t.Fatal(err)
	}
	check("after a deletion")
}

func TestRunReportsChangedFiles(t *testing.T) {
	requireFUSE(t)
	remote := &fakeRemote{}
	ts := newTestService(t, remote)
	item := fileItem("notes", "notes.txt", "n1", 5)
	remote.set(graph.DeltaResult{Items: []graph.DriveItem{rootItem(), item}, DeltaLink: "link"}, map[string]string{"notes": "hello"})
	got := make(chan []string, 10)
	ts.svc.WatchInterval = 10 * time.Millisecond
	ts.svc.OnFilesChanged = func(folders []string) { got <- folders }
	ts.start(t)
	if _, err := ts.cache.Get(context.Background(), "notes", "n1"); err != nil {
		t.Fatal(err)
	}
	select {
	case folders := <-got:
		if !slices.Equal(folders, []string{"/"}) {
			t.Errorf("changed folders = %v, want the root", folders)
		}
	case <-time.After(5 * time.Second):
		t.Error("nothing was reported after a download")
	}
}
