# Syncline documentation

These documents explain how the code works, with diagrams. Read them in this
order:

Start with **[Status](status.md)**: where the project stands, what was
verified, known limitations and the next steps.

1. [Architecture](architecture.md): the packages, what each one does, and how
   they depend on each other.
2. [Sign-in flow](login-flow.md): what happens, step by step, when you run
   `syncline login`.
3. [Token storage](token-storage.md): where tokens live, how they are
   protected, and why they are written atomically.
4. [Token refresh](token-refresh.md): how expired access tokens are renewed
   without signing in again.
5. [Microsoft Graph client](graph-client.md): how Syncline calls Microsoft
   Graph: listing, paging, path escaping, delta, downloads, and errors.
6. [Files on demand](files-on-demand.md): `syncline mount`, the FUSE
   filesystem that shows the whole drive and downloads files only when they
   are opened.
7. [Sync state](state.md): the SQLite database that holds the drive's
   metadata, and how paths are rebuilt from parent IDs.
8. [Testing](testing.md): how the code is tested without a network, a real
   clock or a real terminal.
9. [Releasing](releasing.md): how a version tag becomes a package to download.

## Viewing the diagrams

The diagrams are written in [Mermaid](https://mermaid.js.org/). GitHub renders
them automatically. In VS Code, install the **Markdown Preview Mermaid
Support** extension (`bierner.markdown-mermaid`) and open the preview with
`Ctrl+Shift+V`.
