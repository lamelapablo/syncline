package state

import (
	"context"
	"fmt"
	"time"
)

// Pending is a file changed locally whose content has not reached OneDrive.
type Pending struct {
	ItemID string

	// BaseCTag is the version on OneDrive the local change started from. If
	// OneDrive has a different one at upload time, there is a conflict.
	// Empty for a file that was created locally.
	BaseCTag string

	// Revision grows with every local change, so an upload can tell whether
	// the file changed again while it was being sent.
	Revision int64

	ChangedAt time.Time // when the last local change was made
}

// MarkPending records that the file with the given ID changed locally at the
// given time. baseCTag is kept only the first time: later changes still build
// on the version the first one started from.
func (s *Store) MarkPending(ctx context.Context, id, baseCTag string, at time.Time) error {
	_, err := s.q.ExecContext(ctx,
		`INSERT INTO pending (item_id, base_ctag, revision, changed_ns)
		 VALUES (?, ?, 1, ?)
		 ON CONFLICT (item_id) DO UPDATE SET
		   revision = revision + 1, changed_ns = excluded.changed_ns`,
		id, baseCTag, toNanos(at))
	if err != nil {
		return fmt.Errorf("marking %s as pending: %w", id, err)
	}
	return nil
}

// PendingUploads returns the files waiting to be uploaded whose last change
// was made at cutoff or earlier, oldest first. A cutoff slightly in the past
// leaves out files that are still being saved.
func (s *Store) PendingUploads(ctx context.Context, cutoff time.Time) ([]Pending, error) {
	return s.queryPending(ctx, `WHERE changed_ns <= ?`, toNanos(cutoff))
}

// AllPending returns every file waiting to be uploaded, oldest first.
func (s *Store) AllPending(ctx context.Context) ([]Pending, error) {
	return s.queryPending(ctx, ``)
}

// queryPending returns the pending files that match the WHERE clause where.
func (s *Store) queryPending(ctx context.Context, where string, args ...any) ([]Pending, error) {
	rows, err := s.q.QueryContext(ctx,
		`SELECT item_id, base_ctag, revision, changed_ns FROM pending `+where+
			` ORDER BY changed_ns, item_id`, args...)
	if err != nil {
		return nil, fmt.Errorf("listing pending uploads: %w", err)
	}
	defer rows.Close()

	var pending []Pending
	for rows.Next() {
		var (
			p         Pending
			changedNs int64
		)
		if err := rows.Scan(&p.ItemID, &p.BaseCTag, &p.Revision, &changedNs); err != nil {
			return nil, fmt.Errorf("listing pending uploads: %w", err)
		}
		p.ChangedAt = fromNanos(changedNs)
		pending = append(pending, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing pending uploads: %w", err)
	}
	return pending, nil
}

// RebasePending changes the version the local change builds on. It is for a
// file that changed again during its upload: what is left to send now builds
// on the version that upload created.
func (s *Store) RebasePending(ctx context.Context, id, baseCTag string) error {
	_, err := s.q.ExecContext(ctx,
		`UPDATE pending SET base_ctag = ? WHERE item_id = ?`, baseCTag, id)
	if err != nil {
		return fmt.Errorf("rebasing pending %s: %w", id, err)
	}
	return nil
}

// ClearPending records that the given revision of the file was uploaded. It
// reports false, and keeps the file pending, if the file changed again since.
func (s *Store) ClearPending(ctx context.Context, id string, revision int64) (bool, error) {
	res, err := s.q.ExecContext(ctx,
		`DELETE FROM pending WHERE item_id = ? AND revision = ?`, id, revision)
	if err != nil {
		return false, fmt.Errorf("clearing pending %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("clearing pending %s: %w", id, err)
	}
	return n > 0, nil
}

// MovePending hands the local change of the file id over to newID, building on
// baseCTag. It is for a new file that changed again during its first upload,
// when OneDrive gave it its real ID.
func (s *Store) MovePending(ctx context.Context, id, newID, baseCTag string) error {
	_, err := s.q.ExecContext(ctx,
		`UPDATE pending SET item_id = ?, base_ctag = ? WHERE item_id = ?`, newID, baseCTag, id)
	if err != nil {
		return fmt.Errorf("moving pending %s: %w", id, err)
	}
	return nil
}

// DropPending forgets the local change of a file that was deleted, whatever
// its revision.
func (s *Store) DropPending(ctx context.Context, id string) error {
	if _, err := s.q.ExecContext(ctx, `DELETE FROM pending WHERE item_id = ?`, id); err != nil {
		return fmt.Errorf("dropping pending %s: %w", id, err)
	}
	return nil
}
