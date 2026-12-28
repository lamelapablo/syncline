# Changelog

What changes in each version, for those who use Syncline. The release takes its notes
from here: see [docs/releasing.md](docs/releasing.md).

## Unreleased

- A file opened by several programs at once is no longer downloaded twice now and then.
- Every download and upload is checked, and repeated if the file arrived damaged.
- The log no longer shows the address of a file whose download failed.

## v0.1.0

The first version. **It is beta software and changes your real OneDrive**: deleting a
file in `~/OneDrive` deletes it there too. Keep a backup of what matters.

- Your whole OneDrive in `~/OneDrive`. A file is downloaded when you open it.
- Create, edit, move, rename and delete files and folders, also large ones. If a file
  changed on both sides, both versions are kept.
- `syncline status` shows the progress of uploads and downloads.
- Free up space, or always keep files on this computer, from the terminal or Dolphin's
  menu, and limit the space that downloaded files take up.
- Icons in Dolphin show where the content of each file is.
- Runs in the background from login.

Tried with a personal Microsoft account on CachyOS. Work and school accounts are not
tested yet, and their administrator may have to approve Syncline first.

To install it on Arch-based distributions, download the package below and run:

```console
$ sudo pacman -U syncline-0.1.0-1-x86_64.pkg.tar.zst
$ syncline login
$ syncline service install
```
