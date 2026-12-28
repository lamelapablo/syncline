# Contributing to Syncline

Thank you for helping! Everything in the repository is in English.

## Reporting a bug

Open an issue; the form asks for what is needed. Reports are public, so remove names
of private files. Never attach `token.json` or `state.db`: they give access to your
OneDrive. Security problems go through [`SECURITY.md`](SECURITY.md) instead.

## Changing the code

For anything large, open an issue first, so that nobody works in vain.

1. Set up your machine as the [README](README.md#development) explains. The
   [documentation](docs/README.md) describes how the code works, with diagrams.
2. Make a branch. Write a failing test, then the code that makes it pass. Tests never
   use the real OneDrive or the network.
3. Run the [checks](README.md#before-every-commit), and `make -C dolphin test` if you
   changed the plugin.
4. Use [Conventional Commits](https://www.conventionalcommits.org/), such as
   `fix(cache): keep files that are open`, also for the title of the pull request: it
   becomes one commit with that title.
5. If users will notice the change, add it to `## Unreleased` in
   [`CHANGELOG.md`](CHANGELOG.md).
6. Open a pull request that says what changes for the user and how you tested it. It can
   be merged once the checks pass.

Changes that delete, overwrite or rename files need special care: a mistake there
loses somebody's data.

## License

Contributions are under the license of the project, GPL-3.0-or-later. You keep the
copyright of what you write.
