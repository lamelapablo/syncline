# Architecture

## Packages today

```mermaid
flowchart TD
    main["cmd/syncline<br/><i>main.go</i><br/>wires everything together"]
    cli["internal/cli<br/><i>App, Run, login</i><br/>parses commands, prints output"]
    auth["internal/auth<br/><i>Client, FileStore</i><br/>sign-in and token storage"]
    ms[("Microsoft identity platform<br/>login.microsoftonline.com")]
    disk[("~/.config/syncline/token.json")]

    main -->|creates and injects| cli
    main -->|creates| auth
    cli -->|calls through interfaces| auth
    auth -->|HTTPS| ms
    auth -->|reads / writes| disk
```

| Package | Responsibility | Talks to the terminal? |
| --- | --- | --- |
| `cmd/syncline` | Builds the real dependencies and starts the CLI. Contains no logic. | Only to report setup errors |
| `internal/cli` | Turns command-line arguments into actions and results into text. | Yes, it is the only one |
| `internal/auth` | Device code flow, token persistence and refresh (`TokenSource`). | Never |

Code under `internal/` can only be imported from inside this module. That is
enforced by the Go compiler.

## Dependency direction

Dependencies point **inwards**: the CLI knows about `auth`, but `auth` knows
nothing about the CLI. That is what will let a GUI reuse `auth` (and later the
sync engine) without changes.

The CLI does not depend on the concrete `*auth.Client` and `*auth.FileStore`
types. It declares the small interfaces it needs, and `main` plugs in the real
implementations:

```mermaid
classDiagram
    direction LR

    class App {
        <<internal/cli>>
        Stdout io.Writer
        Stderr io.Writer
        Auth Authenticator
        Tokens TokenSaver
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
    class Client {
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

    App --> Authenticator : uses
    App --> TokenSaver : uses
    Client ..|> Authenticator : satisfies
    FileStore ..|> TokenSaver : satisfies
```

In Go a type satisfies an interface just by having the right methods. There is
no `implements` keyword, so `auth` does not even know these interfaces exist.
In tests, `cli` uses fakes that satisfy the same interfaces (see
[Testing](testing.md)).

## Where it is going

```mermaid
flowchart TD
    subgraph frontends["Frontends"]
        cliF["CLI<br/>internal/cli"]
        gui["GUI<br/>KDE tray / settings window"]
    end

    daemon["Daemon<br/>systemd user service"]

    subgraph core["Core packages (never print)"]
        authPkg["internal/auth"]
        graphPkg["internal/graph<br/>Microsoft Graph client"]
        syncPkg["internal/sync<br/>sync engine"]
        statePkg["internal/state<br/>SQLite store"]
    end

    cliF -. "IPC (D-Bus?)" .-> daemon
    gui -. "IPC (D-Bus?)" .-> daemon
    daemon --> syncPkg
    syncPkg --> graphPkg
    syncPkg --> statePkg
    graphPkg --> authPkg
```

Dashed arrows are not decided yet. Until the daemon exists, the CLI calls the
core packages directly.
