package edits

import (
	"errors"
	"testing"
	"time"
)

func TestUploadKeepsLocalDate(t *testing.T) {
	saved := time.Date(2026, 12, 26, 10, 0, 0, 123456789, time.UTC)
	tests := []struct {
		name string
		edit func(t *testing.T, f *fixture) string // returns the file's ID
		text string
	}{
		{"edited", func(t *testing.T, f *fixture) string { f.save(t, "notes", "x"); return "notes" }, "x"},
		{"new", func(t *testing.T, f *fixture) string { return f.create(t, "docs", "new.txt", "x") }, "x"},
		{"large", func(t *testing.T, f *fixture) string { return f.create(t, "docs", "new.iso", big) }, big},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			id := tt.edit(t, f)
			if err := f.edits.SetModTime(id, saved); err != nil {
				t.Fatal(err)
			}
			f.push(t)
			item, err := f.edits.Item(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if !item.ModTime.Equal(saved) {
				t.Errorf("date here = %v, want it unchanged: %v", item.ModTime, saved)
			}
			remote := f.drive.items[item.ID]
			if !remote.LastModified.Equal(saved.Truncate(time.Second)) {
				t.Errorf("date on OneDrive = %v, want %v", remote.LastModified, saved)
			}
			// Otherwise the next save would look like a conflict.
			if item.CTag != remote.CTag || f.drive.contents[item.ID] != tt.text {
				t.Errorf("cTag = %q, want OneDrive's %q", item.CTag, remote.CTag)
			}
		})
	}
}

func TestUploadSucceedsWithoutDate(t *testing.T) {
	f := newFixture(t)
	f.save(t, "notes", "x")
	f.drive.dateErr = errors.New("offline")
	f.push(t)
	item, err := f.edits.Item(ctx, "notes")
	remote := f.drive.items["notes"]
	if err != nil || len(f.pending(t)) != 0 || item.CTag != remote.CTag || !item.ModTime.Equal(remote.LastModified) {
		t.Errorf("item = %+v, %v; want it uploaded, with OneDrive's date", item, err)
	}
}
