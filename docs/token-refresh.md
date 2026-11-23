# Token refresh

An access token lasts about an hour. Signing in every hour would be
unbearable, so Syncline uses the **refresh token** to get new access tokens
silently. Two pieces do this:

- `Client.RefreshToken` ([`refresh.go`](../internal/auth/refresh.go)): one
  request to Microsoft that trades a refresh token for a new token.
- `TokenSource` ([`source.go`](../internal/auth/source.go)): decides *when*
  to refresh, and saves the result. Everything that needs to call Microsoft
  Graph will ask it for a token.

## Where it fits

```mermaid
flowchart LR
    caller["Graph client<br/>(next step)"] -->|"AccessToken(ctx)"| source["auth.TokenSource"]
    source -->|"Load / Save"| store["auth.FileStore<br/>token.json"]
    source -->|"RefreshToken(ctx, rt)"| client["auth.Client"]
    client -->|"POST /token<br/>grant_type=refresh_token"| ms[("Microsoft identity<br/>platform")]
```

Callers never deal with expiry: they ask for a token and get one that works.

## What `AccessToken` does

```mermaid
flowchart TD
    start(["AccessToken(ctx)"]) --> lock["Lock the mutex"]
    lock --> cached{"Token already<br/>in memory?"}
    cached -->|no| load["store.Load()"]
    load -->|ErrNoToken| errNo[/"ErrNoToken<br/>(never signed in)"/]
    load --> keep["Keep it in memory"]
    keep --> valid
    cached -->|yes| valid{"now + 2 min<br/>before ExpiresAt?"}
    valid -->|yes| ret[/"cached access token"/]
    valid -->|no| refresh["client.RefreshToken(ctx, refresh token)"]
    refresh -->|invalid_grant| errSign[/"ErrSignInRequired<br/>(run login again)"/]
    refresh -->|other error| errOther[/"refreshing token: ..."/]
    refresh --> save["store.Save(new token)"]
    save -->|error| errSave[/"error, new token not used"/]
    save --> update["Replace the token in memory"]
    update --> retNew[/"new access token"/]
```

Details worth noticing:

- **Two-minute margin.** A token that expires in 30 seconds is refreshed now,
  so it cannot run out in the middle of a slow upload.
- **Saved before it is used.** Microsoft may *rotate* the refresh token,
  sending a new one and eventually invalidating the old one. If Syncline used
  the new token but crashed before saving it, the next run would only have
  the old refresh token. Saving first avoids that.
- **Failures change nothing.** If the refresh fails, neither the file nor the
  in-memory token is touched.
- **The refresh token is kept if none comes back.** The OAuth specification
  lets the server omit it; in that case the old one is still valid.

## Many callers at once

The sync engine will make many Graph requests in parallel, from several
goroutines. Without coordination, an expired token would trigger one refresh
per goroutine. The mutex (`sync.Mutex`) lets only one goroutine in at a time:

```mermaid
sequenceDiagram
    participant G1 as goroutine 1
    participant G2 as goroutine 2
    participant S as TokenSource
    participant MS as Microsoft

    G1->>S: AccessToken()
    Note over S: G1 takes the lock
    G2->>S: AccessToken()
    Note over G2,S: G2 waits for the lock
    S->>MS: refresh (token expired)
    MS-->>S: new token
    Note over S: save, update memory, unlock
    S-->>G1: new access token
    Note over S: G2 takes the lock
    Note over S: token is valid now, no refresh
    S-->>G2: same new access token
```

`TestTokenSourceRefreshesOnlyOnce` checks this with 10 goroutines and a
server that counts requests: exactly one refresh happens. Running the tests
with `go test -race` also detects any unsynchronized access to the token.

## Errors

| Error | Meaning | What the user should do |
| --- | --- | --- |
| `auth.ErrNoToken` | No `token.json`: never signed in, or signed out | Run `syncline login` |
| `auth.ErrSignInRequired` | Microsoft rejected the refresh token (`invalid_grant`): it expired, was revoked, or the password changed | Run `syncline login` again |
| anything else | Network or server problem | Try again later |

`ErrSignInRequired` is created with `fmt.Errorf("%w: %w", ErrSignInRequired, err)`.
Using `%w` twice wraps **both** errors, so `errors.Is(err, ErrSignInRequired)`
works for deciding what to do, and `errors.As(err, &oauthErr)` still gives
access to Microsoft's description for diagnostics.
