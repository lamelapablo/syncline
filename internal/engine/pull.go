// Package engine is Syncline's sync engine. Today it implements one-way
// sync from OneDrive to a local folder ("pull").
package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/lamelapablo/syncline/internal/graph"
	"github.com/lamelapablo/syncline/internal/state"
)

// Remote is the part of OneDrive the engine needs. *graph.Client
// implements it.
type Remote interface {
	Delta(ctx context.Context, link string) (graph.DeltaResult, error)
	Download(ctx context.Context, id string, w io.Writer) (int64, error)
}

// Trasher moves a local file or folder to the trash. *trash.Trash
// implements it.
type Trasher interface {
	Move(path string) error
}

// Engine syncs a OneDrive drive into the local folder Root.
type Engine struct {
	Remote  Remote
	State   *state.Store
	Trash   Trasher
	Root    string // absolute path of the local sync folder
	Workers int    // parallel downloads; 4 if zero
}

// Summary counts what a pull did.
type Summary struct {
	Folders    int // folders created
	Downloaded int // files downloaded (new or changed)
	Moved      int // files or folders moved or renamed
	Trashed    int // files or folders moved to the trash
	Failed     int // items that could not be synced; retried next time
}

// tempPrefix starts the name of files being downloaded. They are hidden,
// and renamed to their real name only once complete.
const tempPrefix = ".syncline-"

// download is a file that must be fetched.
type download struct {
	item graph.DriveItem
	path string // local path
}

// Pull brings the local folder up to date with OneDrive. Problems with
// individual items do not stop the pull: they are counted in Summary.Failed,
// returned together as the error, and retried on the next pull, because the
// saved delta link only advances when everything succeeded.
func (e *Engine) Pull(ctx context.Context) (Summary, error) {
	var sum Summary
	if err := os.MkdirAll(e.Root, 0o755); err != nil {
		return sum, fmt.Errorf("creating sync folder: %w", err)
	}

	link, err := e.State.DeltaLink(ctx)
	if err != nil {
		return sum, err
	}
	changes, err := e.Remote.Delta(ctx, link)
	if errors.Is(err, graph.ErrResyncRequired) {
		// The saved link is too old: list everything again. Unchanged files
		// are recognized by their cTag and not downloaded again.
		changes, err = e.Remote.Delta(ctx, "")
	}
	if err != nil {
		return sum, err
	}

	// Phase 1, in order: create folders, move, trash, and decide which
	// files to download. Graph lists parents before children, so a folder
	// always exists before anything is put in it.
	var (
		downloads []download
		failures  []error
	)
	err = e.State.InTx(ctx, func(tx *state.Store) error {
		for _, item := range changes.Items {
			dl, err := e.apply(ctx, tx, item, &sum)
			if err != nil {
				failures = append(failures, err)
				continue
			}
			if dl != nil {
				downloads = append(downloads, *dl)
			}
		}
		return nil
	})
	if err != nil {
		return sum, err
	}

	// Phase 2, in parallel: download.
	done, dlFailures := e.downloadAll(ctx, downloads)
	sum.Downloaded = len(done)
	failures = append(failures, dlFailures...)
	sum.Failed = len(failures)

	// Phase 3: remember what is now on disk, and move the delta link
	// forward only if nothing failed.
	err = e.State.InTx(ctx, func(tx *state.Store) error {
		for _, item := range done {
			if err := tx.PutItem(ctx, stateItem(item, item.CTag)); err != nil {
				return err
			}
		}
		if len(failures) == 0 {
			return tx.SetDeltaLink(ctx, changes.DeltaLink)
		}
		return nil
	})
	if err != nil {
		return sum, err
	}
	return sum, errors.Join(failures...)
}

// apply handles one changed item: it updates the local folder (except for
// downloads, which it returns) and the state.
func (e *Engine) apply(ctx context.Context, tx *state.Store, item graph.DriveItem, sum *Summary) (*download, error) {
	switch {
	case item.IsRoot():
		return nil, tx.PutItem(ctx, state.Item{ID: item.ID, IsFolder: true})
	case item.IsDeleted():
		return nil, e.applyDeletion(ctx, tx, item, sum)
	}

	if err := checkName(item.Name); err != nil {
		return nil, err
	}
	if item.ParentReference == nil {
		return nil, fmt.Errorf("%s: no parent", item.Name)
	}
	parentPath, err := tx.Path(ctx, item.ParentReference.ID)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", item.Name, err)
	}
	relPath := path.Join(parentPath, item.Name)
	localPath := e.local(relPath)

	known, err := tx.Item(ctx, item.ID)
	isKnown := err == nil
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return nil, err
	}

	// Renamed or moved since last time: move the local copy along.
	if isKnown {
		oldPath, err := tx.Path(ctx, item.ID)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", relPath, err)
		}
		if oldPath != relPath {
			moved, err := moveLocal(e.local(oldPath), localPath)
			if err != nil {
				return nil, fmt.Errorf("moving %s to %s: %w", oldPath, relPath, err)
			}
			if moved {
				sum.Moved++
			}
		}
	}

	if item.IsFolder() {
		created, err := mkdir(localPath)
		if err != nil {
			return nil, fmt.Errorf("creating %s: %w", relPath, err)
		}
		if created {
			sum.Folders++
		}
		return nil, tx.PutItem(ctx, stateItem(item, item.CTag))
	}

	// A file. Keep the old cTag until the new content is actually on disk.
	if err := tx.PutItem(ctx, stateItem(item, known.CTag)); err != nil {
		return nil, err
	}
	if !isKnown || known.CTag != item.CTag || !exists(localPath) {
		return &download{item: item, path: localPath}, nil
	}
	return nil, nil
}

func (e *Engine) applyDeletion(ctx context.Context, tx *state.Store, item graph.DriveItem, sum *Summary) error {
	relPath, err := tx.Path(ctx, item.ID)
	if errors.Is(err, state.ErrNotFound) {
		return nil // never synced, so nothing to remove
	}
	if err != nil {
		return err
	}

	err = e.Trash.Move(e.local(relPath))
	switch {
	case err == nil:
		sum.Trashed++
	case errors.Is(err, fs.ErrNotExist):
		// Already gone locally.
	default:
		return fmt.Errorf("trashing %s: %w", relPath, err)
	}
	return tx.DeleteItem(ctx, item.ID)
}

// downloadAll downloads files with e.Workers goroutines. It returns the
// items that were downloaded and an error for each one that was not.
func (e *Engine) downloadAll(ctx context.Context, downloads []download) ([]graph.DriveItem, []error) {
	workers := e.Workers
	if workers <= 0 {
		workers = 4
	}

	type result struct {
		item graph.DriveItem
		err  error
	}
	jobs := make(chan download)
	results := make(chan result)

	// Workers: each takes jobs until the channel is closed.
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for dl := range jobs {
				err := e.downloadFile(ctx, dl)
				if err != nil {
					err = fmt.Errorf("downloading %s: %w", dl.item.Name, err)
				}
				results <- result{item: dl.item, err: err}
			}
		}()
	}

	// Feed the jobs, then close the channel so the workers' loops end.
	go func() {
		defer close(jobs)
		for _, dl := range downloads {
			jobs <- dl
		}
	}()

	// Close results once every worker has finished, which ends the loop below.
	go func() {
		wg.Wait()
		close(results)
	}()

	var (
		done     []graph.DriveItem
		failures []error
	)
	for r := range results {
		if r.err != nil {
			failures = append(failures, r.err)
		} else {
			done = append(done, r.item)
		}
	}
	return done, failures
}

// downloadFile writes the file to a temporary file next to its destination
// and renames it into place, so a partial download never replaces a good
// file.
func (e *Engine) downloadFile(ctx context.Context, dl download) (err error) {
	dir := filepath.Dir(dl.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, tempPrefix+"*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmp.Name()) // best-effort cleanup; report the real error
		}
	}()

	if _, err := e.Remote.Download(ctx, dl.item.ID, tmp); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chtimes(tmp.Name(), time.Time{}, dl.item.LastModified); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), dl.path)
}

// local converts a drive path ("Docs/a.txt") into a local one.
func (e *Engine) local(rel string) string {
	return filepath.Join(e.Root, filepath.FromSlash(rel))
}

// checkName rejects names that could escape the sync folder or that Linux
// cannot store. OneDrive does not allow them, but the engine does not rely
// on that.
func checkName(name string) error {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\x00") {
		return fmt.Errorf("refusing unsafe file name %q", name)
	}
	return nil
}

func stateItem(item graph.DriveItem, ctag string) state.Item {
	it := state.Item{ID: item.ID, Name: item.Name, IsFolder: item.IsFolder(), CTag: ctag}
	if item.ParentReference != nil {
		it.ParentID = item.ParentReference.ID
	}
	return it
}

// moveLocal renames from to to. It reports false, without error, when from
// no longer exists: the move already happened, or the item was removed
// locally and will be downloaded again.
func moveLocal(from, to string) (bool, error) {
	if !exists(from) {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return false, err
	}
	if err := os.Rename(from, to); err != nil {
		return false, err
	}
	return true, nil
}

// mkdir creates the folder and reports whether it did not exist before.
func mkdir(dir string) (bool, error) {
	if exists(dir) {
		return false, nil
	}
	return true, os.MkdirAll(dir, 0o755)
}

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}
