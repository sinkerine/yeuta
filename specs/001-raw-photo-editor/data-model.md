# Data Model: Yeuta RAW Photo Library and Editor

**Plan**: [plan.md](./plan.md) | **Reasons**: [research.md](./research.md)

PostgreSQL 18. IDs are `bigint` identities. Desktop computers reserve blocks of photo and operation IDs from the same sequences. Times are `timestamptz`. A table or column is added by the phase shown, not earlier.

## Photos and files

### photos (Phase 1)

| Field | Notes |
|-------|-------|
| `id` | |
| `quick_key` | 32 bytes, indexed, not unique |
| `content_hash` | 32 bytes, unique, null until computed |
| `state` | `active`, `removed` (P3), `trashed` (P3) |
| `revision` | Raised by every change to the photo, including its edit, tags and stack. Used for deletion checks |
| `rating` | 0 to 5 |
| `flag` | `none`, `pick`, `reject` |
| `color_label` | `none`, `red`, `yellow`, `green`, `blue`, `purple` |
| `captured_at`, `captured_local` | Instant if the offset is known, and camera-local time. Filters and sorting use local time |
| `camera_make`, `camera_model`, `lens_name`, `lens_id` | |
| `iso`, `aperture`, `shutter_seconds`, `focal_mm`, `orientation`, `width`, `height` | Typed and indexed where filtered |
| `exif` | Remaining metadata, `jsonb` |
| `camera_profile_id`, `lens_profile_id`, `lens_profile_override` | Override wins |
| `develop_status`, `error` | `ready`, `no_profile`, `unsupported_raw`, `corrupt`; reason text |
| `imported_at`, `edited_at` | |
| `stack_id`, `stack_position` | P3. Both null or both set; unique together, deferred to commit |
| `perceptual_hash` | P3 |
| `embedding` | P6, `pgvector` |

### photo_files (Phase 1)

`id`, `photo_id`, `root_id`, `rel_path`, `file_name`, `size`, `mtime`, `available`, `last_seen_at`; `trash_path`, `reappeared_at` (P3). Unique on `(root_id, rel_path)`. A photo is missing when none of its files is available. A file on a desktop computer counts as available until that computer reports it gone, even while it is switched off.

### computers, applied_changes (Phase 1)

- Computer: `id` (UUID), `name`, `kind` (`server`, `desktop`), `version`, `last_seen_at`. Phase 1 has only the server; desktop computers register from M2.4.
- Applied change: `change_id` (UUID, key), `computer_id`, `result`, `created_at`. Written in the same transaction as the change, so sending it again returns the first result. Deleted once the sender confirms it has the result.

### library_roots, watched_folders (Phase 1)

- Root: `id`, `computer_id`, `name` (unique across computers), `path`, `read_only`, `is_upload_target`. Defined in the configuration of the computer that has it and mirrored here. Clients and agents cannot add roots.
- Watched folder: `root_id`, `rel_path`, `enabled`, `last_scan_at`, `last_error`.

### photo_sources (Phase 5)

`photo_id`, `source_photo_id`, `position`. Deleting a source keeps the derived photo.

### hdr_merges (Phase 5)

`id`, `source_key` (SHA-256 of the sorted source content hashes), `result_photo_id`, `operation_id`, `automatic`, `created_at`. `result_photo_id` is not a foreign key, so the record outlives a permanently deleted result. Automatic merging skips any `source_key` already recorded. A user or agent may still merge the same photos again on request.

**Merged files**: a linear DNG with 16-bit floating-point samples, written to `yeuta-hdr/<year>/` in the upload root with a temporary name, then renamed. It becomes an ordinary photo with its own `photo_files` row and content hash, and is removed, trashed and restored like any other. It uses the camera and lens profiles of its sources. A photo with a `photo_sources` entry skips the RAW extension and Bayer checks, so Develop is enabled for it.

### derived_assets (Phase 6)

`id`, `photo_id`, `kind` (`mask`, `denoise`), `model`, `model_version`, `params`, `checksum`, `path`, `created_at`. Immutable: changing a mask or denoise setting creates a new asset. Edits refer to assets by ID, so history and revert keep working. An asset is kept while any current or past edit refers to it, and is deleted with its photo when the trash is emptied.

Files are stored in `data_dir`, not the cache, because hand-edited masks cannot be rebuilt. Back it up with the database.

### denoise_rules (Phase 6)

One row: `version`, `automatic`, `rules` (ordered), shared by all clients. Each change raises `version`. Format: [contracts/denoise.md](./contracts/denoise.md).

### bracket_settings (Phase 5)

One row of saved defaults, shared by all clients. Fields and ranges: [contracts/bracket-detection.md](./contracts/bracket-detection.md).

### Local buffer (SQLite on each desktop computer, M2.4)

Not a catalog. Everything except `changes` and `file_intents` can be deleted and loaded again.

- **changes**: `seq`, `change_id`, `use_case`, `payload`, `base_revision`, `state` (`waiting`, `conflict`, `rejected`), `attempts`, `created_at`. Removed when the server confirms.
- **cached rows**: photos, edits, collections and the last result lists shown, with the server revision.
- **file_intents**: open file operations on this computer, as in [contracts/moving.md](./contracts/moving.md).
- **assets**: where cached thumbnails, proxies and calibration files are.

## Organization

- **tags**, **photo_tags** (P1): tag names are unique without regard to case.
- **collections** (P1): `name`, `kind` (`manual`, `smart`), `filter` (smart only), `revision`.
- **collection_photos** (P1): `collection_id`, `photo_id`, `position`. Custom ordering is exposed in P3.
- **stacks** (P3): `id`, `revision`, `source`, `created_at`. Position 0 is the cover. A stack with fewer than two members is deleted in the same transaction. Collapsed state is stored by the client.

## Editing (Phase 2)

- **edits**: `photo_id` (key), `revision`, `params`, `updated_at`. No row means revision 0 and default parameters.
- **edit_history**: `photo_id`, `revision` (key together), `params`, `source`, `client_name`, `reason` (`edit`, `paste`, `revert`, `undo`, `upgrade`), `created_at`. Append-only, and includes the current revision.
- **calibrations**: `kind`, `profile_id`, `version`, `checksum`, `data_ref`. Immutable while any edit refers to it.

Parameter format: [contracts/edit-params.md](./contracts/edit-params.md).

## Operations (Phase 1)

- **operations**: `id`, `type`, `source` (`web`, `desktop`, `mcp`, `system`), `client_id`, `client_name`, `state`, `created_at`.
- **operation_items**: `operation_id`, `photo_id`, `before`, `after`, `result`, `reason`. `before` and `after` hold only touched fields. `photo_id` is not a foreign key, so the record survives permanent deletion; file paths are copied in for move and deletion types. Clients undo their own operations, and any client may undo a `system` operation. Undoing an automatic merge removes the merged photo from the catalog, keeps its file, and restores the earlier `stack_id` and `stack_position` values, recreating a dissolved stack if needed. Stacks changed since are left alone.

## Jobs (Phase 1 for scans, Phase 2 for rendering)

`id`, `type`, `priority`, `input`, `state`, `progress`, `attempts`, `lease_until`, `cancel_requested`, `result`, `error`, times. Export input stores each photo's edit revision and parameters at request time.

## State transitions

```text
photo:      active ──remove──► removed ──restore──► active
            active ──delete files──► trashed ──restore──► active
            trashed ──empty trash──► (row deleted, operation kept)

operation:  applied ◄──redo── undone        empty_trash: applied, never undone
            applied ──undo──► undone
            moves and deletions: intent ──► applied | rolled_back

job:        queued ──► running ──► succeeded | failed | cancelled
            running ──lease expired──► queued (up to 3 attempts, then failed)
```

A removed photo must be restored before its files can be deleted.

When a trashed photo's content reappears in a watched folder, ingest sets `reappeared_at` and creates no photo. Restoring on request then uses the reappeared file, and the copy in the trash stays until the trash is emptied.

## Rules

| Rule | Enforced by |
|------|-------------|
| Saving an edit needs the current `base_revision`; update and history row commit together | Row lock and compare, FR-014 |
| Stack changes need the revision of every stack involved | Locks in ID order |
| An HDR merge stacks its result in the transaction that adds the merged photo. It locks the current stacks and needs no revision from the caller | [contracts/bracket-detection.md](./contracts/bracket-detection.md#stacking), FR-024 |
| Ratings, flags, labels and tags: last write wins | Field-level update |
| Undo applies only where touched fields still equal `after` | [research R8](./research.md#r8-undo) |
| Deletion needs each photo's current `revision`, size and mtime | Use case in `internal/app`, FR-019 |
| A waiting change is applied once, and in order for each computer | `applied_changes`, FR-069 |
| File work runs only on the computer that has the file | Root's `computer_id`, FR-068, FR-072 |
| Every write emits a change event in its transaction | `NOTIFY` |
| A folder move changes the paths of every file row below it, including removed, trashed and missing photos, and of `watched_folders`, `auto_run_folders`, folders kept indexed and folder sources in saved filters, in one transaction | [contracts/moving.md](./contracts/moving.md), FR-065 |
| Companion files are found on disk by base name when needed and are not cataloged. Their old and new paths are kept in the operation item | FR-066 |
| A move changes `root_id`, `rel_path` and `file_name` in `photo_files` and raises the photo's `revision`, in one transaction with its operation item. Nothing else about the photo changes | [contracts/moving.md](./contracts/moving.md), FR-064 |
| Work covers only the request's [target](./contracts/targets.md), fixed when the request is accepted | `internal/app/target.go`, FR-061 |
| Batches: at most 1,000 explicit photos per request, 200 per transaction, one result per photo | `internal/app` |

The batch limit bounds writes. The UI splits larger selections into several requests that share one operation ID, so undo is a single step.

## Indexes

B-tree on each filtered or sorted column, partial on `state = 'active'`, with `id` as tie-breaker. `pg_trgm` GIN on file name, folder, tag, camera and lens text. Phase 1 measures SC-002 on 100,000 generated rows before adding more.
