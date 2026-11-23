# Token storage

## What is stored and where

`auth.FileStore` ([`store.go`](../internal/auth/store.go)) keeps the token in
one JSON file:

```
~/.config/syncline/          drwx------  (0700)
└── token.json               -rw-------  (0600)
```

The path comes from `auth.DefaultTokenPath()`, which uses
`os.UserConfigDir()` (that is `$XDG_CONFIG_HOME`, or `~/.config` when it is
not set).

```json
{
  "access_token": "eyJ0eX...",
  "refresh_token": "M.C5...",
  "expires_at": "2026-11-23T20:19:22-03:00"
}
```

| Field | Lifetime | Used for |
| --- | --- | --- |
| `access_token` | About 1 hour | Sent with every Microsoft Graph request |
| `refresh_token` | Weeks to months | Getting a new access token without signing in again |
| `expires_at` | | Knowing when the access token stops working |

`expires_at` is an absolute time, not the `expires_in` seconds that Microsoft
sends. "3600 seconds" is meaningless once saved to disk, because nobody
remembers when the countdown started.

## Permissions

Each octal digit is the sum of read (4), write (2) and execute (1), for the
owner, the group and everyone else, in that order:

```mermaid
flowchart LR
    subgraph file["token.json = 0600"]
        direction TB
        fOwner["owner: 6 = read + write"]
        fGroup["group: 0 = nothing"]
        fOthers["others: 0 = nothing"]
    end
    subgraph dir["syncline/ = 0700"]
        direction TB
        dOwner["owner: 7 = read + write + enter"]
        dGroup["group: 0 = nothing"]
        dOthers["others: 0 = nothing"]
    end
```

For a directory, "execute" means "can enter it". With `0700`, other users on
the machine cannot even list what is inside.

## Atomic save

Writing straight into `token.json` is risky: a crash, power cut or full disk
in the middle leaves a truncated, invalid file, and both the old and the new
token are lost. `Save` avoids that:

```mermaid
flowchart TD
    start([Save token]) --> marshal["Encode token as JSON"]
    marshal --> mkdir["MkdirAll(dir, 0700)"]
    mkdir --> temp["CreateTemp(dir, '.token-*.json')<br/>created with mode 0600"]
    temp --> write["Write JSON to the temp file"]
    write -->|error| cleanup["Close and remove the temp file"]
    write --> close["Close the temp file<br/>(check the error: data may<br/>not be on disk yet)"]
    close -->|error| cleanup
    close --> rename["Rename temp file → token.json<br/><b>atomic</b>"]
    rename -->|error| cleanup
    rename --> done([token.json replaced])
    cleanup --> fail([return error<br/>old token.json untouched])
```

The key is the last step. On Linux, renaming a file within the same
filesystem is **atomic**: other programs see either the old `token.json` or
the new one, never a mix. That is why the temporary file is created in the
same directory, not in `/tmp`, which may be on a different filesystem.

The cleanup runs from a `defer` that checks the function's named return value
`err`. In Go, `defer` runs when the function returns, whatever path it takes,
so there is a single place that removes the temporary file on failure.

## Loading

```mermaid
flowchart LR
    load([Load]) --> read["ReadFile(token.json)"]
    read -->|file does not exist| noTok[/"ErrNoToken<br/>(not signed in)"/]
    read -->|other error| errRead[/"reading token: ..."/]
    read --> decode["Decode JSON"]
    decode -->|invalid| errDecode[/"decoding token ..."/]
    decode --> tok[/"Token"/]
```

A missing file is not treated as a failure but as a known state, "not signed
in", so callers can check it with `errors.Is(err, auth.ErrNoToken)` and
suggest running `syncline login`.

## Signing out

Delete the file: `rm ~/.config/syncline/token.json`.
