# Trash

When a file or folder is deleted in OneDrive, Syncline does not delete the
local copy outright. It moves it to the desktop trash, so it can be restored
from Dolphin like anything else you delete. The `trash` package
([`trash.go`](../internal/trash/trash.go)) implements the
[freedesktop.org Trash specification](https://specifications.freedesktop.org/trash-spec/latest/)
that KDE, GNOME and most Linux desktops share.

## Layout

```
~/.local/share/Trash/
├── files/
│   ├── report.pdf            the trashed file itself
│   └── report.2.pdf          a second "report.pdf", trashed later
└── info/
    ├── report.pdf.trashinfo  where it came from and when
    └── report.2.pdf.trashinfo
```

Each `.trashinfo` file is what lets the desktop offer "Restore":

```ini
[Trash Info]
Path=/home/paul/OneDrive/Work/report.pdf
DeletionDate=2026-11-23T19:40:05
```

`Path` is URL-escaped (a space becomes `%20`), as the specification requires.

## Moving an item to the trash

1. Check the item exists. If it does not, return the not-exist error and
   touch nothing.
2. **Reserve a name** by creating `info/<name>.trashinfo` with `O_EXCL`,
   which fails if the file already exists. If `report.pdf` is taken, try
   `report.2.pdf`, `report.3.pdf` and so on. `O_EXCL` makes the reservation
   atomic, so two programs trashing a `report.pdf` at the same moment cannot
   both get the same name.
3. Write the original path and the deletion date into it.
4. Rename the item into `files/<name>`.

If step 3 or 4 fails, the `.trashinfo` file is removed again, so the trash
never lists an entry without its file.

Renaming only works within one filesystem. `~/OneDrive` and
`~/.local/share/Trash` are both under the home directory, so this holds in
the normal setup.
