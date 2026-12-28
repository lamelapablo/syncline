<div align="center">

<img src="assets/syncline.svg" alt="Syncline logo" width="160">

# Syncline

A two-way OneDrive sync client for Linux, written in Go.

[![Latest version](https://img.shields.io/github/v/release/lamelapablo/syncline)](https://github.com/lamelapablo/syncline/releases/latest)
[![Checks](https://github.com/lamelapablo/syncline/actions/workflows/checks.yml/badge.svg?branch=main)](https://github.com/lamelapablo/syncline/actions/workflows/checks.yml?query=branch%3Amain)
[![License](https://img.shields.io/github/license/lamelapablo/syncline)](LICENSE)

</div>

> **Status:** early development. `syncline mount` shows your whole OneDrive
> in `~/OneDrive` and downloads a file only when you open it, like OneDrive's
> Files On-Demand on Windows. You can create, edit, rename and delete
> files and folders.

> [!WARNING]
> **This is beta software and it changes your real OneDrive:** deleting a file in
> `~/OneDrive` deletes it there too. Keep a backup of what matters. OneDrive's
> recycle bin keeps deleted files for a while.

Syncline is an independent project. It is not made, endorsed or supported by
Microsoft; OneDrive is a trademark of Microsoft.

## Goals

- Keep a local folder and OneDrive in sync in both directions.
- Work with personal Microsoft accounts and work or school (Microsoft Entra ID)
  accounts.
- Show every file without downloading it, and download content only when a
  file is opened (files on demand).
- Run quietly in the background on Linux, with a command-line interface first
  and a desktop GUI later.

## Installation

In the commands below, `$` stands for the terminal's prompt. Do not type or copy it.

### Arch-based distributions

The package has the program and its icons for Dolphin. It has been tried on CachyOS.
Download the `.pkg.tar.zst` file of the
[latest version](https://github.com/lamelapablo/syncline/releases/latest) and, in the
folder where it is, run:

```console
$ sudo pacman -U syncline-*.pkg.tar.zst
```

Then sign in to your Microsoft account, and start it, now and whenever you log in.
`~/OneDrive` must be empty or not exist:

```console
$ syncline login
$ syncline service install
```

Your files are now in `~/OneDrive`. Restart Dolphin to see the icons.

**To update**, install the package of the new version in the same way, and restart the
service:

```console
$ systemctl --user restart syncline
```

**To uninstall**, first check with `syncline status` that nothing is waiting to be
uploaded. Your files stay on OneDrive.

```console
$ syncline service uninstall
$ sudo pacman -R syncline
```

<details>
<summary><b>Building the package yourself</b></summary>

This has the latest changes, also those not released yet. To update, run `git pull` and
the last command again.

```console
$ sudo pacman -S --needed base-devel git
$ git clone https://github.com/lamelapablo/syncline.git
$ cd syncline/packaging/arch
$ makepkg -csi
```

</details>

<details>
<summary><b>Moving from a version installed with <code>go install</code></b></summary>

Remove Dolphin's plugin first, because `pacman` does not replace files it did not
install. From the `syncline` folder:

```console
$ sudo make -C dolphin uninstall
```

Then install the package, and move the service to it:

```console
$ /usr/bin/syncline service install
$ rm ~/go/bin/syncline
```

You stay signed in, and downloaded files are kept.

</details>

### Other distributions

These should work, but are untested. You need Go 1.21 or later (it downloads the
version Syncline needs), Git and FUSE 3 (usually a package called `fuse3`).

```console
$ git clone https://github.com/lamelapablo/syncline.git
$ cd syncline
$ go install ./cmd/syncline
```

The program goes to `~/go/bin`. If your shell does not find `syncline`, add that
folder to your `PATH`. Then run `syncline login` and `syncline service install`, as
above. The [icons for Dolphin](#icons-in-dolphin) are installed separately.

To update, run `git pull`, `go install ./cmd/syncline` and `syncline service install`.
To uninstall, run `syncline service uninstall` and delete `~/go/bin/syncline`.

## Usage

```console
$ syncline login        # sign in to your Microsoft account
$ syncline whoami       # show the signed-in account
$ syncline ls [path]    # list files in a OneDrive folder (default: /)
$ syncline mount        # show OneDrive in ~/OneDrive until Ctrl+C
$ syncline status       # show what is being uploaded and downloaded
$ syncline free <path>...      # delete downloaded copies, keeping the files on OneDrive
$ syncline keep <path>...      # download files or folders and always keep them here
$ syncline limit [size|none]   # show or set the space for downloaded files
$ syncline service install     # keep it mounted in the background, from login
$ syncline service uninstall   # stop that and remove it
$ syncline version      # show the version
$ syncline help         # show help
```

Exit codes: `0` success, `1` the command failed, `2` invalid usage.

### Signing in

```console
$ syncline login
```

It prints a URL and a code. Open the URL in any browser, enter
the code and sign in. The token is saved to `~/.config/syncline/token.json`
(readable only by you); delete that file to sign out.

### Where things are kept

Syncline keeps the drive's metadata (names, sizes, dates) in
`~/.local/state/syncline/state.db` and downloaded contents in
`~/.cache/syncline/`. Browsing never waits for the network; opening a file
that is not cached yet downloads it first. `~/OneDrive` must be empty before
mounting, and is empty again after you press Ctrl+C.

Requires FUSE 3 (`fusermount3`, from the `fuse3` package). If KDE's file
indexer (Baloo) is enabled, exclude `~/OneDrive` from it, or it will open,
and therefore download, every file.

If Syncline is killed without unmounting, the folder stays "mounted" with
nothing behind it ("Transport endpoint is not connected"). The next `mount`
fixes it. To do it by hand:

```console
$ fusermount3 -uz ~/OneDrive
```

### Uploads and downloads

New files and changes are uploaded about two seconds after you save. Large files
are sent in parts, so a lost connection does not start them over; stopping
Syncline does. Until then they are kept in `~/.local/state/syncline/edits/`: do not
delete that folder, or `state.db` next to it, while changes are waiting. If a
file also changed on OneDrive, both versions are kept, yours as
`name (conflict YYYY-MM-DD).ext`, and a desktop notification tells you. Plasma
shows those by itself; without a desktop you need a program such as `dunst`.

To see the progress, and what is waiting to be uploaded:

```console
$ syncline status
$ watch -n 1 syncline status   # keep it on screen, until Ctrl+C
```

### Freeing up space

```console
$ syncline free ~/OneDrive/Videos   # one folder
$ syncline free ~/OneDrive          # everything
```

This deletes the downloaded copies of what is there, which stays on OneDrive and is
downloaded again when opened. Files with changes not uploaded yet are left alone. In Dolphin, right-click and choose *Free up space
(OneDrive)*; `syncline service install` adds it, and a notification shows the result.
KDE cannot limit it to one folder, so it also appears elsewhere, where it does
nothing. **Deleting a file in `~/OneDrive` is different: it
deletes it from OneDrive too.**

### Always keeping files here

```console
$ syncline keep ~/OneDrive/Documents
```

This does the opposite: it downloads the folder and
always keeps it on this computer, up to date and with what is added later, so it
works without internet. In Dolphin, it is *Always keep on this device (OneDrive)*.
Freeing it undoes this, also for just one file of a folder that is kept. It refuses
if less than 1 GB of the disk would stay free.

### Limiting the space

```console
$ syncline limit         # show the limit and the space in use
$ syncline limit 20GB    # change it
$ syncline limit none    # remove it
```

Downloaded files may take up 10 GB, without counting those always kept. Beyond
that, those opened longest ago are freed, about once a minute. The limit
is kept in `~/.config/syncline/config.json`, and applies without restarting.

### Icons in Dolphin

A plugin shows where the content of each file is: a cloud (only on OneDrive), a
green check on white (also on this computer), a white check on green (always kept on
this computer) or arrows (being transferred, or waiting for it). A folder shows a
cloud if anything in it is only on OneDrive, or if it is empty.

The Arch package includes it. Otherwise, install it for the whole system. It is
written in C++, the only language Dolphin accepts:

```console
$ cd dolphin
$ make
$ sudo make install     # sudo make uninstall removes it
```

It needs `make`, a C++ compiler and what Dolphin itself uses (`qt6-base`, `kio`).
Restart Dolphin afterwards. After a major update of Qt or KDE, build it again.

### Good to know

Renaming, deleting and creating folders happen on OneDrive at once, so they
need a connection. Deleted files go to OneDrive's recycle bin.

### In the background

```console
$ syncline service install
```

This adds a systemd user service, so that no terminal has
to stay open. It starts when you log in and restarts if it fails. It needs an
[installed](#installation) program, not `go run`. Stop a `syncline mount` of your
own first: only one can run at a time.

To look after it:

```console
$ systemctl --user status syncline   # see whether it runs
$ journalctl --user -u syncline      # read its messages
$ systemctl --user stop syncline     # stop it until the next login
$ syncline service uninstall         # remove it
```

On **WSL**, services do not keep the virtual machine running: Windows may shut
it down once no Linux program is open, and OneDrive with it.

## Development

### Requirements

- Go (see the version in `go.mod`)
- [golangci-lint](https://golangci-lint.run/) v2
- FUSE 3 (`fusermount3`), for `syncline mount`

On Arch-based distributions (such as CachyOS):

```console
$ sudo pacman -S go golangci-lint fuse3
```

### Setting up a new machine

1. Install the requirements above, plus `git` and the GitHub CLI
   (`sudo pacman -S git github-cli`).
2. Sign in to GitHub and clone:

   ```console
   $ gh auth login
   $ gh repo clone lamelapablo/syncline ~/Projects/syncline
   ```

3. Set your git identity if this machine has none (`git config --global
   user.name` / `user.email`).
4. Open the folder in VS Code and install the recommended extensions.
5. Check that everything builds and passes:

   ```console
   $ gofmt -l . && go vet ./... && golangci-lint run && go test -race ./...
   ```

6. Sign in to Microsoft: `go run ./cmd/syncline login`. Tokens are per
   machine (`~/.config/syncline/token.json`) and are never copied or
   committed.
7. Mount: `go run ./cmd/syncline mount`. The state database and the content
   cache are rebuilt on the first mount; there is nothing to copy from the
   other machine.

Then read [`docs/status.md`](docs/status.md) to see where the work stands.

### Editor

The repository recommends VS Code extensions in `.vscode/extensions.json`;
VS Code offers to install them when you open the folder:

- **Go** (`golang.go`): language support, tests and debugging.
- **Markdown Preview Mermaid Support** (`bierner.markdown-mermaid`): renders
  the diagrams in `docs/`.
- **SQLite Viewer** (`qwtel.sqlite-viewer`): browse the state database
  (`~/.local/state/syncline/state.db`).

Other files under `.vscode/` stay out of git, so personal settings are not
shared.

### Everyday commands

Run all of these from the repository root.

| Task | Command |
| --- | --- |
| Run without building | `go run ./cmd/syncline <command>` |
| Build a binary | `go build -o syncline ./cmd/syncline` |
| Run all tests | `go test ./...` |
| Run tests verbosely | `go test -v ./...` |
| Run all but the end-to-end tests | `go test ./internal/...` |
| Run one test | `go test -run 'TestRun/ls' ./internal/cli` |
| Run tests with the race detector | `go test -race ./...` |
| Test coverage summary | `go test -cover ./...` |
| Coverage report in the browser | `go test -coverprofile=coverage.out ./... && go tool cover -html=coverage.out` |
| Format code | `gofmt -w .` |
| List unformatted files | `gofmt -l .` |
| Static checks (built in) | `go vet ./...` |
| Lint | `golangci-lint run` |
| Tidy dependencies | `go mod tidy` |
| Read package docs | `go doc ./internal/cli` |

### Before every commit

```console
$ gofmt -l . && go vet ./... && golangci-lint run && go test -race ./...
```

`gofmt -l .` must print nothing, and every other command must succeed.

### Workflow

- **Test-driven development:** write a failing test, make it pass with the
  simplest code, then refactor.
- **Pull requests:** nothing is pushed to `main`. Each task has a short-lived branch and
  a pull request, which becomes one commit when it is merged.
- **Checks on GitHub:** [`checks.yml`](.github/workflows/checks.yml) runs all of the above,
  the plugin's tests and a search for known vulnerabilities on every push to `main`
  and every pull request. A pull request cannot be merged until they pass. CodeQL also
  looks for security problems.
- **Small commits** using [Conventional Commits](https://www.conventionalcommits.org/),
  for example `feat(auth): request device code` or `test(cli): cover unknown commands`.

### Project layout

```
cmd/syncline/    program entry point (thin main)
internal/cli/    command-line frontend
internal/auth/   sign-in (device code flow) and token storage
internal/graph/  Microsoft Graph API client
internal/state/  SQLite sync state
internal/meta/   keeps metadata current with /delta
internal/cache/  downloaded file contents
internal/edits/  local changes waiting to be uploaded
internal/fusefs/ the FUSE filesystem
internal/mount/  the files-on-demand service
internal/systemd/ runs it in the background
internal/ipc/    answers "syncline status" and "syncline free" over D-Bus
dolphin/         C++ plugin: state icons in Dolphin
internal/config/ the user's settings
internal/desktop/ Dolphin's menu, desktop notifications, Dolphin updates
```

Code under `internal/` cannot be imported by other modules.

For how the code works, with diagrams, see [`docs/`](docs/README.md).

## Contributing

Bug reports and pull requests are welcome: see [`CONTRIBUTING.md`](CONTRIBUTING.md).
Report security problems in private, as [`SECURITY.md`](SECURITY.md) explains.

## License

Copyright (C) 2026 the Syncline authors.

Syncline is free software: you can redistribute it and/or modify it under the terms
of the GNU General Public License as published by the Free Software Foundation,
either version 3 of the License, or (at your option) any later version. It comes
without any warranty. See [`LICENSE`](LICENSE).

The logo was designed with Google Gemini and redrawn as an SVG.
