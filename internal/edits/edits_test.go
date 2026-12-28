package edits

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lamelapablo/syncline/internal/cache"
	"github.com/lamelapablo/syncline/internal/graph"
	"github.com/lamelapablo/syncline/internal/state"
)

var (
	ctx   = context.Background()
	mtime = time.Date(2026, 11, 20, 14, 3, 0, 0, time.UTC)
)

// fakeDrive is an in-memory OneDrive. Every upload gets a new cTag.
type fakeDrive struct {
	items    map[string]graph.DriveItem
	contents map[string]string
	fail     error
	uploads  int
	onUpload func() // runs in the middle of an upload

	// Upload sessions, with fragments of 4 bytes.
	sessions   map[string]*fakeSession
	started    int
	cancelErr  error
	onFragment func(n int) error // runs before fragment n is stored
	fragments  int
	canceled   int

	dateErr error

	// alter, if set, returns what is stored instead of the content of upload n.
	alter func(n int, content string) string
}

type fakeSession struct {
	id, parent, name string // id is empty for a new file
	data             []byte
}

func (d *fakeDrive) startSession(s fakeSession) (string, error) {
	if d.sessions == nil {
		d.sessions = map[string]*fakeSession{}
	}
	d.started++
	uploadURL := fmt.Sprintf("session-%d", d.started)
	d.sessions[uploadURL] = &s
	return uploadURL, nil
}

func (d *fakeDrive) StartCreate(_ context.Context, parent, name string) (string, error) {
	if d.taken(parent, name) {
		return "", &graph.APIError{StatusCode: http.StatusConflict}
	}
	return d.startSession(fakeSession{parent: parent, name: name})
}

func (d *fakeDrive) StartReplace(_ context.Context, id string) (string, error) {
	return d.startSession(fakeSession{id: id})
}

func (d *fakeDrive) CancelSession(_ context.Context, uploadURL string) error {
	if d.cancelErr != nil {
		return d.cancelErr
	}
	if d.sessions[uploadURL] == nil {
		return graph.ErrSessionExpired
	}
	d.canceled++
	delete(d.sessions, uploadURL)
	return nil
}

func (d *fakeDrive) SendSession(ctx context.Context, uploadURL string, r io.ReaderAt, size int64, before func(int64, bool) error) (graph.DriveItem, error) {
	s := d.sessions[uploadURL]
	if s == nil {
		return graph.DriveItem{}, graph.ErrSessionExpired
	}
	for {
		offset := int64(len(s.data))
		n := min(4, size-offset)
		if err := before(offset, offset+n == size); err != nil {
			return graph.DriveItem{}, err
		}
		d.fragments++
		if d.onFragment != nil {
			if err := d.onFragment(d.fragments); err != nil {
				return graph.DriveItem{}, err
			}
		}
		buf := make([]byte, n)
		if _, err := r.ReadAt(buf, offset); err != nil && !errors.Is(err, io.EOF) {
			return graph.DriveItem{}, err
		}
		if s.data = append(s.data, buf...); int64(len(s.data)) < size {
			continue
		}
		delete(d.sessions, uploadURL)
		content := strings.NewReader(string(s.data))
		if s.id != "" {
			return d.ReplaceFile(ctx, s.id, content, size)
		}
		return d.CreateFile(ctx, s.parent, s.name, content, size)
	}
}

// SetModTime gives the item a new cTag as well, as some accounts may do.
func (d *fakeDrive) SetModTime(_ context.Context, id, cTag string, date time.Time) (graph.DriveItem, error) {
	it := d.items[id]
	if d.dateErr != nil {
		return graph.DriveItem{}, d.dateErr
	}
	if it.CTag != cTag {
		return graph.DriveItem{}, &graph.APIError{StatusCode: http.StatusPreconditionFailed}
	}
	it.LastModified = date.Truncate(time.Second)
	it.CTag += "-dated"
	d.items[id] = it
	return it, nil
}

func (d *fakeDrive) put(id, parent, name, ctag, content string) {
	d.items[id] = graph.DriveItem{ID: id, Name: name, CTag: ctag, Size: int64(len(content)),
		File: &graph.File{}, LastModified: mtime, ParentReference: &graph.ItemReference{ID: parent}}
	d.contents[id] = content
}

func (d *fakeDrive) Download(_ context.Context, id string, w io.Writer) (int64, error) {
	n, err := io.WriteString(w, d.contents[id])
	return int64(n), err
}

func (d *fakeDrive) Item(_ context.Context, id string) (graph.DriveItem, error) {
	if d.fail != nil {
		return graph.DriveItem{}, d.fail
	}
	it, ok := d.items[id]
	if !ok {
		return graph.DriveItem{}, &graph.APIError{StatusCode: http.StatusNotFound}
	}
	return it, nil
}

func (d *fakeDrive) receive(id, parent, name string, r io.Reader) (graph.DriveItem, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return graph.DriveItem{}, err
	}
	d.uploads++
	content := string(data)
	if d.alter != nil {
		content = d.alter(d.uploads, content)
	}
	d.put(id, parent, name, "up-"+string(rune('0'+d.uploads)), content)
	var hash graph.QuickXor
	_, _ = hash.Write([]byte(content))
	d.items[id].File.Hashes.QuickXorHash = hash.Sum()
	if d.onUpload != nil {
		d.onUpload()
	}
	return d.items[id], nil
}

func (d *fakeDrive) ReplaceFile(_ context.Context, id string, r io.Reader, _ int64) (graph.DriveItem, error) {
	it := d.items[id]
	return d.receive(id, it.ParentReference.ID, it.Name, r)
}

// taken reports whether a file has the name. Like OneDrive, it counts the empty
// file that stands for an unfinished upload.
func (d *fakeDrive) taken(parent, name string) bool {
	for _, s := range d.sessions {
		if s.id == "" && s.parent == parent && s.name == name {
			return true
		}
	}
	for _, it := range d.items {
		if it.Name == name && it.ParentReference != nil && it.ParentReference.ID == parent {
			return true
		}
	}
	return false
}

func (d *fakeDrive) CreateFile(_ context.Context, parent, name string, r io.Reader, _ int64) (graph.DriveItem, error) {
	if _, ok := d.items[parent]; !ok {
		return graph.DriveItem{}, &graph.APIError{StatusCode: http.StatusNotFound}
	}
	if d.taken(parent, name) {
		return graph.DriveItem{}, &graph.APIError{StatusCode: http.StatusConflict}
	}
	return d.receive("id-of-"+name, parent, name, r)
}

func (d *fakeDrive) CreateFolder(_ context.Context, parent, name string) (graph.DriveItem, error) {
	if d.fail != nil {
		return graph.DriveItem{}, d.fail
	}
	id := "id-of-" + name
	d.items[id] = graph.DriveItem{ID: id, Name: name, Folder: &graph.Folder{}, ParentReference: &graph.ItemReference{ID: parent}}
	return d.items[id], nil
}

func (d *fakeDrive) Move(_ context.Context, id, parent, name string) (graph.DriveItem, error) {
	if d.fail != nil {
		return graph.DriveItem{}, d.fail
	}
	it := d.items[id]
	it.Name, it.ParentReference = name, &graph.ItemReference{ID: parent}
	d.items[id] = it
	return it, nil
}

func (d *fakeDrive) Delete(_ context.Context, id, ctag string) error {
	if d.fail != nil {
		return d.fail
	}
	it, ok := d.items[id]
	if !ok {
		return &graph.APIError{StatusCode: http.StatusNotFound}
	}
	if ctag != "" && ctag != it.CTag {
		return &graph.APIError{StatusCode: http.StatusPreconditionFailed}
	}
	delete(d.items, id)
	return nil
}

// named returns the content of the drive's file with the given parent and
// name, or "(none)".
func (d *fakeDrive) named(parent, name string) string {
	for id, it := range d.items {
		if it.Name == name && it.ParentReference != nil && it.ParentReference.ID == parent {
			return d.contents[id]
		}
	}
	return "(none)"
}

type fixture struct {
	edits *Edits
	up    *Uploader
	drive *fakeDrive
	state *state.Store
	cache *cache.Cache
	now   time.Time
}

// newFixture starts with root/Docs/notes.txt containing "buy milk", both on
// the drive and in the state.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	st, err := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	d := &fakeDrive{items: map[string]graph.DriveItem{}, contents: map[string]string{}}
	d.items["root"] = graph.DriveItem{ID: "root"}
	d.items["docs"] = graph.DriveItem{ID: "docs", Name: "Docs", ParentReference: &graph.ItemReference{ID: "root"}}
	d.put("notes", "docs", "notes.txt", "n1", "buy milk")
	for _, it := range []state.Item{
		{ID: "root", IsFolder: true},
		{ID: "docs", ParentID: "root", Name: "Docs", IsFolder: true},
		{ID: "notes", ParentID: "docs", Name: "notes.txt", Size: 8, CTag: "n1", ModTime: mtime},
	} {
		if err := st.PutItem(ctx, it); err != nil {
			t.Fatal(err)
		}
	}

	f := &fixture{drive: d, state: st, now: time.Date(2026, 12, 25, 10, 0, 0, 0, time.Local)}
	f.cache = cache.New(filepath.Join(t.TempDir(), "cache"), d)
	f.edits = f.open(t, filepath.Join(t.TempDir(), "edits"))
	f.up = &Uploader{Edits: f.edits, Remote: d, Delay: 2 * time.Second, LargeFile: 20}
	return f
}

func (f *fixture) open(t *testing.T, dir string) *Edits {
	t.Helper()
	e, err := Open(ctx, Config{Dir: dir, State: f.state, Cache: f.cache, Remote: f.drive, Now: func() time.Time { return f.now }})
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { _ = e.Close() }) // closing twice is harmless
	return e
}

// reopen starts over with the same folder, as a new run of Syncline would.
func (f *fixture) reopen(t *testing.T) {
	t.Helper()
	if err := f.edits.Close(); err != nil {
		t.Fatal(err)
	}
	f.edits = f.open(t, f.edits.cfg.Dir)
	f.up.Edits = f.edits
}

func (f *fixture) openWrite(t *testing.T, id string) *Handle {
	t.Helper()
	h, err := f.edits.OpenWrite(ctx, id)
	if err != nil {
		t.Fatalf("OpenWrite(%s) error = %v", id, err)
	}
	return h
}

// save replaces the file's content, as an editor would.
func (f *fixture) save(t *testing.T, id, content string) {
	t.Helper()
	h := f.openWrite(t, id)
	if err := h.Truncate(0); err != nil {
		t.Fatal(err)
	}
	if _, err := h.WriteAt([]byte(content), 0); err != nil {
		t.Fatal(err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
}

// push uploads what is due once the delay has passed.
func (f *fixture) push(t *testing.T) {
	t.Helper()
	f.now = f.now.Add(3 * time.Second)
	if err := errors.Join(f.up.Push(ctx, Small), f.up.Push(ctx, Large)); err != nil {
		t.Fatalf("Push() error = %v", err)
	}
}

func (f *fixture) pending(t *testing.T) []state.Pending {
	t.Helper()
	p, err := f.state.AllPending(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// local returns the content of the working copy, or "" if there is none.
func (f *fixture) local(t *testing.T, id string) string {
	t.Helper()
	file, err := f.edits.OpenRead(id)
	if err != nil {
		t.Fatal(err)
	}
	if file == nil {
		return ""
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(file)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestSaveKeepsChangeLocallyUntilPushed(t *testing.T) {
	f := newFixture(t)
	f.save(t, "notes", "buy bread")

	if got := f.local(t, "notes"); got != "buy bread" {
		t.Errorf("working copy = %q, want the new content", got)
	}
	if info, err := f.edits.Item(ctx, "notes"); err != nil || info.Size != 9 {
		t.Errorf("Item() = %v, %v; want the new size", info, err)
	}
	if got := f.drive.contents["notes"]; got != "buy milk" {
		t.Errorf("drive = %q before the delay, want it untouched", got)
	}
	if p := f.pending(t); len(p) != 1 || p[0].BaseCTag != "n1" {
		t.Errorf("pending = %+v, want notes based on n1", p)
	}
}

func TestOpenWithoutWritingChangesNothing(t *testing.T) {
	f := newFixture(t)
	h := f.openWrite(t, "notes")
	if info, err := f.edits.Item(ctx, "notes"); err != nil || !info.ModTime.Equal(mtime) {
		t.Errorf("Item() = %v, %v; want OneDrive's modification time", info, err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	if p := f.pending(t); len(p) != 0 {
		t.Errorf("pending = %+v, want none", p)
	}
	if r, err := f.edits.OpenRead("notes"); r != nil || err != nil {
		t.Error("an unchanged working copy was kept")
	}
}

func TestPushReplacesUnchangedRemote(t *testing.T) {
	f := newFixture(t)
	f.save(t, "notes", "buy bread")

	if err := f.up.Push(ctx, Small); err != nil || f.drive.uploads != 0 {
		t.Fatalf("Push() right after saving: %v, %d uploads; want it to wait", err, f.drive.uploads)
	}
	f.push(t)

	if got := f.drive.contents["notes"]; got != "buy bread" {
		t.Errorf("drive = %q, want the local content", got)
	}
	if p := f.pending(t); len(p) != 0 {
		t.Errorf("pending = %+v, want none", p)
	}
	it, err := f.state.Item(ctx, "notes")
	if err != nil || it.CTag != "up-1-dated" || it.Size != 9 || it.Name != "notes.txt" || it.ParentID != "docs" {
		t.Errorf("state = %+v, %v; want the uploaded version", it, err)
	}
	if !f.cache.Has("notes", "up-1-dated") {
		t.Error("the uploaded content is not in the cache; it would be downloaded again")
	}
}

func TestPushConflictKeepsBoth(t *testing.T) {
	f := newFixture(t)
	f.save(t, "notes", "mine")
	f.drive.put("notes", "docs", "notes.txt", "n2", "theirs")

	f.push(t)

	const name = "notes (conflict 2026-12-25).txt"
	if got := f.drive.contents["notes"]; got != "theirs" {
		t.Errorf("notes.txt on the drive = %q, want the remote version kept", got)
	}
	if got := f.drive.contents["id-of-"+name]; got != "mine" {
		t.Errorf("%s = %q, want the local version", name, got)
	}
	if it, err := f.state.Child(ctx, "docs", name); err != nil || it.Size != 4 {
		t.Errorf("Child(%s) = %+v, %v; want it listed at once", name, it, err)
	}
	if it, _ := f.state.Item(ctx, "notes"); it.CTag != "n2" {
		t.Errorf("notes cTag = %q, want the remote version's", it.CTag)
	}
	if p := f.pending(t); len(p) != 0 {
		t.Errorf("pending = %+v, want none", p)
	}
	if got := f.local(t, "notes"); got != "" {
		t.Errorf("working copy = %q, want none so the remote version shows", got)
	}

	// A second conflict on the same day must not touch the first copy.
	f.save(t, "notes", "mine again")
	f.drive.put("notes", "docs", "notes.txt", "n3", "theirs again")
	f.push(t)
	if got := f.drive.contents["id-of-notes (conflict 2026-12-25 2).txt"]; got != "mine again" {
		t.Errorf("second conflict copy = %q, want %q", got, "mine again")
	}
}

func TestPushRecreatesFileDeletedOnOneDrive(t *testing.T) {
	for _, tt := range []struct {
		name       string
		deleted    []string
		wantParent string
	}{
		{"file deleted", []string{"notes"}, "docs"},
		{"folder deleted too", []string{"notes", "docs"}, "root"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			f.save(t, "notes", "mine")
			for _, id := range tt.deleted {
				delete(f.drive.items, id)
			}
			f.push(t)

			it, err := f.state.Child(ctx, tt.wantParent, "notes.txt")
			if err != nil || f.drive.contents[it.ID] != "mine" {
				t.Errorf("notes.txt in %s = %+v, %v; want the local version", tt.wantParent, it, err)
			}
			if _, err := f.state.Item(ctx, "notes"); !errors.Is(err, state.ErrNotFound) {
				t.Errorf("old item error = %v, want it gone", err)
			}
		})
	}
}

func TestSavedAgainDuringUpload(t *testing.T) {
	f := newFixture(t)
	f.save(t, "notes", "first")
	f.drive.onUpload = func() {
		f.drive.onUpload = nil
		f.save(t, "notes", "second")
	}
	f.push(t)

	if got := f.local(t, "notes"); got != "second" {
		t.Fatalf("working copy = %q, want the newer save kept", got)
	}
	f.push(t)

	// Our own first upload must not look like someone else's change.
	if got := f.drive.contents["notes"]; got != "second" {
		t.Errorf("drive = %q, want %q", got, "second")
	}
	if len(f.drive.items) != 3 {
		t.Errorf("drive has %d items, want no conflict copy", len(f.drive.items))
	}
}

func TestOpenedDuringUploadThenWritten(t *testing.T) {
	f := newFixture(t)
	f.save(t, "notes", "first")
	var h *Handle
	f.drive.onUpload = func() { f.drive.onUpload = nil; h = f.openWrite(t, "notes") }
	f.push(t)

	if _, err := h.WriteAt([]byte("FIRST"), 0); err != nil {
		t.Fatal(err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	path, err := f.cache.Get(ctx, "notes", "up-1")
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != "first" {
		t.Errorf("cached up-1 = %q, want it untouched by the later write", data)
	}
	f.push(t)
	if got := f.drive.contents["notes"]; got != "FIRST" || len(f.drive.items) != 3 {
		t.Errorf("drive = %q with %d items, want the later write and no conflict", got, len(f.drive.items))
	}
}

func TestPushSkipsFilesBeingWritten(t *testing.T) {
	f := newFixture(t)
	h := f.openWrite(t, "notes")
	if _, err := h.WriteAt([]byte("half"), 0); err != nil {
		t.Fatal(err)
	}
	f.push(t)
	if f.drive.uploads != 0 {
		t.Error("uploaded a file that is still open for writing")
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	f.push(t)
	if got := f.drive.contents["notes"]; got != "halfmilk" {
		t.Errorf("drive = %q, want %q", got, "halfmilk")
	}
}

func TestPushFailureKeepsChange(t *testing.T) {
	f := newFixture(t)
	f.save(t, "notes", "mine")
	f.drive.fail = errors.New("offline")
	f.now = f.now.Add(3 * time.Second)

	if err := f.up.Push(ctx, Small); !errors.Is(err, f.drive.fail) {
		t.Errorf("Push() error = %v, want %v", err, f.drive.fail)
	}
	if f.local(t, "notes") != "mine" || len(f.pending(t)) != 1 {
		t.Error("the local change was lost after a failed upload")
	}
}

func TestReopenResumesAndCleansUp(t *testing.T) {
	f := newFixture(t)
	f.save(t, "notes", "mine")
	dir := f.edits.cfg.Dir
	if err := os.WriteFile(filepath.Join(dir, tempPrefix+"left"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	f.reopen(t)

	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 {
		t.Errorf("edits folder = %v, %v; want only the lock and the pending file", entries, err)
	}
	f.push(t)
	if got := f.drive.contents["notes"]; got != "mine" {
		t.Errorf("drive = %q, want the change made before the crash", got)
	}
}

func TestWriteOverLimit(t *testing.T) {
	f := newFixture(t)
	h := f.openWrite(t, "notes")
	defer func() { _ = h.Close() }()
	if _, err := h.WriteAt([]byte("x"), graph.MaxFileSize); !errors.Is(err, graph.ErrTooLarge) {
		t.Errorf("WriteAt(limit) error = %v, want %v", err, graph.ErrTooLarge)
	}
	if err := h.Truncate(graph.MaxFileSize + 1); !errors.Is(err, graph.ErrTooLarge) {
		t.Errorf("Truncate(limit+1) error = %v, want %v", err, graph.ErrTooLarge)
	}
}

func TestConflictName(t *testing.T) {
	for _, tt := range []struct {
		name    string
		attempt int
		want    string
	}{
		{"notes.txt", 1, "notes (conflict 2026-12-25).txt"},
		{"notes.txt", 2, "notes (conflict 2026-12-25 2).txt"},
		{"README", 1, "README (conflict 2026-12-25)"},
		{".bashrc", 1, ".bashrc (conflict 2026-12-25)"},
	} {
		if got := conflictName(tt.name, time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC), tt.attempt); got != tt.want {
			t.Errorf("conflictName(%q, %d) = %q, want %q", tt.name, tt.attempt, got, tt.want)
		}
	}
}

func TestWorkingCopyNamesAreSafe(t *testing.T) {
	f := newFixture(t)
	path := f.edits.path("../../x")
	if filepath.Dir(path) != f.edits.cfg.Dir || slices.Contains(strings.Split(path, "/"), "..") {
		t.Errorf("path = %q, want it inside %q", path, f.edits.cfg.Dir)
	}
}

func TestReopenWithoutRecordKeepsTheFile(t *testing.T) {
	f := newFixture(t)
	f.save(t, "notes", "mine")
	p := f.pending(t)[0]
	// As if state.db had been deleted: nothing says what this file is.
	if _, err := f.state.ClearPending(ctx, p.ItemID, p.Revision); err != nil {
		t.Fatal(err)
	}

	f.reopen(t)
	f.reopen(t) // and it stays on later runs

	found, err := filepath.Glob(filepath.Join(f.edits.cfg.Dir, recoveredPrefix+"*"))
	if err != nil || len(found) != 1 {
		t.Fatalf("recovered files = %v, %v; want one", found, err)
	}
	if data, _ := os.ReadFile(found[0]); string(data) != "mine" {
		t.Errorf("recovered content = %q, want %q", data, "mine")
	}
}

func TestOpenTwiceIsRefused(t *testing.T) {
	f := newFixture(t)
	// A second Syncline would take the first one's files for leftovers.
	_, err := Open(ctx, f.edits.cfg)
	if !errors.Is(err, ErrInUse) {
		t.Errorf("Open() error = %v, want %v", err, ErrInUse)
	}
}

// swappingCache runs hook once after handing out a path, standing in for
// something that happens before the caller opens the file.
type swappingCache struct {
	Cache
	hook func()
}

func (c *swappingCache) Get(ctx context.Context, id, ctag string) (string, error) {
	path, err := c.Cache.Get(ctx, id, ctag)
	if hook := c.hook; hook != nil {
		c.hook = nil
		hook()
	}
	return path, err
}

func TestOpenWriteWhileUploadFinishes(t *testing.T) {
	f := newFixture(t)
	// Between finding the cached n1 and opening it, a save finishes uploading
	// and n1 is replaced by up-1.
	c := &swappingCache{Cache: f.cache}
	c.hook = func() { f.save(t, "notes", "saved"); f.push(t) }
	f.edits.cfg.Cache = c

	h := f.openWrite(t, "notes")
	if _, err := h.WriteAt([]byte("!"), 5); err != nil {
		t.Fatal(err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	f.push(t)
	if got := f.drive.contents["notes"]; got != "saved!" || len(f.drive.items) != 3 {
		t.Errorf("drive has %q and %d items, want the write on top of the save and no conflict", got, len(f.drive.items))
	}
}

// The kernel may drop the news that a file was closed when it unmounts.
func TestUnmountedForgetsOpenFiles(t *testing.T) {
	f := newFixture(t)
	h := f.openWrite(t, "notes")
	if _, err := h.WriteAt([]byte("last"), 0); err != nil {
		t.Fatal(err)
	}
	if err := h.Flush(); err != nil {
		t.Fatal(err)
	}
	before := f.drive.contents["notes"]
	if err := f.up.PushAll(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.drive.contents["notes"]; got != before {
		t.Errorf("drive has %q, want nothing sent while the file is open", got)
	}

	f.edits.Unmounted()
	if err := f.up.PushAll(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.drive.contents["notes"]; !strings.HasPrefix(got, "last") {
		t.Errorf("drive has %q, want the last change", got)
	}
	if err := h.Close(); err != nil { // the news came after all
		t.Errorf("Close() error = %v", err)
	}
}
