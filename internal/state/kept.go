package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// A mark says whether something is always kept on this computer. The mark of a
// folder also counts for everything in it that has no nearer one, including
// what is added later. So a folder can be kept except for one file.

// SetKept marks an item as always kept on this computer, or as not. The marks
// of what is in it are dropped, so that they all follow it.
func (s *Store) SetKept(ctx context.Context, id string, keep bool) error {
	err := s.InTx(ctx, func(tx *Store) error {
		if _, err := tx.exec(ctx, `WITH RECURSIVE `+subtree+
			` DELETE FROM kept WHERE item_id IN (SELECT id FROM subtree)`, id); err != nil {
			return err
		}
		inherited, err := tx.Kept(ctx, id)
		if err != nil || inherited == keep {
			return err
		}
		_, err = tx.exec(ctx, `INSERT INTO kept (item_id, keep) VALUES (?, ?)`, id, keep)
		return err
	})
	if err != nil {
		return fmt.Errorf("marking %s as kept or not: %w", id, err)
	}
	return nil
}

// subtree is the item given as a parameter and everything inside it.
const subtree = `subtree(id) AS (
	SELECT ?
	UNION
	SELECT items.id FROM items JOIN subtree ON items.parent_id = subtree.id
)`

// Kept reports whether an item is always kept on this computer.
func (s *Store) Kept(ctx context.Context, id string) (bool, error) {
	var keep bool
	err := s.q.QueryRowContext(ctx,
		`WITH RECURSIVE chain(id, depth) AS (
		   SELECT ?, 0
		   UNION ALL
		   SELECT items.parent_id, chain.depth + 1
		   FROM items JOIN chain ON items.id = chain.id
		   WHERE items.parent_id IS NOT NULL AND chain.depth < ?
		 )
		 SELECT kept.keep FROM chain JOIN kept ON kept.item_id = chain.id
		 ORDER BY chain.depth LIMIT 1`, id, maxDepth).Scan(&keep)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("reading whether %s is kept: %w", id, err)
	}
	return keep, nil
}

// KeptMarks returns the marks by item ID.
func (s *Store) KeptMarks(ctx context.Context) (map[string]bool, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT item_id, keep FROM kept`)
	if err != nil {
		return nil, fmt.Errorf("listing what is kept: %w", err)
	}
	defer rows.Close()
	marks := make(map[string]bool)
	for rows.Next() {
		var id string
		var keep bool
		if err := rows.Scan(&id, &keep); err != nil {
			return nil, fmt.Errorf("listing what is kept: %w", err)
		}
		marks[id] = keep
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing what is kept: %w", err)
	}
	return marks, nil
}

// KeptFiles returns every file, not folder, that is always kept on this
// computer, in no particular order.
func (s *Store) KeptFiles(ctx context.Context) ([]Item, error) {
	return s.queryItems(ctx,
		`WITH RECURSIVE inside(id) AS (
		   SELECT item_id FROM kept WHERE keep
		   UNION
		   SELECT items.id FROM items JOIN inside ON items.parent_id = inside.id
		   WHERE items.id NOT IN (SELECT item_id FROM kept)
		 )
		 SELECT `+itemColumns+` FROM items
		 WHERE id IN (SELECT id FROM inside) AND NOT is_folder`)
}

// Subtree returns an item and, if it is a folder, everything inside it.
func (s *Store) Subtree(ctx context.Context, id string) ([]Item, error) {
	return s.queryItems(ctx, `WITH RECURSIVE `+subtree+
		` SELECT `+itemColumns+` FROM items WHERE id IN (SELECT id FROM subtree)`, id)
}

func (s *Store) queryItems(ctx context.Context, query string, args ...any) ([]Item, error) {
	rows, err := s.q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("listing items: %w", err)
	}
	defer rows.Close()
	var items []Item
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, fmt.Errorf("listing items: %w", err)
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing items: %w", err)
	}
	return items, nil
}

// MoveKept hands the mark of the item id over to newID. It is for a new file,
// to which OneDrive gives its real ID when it is uploaded.
func (s *Store) MoveKept(ctx context.Context, id, newID string) error {
	if _, err := s.exec(ctx, `UPDATE OR REPLACE kept SET item_id = ? WHERE item_id = ?`, newID, id); err != nil {
		return fmt.Errorf("moving the mark of %s: %w", id, err)
	}
	return nil
}
