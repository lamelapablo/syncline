# Files on demand (`syncline mount`)

On Windows, OneDrive shows every file in Explorer but only downloads a file's
content when it is opened. `syncline mount` does the same on Linux: the whole
drive appears in `~/OneDrive` at once, browsing never waits for the network,
and a file is downloaded the first time a program opens it.

Files and folders can be created, edited, renamed and deleted, and OneDrive
follows.

## Why FUSE

Windows has the *Cloud Files API*: the operating system itself supports
placeholder files whose content a sync app supplies when needed. Linux has no
equivalent. The way to get the same behavior is **FUSE** (Filesystem in
Userspace): a normal program answers the kernel's filesystem requests, such
as "list this folder" or "read these bytes of this file".

```mermaid
flowchart LR
    dolphin["Dolphin, Kate, LibreOffice...<br/>any program"] -->|"open, read, readdir<br/>(normal system calls)"| kernel["Linux kernel<br/>VFS + FUSE module"]
    kernel <-->|"/dev/fuse"| syncline["syncline mount<br/>(go-fuse)"]
    syncline -->|"listing, attributes"| statePkg[("state.db<br/>metadata")]
    syncline -->|"file content"| cachePkg[("~/.cache/syncline<br/>downloaded files")]
    syncline -->|"missing content,<br/>metadata changes"| graphApi[("Microsoft Graph")]
```

Programs do not know or care that `~/OneDrive` is special: they use the same
system calls as for any folder, and the kernel forwards them to Syncline
through [`go-fuse`](https://github.com/hanwen/go-fuse).

## The packages

```mermaid
flowchart TD
    cliPkg["cli<br/>syncline mount"] --> mountPkg["mount.Service<br/>orchestrates"]
    mountPkg --> metaPkg["meta.Refresher<br/>/delta → state"]
    mountPkg --> fusePkg["fusefs<br/>answers the kernel"]
    mountPkg --> cachePkg["cache.Cache<br/>contents on disk"]
    mountPkg --> editsPkg["edits<br/>local changes"]
    fusePkg -->|"OpenWrite, OpenRead, Stat"| editsPkg
    editsPkg -->|"pending"| statePkg
    editsPkg -->|"uploads, Move, Delete,<br/>CreateFolder"| graphPkg
    fusePkg -->|"Child, Children, Item"| statePkg[("state")]
    fusePkg -->|"Get(id, cTag)"| cachePkg
    metaPkg --> statePkg
    metaPkg -->|Delta| graphPkg["graph.Client"]
    cachePkg -->|Download| graphPkg
```

| Package | Job |
| --- | --- |
| [`mount`](../internal/mount/service.go) | Prepares `~/OneDrive`, refreshes metadata, mounts, refreshes every minute, unmounts on Ctrl+C |
| [`meta`](../internal/meta/refresh.go) | Applies `/delta` changes to the state database, in one transaction |
| [`fusefs`](../internal/fusefs/fusefs.go) | The filesystem: lookup, readdir, getattr, open |
| [`cache`](../internal/cache/cache.go) | Downloads a file's content once and keeps it |
| [`edits`](../internal/edits/edits.go) | Keeps files changed locally until OneDrive has them |

## A `syncline mount` session

```mermaid
sequenceDiagram
    actor You
    participant S as mount.Service
    participant M as meta.Refresher
    participant K as kernel (FUSE)

    You->>S: syncline mount
    S->>S: ~/OneDrive exists and is empty?
    S->>M: Refresh
    M-->>S: metadata up to date
    S->>K: mount ~/OneDrive
    S-->>You: "mounted. Press Ctrl+C to unmount."
    loop every minute
        S->>M: Refresh
        S->>S: drop cached contents that changed or were removed
    end
    loop every second
        S->>S: upload local changes that are due
    end
    You->>S: Ctrl+C
    S->>K: unmount
    S->>S: upload what is left (30 s at most)
    S-->>You: "Unmounted."
```

If the first refresh fails (no internet) but the drive was read before, the
mount goes ahead with the last known metadata, and cached files can still be
opened.

## What the filesystem does

Each file or folder is a `node` that holds only its OneDrive ID. Every
question the kernel asks is answered from the state database, so it always
reflects the latest refresh:

| Kernel asks | `node` method | Answer comes from |
| --- | --- | --- |
| "Is there an entry called X here?" | `Lookup` | `state.Child(parentID, name)` |
| "What is in this folder?" | `Readdir` | `state.Children(id)` |
| "Size, date, permissions?" | `Getattr` | `state.Item(id)` |
| "Open this file" | `Open` | `cache.Get(id, cTag)`, then the cached file |

Opening a file:

```mermaid
flowchart TD
    open([program opens a file]) --> write{"opened for writing?"}
    write -->|yes| working["open its working copy,<br/>made from the cached content"]
    write -->|no| changed{"has a<br/>working copy?"}
    changed -->|yes| serveLocal["read the working copy"]
    changed -->|no| cached{"this version<br/>in the cache?"}
    cached -->|yes| serve["open the cached file;<br/>reads go straight to it"]
    cached -->|no| inflight{"already being<br/>downloaded?"}
    inflight -->|yes| wait["wait for that download"]
    inflight -->|no| download["download to a temporary file,<br/>rename into place"]
    wait --> serve
    download --> serve
    download -->|fails| eio[/"EIO: input/output error"/]
```

Details worth noticing:

- **Inode numbers** are derived from the OneDrive ID with a hash (FNV-1a),
  so the same item always has the same number, across lookups and mounts.
- **Short kernel caching** (1 second for names and attributes), because the
  metadata can change in the background.
- **Owner:** files belong to the user who mounted, with modes `0644` for
  files and `0755` for folders.
- **Interrupted requests:** when a program is stopped mid-request, the kernel
  cancels it. That is answered with `EINTR` and not logged; real failures are
  logged and become `EIO`.

## Editing files

The first time a file is opened for writing it gets a **working copy** in
`~/.local/state/syncline/edits/`. Programs change that copy, never the cached
one, and while it exists it is what reads, size and date come from. It is not
in `~/.cache` because it may be the only copy of your changes.

```mermaid
flowchart TD
    write([program writes]) --> mark["MarkPending in state.db<br/>before changing the file"]
    mark --> change["change the working copy"]
    change --> wait["closed, and 2 s without changes"]
    wait --> check{"version on OneDrive?"}
    check -->|"the one we started from"| replace["ReplaceFile"]
    check -->|"another one: conflict"| copy["CreateFile as<br/>name (conflict YYYY-MM-DD).ext"]
    check -->|"deleted"| again["CreateFile with its old name<br/>(in the root if its folder is gone)"]
    replace --> done["clear pending;<br/>working copy moves to the cache"]
    copy --> done
    again --> done
    check -->|"no connection"| retry["stays pending;<br/>retry in 30 s"]
    retry --> check
```

- **Marked before written.** After a crash, a file marked without need is
  uploaded once more; a change that was never marked would be lost.
- **Never uploaded half written.** Files open for writing are skipped.
- **Saved during its own upload:** the revision no longer matches, so the file
  stays pending, now based on the version just uploaded.
- **Checked with a hash** (`Uploader.arrived`). If OneDrive ends up with another content,
  the change stays pending and is sent again, as if the file had been saved once more.
  Some SharePoint libraries change documents when they arrive, so the same result twice,
  or three uploads in a row, is accepted.
- **Uploads and refreshes take turns** (`Edits.structure`). A listing fetched
  before an upload and applied after it would bring back the old version.
- **The date stays.** OneDrive dates an upload when it arrives, and an editor
  that has the file open would warn that it changed. So the local date is sent
  right after (`SetModTime`). OneDrive drops the fractions of a second; the
  state keeps the precise date, and a refresh does not replace it.
- **Files deleted on OneDrive** keep their row in the state while they have
  unsent changes, because the upload needs their name and folder.
- **One Syncline at a time:** the folder is locked with `flock`. Files found
  there with no pending record are renamed to `recovered-...`, never deleted.
- **A small window remains:** a change made on OneDrive between the version
  check and the upload is replaced. OneDrive's version history still has it.
- **An interrupted record:** if Syncline is killed right after an upload and
  before recording it, the next run sees its own upload as a conflict and
  makes an extra copy. Nothing is lost.

### Large files

Files over 10 MiB are sent in fragments, in a goroutine of their own, so that
small files, renames and refreshes do not wait for them.

```mermaid
flowchart TD
    start["session of an earlier attempt<br/>with this content, or a new one"] --> changed{"changed or deleted<br/>here meanwhile?"}
    changed -->|yes| cancel["cancel; the next Push<br/>sends what it is now"]
    changed -->|no| last{"last fragment?"}
    last -->|no| send["send it"] --> changed
    last -->|yes| lock["lock structure;<br/>compare the cTag again"]
    lock -->|same| finish["send it and record it"]
    lock -->|"another one"| conflict["cancel; upload as<br/>a conflict copy"]
    send -->|"no connection"| retry["stays pending; the next Push<br/>continues where it was"]
```

- OneDrive never shows half a file. A new one appears there with 0 bytes as soon
  as the upload starts, though, and gets its content with the last fragment
  (seen on a personal account).
- That empty file has the name taken. Without care, a new attempt after a
  restart would take it for someone else's file and make a conflict copy. So
  the open sessions are recorded in the state (`uploads`), and an earlier one is
  canceled before starting over, which frees the name.
- After restarting Syncline, an unfinished upload starts over.
- A session's URL works without a token, so `state.db` is readable only by the
  user (mode `0600`).

## Creating, renaming and deleting

| Operation | What happens | Needs a connection |
| --- | --- | --- |
| New file | Working copy with a temporary ID (`local-...`), uploaded like any edit | No |
| New folder | Created on OneDrive at once | Yes |
| Rename or move | `PATCH` at once; only local if OneDrive does not have the file yet | Yes |
| Rename over a file | The content moves to the existing item; see below | Only if OneDrive has the moved file |
| Delete | To OneDrive's recycle bin at once; refused (`EBUSY`) if OneDrive has a version not seen here yet | Yes, unless it was never uploaded |

**Editors save by renaming.** Many write `notes.txt.tmp` and rename it over
`notes.txt`. If that were a delete and a new file, every save would lose the
version history and the sharing on OneDrive. Instead, `notes.txt` stays the
same item and gets the new content:

```mermaid
sequenceDiagram
    participant E as Editor
    participant S as edits
    participant O as OneDrive
    E->>S: create notes.txt.tmp, write, close
    Note over S: local-1, pending
    E->>S: rename notes.txt.tmp → notes.txt
    Note over S: local-1's content becomes<br/>the working copy of notes.txt
    S->>O: 2 s later: ReplaceFile(notes.txt)
    Note over O: same item, new version
```

**IDs change, inodes do not.** When OneDrive receives a new file it gives it a
real ID, but the kernel and open programs still hold the node made for
`local-1`. `Resolve` translates old IDs to the current one, and inode numbers
come from the first ID (`OriginalID`), so nobody notices.

- **Local-only files:** lock and swap files of vim, Kate, LibreOffice and
  Office are never uploaded (`names.go`).
- **Refused names:** what OneDrive does not accept (`a:b`, `CON`...) fails with
  `EINVAL` when created, instead of never uploading.
- **Trash:** file managers create `.Trash-1000` at the top of a mount. It is
  refused, so they use the one in the home folder.
- **Refreshes wait** for these operations (`Exclusive`), so an older listing
  cannot undo them.

## The content cache

Contents live in `~/.cache/syncline/<hash of item ID>/<hash of cTag>`.

- **One version per file.** A new cTag means new content: the new version is
  downloaded on the next open, and older versions of that item are removed.
- **One download per version, however many readers.** If two programs open
  the same file at once (Dolphin's preview and the program you clicked), the
  first starts the download and the second waits for it. This is the
  *singleflight* pattern: a map of in-flight downloads guarded by a mutex,
  each with a `done` channel that is closed when it finishes.
- **Waiting respects your context.** A waiter whose request is canceled
  stops waiting without disturbing the download.
- **Damaged content is never opened.** If a download does not have the hash that OneDrive
  gives, it is repeated, up to three times in all. If the same content arrives twice, it
  is accepted: the way here did not damage it. OneDrive is known to give wrong hashes for
  some files that it changed itself, and nobody could open them otherwise.
- **Refreshes clean up.** `meta.Refresher` reports which files changed and
  which were removed, and the service drops their cached contents.
- **A limit, 10 GB by default.** Once a minute the service checks it, and
  [`Trim`](../internal/cache/trim.go) deletes first what belongs to no file, such as
  leftovers of a killed run, and then what was opened longest ago. The cache sets
  the access time itself, because Linux does not record every read. The content used
  last always stays: if it alone is over the limit, deleting it would mean
  downloading it again and again.
- **Always kept.** `syncline keep` marks a file or folder in the state (table `kept`,
  [`kept.go`](../internal/state/kept.go)). The nearest mark counts, so a folder's
  covers what is added later, and one file in it can be freed with a mark of its own.
  [`keepLoop`](../internal/mount/keep.go) downloads what is missing, four files at a
  time, after each mark and each refresh. These files do not count for the limit.
- **Freeing space.** `syncline free` asks the service
  ([`free.go`](../internal/mount/free.go)) to drop the contents of a file or a
  whole folder. It has to be the service: only it knows what is being downloaded,
  which is skipped, like files with changes not uploaded yet. A program that has
  a freed file open can go on reading it, and the space is released when it
  closes it.

## Keeping metadata fresh

`meta.Refresher.Refresh` asks `/delta` for the changes since the saved link
and applies them in **one transaction**, together with the new link: either
everything is saved or nothing is.

When the saved link has expired (`410 Gone`), it starts over with an empty
link. A full listing contains every item that exists but no deletions, so
afterwards it **sweeps** away every stored item the listing did not mention
("mark and sweep"). Without that, files deleted while the link was stale
would stay visible forever.

## Showing remote changes in Dolphin

The kernel tells file managers what local programs change, but a change from
OneDrive only alters Syncline's database. So Syncline says it over D-Bus:

```mermaid
sequenceDiagram
    participant O as OneDrive
    participant S as Syncline
    participant K as D-Bus (user)
    participant D as Dolphin

    S->>O: /delta, every minute
    O-->>S: from-windows.txt is new in testing/
    S->>S: save it in state.db
    S->>K: KDirNotify.FilesAdded("file:///home/you/OneDrive/testing")
    K->>D: signal
    D->>S: list testing/ again
```

- **Only visible changes count** (`Result.Folders`). `/delta` also returns
  what Syncline itself uploaded, and that is on screen already.
- **Conflict copies** are announced after their upload, because no program here
  created them.
- **Conflicts** also show a notification, through the standard service that
  every desktop offers (`org.freedesktop.Notifications`).
- **`busctl`**, part of systemd, sends the signal. Without KDE nobody listens, and nothing happens.

## Things to know

- `~/OneDrive` must be empty before mounting; Syncline refuses otherwise,
  rather than hiding your files under the mount.
- If Syncline is killed without unmounting, the folder stays mounted with
  nothing behind it ("Transport endpoint is not connected"). The next
  start removes it, so the background service can recover by itself.
- If a terminal or program is still inside `~/OneDrive` on Ctrl+C, the folder is
  *detached* (`fusermount3 -uz`): it is free to mount again at once, and that
  terminal has to leave the folder and enter it again.
- KDE's file indexer (Baloo) would open, and so download, every file. It is
  disabled by default on many systems; if it is on, exclude `~/OneDrive`.
- Shared-folder shortcuts (folders someone shared with you and you added to
  your OneDrive) are not shown yet: they are not part of your own drive's
  delta.

## Next stages

1. ~~**Background service**, so no terminal has to stay open.~~ Done; see
   [Architecture](architecture.md#background-service).
2. **Offline control:** "always keep on this device", "free up space", cache
   size limit.
3. **Daemon:** a D-Bus API on that service, for the GUI. Started; see
   [Architecture](architecture.md#asking-the-service-what-it-does).
4. **Dolphin integration:** overlay icons (done, see `dolphin/`) for cloud and downloaded states,
   which require a small C++/Qt plugin for Dolphin, plus context menu actions.
