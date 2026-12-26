package mount

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/lamelapablo/syncline/internal/cache"
	"github.com/lamelapablo/syncline/internal/graph"
	"github.com/lamelapablo/syncline/internal/meta"
	"github.com/lamelapablo/syncline/internal/state"
)

// fakeRemote returns its current delta result and serves contents.
type fakeRemote struct {
	mu       sync.Mutex
	result   graph.DeltaResult
	err      error
	contents map[string]string

	uploads   int
	created   int
	largeGate chan struct{} // if set, large uploads wait for it to close
	uploadErr error
}

func (f *fakeRemote) failUploads(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.uploadErr = err
}

func (f *fakeRemote) Delta(ctx context.Context, link string) (graph.DeltaResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	result := f.result
	result.Items = slices.Clone(f.result.Items) // uploads change the original
	return result, f.err
}

func (f *fakeRemote) Download(ctx context.Context, id string, w io.Writer) (int64, error) {
	f.mu.Lock()
	content := f.contents[id]
	f.mu.Unlock()
	n, err := io.WriteString(w, content)
	return int64(n), err
}

func (f *fakeRemote) set(result graph.DeltaResult, contents map[string]string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.result, f.contents = result, contents
}

func fileItem(id, name, ctag string, size int64) graph.DriveItem {
	return graph.DriveItem{ID: id, Name: name, CTag: ctag, Size: size, File: &graph.File{},
		ParentReference: &graph.ItemReference{ID: "root"}}
}

func rootItem() graph.DriveItem {
	return graph.DriveItem{ID: "root", Root: &struct{}{}, Folder: &graph.Folder{}}
}

func requireFUSE(t *testing.T) {
	t.Helper()
	if _, err := os.Stat("/dev/fuse"); err != nil {
		t.Skip("FUSE is not available")
	}
	if _, err := exec.LookPath("fusermount3"); err != nil {
		t.Skip("fusermount3 is not installed")
	}
}

type testService struct {
	svc    *Service
	remote *fakeRemote
	cache  *cache.Cache
	dir    string
}

func newTestService(t *testing.T, remote *fakeRemote) *testService {
	t.Helper()
	st, err := state.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	c := cache.New(filepath.Join(t.TempDir(), "cache"), remote)
	dir := filepath.Join(t.TempDir(), "OneDrive")
	return &testService{
		svc: &Service{
			Dir:       dir,
			State:     st,
			Refresher: &meta.Refresher{Remote: remote, State: st},
			Cache:     c,
			Interval:  20 * time.Millisecond,
			Logger:    slog.New(slog.NewTextHandler(t.Output(), nil)),
		},
		remote: remote, cache: c, dir: dir,
	}
}

// start runs the service until the test ends and waits until it is mounted.
func (ts *testService) start(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan struct{})
	ts.svc.OnReady = func() { close(ready) }
	done := make(chan error, 1)
	go func() { done <- ts.svc.Run(ctx) }()

	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Run() returned %v after cancel, want nil", err)
		}
	})
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("Run() ended before mounting: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for the mount")
	}
}

// eventually retries check until it returns nil or time runs out.
func eventually(t *testing.T, check func() error) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		err := check()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestRunMountsAndServesFiles(t *testing.T) {
	requireFUSE(t)
	remote := &fakeRemote{}
	remote.set(graph.DeltaResult{
		Items:     []graph.DriveItem{rootItem(), fileItem("a", "a.txt", "v1", 5)},
		DeltaLink: "link-1",
	}, map[string]string{"a": "hello"})
	ts := newTestService(t, remote)

	ts.start(t)

	got, err := os.ReadFile(filepath.Join(ts.dir, "a.txt"))
	if err != nil || string(got) != "hello" {
		t.Errorf("ReadFile(a.txt) = %q, %v; want %q", got, err, "hello")
	}
}

func TestRunPicksUpRemoteChanges(t *testing.T) {
	requireFUSE(t)
	remote := &fakeRemote{}
	remote.set(graph.DeltaResult{
		Items:     []graph.DriveItem{rootItem(), fileItem("a", "a.txt", "v1", 5)},
		DeltaLink: "link-1",
	}, map[string]string{"a": "hello"})
	ts := newTestService(t, remote)
	ts.start(t)
	if _, err := os.ReadFile(filepath.Join(ts.dir, "a.txt")); err != nil {
		t.Fatal(err)
	}

	// On OneDrive: a.txt gets new content, b.txt appears.
	remote.set(graph.DeltaResult{
		Items:     []graph.DriveItem{fileItem("a", "a.txt", "v2", 7), fileItem("b", "b.txt", "w1", 3)},
		DeltaLink: "link-2",
	}, map[string]string{"a": "hello 2", "b": "new"})

	eventually(t, func() error {
		got, err := os.ReadFile(filepath.Join(ts.dir, "b.txt"))
		if err != nil || string(got) != "new" {
			return fmt.Errorf("b.txt = %q, %w; want %q", got, err, "new")
		}
		return nil
	})
	eventually(t, func() error {
		got, err := os.ReadFile(filepath.Join(ts.dir, "a.txt"))
		if err != nil || string(got) != "hello 2" {
			return fmt.Errorf("a.txt = %q, %w; want the new content", got, err)
		}
		return nil
	})
	if ts.cache.Has("a", "v1") {
		t.Error("the old version of a.txt is still cached")
	}
}

func TestRunRefusesNonEmptyFolder(t *testing.T) {
	remote := &fakeRemote{}
	ts := newTestService(t, remote)
	if err := os.MkdirAll(ts.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ts.dir, "mine.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	err := ts.svc.Run(context.Background())
	if !errors.Is(err, ErrFolderNotEmpty) {
		t.Errorf("Run() error = %v, want %v", err, ErrFolderNotEmpty)
	}
}

func TestRunFailsWithoutMetadataWhenOffline(t *testing.T) {
	offline := errors.New("network unreachable")
	remote := &fakeRemote{err: offline}
	ts := newTestService(t, remote)

	err := ts.svc.Run(context.Background())
	if !errors.Is(err, offline) {
		t.Errorf("Run() error = %v, want %v", err, offline)
	}
}

type fakeNotifier chan string

func (n fakeNotifier) FolderChanged(_ context.Context, path string) error {
	n <- path
	return errors.New("no desktop") // must not disturb anything
}

func (n fakeNotifier) Conflict(_ context.Context, name, savedAs string) error {
	n <- name + " -> " + savedAs
	return errors.New("no desktop")
}

func TestRunNotifiesChangedFolders(t *testing.T) {
	requireFUSE(t)
	remote := &fakeRemote{}
	docs := graph.DriveItem{ID: "docs", Name: "Docs", Folder: &graph.Folder{}, ParentReference: &graph.ItemReference{ID: "root"}}
	remote.set(graph.DeltaResult{Items: []graph.DriveItem{rootItem(), docs}, DeltaLink: "link-1"}, nil)
	ts := newTestService(t, remote)
	notes := make(fakeNotifier, 100)
	ts.svc.Notifier = notes
	ts.start(t)

	inDocs := fileItem("b", "b.txt", "v1", 5)
	inDocs.ParentReference = &graph.ItemReference{ID: "docs"}
	remote.set(graph.DeltaResult{Items: []graph.DriveItem{inDocs, fileItem("c", "c.txt", "v1", 5)}, DeltaLink: "link-2"}, nil)

	want := map[string]bool{ts.dir: true, filepath.Join(ts.dir, "Docs"): true}
	for range 2 {
		select {
		case got := <-notes:
			if !want[got] {
				t.Errorf("notified %q, want each of %v once", got, want)
			}
			delete(want, got)
			if _, err := os.Stat(filepath.Join(ts.dir, "Docs", "b.txt")); err != nil {
				t.Errorf("notified before the change was visible: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no notification; missing %v", want)
		}
	}
	time.Sleep(100 * time.Millisecond) // more refreshes with the same content
	if len(notes) > 0 {
		t.Errorf("notified again without changes: %q", <-notes)
	}
}
