# Testing

The project follows test-driven development: every behavior starts as a
failing test. Unit tests never touch the real network, clock or terminal, so
they are fast and give the same result every time. A few end-to-end tests check that
the whole program works.

```bash
go test ./...          # all tests
go test -v ./...       # list every test and subtest
go test -race ./...    # also detect data races
```

## The same code, two wirings

Code receives its dependencies instead of creating them. Production and tests
pass different ones:

```mermaid
flowchart TB
    subgraph prod["Production (main.go)"]
        direction LR
        appP["cli.App"] --> clientP["auth.Client"]
        appP --> storeP["auth.FileStore<br/>~/.config/syncline"]
        appP --> termP["os.Stdout / os.Stderr"]
        clientP --> msP[("Microsoft")]
        clientP --> clockP["time.Now<br/>real sleep"]
    end

    subgraph test["Tests"]
        direction LR
        appT["cli.App"] --> fakeAuth["fakeAuth<br/>canned results"]
        appT --> fakeStore["fakeTokenStore<br/>remembers what it saved"]
        appT --> bufT["bytes.Buffer<br/>output to inspect"]
        clientT["auth.Client"] --> srvT[("httptest.Server<br/>pretends to be Microsoft")]
        clientT --> clockT["frozen clock<br/>instant sleep"]
    end
```

## Techniques used

### Interfaces and fakes (`internal/cli`)

`cli.App` depends on the `Authenticator` and `TokenSaver` interfaces, not on
`auth` types. [`login_test.go`](../internal/cli/login_test.go) defines fakes
that return whatever a test needs (a token, a "declined" error, a full disk)
and record how they were called.

### A local HTTP server (`internal/auth`)

`httptest.NewServer` starts a real HTTP server on localhost for the duration
of a test. The test points `Client.Authority` at it, so the real request
building, sending and JSON decoding all run. The handler can also check what
Syncline sent, such as the form fields.

```mermaid
sequenceDiagram
    participant T as Test
    participant C as auth.Client
    participant S as httptest.Server

    T->>S: start with a handler
    T->>C: Authority = server URL
    T->>C: RequestDeviceCode(ctx)
    C->>S: POST /devicecode
    Note over S: handler checks the form,<br/>returns canned JSON
    S-->>C: 200 OK + JSON
    C-->>T: DeviceCode
    T->>T: compare with expected value
```

### Controlling time

`auth.Client` has two unexported fields that tests replace:

- `now func() time.Time`: frozen at a fixed instant, so expiry times are
  predictable.
- `sleep func(ctx, d) error`: returns immediately and records each `d`, so a
  test of "poll three times, every 5 seconds" runs in microseconds and can
  assert the exact intervals.

When they are `nil`, the client uses `time.Now` and a real, cancelable sleep.
Because they are unexported, only code inside the `auth` package, including
its tests, can set them.

### The filesystem

`t.TempDir()` creates a fresh directory that Go deletes after the test. The
token store tests write there and check the real file modes on disk.

## End-to-end tests (`e2e`)

These test what a user gets: they build `syncline`, run its commands, and work with
the files in `~/OneDrive`. The program is the real one, wired by `main.go`. Only
Microsoft's services are fake.

```mermaid
flowchart LR
    test["Test"] -->|"runs commands,<br/>reads and writes files"| prog["syncline<br/>(another process)"]
    prog -->|"HTTPS_PROXY"| proxy["network<br/>can go offline"]
    proxy --> drive[("oneDrive<br/>in memory")]
    test -->|"changes files as another<br/>device, checks the result"| drive
    test -->|"cuts the connection"| proxy
```

- **How it reaches the fake OneDrive:** Go programs send their HTTPS connections to the
  proxy in `HTTPS_PROXY`, and trust the certificates in `SSL_CERT_FILE`. So Syncline
  needs no setting for another server, which could be misused to steal tokens.
- **Nothing real is at risk:** each test has its own home folder, D-Bus and proxy, and
  the proxy fails the test if the program asks for any other host.
- **Every test also checks** that the access token goes only to Graph, that no secret is
  in the log, and, with `-race`, that the program has no data races.
- They take about 15 seconds. `go test ./internal/...` leaves them out.
- `readSources` is there because Go repeats an old result if it sees no changes, and it
  does not see that the program was built from other code.

The fake OneDrive does what we know of the real one, so it cannot reveal where the real
one is different.

| File | What it has |
|---|---|
| [`e2e_test.go`](../e2e/e2e_test.go) | The tests |
| [`syncline_test.go`](../e2e/syncline_test.go) | Builds and runs the program |
| [`network_test.go`](../e2e/network_test.go) | The proxy |
| [`onedrive_test.go`](../e2e/onedrive_test.go) | The fake OneDrive |

## Programs inside a test mount

The tests in `internal/mount` run real programs (`cp`, `mv`, `vim`)
in a mount served by the test process itself. Never set `cmd.Dir` to a folder in
that mount, use `cd` in a shell script: the child would enter the folder while
the parent is still blocked starting it and cannot answer, and both hang.

## Conventions

- **Table-driven tests:** a slice of cases and a loop with `t.Run(tt.name, ...)`.
  Each case shows up as its own subtest, so you can run just one:
  `go test -run 'TestRun/ls_accepts_a_path' ./internal/cli`.
- **Test helpers call `t.Helper()`**, so failures point at the line in the
  test, not inside the helper.
- **Messages say `got` and `want`**: `exit code = 1, want 2`.
- **Shared test code** lives in `_test.go` files (for example
  [`helpers_test.go`](../internal/auth/helpers_test.go)), so it is never
  compiled into the real program.
