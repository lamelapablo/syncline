package mount

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/lamelapablo/syncline/internal/graph"
)

func TestRunKeepsTheCacheLimit(t *testing.T) {
	requireFUSE(t)
	remote := &fakeRemote{}
	ts := newTestService(t, remote)
	remote.set(graph.DeltaResult{
		Items:     []graph.DriveItem{rootItem(), fileItem("a", "a.txt", "v", 5), fileItem("b", "b.txt", "v", 5)},
		DeltaLink: "link",
	}, map[string]string{"a": "aaaaa", "b": "bbbbb"})
	limits := make(chan int64, 1)
	limits <- 0
	ts.svc.CacheLimit = func() (int64, error) {
		limit := <-limits
		limits <- limit
		if limit < 0 {
			return 0, errors.New("bad settings")
		}
		return limit, nil
	}
	ts.start(t)
	for _, id := range []string{"a", "b"} {
		if _, err := ts.cache.Get(context.Background(), id, "v"); err != nil {
			t.Fatal(err)
		}
	}
	for _, limit := range []int64{0, -1} { // no limit, and unknown
		<-limits
		limits <- limit
		if err := ts.svc.trim(context.Background()); (err != nil) != (limit < 0) {
			t.Errorf("trim() with limit %d: error = %v", limit, err)
		}
		if !ts.cache.Has("a", "v") {
			t.Fatalf("a was freed with limit %d", limit)
		}
	}
	<-limits
	limits <- 5 // applies without a restart
	eventually(t, func() error {
		if used, err := ts.cache.Used(); err != nil || used != 5 {
			return fmt.Errorf("Used() = %d, %w; want 5", used, err)
		}
		return nil
	})
	if !ts.cache.Has("b", "v") {
		t.Error("the last one used was freed")
	}
}
