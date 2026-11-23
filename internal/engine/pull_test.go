package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lamelapablo/syncline/internal/graph"
	"github.com/lamelapablo/syncline/internal/state"
)

// fakeRemote serves canned delta results, one per Delta call, and file
// contents by item ID.
type fakeRemote struct {
	deltas   []graph.DeltaResult
	deltaErr []error // optional error for each call, by index
	contents map[string]string
	failIDs  map[string]bool // downloads that fail

	mu         sync.Mutex // downloads run concurrently
	links      []string   // the link passed to each Delta call
	downloaded []string
}

func (f *fakeRemote) Delta(ctx context.Context, link string) (graph.DeltaResult, error) {
	call := len(f.links)
	f.links = append(f.links, link)
	if call < len(f.deltaErr) && f.deltaErr[call] != nil {
		return graph.DeltaResult{}, f.deltaErr[call]
	}
	if call >= len(f.deltas) {
		return graph.DeltaResult{}, fmt.Errorf("unexpected Delta call #%d", call+1)
	}
	return f.deltas[call], nil
}

func (f *fakeRemote) Download(ctx context.Context, id string, w io.Writer) (int64, error) {
	f.mu.Lock()
	f.downloaded = append(f.downloaded, id)
	fail := f.failIDs[id]
	f.mu.Unlock()
	if fail {
		return 0, errors.New("network unreachable")
	}
	n, err := io.WriteString(w, f.contents[id])
	return int64(n), err
}

// fakeTrash records what it was asked to trash and removes it.
type fakeTrash struct{ moved []string }

func (f *fakeTrash) Move(path string) error {
	f.moved = append(f.moved, path)
	return os.RemoveAll(path)
}

var mtime = time.Date(2026, 11, 20, 14, 3, 0, 0, time.UTC)

func rootItem() graph.DriveItem {
	return graph.DriveItem{ID: "root", Root: &struct{}{}, Folder: &graph.Folder{}}
}

func folderItem(id, parent, name string) graph.DriveItem {
	return graph.DriveItem{
		ID: id, Name: name, Folder: &graph.Folder{}, LastModified: mtime,
		ParentReference: &graph.ItemReference{ID: parent},
	}
}

func fileItem(id, parent, name, ctag string) graph.DriveItem {
	return graph.DriveItem{
		ID: id, Name: name, CTag: ctag, File: &graph.File{}, LastModified: mtime,
		ParentReference: &graph.ItemReference{ID: parent},
	}
}

func deletedItem(id string) graph.DriveItem {
	return graph.DriveItem{ID: id, Deleted: &graph.Deleted{State: "deleted"}}
}

type testEnv struct {
	engine *Engine
	remote *fakeRemote
	trash  *fakeTrash
	store  *state.Store
	root   string
}

func newTestEnv(t *testing.T, remote *fakeRemote) *testEnv {
	t.Helper()
	store, err := state.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	root := filepath.Join(t.TempDir(), "OneDrive")
	tr := &fakeTrash{}
	return &testEnv{
		engine: &Engine{Remote: remote, State: store, Trash: tr, Root: root, Workers: 3},
		remote: remote, trash: tr, store: store, root: root,
	}
}

func (e *testEnv) pull(t *testing.T) Summary {
	t.Helper()
	sum, err := e.engine.Pull(context.Background())
	if err != nil {
		t.Fatalf("Pull() error = %v", err)
	}
	return sum
}

func (e *testEnv) wantFile(t *testing.T, rel, content string) {
	t.Helper()
	path := filepath.Join(e.root, filepath.FromSlash(rel))
	data, err := os.ReadFile(path)
	if err != nil {
		t.Errorf("reading %s: %v", rel, err)
		return
	}
	if string(data) != content {
		t.Errorf("%s = %q, want %q", rel, data, content)
	}
	if info, err := os.Stat(path); err == nil && !info.ModTime().Equal(mtime) {
		t.Errorf("%s modified at %v, want %v (OneDrive's time)", rel, info.ModTime(), mtime)
	}
}

func (e *testEnv) wantMissing(t *testing.T, rel string) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(e.root, filepath.FromSlash(rel))); !os.IsNotExist(err) {
		t.Errorf("%s exists, want it gone (err = %v)", rel, err)
	}
}

// initialDelta is a drive with a folder, a nested folder and two files.
func initialDelta() graph.DeltaResult {
	return graph.DeltaResult{
		Items: []graph.DriveItem{
			rootItem(),
			folderItem("docs", "root", "Docs"),
			folderItem("work", "docs", "Work"),
			fileItem("report", "work", "report.pdf", "r1"),
			fileItem("notes", "root", "notes.txt", "n1"),
		},
		DeltaLink: "link-1",
	}
}

func initialContents() map[string]string {
	return map[string]string{"report": "quarterly numbers", "notes": "buy milk"}
}

func TestPullInitial(t *testing.T) {
	env := newTestEnv(t, &fakeRemote{deltas: []graph.DeltaResult{initialDelta()}, contents: initialContents()})

	sum := env.pull(t)

	env.wantFile(t, "Docs/Work/report.pdf", "quarterly numbers")
	env.wantFile(t, "notes.txt", "buy milk")
	want := Summary{Folders: 2, Downloaded: 2}
	if sum != want {
		t.Errorf("Summary = %+v, want %+v", sum, want)
	}
	if link, _ := env.store.DeltaLink(context.Background()); link != "link-1" {
		t.Errorf("saved delta link = %q, want link-1", link)
	}
	if env.remote.links[0] != "" {
		t.Errorf("first Delta call used link %q, want an empty one", env.remote.links[0])
	}
}

func TestPullIncremental(t *testing.T) {
	env := newTestEnv(t, &fakeRemote{
		deltas: []graph.DeltaResult{
			initialDelta(),
			{
				Items: []graph.DriveItem{
					fileItem("notes", "root", "notes.txt", "n2"),   // content changed
					folderItem("docs", "root", "Documents"),        // renamed
					fileItem("report", "work", "report.pdf", "r1"), // unchanged content
					fileItem("new", "work", "plan.txt", "p1"),      // added
				},
				DeltaLink: "link-2",
			},
		},
		contents: initialContents(),
	})
	env.pull(t)
	env.remote.contents["notes"] = "buy oat milk"
	env.remote.contents["new"] = "step 1"
	env.remote.downloaded = nil

	sum := env.pull(t)

	if env.remote.links[1] != "link-1" {
		t.Errorf("second Delta call used link %q, want the saved link-1", env.remote.links[1])
	}
	env.wantFile(t, "notes.txt", "buy oat milk")
	env.wantFile(t, "Documents/Work/report.pdf", "quarterly numbers")
	env.wantFile(t, "Documents/Work/plan.txt", "step 1")
	env.wantMissing(t, "Docs")

	slices.Sort(env.remote.downloaded)
	if !slices.Equal(env.remote.downloaded, []string{"new", "notes"}) {
		t.Errorf("downloaded %v, want only the changed and new files", env.remote.downloaded)
	}
	want := Summary{Downloaded: 2, Moved: 1}
	if sum != want {
		t.Errorf("Summary = %+v, want %+v", sum, want)
	}
}

func TestPullDeletionsGoToTrash(t *testing.T) {
	env := newTestEnv(t, &fakeRemote{
		deltas: []graph.DeltaResult{
			initialDelta(),
			{
				Items:     []graph.DriveItem{deletedItem("docs"), deletedItem("never-seen")},
				DeltaLink: "link-2",
			},
		},
		contents: initialContents(),
	})
	env.pull(t)

	sum := env.pull(t)

	wantTrashed := []string{filepath.Join(env.root, "Docs")}
	if !slices.Equal(env.trash.moved, wantTrashed) {
		t.Errorf("trashed %v, want %v", env.trash.moved, wantTrashed)
	}
	if _, err := env.store.Item(context.Background(), "report"); !errors.Is(err, state.ErrNotFound) {
		t.Errorf("state still has a file inside the deleted folder (err = %v)", err)
	}
	env.wantFile(t, "notes.txt", "buy milk")
	if sum != (Summary{Trashed: 1}) {
		t.Errorf("Summary = %+v, want 1 trashed", sum)
	}
}

func TestPullFailedDownloadIsRetried(t *testing.T) {
	remote := &fakeRemote{
		deltas:   []graph.DeltaResult{initialDelta(), initialDelta()},
		contents: initialContents(),
		failIDs:  map[string]bool{"report": true},
	}
	env := newTestEnv(t, remote)

	sum, err := env.engine.Pull(context.Background())

	if err == nil || !strings.Contains(err.Error(), "network unreachable") {
		t.Errorf("Pull() error = %v, want the download error", err)
	}
	if sum.Failed != 1 || sum.Downloaded != 1 {
		t.Errorf("Summary = %+v, want 1 downloaded and 1 failed", sum)
	}
	env.wantFile(t, "notes.txt", "buy milk")
	env.wantMissing(t, "Docs/Work/report.pdf")
	if link, _ := env.store.DeltaLink(context.Background()); link != "" {
		t.Errorf("delta link advanced to %q despite a failure; the changes would be lost", link)
	}

	// Next run: the same changes are replayed and only the missing file is fetched.
	remote.failIDs = nil
	remote.downloaded = nil
	env.pull(t)

	env.wantFile(t, "Docs/Work/report.pdf", "quarterly numbers")
	if !slices.Equal(remote.downloaded, []string{"report"}) {
		t.Errorf("retry downloaded %v, want only report", remote.downloaded)
	}
}

func TestPullResyncWhenLinkExpires(t *testing.T) {
	remote := &fakeRemote{
		deltas:   []graph.DeltaResult{initialDelta(), {}, initialDelta()},
		deltaErr: []error{nil, fmt.Errorf("delta: %w", graph.ErrResyncRequired)},
		contents: initialContents(),
	}
	env := newTestEnv(t, remote)
	env.pull(t)
	remote.downloaded = nil

	env.pull(t)

	if !slices.Equal(remote.links, []string{"", "link-1", ""}) {
		t.Errorf("Delta links = %q, want a fresh start after the resync error", remote.links)
	}
	if len(remote.downloaded) != 0 {
		t.Errorf("resync downloaded %v again, want nothing (content unchanged)", remote.downloaded)
	}
}

func TestPullRejectsUnsafeNames(t *testing.T) {
	env := newTestEnv(t, &fakeRemote{
		deltas: []graph.DeltaResult{{
			Items: []graph.DriveItem{
				rootItem(),
				fileItem("evil", "root", "../escape.txt", "e1"),
				fileItem("dots", "root", "..", "d1"),
				fileItem("ok", "root", "fine.txt", "f1"),
			},
			DeltaLink: "link-1",
		}},
		contents: map[string]string{"evil": "x", "dots": "x", "ok": "fine"},
	})

	sum, err := env.engine.Pull(context.Background())

	if err == nil {
		t.Error("Pull() error = nil, want errors for the unsafe names")
	}
	if sum.Failed != 2 || sum.Downloaded != 1 {
		t.Errorf("Summary = %+v, want 2 failed and 1 downloaded", sum)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(env.root), "escape.txt")); !os.IsNotExist(err) {
		t.Error("a file was written outside the sync folder")
	}
	env.wantFile(t, "fine.txt", "fine")
}

func TestPullLeavesNoTemporaryFiles(t *testing.T) {
	env := newTestEnv(t, &fakeRemote{
		deltas:   []graph.DeltaResult{initialDelta()},
		contents: initialContents(),
		failIDs:  map[string]bool{"notes": true},
	})

	_, _ = env.engine.Pull(context.Background())

	err := filepath.WalkDir(env.root, func(path string, d os.DirEntry, err error) error {
		if err == nil && strings.HasPrefix(d.Name(), tempPrefix) {
			t.Errorf("temporary file left behind: %s", path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestPullChangedFileRetriedAfterFailure(t *testing.T) {
	changed := graph.DeltaResult{
		Items:     []graph.DriveItem{fileItem("notes", "root", "notes.txt", "n2")},
		DeltaLink: "link-2",
	}
	remote := &fakeRemote{
		deltas:   []graph.DeltaResult{initialDelta(), changed, changed},
		contents: initialContents(),
	}
	env := newTestEnv(t, remote)
	env.pull(t)

	// The new version exists, but downloading it fails.
	remote.contents["notes"] = "buy oat milk"
	remote.failIDs = map[string]bool{"notes": true}
	if _, err := env.engine.Pull(context.Background()); err == nil {
		t.Fatal("Pull() error = nil, want the download error")
	}
	env.wantFile(t, "notes.txt", "buy milk") // the old version is untouched

	// The local file still exists with old content, so only the cTag can
	// tell that it is stale: it must not have been updated.
	remote.failIDs = nil
	env.pull(t)
	env.wantFile(t, "notes.txt", "buy oat milk")
}
