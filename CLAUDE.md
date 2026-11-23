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
- No `Co-Authored-By` or other AI attribution trailers in commit messages.
- Default branch is `main`.
- Keep `README.md` up to date when commands, setup steps or tooling change.
- Keep `docs/` up to date: it explains the code with Mermaid diagrams for the
  developer. When a change alters a flow, package or type shown there, update
  the matching document in the same commit; add a new document for each new
  major component.

### Checks before every commit

```sh
gofmt -l .        # must print nothing
go vet ./...
go test -race ./... # race detector on: the code is meant for concurrent use
golangci-lint run # config in .golangci.yml
```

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
internal/engine/     sync engine (named engine to avoid clashing with the
                     standard library sync package)
internal/state/      SQLite store of the last synced state
internal/trash/      freedesktop.org trash
```

Planned long-term shape:

- A background **daemon** (systemd user service) that runs the sync engine.
- Frontends talk to the daemon: the CLI, and a GUI (KDE system tray and/or a
  settings window). The IPC mechanism is still to be decided; D-Bus is the
  leading candidate because it integrates natively with KDE.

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

## Sync decisions

- **Local folder:** `~/OneDrive` by default.
- **State:** SQLite via `modernc.org/sqlite` (pure Go, no cgo), in
  `internal/state`. It stores the delta link and, for every known item, its
  ID, parent ID, name and content tag, because delta responses do not include
  item paths: paths are rebuilt from parent IDs.
- **Remote deletions:** the local copy is moved to the freedesktop trash
  (`~/.local/share/Trash`), never deleted outright, so nothing is lost while
  local changes are not yet detected.
- **Writes are atomic:** download to a temporary file in the destination
  directory, then rename.
- `/delta` can only be scoped to the drive root on work or school accounts,
  so Syncline always tracks the whole drive.

## Security

- Tokens are stored under `os.UserConfigDir()/syncline/` with file mode
  `0600` and directory mode `0700`. Later, consider the Secret Service API
  (KWallet).
- Never log, print or commit access or refresh tokens.

## Roadmap

1. ~~Auth and listing: `login`, `whoami`, `ls [path]`, automatic token refresh.~~ Done.
2. One-way download (cloud → local) using the `/delta` API.
3. Upload local changes, including upload sessions for files over 4 MB.
4. Two-way sync and conflict handling.
5. Daemon (systemd user service), file watching (inotify), and KDE
   integration.
6. GUI frontend.
