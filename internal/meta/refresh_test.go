package meta

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/lamelapablo/syncline/internal/graph"
	"github.com/lamelapablo/syncline/internal/state"
)

type fakeRemote struct {
	results []graph.DeltaResult
	errs    []error
	links   []string
}

func (f *fakeRemote) Delta(ctx context.Context, link string) (graph.DeltaResult, error) {
	call := len(f.links)
	f.links = append(f.links, link)
	if call < len(f.errs) && f.errs[call] != nil {
		return graph.DeltaResult{}, f.errs[call]
	}
	if call >= len(f.results) {
		return graph.DeltaResult{}, fmt.Errorf("unexpected Delta call #%d", call+1)
	}
	return f.results[call], nil
}

var mtime = time.Date(2026, 11, 20, 14, 3, 0, 0, time.UTC)

func root() graph.DriveItem {
	return graph.DriveItem{ID: "root", Root: &struct{}{}, Folder: &graph.Folder{}}
}

func folder(id, parent, name string) graph.DriveItem {
	return graph.DriveItem{ID: id, Name: name, Folder: &graph.Folder{}, LastModified: mtime,
		ParentReference: &graph.ItemReference{ID: parent}}
}

func file(id, parent, name, ctag string, size int64) graph.DriveItem {
	return graph.DriveItem{ID: id, Name: name, CTag: ctag, Size: size, File: &graph.File{},
		LastModified: mtime, ParentReference: &graph.ItemReference{ID: parent}}
}

func deleted(id string) graph.DriveItem {
	return graph.DriveItem{ID: id, Deleted: &graph.Deleted{}}
}

func initial() graph.DeltaResult {
	return graph.DeltaResult{
		Items: []graph.DriveItem{
			root(),
			folder("docs", "root", "Docs"),
			file("report", "docs", "report.pdf", "r1", 2048),
			file("notes", "root", "notes.txt", "n1", 8),
		},
		DeltaLink: "link-1",
	}
}

func newTestRefresher(t *testing.T, remote *fakeRemote) (*Refresher, *state.Store) {
	t.Helper()
	st, err := state.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &Refresher{Remote: remote, State: st}, st
}

func refresh(t *testing.T, r *Refresher) Result {
	t.Helper()
	res, err := r.Refresh(context.Background())
	if err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}
	return res
}

func TestRefreshInitial(t *testing.T) {
	r, st := newTestRefresher(t, &fakeRemote{results: []graph.DeltaResult{initial()}})
	ctx := context.Background()

	res := refresh(t, r)

	got, err := st.Item(ctx, "report")
	if err != nil {
		t.Fatalf("Item(report) error = %v", err)
	}
	want := state.Item{ID: "report", ParentID: "docs", Name: "report.pdf", Size: 2048, ModTime: mtime, CTag: "r1"}
	if got != want {
		t.Errorf("Item(report) = %+v\nwant %+v", got, want)
	}
	if p, _ := st.Path(ctx, "report"); p != "Docs/report.pdf" {
		t.Errorf("Path(report) = %q", p)
	}
	if link, _ := st.DeltaLink(ctx); link != "link-1" {
		t.Errorf("DeltaLink = %q, want link-1", link)
	}
	if len(res.Changed) != 0 || len(res.Removed) != 0 {
		t.Errorf("Result = %+v, want nothing changed or removed on a first refresh", res)
	}
}

func TestRefreshIncremental(t *testing.T) {
	remote := &fakeRemote{results: []graph.DeltaResult{
		initial(),
		{
			Items: []graph.DriveItem{
				file("notes", "root", "notes.txt", "n2", 12),     // new content
				folder("docs", "root", "Documents"),              // renamed
				file("report", "docs", "report.pdf", "r1", 2048), // same content
				deleted("gone-before-we-saw-it"),
			},
			DeltaLink: "link-2",
		},
	}}
	r, st := newTestRefresher(t, remote)
	ctx := context.Background()
	refresh(t, r)

	res := refresh(t, r)

	if remote.links[1] != "link-1" {
		t.Errorf("second Delta used link %q, want link-1", remote.links[1])
	}
	if !slices.Equal(res.Changed, []string{"notes"}) {
		t.Errorf("Changed = %v, want [notes]", res.Changed)
	}
	if p, _ := st.Path(ctx, "report"); p != "Documents/report.pdf" {
		t.Errorf("Path(report) after rename = %q", p)
	}
	if it, _ := st.Item(ctx, "notes"); it.Size != 12 || it.CTag != "n2" {
		t.Errorf("notes = %+v, want size 12 and cTag n2", it)
	}
}

func TestRefreshDeletion(t *testing.T) {
	r, st := newTestRefresher(t, &fakeRemote{results: []graph.DeltaResult{
		initial(),
		{Items: []graph.DriveItem{deleted("docs")}, DeltaLink: "link-2"},
	}})
	ctx := context.Background()
	refresh(t, r)

	res := refresh(t, r)

	slices.Sort(res.Removed)
	if want := []string{"docs", "report"}; !slices.Equal(res.Removed, want) {
		t.Errorf("Removed = %v, want the folder and the file inside it %v", res.Removed, want)
	}
	if _, err := st.Item(ctx, "report"); !errors.Is(err, state.ErrNotFound) {
		t.Errorf("report still stored after its folder was deleted (err = %v)", err)
	}
}

func TestRefreshResyncRemovesVanishedItems(t *testing.T) {
	fresh := initial()
	fresh.Items = fresh.Items[:3] // notes.txt was deleted while the link was stale
	fresh.DeltaLink = "link-fresh"
	remote := &fakeRemote{
		results: []graph.DeltaResult{initial(), {}, fresh},
		errs:    []error{nil, fmt.Errorf("delta: %w", graph.ErrResyncRequired)},
	}
	r, st := newTestRefresher(t, remote)
	ctx := context.Background()
	refresh(t, r)

	res := refresh(t, r)

	if !slices.Equal(remote.links, []string{"", "link-1", ""}) {
		t.Errorf("Delta links = %q, want a fresh listing after the resync error", remote.links)
	}
	if !slices.Equal(res.Removed, []string{"notes"}) {
		t.Errorf("Removed = %v, want [notes], which the fresh listing no longer has", res.Removed)
	}
	if _, err := st.Item(ctx, "notes"); !errors.Is(err, state.ErrNotFound) {
		t.Errorf("notes still stored (err = %v)", err)
	}
	if link, _ := st.DeltaLink(ctx); link != "link-fresh" {
		t.Errorf("DeltaLink = %q, want link-fresh", link)
	}
}

func TestRefreshSkipsUnsafeNames(t *testing.T) {
	r, st := newTestRefresher(t, &fakeRemote{results: []graph.DeltaResult{{
		Items: []graph.DriveItem{
			root(),
			file("evil", "root", "../x", "e", 1),
			file("dots", "root", "..", "d", 1),
			file("ok", "root", "ok.txt", "o", 1),
		},
		DeltaLink: "link-1",
	}}})
	ctx := context.Background()

	res := refresh(t, r)

	if res.Skipped != 2 {
		t.Errorf("Skipped = %d, want 2", res.Skipped)
	}
	for _, id := range []string{"evil", "dots"} {
		if _, err := st.Item(ctx, id); !errors.Is(err, state.ErrNotFound) {
			t.Errorf("unsafe item %s was stored (err = %v)", id, err)
		}
	}
	if _, err := st.Item(ctx, "ok"); err != nil {
		t.Errorf("Item(ok) error = %v", err)
	}
}

func TestRefreshErrorChangesNothing(t *testing.T) {
	boom := errors.New("network down")
	r, st := newTestRefresher(t, &fakeRemote{
		results: []graph.DeltaResult{initial()},
		errs:    []error{nil, boom},
	})
	ctx := context.Background()
	refresh(t, r)

	if _, err := r.Refresh(ctx); !errors.Is(err, boom) {
		t.Errorf("Refresh() error = %v, want %v", err, boom)
	}
	if link, _ := st.DeltaLink(ctx); link != "link-1" {
		t.Errorf("DeltaLink = %q after a failed refresh, want link-1 kept", link)
	}
}

func TestRefreshKeepsItemsWithLocalChanges(t *testing.T) {
	tests := []struct {
		name   string
		second graph.DeltaResult
		errs   []error
	}{
		{
			name:   "file deleted",
			second: graph.DeltaResult{Items: []graph.DriveItem{deleted("report")}, DeltaLink: "link-2"},
		},
		{
			name:   "its folder deleted",
			second: graph.DeltaResult{Items: []graph.DriveItem{deleted("docs")}, DeltaLink: "link-2"},
		},
		{
			name:   "missing from a full listing",
			second: graph.DeltaResult{Items: []graph.DriveItem{root()}, DeltaLink: "link-2"},
			errs:   []error{nil, graph.ErrResyncRequired},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			results := []graph.DeltaResult{initial()}
			if tt.errs != nil {
				results = append(results, graph.DeltaResult{}) // the failed call
			}
			r, st := newTestRefresher(t, &fakeRemote{results: append(results, tt.second), errs: tt.errs})
			refresh(t, r)
			if err := st.MarkPending(ctx, "report", "r1", mtime); err != nil {
				t.Fatal(err)
			}

			res := refresh(t, r)

			// The upload still needs its name and folder.
			it, err := st.Item(ctx, "report")
			if err != nil || it.Name != "report.pdf" || it.ParentID != "docs" {
				t.Errorf("Item(report) = %+v, %v; want it kept", it, err)
			}
			if slices.Contains(res.Removed, "report") {
				t.Errorf("Removed = %v, want it without report", res.Removed)
			}
		})
	}
}

// OneDrive drops the fractions of a second from the dates it is sent.
func TestRefreshKeepsPreciseDates(t *testing.T) {
	precise := mtime.Add(123456789 * time.Nanosecond)
	touched := file("report", "docs", "report.pdf", "r1", 2048)
	touched.LastModified = mtime.Add(time.Hour)
	edited := file("notes", "root", "notes.txt", "n2", 8)

	tests := []struct {
		name string
		item graph.DriveItem
		want time.Time
	}{
		{"same version and second", file("notes", "root", "notes.txt", "n1", 8), precise},
		{"same second, another version", edited, mtime},
		{"another date", touched, mtime.Add(time.Hour)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			r, st := newTestRefresher(t, &fakeRemote{results: []graph.DeltaResult{
				initial(), {Items: []graph.DriveItem{tt.item}, DeltaLink: "link-2"},
			}})
			if _, err := r.Refresh(ctx); err != nil {
				t.Fatal(err)
			}
			it, err := st.Item(ctx, tt.item.ID)
			if err != nil {
				t.Fatal(err)
			}
			it.ModTime = precise // as an upload from here leaves it
			if err := st.PutItem(ctx, it); err != nil {
				t.Fatal(err)
			}
			if _, err := r.Refresh(ctx); err != nil {
				t.Fatal(err)
			}
			if it, err = st.Item(ctx, tt.item.ID); err != nil || !it.ModTime.Equal(tt.want) {
				t.Errorf("ModTime = %v, %v; want %v", it.ModTime, err, tt.want)
			}
		})
	}
}

func TestRefreshReportsChangedFolders(t *testing.T) {
	later := file("notes", "root", "notes.txt", "n1", 8)
	later.LastModified = mtime.Add(time.Hour)
	tests := []struct {
		name  string
		items []graph.DriveItem
		want  []string
	}{
		{"nothing visible, such as our own upload", []graph.DriveItem{root(), folder("docs", "root", "Docs"), file("notes", "root", "notes.txt", "n1", 8)}, nil},
		{"new file", []graph.DriveItem{file("new", "docs", "new.txt", "x1", 1)}, []string{"docs"}},
		{"new version", []graph.DriveItem{file("report", "docs", "report.pdf", "r2", 9)}, []string{"docs"}},
		{"another date", []graph.DriveItem{later}, []string{"root"}},
		{"renamed", []graph.DriveItem{file("notes", "root", "other.txt", "n1", 8)}, []string{"root"}},
		{"moved", []graph.DriveItem{file("notes", "docs", "notes.txt", "n1", 8)}, []string{"docs", "root"}},
		{"deleted", []graph.DriveItem{deleted("report")}, []string{"docs"}},
		{"deleted folder", []graph.DriveItem{deleted("report"), deleted("docs")}, []string{"root"}},
		{"two in one folder", []graph.DriveItem{deleted("report"), file("new", "docs", "new.txt", "x1", 1)}, []string{"docs"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, _ := newTestRefresher(t, &fakeRemote{results: []graph.DeltaResult{
				initial(), {Items: tt.items, DeltaLink: "link-2"},
			}})
			if _, err := r.Refresh(context.Background()); err != nil {
				t.Fatal(err)
			}
			res, err := r.Refresh(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			slices.Sort(res.Folders)
			if !slices.Equal(res.Folders, tt.want) {
				t.Errorf("Folders = %q, want %q", res.Folders, tt.want)
			}
		})
	}
}

func TestResyncReportsFolderOfVanishedItem(t *testing.T) {
	listing := initial()
	listing.Items = slices.DeleteFunc(listing.Items, func(it graph.DriveItem) bool { return it.ID == "report" })
	r, _ := newTestRefresher(t, &fakeRemote{
		results: []graph.DeltaResult{initial(), {}, listing},
		errs:    []error{nil, graph.ErrResyncRequired, nil},
	})
	if _, err := r.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	res, err := r.Refresh(context.Background())
	if err != nil || !slices.Equal(res.Folders, []string{"docs"}) {
		t.Errorf("Folders = %q, %v; want docs", res.Folders, err)
	}
}

// A file deleted through the mount leaves the state at once. When OneDrive
// confirms it, its cached content still has to be dropped.
func TestRefreshReportsItemsDeletedHere(t *testing.T) {
	remote := &fakeRemote{results: []graph.DeltaResult{
		initial(),
		{Items: []graph.DriveItem{deleted("notes")}, DeltaLink: "link-2"},
	}}
	r, st := newTestRefresher(t, remote)
	refresh(t, r)
	if err := st.DeleteItem(context.Background(), "notes"); err != nil {
		t.Fatal(err)
	}
	if res := refresh(t, r); !slices.Equal(res.Removed, []string{"notes"}) || len(res.Folders) != 0 {
		t.Errorf("Refresh() = %+v, want notes removed and no folder changed", res)
	}
}
