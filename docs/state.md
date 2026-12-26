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
        INTEGER size "bytes"
        INTEGER mtime_ns "modified, Unix nanoseconds"
        TEXT ctag "content tag"
    }
    pending {
        TEXT item_id PK "file changed locally"
        TEXT base_ctag "version the change started from"
        INTEGER revision "grows with every local change"
        INTEGER changed_ns "last local change, Unix nanoseconds"
    }
    uploads {
        TEXT item_id PK "large file sent in part"
        TEXT what "which content, and what for"
        TEXT url "where to send the rest; works without a token"
    }
    items |o--o{ items : "parent_id → id"
    items |o..o| pending : "item_id (not enforced)"
    pending |o..o| uploads : "item_id (not enforced)"
```

- `meta` is a small key-value table. Today it holds only the delta link.
- `items` holds one row per known file or folder. An index on
  `(parent_id, name)` makes the two questions a filesystem asks constantly
  fast: "what is in this folder?" (`Children`) and "is there an entry called
  X in this folder?" (`Child`). `RootID` finds the one row with no parent.
- `size` and `mtime_ns` are what Dolphin shows as size and date. Times are
  stored as Unix nanoseconds, with 0 meaning "unknown".
- `ctag` is OneDrive's content tag. When a delta reports an item whose `cTag`
  differs from the stored one, its content changed and must be downloaded
  again; a rename alone changes the name but not the `cTag`.

## Pending uploads

`pending` ([`pending.go`](../internal/state/pending.go)) remembers which files
changed locally and still have to reach OneDrive, so a crash or a restart
does not forget them. The [`edits`](files-on-demand.md#editing-files) package
uses it.

```mermaid
stateDiagram-v2
    [*] --> Pending: MarkPending<br/>(revision 1, base cTag saved)
    Pending --> Pending: saved again<br/>(revision + 1, wait restarts)
    Pending --> Uploading: PendingUploads(now - delay)
    Uploading --> [*]: ClearPending(same revision)
    Uploading --> Pending: saved during the upload<br/>(revision differs, kept)
```

- `base_ctag` is saved only on the first change. If OneDrive has another cTag
  when it is time to upload, both sides changed: a **conflict**.
- If the file was saved again during its upload, `RebasePending` moves the base
  to the version that upload created, so it is not mistaken for a conflict.
- A new file starts under a temporary ID. `MovePending` hands its record over if
  it changed again during its first upload.
- `revision` stops an upload from clearing a change it did not send.
- The table has no foreign key to `items`: if OneDrive deletes a file that has
  unsent changes, the record of those changes must survive.

## Open uploads

`uploads` ([`uploads.go`](../internal/state/uploads.go)) remembers the upload
sessions OneDrive has open, so a later run can cancel those it left behind; see
[Large files](files-on-demand.md#large-files). The URLs work without a token, so
the database has mode `0600`.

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

## Schema migrations

The schema changes as Syncline grows, but a database created by an older
version must keep working. SQLite keeps a free integer in every database
file, `PRAGMA user_version`, which Syncline uses as the schema version.
`migrations` in `store.go` is a list of SQL scripts; entry *n* takes the
schema from version *n* to *n + 1*.

```mermaid
flowchart TD
    open([Open]) --> read["read PRAGMA user_version"]
    read --> newer{"newer than the<br/>known migrations?"}
    newer -->|yes| refuse[/"error: database from a newer Syncline"/]
    newer -->|no| loop{"version < len(migrations)?"}
    loop -->|yes| apply["in one transaction:<br/>run migrations[version]<br/>set user_version = version + 1"]
    apply --> loop
    loop -->|no| ready([ready])
```

Each step runs in a transaction together with its version bump, so a crash
can never leave a half-migrated database with a version that claims
otherwise. Migrations that have shipped are never edited; a change always
goes in a new entry at the end.

## Settings applied on open

The connection string sets two SQLite pragmas:

| Pragma | Why |
| --- | --- |
| `journal_mode(WAL)` | Write-ahead logging: readers keep working while a write is in progress. The daemon and the CLI will both open the database. |
| `busy_timeout(5000)` | If another connection holds the lock, wait up to 5 seconds instead of failing immediately. This is for other processes; see below for goroutines. |

`_txlock=immediate` makes every transaction take the write lock when it starts.
A refresh reads first and writes later; without this, it would fail if the
filesystem saved a change in between.

**Writers queue.** SQLite allows one writer at a time but has no queue: those
that wait retry now and then, and an unlucky one can fail after 5 seconds even
if each transaction is short. So a `Store` hands out turns with a channel
(`takeTurn`), whose blocked senders Go serves in order.
