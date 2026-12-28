package cache

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestTakeChanged(t *testing.T) {
	ctx := context.Background()
	remote := &fakeRemote{contents: map[string]string{"a": "hello"}}
	c := newTestCache(t, remote)
	check := func(when string, want ...string) {
		t.Helper()
		got := c.TakeChanged()
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s: TakeChanged() = %v, want %v", when, got, want)
		}
	}
	get := func(id string) {
		t.Helper()
		if _, err := c.Get(ctx, id, "v1"); err != nil {
			t.Fatal(err)
		}
	}
	check("at first")
	get("a")
	check("after a download", "a")
	get("a")
	check("after reading it again")
	if err := errors.Join(c.Remove("a"), c.Remove("never cached")); err != nil {
		t.Fatal(err)
	}
	check("after removing", "a")

	get("a")
	src := filepath.Join(t.TempDir(), "src")
	if err := os.WriteFile(src, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(c.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := c.Adopt("b", "v1", src); err != nil {
		t.Fatal(err)
	}
	check("after a download and an upload", "a", "b")
	for _, id := range []string{"a", "never cached"} {
		if _, err := c.Free(id); err != nil {
			t.Fatal(err)
		}
	}
	check("after freeing", "a")

	remote.fail = errors.New("offline")
	if _, err := c.Get(ctx, "a", "v1"); err == nil {
		t.Fatal("Get() succeeded, want the failure")
	}
	check("after a failure")
}
