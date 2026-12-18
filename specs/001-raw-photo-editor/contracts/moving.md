# Contract: Moving Files

Phase 3. Two actions move originals and update the catalog with them. Both are available in the UI and through MCP, and follow how Lightroom handles files, except for stacks ([research R16](../research.md#r16-moving-between-folders)).

| Action | Use | In the UI |
|--------|-----|-----------|
| `move_folder` | The usual way: move or rename a whole folder | Drag a folder onto another, or "Move folder" and "Rename folder" in its menu |
| `move_photos` | Move chosen photos | Drag photos onto a folder, or "Move to folder" |

Both accept `dry_run`, which returns the number of photos and files, total size, whether a copy between filesystems is needed, and anything that would be skipped or block the move.

## move_folder

```json
{
  "source": {"root": "photos", "path": "inbox/2026-12-Trip"},
  "destination": {"root": "photos", "path": "2026"},
  "name": "2026-12-Trip"
}
```

- The folder itself moves into `destination`, so this example gives `2026/2026-12-Trip`. `name` is optional and defaults to the current name. The same parent with a new name renames the folder.
- Everything in it moves: subfolders, originals, companion files and files Yeuta does not catalog. Symlinks move as links and are never followed.
- All or nothing. If anything prevents the move, the folder stays where it was.
- Refused if a folder or file with that name exists at the destination, if the destination is inside the source, if the source is a library root, or if either root is read-only. Folders are never merged.
- Paths in the catalog follow: active, removed, trashed and missing photos, watched folders, folders chosen for background work, and saved filters.
- On one filesystem this is a single rename. Between filesystems, the folder is copied under a temporary name, every file is checked by SHA-256, the source is compared again for changes, the copy is renamed into place, and the catalog is updated. Only then are the copied source files deleted. A file that changed or appeared during the copy is copied again before the switch. One that appears later is left in the source and reported.

## move_photos

```json
{
  "target": {"photo_ids": [12, 13]},
  "destination": {"root": "photos", "path": "2026-12-Trip", "create": false},
  "include_stacks": true,
  "on_conflict": "rename"
}
```

- `target` follows [targets.md](./targets.md). A folder target needs a filter; without one, the request is refused and points to `move_folder`.
- **Stacks**: moving any member moves the whole stack, whether it is collapsed or expanded. The count shown before dropping includes it. With `include_stacks` off, or "Only selected photos" in the UI, just the chosen photos move and stay in their stack.
- **Companion files** move with their original, and are renamed with it if its name changes. They are files in the same folder with the same base name and the extension `xmp`, `jpg`, `jpeg`, `hif`, `heic` or `wav`, plus names like `DSC0001.ARW.xmp`. If two originals share a companion and only one moves, it stays and is reported.
- A photo with files in several folders needs `from`, the folder to move from. The UI sends the folder being viewed. Without it, the photo is skipped as `ambiguous`. Stack members use their own folder when they have only one file.
- A missing destination folder is an error unless `create` is true. The trash directory is refused.
- Nothing is overwritten. `on_conflict` is `rename`, which gives the original and its companions one distinct name, or `skip`.
- Skipped and reported: files already in the destination, files whose identical copy is cataloged there, missing files, and files whose size or modification time differs from the catalog.

## Both actions

- Source and destination must be on the same computer. Between computers, the owner copies files with ordinary file tools, and Yeuta recognizes them ([local-service.md](./local-service.md)).
- On a desktop computer, `yeuta-local` moves the files and the server updates the catalog. While disconnected, moves, renames and deletions of files are refused.
- File contents and modification times are kept. Nothing about a photo changes except its folder, path and file name.
- Moving does not count as importing, and the destination does not need to be watched.
- The order is: record the intent with both paths, move or copy, update the catalog and emit the change in one transaction, then delete copied sources. `move_photos` does this for each original with its companions, `move_folder` for the whole folder. The watcher ignores paths with an open intent.
- At startup, `yeutad` finishes or rolls back open intents, so every file is complete in exactly one place and the catalog matches.
- A running export or decode keeps reading the file it opened, and later reads look up the new path.
- Moves between filesystems run as a job with progress and can be cancelled. Cancelling `move_photos` keeps what has already moved and reports it. Cancelling `move_folder` before the switch removes the copy.
- One request is one operation. Undo moves everything back under the same rules, including files added to a moved folder since. Photos that moved again, or paths that are taken, are listed instead. Folders created by `create` stay.
- A full disk stops the move with `storage_full` and leaves no partial file.

## Deleting and restoring

Companion files also go to the trash with their original and come back with it. Deletion never extends to the rest of a stack: it covers only the photos named. The confirmation shows the number of companion files.
