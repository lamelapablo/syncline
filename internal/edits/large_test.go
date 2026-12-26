package edits

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

const (
	big    = "a file larger than twenty bytes"
	bigger = "another version, also larger than twenty bytes"
)

func TestLargeFilesGoInFragments(t *testing.T) {
	f := newFixture(t)
	f.create(t, "docs", "new.iso", big)
	f.save(t, "notes", bigger)
	f.push(t)
	if got := f.drive.named("docs", "new.iso"); got != big {
		t.Errorf("new file = %q, want %q", got, big)
	}
	if got := f.drive.contents["notes"]; got != bigger {
		t.Errorf("replaced file = %q, want %q", got, bigger)
	}
	if f.drive.fragments != 8+12 || len(f.pending(t)) != 0 {
		t.Errorf("%d fragments, pending %v; want 20 and nothing pending", f.drive.fragments, f.pending(t))
	}
}

func TestLargeUploadContinuesAfterFailure(t *testing.T) {
	f := newFixture(t)
	f.create(t, "docs", "new.iso", big)
	offline := errors.New("offline")
	f.drive.onFragment = func(n int) error {
		if n == 5 {
			return offline
		}
		return nil
	}
	f.now = f.now.Add(3 * time.Second)
	if err := f.up.Push(ctx, Large); !errors.Is(err, offline) {
		t.Fatalf("Push() error = %v, want %v", err, offline)
	}
	f.push(t)
	if got := f.drive.named("docs", "new.iso"); got != big || f.drive.fragments != 9 {
		t.Errorf("drive has %q after %d fragments, want only the failed one repeated", got, f.drive.fragments)
	}
}

func TestLargeUploadStartsOverWhenExpired(t *testing.T) {
	f := newFixture(t)
	f.create(t, "docs", "new.iso", big)
	f.drive.onFragment = func(n int) error {
		if n == 2 {
			clear(f.drive.sessions) // forgotten by the server
			return errors.New("offline")
		}
		return nil
	}
	f.now = f.now.Add(3 * time.Second)
	if err := f.up.Push(ctx, Large); err == nil {
		t.Fatal("Push() error = nil, want the failure")
	}
	f.push(t)
	if got := f.drive.named("docs", "new.iso"); got != big {
		t.Errorf("drive has %q, want %q", got, big)
	}
}

func TestLargeUploadSeesConflictBeforeTheEnd(t *testing.T) {
	f := newFixture(t)
	f.save(t, "notes", big)
	f.drive.onFragment = func(n int) error {
		if n == 3 { // well after the first check
			f.drive.put("notes", "docs", "notes.txt", "n2", "theirs")
		}
		return nil
	}
	f.push(t)
	if got := f.drive.contents["notes"]; got != "theirs" {
		t.Errorf("notes.txt = %q, want the change made during the upload kept", got)
	}
	if got := f.drive.named("docs", "notes (conflict 2026-12-25).txt"); got != big {
		t.Errorf("conflict copy = %q, want %q", got, big)
	}
}

func TestLargeUploadAbandonedWhenSavedAgain(t *testing.T) {
	f := newFixture(t)
	id := f.create(t, "docs", "new.iso", big)
	f.drive.onFragment = func(n int) error {
		if n == 2 {
			f.save(t, id, bigger)
		}
		return nil
	}
	f.push(t)
	if f.drive.fragments != 2 || f.drive.uploads != 0 || f.drive.canceled != 1 {
		t.Errorf("%d fragments, %d uploads, %d canceled; want the outdated upload dropped at once",
			f.drive.fragments, f.drive.uploads, f.drive.canceled)
	}
	f.push(t)
	if got := f.drive.named("docs", "new.iso"); got != bigger || len(f.drive.items) != 4 {
		t.Errorf("drive has %q and %d items, want %q and no extra copy", got, len(f.drive.items), bigger)
	}
}

func TestLargeUploadAbandonedWhenDeleted(t *testing.T) {
	f := newFixture(t)
	id := f.create(t, "docs", "new.iso", big)
	f.drive.onFragment = func(n int) error {
		if n == 2 {
			return f.edits.Remove(ctx, id)
		}
		return nil
	}
	f.push(t)
	if f.drive.fragments != 2 || f.drive.named("docs", "new.iso") != "(none)" {
		t.Errorf("%d fragments sent, want the upload of a deleted file to stop", f.drive.fragments)
	}
}

func TestLargeNameTakenAtTheEnd(t *testing.T) {
	f := newFixture(t)
	f.create(t, "docs", "new.iso", big)
	f.drive.onFragment = func(n int) error {
		if n == 2 {
			f.drive.put("other", "docs", "new.iso", "o1", "theirs")
		}
		return nil
	}
	f.push(t)
	if f.drive.contents["other"] != "theirs" || f.drive.named("docs", "new (conflict 2026-12-25).iso") != big {
		t.Errorf("drive = %q, want both files", f.drive.contents)
	}
}

// Small files must not wait for a large one, nor both be sent twice.
func TestSmallFilesPassLargeOnes(t *testing.T) {
	f := newFixture(t)
	id := f.create(t, "docs", "new.iso", big)
	f.create(t, "docs", "small.txt", "x")
	f.drive.onFragment = func(n int) error {
		if n == 2 {
			// The large one shrinks, which makes it a small file: it must
			// still not be uploaded twice at the same time.
			f.save(t, id, "tiny")
			f.now = f.now.Add(3 * time.Second)
			if err := f.up.Push(ctx, Small); err != nil {
				t.Error(err)
			}
			if f.drive.named("docs", "small.txt") != "x" || f.drive.named("docs", "new.iso") != "(none)" {
				t.Errorf("drive = %q, want only small.txt there", f.drive.contents)
			}
		}
		return nil
	}
	f.push(t)
	f.push(t)
	if got := f.drive.named("docs", "new.iso"); got != "tiny" {
		t.Errorf("new.iso = %q, want %q", got, "tiny")
	}
}

// An upload that had to wait for its turn must notice what happened meanwhile.
func TestUploadChecksAgainAfterWaiting(t *testing.T) {
	f := newFixture(t)
	f.save(t, "notes", "edited")
	f.now = f.now.Add(3 * time.Second)

	done := make(chan error, 1)
	err := f.edits.Exclusive(func() error {
		go func() { done <- f.up.Push(ctx, Small) }()
		for { // until the upload is prepared, and waiting for this function
			f.edits.mu.Lock()
			if f.edits.copies["notes"].sending {
				break
			}
			f.edits.mu.Unlock()
			time.Sleep(time.Millisecond)
		}
		defer f.edits.mu.Unlock()
		// What deleting the file, or renaming it over another, does.
		if err := f.drive.Delete(ctx, "notes", ""); err != nil {
			return err
		}
		return f.edits.forget(ctx, "notes")
	})
	if err := errors.Join(err, <-done); err != nil {
		t.Fatal(err)
	}
	if f.drive.uploads != 0 {
		t.Errorf("drive = %q, want the deleted file not uploaded again", f.drive.contents)
	}
}

// A conflict copy appears without any program here creating it, so the user
// has to be told.
func TestConflictIsReported(t *testing.T) {
	f := newFixture(t)
	var got []Conflict
	f.up.OnConflict = func(_ context.Context, c Conflict) { got = append(got, c) }

	f.save(t, "notes", "mine")
	f.push(t)
	if len(got) != 0 {
		t.Errorf("reported %+v after a normal upload, want nothing", got)
	}
	f.save(t, "notes", "mine again")
	f.drive.put("notes", "docs", "notes.txt", "n9", "theirs")
	f.push(t)
	want := []Conflict{{FolderID: "docs", Name: "notes.txt", SavedAs: "notes (conflict 2026-12-25).txt"}}
	if !slices.Equal(got, want) {
		t.Errorf("reported %+v, want %+v", got, want)
	}

	got = nil
	f.create(t, "docs", "new.txt", "mine")
	f.drive.put("other", "docs", "new.txt", "o1", "theirs")
	f.push(t)
	want = []Conflict{{FolderID: "docs", Name: "new.txt", SavedAs: "new (conflict 2026-12-25).txt"}}
	if !slices.Equal(got, want) {
		t.Errorf("reported %+v after a taken name, want %+v", got, want)
	}
}
