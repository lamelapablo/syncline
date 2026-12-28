package mount

import (
	"context"
	"io"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/lamelapablo/syncline/internal/cache"
	"github.com/lamelapablo/syncline/internal/edits"
	"github.com/lamelapablo/syncline/internal/state"
)

// pausedRemote stops every download after 4 bytes until resume is closed.
type pausedRemote struct {
	paused chan struct{} // receives once per download
	resume chan struct{}
}

func (p pausedRemote) Download(_ context.Context, _ string, w io.Writer) (int64, error) {
	n, err := io.WriteString(w, "1234")
	p.paused <- struct{}{}
	<-p.resume
	return int64(n), err
}

func TestStatusShowsDownloads(t *testing.T) {
	ctx := context.Background()
	st, err := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	for _, it := range []state.Item{
		{ID: "root", IsFolder: true},
		{ID: "b", ParentID: "root", Name: "b.iso", Size: 10, CTag: "v"},
		{ID: "a", ParentID: "root", Name: "a.iso", Size: 3, CTag: "v"}, // more arrives than announced
	} {
		if err := st.PutItem(ctx, it); err != nil {
			t.Fatal(err)
		}
	}
	remote := pausedRemote{paused: make(chan struct{}), resume: make(chan struct{})}
	s := &Service{State: st, Cache: cache.New(t.TempDir(), remote)} // read-only: no Uploader

	done := make(chan error)
	ids := []string{"b", "a", "deleted meanwhile"}
	for _, id := range ids {
		go func() { _, err := s.Cache.Get(ctx, id, "v"); done <- err }()
	}
	for range ids {
		select {
		case <-remote.paused:
		case <-time.After(10 * time.Second):
			t.Fatal("timed out waiting for the downloads")
		}
	}
	got, err := s.Status(ctx)
	want := Status{Downloading: []edits.Transfer{
		{Name: "a.iso", Done: 3, Size: 3},
		{Name: "b.iso", Done: 4, Size: 10},
	}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Status() = %+v, %v; want %+v", got, err, want)
	}

	close(remote.resume)
	for range ids {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	if got, err := s.Status(ctx); err != nil || !reflect.DeepEqual(got, Status{}) {
		t.Errorf("Status() at the end = %+v, %v; want nothing", got, err)
	}
}
