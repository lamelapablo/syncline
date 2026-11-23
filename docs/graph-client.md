# Microsoft Graph client

[Microsoft Graph](https://learn.microsoft.com/graph/overview) is the REST API
behind Microsoft 365: users, mail, calendars and, for Syncline, OneDrive.
The `graph` package ([`client.go`](../internal/graph/client.go),
[`user.go`](../internal/graph/user.go)) wraps the few endpoints Syncline
needs.

## `syncline whoami`, end to end

This is the first command that uses everything built so far: the stored
token, automatic refresh, and an authenticated Graph request.

```mermaid
sequenceDiagram
    autonumber
    actor You
    participant CLI as cli.App<br/>(whoami.go)
    participant G as graph.Client
    participant TS as auth.TokenSource
    participant Store as auth.FileStore
    participant ID as Microsoft identity<br/>platform
    participant API as Microsoft Graph

    You->>CLI: syncline whoami
    CLI->>G: Me(ctx)
    G->>TS: AccessToken(ctx)
    TS->>Store: Load()
    Store-->>TS: Token
    alt token expires in more than 2 minutes
        Note over TS: use it as is
    else token expired or about to
        TS->>ID: POST /token (refresh_token)
        ID-->>TS: new Token
        TS->>Store: Save(new Token)
    end
    TS-->>G: access token
    G->>API: GET /me<br/>Authorization: Bearer ...
    API-->>G: 200 {displayName, userPrincipalName}
    G-->>CLI: User
    CLI->>You: Signed in as Ada Lovelace (ada@example.com)
```

## Every request goes through `get`

`Me` is two lines: it calls the private `get` helper with a path and a value
to fill. All the HTTP work lives in `get`, so future endpoints (listing
folders, downloading files) get authentication and error handling for free.

```mermaid
flowchart TD
    start(["get(ctx, path, out)"]) --> tok["Tokens.AccessToken(ctx)"]
    tok -->|error| errTok[/"getting access token: %w<br/>(ErrNoToken, ErrSignInRequired... stay inside)"/]
    tok --> req["GET BaseURL + path<br/>Authorization: Bearer token"]
    req -->|network error| errNet[/"error"/]
    req --> status{"status 200?"}
    status -->|no| apiErr[/"*APIError<br/>status, code, message"/]
    status -->|yes| decode["Decode JSON into out"]
    decode -->|invalid| errDecode[/"decoding response: ..."/]
    decode --> ok([nil])
```

## Errors

Graph reports errors as JSON:

```json
{ "error": { "code": "itemNotFound", "message": "The resource could not be found." } }
```

`readAPIError` turns that into an `*APIError` with the HTTP status, the code
and the message. If the body is not JSON (a proxy's error page, for example),
the `*APIError` still carries the status code. The body is read through
`io.LimitReader` so a huge error page cannot exhaust memory.

Token errors are wrapped with `%w`, so the chain stays intact all the way up:

```mermaid
flowchart LR
    e1["auth.ErrSignInRequired"] -->|wrapped by| e2["getting access token: ..."]
    e2 -->|wrapped by| e3["getting signed-in user: ..."]
    e3 --> fail["cli App.fail<br/>errors.Is(err, auth.ErrSignInRequired)"]
    fail --> msg["whoami: your session has expired;<br/>run 'syncline login' again"]
```

`App.fail` ([`cli.go`](../internal/cli/cli.go)) is shared by every command, so
they all give the same advice for the same problem:

| Situation | Message |
| --- | --- |
| Ctrl+C | `<command>: canceled` |
| `auth.ErrNoToken` | `<command>: not signed in; run 'syncline login' first` |
| `auth.ErrSignInRequired` | `<command>: your session has expired; run 'syncline login' again` |
| anything else | `<command>: <error>` |

## Why `graph` does not import `auth`

`graph.Client` needs tokens, but asks for them through its own interface:

```go
type TokenSource interface {
    AccessToken(ctx context.Context) (string, error)
}
```

This keeps `graph` independent: its tests use a three-line fake that returns
a fixed token, with no OAuth server involved, and nothing in `graph` changes
if the way tokens are obtained ever does.
