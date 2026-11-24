package state

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func openTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "state.db")
	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() {
		// Closing twice (when a test closed it already) is harmless.
		_ = s.Close()
	})
	return s, path
}

// putTree stores a small drive:
//
//	root
//	└── Docs
//	    ├── Work
//	    │   └── report.pdf
//	    └── notes.txt
func putTree(t *testing.T, s *Store) {
	t.Helper()
	ctx := context.Background()
	for _, it := range []Item{
		{ID: "root", IsFolder: true},
		{ID: "docs", ParentID: "root", Name: "Docs", IsFolder: true},
		{ID: "work", ParentID: "docs", Name: "Work", IsFolder: true},
		{ID: "report", ParentID: "work", Name: "report.pdf", CTag: "c1"},
		{ID: "notes", ParentID: "docs", Name: "notes.txt", CTag: "c2"},
	} {
		if err := s.PutItem(ctx, it); err != nil {
			t.Fatalf("PutItem(%s) error = %v", it.ID, err)
		}
	}
}

func TestDeltaLink(t *testing.T) {
	ctx := context.Background()
	s, path := openTestStore(t)

	got, err := s.DeltaLink(ctx)
	if err != nil || got != "" {
		t.Fatalf("DeltaLink() = %q, %v; want empty, nil on a new store", got, err)
	}

	if err := s.SetDeltaLink(ctx, "https://example/delta?token=1"); err != nil {
		t.Fatalf("SetDeltaLink() error = %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	// The link must survive closing and reopening the database.
	s2, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("reopening: %v", err)
	}
	t.Cleanup(func() { _ = s2.Close() })
	if got, _ := s2.DeltaLink(ctx); got != "https://example/delta?token=1" {
		t.Errorf("DeltaLink() after reopen = %q", got)
	}
}

func TestPutItemAndItem(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	want := Item{ID: "a", ParentID: "root", Name: "a.txt", CTag: "c1"}

	if err := s.PutItem(ctx, want); err != nil {
		t.Fatalf("PutItem() error = %v", err)
	}
	got, err := s.Item(ctx, "a")
	if err != nil {
		t.Fatalf("Item() error = %v", err)
	}
	if got != want {
		t.Errorf("Item() = %+v, want %+v", got, want)
	}

	// Putting the same ID again replaces it (a rename and a content change).
	want.Name, want.CTag = "b.txt", "c2"
	if err := s.PutItem(ctx, want); err != nil {
		t.Fatalf("second PutItem() error = %v", err)
	}
	if got, _ := s.Item(ctx, "a"); got != want {
		t.Errorf("Item() after update = %+v, want %+v", got, want)
	}
}

func TestItemNotFound(t *testing.T) {
	s, _ := openTestStore(t)

	_, err := s.Item(context.Background(), "missing")
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("Item() error = %v, want %v", err, ErrNotFound)
	}
}

func TestPath(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	putTree(t, s)

	tests := []struct {
		id   string
		want string
	}{
		{"root", ""},
		{"docs", "Docs"},
		{"notes", "Docs/notes.txt"},
		{"report", "Docs/Work/report.pdf"},
	}
	for _, tt := range tests {
		got, err := s.Path(ctx, tt.id)
		if err != nil {
			t.Errorf("Path(%s) error = %v", tt.id, err)
			continue
		}
		if got != tt.want {
			t.Errorf("Path(%s) = %q, want %q", tt.id, got, tt.want)
		}
	}
}

func TestPathErrors(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	if err := s.PutItem(ctx, Item{ID: "orphan", ParentID: "nobody", Name: "x"}); err != nil {
		t.Fatal(err)
	}

	if _, err := s.Path(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Path(missing) error = %v, want %v", err, ErrNotFound)
	}
	if _, err := s.Path(ctx, "orphan"); err == nil {
		t.Error("Path(orphan) error = nil, want an error for a broken parent chain")
	}
}

func TestDeleteItemRemovesSubtree(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	putTree(t, s)

	if err := s.DeleteItem(ctx, "docs"); err != nil {
		t.Fatalf("DeleteItem() error = %v", err)
	}

	for _, id := range []string{"docs", "work", "report", "notes"} {
		if _, err := s.Item(ctx, id); !errors.Is(err, ErrNotFound) {
			t.Errorf("Item(%s) after deleting its folder: error = %v, want %v", id, err, ErrNotFound)
		}
	}
	if _, err := s.Item(ctx, "root"); err != nil {
		t.Errorf("Item(root) error = %v, want the root kept", err)
	}
}

func TestInTxRollsBackOnError(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	boom := errors.New("boom")

	err := s.InTx(ctx, func(tx *Store) error {
		if err := tx.PutItem(ctx, Item{ID: "a", Name: "a.txt"}); err != nil {
			return err
		}
		if err := tx.SetDeltaLink(ctx, "link"); err != nil {
			return err
		}
		return boom
	})

	if !errors.Is(err, boom) {
		t.Fatalf("InTx() error = %v, want %v", err, boom)
	}
	if _, err := s.Item(ctx, "a"); !errors.Is(err, ErrNotFound) {
		t.Errorf("item written in a failed transaction is visible: error = %v", err)
	}
	if link, _ := s.DeltaLink(ctx); link != "" {
		t.Errorf("delta link written in a failed transaction is visible: %q", link)
	}
}

func TestInTxCommits(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	err := s.InTx(ctx, func(tx *Store) error {
		return tx.PutItem(ctx, Item{ID: "a", Name: "a.txt"})
	})
	if err != nil {
		t.Fatalf("InTx() error = %v", err)
	}
	if _, err := s.Item(ctx, "a"); err != nil {
		t.Errorf("Item() after commit error = %v", err)
	}
}

func TestItemKeepsSizeAndModTime(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	mod := time.Date(2026, 11, 20, 14, 3, 7, 123456789, time.UTC)
	want := Item{ID: "a", ParentID: "root", Name: "a.txt", Size: 1234, ModTime: mod, CTag: "c"}

	if err := s.PutItem(ctx, want); err != nil {
		t.Fatalf("PutItem() error = %v", err)
	}
	got, err := s.Item(ctx, "a")
	if err != nil {
		t.Fatalf("Item() error = %v", err)
	}
	if got.Size != 1234 || !got.ModTime.Equal(mod) {
		t.Errorf("Item() = %+v, want size 1234 and modified %v", got, mod)
	}
}

func TestChildren(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	putTree(t, s)

	got, err := s.Children(ctx, "docs")
	if err != nil {
		t.Fatalf("Children() error = %v", err)
	}
	var names []string
	for _, it := range got {
		names = append(names, it.Name)
	}
	if want := []string{"Work", "notes.txt"}; !slices.Equal(names, want) {
		t.Errorf("Children(docs) names = %v, want %v", names, want)
	}

	if got, err := s.Children(ctx, "report"); err != nil || len(got) != 0 {
		t.Errorf("Children(file) = %v, %v; want none", got, err)
	}
}

func TestChild(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	putTree(t, s)

	got, err := s.Child(ctx, "docs", "notes.txt")
	if err != nil || got.ID != "notes" {
		t.Errorf("Child(docs, notes.txt) = %+v, %v; want the notes item", got, err)
	}
	if _, err := s.Child(ctx, "docs", "missing.txt"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Child(missing) error = %v, want %v", err, ErrNotFound)
	}
}

func TestRootID(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)

	if _, err := s.RootID(ctx); !errors.Is(err, ErrNotFound) {
		t.Errorf("RootID() on an empty store error = %v, want %v", err, ErrNotFound)
	}
	putTree(t, s)
	if got, err := s.RootID(ctx); err != nil || got != "root" {
		t.Errorf("RootID() = %q, %v; want root", got, err)
	}
}

func TestOpenMigratesVersionZeroDatabase(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")

	// A database as created before schema versions existed.
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = old.Exec(`
		CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
		CREATE TABLE items (id TEXT PRIMARY KEY, parent_id TEXT, name TEXT NOT NULL,
		                    is_folder INTEGER NOT NULL, ctag TEXT NOT NULL);
		INSERT INTO items VALUES ('root', NULL, '', 1, '');
		INSERT INTO meta VALUES ('delta_link', 'old-link');`)
	if err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })

	if id, err := s.RootID(ctx); err != nil || id != "root" {
		t.Errorf("existing row lost in migration: RootID() = %q, %v", id, err)
	}
	if link, _ := s.DeltaLink(ctx); link != "old-link" {
		t.Errorf("existing delta link lost in migration: %q", link)
	}
	if err := s.PutItem(ctx, Item{ID: "a", ParentID: "root", Name: "a", Size: 5}); err != nil {
		t.Errorf("PutItem() with new columns after migration: %v", err)
	}
	var version int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != len(migrations) {
		t.Errorf("user_version = %d, %v; want %d", version, err, len(migrations))
	}
}

func TestIDs(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	putTree(t, s)

	got, err := s.IDs(ctx)
	if err != nil {
		t.Fatalf("IDs() error = %v", err)
	}
	slices.Sort(got)
	if want := []string{"docs", "notes", "report", "root", "work"}; !slices.Equal(got, want) {
		t.Errorf("IDs() = %v, want %v", got, want)
	}
}
