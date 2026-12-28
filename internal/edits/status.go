package edits

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/lamelapablo/syncline/internal/state"
)

// Status is what an Uploader is doing.
type Status struct {
	Uploading []Transfer
	Waiting   []string // names of the files with changes still to be uploaded
}

// Transfer is an upload or a download under way.
type Transfer struct {
	Name string
	Done int64 // bytes that have arrived; small uploads go from 0 to the end
	Size int64
}

// Status returns what is being uploaded and what waits for it, by name. It
// may be called at any time.
func (u *Uploader) Status(ctx context.Context) (Status, error) {
	// Read before the list of changes: an upload that ends in between is then
	// shown a last time, instead of as waiting again.
	active := u.progress.all()
	pending, err := u.Edits.cfg.State.AllPending(ctx)
	if err != nil {
		return Status{}, err
	}
	var s Status
	for _, t := range active {
		s.Uploading = append(s.Uploading, t)
	}
	for _, p := range pending {
		if _, ok := active[p.ItemID]; ok {
			continue
		}
		item, err := u.Edits.cfg.State.Item(ctx, p.ItemID)
		if errors.Is(err, state.ErrNotFound) {
			continue // uploaded or deleted a moment ago
		}
		if err != nil {
			return Status{}, err
		}
		if !localOnly(item.Name) {
			s.Waiting = append(s.Waiting, item.Name)
		}
	}
	slices.SortFunc(s.Uploading, func(a, b Transfer) int { return strings.Compare(a.Name, b.Name) })
	slices.Sort(s.Waiting)
	return s, nil
}

// progress records the uploads under way, by item ID. Its zero value is ready
// to use. Small and large files are uploaded by different goroutines, and
// Status is called from others, hence the mutex.
type progress struct {
	mu     sync.Mutex
	active map[string]Transfer
}

func (p *progress) set(j *job, sent int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.active == nil {
		p.active = make(map[string]Transfer)
	}
	p.active[j.p.ItemID] = Transfer{Name: j.item.Name, Done: sent, Size: j.size}
}

func (p *progress) remove(j *job) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.active, j.p.ItemID)
}

// all returns a copy, which the caller can read without the lock.
func (p *progress) all() map[string]Transfer {
	p.mu.Lock()
	defer p.mu.Unlock()
	return maps.Clone(p.active)
}
