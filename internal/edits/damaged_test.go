package edits

import (
	"fmt"
	"testing"
	"time"
)

// pushUntilDone uploads until nothing is pending, and returns how often it
// took. Push has to report every upload that arrived damaged.
func (f *fixture) pushUntilDone(t *testing.T, class Size) int {
	t.Helper()
	for n := 1; n < 10; n++ {
		f.now = f.now.Add(3 * time.Second)
		err := f.up.Push(ctx, class)
		if done := len(f.pending(t)) == 0; done != (err == nil) {
			t.Fatalf("Push() error = %v, all uploaded = %t", err, done)
		} else if done {
			return n
		}
	}
	t.Fatal("it never stops uploading")
	return 0
}

func damageFirst(n int, content string) string {
	if n == 1 {
		return "?" + content[1:]
	}
	return content
}

func TestDamagedUploadIsSentAgain(t *testing.T) {
	for _, tt := range []struct {
		name, content string
		class         Size
	}{{"small", "a new text", Small}, {"large", big, Large}} {
		t.Run("change, "+tt.name, func(t *testing.T) {
			f := newFixture(t)
			f.drive.alter = damageFirst
			f.save(t, "notes", tt.content)
			if n := f.pushUntilDone(t, tt.class); n != 2 {
				t.Errorf("uploads = %d, want 2", n)
			}
			if got := f.drive.contents["notes"]; got != tt.content || len(f.drive.items) != 3 {
				t.Errorf("drive has %q and %d items, want %q and 3", got, len(f.drive.items), tt.content)
			}
		})
		t.Run("new file, "+tt.name, func(t *testing.T) {
			f := newFixture(t)
			f.drive.alter = damageFirst
			f.create(t, "docs", "new.txt", tt.content)
			if n := f.pushUntilDone(t, tt.class); n != 2 {
				t.Errorf("uploads = %d, want 2", n)
			}
			// One more item: no conflict copy because of our own first attempt.
			if got := f.drive.named("docs", "new.txt"); got != tt.content || len(f.drive.items) != 4 {
				t.Errorf("drive has %q and %d items, want %q and 4", got, len(f.drive.items), tt.content)
			}
		})
	}
}

func TestDamagedConflictCopyIsSentAgain(t *testing.T) {
	f := newFixture(t)
	f.drive.alter = damageFirst
	f.save(t, "notes", "mine")
	f.drive.put("notes", "docs", "notes.txt", "n2", "theirs")
	f.pushUntilDone(t, Small)
	if got := f.drive.contents["notes"]; got != "theirs" {
		t.Errorf("notes.txt = %q, want theirs", got)
	}
	if got := f.drive.named("docs", "notes (conflict 2026-12-25).txt"); got != "mine" || len(f.drive.items) != 4 {
		t.Errorf("the copy has %q and there are %d items, want %q and 4", got, len(f.drive.items), "mine")
	}
}

// Some libraries of SharePoint add data to documents when they arrive.
func TestUploadChangedByOneDriveIsAccepted(t *testing.T) {
	for _, tt := range []struct {
		name    string
		alter   func(n int, content string) string
		uploads int
	}{
		{"always in the same way", func(_ int, content string) string { return content + "!" }, 2},
		{"in another way each time", func(n int, content string) string { return fmt.Sprint(content, n) }, 3},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			f.drive.alter = tt.alter
			f.save(t, "notes", "mine")
			if n := f.pushUntilDone(t, Small); n != tt.uploads {
				t.Errorf("uploads = %d, want %d", n, tt.uploads)
			}
		})
	}
}
