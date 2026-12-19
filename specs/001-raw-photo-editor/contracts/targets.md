# Contract: Targets

How a request names the photos it works on. UI and agents use the same type.

```json
{"photo_ids": [12, 13]}
```

```json
{
  "folder": {"root": "photos", "path": "2026-10-Trip", "recursive": false},
  "filter": {"version": 1, "flag": ["pick"]},
  "max_photos": 1000
}
```

## Rules

- Exactly one of `photo_ids` and `folder` is required. A missing or empty target is an error and never means the whole library. `list_library_folders` returns `"."` for the root, and both `""` and `"."` are accepted.
- `folder` uses the root's name and a path inside it, as returned by `list_library_folders`. Paths outside a root, unknown folders and wildcards are refused.
- `recursive` is off by default, so subfolders are included only on request.
- `filter` is optional, narrows the folder and follows [filter.md](./filter.md) without its `source` field.
- A folder matches active photos that have a file in it, including every member of a stack.
- The set of photos is fixed when the request is accepted. Photos added to the folder later are not included.
- If a folder holds more than `max_photos`, the request fails with `too_many` and the actual count, and nothing is changed. The limit can be raised to 10,000.
- A folder request runs as a job when it covers more than 1,000 photos. It is one operation, so one undo reverses it.

## Response

- Up to 1,000 photos, the request returns the usual batch result directly. Actions that always start a job, such as exports, return a job.
- Above that, it returns `{job_id, operation_id, count}` at once. `get_job` reports progress and, when finished, the counts with the skipped and failed photos and their reasons. Items are paged, 500 at a time.

## Preview

Every request that takes a target accepts `dry_run`. It returns the number of photos, their IDs in pages and the first 20 file names, and changes nothing. The UI shows the number before running a folder action.

## Folders and file actions

`move_photos` accepts a folder only together with a filter, such as the picks in a folder. To move everything in a folder, use `move_folder`.

`remove_photos`, `delete_photo_files` and `empty_trash` take explicit photos only. `merge_hdr`, `apply_edit` and `create_mask` work on specific photos by nature.
