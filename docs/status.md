# Project status

Where the project stands, what was verified, and what to do next. Read this
first when picking the project up, on any machine. Update it at the end of
every task that changes what works, what is known to be broken, or what
comes next.

_Last updated: 2026-12-25._

## Current state

Roadmap stages 1 and 3 are done (stage 2, full download, was replaced by
stage 3). `syncline mount` shows the whole OneDrive in `~/OneDrive`,
**read-only**, and downloads a file the first time it is opened.

| Command | State |
| --- | --- |
| `syncline login` | Works. Device code flow, token saved with mode `0600`. |
| `syncline whoami` | Works. |
| `syncline ls [path]` | Works. Lists one OneDrive folder through Graph. |
| `syncline mount` | Works, read-only. Ctrl+C unmounts. |

## Verified against the real account

These were run against a personal Outlook OneDrive (about 4.4 GB, 9,312
files, 838 folders), not only in unit tests:

- Sign-in, and automatic token refresh after the access token expired.
- `ls` on the root, on a subfolder, and on a missing folder.
- `mount`: listing the root in about 0.007 s and walking the whole tree in
  about 0.3 s without network access; first open of a file downloads it into
  the cache, the second is served from the cache; writing fails with
  "Read-only file system"; Ctrl+C unmounts cleanly and leaves `~/OneDrive`
  empty.
- Schema migration of an existing `state.db` from version 1 to 2.
- CachyOS under **WSL2** (2026-12-25): tests, sign-in, `mount`, listing the
  root, first open (1.8 s for a 1 MB PDF) and second open from the cache
  (0.005 s), and "Read-only file system" on writes. Windows programs such as
  `powershell.exe` cannot start while the current directory is inside the
  mount ("Invalid argument").

**Not verified yet:**

- Browsing and opening files from **Dolphin** (only the terminal was used).
- A work or school account (its tenant may need admin consent first).
- Running for a long time with the background refresh picking up real
  changes made on the web (covered by tests with a fake server only).
- An expired delta link (`410 Gone`) on the real service.

## Known limitations

- **Read-only:** nothing can be created, edited, renamed or deleted through
  the mount.
- **Shared-folder shortcuts** (`remoteItem`, folders shared with you and
  added to your OneDrive) are not shown: they are not part of the drive's
  delta.
- **No progress output** while a large file downloads on first open; the
  program that opened it simply waits.
- **No cache size limit:** opened files stay in `~/.cache/syncline` until
  their content changes on OneDrive or they are deleted there.
- **Foreground only:** `syncline mount` must stay running in a terminal.
  If it is killed, run `fusermount3 -u ~/OneDrive`.
- **KDE Baloo** would download every file if it indexed `~/OneDrive`. It is
  disabled on the development machine; exclude the folder if it is enabled.
- The state database has no foreign key for `parent_id`, so schema
  diagram tools do not draw the parent relation.

## Next: stage 4, writes

Goal: create, edit, rename and delete files from Dolphin, and have the
changes reach OneDrive.

Design decisions:

1. **When to upload.** Proposed: about 2 seconds after the last save, because
   editors save several times in a row.
2. **Where writes go.** Write into a local copy in the cache, mark it as
   "dirty" in the state database, and upload from there. The dirty mark must
   survive a crash so the upload resumes on the next mount.
3. **Conflicts.** Decided: keep both. If the file changed on OneDrive (new
   cTag) while it was being edited locally, the remote one keeps its name and
   the local one is uploaded as `name (conflict YYYY-MM-DD).ext`.
4. **Large files.** Graph accepts simple uploads only up to 250 MB; larger
   files need an *upload session* sent in chunks.
5. **Renames and deletes** map to Graph `PATCH` (new name or parent) and
   `DELETE`; deletes go to OneDrive's recycle bin, so they can be undone on
   the web.

Suggested order, each with TDD and its own commit:

1. ~~`graph`: simple upload, create folder, rename/move, delete.~~ Done
   (`CreateFile`, `ReplaceFile`, `CreateFolder`, `Move`, `Delete`), but tested
   only against a fake server and not used by the mount yet. To check on the
   real service: what `Move` does when the name is taken.
2. `graph`: upload sessions for files over 250 MB.
3. ~~`state`: record of pending uploads (migration 3).~~ Done (`MarkPending`,
   `PendingUploads`, `ClearPending`), not used by the mount yet. When it is,
   `meta` and `mount.refresh` must stop overwriting or dropping the local
   content of pending files.
4. `fusefs`: `Create`, `Write`, `Flush`, `Setattr` (truncate), `Rename`,
   `Unlink`, `Rmdir`, `Mkdir`; remove the read-only option.
5. An uploader goroutine in `mount` that drains pending uploads, with
   conflict detection by cTag.
6. Real test from Dolphin and LibreOffice (which saves through a temporary
   file and a rename).

## Later stages

See the roadmap in [`CLAUDE.md`](../CLAUDE.md): offline control and cache
limits, a systemd user service, Dolphin overlay icons, and a GUI.
