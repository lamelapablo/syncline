# Syncline

A two-way OneDrive sync client for Linux, written in Go.

> **Status:** early development. Sign-in, `whoami` and `ls` work. Next:
> mounting OneDrive on `~/OneDrive` with files downloaded on demand, like
> OneDrive's Files On-Demand on Windows (see
> [docs/files-on-demand.md](docs/files-on-demand.md)). The `pull` command
> (full download) still exists but is being replaced.

## Goals

- Keep a local folder and OneDrive in sync in both directions.
- Work with personal Microsoft accounts and work or school (Microsoft Entra ID)
  accounts.
- Show every file without downloading it, and download content only when a
  file is opened (files on demand).
- Run quietly in the background on Linux, with a command-line interface first
  and a desktop GUI later.

## Usage

```sh
syncline login        # sign in to your Microsoft account
syncline whoami       # show the signed-in account
syncline ls [path]    # list files in a OneDrive folder (default: /)
syncline pull         # download OneDrive's changes into ~/OneDrive
syncline help         # show help
```

Exit codes: `0` success, `1` the command failed, `2` invalid usage.

`syncline login` prints a URL and a code. Open the URL in any browser, enter
the code and sign in. The token is saved to `~/.config/syncline/token.json`
(readable only by you); delete that file to sign out.

`syncline pull` keeps its record of what was synced in
`~/.local/state/syncline/state.db`. Files deleted on OneDrive are moved to
the desktop trash, never deleted outright. Local edits are not detected yet,
so treat `~/OneDrive` as read-only for now.

## Development

### Requirements

- Go (see the version in `go.mod`)
- [golangci-lint](https://golangci-lint.run/) v2

On Arch-based distributions (such as CachyOS):

```sh
sudo pacman -S go golangci-lint
```

### Everyday commands

Run all of these from the repository root.

| Task | Command |
| --- | --- |
| Run without building | `go run ./cmd/syncline <command>` |
| Build a binary | `go build -o syncline ./cmd/syncline` |
| Run all tests | `go test ./...` |
| Run tests verbosely | `go test -v ./...` |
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

```sh
gofmt -l . && go vet ./... && golangci-lint run && go test -race ./...
```

`gofmt -l .` must print nothing, and every other command must succeed.

### Workflow

- **Test-driven development:** write a failing test, make it pass with the
  simplest code, then refactor.
- **Small commits** using [Conventional Commits](https://www.conventionalcommits.org/),
  for example `feat(auth): request device code` or `test(cli): cover unknown commands`.

### Project layout

```
cmd/syncline/    program entry point (thin main)
internal/cli/    command-line frontend
internal/auth/   sign-in (device code flow) and token storage
internal/graph/  Microsoft Graph API client
internal/engine/ sync engine (pull)
internal/state/  SQLite sync state
internal/trash/  freedesktop.org trash
```

Code under `internal/` cannot be imported by other modules.

For how the code works, with diagrams, see [`docs/`](docs/README.md).
