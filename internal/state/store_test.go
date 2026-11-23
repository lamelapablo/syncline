package state

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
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
