package edits

import (
	"errors"
	"testing"

	"github.com/lamelapablo/syncline/internal/state"
)

// create makes a new file with the given content and closes it.
func (f *fixture) create(t *testing.T, parent, name, content string) string {
	t.Helper()
	h, item, err := f.edits.Create(ctx, parent, name)
	if err != nil {
		t.Fatalf("Create(%s) error = %v", name, err)
	}
	if _, err := h.WriteAt([]byte(content), 0); err != nil {
		t.Fatal(err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	return item.ID
}

func (f *fixture) rename(t *testing.T, id, parent, name string) {
	t.Helper()
	if err := f.edits.Rename(ctx, id, parent, name, true); err != nil {
		t.Fatalf("Rename(%s) error = %v", name, err)
	}
}

// child returns the item at parent/name in the state, failing if missing.
func (f *fixture) child(t *testing.T, parent, name string) state.Item {
	t.Helper()
	it, err := f.state.Child(ctx, parent, name)
	if err != nil {
		t.Fatalf("Child(%s) error = %v", name, err)
	}
	return it
}

func TestCreateUploadsNewFile(t *testing.T) {
	f := newFixture(t)
	id := f.create(t, "docs", "new.txt", "hi")
	if err := f.state.SetKept(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	if got := f.child(t, "docs", "new.txt"); got.ID != id {
		t.Errorf("listed as %+v before the upload, want %s", got, id)
	}
	f.push(t)

	if got := f.drive.named("docs", "new.txt"); got != "hi" {
		t.Errorf("drive has %q, want %q", got, "hi")
	}
	it := f.child(t, "docs", "new.txt")
	if it.ID != "id-of-new.txt" || it.CTag == "" {
		t.Errorf("state = %+v, want OneDrive's ID and cTag", it)
	}
	if kept, err := f.state.Kept(ctx, it.ID); !kept || err != nil {
		t.Errorf("Kept() = %v, %v; want it still marked as always kept", kept, err)
	}
	// The kernel still knows the file by its first ID.
	if got := f.edits.Resolve(id); got != it.ID {
		t.Errorf("Resolve(%s) = %s, want %s", id, got, it.ID)
	}
	if got := f.edits.OriginalID(it.ID); got != id {
		t.Errorf("OriginalID(%s) = %s, want %s", it.ID, got, id)
	}
	if len(f.pending(t)) != 0 || !f.cache.Has(it.ID, it.CTag) {
		t.Error("want nothing pending and the content in the cache")
	}
}

func TestCreateWrittenAgainDuringUpload(t *testing.T) {
	f := newFixture(t)
	id := f.create(t, "docs", "new.txt", "first")
	f.drive.onUpload = func() { f.drive.onUpload = nil; f.save(t, id, "second") }
	f.push(t)
	f.push(t)

	if got := f.drive.named("docs", "new.txt"); got != "second" || len(f.drive.items) != 4 {
		t.Errorf("drive has %q and %d items, want %q and no extra copy", got, len(f.drive.items), "second")
	}
}

func TestCreateOpenDuringUpload(t *testing.T) {
	f := newFixture(t)
	id := f.create(t, "docs", "new.txt", "first")
	var h *Handle
	f.drive.onUpload = func() { f.drive.onUpload = nil; h = f.openWrite(t, id) }
	f.push(t)
	if _, err := h.WriteAt([]byte("FIRST"), 0); err != nil {
		t.Fatal(err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	f.push(t)
	if got := f.drive.named("docs", "new.txt"); got != "FIRST" || len(f.drive.items) != 4 {
		t.Errorf("drive has %q and %d items, want %q and no extra copy", got, len(f.drive.items), "FIRST")
	}
}

func TestCreateNameTakenOnOneDrive(t *testing.T) {
	f := newFixture(t)
	f.create(t, "docs", "new.txt", "mine")
	f.drive.put("other", "docs", "new.txt", "o1", "theirs") // not seen here yet
	f.push(t)

	if got := f.drive.contents["other"]; got != "theirs" {
		t.Errorf("their file = %q, want it untouched", got)
	}
	if got := f.drive.named("docs", "new (conflict 2026-12-25).txt"); got != "mine" {
		t.Errorf("conflict copy = %q, want %q", got, "mine")
	}
}

func TestCreateSurvivesReopen(t *testing.T) {
	f := newFixture(t)
	f.create(t, "docs", "new.txt", "hi")
	f.reopen(t)
	f.push(t)
	if got := f.drive.named("docs", "new.txt"); got != "hi" {
		t.Errorf("drive has %q, want the file created before the restart", got)
	}
}

func TestCreateRefusals(t *testing.T) {
	f := newFixture(t)
	if _, _, err := f.edits.Create(ctx, "docs", "notes.txt"); !errors.Is(err, ErrExists) {
		t.Errorf("Create(existing) error = %v, want %v", err, ErrExists)
	}
	for _, name := range []string{"a:b", "what?", `a\b`, "a|b", " a", "a ", "a.", "CON", "nul.txt", "desktop.ini"} {
		if _, _, err := f.edits.Create(ctx, "docs", name); !errors.Is(err, ErrInvalidName) {
			t.Errorf("Create(%q) error = %v, want %v", name, err, ErrInvalidName)
		}
	}
	if err := f.edits.Rename(ctx, "notes", "docs", "a:b", true); !errors.Is(err, ErrInvalidName) {
		t.Errorf("Rename(a:b) error = %v, want %v", err, ErrInvalidName)
	}
}

func TestEditorFilesStayLocal(t *testing.T) {
	f := newFixture(t)
	for _, name := range []string{".notes.txt.swp", ".~lock.notes.odt#", ".notes.txt.kate-swp", "~$notes.docx"} {
		f.create(t, "docs", name, "x")
	}
	f.push(t)
	if f.drive.uploads != 0 {
		t.Errorf("%d uploads, want none for editors' lock and swap files", f.drive.uploads)
	}
}

func TestRemoveLocalFileNeedsNoNetwork(t *testing.T) {
	f := newFixture(t)
	id := f.create(t, "docs", "tmp", "x")
	f.drive.fail = errors.New("offline")
	if err := f.edits.Remove(ctx, id); err != nil {
		t.Fatalf("Remove() error = %v", err)
	}
	if _, err := f.state.Item(ctx, id); !errors.Is(err, state.ErrNotFound) || len(f.pending(t)) != 0 {
		t.Errorf("item error = %v, pending = %v; want nothing left", err, f.pending(t))
	}
}

func TestRemoveWhileOpen(t *testing.T) {
	f := newFixture(t)
	h, item, err := f.edits.Create(ctx, "docs", "tmp")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.edits.Remove(ctx, item.ID); err != nil {
		t.Fatal(err)
	}
	// As on any Unix filesystem, the program can go on using it.
	if _, err := h.WriteAt([]byte("x"), 0); err != nil {
		t.Errorf("WriteAt() after Remove error = %v", err)
	}
	if err := h.Close(); err != nil {
		t.Errorf("Close() after Remove error = %v", err)
	}
	f.push(t)
	if f.drive.uploads != 0 || len(f.pending(t)) != 0 {
		t.Error("a removed file came back")
	}
}

func TestRemoveDuringUpload(t *testing.T) {
	f := newFixture(t)
	id := f.create(t, "docs", "new.txt", "x")
	f.drive.onUpload = func() {
		if err := f.edits.Remove(ctx, id); err != nil {
			t.Error(err)
		}
	}
	f.push(t)
	if got := f.drive.named("docs", "new.txt"); got != "(none)" {
		t.Errorf("drive has %q, want the file removed there too", got)
	}
}

func TestRemoveRemoteFile(t *testing.T) {
	f := newFixture(t)
	f.save(t, "notes", "unsent")
	if err := f.edits.Remove(ctx, "notes"); err != nil {
		t.Fatalf("Remove() error = %v", err)
	}
	f.push(t)
	if got := f.drive.named("docs", "notes.txt"); got != "(none)" {
		t.Errorf("drive has %q, want it deleted", got)
	}
	if _, err := f.state.Item(ctx, "notes"); !errors.Is(err, state.ErrNotFound) {
		t.Errorf("state error = %v, want not found", err)
	}
}

func TestRemoveKeepsVersionNotSeenHere(t *testing.T) {
	f := newFixture(t)
	f.drive.put("notes", "docs", "notes.txt", "n2", "theirs")
	if err := f.edits.Remove(ctx, "notes"); !errors.Is(err, ErrChanged) {
		t.Errorf("Remove() error = %v, want %v", err, ErrChanged)
	}
	if got := f.drive.contents["notes"]; got != "theirs" {
		t.Errorf("drive has %q, want the newer version kept", got)
	}
	if _, err := f.state.Item(ctx, "notes"); err != nil {
		t.Errorf("state error = %v, want the file still listed", err)
	}
}

func TestRenameRemote(t *testing.T) {
	f := newFixture(t)
	f.rename(t, "notes", "root", "moved.txt")
	if got := f.drive.named("root", "moved.txt"); got != "buy milk" {
		t.Errorf("drive has %q, want the file moved", got)
	}
	if it := f.child(t, "root", "moved.txt"); it.ID != "notes" || it.CTag != "n1" || it.Size != 8 {
		t.Errorf("state = %+v, want the same item under the new name", it)
	}
}

func TestRenameFailureChangesNothing(t *testing.T) {
	f := newFixture(t)
	f.drive.fail = errors.New("offline")
	if err := f.edits.Rename(ctx, "notes", "root", "moved.txt", true); !errors.Is(err, f.drive.fail) {
		t.Errorf("Rename() error = %v, want %v", err, f.drive.fail)
	}
	f.child(t, "docs", "notes.txt")
}

// Editors save by writing a temporary file and renaming it over the original.
func TestRenameTemporaryOverOriginal(t *testing.T) {
	f := newFixture(t)
	for _, content := range []string{"version 2", "version 3"} {
		tmp := f.create(t, "docs", "notes.txt.tmp", content)
		f.rename(t, tmp, "docs", "notes.txt")

		it := f.child(t, "docs", "notes.txt")
		if it.ID != "notes" {
			t.Errorf("notes.txt is item %s, want the original kept, with its history", it.ID)
		}
		if f.edits.Resolve(tmp) != "notes" || f.edits.OriginalID("notes") != tmp {
			t.Error("the temporary file's node does not lead to the original item")
		}
		if got := f.local(t, "notes"); got != content {
			t.Errorf("read back %q, want %q", got, content)
		}
		f.push(t)
		if got := f.drive.contents["notes"]; got != content || len(f.drive.items) != 3 {
			t.Errorf("drive has %q and %d items, want %q and no extra files", got, len(f.drive.items), content)
		}
	}
}

func TestRenameOverStillDetectsConflicts(t *testing.T) {
	f := newFixture(t)
	tmp := f.create(t, "docs", "tmp", "mine")
	f.rename(t, tmp, "docs", "notes.txt")
	f.drive.put("notes", "docs", "notes.txt", "n2", "theirs")
	f.push(t)
	if f.drive.contents["notes"] != "theirs" || f.drive.named("docs", "notes (conflict 2026-12-25).txt") != "mine" {
		t.Errorf("drive = %v, want both versions", f.drive.contents)
	}
}

func TestRenameRemoteOverRemote(t *testing.T) {
	f := newFixture(t)
	f.drive.put("b", "docs", "b.txt", "b1", "bee")
	if err := f.state.PutItem(ctx, state.Item{ID: "b", ParentID: "docs", Name: "b.txt", Size: 3, CTag: "b1"}); err != nil {
		t.Fatal(err)
	}
	if err := f.edits.Rename(ctx, "b", "docs", "notes.txt", false); !errors.Is(err, ErrExists) {
		t.Errorf("Rename() without replacing error = %v, want %v", err, ErrExists)
	}
	f.rename(t, "b", "docs", "notes.txt")
	f.push(t)
	if f.drive.named("docs", "b.txt") != "(none)" || f.drive.contents["notes"] != "bee" {
		t.Errorf("drive = %v, want notes.txt with b.txt's content and no b.txt", f.drive.contents)
	}
}

func TestRenameDuringFirstUpload(t *testing.T) {
	f := newFixture(t)
	id := f.create(t, "docs", "new.txt", "x")
	f.drive.onUpload = func() { f.rename(t, id, "root", "better.txt") }
	f.push(t)
	if got := f.drive.named("root", "better.txt"); got != "x" {
		t.Errorf("drive has %q at the new name, want %q", got, "x")
	}
	f.child(t, "root", "better.txt")
}

func TestFolders(t *testing.T) {
	f := newFixture(t)
	dir, err := f.edits.CreateFolder(ctx, "root", "Trips")
	if err != nil || !dir.IsFolder {
		t.Fatalf("CreateFolder() = %+v, %v", dir, err)
	}
	f.child(t, "root", "Trips")
	f.create(t, dir.ID, "plan.txt", "x")
	if err := f.edits.RemoveFolder(ctx, dir.ID); !errors.Is(err, ErrNotEmpty) {
		t.Errorf("RemoveFolder(with a file) error = %v, want %v", err, ErrNotEmpty)
	}
	if err := f.edits.Remove(ctx, f.child(t, dir.ID, "plan.txt").ID); err != nil {
		t.Fatal(err)
	}

	// Someone put a file in it that we have not seen yet.
	remote := f.drive.items[dir.ID]
	remote.Folder.ChildCount = 1
	if err := f.edits.RemoveFolder(ctx, dir.ID); !errors.Is(err, ErrNotEmpty) {
		t.Errorf("RemoveFolder(not empty on OneDrive) error = %v, want %v", err, ErrNotEmpty)
	}
	remote.Folder.ChildCount = 0
	if err := f.edits.RemoveFolder(ctx, dir.ID); err != nil {
		t.Errorf("RemoveFolder() error = %v", err)
	}
	// Dolphin would fill OneDrive with its own trash.
	if _, err := f.edits.CreateFolder(ctx, "root", ".Trash-1000"); !errors.Is(err, ErrInvalidName) {
		t.Errorf("CreateFolder(.Trash-1000) error = %v, want %v", err, ErrInvalidName)
	}
}
