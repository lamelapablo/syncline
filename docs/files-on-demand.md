# Files on demand (`syncline mount`)

On Windows, OneDrive shows every file in Explorer but only downloads a file's
content when it is opened. `syncline mount` does the same on Linux: the whole
drive appears in `~/OneDrive` at once, browsing never waits for the network,
and a file is downloaded the first time a program opens it.

The mount is **read-only** for now. Saving changes back to OneDrive is the
next stage.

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
    S->>K: mount ~/OneDrive (read-only)
    S-->>You: "mounted. Press Ctrl+C to unmount."
    loop every minute
        S->>M: Refresh
        S->>S: drop cached contents that changed or were removed
    end
    You->>S: Ctrl+C
    S->>K: unmount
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
    write -->|yes| erofs[/"EROFS: read-only file system"/]
    write -->|no| cached{"this version<br/>in the cache?"}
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
- **Refreshes clean up.** `meta.Refresher` reports which files changed and
  which were removed, and the service drops their cached contents.

## Keeping metadata fresh

`meta.Refresher.Refresh` asks `/delta` for the changes since the saved link
and applies them in **one transaction**, together with the new link: either
everything is saved or nothing is.

When the saved link has expired (`410 Gone`), it starts over with an empty
link. A full listing contains every item that exists but no deletions, so
afterwards it **sweeps** away every stored item the listing did not mention
("mark and sweep"). Without that, files deleted while the link was stale
would stay visible forever.

## Things to know

- `~/OneDrive` must be empty before mounting; Syncline refuses otherwise,
  rather than hiding your files under the mount.
- If Syncline is killed without unmounting, the folder stays mounted with
  nothing behind it ("Transport endpoint is not connected"). Syncline detects
  this and tells you to run `fusermount3 -u ~/OneDrive`.
- KDE's file indexer (Baloo) would open, and so download, every file. It is
  disabled by default on many systems; if it is on, exclude `~/OneDrive`.
- Shared-folder shortcuts (folders someone shared with you and you added to
  your OneDrive) are not shown yet: they are not part of your own drive's
  delta.

## Next stages

1. **Writes:** create, edit, rename and delete through the mount.
2. **Offline control:** "always keep on this device", "free up space", cache
   size limit.
3. **Daemon:** a systemd user service that mounts at login.
4. **Dolphin integration:** overlay icons for cloud and downloaded states,
   which require a small C++/Qt plugin for Dolphin, plus context menu actions.
