# Security

## Reporting a vulnerability

Please do not open a public issue. Use *Report a vulnerability* in the
[Security tab](https://github.com/lamelapablo/syncline/security) of the repository, which
only the maintainers can read. Say which version it is and how to reproduce it, without
sending tokens or private files.

This is a volunteer project, so answers may take some days. Only the latest version gets
fixes.

## What is sensitive

- `~/.config/syncline/token.json` gives access to your OneDrive. Only your user can read
  it, but it is not encrypted.
- `~/.local/state/syncline/state.db` has the names of your files and the addresses of
  uploads under way, which work without a token.
- Syncline talks only to Microsoft, over HTTPS. The project receives no data from you.

To withdraw the access: delete `token.json`, and remove Syncline from the applications of
your [Microsoft account](https://account.live.com/consent/Manage).
