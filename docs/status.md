# Project status

Where the project stands, what was verified, and what to do next. Read this
first when picking the project up, on any machine. Update it at the end of
every task that changes what works, what is known to be broken, or what
comes next.

_Last updated: 2026-12-28._

## Current state

Roadmap stages 1 and 3 are done (stage 2, full download, was replaced by
stage 3), and stage 4 (writes) is in progress. `syncline mount` shows the
whole OneDrive in `~/OneDrive`, downloads a file the first time it is opened,
and sends to OneDrive what is created, edited, renamed or deleted there.

| Command | State |
| --- | --- |
| `syncline login` | Works. Device code flow, token saved with mode `0600`. |
| `syncline whoami` | Works. |
| `syncline ls [path]` | Works. Lists one OneDrive folder through Graph. |
| `syncline mount` | Works, with changes in both directions. Ctrl+C unmounts. |
| `syncline status` | Works. Shows the progress of uploads and downloads, and what is waiting. |
| `syncline free <path>...` | Works. Deletes downloaded copies, keeping the files on OneDrive. Also in Dolphin's menu. |
| State icons in Dolphin | Works. `dolphin/`, a C++ plugin; part of the Arch package, or `sudo make install`. |
| `syncline keep <path>...` | Works. Downloads files or folders and always keeps them here, up to date. Also in Dolphin's menu. |
| `syncline limit [size\|none]` | Works. Limits the space for downloaded files, 10 GB by default. |
| Arch package | Works (`packaging/arch`). Has the program and Dolphin's plugin. |
| `syncline service install` / `uninstall` | Works. Runs `mount` in the background from login (systemd). |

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
- Editing (2026-12-25, WSL2): a text file created on Windows showed up in the
  mount and in Dolphin; it was edited on Linux and the change reached the
  OneDrive folder on Windows.
- The full cycle from Dolphin (2026-12-25, WSL2): a file created and written on
  Linux showed up on Windows, an edit made on Windows showed up on Linux after
  refreshing Dolphin, and deleting it from Dolphin worked.
- Creating a folder, creating a file in it and moving the file to the parent
  folder, all from Dolphin (2026-12-25, WSL2). The mount and OneDrive ended up
  with the same contents.
- A conflict (2026-12-25, WSL2): the same file was saved on Windows and, seconds
  later, on Linux. The Windows version kept the name and the Linux one was
  uploaded as `test (conflict 2026-12-25).txt`; nothing was lost.
- A large file (2026-12-26, WSL2): 300 MB copied with Dolphin went up in
  fragments and showed up on Windows. The hash OneDrive reports
  (`quickXorHash`) matches the local content.
- Keeping a file's date when it is uploaded (2026-12-26, WSL2): the date did not
  change here, not even by a fraction of a second, and OneDrive has the same
  second. The cTag matched afterwards, so the next save is not a conflict.
- The background service (2026-12-26, WSL2): `syncline service install` mounted
  OneDrive in 2 s, and it stayed mounted after closing the terminal. It used
  about 17 MB of memory. On `wsl --shutdown` it unmounted cleanly, and it
  started by itself with the next session, mounted in 1 s.
- Dolphin updating by itself (2026-12-26, WSL2): a file created and another one
  renamed on Windows showed up in an open window without F5.
- A conflict notification (2026-12-26, WSL2 with `dunst`, because WSL has no
  program to show them): it appeared after a real conflict on `test.txt`.
- `syncline status` (2026-12-26, WSL2) showed the progress of a 300 MB upload.
- A crash during a large upload (2026-12-26, WSL2): the service was killed about
  20 s after a new 300 MB file was copied. systemd started it again after 30 s,
  it mounted again, and the file was uploaded without a false conflict copy.
- `syncline status` (2026-12-27, WSL2) showed the progress of a 411 MB download.
- `syncline free` (2026-12-27, WSL2) freed a 411 MB video, which stayed in the
  folder and on OneDrive.
- *Free up space* in Dolphin's menu (2026-12-27, WSL2, Dolphin 26.12): it freed a
  file and `dunst` showed the result. KDE does not run it if the path of
  `syncline` itself contains a `%`.
- State icons in Dolphin (2026-12-27, WSL2): they appear on the real OneDrive.
- `syncline limit` (2026-12-27, WSL2): with a limit of 1.2 MB, opening a second file
  freed the one opened first.
- *Always keep on this device* (2026-12-27, WSL2) worked on the folder `testing` of the
  real OneDrive. Freeing it afterwards removed the mark and the downloads.
- The checks on GitHub Actions (2026-12-28) pass, with the FUSE tests and the plugin.
- The Arch package (2026-12-28, WSL2) was installed over a version from `go install`,
  and the service moved to it.
- `v0.1.0` from the releases page on the CachyOS laptop with Plasma (2026-12-28): it
  works in general use. The items below were not tried one by one.

**Not verified yet:**

- **Renaming in place, copying whole folders and deleting folders on the real
  OneDrive**, and what `PATCH` answers when the name is taken. Tested with real
  programs (cp, mv, rm, sed, vim) and FUSE mounts, but a fake server.
- Whether `CreateFile` refuses a taken name on the real OneDrive.
- Conflict notifications on Plasma.
- `syncline keep` following changes made on OneDrive, and working offline, on the
  real OneDrive.
- Continuing a large upload after losing the connection, on the real OneDrive.
- Saving from KDE programs and LibreOffice.
- A work or school account (its tenant may need admin consent first).
- Running for a long time with the background refresh picking up real
  changes made on the web (covered by tests with a fake server only).
- An expired delta link (`410 Gone`) on the real service.

## Known limitations

- If Syncline is killed just after OneDrive completes a new file and before that
  is recorded, the next run makes a conflict copy. The moment is very short.
- **An unfinished large upload starts over** if Syncline is restarted, and on
  Ctrl+C it only gets 30 seconds to finish. It stays pending meanwhile.
- **Renaming, deleting and creating folders need a connection.**
- OneDrive ignores case in names and Linux does not: creating `Notes.txt` next
  to `notes.txt` ends in a conflict copy.
- Changing only a file's date is accepted but not sent to OneDrive. The date
  goes with the content when that is uploaded.
- **Shared-folder shortcuts** (`remoteItem`, folders shared with you and
  added to your OneDrive) are not shown: they are not part of the drive's
  delta.
- **Changes made on OneDrive take up to a minute** to arrive, the refresh
  interval. Open Dolphin windows then update; other file managers may need F5.
- While a large file downloads on first open, the program that opened it simply
  waits. Only `syncline status` shows the progress.
- **Something always kept can only stop being kept by freeing it**, which deletes the
  download too. While its folder downloads, freeing it does not stop the files (up to
  four) under way.
- **On WSL the free space may be wrong:** Linux sees its virtual disk, which can be
  larger than what is left on the Windows disk. `syncline keep` relies on it.
- **On WSL the service does not keep Linux running:** Windows may shut it down
  once no Linux program is open.
- **KDE Baloo** would download every file if it indexed `~/OneDrive`. It is
  disabled on the development machine; exclude the folder if it is enabled.
- The state database has no foreign key for `parent_id`, so schema
  diagram tools do not draw the parent relation.

## Next: stage 4, writes

Goal: create, edit, rename and delete files from Dolphin, and have the
changes reach OneDrive.

Design decisions:

1. **When to upload.** Two seconds after the last save, because editors save
   several times in a row.
2. **Where writes go.** Into a working copy in `~/.local/state/syncline/edits`,
   marked as pending in the state database before the first write.
3. **Conflicts.** Decided: keep both. If the file changed on OneDrive (new
   cTag) while it was being edited locally, the remote one keeps its name and
   the local one is uploaded as `name (conflict YYYY-MM-DD).ext`.
4. **Large files.** Over 10 MiB they go in an *upload session*, in fragments, so a
   failure does not start them over. Graph requires it from 250 MB.
5. **Renames and deletes** map to Graph `PATCH` (new name or parent) and
   `DELETE`; deletes go to OneDrive's recycle bin, so they can be undone on
   the web.

Suggested order, each with TDD and its own commit:

1. ~~`graph`: simple upload, create folder, rename/move, delete.~~ Done
   (`CreateFile`, `ReplaceFile`, `CreateFolder`, `Move`, `Delete`), but tested
   only against a fake server. To check on the
   real service: what `Move` does when the name is taken.
2. ~~Upload sessions for large files.~~ Done.
3. ~~`state`: record of pending uploads (migration 3).~~ Done.
4. ~~Edit existing files: `edits` (working copies, upload, conflicts), `fusefs`
   and `mount`.~~ Done.
5. ~~Create, rename and delete files and folders.~~ Done.
6. Real test from Dolphin, Kate and LibreOffice (which save through a temporary
   file and a rename).
7. ~~A basic systemd user service, brought forward from stage 6.~~ Done
   (`syncline service install`), and closing the terminal of a `syncline mount`
   unmounts cleanly.

## Next: publishing it

1. ~~License, `syncline version`, checks on GitHub, guides for contributors.~~ Done.
2. ~~An Arch package with the program and Dolphin's plugin.~~ Done
   (`packaging/arch`). It builds the checkout it is in. Dolphin's menu entries still
   come from `syncline service install`, because they belong to each user.
3. ~~A release workflow that runs on a version tag.~~ Done: see
   [`releasing.md`](releasing.md). Rehearsed on GitHub (2026-12-28) with a draft; the
   notes come from `CHANGELOG.md`.
4. ~~Make the repository public, with private vulnerability reporting.~~ Done
   (2026-12-28). The logo comes from Google Gemini, whose terms (read that day) leave
   its use to whoever generated it.
5. ~~Publish `v0.1.0`.~~ Done (2026-12-28). The README explains how to install it from
   the releases page.
6. Send `syncline-bin` to the AUR. The recipe (`packaging/aur`) is ready and was
   rehearsed in a throwaway folder. **Waiting:** the AUR closed the registration of new
   accounts (seen on 2026-12-28), and will announce its return in the
   [Arch news](https://archlinux.org/news/). When it reopens: create the account with an
   SSH key and the email hidden, follow step 4 of [`releasing.md`](releasing.md), try it
   with Shelly, put it first in the README, and update the AUR from the release
   workflow. A `pacman` repository of our own was considered and left aside.

## Next: a safer way to change the code

Decided on 2026-12-28, now that others may use Syncline:

1. ~~Changes go through pull requests, and `main` and version tags are protected.
   CodeQL looks for security problems.~~ Done.
2. ~~End-to-end tests: the real `syncline` program against a fake OneDrive, which can also
   fail on purpose.~~ Done, in `e2e/` (see [testing](testing.md)): signing in, opening,
   creating, editing, renaming, moving and deleting files, changes from another device,
   a conflict, a damaged download, a lost connection, and a restart with changes not sent yet. Not covered:
   `free`, `keep` and `limit`, and the refresh every minute.
3. The same against the real OneDrive before each version, with an account only for tests.
4. A reviewer bot for pull requests. Not chosen yet.

## Later stages

See the roadmap in [`CLAUDE.md`](../CLAUDE.md): a GUI.

Ideas from [abraunegg/onedrive](https://github.com/abraunegg/onedrive), the best known
client for Linux, which copies whole files and has no files on demand (looked at on
2026-12-28), in suggested order:

1. ~~**Check downloads and uploads** against the hash that OneDrive gives
   (`quickXorHash`).~~ Done, with tests only: not tried yet with the real OneDrive.
2. **Stop a mass deletion**, such as an accidental `rm -r`, and ask first. Theirs starts
   at 1000 items.
3. **Learn of changes at once** with OneDrive's WebSocket notifications, instead of
   asking every minute. Check first that personal accounts have them.
4. **Names with `_vti_`**, which OneDrive refuses. The others it refuses are covered.
5. **Shared folders**, then SharePoint libraries and more than one account.
