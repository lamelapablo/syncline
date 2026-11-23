package auth

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFileStoreSaveAndLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "syncline", "token.json")
	store := NewFileStore(path)
	want := Token{
		AccessToken:  "the-access-token",
		RefreshToken: "the-refresh-token",
		ExpiresAt:    testNow.Add(time.Hour),
	}

	if err := store.Save(want); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	got, err := store.Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if got.AccessToken != want.AccessToken ||
		got.RefreshToken != want.RefreshToken ||
		!got.ExpiresAt.Equal(want.ExpiresAt) {
		t.Errorf("Load() = %+v\nwant %+v", got, want)
	}
}

func TestFileStoreSaveIsPrivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "syncline")
	path := filepath.Join(dir, "token.json")

	if err := NewFileStore(path).Save(Token{AccessToken: "secret"}); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	checkMode(t, path, 0o600)
	checkMode(t, dir, 0o700)
}

func TestFileStoreSaveReplacesExistingToken(t *testing.T) {
	store := NewFileStore(filepath.Join(t.TempDir(), "token.json"))

	if err := store.Save(Token{AccessToken: "old"}); err != nil {
		t.Fatalf("first Save() error = %v", err)
	}
	if err := store.Save(Token{AccessToken: "new"}); err != nil {
		t.Fatalf("second Save() error = %v", err)
	}

	got, err := store.Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if got.AccessToken != "new" {
		t.Errorf("AccessToken = %q, want %q", got.AccessToken, "new")
	}
}

func TestFileStoreLoadWithoutToken(t *testing.T) {
	store := NewFileStore(filepath.Join(t.TempDir(), "token.json"))

	_, err := store.Load()
	if !errors.Is(err, ErrNoToken) {
		t.Errorf("Load() error = %v, want %v", err, ErrNoToken)
	}
}

func checkMode(t *testing.T, path string, want fs.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Errorf("mode of %s = %o, want %o", path, got, want)
	}
}
