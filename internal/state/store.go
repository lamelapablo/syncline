// Package state keeps Syncline's record of the drive as of the last sync, in
// a SQLite database: every known item, and the delta link to resume from.
package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite" // registers the "sqlite" database/sql driver
)

// ErrNotFound means the store has no item with the requested ID.
var ErrNotFound = errors.New("item not found")

// Item is what the store remembers about a drive item.
type Item struct {
	ID       string
	ParentID string // empty for the drive's root
	Name     string // empty for the drive's root
	IsFolder bool
	CTag     string // content tag of the version on disk
}

// querier is what both *sql.DB and *sql.Tx can do, so the same methods work
// inside and outside a transaction.
type querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Store is the sync state database. A Store returned by Open is safe for
// concurrent use; one passed to an InTx callback is not.
type Store struct {
	db *sql.DB
	q  querier // db, or the transaction inside InTx
}

const schema = `
CREATE TABLE IF NOT EXISTS meta (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS items (
	id        TEXT PRIMARY KEY,
	parent_id TEXT,                -- NULL for the root
	name      TEXT NOT NULL,
	is_folder INTEGER NOT NULL,
	ctag      TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS items_parent ON items(parent_id);
`

// DefaultPath returns where Syncline keeps its state by default:
// $XDG_STATE_HOME/syncline/state.db, usually ~/.local/state/syncline/state.db.
func DefaultPath() (string, error) {
	dir := os.Getenv("XDG_STATE_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("finding state directory: %w", err)
		}
		dir = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(dir, "syncline", "state.db"), nil
}

// Open opens the database at path, creating it and its directory if needed.
func Open(ctx context.Context, path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("creating state directory: %w", err)
	}

	// WAL lets readers work while a writer is busy; busy_timeout makes a
	// connection wait for a lock instead of failing at once.
	dsn := "file:" + (&url.URL{Path: path}).EscapedPath() +
		"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("opening state database: %w", err)
	}
	if _, err := db.ExecContext(ctx, schema); err != nil {
		_ = db.Close() // already failing; report the schema error
		return nil, fmt.Errorf("creating state schema: %w", err)
	}
	return &Store{db: db, q: db}, nil
}

// Close closes the database.
func (s *Store) Close() error {
	return s.db.Close()
}

// InTx runs fn inside a transaction. If fn returns an error, nothing it wrote
// is kept; otherwise everything is committed together.
func (s *Store) InTx(ctx context.Context, fn func(tx *Store) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("starting transaction: %w", err)
	}
	if err := fn(&Store{db: s.db, q: tx}); err != nil {
		_ = tx.Rollback() // the error from fn is the one that matters
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("committing transaction: %w", err)
	}
	return nil
}

// DeltaLink returns the saved delta link, or "" if there is none yet.
func (s *Store) DeltaLink(ctx context.Context) (string, error) {
	var link string
	err := s.q.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'delta_link'`).Scan(&link)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("reading delta link: %w", err)
	}
	return link, nil
}

// SetDeltaLink saves the delta link to resume from next time.
func (s *Store) SetDeltaLink(ctx context.Context, link string) error {
	_, err := s.q.ExecContext(ctx,
		`INSERT INTO meta (key, value) VALUES ('delta_link', ?)
		 ON CONFLICT (key) DO UPDATE SET value = excluded.value`, link)
	if err != nil {
		return fmt.Errorf("saving delta link: %w", err)
	}
	return nil
}

// PutItem inserts it, or replaces the item with the same ID.
func (s *Store) PutItem(ctx context.Context, it Item) error {
	_, err := s.q.ExecContext(ctx,
		`INSERT INTO items (id, parent_id, name, is_folder, ctag) VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT (id) DO UPDATE SET
		   parent_id = excluded.parent_id, name = excluded.name,
		   is_folder = excluded.is_folder, ctag = excluded.ctag`,
		it.ID, nullIfEmpty(it.ParentID), it.Name, it.IsFolder, it.CTag)
	if err != nil {
		return fmt.Errorf("saving item %s: %w", it.ID, err)
	}
	return nil
}

// Item returns the item with the given ID, or ErrNotFound.
func (s *Store) Item(ctx context.Context, id string) (Item, error) {
	var (
		it       Item
		parentID sql.NullString
	)
	err := s.q.QueryRowContext(ctx,
		`SELECT id, parent_id, name, is_folder, ctag FROM items WHERE id = ?`, id).
		Scan(&it.ID, &parentID, &it.Name, &it.IsFolder, &it.CTag)
	if errors.Is(err, sql.ErrNoRows) {
		return Item{}, ErrNotFound
	}
	if err != nil {
		return Item{}, fmt.Errorf("reading item %s: %w", id, err)
	}
	it.ParentID = parentID.String
	return it, nil
}

// DeleteItem removes the item and, if it is a folder, everything inside it.
func (s *Store) DeleteItem(ctx context.Context, id string) error {
	_, err := s.q.ExecContext(ctx,
		`WITH RECURSIVE subtree(id) AS (
		   SELECT ?
		   UNION ALL
		   SELECT items.id FROM items JOIN subtree ON items.parent_id = subtree.id
		 )
		 DELETE FROM items WHERE id IN (SELECT id FROM subtree)`, id)
	if err != nil {
		return fmt.Errorf("deleting item %s: %w", id, err)
	}
	return nil
}

// maxDepth guards against a parent cycle making Path loop forever.
const maxDepth = 1000

// Path returns the item's path relative to the drive root, using "/" as the
// separator, for example "Docs/Work/report.pdf". The root's path is "".
func (s *Store) Path(ctx context.Context, id string) (string, error) {
	// Walk up the parent chain, from the item to the root.
	rows, err := s.q.QueryContext(ctx,
		`WITH RECURSIVE chain(id, parent_id, name, depth) AS (
		   SELECT id, parent_id, name, 0 FROM items WHERE id = ?
		   UNION ALL
		   SELECT items.id, items.parent_id, items.name, chain.depth + 1
		   FROM items JOIN chain ON items.id = chain.parent_id
		   WHERE chain.depth < ?
		 )
		 SELECT parent_id, name FROM chain ORDER BY depth DESC`, id, maxDepth)
	if err != nil {
		return "", fmt.Errorf("finding path of %s: %w", id, err)
	}
	defer rows.Close()

	var names []string // from the top ancestor down to the item
	first := true
	for rows.Next() {
		var (
			parentID sql.NullString
			name     string
		)
		if err := rows.Scan(&parentID, &name); err != nil {
			return "", fmt.Errorf("finding path of %s: %w", id, err)
		}
		if first {
			// The top of the chain must be the root; anything else means a
			// parent is missing from the store.
			if parentID.Valid {
				return "", fmt.Errorf("finding path of %s: parent %s is unknown", id, parentID.String)
			}
			first = false
			continue // the root contributes no name
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("finding path of %s: %w", id, err)
	}
	if first {
		return "", ErrNotFound
	}
	return strings.Join(names, "/"), nil
}

func nullIfEmpty(s string) sql.NullString {
	return sql.NullString{String: s, Valid: s != ""}
}
