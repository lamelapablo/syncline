package mount

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/lamelapablo/syncline/internal/edits"
	"github.com/lamelapablo/syncline/internal/state"
)

// FileState says where the content of a file is.
type FileState string

// The states of a file. A folder is Syncing if anything in it is, or else
// Online if anything in it is. One without files is Online too: Local would
// suggest that there is something to free.
const (
	Online  FileState = "online"  // only on OneDrive: downloaded when opened
	Local   FileState = "local"   // also on this computer
	Syncing FileState = "syncing" // being transferred, or waiting to be uploaded
)

// DefaultWatchInterval is how often a Service looks for files that changed
// their state.
const DefaultWatchInterval = time.Second

// Files returns the state of everything in a folder, by name. path starts at
// the root of the drive, like "/Docs". If there is no such folder, the error is
// state.ErrNotFound.
func (s *Service) Files(ctx context.Context, path string) (map[string]FileState, error) {
	folder, err := s.find(ctx, path)
	if err != nil {
		return nil, err
	}
	if !folder.IsFolder {
		return nil, fmt.Errorf("%s is not a folder: %w", path, state.ErrNotFound)
	}
	act, err := s.activity(ctx)
	if err != nil {
		return nil, err
	}
	// The folders above a file that is syncing are syncing too.
	busy := make(map[string]bool)
	for id := range act.syncing {
		above, err := s.above(ctx, id)
		if err != nil {
			return nil, err
		}
		for _, f := range above {
			busy[f] = true
		}
	}

	children, err := s.State.Children(ctx, folder.ID)
	if err != nil {
		return nil, err
	}
	files := make(map[string]FileState, len(children))
	for _, it := range children {
		online := false
		switch {
		case act.syncing[it.ID] || busy[it.ID]:
			files[it.Name] = Syncing
			continue
		case it.IsFolder:
			if online, err = s.isFolderOnline(ctx, it.ID, act); err != nil {
				return nil, err
			}
		default:
			online = s.isOnline(it, act)
		}
		files[it.Name] = Local
		if online {
			files[it.Name] = Online
		}
	}
	return files, nil
}

// activity is what a Service is doing with its files, by item ID.
type activity struct {
	syncing map[string]bool
	keeping map[string]bool // changed here, but never uploaded
}

func (s *Service) activity(ctx context.Context) (activity, error) {
	act := activity{syncing: make(map[string]bool), keeping: make(map[string]bool)}
	for _, d := range s.Cache.Downloads() {
		act.syncing[d.ID] = true
	}
	pending, err := s.State.AllPending(ctx)
	if err != nil {
		return activity{}, err
	}
	for _, p := range pending {
		it, err := s.State.Item(ctx, p.ItemID)
		if errors.Is(err, state.ErrNotFound) {
			continue // deleted a moment ago
		}
		if err != nil {
			return activity{}, err
		}
		if edits.LocalOnly(it.Name) {
			act.keeping[it.ID] = true
		} else {
			act.syncing[it.ID] = true
		}
	}
	return act, nil
}

func (s *Service) isOnline(it state.Item, act activity) bool {
	return !act.keeping[it.ID] && !s.Cache.Has(it.ID, it.CTag)
}

// isFolderOnline reports whether a file somewhere in the folder is only on
// OneDrive, or there are no files at all. It stops at the first such file, so
// large folders are usually quick.
func (s *Service) isFolderOnline(ctx context.Context, folderID string, act activity) (bool, error) {
	empty := true
	folders := []string{folderID}
	for i := 0; i < len(folders); i++ { // folders grows as they are found
		children, err := s.State.Children(ctx, folders[i])
		if err != nil {
			return false, err
		}
		for _, it := range children {
			if it.IsFolder {
				folders = append(folders, it.ID)
				continue
			}
			empty = false
			if s.isOnline(it, act) {
				return true, nil
			}
		}
	}
	return empty, nil
}

// above returns the IDs of the folders that contain the item, from the
// innermost to the root. If the item was deleted, there are none.
func (s *Service) above(ctx context.Context, id string) ([]string, error) {
	var ids []string
	for {
		it, err := s.State.Item(ctx, id)
		if errors.Is(err, state.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if it.ParentID == "" || slices.Contains(ids, it.ParentID) {
			return ids, nil
		}
		id = it.ParentID
		ids = append(ids, id)
	}
}

// watchFiles calls OnFilesChanged when files change their state, until ctx is
// done.
func (s *Service) watchFiles(ctx context.Context) {
	w := &filesWatcher{s: s}
	ticker := time.NewTicker(orDefault(s.WatchInterval, DefaultWatchInterval))
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		folders, err := w.changed(ctx)
		if err != nil {
			if ctx.Err() == nil {
				s.logger().Warn("could not tell which files changed their state", "err", err)
			}
			continue
		}
		if len(folders) > 0 {
			s.OnFilesChanged(folders)
		}
	}
}

// filesWatcher finds the files that changed their state since it last looked.
type filesWatcher struct {
	s       *Service
	syncing map[string]bool
}

// changed returns the paths of the folders whose Files are different now.
func (w *filesWatcher) changed(ctx context.Context) ([]string, error) {
	ids := w.s.Cache.TakeChanged()
	act, err := w.s.activity(ctx)
	if err != nil {
		return nil, err
	}
	for id := range act.syncing {
		if !w.syncing[id] {
			ids = append(ids, id)
		}
	}
	for id := range w.syncing {
		if !act.syncing[id] {
			ids = append(ids, id)
		}
	}
	w.syncing = act.syncing

	var paths []string
	seen := make(map[string]bool)
	for _, id := range ids {
		above, err := w.s.above(ctx, id)
		if err != nil {
			return nil, err
		}
		for _, folder := range above {
			if seen[folder] {
				continue
			}
			seen[folder] = true
			path, err := w.s.State.Path(ctx, folder)
			if err != nil {
				return nil, err
			}
			paths = append(paths, "/"+path)
		}
	}
	return paths, nil
}
