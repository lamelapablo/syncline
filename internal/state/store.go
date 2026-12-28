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
	"time"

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
	Size     int64     // bytes
	ModTime  time.Time // last modified on OneDrive; zero if unknown
	CTag     string    // content tag: changes whenever the content changes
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
	// turn has room for one value, held by whoever is writing. Nil inside InTx.
	turn chan struct{}
}

// migrations bring the schema from one version to the next. The database's
// user_version records how many have been applied. Never edit a migration
// that has shipped; append a new one instead.
var migrations = []string{
	// 1: initial schema.
	`CREATE TABLE IF NOT EXISTS meta (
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
	CREATE INDEX IF NOT EXISTS items_parent ON items(parent_id);`,

	// 2: size and modification time, needed to show files in a filesystem;
	// a unique (parent, name) index for looking up a folder's entries.
	`ALTER TABLE items ADD COLUMN size INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE items ADD COLUMN mtime_ns INTEGER NOT NULL DEFAULT 0;
	DROP INDEX IF EXISTS items_parent;
	CREATE INDEX items_parent_name ON items(parent_id, name);`,

	// 3: local changes waiting to be uploaded. No foreign key to items on
	// purpose: a change must survive its item being deleted on OneDrive.
	`CREATE TABLE pending (
		item_id    TEXT PRIMARY KEY,
		base_ctag  TEXT NOT NULL,      -- '' for files created locally
		revision   INTEGER NOT NULL,
		changed_ns INTEGER NOT NULL
	);`,

	// 4: large uploads under way, to continue or cancel them.
	`CREATE TABLE uploads (
		item_id TEXT PRIMARY KEY,
		what    TEXT NOT NULL,
		url     TEXT NOT NULL
	);`,

	// 5: what is always kept on this computer; see SetKept.
	`CREATE TABLE kept (
		item_id TEXT PRIMARY KEY,
		keep    INTEGER NOT NULL       -- 0: not, although a folder above is
	);`,
}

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

	// It holds the URLs of open uploads, which work without a token. SQLite
	// gives its other files the same mode.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("creating state database: %w", err)
	}
	if err := errors.Join(f.Chmod(0o600), f.Close()); err != nil {
		return nil, fmt.Errorf("protecting state database: %w", err)
	}

	// WAL lets readers work while a writer is busy; busy_timeout makes a
	// connection wait for a lock instead of failing at once. Transactions take
	// the write lock when they start (_txlock): one that reads first and
	// writes later would fail if another connection wrote in between.
	dsn := "file:" + (&url.URL{Path: path}).EscapedPath() +
		"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("opening state database: %w", err)
	}
	s := &Store{db: db, q: db, turn: make(chan struct{}, 1)}
	if err := s.migrate(ctx); err != nil {
		_ = db.Close() // already failing; report the migration error
		return nil, err
	}
	return s, nil
}

// migrate applies the migrations the database has not seen yet, each in its
// own transaction together with the version bump.
func (s *Store) migrate(ctx context.Context) error {
	var version int
	if err := s.db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return fmt.Errorf("reading schema version: %w", err)
	}
	if version > len(migrations) {
		return fmt.Errorf("state database has schema version %d, newer than this program supports (%d)",
			version, len(migrations))
	}

	for v := version; v < len(migrations); v++ {
		err := s.InTx(ctx, func(tx *Store) error {
			if _, err := tx.q.ExecContext(ctx, migrations[v]); err != nil {
				return err
			}
			// PRAGMA does not accept bound parameters; v is our own integer.
			_, err := tx.q.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version = %d`, v+1))
			return err
		})
		if err != nil {
			return fmt.Errorf("migrating state to version %d: %w", v+1, err)
		}
	}
	return nil
}

// Close closes the database.
func (s *Store) Close() error {
	return s.db.Close()
}

// takeTurn waits until no other goroutine is writing. The caller must call
// done afterwards.
//
// SQLite allows one writer at a time, but has no queue: a waiting writer just
// retries now and then, so an unlucky one could fail after busy_timeout. The
// senders blocked on a Go channel are served in order.
func (s *Store) takeTurn(ctx context.Context) (done func(), err error) {
	if s.turn == nil {
		return func() {}, nil // inside a transaction, which has the turn
	}
	select {
	case s.turn <- struct{}{}:
		return func() { <-s.turn }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// exec runs a statement that writes, in its turn.
func (s *Store) exec(ctx context.Context, query string, args ...any) (sql.Result, error) {
	done, err := s.takeTurn(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	return s.q.ExecContext(ctx, query, args...)
}

// InTx runs fn inside a transaction. If fn returns an error, nothing it wrote
// is kept; otherwise everything is committed together.
func (s *Store) InTx(ctx context.Context, fn func(tx *Store) error) error {
	done, err := s.takeTurn(ctx)
	if err != nil {
		return fmt.Errorf("starting transaction: %w", err)
	}
	defer done()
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
	_, err := s.exec(ctx,
		`INSERT INTO meta (key, value) VALUES ('delta_link', ?)
		 ON CONFLICT (key) DO UPDATE SET value = excluded.value`, link)
	if err != nil {
		return fmt.Errorf("saving delta link: %w", err)
	}
	return nil
}

// PutItem inserts it, or replaces the item with the same ID.
func (s *Store) PutItem(ctx context.Context, it Item) error {
	_, err := s.exec(ctx,
		`INSERT INTO items (id, parent_id, name, is_folder, size, mtime_ns, ctag)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (id) DO UPDATE SET
		   parent_id = excluded.parent_id, name = excluded.name,
		   is_folder = excluded.is_folder, size = excluded.size,
		   mtime_ns = excluded.mtime_ns, ctag = excluded.ctag`,
		it.ID, nullIfEmpty(it.ParentID), it.Name, it.IsFolder, it.Size, toNanos(it.ModTime), it.CTag)
	if err != nil {
		return fmt.Errorf("saving item %s: %w", it.ID, err)
	}
	return nil
}

// itemColumns lists the columns scanItem expects, in order.
const itemColumns = `id, parent_id, name, is_folder, size, mtime_ns, ctag`

// scanner is satisfied by both *sql.Row and *sql.Rows.
type scanner interface {
	Scan(dest ...any) error
}

func scanItem(sc scanner) (Item, error) {
	var (
		it       Item
		parentID sql.NullString
		mtimeNs  int64
	)
	if err := sc.Scan(&it.ID, &parentID, &it.Name, &it.IsFolder, &it.Size, &mtimeNs, &it.CTag); err != nil {
		return Item{}, err
	}
	it.ParentID = parentID.String
	it.ModTime = fromNanos(mtimeNs)
	return it, nil
}

// Item returns the item with the given ID, or ErrNotFound.
func (s *Store) Item(ctx context.Context, id string) (Item, error) {
	it, err := scanItem(s.q.QueryRowContext(ctx,
		`SELECT `+itemColumns+` FROM items WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Item{}, ErrNotFound
	}
	if err != nil {
		return Item{}, fmt.Errorf("reading item %s: %w", id, err)
	}
	return it, nil
}

// RootID returns the ID of the drive's root folder, or ErrNotFound if the
// drive has not been read yet.
func (s *Store) RootID(ctx context.Context) (string, error) {
	var id string
	err := s.q.QueryRowContext(ctx, `SELECT id FROM items WHERE parent_id IS NULL LIMIT 1`).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("reading root: %w", err)
	}
	return id, nil
}

// Child returns the item called name inside the folder parentID, or
// ErrNotFound.
func (s *Store) Child(ctx context.Context, parentID, name string) (Item, error) {
	it, err := scanItem(s.q.QueryRowContext(ctx,
		`SELECT `+itemColumns+` FROM items WHERE parent_id = ? AND name = ? LIMIT 1`, parentID, name))
	if errors.Is(err, sql.ErrNoRows) {
		return Item{}, ErrNotFound
	}
	if err != nil {
		return Item{}, fmt.Errorf("looking up %q: %w", name, err)
	}
	return it, nil
}

// Children returns the items inside the folder parentID, sorted by name.
func (s *Store) Children(ctx context.Context, parentID string) ([]Item, error) {
	rows, err := s.q.QueryContext(ctx,
		`SELECT `+itemColumns+` FROM items WHERE parent_id = ? ORDER BY name`, parentID)
	if err != nil {
		return nil, fmt.Errorf("listing %s: %w", parentID, err)
	}
	defer rows.Close()

	var items []Item
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, fmt.Errorf("listing %s: %w", parentID, err)
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing %s: %w", parentID, err)
	}
	return items, nil
}

// DeleteItem removes the item and, if it is a folder, everything inside it.
func (s *Store) DeleteItem(ctx context.Context, id string) error {
	_, err := s.exec(ctx,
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

// IDs returns the IDs of every stored item, in no particular order.
func (s *Store) IDs(ctx context.Context) ([]string, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT id FROM items`)
	if err != nil {
		return nil, fmt.Errorf("listing item IDs: %w", err)
	}
	defer rows.Close()

	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("listing item IDs: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing item IDs: %w", err)
	}
	return ids, nil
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

// toNanos stores a time as Unix nanoseconds; the zero time is stored as 0.
func toNanos(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixNano()
}

// fromNanos is the inverse of toNanos. Times come back in UTC.
func fromNanos(ns int64) time.Time {
	if ns == 0 {
		return time.Time{}
	}
	return time.Unix(0, ns).UTC()
}
