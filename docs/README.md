# Syncline documentation

These documents explain how the code works, with diagrams. Read them in this
order:

1. [Architecture](architecture.md): the packages, what each one does, and how
   they depend on each other.
2. [Sign-in flow](login-flow.md): what happens, step by step, when you run
   `syncline login`.
3. [Token storage](token-storage.md): where tokens live, how they are
   protected, and why they are written atomically.
4. [Token refresh](token-refresh.md): how expired access tokens are renewed
   without signing in again.
5. [Microsoft Graph client](graph-client.md): how `whoami` and `ls` call
   Microsoft Graph, paging, path escaping, and how errors reach the user.
6. [Files on demand](files-on-demand.md): **the next design**, a FUSE
   filesystem that downloads files only when they are opened.
7. [Pull](pull.md): the superseded full-download design. Still worth reading for the
   worker pool and the replay-safe use of the delta link.
8. [Sync state](state.md): the SQLite database that remembers the drive
   between syncs, and how paths are rebuilt from parent IDs.
9. [Trash](trash.md): how deleted items are moved to the desktop trash
   instead of being deleted.
10. [Testing](testing.md): how the code is tested without a network, a real
   clock or a real terminal.

## Viewing the diagrams

The diagrams are written in [Mermaid](https://mermaid.js.org/). GitHub renders
them automatically. In VS Code, install the **Markdown Preview Mermaid
Support** extension (`bierner.markdown-mermaid`) and open the preview with
`Ctrl+Shift+V`.
