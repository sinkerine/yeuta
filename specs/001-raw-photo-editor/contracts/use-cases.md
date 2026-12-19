# Contract: Use Cases, HTTP Routes and MCP Tools

Each row is one use case in `internal/app`. UI (through HTTP) and agents (through MCP) reach the same function. A test fails if a use case lacks a route or tool (SC-016). Routes are under `/api/v1`. **P** is the phase.

| P | MCP tool | HTTP | Effect |
|---|----------|------|--------|
| 1 | `search_photos` | `POST /photos/search` | Filter, sort, page |
| 1 | `get_filter_values` | `POST /photos/facets` | Remaining values with counts |
| 1 | `get_photo` | `GET /photos/{id}` | Metadata, files and the computers they are on, revisions |
| 1 | `get_photo_summaries` | `POST /photos/summaries` | Lightweight grid summaries for requested photo IDs |
| 1 | `get_thumbnail` | `GET /photos/{id}/thumbnail` | Embedded preview image |
| 1 | `update_photos` | `POST /photos/update` | Rating, flag, label, tags. Takes a target |
| 1 | `set_lens_profile` | `POST /photos/lens-profile` | Override or clear. Takes a target |
| 1 | `list_tags` | `GET /tags` | Tags with counts |
| 1 | `update_tag` | `POST /tags/update` | Rename, merge or delete. `dry_run` returns the number of photos affected |
| 1 | `list_collections` | `GET /collections` | Manual and smart |
| 1 | `update_collection` | `POST /collections/update` | Create, rename, delete, add (takes a target), remove; reorder (P3) |
| 1 | `list_operations` | `GET /operations` | Recent batches and deletions |
| 1 | `undo_operation` | `POST /operations/{id}/undo` | Undo or redo |
| 1 | `create_upload` | `POST /uploads` | Returns the upload URL |
| 1 | `list_library_folders` | `GET /folders` | Roots, folders and subfolders with photo counts, watch state |
| 1 | `update_library_folder` | `POST /folders/update` | Watch, unwatch, rescan |
| 1 | `list_equipment` | `GET /equipment` | Profiles and errors |
| 1 | `reload_equipment` | `POST /equipment/reload` | Validate and reload |
| 1 | `list_jobs` | `GET /jobs` | Filter by state |
| 1 | `get_job` | `GET /jobs/{id}` | Progress, result, error. Long results are paged |
| 1 | `cancel_job` | `POST /jobs/{id}/cancel` | |
| 2 | `render_preview` | `POST /photos/{id}/render` | Image and histogram; optional unsaved params or region |
| 2 | `get_edit_history` | `GET /photos/{id}/history` | |
| 2 | `apply_edit` | `POST /photos/{id}/edit` | Partial params with `base_revision` |
| 2 | `revert_edit` | `POST /photos/{id}/revert` | New revision from an old one |
| 2 | `copy_edit` | `POST /edits/copy` | Chosen groups to many photos. Takes a target |
| 2 | `upgrade_edit` | `POST /edits/upgrade` | Current engine and calibration. Takes a target |
| 2 | `list_export_destinations` | `GET /export-destinations` | Names only, not arbitrary paths |
| 2 | `export_photos` | `POST /exports` | Starts a job. Takes a target. Options, including `metadata` and `remove`, are in [defaults.md](./defaults.md) |
| 3 | `get_stack` | `GET /stacks/{id}` | |
| 3 | `update_stack` | `POST /stacks/update` | Create, add, remove, reorder, split, unstack |
| 3 | `auto_stack` | `POST /stacks/auto` | Preview or apply. Takes a target |
| 3 | `find_similar` | `POST /photos/similar` | Groups for review. Takes a target |
| 3 | `move_photos` | `POST /photos/move` | Move chosen photos with their stacks and companion files. See [moving.md](./moving.md) |
| 3 | `move_folder` | `POST /folders/move` | Move or rename a whole folder with everything in it. See [moving.md](./moving.md) |
| 3 | `remove_photos` | `POST /photos/remove` | Files stay |
| 3 | `delete_photo_files` | `POST /photos/delete-files` | To trash, with companion files; destructive |
| 3 | `restore_photos` | `POST /photos/restore` | From removed or trash |
| 3 | `list_removed` | `GET /removed` | |
| 3 | `list_trash` | `GET /trash` | Photos, size, and which have reappeared in a watched folder |
| 3 | `empty_trash` | `POST /trash/empty` | Named photos; permanent, destructive |
| 4 | `list_looks` | `GET /looks` | Set through `apply_edit` |
| 5 | `detect_brackets` | `POST /brackets/detect` | Takes a target. Finds brackets and merges those allowed by `auto_merge`; optional settings for this run |
| 5 | `get_bracket_settings` | `GET /brackets/settings` | Saved defaults |
| 5 | `update_bracket_settings` | `POST /brackets/settings` | Change or reset saved defaults |
| 5 | `merge_hdr` | `POST /hdr-merges` | Starts a job. Stacks the result on top of its sources unless told otherwise. See [bracket-detection.md](./bracket-detection.md#stacking) |
| 6 | `create_mask` | `POST /photos/{id}/masks` | Starts a job; adjustments through `apply_edit` |
| 6 | `denoise` | `POST /photos/denoise` | Starts a job. Takes a target. Follows the rules unless told otherwise |
| 6 | `get_denoise_rules` | `GET /denoise/rules` | Current rules |
| 6 | `update_denoise_rules` | `POST /denoise/rules` | Change or reset the rules |
| 6 | `index_descriptions` | `POST /descriptions/index` | Index a target for description search, or choose folders to keep indexed |

## On a desktop computer

`yeuta-local` offers every row above at its own address, from M2.4 on, and these in addition. See [local-service.md](./local-service.md).

| P | MCP tool | HTTP | Effect |
|---|----------|------|--------|
| 2 | `get_app_state` | `GET /app/state` | Selected and open photos, current folder and filter |
| 2 | `show_in_app` | `POST /app/show` | Open one photo, or show a target in the grid |
| 2 | `list_waiting_changes` | `GET /changes` | Changes the server has not confirmed, and conflicts |
| 2 | `resolve_change` | `POST /changes/{id}/resolve` | Keep mine on top of the current state, or discard |

Phase 6 text search is a `description` field in `search_photos`.

"Takes a target" means explicit photos or a folder, as defined in [targets.md](./targets.md). A target is always required.

## Client-only routes

These deliver bytes or events. They are not use cases and need no tool.

| P | Route | Purpose |
|---|-------|---------|
| 1 | `GET /events` | SSE |
| 1 | `PUT /uploads/{token}` | Raw file body, one file per request. Also used by agents after `create_upload` |
| 2 | `GET /photos/{id}/proxy?edge=512\|1024\|2048&crop=` | Linear proxy |
| 2 | `POST /photos/{id}/tile` | 1:1 tile for given params |

## Requests and results

- Every write carries `client_name`, and may carry a `change_id` (UUID). Sending the same `change_id` again returns the first result and changes nothing. UI writes also carry `client_id` and may carry `operation_id` to continue a batch.
- On a desktop computer, a write may return `{status: "waiting", change_id}` when the server has not answered.
- MCP writes are recorded with source `mcp`.
- Batch results: `{operation_id, applied, skipped, failed, items: [{photo_id, status, reason}]}`.
- `search_photos` pages for agents (default 50, at most 500). The HTTP form can return the full ordered ID list.
- Removing, deleting and emptying the trash take explicit photos only, never a folder or filter.
- Deletion requests are `[{photo_id, revision}]`. A filter is a validation error.
- `apply_edit` merges the given fields into the current parameters. `null` resets a field to its default.

## Errors

HTTP: `{"error": {"code", "message", "details"}}`. MCP: a tool error with the same object as structured content.

| Code | HTTP | Meaning |
|------|------|---------|
| `invalid_argument` | 400 | Names the field and allowed range |
| `forbidden_origin` | 403 | Host or Origin refused |
| `not_found` | 404 | |
| `conflict` | 409 | `details.current` holds the current state and revision |
| `unavailable` | 409 | Original missing, no profile, read-only root, or the file is on another computer, which is named |
| `too_many` | 413 | Over the batch limit |
| `storage_full` | 507 | No partial file remains |

## Host and Origin

`Host` must match a configured value on every route, including `/mcp` and static files. `Origin`, when present, must match too. Requests without `Origin` are accepted.

## Events

```text
event: change
data: {"kind":"photo","ids":[12,13],"fields":["rating"],"client_id":"…"}
```

`kind` is `photo`, `edit`, `collection`, `tag`, `stack`, `job`, `folder` or `equipment`. Events are hints without state. After connecting or reconnecting, a client refetches what it shows.

## MCP

Streamable HTTP at `/mcp`, stateless. Tool schemas state units, ranges and defaults. Read tools set `readOnlyHint`. Phase 1 write tools that overwrite or remove existing values (`update_photos`, `set_lens_profile`, `update_tag`, `update_collection`, `undo_operation`, `update_library_folder`, `reload_equipment`, `cancel_job`) set `destructiveHint`; `create_upload` is additive and sets `destructiveHint` to `false`. Phase 3 `delete_photo_files` and `empty_trash` also set `destructiveHint`. Preview images are JPEG, at most 2048 px on the long edge (default 1024).
