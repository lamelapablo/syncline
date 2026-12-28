package mount

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/lamelapablo/syncline/internal/edits"
	"github.com/lamelapablo/syncline/internal/state"
)

// Status is what a Service is doing, each list by name.
type Status struct {
	Uploading   []edits.Transfer
	Downloading []edits.Transfer
	Waiting     []string // names of the files with changes still to be uploaded
}

// Status returns what is being transferred and what waits to be uploaded. It
// may be called at any time.
func (s *Service) Status(ctx context.Context) (Status, error) {
	var st Status
	if s.Uploader != nil {
		up, err := s.Uploader.Status(ctx)
		if err != nil {
			return Status{}, err
		}
		st.Uploading, st.Waiting = up.Uploading, up.Waiting
	}
	for _, d := range s.Cache.Downloads() {
		item, err := s.State.Item(ctx, d.ID)
		if errors.Is(err, state.ErrNotFound) {
			continue // deleted a moment ago
		}
		if err != nil {
			return Status{}, err
		}
		// The size may have changed on OneDrive since the last refresh.
		st.Downloading = append(st.Downloading,
			edits.Transfer{Name: item.Name, Done: min(d.Received, item.Size), Size: item.Size})
	}
	slices.SortFunc(st.Downloading, func(a, b edits.Transfer) int { return strings.Compare(a.Name, b.Name) })
	return st, nil
}
