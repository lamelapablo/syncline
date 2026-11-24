package fusefs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/lamelapablo/syncline/internal/state"
)

// fakeContents serves file contents from memory, writing them to files in
// a temporary directory as the real cache would, and counts requests.
type fakeContents struct {
	dir      string
	contents map[string]string // by item ID
	fail     error

	mu       sync.Mutex
	requests []string
}

func (f *fakeContents) Get(ctx context.Context, id, ctag string) (string, error) {
	f.mu.Lock()
	f.requests = append(f.requests, id+"@"+ctag)
	f.mu.Unlock()
	if f.fail != nil {
		return "", f.fail
	}
	path := filepath.Join(f.dir, id+"-"+ctag)
	if err := os.WriteFile(path, []byte(f.contents[id]), 0o600); err != nil {
		return "", err
	}
	return path, nil
}

var mtime = time.Date(2026, 11, 20, 14, 3, 0, 0, time.UTC)

// mountTestFS mounts a filesystem for this tree and returns the mount point:
//
//	root
//	├── Docs
//	│   └── report.pdf   (9 bytes)
//	└── notes.txt        (8 bytes)
func mountTestFS(t *testing.T, contents *fakeContents) string {
	t.Helper()
	if _, err := os.Stat("/dev/fuse"); err != nil {
		t.Skip("FUSE is not available: /dev/fuse is missing")
	}
	if _, err := exec.LookPath("fusermount3"); err != nil {
		t.Skip("FUSE is not available: fusermount3 is not installed")
	}

	ctx := context.Background()
	st, err := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	for _, it := range []state.Item{
		{ID: "root", IsFolder: true},
		{ID: "docs", ParentID: "root", Name: "Docs", IsFolder: true, ModTime: mtime},
		{ID: "report", ParentID: "docs", Name: "report.pdf", Size: 9, ModTime: mtime, CTag: "r1"},
		{ID: "notes", ParentID: "root", Name: "notes.txt", Size: 8, ModTime: mtime, CTag: "n1"},
	} {
		if err := st.PutItem(ctx, it); err != nil {
			t.Fatal(err)
		}
	}

	if contents.dir == "" {
		contents.dir = t.TempDir()
	}
	mnt := filepath.Join(t.TempDir(), "mnt")
	if err := os.Mkdir(mnt, 0o755); err != nil {
		t.Fatal(err)
	}
	server, err := Mount(ctx, mnt, &FS{State: st, Contents: contents})
	if err != nil {
		t.Fatalf("Mount() error = %v", err)
	}
	t.Cleanup(func() {
		if err := server.Unmount(); err != nil {
			t.Errorf("Unmount() error = %v", err)
		}
	})
	return mnt
}

func TestReadDir(t *testing.T) {
	mnt := mountTestFS(t, &fakeContents{})

	entries, err := os.ReadDir(mnt)
	if err != nil {
		t.Fatalf("ReadDir() error = %v", err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if want := []string{"Docs", "notes.txt"}; !slices.Equal(names, want) {
		t.Errorf("ReadDir(root) = %v, want %v", names, want)
	}
	if !entries[0].IsDir() || entries[1].IsDir() {
		t.Errorf("Docs IsDir = %v, notes.txt IsDir = %v; want true, false", entries[0].IsDir(), entries[1].IsDir())
	}

	nested, err := os.ReadDir(filepath.Join(mnt, "Docs"))
	if err != nil || len(nested) != 1 || nested[0].Name() != "report.pdf" {
		t.Errorf("ReadDir(Docs) = %v, %v; want [report.pdf]", nested, err)
	}
}

func TestStat(t *testing.T) {
	mnt := mountTestFS(t, &fakeContents{})

	info, err := os.Stat(filepath.Join(mnt, "Docs", "report.pdf"))
	if err != nil {
		t.Fatalf("Stat() error = %v", err)
	}
	if info.Size() != 9 || !info.ModTime().Equal(mtime) || info.Mode().Perm() != 0o644 || info.IsDir() {
		t.Errorf("Stat(report.pdf) = size %d, modified %v, mode %v; want 9, %v, -rw-r--r--",
			info.Size(), info.ModTime(), info.Mode(), mtime)
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		t.Errorf("owner uid = %d, want the current user %d", st.Uid, os.Getuid())
	}

	dir, err := os.Stat(filepath.Join(mnt, "Docs"))
	if err != nil || !dir.IsDir() || dir.Mode().Perm() != 0o755 {
		t.Errorf("Stat(Docs) = %v, %v; want a 0755 directory", dir, err)
	}

	if _, err := os.Stat(filepath.Join(mnt, "missing")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Stat(missing) error = %v, want not exist", err)
	}
}

func TestListingDoesNotDownload(t *testing.T) {
	contents := &fakeContents{}
	mnt := mountTestFS(t, contents)

	if _, err := os.ReadDir(filepath.Join(mnt, "Docs")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(mnt, "notes.txt")); err != nil {
		t.Fatal(err)
	}
	if len(contents.requests) != 0 {
		t.Errorf("listing and stat requested contents %v, want none", contents.requests)
	}
}

func TestReadFileFetchesContent(t *testing.T) {
	contents := &fakeContents{contents: map[string]string{"report": "Q4 report"}}
	mnt := mountTestFS(t, contents)

	got, err := os.ReadFile(filepath.Join(mnt, "Docs", "report.pdf"))
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	if string(got) != "Q4 report" {
		t.Errorf("ReadFile() = %q, want %q", got, "Q4 report")
	}
	if !slices.Equal(contents.requests, []string{"report@r1"}) {
		t.Errorf("content requests = %v, want [report@r1]", contents.requests)
	}
}

func TestReadFileUnavailable(t *testing.T) {
	mnt := mountTestFS(t, &fakeContents{fail: errors.New("offline")})

	_, err := os.ReadFile(filepath.Join(mnt, "notes.txt"))
	if !errors.Is(err, syscall.EIO) {
		t.Errorf("ReadFile() error = %v, want EIO", err)
	}
}

func TestWritesAreRejected(t *testing.T) {
	mnt := mountTestFS(t, &fakeContents{contents: map[string]string{"notes": "buy milk"}})

	if err := os.WriteFile(filepath.Join(mnt, "notes.txt"), []byte("x"), 0o644); !errors.Is(err, syscall.EROFS) {
		t.Errorf("writing an existing file: error = %v, want EROFS", err)
	}
	if err := os.WriteFile(filepath.Join(mnt, "new.txt"), []byte("x"), 0o644); !errors.Is(err, syscall.EROFS) {
		t.Errorf("creating a file: error = %v, want EROFS", err)
	}
	if err := os.Mkdir(filepath.Join(mnt, "NewFolder"), 0o755); !errors.Is(err, syscall.EROFS) {
		t.Errorf("creating a folder: error = %v, want EROFS", err)
	}
}

func TestFailMapsInterruptionsQuietly(t *testing.T) {
	var logs bytes.Buffer
	n := &node{fsys: &FS{Logger: slog.New(slog.NewTextHandler(&logs, nil))}, id: "x"}

	if got := n.fail("lookup", fmt.Errorf("query: %w", context.Canceled)); got != syscall.EINTR {
		t.Errorf("fail(canceled) = %v, want EINTR", got)
	}
	if logs.Len() != 0 {
		t.Errorf("an interrupted request was logged: %s", logs.String())
	}

	if got := n.fail("lookup", errors.New("disk I/O error")); got != syscall.EIO {
		t.Errorf("fail(other) = %v, want EIO", got)
	}
	if !strings.Contains(logs.String(), "disk I/O error") {
		t.Errorf("a real failure was not logged; logs: %q", logs.String())
	}
}
