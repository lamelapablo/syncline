package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Upload is an upload session that OneDrive has open: a large file sent in
// part.
type Upload struct {
	ItemID string // the file here
	What   string // what is being uploaded, in the caller's terms
	URL    string // where to send it; whoever has it can write to the session
}

// SaveUpload records an open session, in place of any other of the same file.
func (s *Store) SaveUpload(ctx context.Context, u Upload) error {
	_, err := s.exec(ctx, `INSERT OR REPLACE INTO uploads (item_id, what, url) VALUES (?, ?, ?)`,
		u.ItemID, u.What, u.URL)
	if err != nil {
		return fmt.Errorf("saving the upload of %s: %w", u.ItemID, err)
	}
	return nil
}

// Upload returns the open session of a file, or ErrNotFound.
func (s *Store) Upload(ctx context.Context, itemID string) (Upload, error) {
	u := Upload{ItemID: itemID}
	err := s.q.QueryRowContext(ctx, `SELECT what, url FROM uploads WHERE item_id = ?`, itemID).Scan(&u.What, &u.URL)
	if errors.Is(err, sql.ErrNoRows) {
		return Upload{}, ErrNotFound
	}
	if err != nil {
		return Upload{}, fmt.Errorf("reading the upload of %s: %w", itemID, err)
	}
	return u, nil
}

// OrphanUploads returns the IDs of the files that have an open session but no
// change left to upload, such as those deleted meanwhile.
func (s *Store) OrphanUploads(ctx context.Context) (ids []string, err error) {
	rows, err := s.q.QueryContext(ctx,
		`SELECT item_id FROM uploads WHERE item_id NOT IN (SELECT item_id FROM pending) ORDER BY item_id`)
	if err != nil {
		return nil, fmt.Errorf("listing orphan uploads: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("listing orphan uploads: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing orphan uploads: %w", err)
	}
	return ids, nil
}

// DeleteUpload forgets the session of a file, if there is one.
func (s *Store) DeleteUpload(ctx context.Context, itemID string) error {
	if _, err := s.exec(ctx, `DELETE FROM uploads WHERE item_id = ?`, itemID); err != nil {
		return fmt.Errorf("forgetting the upload of %s: %w", itemID, err)
	}
	return nil
}
