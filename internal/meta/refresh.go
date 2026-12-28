// Package meta keeps the metadata in the state database (names, folders,
// sizes, dates, content tags) in step with OneDrive, using the delta API.
// It never downloads file contents.
package meta

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/lamelapablo/syncline/internal/graph"
	"github.com/lamelapablo/syncline/internal/state"
)

// Remote is the part of OneDrive the refresher needs. *graph.Client
// implements it.
type Remote interface {
	Delta(ctx context.Context, link string) (graph.DeltaResult, error)
}

// Refresher applies OneDrive's changes to the state database.
type Refresher struct {
	Remote Remote
	State  *state.Store
}

// Result says what a refresh changed, so callers can drop cached contents and
// update what is on screen.
type Result struct {
	Changed []string // files whose content changed (new cTag)
	Removed []string // items that no longer exist, including folder contents and those deleted here
	Folders []string // folders in which something visible changed
	Skipped int      // items ignored because of unsafe names
}

func (r *Result) folderChanged(id string) {
	if !slices.Contains(r.Folders, id) {
		r.Folders = append(r.Folders, id)
	}
}

// Refresh fetches the changes since the last refresh and applies them, all
// in one transaction: either every change and the new delta link are saved,
// or nothing is.
func (r *Refresher) Refresh(ctx context.Context) (Result, error) {
	link, err := r.State.DeltaLink(ctx)
	if err != nil {
		return Result{}, err
	}
	changes, err := r.Remote.Delta(ctx, link)
	if errors.Is(err, graph.ErrResyncRequired) {
		link = ""
		changes, err = r.Remote.Delta(ctx, link)
	}
	if err != nil {
		return Result{}, err
	}
	// A listing from an empty link contains every item that exists, but no
	// deletions: anything stored that it does not mention must be swept.
	fullListing := link == ""

	var res Result
	err = r.State.InTx(ctx, func(tx *state.Store) error {
		res = Result{}
		local, err := pendingItems(ctx, tx)
		if err != nil {
			return err
		}
		seen := make(map[string]bool, len(changes.Items))
		for _, item := range changes.Items {
			seen[item.ID] = true
			if err := apply(ctx, tx, item, &res); err != nil {
				return err
			}
		}
		if fullListing {
			if err := sweep(ctx, tx, seen, &res); err != nil {
				return err
			}
		}
		if err := restore(ctx, tx, local, &res); err != nil {
			return err
		}
		if err := dropMissing(ctx, tx, &res.Folders); err != nil {
			return err
		}
		return tx.SetDeltaLink(ctx, changes.DeltaLink)
	})
	if err != nil {
		return Result{}, fmt.Errorf("saving drive changes: %w", err)
	}
	return res, nil
}

func apply(ctx context.Context, tx *state.Store, item graph.DriveItem, res *Result) error {
	switch {
	case item.IsRoot():
		return tx.PutItem(ctx, state.Item{ID: item.ID, IsFolder: true})
	case item.IsDeleted():
		return remove(ctx, tx, item.ID, res)
	case !safeName(item.Name) || item.ParentReference == nil:
		res.Skipped++
		return nil
	}

	now := state.Item{
		ID:       item.ID,
		ParentID: item.ParentReference.ID,
		Name:     item.Name,
		IsFolder: item.IsFolder(),
		Size:     item.Size,
		ModTime:  item.LastModified,
		CTag:     item.CTag,
	}
	known, err := tx.Item(ctx, item.ID)
	switch {
	case err == nil:
		if !item.IsFolder() && known.CTag != item.CTag {
			res.Changed = append(res.Changed, item.ID)
		}
		if known.CTag == item.CTag && graph.SameDate(known.ModTime, now.ModTime) {
			// Keep the precise date of a file saved here: programs take any
			// difference for a change.
			now.ModTime = known.ModTime
		}
		if looksDifferent(known, now) {
			res.folderChanged(known.ParentID)
			res.folderChanged(now.ParentID)
		}
	case errors.Is(err, state.ErrNotFound):
		res.folderChanged(now.ParentID)
	default:
		return err
	}
	return tx.PutItem(ctx, now)
}

// looksDifferent reports whether a listing of the item's folder changes when
// a becomes b. A folder's size and cTag change with anything inside it, but
// are not shown.
func looksDifferent(a, b state.Item) bool {
	if a.ParentID != b.ParentID || a.Name != b.Name || !a.ModTime.Equal(b.ModTime) {
		return true
	}
	return !b.IsFolder && (a.Size != b.Size || a.CTag != b.CTag)
}

// dropMissing removes the IDs of items that no longer exist.
func dropMissing(ctx context.Context, tx *state.Store, ids *[]string) error {
	var existing []string
	for _, id := range *ids {
		_, err := tx.Item(ctx, id)
		if errors.Is(err, state.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		existing = append(existing, id)
	}
	*ids = existing
	return nil
}

// pendingItems returns the items with local changes not uploaded yet.
func pendingItems(ctx context.Context, tx *state.Store) ([]state.Item, error) {
	pending, err := tx.AllPending(ctx)
	if err != nil {
		return nil, err
	}
	var items []state.Item
	for _, p := range pending {
		it, err := tx.Item(ctx, p.ItemID)
		if errors.Is(err, state.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		items = append(items, it)
	}
	return items, nil
}

// restore puts back the items that were removed although they have local
// changes: the upload needs their name and folder to save those changes.
func restore(ctx context.Context, tx *state.Store, items []state.Item, res *Result) error {
	for _, it := range items {
		_, err := tx.Item(ctx, it.ID)
		if err == nil {
			continue
		}
		if !errors.Is(err, state.ErrNotFound) {
			return err
		}
		if err := tx.PutItem(ctx, it); err != nil {
			return err
		}
		res.Removed = slices.DeleteFunc(res.Removed, func(id string) bool { return id == it.ID })
	}
	return nil
}

// remove deletes an item and everything inside it, recording every ID.
func remove(ctx context.Context, tx *state.Store, id string, res *Result) error {
	item, err := tx.Item(ctx, id)
	if errors.Is(err, state.ErrNotFound) {
		// Deleted through the mount, or never stored. In the first case its
		// content may still be cached.
		res.Removed = append(res.Removed, id)
		return nil
	}
	if err != nil {
		return err
	}
	ids, err := subtree(ctx, tx, id)
	if err != nil {
		return err
	}
	res.folderChanged(item.ParentID)
	res.Removed = append(res.Removed, ids...)
	return tx.DeleteItem(ctx, id)
}

// subtree returns id and the IDs of everything below it.
func subtree(ctx context.Context, tx *state.Store, id string) ([]string, error) {
	ids := []string{id}
	for i := 0; i < len(ids); i++ { // ids grows as children are found
		children, err := tx.Children(ctx, ids[i])
		if err != nil {
			return nil, err
		}
		for _, c := range children {
			ids = append(ids, c.ID)
		}
	}
	return ids, nil
}

// sweep removes every stored item a full listing did not mention.
func sweep(ctx context.Context, tx *state.Store, seen map[string]bool, res *Result) error {
	ids, err := tx.IDs(ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		res.Removed = append(res.Removed, id)
		item, err := tx.Item(ctx, id)
		if errors.Is(err, state.ErrNotFound) {
			continue // deleted with its folder
		}
		if err != nil {
			return err
		}
		res.folderChanged(item.ParentID)
		if err := tx.DeleteItem(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

// safeName reports whether a name from the server can be used as a single
// path component. OneDrive never sends such names, but the filesystem must
// not depend on that: a name like "../x" would point outside its folder.
func safeName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\x00")
}
