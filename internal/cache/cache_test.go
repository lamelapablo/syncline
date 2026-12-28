package cache

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// fakeRemote serves content by item ID and counts downloads. If gate is
// set, each download waits until it is closed.
type fakeRemote struct {
	mu       sync.Mutex
	contents map[string]string
	fail     error
	gate     chan struct{}
	calls    atomic.Int32
}

func (f *fakeRemote) Download(ctx context.Context, id string, w io.Writer) (int64, error) {
	f.calls.Add(1)
	if f.gate != nil {
		select {
		case <-f.gate:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	f.mu.Lock()
	content, fail := f.contents[id], f.fail
	f.mu.Unlock()
	if fail != nil {
		return 0, fail
	}
	n, err := io.WriteString(w, content)
	return int64(n), err
}

func (f *fakeRemote) set(id, content string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.contents[id] = content
}

func newTestCache(t *testing.T, remote *fakeRemote) *Cache {
	t.Helper()
	return New(filepath.Join(t.TempDir(), "cache"), remote)
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	return string(data)
}

func TestGetDownloadsOnce(t *testing.T) {
	remote := &fakeRemote{contents: map[string]string{"a": "hello"}}
	c := newTestCache(t, remote)
	ctx := context.Background()

	for range 3 {
		path, err := c.Get(ctx, "a", "v1")
		if err != nil {
			t.Fatalf("Get() error = %v", err)
		}
		if got := readFile(t, path); got != "hello" {
			t.Errorf("cached content = %q, want %q", got, "hello")
		}
	}
	if n := remote.calls.Load(); n != 1 {
		t.Errorf("downloads = %d, want 1", n)
	}
	if !c.Has("a", "v1") || c.Has("a", "v2") {
		t.Errorf("Has: v1 = %v, v2 = %v; want true, false", c.Has("a", "v1"), c.Has("a", "v2"))
	}
}

func TestGetNewVersionReplacesOld(t *testing.T) {
	remote := &fakeRemote{contents: map[string]string{"a": "old"}}
	c := newTestCache(t, remote)
	ctx := context.Background()

	oldPath, err := c.Get(ctx, "a", "v1")
	if err != nil {
		t.Fatal(err)
	}
	remote.set("a", "new")
	newPath, err := c.Get(ctx, "a", "v2")
	if err != nil {
		t.Fatalf("Get(v2) error = %v", err)
	}

	if got := readFile(t, newPath); got != "new" {
		t.Errorf("new version = %q, want %q", got, "new")
	}
	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Errorf("old version still cached at %s", oldPath)
	}
}

func TestGetConcurrentCallersShareOneDownload(t *testing.T) {
	remote := &fakeRemote{contents: map[string]string{"a": "shared"}, gate: make(chan struct{})}
	c := newTestCache(t, remote)

	var wg sync.WaitGroup
	paths := make([]string, 10)
	for i := range paths {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p, err := c.Get(context.Background(), "a", "v1")
			if err != nil {
				t.Errorf("Get() error = %v", err)
			}
			paths[i] = p
		}()
	}
	close(remote.gate) // let the download finish once everyone is waiting or about to
	wg.Wait()

	if n := remote.calls.Load(); n != 1 {
		t.Errorf("downloads = %d, want 1 shared by all callers", n)
	}
	for _, p := range paths {
		if p != paths[0] {
			t.Errorf("callers got different paths: %q and %q", p, paths[0])
		}
	}
}

// A caller may see that the file is missing just before another one finishes
// downloading it.
func TestJoinAfterTheDownloadFinished(t *testing.T) {
	c := newTestCache(t, &fakeRemote{contents: map[string]string{"a": "shared"}})
	path, err := c.Get(context.Background(), "a", "v1")
	if err != nil {
		t.Fatal(err)
	}

	dl, first := c.join("a", path)
	if first {
		t.Fatal("join() starts another download, want the finished one")
	}
	select {
	case <-dl.done:
	default:
		t.Error("join() returned a download in progress, want a finished one")
	}
}

func TestGetFailureIsNotCached(t *testing.T) {
	remote := &fakeRemote{contents: map[string]string{"a": "data"}, fail: errors.New("offline")}
	c := newTestCache(t, remote)
	ctx := context.Background()

	if _, err := c.Get(ctx, "a", "v1"); err == nil || !strings.Contains(err.Error(), "offline") {
		t.Fatalf("Get() error = %v, want the download error", err)
	}
	if c.Has("a", "v1") {
		t.Error("a failed download is reported as cached")
	}
	assertNoTempFiles(t, c.Dir)

	remote.mu.Lock()
	remote.fail = nil
	remote.mu.Unlock()
	path, err := c.Get(ctx, "a", "v1")
	if err != nil {
		t.Fatalf("retry Get() error = %v", err)
	}
	if got := readFile(t, path); got != "data" {
		t.Errorf("content after retry = %q, want %q", got, "data")
	}
}

func TestRemove(t *testing.T) {
	remote := &fakeRemote{contents: map[string]string{"a": "data"}}
	c := newTestCache(t, remote)
	ctx := context.Background()
	if _, err := c.Get(ctx, "a", "v1"); err != nil {
		t.Fatal(err)
	}

	if err := c.Remove("a"); err != nil {
		t.Fatalf("Remove() error = %v", err)
	}
	if c.Has("a", "v1") {
		t.Error("content still cached after Remove")
	}
	if err := c.Remove("never-cached"); err != nil {
		t.Errorf("Remove() of an unknown item error = %v, want nil", err)
	}
}

func TestGetWaiterHonorsItsContext(t *testing.T) {
	remote := &fakeRemote{contents: map[string]string{"a": "slow"}, gate: make(chan struct{})}
	c := newTestCache(t, remote)

	// The first caller starts a download that will not finish yet.
	firstDone := make(chan struct{})
	go func() {
		defer close(firstDone)
		_, _ = c.Get(context.Background(), "a", "v1")
	}()
	for remote.calls.Load() == 0 {
		runtime.Gosched() // wait until the download is in flight
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Get(ctx, "a", "v1"); !errors.Is(err, context.Canceled) {
		t.Errorf("Get() with a canceled context error = %v, want %v", err, context.Canceled)
	}

	close(remote.gate)
	<-firstDone
}

func assertNoTempFiles(t *testing.T, dir string) {
	t.Helper()
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err == nil && strings.HasPrefix(d.Name(), tempPrefix) {
			t.Errorf("temporary file left behind: %s", path)
		}
		return nil
	})
}

func TestAdopt(t *testing.T) {
	remote := &fakeRemote{contents: map[string]string{"a": "old"}}
	c := newTestCache(t, remote)
	ctx := context.Background()
	if _, err := c.Get(ctx, "a", "v1"); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "local")
	if err := os.WriteFile(src, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := c.Adopt("a", "v2", src); err != nil {
		t.Fatalf("Adopt() error = %v", err)
	}

	path, err := c.Get(ctx, "a", "v2")
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if got := readFile(t, path); got != "new" {
		t.Errorf("content = %q, want the adopted one", got)
	}
	if n := remote.calls.Load(); n != 1 {
		t.Errorf("downloads = %d, want only the first version's", n)
	}
	if c.Has("a", "v1") {
		t.Error("the old version is still cached")
	}
	if _, err := os.Stat(src); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("source still exists (%v), want it moved", err)
	}
}
