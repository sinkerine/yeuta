# Tasks: Yeuta RAW Photo Library and Editor

**Input**: Design documents from `specs/001-raw-photo-editor/`

**Prerequisites**: [plan.md](./plan.md), [spec.md](./spec.md), [research.md](./research.md), [data-model.md](./data-model.md), [contracts/](./contracts/), [quickstart.md](./quickstart.md)

**Tests**: Required by constitution principle IV. In a task that names a test, write the test first and record its failure before implementing.

**Organization**: By the milestones in plan.md, because the spec delivers several stories across more than one phase. The `[USn]` label ties each task to its story.

## Format: `[ID] [P?] [Story] Description (criteria)`

- **`[P]`**: the task's step has several lanes, which run at the same time in separate worktrees. See Parallel Work.
- **Execution tables**: steps run in order, lanes within a step run together, and `→` is the order within a lane. They take precedence over the order of task numbers.
- **Role**: tasks without a role belong to the executor. **Verifier** and **Reviewer** tasks use separate agents on frozen source. **Owner** tasks need the human.
- **Criteria**: `S1.2` is Story 1, acceptance scenario 2. `E01` to `E25` are the spec's edge cases in order.
- A milestone starts only after the previous one is verified and its entry gate in plan.md is met. The one exception is spikes S2 and S3 (T007, T008), described under Dependencies.
- Use cases marked "Takes a target" in `contracts/use-cases.md` use `internal/app/target.go`, and their tests and parity cases include a folder target with an untouched sibling folder.
- "Implement" includes the HTTP route and MCP tool for each new use case from M1.3 on, so the parity test stays green.

## M0: Setup and Spikes

**Goal**: A reproducible toolchain, and answers to the three risky questions.

**Independent test**: `just check` passes on the empty project; each spike has a recorded result.

**Execution**:

| Step | Lane A | Lane B |
|------|--------|--------|
| 1 | T001 → T002 → T003 → T004 → T005 |  |
| 2 | T006 | T008 |
| 3 | T007 |  |
| 4 | T009 |  |
| 5 | T010 |  |

T006 and T008 write to scratch only. Their findings, and any timing that T008 measures, are recorded when they join, with nothing else running. T007 measures timing, so it runs alone.

- [ ] T001 Create `flake.nix` with a dev shell for Go 1.27, a C/C++ toolchain (for cgo shims in `yeuta-worker`), PostgreSQL 18, Chromium, Firefox, `exiftool`, `just` and the mygo Linux libraries (GTK 4, WebKitGTK)
- [ ] T002 Create `go.mod` with mygo pinned to the `803ebee` pseudo-version and the versions in plan.md, the directory layout from plan.md, and `.gitignore`
- [ ] T003 Create the `yeuta-worker` skeleton: `cmd/yeuta-worker/main.go` and `internal/worker/`
- [ ] T004 Create `justfile` with the commands in quickstart.md. `check` includes cgo-free builds for `cmd/yeutad` and `cmd/yeuta` (desktop and `js/wasm`), a cgo build for `cmd/yeuta-worker`, and `tests/boundaries_test.go`, which fails if anything outside `ui/` and `cmd/yeuta/` imports mygo, if `develop/` performs I/O, or if `cmd/yeutad` or `cmd/yeuta` imports `internal/worker`
- [ ] T005 Create root `AGENTS.md` with scratch paths, checks and the approved `yeuta-fullstack` declaration copied exactly from plan.md
- [ ] T006 [P] Spike S1 in scratch: box selection, `Reorder`, cell `DragFrom`, and the capture-phase web drop with 5 GB of files, on Linux desktop, Chromium and Firefox. Record results in `specs/001-raw-photo-editor/research.md`
- [ ] T007 Spike S2 in scratch: shader frame time, input-to-display time and the 256 px histogram on native Linux, Chromium and Firefox. Record results in `specs/001-raw-photo-editor/research.md`
- [ ] T008 [P] Spike S3 in scratch: decode real lossless L and uncompressed ARW files with LibRaw. Record support, timing and embedded preview sizes in `specs/001-raw-photo-editor/research.md`
- [ ] T009 **Verifier**: Run `just check` from a clean checkout and confirm each spike record against its evidence
- [ ] T010 **Owner**: Decide how to proceed on any spike that failed, before the milestone that depends on it

## M1.1: Catalog and Ingest (Stories 1, 3)

**Goal**: Photos added to a folder or uploaded appear in one catalog.

**Independent test**: Add 1,000 files, including duplicates, a truncated file and one still being copied, then restart the server.

**Execution**:

| Step | Lane A | Lane B | Lane C |
|------|--------|--------|--------|
| 1 | T011 | T014 → T013 | T015 → T012 |
| 2 | T016 | T017 → T018 | T020 → T021 |
| 3 | T019 | T022 | T023 |
| 4 | T024 → T025 → T026 |  |  |
| 5 | T027 |  |  |

Using the queue for scans and hashing (T020) is connected when T019 joins.

- [ ] T011 [P] Write tests in `internal/storage/storage_test.go` for root confinement, symlinks leaving a root, atomic writes and a full disk, then implement `internal/storage/` (E15, E18, FR-019)
- [ ] T012 [P] Write tests in `cmd/yeutad/config_test.go` for `contracts/configuration.md` (unknown keys, overlapping paths, exactly one upload target), then implement `cmd/yeutad/config.go`
- [ ] T013 [P] Write migration and constraint tests in `internal/catalog/schema_test.go`, then add `internal/catalog/migrations/` for the Phase 1 tables in data-model.md: `rating` 0 to 5; `flag` `none`, `pick`, `reject`; `color_label` `none`, `red`, `yellow`, `green`, `blue`, `purple`; `content_hash` unique and null until computed; `(root_id, rel_path)` unique (FR-001)
- [ ] T014 [P] Create `tests/testdb/testdb.go`, which starts a temporary PostgreSQL 18 in scratch, and `tests/fixtures/`, which generates synthetic ARW-like files and a 100,000-photo catalog
- [ ] T015 [P] Define shared request, result, filter and error types in `api/` from `contracts/use-cases.md` and `contracts/filter.md`. Define defaults once in `api/defaults.go` from `contracts/defaults.md`, adding each phase's values with its features, tested in `api/defaults_test.go` (FR-059)
- [ ] T016 [P] [US1] Write tests in `internal/equipment/equipment_test.go` for matching, ambiguity, invalid files, last valid version and re-matching, including a synthetic camera and lens added only through files. Implement `internal/equipment/` and add the camera profile and the lens profiles named in the reference configuration in `equipment/` (FR-035, FR-036, SC-012, E04, E05)
- [ ] T017 [P] [US1] Write tests in `internal/ingest/arw_test.go` for EXIF, embedded previews, missing previews, and corrupt and truncated files, then implement `internal/ingest/arw.go` and thumbnails in `internal/ingest/thumbnail.go` (FR-003, E03, E13)
- [ ] T018 [P] [US1] Write tests in `internal/ingest/identity_test.go` for `quick_key` and `content_hash`: duplicates at two paths, the same file uploaded twice, two identical files arriving together, and moved files. Implement `internal/ingest/identity.go` (FR-006, E02)
- [ ] T019 [P] [US1] Write tests in `internal/ingest/watch_test.go` for partial copies, missed events, rescans, unmounted roots and relinking, then implement `internal/ingest/watch.go` (S1.1, S1.2, FR-002, E01)
- [ ] T020 [P] [US1] Write tests in `internal/jobs/queue_test.go` for leases, retries up to 3 attempts, cancellation and restart, then implement `internal/jobs/queue.go` and use it for scans and hashing (FR-021)
- [ ] T021 [P] [US3] Write tests in `internal/httpapi/security_test.go` for foreign, missing and allowed `Host` and `Origin` on API, event, upload, `/mcp` and static routes, then implement `internal/httpapi/security.go` and `internal/httpapi/server.go` (FR-015)
- [ ] T022 [P] [US3] Write tests in `internal/httpapi/events_test.go` for delivery to two clients, reconnecting, and batches larger than one `NOTIFY` payload, then implement `internal/catalog/notify.go` and `internal/httpapi/events.go` (FR-013)
- [ ] T023 [P] [US1] Write tests in `internal/app/upload_test.go` for streaming, cancelled, duplicate and disk-full uploads, then implement `internal/app/upload.go` and `internal/httpapi/upload.go` (S1.3, FR-002, E15)
- [ ] T024 [US1] Implement folder, equipment, job and photo reads in `internal/app/` with routes in `internal/httpapi/`, tested in `internal/app/library_test.go`
- [ ] T025 Add the original-checksum guard in `tests/originals/originals.go` and use it in every integration and E2E suite (FR-004, SC-007)
- [ ] T026 Create the benchmark harness in `tests/bench/bench.go`, which records hardware, percentiles and pass or fail against a target, and the SC-001 benchmark in `tests/bench/ingest_test.go`. Connect both to `just bench` (SC-001)
- [ ] T027 **Verifier**: Run the M1.1 checks and measure SC-001 with `just bench` (SC-001)

## M1.2: Find and Organize (Stories 1, 6, 7)

**Goal**: Filters, tags, collections and undoable batches, through the API.

**Independent test**: Run the filter cases and consecutive undos against a known catalog.

**Execution**:

| Step | Lane A | Lane B |
|------|--------|--------|
| 1 | T028 → T029 | T030 |
| 2 | T031 → T032 → T033 → T034 → T035 |  |
| 3 | T036 |  |

- [ ] T028 [P] [US6] Write table tests in `internal/catalog/filter_test.go` for every field in `contracts/filter.md` alone and combined, ranges, text and filter values, then implement `internal/catalog/filter.go` (S6.1, S6.2, S6.3, FR-039, FR-040, FR-041, FR-042)
- [ ] T029 [P] [US6] Write tests in `internal/catalog/sort_test.go` for each Phase 1 sort in both directions with ties, then implement `internal/catalog/sort.go` (FR-043)
- [ ] T030 [P] [US7] Write tests in `internal/app/operations_test.go` for consecutive undo, redo, one operation spanning several requests, and photos changed elsewhere, then implement `internal/app/operations.go` (S7.8, FR-048)
- [ ] T031 [US7] Write tests in `internal/app/target_test.go` for every rule in `contracts/targets.md`: a missing target, one folder beside a similarly named one, subfolders on and off, a narrowing filter, the direct and job responses, photos with copies in two folders, photos added after the request, the photo limit, and `dry_run` changing nothing. Implement `internal/app/target.go` (S4.9, S7.9, FR-061, FR-062)
- [ ] T032 [US1] Write tests in `internal/app/photos_test.go` for rating, flag, label and tag updates, partial failures and the 1,000-photo limit, then implement `internal/app/photos.go` (S1.4, FR-005, E08, E17)
- [ ] T033 [US6] Write tests in `internal/app/collections_test.go` for manual and smart collections that stay current, and for the affected count before renaming, merging or deleting a tag, then implement `internal/app/collections.go` and `internal/app/tags.go` (S6.5, FR-005)
- [ ] T034 [US6] Add the routes for this milestone in `internal/httpapi/`, with conflict and validation tests in `internal/httpapi/organize_test.go`
- [ ] T035 Write benchmarks in `tests/bench/catalog_test.go` for filter changes on 100,000 photos and for rating and tagging 1,000 photos (SC-002, SC-013)
- [ ] T036 **Verifier**: Run the M1.2 checks and measure SC-002 and the server part of SC-013 with `just bench` (SC-002)

## M1.3: Agent Access (Story 4)

**Goal**: An external agent can do everything Phase 1 offers.

**Independent test**: A standard MCP client finds, tags and undoes with no UI open.

**Execution**:

| Step | Lane A |
|------|--------|
| 1 | T037 → T038 → T039 → T040 |
| 2 | T041 |

T038 is written first in its failing state, and T039 makes it pass, so the step is committed once at the end.

- [ ] T037 [US4] Write tests in `internal/mcpserver/server_test.go` with clients on `2026-07-28` and `2025-11-25`, then implement the stateless `/mcp` endpoint in `internal/mcpserver/server.go` (FR-016)
- [ ] T038 [US4] Write `tests/parity/parity_test.go`: every use case in `internal/app` has a route, a tool and a test case that runs through both. It must fail for a deliberately unmapped use case (S4.8, FR-017, FR-018, FR-020, SC-016)
- [ ] T039 [US4] Implement the Phase 1 tools from `contracts/use-cases.md` in `internal/mcpserver/`, with units, ranges and defaults in every schema, checked against `api/defaults.go`, and compare search results with HTTP in `tests/parity/search_test.go` (S4.1, FR-042, FR-059)
- [ ] T040 [US4] Write tests in `internal/mcpserver/limits_test.go` for batch limits, per-photo results, paths outside the library, and processing one folder through each tool that takes a target while its siblings stay unchanged (S4.9, FR-061, FR-062, E17, E18)
- [ ] T041 **Verifier**: Run the M1.3 checks

## M1.4: Library UI (Stories 1, 3, 6, 7)

**Goal**: Cull a shoot on web or desktop.

**Independent test**: Phase 1 scenarios in quickstart.md on both clients.

**Execution**:

| Step | Lane A | Lane B |
|------|--------|--------|
| 1 | T042 → T043 |  |
| 2 | T044 → T045 | T047 → T050 |
| 3 | T046 | T048 → T049 |
| 4 | T051 → T052 |  |
| 5 | T053 |  |
| 6 | T054 |  |

- [ ] T042 [US3] Write tests in `client/client_test.go` for errors, event reconnecting and refetching, then implement `client/` (S3.1, S3.4)
- [ ] T043 [US1] Create the client shell in `cmd/yeuta/main.go` and `ui/app.go`, and serve the web build from `internal/httpapi/static.go` (FR-012)
- [ ] T044 [P] [US1] Write `ui.Tester` tests in `ui/library/grid_test.go`, then implement the virtualized grid and thumbnail cache in `ui/library/grid.go` (S1.1, FR-003)
- [ ] T045 [P] [US7] Write tests in `ui/library/selection_test.go` for click, toggle, range, Shift with arrows, box, select all, invert, clear, off-screen photos, the active photo, and photos leaving the filter, then implement `ui/library/selection.go` using the S1 result (S7.1, S7.2, FR-044, E06)
- [ ] T046 [P] [US1] Write tests in `ui/library/culling_test.go` for keyboard rating, flags and labels, immediate display, rollback on failure, and the grid not jumping after an edit, then implement `ui/library/culling.go` (S1.4, FR-005, E07)
- [ ] T047 [P] [US6] Write tests in `ui/library/filterbar_test.go` for combining, turning off and on, clearing, counts and saving as a smart collection, then implement `ui/library/filterbar.go` (S6.1, S6.3, S6.4, S6.5)
- [ ] T048 [P] [US7] Write tests in `ui/library/batch_test.go` for batch actions, folder actions with and without subfolders, the affected count, failures listed, undo and redo, then implement `ui/library/batch.go` and `ui/library/sidebar.go` (S7.3, S7.8, S7.9, FR-045, FR-062, E08)
- [ ] T049 [P] [US7] Write tests in `ui/library/upload_test.go` for drops on the grid and on a manual collection, then implement `ui/library/upload.go`, the desktop path in `cmd/yeuta/drop_desktop.go` and the web listener in `cmd/yeuta/drop_js.go` (S7.7, FR-046)
- [ ] T050 [P] [US1] Implement views for folders, equipment errors, missing calibration, choosing or clearing a lens profile override, jobs and photo details in `ui/library/details.go`, tested in `ui/library/details_test.go` (FR-036, FR-037)
- [ ] T051 Write benchmarks in `tests/bench/library_test.go` for a change reaching other clients, batch actions from the UI, and selecting all of 100,000 photos (SC-005, SC-013, SC-015)
- [ ] T052 [US1] Write the Phase 1 E2E journey in `tests/e2e/library_test.go`: desktop build, web and MCP client, including a server restart and a 5 GB web drop (S1.1, S1.3, S3.1, S7.7, FR-012)
- [ ] T053 **Verifier**: Run the Phase 1 E2E journey through `agent-job`, the quickstart scenarios, and measure SC-005, SC-013 and SC-015 (SC-005, SC-013, SC-015, SC-007, SC-016)
- [ ] T054 **Reviewer**: Review the complete Phase 1 diff

## M2.1: Decode and Render (Stories 2, 3)

**Goal**: Open a photo and see it drawn by the GPU.

**Independent test**: Compare Go and shader output, then open uncached photos on each client.

**Execution**:

| Step | Lane A | Lane B |
|------|--------|--------|
| 1 | T055 → T056 | T057 → T058 |
| 2 | T059 | T060 |
| 3 | T061 → T062 |  |
| 4 | T063 |  |

- [ ] T055 [P] Write tests in `internal/jobs/worker_test.go` for the framing, version mismatch, cancel, deadline and crash cases in `contracts/worker-protocol.md`, then implement `internal/jobs/worker.go` and `internal/worker/protocol.go` (FR-021)
- [ ] T056 [P] [US2] Write tests in `internal/worker/decode_test.go` with real samples, truncated files and files without full Bayer data, then implement `internal/worker/decode.go` and the LibRaw shim in `internal/worker/shim/` (E03, E04)
- [ ] T057 [P] [US2] Write tests in `develop/params_test.go` for every Phase 2 range and default in `contracts/edit-params.md`, unknown fields and merging, then implement `develop/params.go` (FR-007, FR-009)
- [ ] T058 [P] [US2] Create reference images in `tests/render/reference/` and tests in `develop/engine_test.go`, then implement the pipeline for light controls and geometry in `develop/engine.go` and `develop/tone.go` (FR-007, FR-011, FR-037)
- [ ] T059 [P] [US2] Write tests in `internal/app/proxy_test.go` for the proxy format, cache keys and cache eviction, then implement `internal/app/proxy.go` (SC-004)
- [ ] T060 [P] [US3] Write `tests/render/compare_test.go`, which compares the shader on native and browser GPUs with the Go engine, then implement `develop/shader.go` and `ui/develop/viewport.go` (S3.3, SC-006)
- [ ] T061 [US2] Implement opening a photo in `ui/develop/view.go` (embedded preview, then 1024 px, then 2048 px), disabled Develop with its reason, and reduced-size CPU rendering without a GPU, tested in `ui/develop/view_test.go` (E04, FR-008)
- [ ] T062 Write benchmarks in `tests/bench/develop_test.go` for input-to-display time on desktop and browsers, and for opening uncached photos (SC-003, SC-004)
- [ ] T063 **Verifier**: Run the M2.1 checks and measure SC-003 and SC-004 on desktop, Chromium and Firefox (SC-003, SC-004, SC-006)

## M2.2: Edit (Stories 2, 3, 4)

**Goal**: Adjust, crop, undo and copy edits without losing any.

**Independent test**: Two clients and an agent save to the same photo at once.

**Execution**:

| Step | Lane A | Lane B |
|------|--------|--------|
| 1 | T064 → T065 → T066 | T067 → T068 |
| 2 | T069 → T070 | T071 |
| 3 | T072 |  |
| 4 | T073 |  |

T067 and T068 use the request types and a fake client. The join runs them against the real server.

- [ ] T064 [P] [US2] Add `edits`, `edit_history` and `calibrations` in `internal/catalog/migrations/`. Write tests in `internal/app/edits_test.go` for stale and concurrent saves, revert, and source and time in history, then implement `internal/app/edits.go` (S2.3, S3.2, S4.4, FR-009, FR-014, SC-009)
- [ ] T065 [P] [US2] Write tests in `internal/app/upgrade_test.go` proving that an edit on an old engine version keeps its output until upgraded, then implement `internal/app/upgrade.go` (FR-011)
- [ ] T066 [P] [US2] Write tests in `internal/app/copy_test.go` for chosen groups, crop left out by default, one history entry per photo, and undo, then implement `internal/app/copy.go` (S2.8, FR-051)
- [ ] T067 [P] [US2] Write tests in `ui/develop/light_test.go` for live drags and exactly one save per drag, then implement the sliders in `ui/develop/light.go` and histogram in `develop/histogram.go` and `ui/develop/histogram.go` (S2.1, S2.2, FR-007, FR-008)
- [ ] T068 [P] [US2] Write tests in `ui/develop/crop_test.go` for free and fixed ratios, straighten, rotate, flip and reset, then implement `ui/develop/crop.go` (S2.6, FR-049)
- [ ] T069 [P] [US2] Write tests in `ui/develop/history_test.go` for history, undo, before/after, copying, and offering to upgrade an edit made with an older engine or calibration, then implement `ui/develop/history.go` and `ui/develop/copy.go` (S2.3, S2.8, FR-008)
- [ ] T070 [P] [US3] Write tests in `ui/develop/conflict_test.go` for rejected saves and for a connection lost during an edit, then implement `ui/develop/conflict.go` (S3.2, S3.4, FR-014)
- [ ] T071 [P] [US4] Add the edit routes and tools from `contracts/use-cases.md`. Test in `tests/parity/edits_test.go` that a conflict returns the current state, that previews save nothing, and that an open UI receives the agent's change (S4.2, S4.3, S4.4, FR-018)
- [ ] T072 [US3] Write the concurrent-edit journey in `tests/e2e/conflict_test.go`: two clients and an agent save to one photo at once and no saved edit is lost (S3.2, S4.4, SC-009)
- [ ] T073 **Verifier**: Run the M2.2 checks, including `tests/e2e/conflict_test.go` with two clients and an agent (SC-009)

## M2.3: Detail and Export (Stories 2, 4)

**Goal**: Finish and export a photo. This completes the MVP.

**Independent test**: Phase 2 scenarios in quickstart.md, including killing processes during an export.

**Execution**:

| Step | Lane A | Lane B |
|------|--------|--------|
| 1 | T074 → T075 | T076 → T077 |
| 2 | T078 → T080 | T079 |
| 3 | T081 |  |
| 4 | T082 |  |
| 5 | T083 |  |
| 6 | T084 |  |

T075 and T077 share only `develop/`, which T077 reads and does not change.

- [ ] T074 [P] [US2] Add reference images and tests in `develop/detail_test.go`, then implement sharpening and noise reduction in `develop/detail.go` (S2.7, FR-050)
- [ ] T075 [P] [US2] Write tests in `internal/app/tiles_test.go` for tile seams, unsaved params and cancelling outdated requests, then implement `internal/app/tiles.go` and `ui/develop/zoom.go` (S2.4, S2.7, FR-008)
- [ ] T076 [P] [US2] Write tests in `internal/worker/encode_test.go` for JPEG color profile, quality, and metadata: everything kept by default, each group in `contracts/defaults.md` removed alone and combined, `none`, and no removed value left in maker notes. Then implement `internal/worker/encode.go` (FR-060, FR-010)
- [ ] T077 [P] [US2] Write tests in `internal/app/export_test.go` for full resolution, the edit as of the request, name clashes, full disk, cancelling, and restarts of worker and server, then implement `internal/app/export.go` (S2.5, S4.5, FR-010, FR-021, E14, E15, E16)
- [ ] T078 [P] [US2] Implement the export dialog, including metadata choices, and job progress in `ui/develop/export.go`, tested in `ui/develop/export_test.go`. Test the same choices through MCP in `tests/parity/export_test.go` (FR-060, FR-021)
- [ ] T079 [P] [US4] Write `tests/e2e/agent_test.go`: search, preview, edit, preview and export through MCP with no UI, using only the tool descriptions (S4.2, S4.5, SC-008)
- [ ] T080 [P] [US2] Write the Phase 2 E2E journey in `tests/e2e/develop_test.go`, and check in `tests/render/export_test.go` that 1:1 tiles match export pixels before JPEG compression (S2.1, S2.4, S2.5, S2.7)
- [ ] T081 Write benchmarks in `tests/bench/detail_test.go` for sharpening and noise reduction changes at 1:1 (SC-014)
- [ ] T082 **Verifier**: Run the Phase 2 E2E journeys through `agent-job`, the quickstart scenarios, and measure SC-014 (SC-008, SC-014, SC-007, SC-016)
- [ ] T083 **Reviewer**: Review the complete Phase 2 diff
- [ ] T084 **Owner**: Accept the MVP and record the reference hardware and measured targets in `specs/001-raw-photo-editor/research.md`

## M3.1: Stacks and Dragging (Stories 5, 6, 7)

**Goal**: Group bursts and organize by dragging.

**Independent test**: Auto-stack a shoot, then reorganize it on both clients.

**Execution**:

| Step | Lane A | Lane B |
|------|--------|--------|
| 1 | T085 |  |
| 2 | T086 | T087 |
| 3 | T088 → T089 → T090 | T091 |
| 4 | T092 |  |
| 5 | T093 |  |

- [ ] T085 [US5] Add `stacks` and the stack columns in `internal/catalog/migrations/` (`stack_id` and `stack_position` both null or both set, unique together, deferred to commit). Write tests in `internal/app/stacks_test.go` for create, reorder, cover, split, unstack, stale revisions, joining a second stack, the last photo, and a member whose original goes missing. Implement `internal/app/stacks.go` (S5.1, S5.3, FR-032, FR-033, FR-014, E10, E11, E12)
- [ ] T086 [P] [US5] Write tests in `internal/app/autostack_test.go` for time gaps, preview without saving, existing stacks and several folders, then implement `internal/app/autostack.go` (S5.4, FR-032, FR-034)
- [ ] T087 [P] [US5] Extend `internal/catalog/filter.go` with `stacked`, `collapse_stacks` and custom order, tested in `internal/catalog/filter_stack_test.go` (S5.6, FR-040, FR-043)
- [ ] T088 [P] [US5] Write tests in `ui/library/stacks_test.go` for badges, collapsing per client, first match and count, cover-only actions, and previewing auto-stack groups with an adjustable time gap before applying, then implement `ui/library/stacks.go` (S5.2, S5.4, S5.5, S5.6, FR-034, FR-045)
- [ ] T089 [P] [US7] Write tests in `ui/library/dragdrop_test.go` for dragging selected and unselected photos, target highlights, Escape, reordering, refused smart collections, folders not yet accepted, and undo, then implement `ui/library/dragdrop.go` (S7.4, S7.5, S7.6, FR-046, E09)
- [ ] T090 [P] [US7] Add menu and keyboard equivalents for every drag action in `ui/library/commands.go`, checked by `ui/library/commands_test.go` (FR-047)
- [ ] T091 [P] [US4] Add the stack routes and tools, with live updates to an open UI tested in `tests/parity/stacks_test.go` (S5.7, FR-018)
- [ ] T092 Write benchmarks in `tests/bench/stacks_test.go` for collapsing and expanding stacks among 100,000 photos and for dropping 1,000 photos on a collection and on a tag (SC-011, SC-013)
- [ ] T093 **Verifier**: Run the M3.1 checks, and measure SC-011 and dropping 1,000 photos for SC-013 (SC-011, SC-013)

## M3.2: Move and Clean Up (Stories 1, 4, 7)

**Goal**: Move, remove, delete and restore photos safely.

**Independent test**: Interrupt moves and deletion at every step on a temporary library.

**Execution**:

| Step | Lane A | Lane B |
|------|--------|--------|
| 1 | T094 |  |
| 2 | T095 → T096 → T097 → T098 → T099 | T104 |
| 3 | T100 → T101 | T102 → T103 |
| 4 | T105 |  |
| 5 | T106 |  |
| 6 | T107 |  |

All Phase 3 schema changes land before step 2.

- [ ] T094 **Owner**: Confirm that originals are backed up outside Yeuta's reach, before `yeutad` gets write access to them
- [ ] T095 [P] [US1] Write tests in `internal/app/remove_test.go` for removal, rescans and restoring with ratings and edits, then implement `internal/app/remove.go` (S1.5, FR-038)
- [ ] T096 [P] [US1] Write tests in `internal/app/trash_test.go` for interruption at each step, changed or missing files, several copies, name clashes, read-only roots, symlinks, and files copied back, which stay in the trash and are marked until restored on request, then implement `internal/storage/relocate.go` and `internal/app/trash.go`. Cover companion files going to the trash and back, and the rest of a stack staying. Only `trash.go`, `move.go` and `move_folder.go` may rename or delete originals, all through `relocate.go` (S1.6, S1.7, FR-004, FR-053, FR-054, FR-066, E19, E20, E21)
- [ ] T097 [P] [US7] Write tests in `internal/app/move_test.go` for the `move_photos` rules in `contracts/moving.md`: whole stacks and `include_stacks` off, companion files moved and renamed together or shared by two originals, moves within and between filesystems, interruption at each step, a full disk, a corrupted copy, name clashes, several copies, read-only roots, symlinks, a folder target without a filter refused, folder filters and search showing the new location at once, edits, stacks and collections kept, the watcher not seeing a new or missing file, and undo. Implement `internal/app/move.go` (S7.10, S4.10, FR-004, FR-063, FR-064, FR-066, E23, E24, E25)
- [ ] T098 [P] [US7] Write tests in `internal/app/move_folder_test.go` for the `move_folder` rules in `contracts/moving.md`: subfolders, uncataloged files and symlinks, renaming, an existing destination, a destination inside the source, removed, trashed and missing photos, watched folders and saved filters following the path, all or nothing when interrupted at each step or copying fails, files that change or appear during a copy, and undo. Implement `internal/app/move_folder.go` (S7.11, S4.10, FR-004, FR-064, FR-065, E24, E25)
- [ ] T099 [P] [US1] Write tests in `internal/app/audit_test.go` for the record of every move, removal, deletion, restore and emptying, then complete the records in `internal/app/operations.go` (FR-055)
- [ ] T100 [P] [US1] Write tests in `ui/library/trash_test.go` for separate actions and confirmations with the number of photos, copies and companion files, and for offering to restore reappeared photos without doing so itself, then implement `ui/library/trash.go` (S1.6, S1.7, FR-054, FR-066, E19, E21)
- [ ] T101 [P] [US7] Write tests in `ui/library/move_test.go` for dragging photos or a folder onto a folder in the sidebar, the "Move folder" and "Rename folder" actions, whole stacks and "Only selected photos", the count of photos and files and the destination shown while dragging, Escape, the "Move to folder" menu action with creating a folder, skipped files listed, undo, and a second client updating. Implement `ui/library/move.go` and accept folders as drop targets in `ui/library/dragdrop.go` (S7.5, S7.10, S7.11, FR-046, FR-047, FR-063, FR-065)
- [ ] T102 [P] [US4] Add the removal and trash tools with destructive annotations. Test in `tests/parity/trash_test.go` that filters are refused, changed photos are skipped, and the UI can restore what an agent deleted (S4.6, S4.7, FR-017, FR-019)
- [ ] T103 [P] [US4] Add the `move_photos` and `move_folder` routes and tools. Test in `tests/parity/move_test.go` with a whole folder, explicit photos, and a filtered folder: dry run, stacks and companion files included, an untouched sibling folder, destinations outside the library refused, and the same catalog result as the UI (S4.10, FR-017, FR-019, FR-061, FR-063, FR-064, FR-065)
- [ ] T104 [P] [US1] Write tests in `internal/app/similar_test.go` with burst and unrelated photos, then implement `internal/app/similar.go` and `ui/library/similar.go`, which never delete (FR-026)
- [ ] T105 [US1] Write the Phase 3 E2E journey in `tests/e2e/cleanup_test.go` on temporary libraries only, including moving a folder by dragging and through MCP (S1.5, S1.6, S1.7, S4.6, S4.10, S7.10, S7.11)
- [ ] T106 **Verifier**: Run the Phase 3 E2E journey through `agent-job` and the quickstart scenarios (SC-007, SC-016)
- [ ] T107 **Reviewer**: Review the complete Phase 3 diff

## M4: Color (Story 8)

**Goal**: Calibrated color, lens correction, looks and color controls.

**Independent test**: Measure the color target and lens grid shots.

**Execution**:

| Step | Lane A | Lane B | Lane C |
|------|--------|--------|--------|
| 1 | T108 |  |  |
| 2 | T110 |  |  |
| 3 | T109 | T111 → T112 | T113 |
| 4 | T114 | T115 |  |
| 5 | T116 |  |  |
| 6 | T117 |  |  |
| 7 | T118 |  |  |

The contact sheet in T109 is rendered when step 3 joins, because it needs T111.

- [ ] T108 [US8] **Owner**: Provide the color target and lens grid shots for the reference set in `YEUTA_SAMPLES`
- [ ] T109 [P] [US8] Build the camera profile and lens data in `equipment/` with a repeatable recipe in `equipment/README.md`. Add the built-in looks from `contracts/looks.md` in `equipment/looks/`, with a contact sheet for the owner to approve (FR-058, FR-022, FR-023)
- [ ] T110 [US8] Extend `develop/params.go` with the Phase 4 groups in `contracts/edit-params.md`, under a new `engine_version`, tested in `develop/params_color_test.go` (FR-052)
- [ ] T111 [P] [US8] Add reference images and tests in `develop/color_test.go`, then implement color profiles, looks (every field in `contracts/looks.md`, and strength 0, 50 and 100), vibrance, saturation, color ranges and curves in `develop/color.go` and the shader (S8.4, S8.5, FR-058, FR-022, FR-023, FR-052)
- [ ] T112 [P] [US8] Write tests in `develop/lens_test.go` for residual distortion, vignetting, chromatic aberration and turning each off, then implement `develop/lens.go` and the shader (S8.1, FR-022)
- [ ] T113 [P] [US8] Write tests in `internal/app/calibration_test.go` that old edits keep their calibration until upgraded and that uncalibrated lenses stay editable, then implement `internal/app/calibration.go` (S8.2, S8.3, FR-011)
- [ ] T114 [P] [US8] Write tests in `ui/develop/color_test.go`, then implement the color, curve, look and lens panels in `ui/develop/color.go`, with looks grouped by brand (S8.5, FR-058, S8.1, S8.2, S8.4)
- [ ] T115 [P] [US8] Add `list_looks` and the Phase 4 edit fields to HTTP and MCP, tested in `tests/parity/color_test.go` (FR-020)
- [ ] T116 [US8] Write `tests/render/target_test.go`, which measures ΔE2000 on the color target under both illuminants (SC-010)
- [ ] T117 **Verifier**: Run the Phase 4 checks with `tests/render/target_test.go`, and repeat SC-003 and SC-006 with the new engine (SC-010, SC-007, SC-016)
- [ ] T118 **Reviewer**: Review the complete Phase 4 diff

## M5: HDR and Formats (Story 9)

**Goal**: Merge brackets and export HDR.

**Independent test**: Merge a handheld bracket and view the export on SDR and HDR displays.

**Execution**:

| Step | Lane A | Lane B | Lane C |
|------|--------|--------|--------|
| 1 | T119 → T122 | T120 → T121 | T125 |
| 2 | T123 → T126 | T124 |  |
| 3 | T127 |  |  |
| 4 | T128 |  |  |

T120 uses the worker protocol with a fake worker. The join runs it with the real merge. T125 only builds its spike while the lanes run; anything it measures on the GPU runs at the join, with nothing else running.

- [ ] T119 [P] [US9] Write tests in `internal/worker/merge_test.go` for alignment, moving subjects and frames that cannot be aligned, using copies of real brackets, then implement `internal/worker/merge.go` with linear DNG output. Test that `internal/worker/decode.go` reopens that file with its extended range intact (S9.1, S9.2, FR-024)
- [ ] T120 [P] [US9] Add `photo_sources` and `hdr_merges` in `internal/catalog/migrations/`. Write tests in `internal/app/hdr_test.go` for where the merged file is stored, a full disk, removing, trashing and restoring the result, linked sources, optional stacking, opening and editing the merged DNG in Develop although it has no Bayer data and its extension is not in the camera profile, failure without a new photo, and deleted sources, then implement `internal/app/hdr.go` (S9.1, S9.2, FR-024, E22)
- [ ] T121 [P] [US9] Read the bracketing tags listed in research.md R15 in `internal/ingest/arw.go`. Add `bracket_settings` in `internal/catalog/migrations/`. Write tests in `internal/app/brackets_test.go` for every setting, range and rule in `contracts/bracket-detection.md`, with brackets, ordinary bursts, back-to-back brackets, long exposures and missing metadata, for each `auto_merge` value, for running only on the requested folder, and on new photos only in `auto_run_folders`, which is empty by default, for never merging a group twice even after its result is permanently deleted, for incomplete camera groups, for any client undoing an automatic merge, and for sources staying unchanged. Implement `internal/app/brackets.go` (S9.3, S9.4, FR-056, FR-057, FR-061)
- [ ] T122 [P] [US9] Write round-trip tests in `internal/worker/formats_test.go`, then add gain-map JPEG, AVIF and JPEG XL to `internal/worker/encode.go` (FR-025)
- [ ] T123 [P] [US9] Implement merging and the new formats in `ui/library/hdr.go` and `ui/develop/export.go`, with routes and tools tested in `tests/parity/hdr_test.go` (FR-020, FR-025)
- [ ] T124 [P] [US9] Write tests in `ui/library/brackets_test.go` for reviewing and changing groups, one-run and saved settings, and reset, then implement `ui/library/brackets.go`. Add the bracket routes and tools, tested in `tests/parity/brackets_test.go` (S9.3, S9.4, FR-056, FR-057)
- [ ] T125 [P] [US9] Spike an HDR viewport in scratch and record the result in `specs/001-raw-photo-editor/research.md`
- [ ] T126 [P] [US9] Where the spike found a supported path, write tests in `ui/develop/hdr_test.go` and implement `ui/develop/hdr.go`. Otherwise show that HDR display is unavailable on this platform (FR-031)
- [ ] T127 **Verifier**: Run the Phase 5 checks, including a manual view on SDR and HDR displays (FR-031, SC-007, SC-016)
- [ ] T128 **Reviewer**: Review the complete Phase 5 diff

## M6: AI (Story 10)

**Goal**: Masks, denoise and search by description, all on the server.

**Independent test**: Mask, denoise and search with outbound network access blocked.

**Execution**:

| Step | Lane A | Lane B | Lane C |
|------|--------|--------|--------|
| 1 | T129 |  |  |
| 2 | T130 |  |  |
| 3 | T131 | T132 | T133 |
| 4 | T134 | T135 |  |
| 5 | T136 |  |  |
| 6 | T137 |  |  |
| 7 | T138 |  |  |

`derived_assets`, the Phase 6 `EditParams` groups and one new `engine_version` for both land before step 3.

- [ ] T129 [US10] **Owner**: Approve the models and their code and weight licenses, and provide the noise calibration frames
- [ ] T130 [US10] Write tests in `internal/worker/infer_test.go` for model loading, cancellation and memory limits, then implement ONNX Runtime in `internal/worker/infer.go`
- [ ] T131 [P] [US10] Write tests in `internal/app/masks_test.go` and `develop/masks_test.go`, then implement subject, sky and person masks and local adjustments in `internal/app/masks.go`, `develop/masks.go` and the shader. Cover the `derived_assets` rules in data-model.md, reverting to an earlier mask, and old edits rendering as before under the new `engine_version` (S10.1, FR-011, FR-027)
- [ ] T132 [P] [US10] Build the reference camera's noise profile in the private equipment directory. Write tests in `internal/app/denoise_test.go` on both sides of the camera's gain change, for the `denoise` group and its stored asset, reverting, copying to other photos, cameras without a profile, and old edits rendering as before under the new `engine_version`, then implement `internal/app/denoise.go` (S10.2, FR-011, FR-028)
- [ ] T133 [P] [US10] Add `pgvector` and embeddings. Write tests in `internal/app/describe_test.go` for relevance order on a labeled set, and for indexing only the chosen photos and folders, then implement `internal/app/describe.go` and the `description` filter (S10.3, FR-029, FR-061)
- [ ] T134 [P] [US10] Implement masks, denoise comparison and description search in `ui/develop/masks.go`, `ui/develop/denoise.go` and `ui/library/filterbar.go`, with tests beside them (S10.1, S10.2, S10.3)
- [ ] T135 [P] [US10] Add the Phase 6 routes and tools, tested in `tests/parity/ai_test.go` (S10.3, FR-020)
- [ ] T136 [US10] Write `tests/e2e/ai_test.go`, which runs every AI feature with outbound network access blocked (FR-030)
- [ ] T137 **Verifier**: Run the Phase 6 checks and repeat SC-003 and SC-006 with masks (SC-007, SC-016)
- [ ] T138 **Reviewer**: Review the complete Phase 6 diff

## M7: Final Acceptance

**Goal**: One release whose evidence all comes from the final source.

**Independent test**: Every row of the coverage table passes.

**Execution**:

| Step | Lane A |
|------|--------|
| 1 | T139 → T140 |
| 2 | T141 |
| 3 | T142 |

- [ ] T139 Write user documentation in `README.md`: setup, configuration, backups, network exposure and connecting an agent
- [ ] T140 Remove unused code and spike leftovers, and confirm `just check` covers every package in `justfile`
- [ ] T141 **Verifier**: Run every quickstart scenario, all benchmarks and all E2E journeys on the final source, with originals' checksums compared (SC-007, SC-016)
- [ ] T142 **Reviewer**: Review the complete feature against spec.md and the constitution

## Coverage

Every acceptance scenario, requirement, success criterion and edge case, with the tasks that test or measure it.

### Acceptance scenarios

| Scenario | Tasks |
|----------|-------|
| S1.1 | T019, T044, T052 |
| S1.2 | T019 |
| S1.3 | T023, T052 |
| S1.4 | T032, T046 |
| S1.5 | T095, T105 |
| S1.6 | T096, T100, T105 |
| S1.7 | T096, T100, T105 |
| S2.1 | T067, T080 |
| S2.2 | T067 |
| S2.3 | T064, T069 |
| S2.4 | T075, T080 |
| S2.5 | T077, T080 |
| S2.6 | T068 |
| S2.7 | T074, T075, T080 |
| S2.8 | T066, T069 |
| S3.1 | T042, T052 |
| S3.2 | T064, T070, T072 |
| S3.3 | T060 |
| S3.4 | T042, T070 |
| S4.1 | T039 |
| S4.2 | T071, T079 |
| S4.3 | T071 |
| S4.4 | T064, T071, T072 |
| S4.5 | T077, T079 |
| S4.6 | T102, T105 |
| S4.7 | T102 |
| S4.8 | T038 |
| S4.9 | T031, T040 |
| S4.10 | T097, T098, T103, T105 |
| S5.1 | T085 |
| S5.2 | T088 |
| S5.3 | T085 |
| S5.4 | T086, T088 |
| S5.5 | T088 |
| S5.6 | T087, T088 |
| S5.7 | T091 |
| S6.1 | T028, T047 |
| S6.2 | T028 |
| S6.3 | T028, T047 |
| S6.4 | T047 |
| S6.5 | T033, T047 |
| S7.1 | T045 |
| S7.2 | T045 |
| S7.3 | T048 |
| S7.4 | T089 |
| S7.5 | T089, T101 |
| S7.6 | T089 |
| S7.7 | T049, T052 |
| S7.8 | T030, T048 |
| S7.9 | T031, T048 |
| S7.10 | T097, T101, T105 |
| S7.11 | T098, T101, T105 |
| S8.1 | T112, T114 |
| S8.2 | T113, T114 |
| S8.3 | T113 |
| S8.4 | T111, T114 |
| S8.5 | T111, T114 |
| S9.1 | T119, T120 |
| S9.2 | T119, T120 |
| S9.3 | T121, T124 |
| S9.4 | T121, T124 |
| S10.1 | T131, T134 |
| S10.2 | T132, T134 |
| S10.3 | T133, T134, T135 |

### Functional requirements

| Requirement | Tasks |
|-------------|-------|
| FR-001 | T013 |
| FR-002 | T019, T023 |
| FR-003 | T017, T044 |
| FR-004 | T025, T096, T097, T098 |
| FR-005 | T032, T033, T046 |
| FR-006 | T018 |
| FR-007 | T057, T058, T067 |
| FR-008 | T061, T067, T069, T075 |
| FR-009 | T057, T064 |
| FR-010 | T076, T077 |
| FR-011 | T058, T065, T113, T131, T132 |
| FR-012 | T043, T052 |
| FR-013 | T022 |
| FR-014 | T064, T070, T085 |
| FR-015 | T021 |
| FR-016 | T037 |
| FR-017 | T038, T102, T103 |
| FR-018 | T038, T071, T091 |
| FR-019 | T011, T102, T103 |
| FR-020 | T038, T115, T123, T135 |
| FR-021 | T020, T055, T077, T078 |
| FR-022 | T109, T111, T112 |
| FR-023 | T109, T111 |
| FR-024 | T119, T120 |
| FR-025 | T122, T123 |
| FR-026 | T104 |
| FR-027 | T131 |
| FR-028 | T132 |
| FR-029 | T133 |
| FR-030 | T136 |
| FR-031 | T126, T127 |
| FR-032 | T085, T086 |
| FR-033 | T085 |
| FR-034 | T086, T088 |
| FR-035 | T016 |
| FR-036 | T016, T050 |
| FR-037 | T050, T058 |
| FR-038 | T095 |
| FR-039 | T028 |
| FR-040 | T028, T087 |
| FR-041 | T028 |
| FR-042 | T028, T039 |
| FR-043 | T029, T087 |
| FR-044 | T045 |
| FR-045 | T048, T088 |
| FR-046 | T049, T089, T101 |
| FR-047 | T090, T101 |
| FR-048 | T030 |
| FR-049 | T068 |
| FR-050 | T074 |
| FR-051 | T066 |
| FR-052 | T110, T111 |
| FR-053 | T096 |
| FR-054 | T096, T100 |
| FR-055 | T099 |
| FR-056 | T121, T124 |
| FR-057 | T121, T124 |
| FR-058 | T109, T111, T114 |
| FR-059 | T015, T039 |
| FR-060 | T076, T078 |
| FR-061 | T031, T040, T103, T121, T133 |
| FR-062 | T031, T040, T048 |
| FR-063 | T097, T101, T103 |
| FR-064 | T097, T098, T103 |
| FR-065 | T098, T101, T103 |
| FR-066 | T096, T097, T100 |

### Success criteria

| Criterion | Tasks |
|-----------|-------|
| SC-001 | T026, T027 |
| SC-002 | T035, T036 |
| SC-003 | T062, T063 |
| SC-004 | T059, T062, T063 |
| SC-005 | T051, T053 |
| SC-006 | T060, T063 |
| SC-007 | T025, T053, T082, T106, T117, T127, T137, T141 |
| SC-008 | T079, T082 |
| SC-009 | T064, T072, T073 |
| SC-010 | T116, T117 |
| SC-011 | T092, T093 |
| SC-012 | T016 |
| SC-013 | T035, T051, T053, T092, T093 |
| SC-014 | T081, T082 |
| SC-015 | T051, T053 |
| SC-016 | T038, T053, T082, T106, T117, T127, T137, T141 |

### Edge cases

| Edge case | Tasks |
|-----------|-------|
| E01 Original missing or moved | T019 |
| E02 Same content twice | T018 |
| E03 Corrupt or truncated ARW | T017, T056 |
| E04 Camera without a profile or full Bayer data | T016, T056, T061 |
| E05 Invalid equipment profile | T016 |
| E06 Selected photo leaves the view | T045 |
| E07 Photo stops matching after an edit | T046 |
| E08 Batch fails for some photos | T032, T048 |
| E09 Drop on a smart collection | T089 |
| E10 Stack left with one photo | T085 |
| E11 Photo added to a second stack | T085 |
| E12 Stack member goes missing | T085 |
| E13 No usable embedded preview | T017 |
| E14 Server restarts during a job | T077 |
| E15 Disk full | T011, T023, T077 |
| E16 Export name exists | T077 |
| E17 Agent request for many photos | T032, T040 |
| E18 Path outside the library | T011, T040 |
| E19 Deleted photo has several copies | T096, T100 |
| E20 File cannot be deleted | T096 |
| E21 Deleted file copied back | T096, T100 |
| E22 HDR source deleted | T120 |
| E23 Name exists in the destination folder | T097 |
| E24 Move interrupted or disk full | T097, T098 |
| E25 File cannot be moved | T097, T098 |

## Dependencies

```text
M0 → M1.1 → M1.2 → M1.3 → M1.4 → M2.1 → M2.2 → M2.3 (MVP) ─┬→ M3.1 → M3.2 → M5 ─┐
                                                           ├→ M4 ───────────────┼→ M7
                                                           └→ M6 ───────────────┘
```

- M3.1, M4 and M6 need only M2.3. M5 also needs M3.2, for stacking merged photos and undoing automatic merges. They still run one at a time, because each ends on frozen, verified source and they share `EditParams`, the shader and the registries.
- S2 and S3 may finish after M1.1 starts, but before M2.1. T009 then confirms their records separately. S1 must finish before M1.4.

| Story | Milestones |
|-------|------------|
| 1 Ingest and cull | M1.1, M1.2, M1.4, M3.2 |
| 2 Develop and export | M2.1, M2.2, M2.3 |
| 3 Web and desktop | M1.1, M1.4, M2.1, M2.2 |
| 4 External agent | M1.3, M2.2, M2.3, M3.1, M3.2 |
| 5 Stacks | M3.1 |
| 6 Filters | M1.2, M1.4, extended in M3.1 |
| 7 Select and organize | M1.2, M1.4, M3.1, M3.2 |
| 8 Color | M4 |
| 9 HDR | M5 |
| 10 AI | M6 |

## Parallel Work

23 steps have more than one lane. Up to three executors work at once, each in its own worktree.

1. The integrating executor first makes the shared-file changes the lanes need, and the result is committed.
2. Each lane edits only the paths named in its tasks.
3. The integrating executor joins the lanes in order A, B, C, connects them and runs all their checks again.
4. Verification and review read only the integrated, frozen source.

**Shared files**, which lanes never edit: `go.mod`, `go.sum`, `flake.nix`, `flake.lock`, `justfile`, `AGENTS.md`, `internal/catalog/migrations/`, `cmd/yeuta-worker/main.go`, `internal/httpapi/server.go`, the tool registry `internal/mcpserver/server.go`, `ui/app.go`, `cmd/yeuta/main.go`, and everything in `specs/`. The same applies to `api/`, `client/`, `develop/params.go` and `develop/shader.go` once they exist. There are two exceptions: the task that first creates one of these files owns it in that step, and a lane may own `develop/params.go` or `develop/shader.go` when no other lane in the step needs it.

Where a task in a lane names a shared file that already exists, the integrator makes that part of the change. New routes and tools go in their own files, and the join registers them.

Each lane uses its own temporary database, ports and scratch directory. Benchmarks and GPU checks run alone. Start fewer lanes if the host is short of memory.

## Implementation Strategy

1. **M0**: settle the risky questions first.
2. **M1.1 to M1.4**: the first usable release, for culling.
3. **M2.1 to M2.3**: the MVP, from card to finished JPEG. Stop here for the owner to use it on a real shoot.
4. **M3.1 to M6**: one release per phase, in the order the owner prefers.
5. **M7**: final acceptance.
