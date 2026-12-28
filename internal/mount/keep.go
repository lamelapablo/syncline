package mount

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/lamelapablo/syncline/internal/state"
)

// ErrNoSpace means that the files to keep do not fit on this computer.
var ErrNoSpace = errors.New("not enough free space on this computer")

// minFreeSpace is what downloading kept files leaves free, in bytes: a full
// disk makes other programs fail.
const minFreeSpace = 1 << 30

// Several small files at a time are much faster than one by one.
const keepWorkers = 4

// maxKeepFailures is after how many failures in a row a round of downloads
// ends. Without a connection, trying them all makes no sense.
const maxKeepFailures = 10

// Kept is the result of Keep.
type Kept struct {
	Files   int64 // that are always kept now
	Missing int64 // of them, those still to be downloaded
	Bytes   int64 // size of the missing ones
}

// Keep marks a file, or a folder with all it has and will have, as always kept
// on this computer: Run downloads it, also when it changes on OneDrive, and
// the space limit does not affect it. Free undoes it. path is like in Free.
//
// If it does not fit, the error is ErrNoSpace and nothing changes.
func (s *Service) Keep(ctx context.Context, path string) (Kept, error) {
	start, err := s.find(ctx, path)
	if err != nil {
		return Kept{}, err
	}
	items, err := s.State.Subtree(ctx, start.ID)
	if err != nil {
		return Kept{}, err
	}
	missing, err := s.notHere(ctx, items)
	if err != nil {
		return Kept{}, err
	}
	kept := Kept{Missing: int64(len(missing))}
	for _, it := range items {
		if !it.IsFolder {
			kept.Files++
		}
	}
	for _, it := range missing {
		kept.Bytes += it.Size
	}
	need := kept.Bytes
	for id, it := range s.missingNow() {
		if _, counted := missing[id]; !counted {
			need += it.Size
		}
	}
	if kept.Missing > 0 {
		if err := s.checkSpace(need); err != nil {
			return Kept{}, err
		}
	}

	if err := s.State.SetKept(ctx, start.ID, true); err != nil {
		return Kept{}, err
	}
	s.reportFolders(items)
	if err := s.findMissing(ctx); err != nil {
		return Kept{}, err
	}
	s.wakeKeeper()
	return kept, nil
}

func (s *Service) checkSpace(need int64) error {
	freeSpace := s.FreeSpace
	if freeSpace == nil {
		freeSpace = s.Cache.FreeSpace
	}
	free, err := freeSpace()
	if err != nil {
		return fmt.Errorf("checking the free space: %w", err)
	}
	if need > free-minFreeSpace {
		return ErrNoSpace
	}
	return nil
}

// notHere returns the files among items that must be downloaded to have them
// here, by ID.
func (s *Service) notHere(ctx context.Context, items []state.Item) (map[string]state.Item, error) {
	pending, err := s.State.AllPending(ctx)
	if err != nil {
		return nil, err
	}
	changedHere := make(map[string]bool, len(pending)) // their content is in edits
	for _, p := range pending {
		changedHere[p.ItemID] = true
	}
	missing := make(map[string]state.Item)
	for _, it := range items {
		if !it.IsFolder && !changedHere[it.ID] && !s.Cache.Has(it.ID, it.CTag) {
			missing[it.ID] = it
		}
	}
	return missing, nil
}

// findMissing brings s.missing up to date.
func (s *Service) findMissing(ctx context.Context) error {
	files, err := s.State.KeptFiles(ctx)
	if err != nil {
		return err
	}
	missing, err := s.notHere(ctx, files)
	if err != nil {
		return err
	}
	s.keepMu.Lock()
	defer s.keepMu.Unlock()
	s.missing = missing
	return nil
}

// missingNow returns a copy of s.missing.
func (s *Service) missingNow() map[string]state.Item {
	s.keepMu.Lock()
	defer s.keepMu.Unlock()
	missing := make(map[string]state.Item, len(s.missing))
	for id, it := range s.missing {
		missing[id] = it
	}
	return missing
}

func (s *Service) notMissing(id string) {
	s.keepMu.Lock()
	defer s.keepMu.Unlock()
	delete(s.missing, id)
}

// reportFolders makes the watcher report the folders where items are shown.
func (s *Service) reportFolders(items []state.Item) {
	s.keepMu.Lock()
	defer s.keepMu.Unlock()
	if s.reported == nil {
		s.reported = make(map[string]bool)
	}
	for _, it := range items {
		if it.ParentID != "" {
			s.reported[it.ParentID] = true
		}
	}
}

// takeReported returns the folders of reportFolders since the last call.
func (s *Service) takeReported() map[string]bool {
	s.keepMu.Lock()
	defer s.keepMu.Unlock()
	folders := s.reported
	s.reported = nil
	return folders
}

// wakeKeeper makes keepLoop look for files to download. It never waits: the
// channel holds one request, and a second one would add nothing.
func (s *Service) wakeKeeper() {
	select {
	case s.keepWake <- struct{}{}:
	default:
	}
}

// keepLoop downloads the kept files that are missing, each time that it is
// woken, until ctx is done.
func (s *Service) keepLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.keepWake:
			s.downloadKept(ctx)
		}
	}
}

// downloadKept downloads the kept files that are missing. What fails is left
// for the next time.
func (s *Service) downloadKept(ctx context.Context) {
	if err := s.findMissing(ctx); err != nil {
		s.keepProblem(ctx, err)
		return
	}
	// A map has no fixed order, so files that always fail do not
	// always come first and hold up the rest.
	ids := make(chan string)
	var failures atomic.Int64 // in a row
	var workers sync.WaitGroup
	for range keepWorkers {
		workers.Go(func() {
			for id := range ids {
				if err := s.downloadOne(ctx, id); err != nil {
					failures.Add(1)
					s.keepProblem(ctx, err)
				} else {
					failures.Store(0)
				}
			}
		})
	}
	for id := range s.missingNow() {
		if ctx.Err() != nil || failures.Load() >= maxKeepFailures {
			break
		}
		ids <- id
	}
	close(ids)
	workers.Wait()
}

func (s *Service) downloadOne(ctx context.Context, id string) error {
	// It may have waited for long: it could be deleted, changed or freed.
	it, err := s.State.Item(ctx, id)
	if errors.Is(err, state.ErrNotFound) {
		s.notMissing(id)
		return nil
	}
	if err != nil {
		return err
	}
	kept, err := s.State.Kept(ctx, id)
	if err != nil {
		return err
	}
	if !kept {
		s.notMissing(id)
		return nil
	}
	if err := s.checkSpace(it.Size); err != nil {
		return err
	}
	if _, err := s.Cache.Get(ctx, id, it.CTag); err != nil {
		return fmt.Errorf("downloading %s: %w", it.Name, err)
	}
	s.notMissing(id)
	return nil
}

func (s *Service) keepProblem(ctx context.Context, err error) {
	if ctx.Err() != nil {
		return
	}
	s.keepFailed.Do(func() {
		s.logger().Warn("could not download every file that is always kept; will keep trying", "err", err)
	})
}
