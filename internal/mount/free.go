package mount

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/lamelapablo/syncline/internal/cache"
	"github.com/lamelapablo/syncline/internal/state"
)

// Freed is the result of Free.
type Freed struct {
	Files int64 // that were on this computer and now are only on OneDrive
	Bytes int64 // that they took up
	Busy  int64 // files left alone: still being downloaded or uploaded
}

// Free deletes the downloaded content of a file, or of everything in a folder,
// from this computer. The files stay on OneDrive and in the listing, and are
// downloaded again when opened; if they were always kept here, no longer. path
// starts at the root of the drive, like
// "/Docs/notes.txt". If nothing is there, the error is state.ErrNotFound.
//
// A program that has one of the files open can go on reading it.
func (s *Service) Free(ctx context.Context, path string) (Freed, error) {
	start, err := s.find(ctx, path)
	if err != nil {
		return Freed{}, err
	}
	// First of all, or the files would be downloaded again.
	if err := s.State.SetKept(ctx, start.ID, false); err != nil {
		return Freed{}, err
	}
	pending, err := s.State.AllPending(ctx)
	if err != nil {
		return Freed{}, err
	}
	unsent := make(map[string]bool, len(pending))
	for _, p := range pending {
		unsent[p.ItemID] = true
	}

	var freed Freed
	todo := []state.Item{start}
	for len(todo) > 0 {
		it := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		s.reportFolders([]state.Item{it})
		s.notMissing(it.ID)
		if it.IsFolder {
			children, err := s.State.Children(ctx, it.ID)
			if err != nil {
				return freed, err
			}
			todo = append(todo, children...)
			continue
		}
		if unsent[it.ID] {
			freed.Busy++
			continue
		}
		n, err := s.Cache.Free(it.ID)
		switch {
		case errors.Is(err, cache.ErrDownloading):
			freed.Busy++
		case err != nil:
			return freed, fmt.Errorf("freeing %s: %w", it.Name, err)
		case n > 0:
			freed.Files++
			freed.Bytes += n
		}
	}
	return freed, nil
}

// find returns the item at path.
func (s *Service) find(ctx context.Context, path string) (state.Item, error) {
	id, err := s.State.RootID(ctx)
	if err != nil {
		return state.Item{}, err
	}
	it, err := s.State.Item(ctx, id)
	for name := range strings.SplitSeq(path, "/") {
		if err != nil {
			break
		}
		if name != "" {
			it, err = s.State.Child(ctx, it.ID, name)
		}
	}
	return it, err
}
