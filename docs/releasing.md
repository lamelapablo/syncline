# Releasing a version

Pushing a version tag makes GitHub build, test and publish that version. Nothing is
built by hand, so every release comes from a commit that anyone can see.

```mermaid
flowchart LR
    tag["git push origin v0.1.0"] --> notes["Notes:<br/>is it in CHANGELOG.md?"]
    notes --> checks["Checks:<br/>tests, Dolphin plugin,<br/>build and install the package"]
    checks -- "the package, as tested" --> publish["Publish:<br/>GitHub release"]
    checks -- "something fails" --> stop["Nothing is published"]
```

The steps are in `.github/workflows/release.yml`. It runs the same checks as every
push (`checks.yml`), and publishes the package that those checks built and installed.

## Choosing the number

Versions are `vMAJOR.MINOR.PATCH`, from [semantic versioning](https://semver.org/):

| Change | Example |
| --- | --- |
| Only fixes | `v0.1.0` → `v0.1.1` |
| Something new | `v0.1.1` → `v0.2.0` |
| Something that worked stops working the same way | `v1.4.0` → `v2.0.0` |

While it starts with `0`, users know that anything may still change. A version to try
first, such as `v0.2.0-rc1`, is published as a pre-release.

## Steps

1. In [`CHANGELOG.md`](../CHANGELOG.md), written for users, rename the `## Unreleased`
   section to `## v0.2.0`. Merge that in a pull request.
2. Optional: rehearse it. This leaves a draft release that only maintainers see.
   Delete the draft afterwards.

   ```console
   $ gh workflow run release.yml -f version=v0.2.0
   $ gh release delete v0.2.0
   ```

3. Tag that commit and push the tag:

   ```console
   $ git switch main && git pull
   $ git tag -a v0.2.0 -m "v0.2.0"
   $ git push origin v0.2.0
   ```

4. Once it is published, update the [AUR](https://aur.archlinux.org), where Shelly,
   `paru` and `yay` find it. Its recipe, `syncline-bin`, installs the package of the
   release. `prepare.sh` writes the files into a clone of the AUR's repository:

   ```console
   $ git clone ssh://aur@aur.archlinux.org/syncline-bin.git ../syncline-bin
   $ packaging/aur/prepare.sh v0.2.0 ../syncline-bin
   $ cd ../syncline-bin
   $ git add PKGBUILD .SRCINFO syncline.install
   $ git commit -m "Update to 0.2.0"
   $ git push origin HEAD:master
   ```

If it fails, nothing was published. Run it again if the cause was passing. Otherwise fix
the problem and use the next number, such as `v0.2.1`: a rule of the repository does not
let anyone move or delete version tags, because someone may have installed that version.
