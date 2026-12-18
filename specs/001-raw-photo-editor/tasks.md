# Tasks: Yeuta RAW Photo Library and Editor

**Input**: Design documents from `specs/001-raw-photo-editor/`

**Prerequisites**: [plan.md](./plan.md), [spec.md](./spec.md), [research.md](./research.md), [data-model.md](./data-model.md), [contracts/](./contracts/), [quickstart.md](./quickstart.md)

**Tests**: Required by constitution principle IV. In a task that names a test, write the test first and record its failure before implementing.

**Organization**: By the milestones in plan.md, because the spec delivers several stories across more than one phase. The `[USn]` label ties each task to its story.

## Format: `[ID] [P?] [Story] Description (criteria)`

- **`[P]`**: the task's step has several lanes, which run at the same time in separate worktrees. See Parallel Work.
- **Execution tables**: steps run in order, lanes within a step run together, and `→` is the order within a lane. They take precedence over the order of task numbers.
- **Role**: tasks without a role belong to the executor. **Verifier** and **Reviewer** tasks use separate agents on frozen source. **Owner** tasks need the human.
- **Criteria**: `S1.2` is Story 1, acceptance scenario 2. `E01` to `E22` are the spec's edge cases in order.
- A milestone starts only after the previous one is verified and its entry gate in plan.md is met. The one exception is spikes S2 and S3 (T007, T008), described under Dependencies.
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

- [ ] T001 Create `flake.nix` with a dev shell for Go 1.27, Rust, PostgreSQL 18, Chromium, Firefox, `exiftool`, `just` and the mygo Linux libraries (GTK 4, WebKitGTK)
- [ ] T002 Create `go.mod` with mygo pinned to the `803ebee` pseudo-version and the versions in plan.md, the directory layout from plan.md, and `.gitignore`
- [ ] T003 Create the `worker/` Rust crate: `worker/Cargo.toml`, `worker/src/main.rs`
- [ ] T004 Create `justfile` with the commands in quickstart.md. `check` includes cgo-free builds for `cmd/yeutad` and `cmd/yeuta` (desktop and `js/wasm`) and `tests/boundaries_test.go`, which fails if anything outside `ui/` and `cmd/yeuta/` imports mygo, or if `develop/` performs I/O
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
| 4 | T024 → T025 |  |  |
| 5 | T026 |  |  |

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
- [ ] T026 **Verifier**: Run the M1.1 checks and measure SC-001 with `just bench` (SC-001)

## M1.2: Find and Organize (Stories 1, 6, 7)

**Goal**: Filters, tags, collections and undoable batches, through the API.

**Independent test**: Run the filter cases and consecutive undos against a known catalog.

**Execution**:

| Step | Lane A | Lane B |
|------|--------|--------|
| 1 | T027 → T028 | T030 → T029 |
| 2 | T031 → T032 |  |
| 3 | T033 |  |

- [ ] T027 [P] [US6] Write table tests in `internal/catalog/filter_test.go` for every field in `contracts/filter.md` alone and combined, ranges, text and filter values, then implement `internal/catalog/filter.go` (S6.1, S6.2, S6.3, FR-039, FR-040, FR-041, FR-042)
- [ ] T028 [P] [US6] Write tests in `internal/catalog/sort_test.go` for each Phase 1 sort in both directions with ties, then implement `internal/catalog/sort.go` (FR-043)
- [ ] T029 [P] [US1] Write tests in `internal/app/photos_test.go` for rating, flag, label and tag updates, partial failures and the 1,000-photo limit, then implement `internal/app/photos.go` (S1.4, FR-005, E08, E17)
- [ ] T030 [P] [US7] Write tests in `internal/app/operations_test.go` for consecutive undo, redo, one operation spanning several requests, and photos changed elsewhere, then implement `internal/app/operations.go` (S7.8, FR-048)
- [ ] T031 [US6] Write tests in `internal/app/collections_test.go` for manual and smart collections that stay current, then implement `internal/app/collections.go` and `internal/app/tags.go` (S6.5, FR-005)
- [ ] T032 [US6] Add the routes for this milestone in `internal/httpapi/`, with conflict and validation tests in `internal/httpapi/organize_test.go`
- [ ] T033 **Verifier**: Run the M1.2 checks and measure SC-002 and the server part of SC-013 with `just bench` (SC-002)

## M1.3: Agent Access (Story 4)

**Goal**: An external agent can do everything Phase 1 offers.

**Independent test**: A standard MCP client finds, tags and undoes with no UI open.

**Execution**:

| Step | Lane A | Lane B |
|------|--------|--------|
| 1 | T034 | T035 |
| 2 | T036 → T037 |  |
| 3 | T038 |  |

T034 is expected to fail until T036 adds the tools.

- [ ] T034 [P] [US4] Write `tests/parity/parity_test.go`: every use case in `internal/app` has a route, a tool and a test case that runs through both. It must fail for a deliberately unmapped use case (S4.8, FR-017, FR-018, FR-020, SC-016)
- [ ] T035 [P] [US4] Write tests in `internal/mcpserver/server_test.go` with clients on `2026-07-28` and `2025-11-25`, then implement the stateless `/mcp` endpoint in `internal/mcpserver/server.go` (FR-016)
- [ ] T036 [US4] Implement the Phase 1 tools from `contracts/use-cases.md` in `internal/mcpserver/`, with units, ranges and defaults in every schema, checked against `api/defaults.go`, and compare search results with HTTP in `tests/parity/search_test.go` (S4.1, FR-042)
- [ ] T037 [US4] Write tests in `internal/mcpserver/limits_test.go` for batch limits, per-photo results and paths outside the library (E17, E18)
- [ ] T038 **Verifier**: Run the M1.3 checks

## M1.4: Library UI (Stories 1, 3, 6, 7)

**Goal**: Cull a shoot on web or desktop.

**Independent test**: Phase 1 scenarios in quickstart.md on both clients.

**Execution**:

| Step | Lane A | Lane B |
|------|--------|--------|
| 1 | T039 → T040 |  |
| 2 | T041 → T042 | T044 → T047 |
| 3 | T043 | T045 → T046 |
| 4 | T048 |  |
| 5 | T049 |  |
| 6 | T050 |  |

- [ ] T039 [US3] Write tests in `client/client_test.go` for errors, event reconnecting and refetching, then implement `client/` (S3.1, S3.4)
- [ ] T040 [US1] Create the client shell in `cmd/yeuta/main.go` and `ui/app.go`, and serve the web build from `internal/httpapi/static.go` (FR-012)
- [ ] T041 [P] [US1] Write `ui.Tester` tests in `ui/library/grid_test.go`, then implement the virtualized grid and thumbnail cache in `ui/library/grid.go` (S1.1, FR-003)
- [ ] T042 [P] [US7] Write tests in `ui/library/selection_test.go` for click, toggle, range, Shift with arrows, box, select all, invert, clear, off-screen photos, the active photo, and photos leaving the filter, then implement `ui/library/selection.go` using the S1 result (S7.1, S7.2, FR-044, E06)
- [ ] T043 [P] [US1] Write tests in `ui/library/culling_test.go` for keyboard rating, flags and labels, immediate display, rollback on failure, and the grid not jumping after an edit, then implement `ui/library/culling.go` (S1.4, FR-005, E07)
- [ ] T044 [P] [US6] Write tests in `ui/library/filterbar_test.go` for combining, turning off and on, clearing, counts and saving as a smart collection, then implement `ui/library/filterbar.go` (S6.1, S6.3, S6.4, S6.5)
- [ ] T045 [P] [US7] Write tests in `ui/library/batch_test.go` for batch actions, the affected count, failures listed, undo and redo, then implement `ui/library/batch.go` and `ui/library/sidebar.go` (S7.3, S7.8, FR-045, E08)
- [ ] T046 [P] [US7] Write tests in `ui/library/upload_test.go` for drops on the grid and on a manual collection, then implement `ui/library/upload.go`, the desktop path in `cmd/yeuta/drop_desktop.go` and the web listener in `cmd/yeuta/drop_js.go` (S7.7, FR-046)
- [ ] T047 [P] [US1] Implement views for folders, equipment errors, missing calibration, jobs and photo details in `ui/library/details.go`, tested in `ui/library/details_test.go` (FR-036, FR-037)
- [ ] T048 [US1] Write the Phase 1 E2E journey in `tests/e2e/library_test.go`: desktop build, web and MCP client, including a server restart and a 5 GB web drop (S1.1, S1.3, S3.1, S7.7, FR-012)
- [ ] T049 **Verifier**: Run the Phase 1 E2E journey through `agent-job`, the quickstart scenarios, and measure SC-005, SC-013 and SC-015 (SC-005, SC-013, SC-015, SC-007, SC-016)
- [ ] T050 **Reviewer**: Review the complete Phase 1 diff

## M2.1: Decode and Render (Stories 2, 3)

**Goal**: Open a photo and see it drawn by the GPU.

**Independent test**: Compare Go and shader output, then open uncached photos on each client.

**Execution**:

| Step | Lane A | Lane B |
|------|--------|--------|
| 1 | T051 → T052 | T053 → T054 |
| 2 | T055 | T056 |
| 3 | T057 |  |
| 4 | T058 |  |

- [ ] T051 [P] Write tests in `internal/jobs/worker_test.go` for the framing, version mismatch, cancel, deadline and crash cases in `contracts/worker-protocol.md`, then implement `internal/jobs/worker.go` and `worker/src/protocol.rs` (FR-021)
- [ ] T052 [P] [US2] Write tests in `worker/tests/decode.rs` with real samples, truncated files and files without full Bayer data, then implement `worker/src/decode.rs` and the LibRaw shim in `worker/shim/` (E03, E04)
- [ ] T053 [P] [US2] Write tests in `develop/params_test.go` for every Phase 2 range and default in `contracts/edit-params.md`, unknown fields and merging, then implement `develop/params.go` (FR-007, FR-009)
- [ ] T054 [P] [US2] Create reference images in `tests/render/reference/` and tests in `develop/engine_test.go`, then implement the pipeline for light controls and geometry in `develop/engine.go` and `develop/tone.go` (FR-007, FR-011, FR-037)
- [ ] T055 [P] [US2] Write tests in `internal/app/proxy_test.go` for the proxy format, cache keys and cache eviction, then implement `internal/app/proxy.go` (SC-004)
- [ ] T056 [P] [US3] Write `tests/render/compare_test.go`, which compares the shader on native and browser GPUs with the Go engine, then implement `develop/shader.go` and `ui/develop/viewport.go` (S3.3, SC-006)
- [ ] T057 [US2] Implement opening a photo in `ui/develop/view.go` (embedded preview, then 1024 px, then 2048 px), disabled Develop with its reason, and reduced-size CPU rendering without a GPU, tested in `ui/develop/view_test.go` (E04, FR-008)
- [ ] T058 **Verifier**: Run the M2.1 checks and measure SC-003 and SC-004 on desktop, Chromium and Firefox (SC-003, SC-004, SC-006)

## M2.2: Edit (Stories 2, 3, 4)

**Goal**: Adjust, crop, undo and copy edits without losing any.

**Independent test**: Two clients and an agent save to the same photo at once.

**Execution**:

| Step | Lane A | Lane B |
|------|--------|--------|
| 1 | T059 → T060 → T061 | T062 → T063 |
| 2 | T064 → T065 | T066 |
| 3 | T067 |  |

T062 and T063 use the request types and a fake client. The join runs them against the real server.

- [ ] T059 [P] [US2] Add `edits`, `edit_history` and `calibrations` in `internal/catalog/migrations/`. Write tests in `internal/app/edits_test.go` for stale and concurrent saves, revert, and source and time in history, then implement `internal/app/edits.go` (S2.3, S3.2, S4.4, FR-009, FR-014, SC-009)
- [ ] T060 [P] [US2] Write tests in `internal/app/upgrade_test.go` proving that an edit on an old engine version keeps its output until upgraded, then implement `internal/app/upgrade.go` (FR-011)
- [ ] T061 [P] [US2] Write tests in `internal/app/copy_test.go` for chosen groups, crop left out by default, one history entry per photo, and undo, then implement `internal/app/copy.go` (S2.8, FR-051)
- [ ] T062 [P] [US2] Write tests in `ui/develop/light_test.go` for live drags and exactly one save per drag, then implement the sliders in `ui/develop/light.go` and histogram in `develop/histogram.go` and `ui/develop/histogram.go` (S2.1, S2.2, FR-007, FR-008)
- [ ] T063 [P] [US2] Write tests in `ui/develop/crop_test.go` for free and fixed ratios, straighten, rotate, flip and reset, then implement `ui/develop/crop.go` (S2.6, FR-049)
- [ ] T064 [P] [US2] Write tests in `ui/develop/history_test.go` for history, undo, before/after and copying, then implement `ui/develop/history.go` and `ui/develop/copy.go` (S2.3, S2.8, FR-008)
- [ ] T065 [P] [US3] Write tests in `ui/develop/conflict_test.go` for rejected saves and for a connection lost during an edit, then implement `ui/develop/conflict.go` (S3.2, S3.4, FR-014)
- [ ] T066 [P] [US4] Add the edit routes and tools from `contracts/use-cases.md`. Test in `tests/parity/edits_test.go` that a conflict returns the current state, that previews save nothing, and that an open UI receives the agent's change (S4.2, S4.3, S4.4, FR-018)
- [ ] T067 **Verifier**: Run the M2.2 checks, including `tests/e2e/conflict_test.go` with two clients and an agent (SC-009)

## M2.3: Detail and Export (Stories 2, 4)

**Goal**: Finish and export a photo. This completes the MVP.

**Independent test**: Phase 2 scenarios in quickstart.md, including killing processes during an export.

**Execution**:

| Step | Lane A | Lane B |
|------|--------|--------|
| 1 | T068 → T069 | T070 → T071 |
| 2 | T072 → T074 | T073 |
| 3 | T075 |  |
| 4 | T076 |  |
| 5 | T077 |  |

T069 and T071 share only `develop/`, which T071 reads and does not change.

- [ ] T068 [P] [US2] Add reference images and tests in `develop/detail_test.go`, then implement sharpening and noise reduction in `develop/detail.go` (S2.7, FR-050)
- [ ] T069 [P] [US2] Write tests in `internal/app/tiles_test.go` for tile seams, unsaved params and cancelling outdated requests, then implement `internal/app/tiles.go` and `ui/develop/zoom.go` (S2.4, S2.7, FR-008)
- [ ] T070 [P] [US2] Write tests in `worker/tests/encode.rs` for JPEG color profile, quality, and metadata: everything kept by default, each group in `contracts/defaults.md` removed alone and combined, `none`, and no removed value left in maker notes. Then implement `worker/src/encode.rs` (FR-060, FR-010)
- [ ] T071 [P] [US2] Write tests in `internal/app/export_test.go` for full resolution, the edit as of the request, name clashes, full disk, cancelling, and restarts of worker and server, then implement `internal/app/export.go` (S2.5, S4.5, FR-010, FR-021, E14, E15, E16)
- [ ] T072 [P] [US2] Implement the export dialog, including metadata choices, and job progress in `ui/develop/export.go`, tested in `ui/develop/export_test.go`. Test the same choices through MCP in `tests/parity/export_test.go` (FR-060, FR-021)
- [ ] T073 [P] [US4] Write `tests/e2e/agent_test.go`: search, preview, edit, preview and export through MCP with no UI, using only the tool descriptions (S4.2, S4.5, SC-008)
- [ ] T074 [P] [US2] Write the Phase 2 E2E journey in `tests/e2e/develop_test.go`, and check in `tests/render/export_test.go` that 1:1 tiles match export pixels before JPEG compression (S2.1, S2.4, S2.5, S2.7)
- [ ] T075 **Verifier**: Run the Phase 2 E2E journeys through `agent-job`, the quickstart scenarios, and measure SC-014 (SC-008, SC-014, SC-007, SC-016)
- [ ] T076 **Reviewer**: Review the complete Phase 2 diff
- [ ] T077 **Owner**: Accept the MVP and record the reference hardware and measured targets in `specs/001-raw-photo-editor/research.md`

## M3.1: Stacks and Dragging (Stories 5, 6, 7)

**Goal**: Group bursts and organize by dragging.

**Independent test**: Auto-stack a shoot, then reorganize it on both clients.

**Execution**:

| Step | Lane A | Lane B |
|------|--------|--------|
| 1 | T078 |  |
| 2 | T079 | T080 |
| 3 | T081 → T082 → T083 | T084 |
| 4 | T085 |  |

- [ ] T078 [US5] Add `stacks` and the stack columns in `internal/catalog/migrations/` (`stack_id` and `stack_position` both null or both set, unique together, deferred to commit). Write tests in `internal/app/stacks_test.go` for create, reorder, cover, split, unstack, stale revisions, joining a second stack, and the last photo. Implement `internal/app/stacks.go` (S5.1, S5.3, FR-032, FR-033, FR-014, E10, E11, E12)
- [ ] T079 [P] [US5] Write tests in `internal/app/autostack_test.go` for time gaps, preview without saving, existing stacks and several folders, then implement `internal/app/autostack.go` (S5.4, FR-032, FR-034)
- [ ] T080 [P] [US5] Extend `internal/catalog/filter.go` with `stacked`, `collapse_stacks` and custom order, tested in `internal/catalog/filter_stack_test.go` (S5.6, FR-040, FR-043)
- [ ] T081 [P] [US5] Write tests in `ui/library/stacks_test.go` for badges, collapsing per client, first match and count, and cover-only actions, then implement `ui/library/stacks.go` (S5.2, S5.5, S5.6, FR-034, FR-045)
- [ ] T082 [P] [US7] Write tests in `ui/library/dragdrop_test.go` for dragging selected and unselected photos, target highlights, Escape, reordering, refused folders and smart collections, and undo, then implement `ui/library/dragdrop.go` (S7.4, S7.5, S7.6, FR-046, E09)
- [ ] T083 [P] [US7] Add menu and keyboard equivalents for every drag action in `ui/library/commands.go`, checked by `ui/library/commands_test.go` (FR-047)
- [ ] T084 [P] [US4] Add the stack routes and tools, with live updates to an open UI tested in `tests/parity/stacks_test.go` (S5.7, FR-018)
- [ ] T085 **Verifier**: Run the M3.1 checks and measure SC-011 (SC-011)

## M3.2: Clean Up (Stories 1, 4)

**Goal**: Remove, delete and restore photos safely.

**Independent test**: Interrupt deletion at every step on a temporary library.

**Execution**:

| Step | Lane A | Lane B |
|------|--------|--------|
| 1 | T086 |  |
| 2 | T087 → T088 → T089 | T092 |
| 3 | T090 | T091 |
| 4 | T093 |  |
| 5 | T094 |  |
| 6 | T095 |  |

All Phase 3 schema changes land before step 2.

- [ ] T086 **Owner**: Confirm that originals are backed up outside Yeuta's reach, before `yeutad` gets write access to them
- [ ] T087 [P] [US1] Write tests in `internal/app/remove_test.go` for removal, rescans and restoring with ratings and edits, then implement `internal/app/remove.go` (S1.5, FR-038)
- [ ] T088 [P] [US1] Write tests in `internal/app/trash_test.go` for interruption at each step, changed or missing files, several copies, name clashes, read-only roots, symlinks, and files copied back, then implement `internal/app/trash.go`, the only code that renames or deletes originals (S1.6, S1.7, FR-004, FR-053, FR-054, E19, E20, E21)
- [ ] T089 [P] [US1] Write tests in `internal/app/audit_test.go` for the record of every removal, deletion, restore and emptying, then complete the records in `internal/app/operations.go` (FR-055)
- [ ] T090 [P] [US1] Write tests in `ui/library/trash_test.go` for separate actions and confirmations with the photo count and number of copies, then implement `ui/library/trash.go` (S1.6, S1.7, FR-054, E19)
- [ ] T091 [P] [US4] Add the removal and trash tools with destructive annotations. Test in `tests/parity/trash_test.go` that filters are refused, changed photos are skipped, and the UI can restore what an agent deleted (S4.6, S4.7, FR-017, FR-019)
- [ ] T092 [P] [US1] Write tests in `internal/app/similar_test.go` with burst and unrelated photos, then implement `internal/app/similar.go` and `ui/library/similar.go`, which never delete (FR-026)
- [ ] T093 [US1] Write the Phase 3 E2E journey in `tests/e2e/cleanup_test.go` on temporary libraries only (S1.5, S1.6, S1.7, S4.6)
- [ ] T094 **Verifier**: Run the Phase 3 E2E journey through `agent-job` and the quickstart scenarios (SC-007, SC-016)
- [ ] T095 **Reviewer**: Review the complete Phase 3 diff

## M4: Color (Story 8)

**Goal**: Calibrated color, lens correction, looks and color controls.

**Independent test**: Measure the color target and lens grid shots.

**Execution**:

| Step | Lane A | Lane B | Lane C |
|------|--------|--------|--------|
| 1 | T096 |  |  |
| 2 | T098 |  |  |
| 3 | T097 | T099 → T100 | T101 |
| 4 | T102 | T103 |  |
| 5 | T104 |  |  |
| 6 | T105 |  |  |

The contact sheet in T097 is rendered when step 3 joins, because it needs T099.

- [ ] T096 [US8] **Owner**: Provide the color target and lens grid shots for the reference set in `YEUTA_SAMPLES`
- [ ] T097 [P] [US8] Build the camera profile, looks and lens data in `equipment/` with a repeatable recipe in `equipment/README.md`. Add the built-in looks from `contracts/looks.md` in `equipment/looks/`, with a contact sheet for the owner to approve (FR-058, FR-022, FR-023)
- [ ] T098 [US8] Extend `develop/params.go` with the Phase 4 groups in `contracts/edit-params.md`, under a new `engine_version`, tested in `develop/params_color_test.go` (FR-052)
- [ ] T099 [P] [US8] Add reference images and tests in `develop/color_test.go`, then implement color profiles, looks (every field in `contracts/looks.md`, and strength 0, 50 and 100), vibrance, saturation, color ranges and curves in `develop/color.go` and the shader (S8.4, FR-022, FR-023, FR-052)
- [ ] T100 [P] [US8] Write tests in `develop/lens_test.go` for residual distortion, vignetting, chromatic aberration and turning each off, then implement `develop/lens.go` and the shader (S8.1, FR-022)
- [ ] T101 [P] [US8] Write tests in `internal/app/calibration_test.go` that old edits keep their calibration until upgraded and that uncalibrated lenses stay editable, then implement `internal/app/calibration.go` (S8.2, S8.3, FR-011)
- [ ] T102 [P] [US8] Write tests in `ui/develop/color_test.go`, then implement the color, curve, look and lens panels in `ui/develop/color.go`, with looks grouped by brand (S8.5, FR-058, S8.1, S8.2, S8.4)
- [ ] T103 [P] [US8] Add `list_looks` and the Phase 4 edit fields to HTTP and MCP, tested in `tests/parity/color_test.go` (FR-020)
- [ ] T104 **Verifier**: Run the Phase 4 checks with `tests/render/target_test.go`, and repeat SC-003 and SC-006 with the new engine (SC-010, SC-007, SC-016)
- [ ] T105 **Reviewer**: Review the complete Phase 4 diff

## M5: HDR and Formats (Story 9)

**Goal**: Merge brackets and export HDR.

**Independent test**: Merge a handheld bracket and view the export on SDR and HDR displays.

**Execution**:

| Step | Lane A | Lane B | Lane C |
|------|--------|--------|--------|
| 1 | T106 → T109 | T107 → T108 | T112 |
| 2 | T110 → T113 | T111 |  |
| 3 | T114 |  |  |
| 4 | T115 |  |  |

T107 uses the worker protocol with a fake worker. The join runs it with the real merge.

- [ ] T106 [P] [US9] Write tests in `worker/tests/merge.rs` for alignment, moving subjects and frames that cannot be aligned, then implement `worker/src/merge.rs` (S9.1, S9.2, FR-024)
- [ ] T107 [P] [US9] Add `photo_sources` in `internal/catalog/migrations/`. Write tests in `internal/app/hdr_test.go` for linked sources, optional stacking, failure without a new photo, and deleted sources, then implement `internal/app/hdr.go` (S9.1, S9.2, FR-024, E22)
- [ ] T108 [P] [US9] Check which bracketing tags real brackets contain. Add `bracket_settings` in `internal/catalog/migrations/`. Write tests in `internal/app/brackets_test.go` for every setting, range and rule in `contracts/bracket-detection.md`, with brackets, ordinary bursts, back-to-back brackets, long exposures and missing metadata, for each `auto_merge` value, for running after an import, for never merging a group twice, and for sources staying unchanged. Implement `internal/app/brackets.go` (S9.3, S9.4, FR-056, FR-057)
- [ ] T109 [P] [US9] Write round-trip tests in `worker/tests/formats.rs`, then add gain-map JPEG, AVIF and JPEG XL to `worker/src/encode.rs` (FR-025)
- [ ] T110 [P] [US9] Implement merging and the new formats in `ui/library/hdr.go` and `ui/develop/export.go`, with routes and tools tested in `tests/parity/hdr_test.go` (FR-020, FR-025)
- [ ] T111 [P] [US9] Write tests in `ui/library/brackets_test.go` for reviewing and changing groups, one-run and saved settings, and reset, then implement `ui/library/brackets.go`. Add the bracket routes and tools, tested in `tests/parity/brackets_test.go` (S9.3, S9.4, FR-056, FR-057)
- [ ] T112 [P] [US9] Spike an HDR viewport in scratch and record the result in `specs/001-raw-photo-editor/research.md`
- [ ] T113 [P] [US9] Where the spike found a supported path, write tests in `ui/develop/hdr_test.go` and implement `ui/develop/hdr.go`. Otherwise show that HDR display is unavailable on this platform (FR-031)
- [ ] T114 **Verifier**: Run the Phase 5 checks, including a manual view on SDR and HDR displays (FR-031, SC-007, SC-016)
- [ ] T115 **Reviewer**: Review the complete Phase 5 diff

## M6: AI (Story 10)

**Goal**: Masks, denoise and search by description, all on the server.

**Independent test**: Mask, denoise and search with outbound network access blocked.

**Execution**:

| Step | Lane A | Lane B | Lane C |
|------|--------|--------|--------|
| 1 | T116 |  |  |
| 2 | T117 |  |  |
| 3 | T118 | T119 | T120 |
| 4 | T121 | T122 |  |
| 5 | T123 |  |  |
| 6 | T124 |  |  |
| 7 | T125 |  |  |

Schema and `EditParams` changes land before step 3.

- [ ] T116 [US10] **Owner**: Approve the models and their code and weight licenses, and provide the noise calibration frames
- [ ] T117 [US10] Write tests in `worker/tests/infer.rs` for model loading, cancellation and memory limits, then implement ONNX Runtime in `worker/src/infer.rs`
- [ ] T118 [P] [US10] Write tests in `internal/app/masks_test.go` and `develop/masks_test.go`, then implement subject, sky and person masks and local adjustments in `internal/app/masks.go`, `develop/masks.go` and the shader (S10.1, FR-027)
- [ ] T119 [P] [US10] Build the reference camera's noise profile in the private equipment directory. Write tests in `internal/app/denoise_test.go` on both sides of the camera's gain change, for reverting, and for cameras without a profile, then implement `internal/app/denoise.go` (S10.2, FR-028)
- [ ] T120 [P] [US10] Add `pgvector` and embeddings. Write tests in `internal/app/describe_test.go` for relevance order on a labeled set, then implement `internal/app/describe.go` and the `description` filter (S10.3, FR-029)
- [ ] T121 [P] [US10] Implement masks, denoise comparison and description search in `ui/develop/masks.go`, `ui/develop/denoise.go` and `ui/library/filterbar.go`, with tests beside them (S10.1, S10.2, S10.3)
- [ ] T122 [P] [US10] Add the Phase 6 routes and tools, tested in `tests/parity/ai_test.go` (S10.3, FR-020)
- [ ] T123 [US10] Write `tests/e2e/ai_test.go`, which runs every AI feature with outbound network access blocked (FR-030)
- [ ] T124 **Verifier**: Run the Phase 6 checks and repeat SC-003 and SC-006 with masks (SC-007, SC-016)
- [ ] T125 **Reviewer**: Review the complete Phase 6 diff

## M7: Final Acceptance

**Goal**: One release whose evidence all comes from the final source.

**Independent test**: Every row of the coverage table passes.

**Execution**:

| Step | Lane A |
|------|--------|
| 1 | T126 → T127 |
| 2 | T128 |
| 3 | T129 |

- [ ] T126 Write user documentation in `README.md`: setup, configuration, backups, network exposure and connecting an agent
- [ ] T127 Remove unused code and spike leftovers, and confirm `just check` covers every package in `justfile`
- [ ] T128 **Verifier**: Run every quickstart scenario, all benchmarks and all E2E journeys on the final source, with originals' checksums compared (SC-007, SC-016)
- [ ] T129 **Reviewer**: Review the complete feature against spec.md and the constitution

## Coverage

Every acceptance scenario, requirement, success criterion and edge case, with the tasks that test or measure it.

### Acceptance scenarios

| Scenario | Tasks |
|----------|-------|
| S1.1 | T019, T041, T048 |
| S1.2 | T019 |
| S1.3 | T023, T048 |
| S1.4 | T029, T043 |
| S1.5 | T087, T093 |
| S1.6 | T088, T090, T093 |
| S1.7 | T088, T090, T093 |
| S2.1 | T062, T074 |
| S2.2 | T062 |
| S2.3 | T059, T064 |
| S2.4 | T069, T074 |
| S2.5 | T071, T074 |
| S2.6 | T063 |
| S2.7 | T068, T069, T074 |
| S2.8 | T061, T064 |
| S3.1 | T039, T048 |
| S3.2 | T059, T065 |
| S3.3 | T056 |
| S3.4 | T039, T065 |
| S4.1 | T036 |
| S4.2 | T066, T073 |
| S4.3 | T066 |
| S4.4 | T059, T066 |
| S4.5 | T071, T073 |
| S4.6 | T091, T093 |
| S4.7 | T091 |
| S4.8 | T034 |
| S5.1 | T078 |
| S5.2 | T081 |
| S5.3 | T078 |
| S5.4 | T079 |
| S5.5 | T081 |
| S5.6 | T080, T081 |
| S5.7 | T084 |
| S6.1 | T027, T044 |
| S6.2 | T027 |
| S6.3 | T027, T044 |
| S6.4 | T044 |
| S6.5 | T031, T044 |
| S7.1 | T042 |
| S7.2 | T042 |
| S7.3 | T045 |
| S7.4 | T082 |
| S7.5 | T082 |
| S7.6 | T082 |
| S7.7 | T046, T048 |
| S7.8 | T030, T045 |
| S8.1 | T100, T102 |
| S8.2 | T101, T102 |
| S8.3 | T101 |
| S8.4 | T099, T102 |
| S8.5 | T097, T099, T102 |
| S9.1 | T106, T107 |
| S9.2 | T106, T107 |
| S9.3 | T108, T111 |
| S9.4 | T108, T111 |
| S10.1 | T118, T121 |
| S10.2 | T119, T121 |
| S10.3 | T120, T121, T122 |

### Functional requirements

| Requirement | Tasks |
|-------------|-------|
| FR-001 | T013 |
| FR-002 | T019, T023 |
| FR-003 | T017, T041 |
| FR-004 | T025, T088 |
| FR-005 | T029, T031, T043 |
| FR-006 | T018 |
| FR-007 | T053, T054, T062 |
| FR-008 | T057, T062, T064, T069 |
| FR-009 | T053, T059 |
| FR-010 | T070, T071 |
| FR-011 | T054, T060, T101 |
| FR-012 | T040, T048 |
| FR-013 | T022 |
| FR-014 | T059, T065, T078 |
| FR-015 | T021 |
| FR-016 | T035 |
| FR-017 | T034, T091 |
| FR-018 | T034, T066, T084 |
| FR-019 | T011, T091 |
| FR-020 | T034, T103, T110, T122 |
| FR-021 | T020, T051, T071, T072 |
| FR-022 | T097, T099, T100 |
| FR-023 | T097, T099 |
| FR-024 | T106, T107 |
| FR-025 | T109, T110 |
| FR-026 | T092 |
| FR-027 | T118 |
| FR-028 | T119 |
| FR-029 | T120 |
| FR-030 | T123 |
| FR-031 | T113, T114 |
| FR-032 | T078, T079 |
| FR-033 | T078 |
| FR-034 | T079, T081 |
| FR-035 | T016 |
| FR-036 | T016, T047 |
| FR-037 | T047, T054 |
| FR-038 | T087 |
| FR-039 | T027 |
| FR-040 | T027, T080 |
| FR-041 | T027 |
| FR-042 | T027, T036 |
| FR-043 | T028, T080 |
| FR-044 | T042 |
| FR-045 | T045, T081 |
| FR-046 | T046, T082 |
| FR-047 | T083 |
| FR-048 | T030 |
| FR-049 | T063 |
| FR-050 | T068 |
| FR-051 | T061 |
| FR-052 | T098, T099 |
| FR-053 | T088 |
| FR-054 | T088, T090 |
| FR-055 | T089 |
| FR-056 | T108, T111 |
| FR-057 | T108, T111 |
| FR-058 | T097, T099, T102 |
| FR-059 | T015, T036 |
| FR-060 | T070, T072 |

### Success criteria

| Criterion | Tasks |
|-----------|-------|
| SC-001 | T026 |
| SC-002 | T033 |
| SC-003 | T058 |
| SC-004 | T055, T058 |
| SC-005 | T049 |
| SC-006 | T056, T058 |
| SC-007 | T025, T049, T075, T094, T104, T114, T124, T128 |
| SC-008 | T073, T075 |
| SC-009 | T059, T067 |
| SC-010 | T104 |
| SC-011 | T085 |
| SC-012 | T016 |
| SC-013 | T049 |
| SC-014 | T075 |
| SC-015 | T049 |
| SC-016 | T034, T049, T075, T094, T104, T114, T124, T128 |

### Edge cases

| Edge case | Tasks |
|-----------|-------|
| E01 Original missing or moved | T019 |
| E02 Same content twice | T018 |
| E03 Corrupt or truncated ARW | T017, T052 |
| E04 Camera without a profile or full Bayer data | T016, T052, T057 |
| E05 Invalid equipment profile | T016 |
| E06 Selected photo leaves the view | T042 |
| E07 Photo stops matching after an edit | T043 |
| E08 Batch fails for some photos | T029, T045 |
| E09 Drop on a folder or smart collection | T082 |
| E10 Stack left with one photo | T078 |
| E11 Photo added to a second stack | T078 |
| E12 Stack member goes missing | T078 |
| E13 No usable embedded preview | T017 |
| E14 Server restarts during a job | T071 |
| E15 Disk full | T011, T023, T071 |
| E16 Export name exists | T071 |
| E17 Agent request for many photos | T029, T037 |
| E18 Path outside the library | T011, T037 |
| E19 Deleted photo has several copies | T088, T090 |
| E20 File cannot be deleted | T088 |
| E21 Deleted file copied back | T088 |
| E22 HDR source deleted | T107 |

## Dependencies

```text
M0 → M1.1 → M1.2 → M1.3 → M1.4 → M2.1 → M2.2 → M2.3 (MVP) → M3.1 → M3.2 ─┐
                                                  ├→ M4 ──────────────────┤
                                                  ├→ M5 ──────────────────┼→ M7
                                                  └→ M6 ──────────────────┘
```

- M3.1 to M6 need only M2.3, apart from optional stacking of HDR merges, which needs M3.1. They still run one at a time, because each ends on frozen, verified source and they share `EditParams`, the shader and the registries.
- S2 and S3 may finish after M1.1 starts, but before M2.1. T009 then confirms their records separately. S1 must finish before M1.4.

| Story | Milestones |
|-------|------------|
| 1 Ingest and cull | M1.1, M1.2, M1.4, M3.2 |
| 2 Develop and export | M2.1, M2.2, M2.3 |
| 3 Web and desktop | M1.1, M1.4, M2.1, M2.2 |
| 4 External agent | M1.3, M2.2, M2.3, M3.1, M3.2 |
| 5 Stacks | M3.1 |
| 6 Filters | M1.2, M1.4, extended in M3.1 |
| 7 Select and organize | M1.2, M1.4, M3.1 |
| 8 Color | M4 |
| 9 HDR | M5 |
| 10 AI | M6 |

## Parallel Work

24 steps have more than one lane. Up to three executors work at once, each in its own worktree.

1. The integrating executor first makes the shared-file changes the lanes need, and the result is committed.
2. Each lane edits only the paths named in its tasks.
3. The integrating executor joins the lanes in order A, B, C, connects them and runs all their checks again.
4. Verification and review read only the integrated, frozen source.

**Shared files**, which lanes never edit: `go.mod`, `go.sum`, `worker/Cargo.toml`, `worker/Cargo.lock`, `flake.nix`, `flake.lock`, `justfile`, `AGENTS.md`, `internal/catalog/migrations/`, `worker/src/main.rs`, `internal/httpapi/server.go`, the tool registry `internal/mcpserver/server.go`, `ui/app.go`, `cmd/yeuta/main.go`, and everything in `specs/`. The same applies to `api/`, `client/`, `develop/params.go` and `develop/shader.go` once they exist. There are two exceptions: the task that first creates one of these files owns it in that step, and a lane may own `develop/params.go` or `develop/shader.go` when no other lane in the step needs it.

Where a task in a lane names a shared file that already exists, the integrator makes that part of the change. New routes and tools go in their own files, and the join registers them.

Each lane uses its own temporary database, ports and scratch directory. Benchmarks and GPU checks run alone. Start fewer lanes if the host is short of memory.

## Implementation Strategy

1. **M0**: settle the risky questions first.
2. **M1.1 to M1.4**: the first usable release, for culling.
3. **M2.1 to M2.3**: the MVP, from card to finished JPEG. Stop here for the owner to use it on a real shoot.
4. **M3.1 to M6**: one release per phase, in the order the owner prefers.
5. **M7**: final acceptance.
