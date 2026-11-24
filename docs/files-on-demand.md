# Files on demand (design)

> **Status:** design. This is where Syncline is going next (roadmap stage 3).
> It replaces the full-download design described in [Pull](pull.md).

On Windows, OneDrive shows every file in Explorer but only downloads a file's
content when it is opened. A cloud icon marks files that are online only, and
a check mark marks files already on the device. Syncline aims for the same on
Linux.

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
system calls as for any folder, and the kernel forwards them to Syncline.

## What happens on each operation

**Listing a folder** never uses the network. Syncline answers from the
metadata in SQLite, which `/delta` keeps up to date.

**Opening a file** uses the cache when it can:

```mermaid
flowchart TD
    open([program opens a file]) --> cached{"content in cache<br/>with the current cTag?"}
    cached -->|yes| serve["read from the cache"]
    cached -->|no| online{"online?"}
    online -->|no| eio[/"error: file not available offline"/]
    online -->|yes| download["download it into the cache<br/>(graph.Download, atomic rename)"]
    download --> serve
```

**Keeping metadata fresh:** at mount, and then periodically, Syncline calls
`/delta` with the saved link and applies the changes to the state database:

```mermaid
sequenceDiagram
    participant R as refresh loop<br/>(goroutine)
    participant API as Microsoft Graph
    participant DB as state.db
    participant Cache as content cache

    loop every N seconds
        R->>API: Delta(saved link)
        API-->>R: changed items and new link
        R->>DB: update items, save link (one transaction)
        R->>Cache: drop content whose cTag changed or was deleted
    end
```

## Reused from earlier stages

| Piece | Role in the new design |
| --- | --- |
| `auth` | Sign-in and token refresh, unchanged |
| `graph.Delta` | Keeps metadata fresh |
| `graph.Download` | Fills the cache when a file is opened |
| `state` | Becomes the source of every folder listing; gains size and modification time |
| `engine`, `trash`, `pull` | Superseded; removed once the mount works |

## Trade-offs

| | Full download (old design) | Files on demand (new design) |
| --- | --- | --- |
| Disk space | Whole drive | Only opened files |
| First use | Slow: downloads everything | Immediate |
| Offline | Everything available | Only cached files |
| When Syncline is not running | Files still there | `~/OneDrive` is empty |
| Complexity | Medium | High: a filesystem, caching, concurrency |

## Planned stages

1. **Read-only mount:** list and open files.
2. **Writes:** create, edit, rename and delete through the mount.
3. **Offline control:** "always keep on this device", "free up space", cache
   size limit.
4. **Daemon:** a systemd user service that mounts at login.
5. **Dolphin integration:** overlay icons for cloud and downloaded states,
   which require a small C++/Qt plugin for Dolphin, plus context menu actions.
