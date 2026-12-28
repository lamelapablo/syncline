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

## Every JSON request goes through `do`

`Me` is two lines: it calls the private `get` helper with a path and a value
to fill. `get` builds the request and hands it to `do`, which authenticates,
sends and decodes. Uploads and other changes build their own request and use
the same `do`, so they get authentication and error handling for free.
(`Download` is the exception: its answer is not JSON.)

```mermaid
flowchart TD
    start(["do(req, out)"]) --> tok["Tokens.AccessToken(ctx)"]
    tok -->|error| errTok[/"getting access token: %w<br/>(ErrNoToken, ErrSignInRequired... stay inside)"/]
    tok --> req["Send req with<br/>Authorization: Bearer token"]
    req -->|network error| errNet[/"error"/]
    req --> status{"status 2xx?"}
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

## Listing a folder (`syncline ls`)

`ListChildren` ([`drive.go`](../internal/graph/drive.go)) returns the files
and folders inside a OneDrive folder, as `[]DriveItem`.

### Addressing a folder by path

Graph can address an item by its path, written between `root:` and `:`:

| `syncline ls ...` | Request path |
| --- | --- |
| *(nothing)* or `/` | `/me/drive/root/children` |
| `Documents` | `/me/drive/root:/Documents:/children` |
| `Documents/Sub folder` | `/me/drive/root:/Documents/Sub%20folder:/children` |
| `Música #1` | `/me/drive/root:/M%C3%BAsica%20%231:/children` |

Each segment goes through `url.PathEscape`. Without it, a `#` in a folder
name would be read as the start of a URL fragment and a `?` as the start of
a query string, so the request would silently ask for the wrong folder.

### Paging

A folder can hold thousands of items, and Graph returns them in pages. Each
page includes an `@odata.nextLink` with the URL of the next one, until the
last page, which has none:

```mermaid
sequenceDiagram
    participant LC as ListChildren
    participant API as Microsoft Graph

    LC->>API: GET /me/drive/root:/Photos:/children
    API-->>LC: value: [200 items]<br/>@odata.nextLink: ...?$skiptoken=A
    LC->>API: GET ...?$skiptoken=A
    API-->>LC: value: [200 items]<br/>@odata.nextLink: ...?$skiptoken=B
    LC->>API: GET ...?$skiptoken=B
    API-->>LC: value: [57 items]<br/>(no nextLink: last page)
    Note over LC: return all 457 items
```

### Never send the token elsewhere

Every request carries `Authorization: Bearer <token>`. A next link is a URL
that came from a server response, so `getURL` only follows URLs that start
with `BaseURL`. Anything else is refused before the token is even fetched:

```mermaid
flowchart LR
    url["URL to fetch"] --> check{"starts with<br/>BaseURL + '/'?"}
    check -->|no| refuse[/"error: refusing to send credentials"/]
    check -->|yes| send["attach token and send"]
```

### `DriveItem`

```go
type DriveItem struct {
    ID              string
    Name            string
    Size            int64
    LastModified    time.Time
    CTag            string         // changes whenever the content changes
    ParentReference *ItemReference // the containing folder's ID
    Folder          *Folder        // set only for folders
    File            *File          // set only for files (with content hashes)
    Root            *struct{}      // set only on the drive's root
    Deleted         *Deleted       // set when a delta reports a deletion
}
```

Graph marks an item as a folder by *including* a `folder` object, and as a
file by including a `file` object. Pointers model that exactly: `nil` means
"not present". `IsFolder()` is just `i.Folder != nil`, and `IsRoot()` and
`IsDeleted()` work the same way.

### How the CLI shows it

[`ls.go`](../internal/cli/ls.go) sorts folders first, then names ignoring
case, and prints one line per item:

```
2026-11-20 14:03          -  Documents/
2026-11-21 09:10     1.5 KB  notes.txt
```

- Times are shown in your local time zone (`App.Location`, which tests set
  to UTC so the expected output never depends on the machine).
- Sizes use binary units, 1 KB = 1024 bytes, as file managers do.
- A `404` from Graph becomes `ls: <path>: no such folder`; other errors go
  through `App.fail` like every command.

## Tracking changes (`Delta`)

`Delta` ([`delta.go`](../internal/graph/delta.go)) asks Graph what changed in
the whole drive. It is the basis of syncing:

1. The first call, with an empty link, returns **every** item, page by page
   (following `@odata.nextLink`, like `ListChildren`).
2. The last page carries an `@odata.deltaLink` instead. Syncline saves it.
3. The next call passes that link and gets **only what changed** since then:
   new, modified, moved, renamed and deleted items.

Things to know about delta responses:

- **Parents come before children**, so a folder is always known before the
  files inside it.
- **Items have no path**, only `parentReference.id`. Paths have to be rebuilt
  from the chain of parent IDs, which is why the sync state stores every
  item's parent ID and name.
- **Deleted items** come with a `deleted` facet and often nothing else useful
  (no name, no parent), so the sync state is also needed to know what was
  deleted.
- If a saved link is too old, Graph answers `410 Gone`. `Delta` then returns
  an error wrapping `ErrResyncRequired`, and the caller starts over with an
  empty link.

## Downloading a file (`Download`)

`Download` ([`download.go`](../internal/graph/download.go)) writes a file's
content to any `io.Writer`, so the caller decides where the bytes go (a
temporary file, a hash, a buffer in tests).

Graph does not send the content itself. The item's metadata has a short-lived,
pre-authenticated URL on a storage host, and the hash of the content:

```mermaid
sequenceDiagram
    participant S as Syncline
    participant API as graph.microsoft.com
    participant Blob as Storage host<br/>(e.g. *.files.1drv.com)

    S->>API: GET /me/drive/items/{id}<br/>Authorization: Bearer token
    API-->>S: quickXorHash,<br/>@microsoft.graph.downloadUrl
    S->>Blob: GET https://...?signature<br/>(no Authorization header)
    Blob-->>S: 200 OK + file bytes
    Note over S: into the writer and into QuickXor
    Note over S: another hash? DamagedError
```

The storage URL does not need the token, and the token must never reach a host
other than Graph. The tests use a second server that fails if it receives any
`Authorization` header. Errors never have the URL, because they are logged and it
works for anyone.

If the metadata has no URL, `Download` asks for `/items/{id}/content`, which answers
with a **redirect** to one. By default, Go's HTTP client follows redirects on its own
and decides which headers to forward. `Download` turns that off, by copying the client
and setting `CheckRedirect` to return `http.ErrUseLastResponse`, and follows the
`Location` itself.

`QuickXor` ([`quickxor.go`](../internal/graph/quickxor.go)) computes the hash while the
bytes pass by: it is an `io.Writer`, and `io.MultiWriter` writes to it and to the file.
It takes about 1.5 s per GB.

`io.Copy` streams the body into the writer in small chunks, so even a
multi-gigabyte file never has to fit in memory.

## Uploading a file (`CreateFile`, `ReplaceFile`)

Both functions ([`upload.go`](../internal/graph/upload.go)) send the whole
content in one `PUT` and return the item Graph answers with, including its
new cTag. The [`edits`](files-on-demand.md#editing-files) package calls them.

```mermaid
flowchart TD
    create["CreateFile(parentID, name)"] -->|"PUT /items/{parent}:/{name}:/content<br/>conflictBehavior=fail"| upload
    replace["ReplaceFile(id)"] -->|"PUT /items/{id}/content"| upload
    upload["upload"] --> size{"over 250 MB?"}
    size -->|yes| tooLarge["ErrTooLarge<br/>(no request sent)"]
    size -->|no| status{"HTTP status"}
    status -->|"200 or 201"| item["DriveItem"]
    status -->|other| apiErr["*APIError<br/>(409: name taken)"]
```

- `CreateFile` never overwrites a file with the same name; Graph would by
  default.
- `ReplaceFile` does **not** detect conflicts. Its caller has to compare
  cTags first.
- The caller passes the size because an `io.Reader` does not know it, and
  keeps ownership of the reader: `io.NopCloser` stops the HTTP client from
  closing it.

## Uploading a large file (`session.go`)

An *upload session* ([`session.go`](../internal/graph/session.go)) sends a file
in fragments of 10 MiB (Graph requires a multiple of 320 KiB). It has no 250 MB
limit, and a failure only repeats one fragment.

```mermaid
sequenceDiagram
    participant S as Syncline
    participant API as graph.microsoft.com
    participant Up as Upload host

    S->>API: POST .../createUploadSession<br/>Authorization: Bearer token
    API-->>S: uploadUrl
    S->>Up: GET uploadUrl (no token)
    Up-->>S: nextExpectedRanges: ["0-"]
    S->>Up: PUT bytes 0-10485759/25000000
    Up-->>S: 202, nextExpectedRanges: ["10485760-"]
    S-xUp: PUT fails (503, lost connection...)
    S->>Up: GET uploadUrl: what is missing?
    S->>Up: PUT the rest
    Up-->>S: 201 + DriveItem
```

- `StartCreate` and `StartReplace` open the session; `SendSession` sends the
  content, or continues it; `CancelSession` discards it.
- The upload URL needs no token, so it never gets one, and the URL is removed
  from error messages: whoever reads it in a log could use it.
- `SendSession` calls `before(last)` ahead of each fragment, so the caller can
  stop until the very end.
- It takes an `io.ReaderAt`, not an `io.Reader`, to be able to go back.

## Changing items (`items.go`)

These functions ([`items.go`](../internal/graph/items.go)) change the drive
without sending file contents. The `edits` package uses them.

| Function | Request | Notes |
| --- | --- | --- |
| `Item` | `GET /items/{id}` | Current metadata of one item. |
| `CreateFolder` | `POST /items/{parent}/children` | Fails with 409 if the name is taken. |
| `Move` | `PATCH /items/{id}` | Renames and moves in one request. Microsoft does not document what happens if the name is taken. |
| `SetModTime` | `PATCH /items/{id}` | Changes `fileSystemInfo`. Sends `If-Match`, so the cTag it returns belongs to the same content. |
| `Delete` | `DELETE /items/{id}` | Goes to the recycle bin. With a cTag, sends `If-Match`, so a file that changed on OneDrive is kept (412). |
