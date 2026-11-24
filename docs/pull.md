# Pull: one-way sync from OneDrive

> **Superseded.** Syncline is moving to [files on demand](files-on-demand.md),
> which downloads a file only when it is opened. This engine will be removed
> once the mount works; parts of it (delta handling, the state, downloads)
> carry over.

`syncline pull` makes `~/OneDrive` match OneDrive. It only goes one way:
changes on OneDrive reach the local folder, while local changes are not
detected or uploaded yet (that is stage 3). The logic lives in
`engine.Engine.Pull` ([`pull.go`](../internal/engine/pull.go)).

## The pieces

```mermaid
flowchart LR
    cliPkg["cli<br/>syncline pull"] --> engine["engine.Engine<br/>Pull"]
    engine -->|"Delta, Download"| graphPkg["graph.Client"]
    engine -->|"items, delta link"| statePkg[("state.Store<br/>SQLite")]
    engine -->|"remote deletions"| trashPkg["trash.Trash"]
    engine -->|"mkdir, rename,<br/>write files"| local[("~/OneDrive")]
```

The engine depends on two small interfaces, `Remote` (Delta and Download)
and `Trasher` (Move), so its tests use fakes instead of OneDrive and the real
trash, while the state is a real SQLite database in a temporary directory.

## A pull in three phases

```mermaid
flowchart TD
    start([Pull]) --> link["Read the saved delta link<br/>(empty the first time)"]
    link --> delta["Remote.Delta(link)"]
    delta -->|ErrResyncRequired| fresh["Remote.Delta(empty link)<br/>list everything again"]
    delta --> p1
    fresh --> p1
    subgraph p1["Phase 1, in order, one transaction"]
        apply["For each changed item:<br/>create folders, move/rename,<br/>trash deletions, update state,<br/>queue files to download"]
    end
    p1 --> p2
    subgraph p2["Phase 2, in parallel"]
        dl["Download queued files<br/>with a pool of workers"]
    end
    p2 --> p3
    subgraph p3["Phase 3, one transaction"]
        save["Save the new cTag of each<br/>downloaded file"]
        save --> ok{"anything failed?"}
        ok -->|no| adv["Save the new delta link"]
        ok -->|yes| keep["Keep the old delta link"]
    end
    adv --> done([Summary, nil])
    keep --> fail([Summary, joined errors])
```

Phase 1 must run in order because Graph lists parents before children: a
folder is created (or its path recorded) before anything inside it is
handled. Downloads have no such ordering constraint, so phase 2 runs them in
parallel.

## What happens to each item

```mermaid
flowchart TD
    item([changed item]) --> isRoot{"root?"}
    isRoot -->|yes| saveRoot["remember its ID"]
    isRoot -->|no| isDel{"deleted?"}
    isDel -->|yes| known1{"in state?"}
    known1 -->|no| ignore["ignore: never synced"]
    known1 -->|yes| trash["move local copy to trash,<br/>forget it and its subtree"]
    isDel -->|no| safe{"safe name?"}
    safe -->|no| failName[/"error: unsafe name"/]
    safe -->|yes| path["new path = path(parent) + name"]
    path --> known2{"in state with<br/>a different path?"}
    known2 -->|yes| move["rename local copy"]
    known2 -->|no| kind
    move --> kind{"folder?"}
    kind -->|yes| mkdir["create folder if missing"]
    kind -->|no| need{"new, cTag changed,<br/>or missing locally?"}
    need -->|yes| queue["queue download"]
    need -->|no| nothing["nothing to do"]
```

## Never losing a change

The delta link is a bookmark: "I have applied everything up to here". The
engine only moves it forward when **every** item succeeded. If one download
fails, the next pull asks for the same changes again and replays them.

Replaying is safe because every step is **idempotent**, meaning doing it twice
has the same effect as doing it once:

| Step | Second time |
| --- | --- |
| Create folder | Already exists: nothing to do |
| Move `Docs` → `Documents` | `Docs` no longer exists: nothing to do |
| Trash a deleted file | Already gone: nothing to do |
| Download a file | Skipped if its stored cTag matches and the file exists |

One detail makes the last row work. In phase 1, a file's row is saved with its
**old** cTag. The new cTag is only saved in phase 3, after the new content
is on disk. If the cTag were saved early and the download failed, the next
pull would see a matching cTag and an existing (old) file, and would never
fetch the new version. `TestPullChangedFileRetriedAfterFailure` guards
against exactly that.

## Downloads: the worker pool

This is the first place Syncline starts its own goroutines.

```mermaid
flowchart LR
    feeder["feeder goroutine<br/>sends each download,<br/>then close(jobs)"] -->|jobs channel| w1["worker 1"]
    feeder -->|jobs channel| w2["worker 2"]
    feeder -->|jobs channel| w3["worker 3"]
    feeder -->|jobs channel| w4["worker 4"]
    w1 -->|results channel| collector["Pull<br/>counts results"]
    w2 -->|results channel| collector
    w3 -->|results channel| collector
    w4 -->|results channel| collector
    closer["closer goroutine<br/>wg.Wait(), then close(results)"] -.-> collector
```

- **`jobs`** carries work to the workers. Each worker runs
  `for dl := range jobs`, which ends when the channel is closed.
- **The feeder** sends every job and then closes `jobs`, which tells the
  workers there is no more work.
- **`results`** carries outcomes back. Only the collecting loop in `Pull`
  touches the `done` and `failures` slices, so they need no mutex.
- **The closer** waits on a `sync.WaitGroup` until every worker has
  returned, then closes `results`, which ends the collecting loop.

There are 4 workers by default (`Engine.Workers`). More parallel downloads
make little difference once the connection is saturated.

## Writing files safely

Each download goes to a hidden temporary file **in the destination folder**
(`.syncline-*`), then:

1. the file is closed (and the error checked),
2. its permissions are set to `0644`,
3. its modification time is set to OneDrive's `lastModifiedDateTime`, so
   Dolphin shows the same date as the web,
4. it is renamed over the final name, which is atomic.

If anything fails, the temporary file is removed. A half-downloaded file
never replaces a good one, and no temporary files are left behind.

## Names that could escape the folder

File names come from the server. Before using one in a path, `checkName`
rejects empty names, `.`, `..`, and anything containing `/` or a NUL byte.
OneDrive does not allow those, but trusting that would mean a buggy or
malicious response could write outside `~/OneDrive` (for example a name of
`../.bashrc`).

## What you see

```
$ syncline pull
Synced /home/ada/OneDrive
  folders created  12
  downloaded       348
  moved            0
  trashed          0
```

When nothing changed: `/home/ada/OneDrive is up to date.` If some items
failed, the summary is still printed, followed by one line per failure on
stderr, and the exit code is 1. The failed items are retried on the next
pull.

`main` builds the pull as a function (`cli.PullFunc`) that opens the state
database, runs `Engine.Pull` and closes it again, so other commands never
touch the database.

## Known limits (stage 2)

- Local changes are not detected. A locally edited file is overwritten if it
  also changes on OneDrive, and a locally deleted one is downloaded again.
- After a full resync (expired delta link), files deleted on OneDrive in the
  meantime are not reported as deleted, so their local copies stay.
- Folder modification times are not set.
