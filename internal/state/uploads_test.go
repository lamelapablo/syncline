package state

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestUploads(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	markPending(t, s, "a", "", time.Now())
	want := Upload{ItemID: "a", What: "second", URL: "u2"}
	for _, u := range []Upload{{ItemID: "a", What: "first", URL: "u1"}, want, {ItemID: "b", URL: "u3"}} {
		if err := s.SaveUpload(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if s, err = Open(ctx, path); err != nil { // as after a restart
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })

	if got, err := s.Upload(ctx, "a"); err != nil || got != want {
		t.Errorf("Upload(a) = %+v, %v; want %+v", got, err, want)
	}
	if got, err := s.OrphanUploads(ctx); err != nil || !slices.Equal(got, []string{"b"}) {
		t.Errorf("OrphanUploads() = %v, %v; want only b, which is not pending", got, err)
	}
	if err := s.DeleteUpload(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Upload(ctx, "a"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Upload(a) after deleting: error = %v, want %v", err, ErrNotFound)
	}
}

// The URL of an upload works without a token, so only the user may read it.
func TestDatabaseIsPrivate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	if err := os.WriteFile(path, nil, 0o644); err != nil { // as older versions left it
		t.Fatal(err)
	}
	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.SaveUpload(context.Background(), Upload{ItemID: "a", URL: "u"}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{path, path + "-wal", path + "-shm"} {
		info, err := os.Stat(name)
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v, %v; want mode 0600", filepath.Base(name), info, err)
		}
	}
}
