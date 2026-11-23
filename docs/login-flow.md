# Sign-in flow (`syncline login`)

Syncline uses the **OAuth 2.0 device authorization grant**, better known as
the *device code flow* ([RFC 8628](https://www.rfc-editor.org/rfc/rfc8628)).
It suits command-line apps: the user signs in on any browser, even on a phone,
and the app never sees the password.

## The whole conversation

```mermaid
sequenceDiagram
    autonumber
    actor You
    participant CLI as cli.App<br/>(login.go)
    participant Auth as auth.Client<br/>(devicecode.go, token.go)
    participant MS as Microsoft identity<br/>platform
    participant Browser
    participant Store as auth.FileStore<br/>(store.go)

    You->>CLI: syncline login
    CLI->>Auth: RequestDeviceCode(ctx)
    Auth->>MS: POST /devicecode<br/>client_id, scope
    MS-->>Auth: device_code, user_code,<br/>verification_uri, interval, expires_in
    Auth-->>CLI: DeviceCode
    CLI->>You: "open URL and enter the code ABCD-1234"

    CLI->>Auth: PollToken(ctx, DeviceCode)
    par You sign in
        You->>Browser: open URL, enter code
        Browser->>MS: sign in and accept permissions
    and Syncline waits
        loop every interval seconds
            Auth->>MS: POST /token<br/>grant_type=device_code, device_code
            MS-->>Auth: error: authorization_pending
        end
    end
    Auth->>MS: POST /token
    MS-->>Auth: access_token, refresh_token, expires_in
    Auth-->>CLI: Token

    CLI->>Store: Save(Token)
    Store-->>CLI: ok
    CLI->>You: "Signed in."
```

Two codes are involved, and they are easy to mix up:

| Code | Who sees it | What it is for |
| --- | --- | --- |
| `user_code` (e.g. `ABCD-1234`) | You | Short, typed in the browser to say "this sign-in is for that app" |
| `device_code` | Only Syncline | Long and secret, sent when polling to ask "has the user finished?" |

## Inside `PollToken`

[`token.go`](../internal/auth/token.go) loops until something ends the flow.
Every possible exit:

```mermaid
flowchart TD
    start([PollToken]) --> expired{"Device code<br/>past ExpiresAt?"}
    expired -->|yes| errExpired[/"ErrDeviceCodeExpired"/]
    expired -->|no| wait["wait(interval)"]
    wait -->|ctx canceled<br/>Ctrl+C| errCtx[/"context.Canceled"/]
    wait --> post["POST /token"]
    post -->|200 OK| ok[/"Token"/]
    post -->|network error| errNet[/"polling for token: ..."/]
    post -->|OAuth error| code{"error code"}
    code -->|authorization_pending| expired
    code -->|slow_down| slower["interval += 5s"] --> expired
    code -->|authorization_declined| errDeclined[/"ErrAuthorizationDeclined"/]
    code -->|expired_token| errExpired
    code -->|anything else| errOAuth[/"*OAuthError"/]
```

Some details worth noticing:

- **`slow_down` is permanent.** The RFC says the new, longer interval applies
  to every later poll, not just the next one.
- **Expiry is checked locally too.** If the code expires, Syncline stops
  without asking the server again.
- **Ctrl+C is instant.** `main` creates a `context` that is canceled on
  `SIGINT`/`SIGTERM`. The wait uses `select` on both a timer and
  `ctx.Done()`, so it returns as soon as either fires, and the HTTP request
  also receives the context.

## How errors reach you

```mermaid
flowchart LR
    err["error from<br/>a.login(ctx)"] --> canceled{"ctx.Err() != nil?"}
    canceled -->|yes| c["login: canceled"]
    canceled -->|no| e["login: &lt;error message&gt;"]
    c --> exit1(["exit code 1"])
    e --> exit1
```

The `ctx.Err()` check exists because an interrupted HTTP request produces a
long, unhelpful message (`Post "https://...": context canceled`).

Error values used along the way:

| Error | Where | How to test for it |
| --- | --- | --- |
| `*auth.OAuthError` | Any OAuth error response | `errors.As(err, &oauthErr)` |
| `auth.ErrAuthorizationDeclined` | You clicked "cancel" in the browser | `errors.Is(err, auth.ErrAuthorizationDeclined)` |
| `auth.ErrDeviceCodeExpired` | You took too long (about 15 minutes) | `errors.Is(err, auth.ErrDeviceCodeExpired)` |
