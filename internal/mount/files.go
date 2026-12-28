package mount

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"maps"
	"slices"
	"time"

	"github.com/lamelapablo/syncline/internal/edits"
	"github.com/lamelapablo/syncline/internal/state"
)

// FileState says where the content of a file is.
type FileState string

// The states of a file. A folder is Syncing if anything in it is, or else
// Online if anything in it is. One without files is Online too, unless it is
// always kept: Local would suggest that there is something to free.
const (
	Online  FileState = "online"  // only on OneDrive: downloaded when opened
	Local   FileState = "local"   // also on this computer
	Always  FileState = "always"  // like Local, and it stays so; see Service.Keep
	Syncing FileState = "syncing" // being transferred, or waiting for it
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
	busy, err := s.foldersAbove(ctx, maps.Values(act.syncing))
	if err != nil {
		return nil, err
	}
	folderKept, err := s.State.Kept(ctx, folder.ID)
	if err != nil {
		return nil, err
	}
	marks, err := s.State.KeptMarks(ctx)
	if err != nil {
		return nil, err
	}

	children, err := s.State.Children(ctx, folder.ID)
	if err != nil {
		return nil, err
	}
	files := make(map[string]FileState, len(children))
	for _, it := range children {
		if _, syncing := act.syncing[it.ID]; syncing || busy[it.ID] {
			files[it.Name] = Syncing
			continue
		}
		kept, marked := marks[it.ID]
		if !marked {
			kept = folderKept
		}
		online, empty := false, false
		if it.IsFolder {
			if online, empty, err = s.lookInside(ctx, it.ID, act); err != nil {
				return nil, err
			}
		} else {
			online = s.isOnline(it, act)
		}
		switch {
		case online || empty && !kept:
			files[it.Name] = Online
		case kept:
			files[it.Name] = Always
		default:
			files[it.Name] = Local
		}
	}
	return files, nil
}

// activity is what a Service is doing with its files, by item ID.
type activity struct {
	syncing map[string]string // with the ID of their folder
	keeping map[string]bool   // changed here, but never uploaded
}

func (s *Service) activity(ctx context.Context) (activity, error) {
	act := activity{syncing: make(map[string]string), keeping: make(map[string]bool)}
	for id, it := range s.missingNow() {
		act.syncing[id] = it.ParentID
	}
	for _, d := range s.Cache.Downloads() {
		if _, known := act.syncing[d.ID]; known {
			continue
		}
		it, err := s.State.Item(ctx, d.ID)
		if errors.Is(err, state.ErrNotFound) {
			continue // deleted a moment ago
		}
		if err != nil {
			return activity{}, err
		}
		act.syncing[it.ID] = it.ParentID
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
			act.syncing[it.ID] = it.ParentID
		}
	}
	return act, nil
}

func (s *Service) isOnline(it state.Item, act activity) bool {
	return !act.keeping[it.ID] && !s.Cache.Has(it.ID, it.CTag)
}

// lookInside reports whether a file somewhere in the folder is only on
// OneDrive, and whether there are no files at all. It stops at the first such
// file, so large folders are usually quick.
func (s *Service) lookInside(ctx context.Context, folderID string, act activity) (online, empty bool, err error) {
	empty = true
	folders := []string{folderID}
	for i := 0; i < len(folders); i++ { // folders grows as they are found
		children, err := s.State.Children(ctx, folders[i])
		if err != nil {
			return false, false, err
		}
		for _, it := range children {
			if it.IsFolder {
				folders = append(folders, it.ID)
				continue
			}
			empty = false
			if s.isOnline(it, act) {
				return true, false, nil
			}
		}
	}
	return false, empty, nil
}

// foldersAbove returns the IDs of the given folders and of all those that
// contain them, up to the root. Deleted ones are left out.
func (s *Service) foldersAbove(ctx context.Context, folders iter.Seq[string]) (map[string]bool, error) {
	seen := make(map[string]bool)
	for id := range folders {
		var path []string // from this folder up
		for id != "" && !seen[id] && !slices.Contains(path, id) {
			it, err := s.State.Item(ctx, id)
			if errors.Is(err, state.ErrNotFound) {
				path = nil
				break
			}
			if err != nil {
				return nil, err
			}
			path = append(path, id)
			id = it.ParentID
		}
		for _, p := range path {
			seen[p] = true
		}
	}
	return seen, nil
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
	syncing map[string]string
}

// changed returns the paths of the folders whose Files are different now.
func (w *filesWatcher) changed(ctx context.Context) ([]string, error) {
	changed := w.s.Cache.TakeChanged()
	folders := w.s.takeReported()
	if folders == nil {
		folders = make(map[string]bool)
	}
	act, err := w.s.activity(ctx)
	if err != nil {
		return nil, err
	}
	for id, folder := range act.syncing {
		if _, before := w.syncing[id]; !before {
			folders[folder] = true
		}
	}
	for id, folder := range w.syncing {
		if _, still := act.syncing[id]; !still {
			folders[folder] = true
		}
	}
	w.syncing = act.syncing
	for _, id := range changed {
		it, err := w.s.State.Item(ctx, id)
		if errors.Is(err, state.ErrNotFound) {
			continue // deleted meanwhile
		}
		if err != nil {
			return nil, err
		}
		folders[it.ParentID] = true
	}

	above, err := w.s.foldersAbove(ctx, maps.Keys(folders))
	if err != nil {
		return nil, err
	}
	var paths []string
	for folder := range above {
		path, err := w.s.State.Path(ctx, folder)
		if err != nil {
			return nil, err
		}
		paths = append(paths, "/"+path)
	}
	return paths, nil
}
