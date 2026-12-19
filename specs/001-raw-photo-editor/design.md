# Architecture: Yeuta RAW Photo Library and Editor

**Spec**: [spec.md](./spec.md) | **Status**: Input to `/speckit.plan`. Where it differs from [research.md](./research.md), [data-model.md](./data-model.md) or [contracts/](./contracts/), those files apply. The full tool list is in [contracts/use-cases.md](./contracts/use-cases.md).

mygo facts were checked against [egoist/mygo](https://github.com/egoist/mygo) at `803ebee` (2026-12-18).

## 1. Changes from the original design

| Original | Now | Reason |
|----------|-----|--------|
| Local SQLite through the mygo plugin | PostgreSQL, owned by a server | Several clients share one catalog |
| Single desktop app | `yeutad` server with web and desktop clients | Browsers cannot open PostgreSQL connections or read server files |
| UI only | UI and MCP over one service layer | External agents are first-class clients |
| One hard-coded body and lens set | Equipment profiles; one reference set is tested | Other equipment can be added by configuration |
| LibRaw, ONNX etc. in mygo native modules | Helper worker process on the server | Decoding now runs on the server, which is not a mygo app |
| Goroutine-rendered viewport, `wgpu` later | GPU shaders through mygo's `ui/shader` from the first Develop release | Parallel on web and desktop; see section 6 |
| `ui.SplitView`, `ui.Chart` | `ui.Split`, package `ui/chart` | Actual mygo names |

## 2. Topology

```text
 Desktop (mygo native) ─┐
 Web (same UI, wasm) ───┼─ HTTP + SSE ─┐
                        │              ▼
 External agent ────────┴─ MCP ───► yeutad (Go, no cgo) ───► PostgreSQL
                                       │      │
                                       │      └──► originals, trash, cache, exports
                                       └─ stdio/files ─► yeuta-worker (Go + cgo/C++)
                                                         decode, HDR merge, ONNX, encoders
```

- `yeutad` is the only process that connects to PostgreSQL. Validation and conflict checks live in one place.
- `yeutad` also serves the web build, so web needs no separate service or CORS setup.
- Desktop computers run `yeuta-local`, which the desktop app and local agents talk to. It keeps a SQLite buffer, not a second catalog. See [contracts/local-service.md](./contracts/local-service.md).

## 3. Code layout

```text
cmd/yeutad/          server entry point
cmd/yeuta/           mygo client, for desktop and js/wasm
cmd/yeuta-worker/    isolated worker entry point (Go + cgo)
internal/app/        use cases: the only entry point for HTTP and MCP handlers
internal/catalog/    PostgreSQL queries and migrations
internal/equipment/  camera and lens profile loading, validation and matching
internal/ingest/     watching, hashing, EXIF, embedded preview extraction
internal/httpapi/    HTTP and SSE handlers
internal/mcpserver/  MCP tools
internal/jobs/       queue and worker supervision
internal/worker/     cgo/C++ bindings for LibRaw, libjpeg-turbo, libultrahdr, ONNX Runtime
develop/             EditParams, reference tone engine, histogram, shader source: no I/O
client/              API client used by the UI
ui/                  mygo views
```

Boundaries:

- Only `ui/` and `cmd/yeuta/` import mygo. This contains changes in mygo's beta API.
- `develop/` compiles for the server, desktop and `js/wasm`, so all three share the same parameters and constants. It holds the shader source as text and does not import mygo; `ui/` compiles and draws it.
- No cgo in `cmd/yeutad` or `cmd/yeuta`. Only `cmd/yeuta-worker` uses cgo and imports `internal/worker/`.

## 4. Data

### PostgreSQL

| Table | Main contents |
|-------|---------------|
| `photos` | content hash (unique), capture metadata columns, remaining EXIF as `jsonb`, rating, flag, color label, perceptual hash, `revision`, `stack_id`, `stack_position`, `state` (active, removed, trashed) |
| `stacks` | `revision`, source, time |
| `photo_files` | photo, library root, relative path, trash path, size, mtime, available |
| `operations` | type, source, time, affected photos, earlier values and written revisions as `jsonb`, undone |
| `photo_sources` | derived photo, source photo, order (HDR) |
| `tags`, `photo_tags` | tags |
| `collections`, `collection_photos` | manual groups with a position per photo; smart collections store a filter as `jsonb` |
| `edits` | photo, current `EditParams` as `jsonb`, `revision` |
| `edit_history` | photo, revision, params, source (`web`, `desktop`, `mcp`), client-reported name, time; append-only |
| `jobs` | type, input, state, progress, lease, result, error |
| `calibrations` | kind, version, checksum, file reference |

- A photo's stack is a column on `photos`, so it can belong to only one. Position 0 is the cover, and `(stack_id, stack_position)` is unique, checked at commit so reordering works.
- Removing a photo sets its state to `removed` and takes it out of its stack. Ingest skips content hashes in that state, so watched folders do not bring it back.
- Deleting files sets the state to `trashed`. See "Removal and trash" below.
- Filtered fields are typed, indexed columns, not `jsonb`. File name and tag search use `pg_trgm`.
- Phase 6 embeddings use `pgvector`. Do not require the extension earlier.
- Image bytes stay on disk in a content-addressed cache. It can be rebuilt and does not need backup. PostgreSQL and originals do.

### EditParams

Versioned JSON, with `schema_version`, `engine_version` and calibration references. Unknown fields are rejected on write. A change that alters rendering gets a new `engine_version`; the old one stays available for existing edits (FR-011).

Parameters are split into groups: white balance, tone, detail, geometry, and in Phase 4 color, curve, look and lens. Copying edits replaces whole groups on the target's current revision, writing one history row per photo.

### Writes and concurrency

- Saving an edit requires `base_revision`. The update and its history row commit in one transaction. A mismatch returns a conflict with the current state (HTTP 409, or an MCP tool error).
- Revert writes a new revision containing old params. History is never rewritten.
- Stack changes lock and check the `revision` of every stack involved, in one transaction. Stacking after an HDR merge locks the current stacks without checking a caller's revision. Stacks left with fewer than two photos are deleted in that transaction.
- Ratings, flags, labels and tags are independent single-field operations where the last write wins.
- Batch requests carry photo IDs, are split into bounded transactions and return a result for each photo.
- Batches are recorded in `operations` and return an operation ID, so UI and agents undo the same way. Each client undoes its own operations. Undo skips photos whose revision has changed since.
- Each write issues `NOTIFY` in its transaction. `yeutad` forwards the photo ID and revision to clients over SSE. Events are hints: a reconnecting client refetches what it shows, so no event replay log is needed.

### Removal and trash

- Each library root has a `.yeuta-trash` directory, so deleting is a rename on the same filesystem and never a copy. Ingest ignores it.
- The order is: record the intent, rename the files, then update the photo. On startup, `yeutad` finishes or rolls back interrupted deletions.
- Before renaming, the file's size and modification time must match the catalog. If they differ, the photo is skipped.
- Restoring renames files back. If the original path is taken, the restored file gets a distinct name.
- Emptying the trash deletes the files, catalog rows and cached images. Only the `operations` record remains.
- The trash is never emptied automatically, so it uses disk space until someone empties it. The UI shows its size.
- A library root can be configured read-only. File deletion is then refused there; removal from the catalog still works.

### Filters

One filter type, defined in `internal/catalog`, serves the filter bar, smart collections and `search_photos`. It is stored as versioned JSON and compiled to parameterized SQL. A query returns the full ordered list of photo IDs, and clients load details for visible cells only. This also makes range selection and select-all work on rows that are not loaded.

### Equipment profiles

Profiles are files in a server configuration directory, one per camera or lens. `yeutad` validates them at startup and on an explicit reload.

| Camera profile | Lens profile |
|----------------|--------------|
| ID, version, enabled | ID, version, enabled |
| EXIF make and model to match | EXIF lens ID or name to match, optional camera |
| RAW file extensions | Correction source: Lensfun entry, file metadata or data file |
| Color profile, looks (optional) | Distortion, vignetting and CA data (optional) |
| Noise profile and gain-switch ISOs (optional) | |

- The repository ships profiles for the reference camera and lenses, listed in research.md R14. Tests use public and generated files only (FR-077).
- Camera-specific values stay in profiles or come from the decoder. Code must not branch on a camera model.
- Black level, white level and the Bayer pattern come from the decoder, not from profiles.
- A camera without its own color profile uses the decoder's color matrix.
- Edits store the profile IDs and versions used. Referenced versions are kept in `calibrations`, so changing a file does not change existing edits (FR-011).
- Ingest reads embedded previews in Go for ARW. Other formats use the worker, which is slower.

## 5. RAW decoding and caching

- The worker decodes ARW through LibRaw. Its camera list must include the reference camera.
- Ingest reads only EXIF and the embedded JPEG, in Go.
- Opening a photo creates a linear proxy with a 2048 px long edge. Intermediate math is float32. The proxy is stored and sent as 16-bit integers with a square-root encoding, split into high and low bytes for the shader: about 17 MB uncompressed at 2048 x 1365, or 4 MB at 1024 px.
- The client shows the embedded preview first, then proxies of 512, 1024 and 2048 px, stopping at the size the window needs.
- For 1:1 view the server renders tiles from a cached full-resolution decode. Clients never download the full-resolution linear image.
- Cache keys include content hash, decoder version, calibration version and size.

Phase 4 assets for the reference set: a dual-illuminant profile (`dcamprof` and a ColorChecker), the built-in looks, and lens data from Lensfun or the ARW's MakerNotes.

## 6. Rendering

Scene-referred linear pipeline, in fixed order:

`noise reduction → white balance → exposure (rgb × 2^EV) → highlights/shadows/whites/blacks/contrast → color controls (Phase 4) → filmic or AgX curve → tone curve and look (Phase 4) → geometry → sharpening → sRGB encoding`

`develop/` has the reference implementation in Go. The shader is a second implementation of the same math, and tests compare the two (SC-006).

| Where | Renderer | Parallelism |
|-------|----------|-------------|
| Desktop viewport | `ui/shader` on Vulkan (Linux) | GPU |
| Web viewport | Same shader on WebGL 2 | GPU |
| 1:1 tiles, agent previews, export | `develop/` on the server | Goroutines over rows |
| Client without a GPU | `develop/` at reduced size | Goroutines on desktop, none on web |

Geometry and detail in the viewport:

- The shader applies crop and rotation by mapping output positions back to the proxy. It must read the four neighboring pixels, join high and low bytes, then blend. Letting the GPU blend the two bitmaps separately loses precision.
- A tight crop leaves few proxy pixels, so the client then requests a proxy of the cropped area.
- Sharpening and noise reduction run only in `develop/` on the server, which serves the 1:1 view. The fit view omits them, because their effect is not visible reliably at reduced size and they need extra passes through 8-bit canvases.
- The histogram uses the cropped area.

The proxy is uploaded once as two 8-bit bitmaps, high and low bytes. A slider change only sets shader uniforms, so nothing is re-uploaded. The edit is saved on release.

mygo shaders cannot return a histogram, so the client computes it in Go from a small copy of the proxy: 256 px while dragging, 512 px on release. It runs less often than the viewport and never delays it.

### Alternatives for parallel rendering

| Option | Result |
|--------|--------|
| **mygo `ui/shader`** | **Chosen.** One shader for every client; fast and accurate in the spike below |
| Goroutines in the browser | Not possible: Go's `js/wasm` target has one thread, and the [thread proposal](https://github.com/golang/go/issues/56305) is closed |
| WebGPU compute | Could also compute the histogram, but is not on by default in stable Firefox on Linux and is limited in Chrome there |
| Server-rendered frames | Adds network latency and encoding to every slider step |
| TypeScript web frontend with its own WebGL | Works, but means a second UI |

### Spike results (2026-12-18)

Synthetic 2048 x 1365 proxy; exposure, tone and filmic math; one desktop computer with an NVIDIA GPU, headless Chromium 157 on Linux. The Go code was not optimized.

| Renderer | Time per frame |
|----------|----------------|
| Shader, Chromium on OpenGL | 2.6 ms average over 300 frames |
| Shader, Chromium on Vulkan | 18.2 ms average; cause not investigated |
| Go native, 24 / 8 / 1 goroutines | 31 / 60 / 416 ms |
| Go wasm, one thread | 828 ms |
| Go wasm, 512 px render with histogram | about 50 ms |

The shader matched the Go output to within 1 of 255 levels in every pixel; 89% were identical.

Not covered: the native desktop build, Firefox, Safari, integrated GPUs, real ARW data, and input-to-display latency. The original 5-15 ms goroutine estimate was not met.

mygo constraints:

- **`native.Texture` cannot do what the original design assumed.** It is documented for Swift modules on macOS and for Direct3D 11 shared BGRA8 textures on Windows. Linux and browsers have no documented path, and BGRA8 carries no 10-bit or HDR output.
- **`ui/shader`** reads at most four images per pass, each 8 bits per channel. The proxy takes two. The third holds the tone curve and look LUTs together; the fourth holds up to four masks, one per channel. Canvases between passes are also 8-bit, so keep the tone pipeline in one pass.
- **HDR viewport (FR-031)** has no confirmed mygo path. It needs its own spike and possibly upstream work. It blocks nothing else.

## 7. Clients

One mygo native UI codebase, built for desktop and for browsers (`mygo build -platform web`).

- **Library**: `ui.Sidebar`, virtualized `ui.GridView` with `DecodeBitmapScaled` and `ReleasePixels`, `ui.Rating`, `ui.Shortcut`. Stacks collapse into one grid cell with a count badge. Auto-stack previews groups before saving. The filter bar sits above the grid, and collections and tags in the sidebar are drop targets.
- **Develop**: `ui.Split` with a central `ui.Image` and an inspector holding a `ui/chart` histogram and `ui.Slider`s bound to signals.

### Selection and drag and drop

| Need | mygo |
|------|------|
| Click, toggle, range, arrow keys, select all | `GridView.SelectMany` |
| Reorder in collections and stacks | `GridView.Reorder` |
| Drop on collections, tags, stacks and photos | `Element.DragFrom` on cells, `OnDrop`, `OnDragOver` and `OnDropOperation` on targets |
| Dropped files | `OnFileDrop`, on desktop and web |
| Box selection | Not in `GridView`; build it as an overlay that scrolls at the edges |
| Dragging the selection out of the grid | `List` has `DragRows`; `GridView` does not, so cells supply the selected IDs themselves |

- `Reorder` and cell-level dragging may compete for the same gesture. Test this first. If they conflict, handle reordering through the cell drag too.
- The dragged value is the list of photo IDs, not image data.
- Photos can be dragged only within one Yeuta window. Dragging them out to other applications is not planned.

Browser limits in mygo today:

- No file dialogs. Web upload uses drag and drop; desktop has both.
- Screen readers cannot see the content. This is accepted for a single-owner tool; a TypeScript frontend would be the fix, at the cost of a second UI.

## 8. MCP server

Served by `yeutad` at `/mcp` over Streamable HTTP, using the official Go SDK. Handlers call `internal/app`, the same as the HTTP API.

| Tool | Access | Purpose |
|------|--------|---------|
| `search_photos` | read | Filters and paging shared with the UI |
| `get_photo` | read | Metadata, current edit and revision |
| `render_preview` | read | Image and histogram, optionally with unsaved params |
| `get_edit_history` | read | Past revisions and their sources |
| `get_stack` | read | Members in order, and revision |
| `list_collections` | read | Manual and smart collections |
| `get_job` | read | Progress, result or error |
| `update_photos` | edit | Rating, flag, color label and tags, in bounded batches |
| `update_collection` | edit | Create a collection; add, remove or reorder photos |
| `update_stack` | edit | Create, add, remove, reorder, split or unstack, with `base_revision` |
| `auto_stack` | edit | Group by capture-time gap; can return a preview without saving |
| `apply_edit` | edit | Partial params with `base_revision` |
| `copy_edit` | edit | Copy chosen parameter groups to other photos |
| `revert_edit` | edit | Restore an earlier revision |
| `undo_operation` | edit | Undo or redo a batch by operation ID |
| `remove_photos` | edit | Remove from the catalog; files stay |
| `delete_photo_files` | delete | Move files to the trash |
| `restore_photos` | edit | Restore removed or trashed photos |
| `list_trash` | read | Trashed photos and total size |
| `empty_trash` | delete | Permanently delete the named photos from the trash |
| `create_upload` | edit | Return a `yeutad` URL for uploading RAW files |
| `list_library_folders` | read | Roots, watched folders and their state |
| `update_library_folder` | edit | Watch, unwatch or rescan a folder inside a configured root |
| `list_equipment` | read | Camera and lens profiles, and validation errors |
| `reload_equipment` | edit | Reload profile files |
| `export_photos` | job | Start a job and return its ID |
| `cancel_job` | job | Cancel a job |

- Later phases add tools with their features (FR-020), such as `merge_hdr`, `create_mask` and `denoise`.
- `search_photos` can return individual photos or collapsed stacks. Results include stack ID, position and size. Writes use explicit photo IDs, so an agent never changes hidden members by accident.
- Every UI action calls a use case in `internal/app`, and every use case has a tool. A test fails when a use case has none (SC-016).
- `remove_photos`, `delete_photo_files` and `empty_trash` are separate tools, so an agent cannot delete files through a wrong parameter. The two delete tools are marked destructive in their MCP annotations, which lets the agent's client ask its user first. Yeuta itself does not ask.
- Deletion takes photo IDs with their revisions, in bounded batches. It accepts no filters.
- Parameter schemas state units, ranges and defaults, because the agent has no other documentation (SC-008).
- Previews are size-limited JPEGs returned as image content.
- The Access column only describes each tool's effect. Every agent can use every tool.
- Exports go to configured destinations. Tools accept no arbitrary file paths.
- MCP revision `2026-07-28` removed protocol sessions, so tools must not depend on session state. Check during planning which revisions the owner's agent supports and whether one endpoint can serve both old and new clients.

## 9. Security

- No credentials, accounts or scopes. Network isolation is the access control: anything that can reach `yeutad` can read, change and permanently delete the whole library. The trash is the only safeguard, and it can be emptied the same way. Snapshots or backups outside Yeuta's reach are needed to recover from that.
- Validate `Host` and `Origin` against configured values on every endpoint, including `/mcp`. Network isolation does not stop a website open in the owner's browser from sending requests to `yeutad`. Requests without `Origin`, as from desktop and most agents, are accepted.
- Listen on loopback by default. The owner sets the private network address explicitly.
- The source recorded in history is self-reported and is not proof of identity.
- `yeutad` needs write access to library roots for uploads and deletion. Only the trash and move code in `internal/app` may rename or delete originals. The worker gets read-only access to the files for its job.

## 10. Jobs

- The queue is the `jobs` table, claimed with `FOR UPDATE SKIP LOCKED` and a lease, so interrupted jobs are retried. No separate message broker.
- The worker is a separate process: a decoder or model crash fails one job, not the server.
- Interactive decodes run ahead of exports and AI jobs.
- Outputs are written to a temporary file and renamed on success.
- An export records the edit revision when it is requested.

Phase 5: align, deghost and merge in 32-bit linear float; stack the merged DNG on top of its sources; export ISO 21496-1 gain maps through `libultrahdr`.

Phase 6: pre-demosaic 4-channel Bayer denoise (NAFNet or Restormer) tuned with a measured noise profile on both sides of the camera's gain switch; masks from SAM 2, BiRefNet and face parsing; CLIP or SigLIP embeddings. All run on ONNX Runtime. Check model and weight licenses before choosing.

## 11. Build order

Phases and their requirements are defined in [spec.md](./spec.md#phases). Each phase adds its use cases, HTTP endpoints, MCP tools and UI together.

**Before Phase 1: spikes**

- Grid: box selection, reordering and dragging out of one `GridView`, on desktop and web. Dragging ships in Phase 3, but the result decides how the grid is built.
- Viewport: the shader on native desktop, Firefox, Safari and an integrated GPU; the wasm histogram at 256 px.
- Decoding: public files from the reference camera in each tested compression mode.

**Phase 1: Library**

1. Catalog schema, equipment profiles, ingest, upload, HTTP API and events.
2. Filters, sorting, collections, and `operations` with undo.
3. MCP server with the tools for steps 1 and 2, and the parity test.
4. Library UI: grid, filter bar, multi-select, culling keys.

**Phase 2: Develop and export**

1. Worker, proxy decoding, `develop/` and the shader viewport.
2. Edits, history and conflicts, then light controls, histogram and crop.
3. Server-rendered 1:1 view, sharpening, noise reduction and copying edits.
4. Jobs and JPEG export.

**Phase 3: Organize and clean up**

1. Stacks and auto-stacking.
2. Drag and drop, and custom order.
3. Catalog removal, trash, file deletion and restore.
4. Similar photos, from perceptual hashes of the embedded previews.

**Phase 4: Color**: camera profile, lens correction, looks, color controls, tone curve.

**Phase 5: HDR and formats**: merge, gain maps, AVIF, JPEG XL, then the HDR viewport spike. If mygo offers no path, the viewport is dropped from the phase and the rest ships.

**Phase 6: AI**: masks with local adjustments, denoise, semantic search.

The database gets columns and tables in the phase that first uses them. `yeutad` has no code that moves or deletes originals until Phase 3, so library roots can stay mounted read-only until then, apart from the upload root.

## 12. Verification

- `develop/`: reference images, plus Go and shader comparison for SC-006.
- `internal/catalog`: tests against real PostgreSQL, including concurrent saves and concurrent stack changes.
- Filters: each field alone and combined, with the same cases run through HTTP and MCP.
- UI: selection, drag and undo flows through mygo's `ui.Tester`, plus a manual check in real browsers.
- `internal/equipment`: matching, invalid profiles, and a synthetic camera and lens profile added by configuration only (SC-012).
- HTTP and MCP: the same conflict and validation cases run against both, plus rejected foreign `Origin` and `Host` values.
- MCP: an end-to-end run with a standard client and no UI.
- Worker: public ARW files from the reference camera, plus generated, truncated and unsupported files. Never the owner's files (FR-077).
- Originals: checksums before and after the suite, including delete and restore.
- Trash: interruption at each step, name clashes, changed files, missing files, read-only roots, and paths or symlinks leading outside the library. Tests use temporary libraries only.
- MCP parity: every use case in `internal/app` has a tool and a test.
