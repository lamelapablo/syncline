# Sync state (SQLite)

Syncline must remember what the drive looked like after the last sync. Delta
responses only say *what changed*, and often leave out the details needed to
act on it: they never include paths, and a deleted item may arrive with only
its ID. The `state` package ([`store.go`](../internal/state/store.go)) keeps
that memory in a SQLite database.

## Where it lives

`state.DefaultPath()` follows the XDG base directory spec, which reserves
`$XDG_STATE_HOME` (usually `~/.local/state`) for this kind of data:

```
~/.local/state/syncline/state.db
```

It is not in `~/.config`, because it is not configuration, nor in
`~/.cache`, because deleting it is not free: Syncline would have to download
the whole drive's listing again.

SQLite comes from [`modernc.org/sqlite`](https://pkg.go.dev/modernc.org/sqlite),
a translation of SQLite's C code into Go. It needs no C compiler (no cgo), so
`go build` keeps producing a single static binary.

## Schema

```mermaid
erDiagram
    meta {
        TEXT key PK "e.g. delta_link"
        TEXT value
    }
    items {
        TEXT id PK "OneDrive item ID"
        TEXT parent_id "NULL for the root"
        TEXT name "empty for the root"
        INTEGER is_folder "0 or 1"
        TEXT ctag "content tag of the version on disk"
    }
    items |o--o{ items : "parent_id → id"
```

- `meta` is a small key-value table. Today it holds only the delta link.
- `items` holds one row per known file or folder. There is an index on
  `parent_id`, because the subtree queries below look up children by parent.
- `ctag` is OneDrive's content tag. When a delta reports an item whose `cTag`
  differs from the stored one, its content changed and must be downloaded
  again; a rename alone changes the name but not the `cTag`.

## Rebuilding a path

Paths are not stored, because one folder rename would change the path of
everything below it. `Path(id)` computes the path when needed by climbing the
parent chain with a **recursive common table expression** (CTE):

```sql
WITH RECURSIVE chain(id, parent_id, name, depth) AS (
  SELECT id, parent_id, name, 0 FROM items WHERE id = ?       -- start: the item
  UNION ALL
  SELECT items.id, items.parent_id, items.name, chain.depth + 1  -- step: its parent
  FROM items JOIN chain ON items.id = chain.parent_id
  WHERE chain.depth < 1000                                   -- cycle guard
)
SELECT parent_id, name FROM chain ORDER BY depth DESC
```

```mermaid
flowchart BT
    report["report.pdf<br/>depth 0"] -->|parent_id| work["Work<br/>depth 1"]
    work -->|parent_id| docs["Docs<br/>depth 2"]
    docs -->|parent_id| root["root<br/>depth 3<br/>parent_id = NULL"]
```

Ordered by depth from highest to lowest, the rows read root, Docs, Work,
report.pdf. Skipping the root's empty name and joining the rest with `/`
gives `Docs/Work/report.pdf`.

If the top of the chain is not the root (its `parent_id` is not `NULL`), a
parent is missing from the store, and `Path` returns an error rather than a
wrong path.

## Deleting a folder

When OneDrive deletes a folder, a delta may report just the folder, not
every file inside it. `DeleteItem` therefore removes the whole subtree, with
another recursive CTE that walks *down* through `parent_id`:

```sql
WITH RECURSIVE subtree(id) AS (
  SELECT ?
  UNION ALL
  SELECT items.id FROM items JOIN subtree ON items.parent_id = subtree.id
)
DELETE FROM items WHERE id IN (SELECT id FROM subtree)
```

## Transactions

A sync applies many changes and then saves the new delta link. If Syncline
crashed halfway, saving the link but not all the items (or the other way
round) would leave the state lying about what is on disk. `InTx` groups
writes so they are all kept or none are:

```go
err := store.InTx(ctx, func(tx *state.Store) error {
    if err := tx.PutItem(ctx, item); err != nil {
        return err // everything written so far is rolled back
    }
    return tx.SetDeltaLink(ctx, link) // committed together with the item
})
```

This works because every method uses `s.q`, a small `querier` interface that
both `*sql.DB` and `*sql.Tx` satisfy. Outside a transaction `q` is the
database; inside `InTx`, the callback receives a `Store` whose `q` is the
transaction.

## Settings applied on open

The connection string sets two SQLite pragmas:

| Pragma | Why |
| --- | --- |
| `journal_mode(WAL)` | Write-ahead logging: readers keep working while a write is in progress. The daemon and the CLI will both open the database. |
| `busy_timeout(5000)` | If another connection holds the lock, wait up to 5 seconds instead of failing immediately. |
