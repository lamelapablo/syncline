# Syncline

Syncline is a two-way OneDrive sync client for Linux, written in Go. It is
being developed on CachyOS with KDE Plasma. The project is both a learning
exercise in Go and a practical tool for syncing a personal Outlook account and
a work or school Microsoft 365 account.

## Language

- **Everything in the repository is in English**: code, identifiers, comments,
  commit messages, Markdown files, error messages and CLI output.

## Collaboration

- The developer is learning Go. When writing code, explain the Go idioms used
  and why, briefly. Prefer clear, idiomatic code over clever code.
- Work in small iterations: one task, one red-green-refactor cycle, one commit.

## Development workflow

### Test-driven development

Follow red → green → refactor for every change in behavior:

1. **Red**: write a failing test that describes the behavior. Run it and
   confirm it fails for the expected reason.
2. **Green**: write the minimum code that makes it pass.
3. **Refactor**: clean up with the tests passing.

Testing conventions:

- Use the standard `testing` package. Prefer table-driven tests with
  `t.Run` subtests.
- Tests live next to the code (`foo.go` → `foo_test.go`).
- Do not hit the real network in unit tests. Use `net/http/httptest` for
  HTTP, `t.TempDir()` for the filesystem, and interfaces to inject fakes.
- Inject time (a `func() time.Time` or a clock interface) wherever behavior
  depends on it, such as token expiry.

### Commits

- Small, focused commits that each leave the build and tests green.
- Use [Conventional Commits](https://www.conventionalcommits.org/):
  `feat:`, `fix:`, `test:`, `refactor:`, `docs:`, `chore:`, `build:`, with an
  optional scope, for example `feat(auth): request device code`.
- Subject line in the imperative mood, at most 72 characters, no trailing
  period. Add a body when the "why" is not obvious.
- No `Co-Authored-By` or other AI attribution in commit messages or in the descriptions
  of pull requests.
- Default branch is `main`. Nobody pushes to it: every change goes in a short-lived
  branch (`feat/...`, `fix/...`, `docs/...`), one task each, and a pull request.
- A pull request is squashed into one commit, whose subject is the pull request's title,
  so the title follows Conventional Commits. The developer merges it.
- Keep `README.md` up to date when commands, setup steps or tooling change.
- Keep `docs/status.md` up to date: at the end of every task that changes what
  works, what was verified, known limitations or the next steps, update it
  (and its "Last updated" date) in the same commit. It is how work resumes
  on another machine or in a new session.
- Keep `docs/` up to date: it explains the code with Mermaid diagrams for the
  developer. When a change alters a flow, package or type shown there, update
  the matching document in the same commit; add a new document for each new
  major component.

### Checks before every commit

```bash
gofmt -l .        # must print nothing
go vet ./...
go test -race ./... # race detector on: the code is meant for concurrent use
golangci-lint run # config in .golangci.yml
make -C dolphin test # only if dolphin/ or internal/ipc changed
```

GitHub Actions runs the same (`.github/workflows/checks.yml`); keep both in step.

### Versions and license

- Semantic versioning, from Git tags such as `v0.1.0`. `syncline version` shows it.
- Pushing a tag publishes a release (`docs/releasing.md`). Its notes come from
  `CHANGELOG.md`, which is written for users.
- GPL-3.0-or-later. New dependencies must have a compatible license.

## Go practices

- Standard layout: `cmd/syncline` holds only a thin `main`; all logic lives
  in `internal/` packages.
- Wrap errors with context: `fmt.Errorf("requesting device code: %w", err)`.
  Error strings are lowercase with no trailing punctuation.
- Accept interfaces, return concrete types. Define interfaces where they are
  consumed, and keep them small.
- No package-level mutable state. Pass dependencies explicitly (HTTP client,
  clock, writers, paths) so they can be replaced in tests.
- Pass `context.Context` as the first argument to anything that does I/O or
  can block.
- Core packages never print to the terminal. They return values and errors,
  and the frontend decides how to present them.
- Always check `resp.StatusCode` and `defer resp.Body.Close()` for HTTP calls.
- Prefer the standard library. Add a dependency only when it clearly earns its
  place.

## Architecture

The sync logic is a core that several frontends will use. The CLI comes first,
and a GUI is planned, so nothing in the core may assume a terminal.

```
cmd/syncline/        thin main: wires dependencies, calls internal/cli
internal/cli/        command parsing and terminal output (CLI frontend)
internal/auth/       OAuth 2.0 device code flow, token storage and refresh
internal/graph/      Microsoft Graph API client
internal/state/      SQLite store of the drive's metadata
internal/meta/       keeps the state's metadata current with /delta
internal/cache/      downloaded file contents (singleflight per version)
internal/config/     the user's settings (JSON)
internal/edits/      working copies of files changed locally, and their upload
internal/fusefs/     the FUSE filesystem mounted on ~/OneDrive
internal/mount/      the files-on-demand service: refresh, mount, unmount
internal/ipc/        D-Bus API of the running service, and its client
internal/desktop/    folder updates, notifications and Dolphin's menu entry
dolphin/             C++ plugin: icons for the state of files in Dolphin
internal/systemd/    installs the background service (systemd user unit)
e2e/                 end-to-end tests: the real program, a fake OneDrive
packaging/arch/      the Arch package: program and Dolphin plugin
packaging/aur/       the AUR recipe, which installs the released package
```

Planned long-term shape:

- A background **daemon** (systemd user service) that keeps the filesystem
  mounted and the metadata fresh.
- Frontends talk to the daemon: the CLI, and a GUI (KDE system tray and/or a
  settings window). They
  use D-Bus (`internal/ipc`), which integrates natively with KDE.

## Microsoft identity and Graph

- Multi-tenant app registration named **Syncline**, in the developer's own
  Entra tenant. Supported accounts: any Entra ID tenant plus personal
  Microsoft accounts.
- Application (client) ID: `315f41cf-0840-4826-98b8-88f82d72ac09`
  (`auth.DefaultClientID`). Public client, no client secret; the ID is not a
  secret.
- Authority: `https://login.microsoftonline.com/common/oauth2/v2.0/`.
- Flow: device code (`/devicecode`, then poll `/token`). Never use ROPC.
- Delegated scopes: `Files.ReadWrite offline_access User.Read`. Keep scopes
  minimal.
- Many work or school tenants block third-party consent; their IT has to grant
  admin consent. Develop and test with the personal Outlook account.

## Design: files on demand (FUSE)

Syncline works like OneDrive's *Files On-Demand* on Windows: every file is
listed in `~/OneDrive`, but its content is only downloaded when it is opened.
Linux has no equivalent of Windows' Cloud Files API, so Syncline implements
a **FUSE filesystem** mounted on `~/OneDrive`.

- **Library:** `github.com/hanwen/go-fuse/v2` (its `fs` package). Requires
  `fusermount3`, from the `fuse3` package.
- **Mount point:** `~/OneDrive`, which must be an empty directory.
- **Metadata:** listing a folder never touches the network. The SQLite state
  (`internal/state`) holds every item's ID, parent, name, size, modification
  time and cTag, kept up to date with `/delta`: once at mount, then
  periodically in the background. Paths are rebuilt from parent IDs, because
  delta responses do not include them.
- **Content cache:** `$XDG_CACHE_HOME/syncline/` (usually
  `~/.cache/syncline/`). A file's content is downloaded on first open and
  kept, keyed by item ID and cTag; a new cTag invalidates it.
- **Remote deletions:** the item disappears from the listing and its cached
  content is dropped.
- `/delta` can only be scoped to the drive root on work or school accounts,
  so Syncline always tracks the whole drive.
- **Trade-offs accepted:** when Syncline is not running, `~/OneDrive` is an
  empty folder; without internet, only cached files can be opened.

An earlier full-download design (`syncline pull`) was replaced by this one
and removed; it remains in the git history.

## Security

- Tokens are stored under `os.UserConfigDir()/syncline/` with file mode
  `0600` and directory mode `0700`. Later, consider the Secret Service API
  (KWallet).
- Never log, print or commit access or refresh tokens.

## Roadmap

1. ~~Auth and listing: `login`, `whoami`, `ls [path]`, automatic token refresh.~~ Done.
2. ~~Full one-way download (`pull`).~~ Superseded by files on demand; its
   delta, state and download code is reused.
3. ~~Read-only mount: `syncline mount` lists the drive from the state and
   downloads files into the cache when they are opened. Metadata refreshes
   from `/delta` in the background.~~ Done. Known gap: shared-folder
   shortcuts (`remoteItem`) are not shown.
4. Writes: create, edit, rename and delete through the mount, uploaded to
   OneDrive (upload sessions for files over 10 MiB), with conflict handling.
5. Offline and cache control: "free up space" (done: `syncline free` and
   Dolphin's menu), "always keep on this device" (done: `syncline keep`
   and Dolphin's menu), and a cache size limit (done: `syncline limit`).
6. Daemon: systemd user service that mounts at login (done, `syncline service
   install`), with a D-Bus API (`Status`, `Free` and `Keep`, used by the commands of
   the same names, and `Files`, used by Dolphin's plugin).
7. ~~KDE integration: Dolphin overlay icons (cloud / downloaded), with a C++/Qt
   plugin (`dolphin/`), and context menu actions.~~ Done.
8. GUI frontend: system tray icon with the progress of uploads and downloads
   ("uploading big.iso, 45 %"), as on Windows. The D-Bus API
   reports both already.
