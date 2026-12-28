# Architecture

## Packages today

```mermaid
flowchart TD
    mainPkg["cmd/syncline<br/><i>main.go</i><br/>wires everything together"]
    cliPkg["internal/cli<br/><i>App, login, whoami, ls</i><br/>parses commands, prints output"]
    graphPkg["internal/graph<br/><i>Client, User, DriveItem</i><br/>Microsoft Graph requests"]
    authPkg["internal/auth<br/><i>Client, FileStore, TokenSource</i><br/>sign-in, token storage and refresh"]
    identity[("Microsoft identity platform<br/>login.microsoftonline.com")]
    graphApi[("Microsoft Graph<br/>graph.microsoft.com")]
    disk[("~/.config/syncline/token.json")]

    mainPkg -->|creates and injects| cliPkg
    mainPkg -->|creates| authPkg
    mainPkg -->|creates| graphPkg
    cliPkg -->|calls through interfaces| authPkg
    cliPkg -->|calls through interfaces| graphPkg
    graphPkg -->|"asks for tokens through<br/>its TokenSource interface"| authPkg
    authPkg -->|HTTPS| identity
    graphPkg -->|HTTPS| graphApi
    authPkg -->|reads / writes| disk
```

| Package | Responsibility | Talks to the terminal? |
| --- | --- | --- |
| `cmd/syncline` | Builds the real dependencies and starts the CLI. Contains no logic. | Only to report setup errors |
| `internal/cli` | Turns command-line arguments into actions and results into text. | Yes, it is the only one |
| `internal/auth` | Device code flow, token persistence and refresh (`TokenSource`). | Never |
| `internal/graph` | Authenticated requests to Microsoft Graph (`Me`, `ListChildren`, `Delta`). | Never |
| `internal/meta` | Keeps the metadata in the state current with `/delta`. | Never |
| `internal/cache` | Downloaded file contents, fetched once per version. | Never |
| `internal/edits` | Files changed locally: working copies and their upload. | Never |
| `internal/fusefs` | The FUSE filesystem: answers the kernel's requests. | Never |
| `internal/mount` | Runs it all: refresh, mount, background refresh, unmount. | Never |
| `internal/ipc` | The D-Bus API of the running service, and the client for it. | Never |
| `internal/desktop` | Tells the desktop what happened: folders to read again, conflicts. | Never |
| `internal/systemd` | Installs the background service and tells systemd when it is ready. | Never |
| `internal/state` | SQLite record of the drive after the last sync: items and the delta link. | Never |

Code under `internal/` can only be imported from inside this module. That is
enforced by the Go compiler.

## Dependency direction

Dependencies point **inwards**: the CLI knows about `auth` and `graph`, but
neither of them knows about the CLI. That is what will let a GUI reuse them
(and the files-on-demand packages) without changes.

`graph` does not import `auth` at all. It only needs "something that gives me
an access token", so it declares a one-method `TokenSource` interface, and
`main` passes it an `*auth.TokenSource`.

Likewise, the CLI does not depend on the concrete types. It declares the
small interfaces it needs, and `main` plugs in the real implementations:

```mermaid
classDiagram
    direction LR

    class App {
        <<internal/cli>>
        Stdout io.Writer
        Stderr io.Writer
        Auth Authenticator
        Tokens TokenSaver
        Graph GraphAPI
        Run(ctx, args) int
    }
    class Authenticator {
        <<interface, internal/cli>>
        RequestDeviceCode(ctx) DeviceCode, error
        PollToken(ctx, DeviceCode) Token, error
    }
    class TokenSaver {
        <<interface, internal/cli>>
        Save(Token) error
    }
    class GraphAPI {
        <<interface, internal/cli>>
        Me(ctx) User, error
        ListChildren(ctx, path) DriveItem[], error
    }
    class GraphTokenSource["TokenSource"] {
        <<interface, internal/graph>>
        AccessToken(ctx) string, error
    }
    class AuthClient["Client"] {
        <<internal/auth>>
        ClientID string
        Authority string
        HTTPClient *http.Client
    }
    class FileStore {
        <<internal/auth>>
        Save(Token) error
        Load() Token, error
    }
    class AuthTokenSource["TokenSource"] {
        <<internal/auth>>
        AccessToken(ctx) string, error
    }
    class GraphClient["Client"] {
        <<internal/graph>>
        BaseURL string
        Tokens TokenSource
        Me(ctx) User, error
        ListChildren(ctx, path) DriveItem[], error
    }

    App --> Authenticator : uses
    App --> TokenSaver : uses
    App --> GraphAPI : uses
    AuthClient ..|> Authenticator : satisfies
    FileStore ..|> TokenSaver : satisfies
    GraphClient ..|> GraphAPI : satisfies
    GraphClient --> GraphTokenSource : uses
    AuthTokenSource ..|> GraphTokenSource : satisfies
```

In Go a type satisfies an interface just by having the right methods. There is
no `implements` keyword, so `auth` and `graph` do not even know these
interfaces exist.
In tests, `cli` uses fakes that satisfy the same interfaces (see
[Testing](testing.md)).

## Where it is going

```mermaid
flowchart TD
    subgraph frontends["Frontends"]
        cliF["CLI<br/>internal/cli"]
        gui["GUI / Dolphin plugin<br/>status icons, actions"]
    end

    daemon["Daemon<br/>systemd user service"]

    subgraph core["Core packages (never print)"]
        fusePkg["internal/fusefs<br/>FUSE filesystem on ~/OneDrive"]
        cachePkg["internal/cache<br/>downloaded contents"]
        statePkg["internal/state<br/>SQLite metadata"]
        graphPkg["internal/graph<br/>Microsoft Graph client"]
        authPkg["internal/auth"]
    end

    cliF -. "D-Bus" .-> daemon
    gui -. "D-Bus" .-> daemon
    daemon --> fusePkg
    fusePkg --> statePkg
    fusePkg --> cachePkg
    cachePkg --> graphPkg
    statePkg -. "kept fresh by /delta" .- graphPkg
    graphPkg --> authPkg
```

Dashed arrows to the daemon are not decided yet. Until the daemon exists,
`syncline mount` does all the work itself, in a terminal or as a service. See
[Files on demand](files-on-demand.md) for the design.

## Background service

`syncline service install` writes a systemd *user* unit that runs the same
`syncline mount`; there is no second program.

```mermaid
sequenceDiagram
    participant You
    participant CLI as syncline service install
    participant SD as systemd (user)
    participant M as syncline mount

    You->>CLI: run it once
    CLI->>SD: write syncline.service, enable, restart
    SD->>M: start
    M->>M: refresh, mount ~/OneDrive
    M-->>SD: READY=1 (NOTIFY_SOCKET)
    SD-->>CLI: started
    CLI-->>You: "OneDrive is mounted"
    Note over SD,M: at every login: start<br/>after a failure: start again in 30 s
    SD->>M: SIGTERM at logout or stop
    M->>M: unmount, upload what is left
```

- **`Type=notify`:** without it, systemd would report success before knowing
  whether the mount works.
- **`READY=1`** is a datagram to a Unix socket, so it needs no library.

## Asking the service what it does

`syncline status` is another process, so it asks the running one over the
user's D-Bus ([`ipc`](../internal/ipc/ipc.go)). A tray icon can do the same.

```mermaid
sequenceDiagram
    participant C as syncline status
    participant B as D-Bus (user)
    participant M as syncline mount
    participant U as edits.Uploader
    participant K as cache.Cache

    M->>B: take the name io.github.lamelapablo.Syncline1
    Note over U: before each fragment:<br/>progress.set(bytes that arrived)
    Note over K: with each piece received:<br/>download.Write(piece)
    C->>B: Status()
    B->>M: Status()
    M->>U: Status(ctx)
    U-->>M: uploading (name, done, size), waiting (names)
    M->>K: Downloads()
    K-->>M: downloading (ID, received)
    Note over M: the state knows<br/>the name and size
    M-->>C: answer
    C-->>C: "45 %  big.iso"
```

- **No name on the bus means no Syncline running** (`ErrNotRunning`).
- **Uploads move in steps of 10 MiB**, the size of a fragment. Smaller
  files are sent whole, so they go from 0 % to done.
- **Downloads are counted as they arrive**, however many programs wait for the
  same one.
- **Without Go:** `busctl --user call io.github.lamelapablo.Syncline1
  /io/github/lamelapablo/Syncline1 io.github.lamelapablo.Syncline1 Status`.

`syncline free` works the same way, with the method `Free(path)`. It returns how
many files were freed, their size, and how many were left alone. Errors travel as
names, so `ipc` turns `…Syncline1.Error.NotFound` back into `state.ErrNotFound`.

### From Dolphin's menu

```mermaid
flowchart LR
    install["syncline service install"] -->|writes| file["~/.local/share/kio/servicemenus/<br/>syncline.desktop"]
    file -->|read by| dolphin["Dolphin's context menu"]
    dolphin -->|"Free up space, or<br/>Always keep on this device"| cmd["syncline free --notify files…<br/>syncline keep --notify files…"]
    cmd -->|D-Bus| service["the running service"]
    cmd -->|D-Bus| notice["desktop notification"]
```

A KDE *service menu* is a text file ([`menu.go`](../internal/desktop/menu.go)), so
this needs no plugin. It cannot be limited to one folder: outside `~/OneDrive` the
command only says so. `--notify` exists because a menu has no terminal to print to.

### Icons in Dolphin

The plugin ([`dolphin/overlay.cpp`](../dolphin/overlay.cpp)) shows the state that
the service works out ([`files.go`](../internal/mount/files.go)): `online`, `local`,
`always` or `syncing`.

```mermaid
sequenceDiagram
    participant D as Dolphin
    participant P as the plugin
    participant M as syncline mount

    D->>P: getOverlays(/OneDrive/Docs/a.txt)
    P-->>D: nothing yet
    P->>M: Files("/Docs")
    M-->>P: a.txt: online, b.txt: local
    P->>D: overlaysChanged(a.txt, cloud)
    Note over M: a.txt is opened and downloaded
    M->>P: signal FilesChanged(["/", "/Docs"])
    P->>M: Files("/Docs")
    M-->>P: a.txt: local
    P->>D: overlaysChanged(a.txt, check)
```

- **`getOverlays` never waits:** Dolphin calls it in the thread that draws its
  windows. It answers with what is known and corrects it later.
- **One question per folder**, not per file.
- **A folder** is `syncing` if anything inside is, or else `online` if anything is,
  or if it has no files.
  The search stops at the first such file.
- **The signal names every folder above the file**, because their icons can change
  too. The service looks for changes once a second (`filesWatcher`).
- An answer older than 5 seconds is asked for again when the folder is drawn. That
  covers what the signal does not, such as deleting the last online file of a folder.
