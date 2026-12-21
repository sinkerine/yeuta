# Tasks: Yeuta RAW Photo Library and Editor

**Input**: Design documents from `specs/001-raw-photo-editor/`

**Prerequisites**: [plan.md](./plan.md), [spec.md](./spec.md), [research.md](./research.md), [data-model.md](./data-model.md), [contracts/](./contracts/), [quickstart.md](./quickstart.md)

**Tests**: Required by constitution principle IV. In a task that names a test, write the test first and record its failure before implementing.

**Organization**: By the milestones in plan.md, because the spec delivers several stories across more than one phase. The `[USn]` label ties each task to its story.

## Format: `[ID] [P?] [Story] Description (criteria)`

- **`[P]`**: the task's step has several lanes, which run at the same time in separate worktrees. See Parallel Work.
- **Execution tables**: steps run in order, lanes within a step run together, and `→` is the order within a lane. They take precedence over the order of task numbers.
- **Role**: tasks without a role belong to the executor. **Verifier** and **Reviewer** tasks use separate agents on frozen source. **Owner** tasks need the human.
- **Criteria**: `S1.2` is Story 1, acceptance scenario 2. `E01` to `E29` are the spec's edge cases in order.
- A milestone starts only after the previous one is verified and its entry gate in plan.md is met. The one exception is spikes S2 and S3 (T007, T008), described under Dependencies.
- Use cases marked "Takes a target" in `contracts/use-cases.md` use `internal/app/target.go`, and their tests and parity cases include a folder target with an untouched sibling folder.
- File work is written against `internal/host/`, not SQL. From M2.4 on, each file use case also runs through `yeuta-local` on a laptop folder in its tests, and is refused by the server for files on another computer.
- **Verification order**: before broad suites, race repetitions or benchmarks, check formatting of changed Go files and run `nix develop -c go test -count=1 -run '^(TestBoundaries|TestUseCaseInventory)$' ./tests ./tests/parity`. Resolve failures with targeted reruns first. Lanes test affected packages and consumers; consolidate duplicate checks at integration. Keep independent probes, mandatory repeats and full `nix develop -c just check` before handoff. After repairs repeat affected checks and mandatory gates; broaden if impact is unclear.
- **Recovery**: follow the e2e-roles checkpoint and verification budget. Record each check through the preset's `references/evidence.py` in the run directory outside the checkout. Preserve failed attempts. Reconcile live jobs, source and pending checks before resuming; never count an interrupted attempt as passed.
- **E2E runs once per phase**, in the last verification of that phase (T054, T096, T120, T151) and in final acceptance (T155). Tasks and other milestones run unit, integration, parity and render tests only. After a repair at the end of a phase, only the affected journeys run again.
- **Test files are public or generated, never the owner's** (FR-077). This covers tests, benchmarks, spikes, calibration and contact sheets. Sources are in research.md R21.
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

- [X] T001 Create `flake.nix` with a dev shell for Go 1.27, `git-lfs`, a C/C++ toolchain (for cgo shims in `yeuta-worker`), PostgreSQL 18, Chromium, Firefox, `exiftool`, `just`, the Vulkan loader and the mygo Linux libraries (GTK 4, WebKitGTK). Use the computer's own GPU driver, and require no CUDA or ROCm (FR-074)
- [X] T002 Create `go.mod` with mygo pinned to the `803ebee` pseudo-version and the versions in plan.md, the directory layout from plan.md, and `.gitignore`
- [X] T003 Create the `yeuta-worker` skeleton: `cmd/yeuta-worker/main.go` and `internal/worker/`
- [X] T004 Create `justfile` with the commands in quickstart.md. `check` includes cgo-free builds for `cmd/yeutad` and `cmd/yeuta` (desktop and `js/wasm`), a cgo-free build for `cmd/yeuta-local`, a cgo build for `cmd/yeuta-worker`, and `tests/boundaries_test.go`, which fails if anything outside `ui/` and `cmd/yeuta/` imports mygo, if `develop/` performs I/O, or if `cmd/yeutad`, `cmd/yeuta-local` or `cmd/yeuta` imports `internal/worker`. Add `private.example.toml` and a check that no tracked file contains a value from the private file described in `contracts/configuration.md`. Add `just fixtures`, which fetches the files in `tests/fixtures/manifest.json` from Git LFS and rejects a wrong checksum, and a check that every file in `tests/fixtures/files/` is stored in Git LFS and has an entry with source, license and checksum, and that tests open photos only from the fixture or temporary folders (FR-077)
- [X] T005 Create root `AGENTS.md` with scratch paths, checks, the rule that E2E runs only at the end of each phase, the rule that test files are public or generated and never the owner's (FR-077), the rule that private paths and hosts stay out of the repository, and the approved `yeuta-fullstack` declaration copied exactly from plan.md
- [X] T006 [P] Spike S1 in scratch: box selection, `Reorder`, cell `DragFrom`, and the capture-phase web drop with 5 GB of files, on Linux desktop, Chromium and Firefox. Record results in `specs/001-raw-photo-editor/research.md`
- [X] T007 Spike S2 in scratch: shader frame time, input-to-display time the 256 px histogram and the color difference from the Go engine on native Linux, Chromium and Firefox, on an NVIDIA computer. Record results in `specs/001-raw-photo-editor/research.md`
- [X] T008 [P] Spike S3 in scratch: decode the public lossless L and uncompressed ARW files in research.md R21 with LibRaw. Record support, timing and embedded preview sizes in `specs/001-raw-photo-editor/research.md`
- [X] T009 **Verifier**: Run `just check` from a clean checkout and confirm each spike record against its evidence
- [ ] T010 **Owner**: Decide how to proceed on any spike that failed, before the milestone that depends on it

## M1.1: Catalog and Ingest (Stories 1, 3)

**Goal**: Photos added to a folder or uploaded appear in one catalog.

**Independent test**: Add 1,000 files, including duplicates, a truncated file and one still being copied, then restart the server.

**Execution**:

| Step | Lane A | Lane B | Lane C |
|------|--------|--------|--------|
| 1 | T011 | T014 → T013 | T015 → T016 → T012 |
| 2 | T017 | T018 → T019 | T021 → T022 |
| 3 | T020 | T023 | T024 |
| 4 | T025 → T026 → T027 |  |  |
| 5 | T028 |  |  |

Using the queue for scans and hashing (T021) is connected when T020 joins.

- [X] T011 [P] Write tests in `internal/storage/storage_test.go` for root confinement, symlinks leaving a root, atomic writes and a full disk, then implement `internal/storage/` (E15, E18, FR-019)
- [X] T012 [P] Write tests in `cmd/yeutad/config_test.go` for `contracts/configuration.md` (unknown keys, overlapping paths, exactly one upload target), then implement `cmd/yeutad/config.go`
- [X] T013 [P] Write migration and constraint tests in `internal/catalog/schema_test.go`, then add `internal/catalog/migrations/` for the Phase 1 tables in data-model.md: `rating` 0 to 5; `flag` `none`, `pick`, `reject`; `color_label` `none`, `red`, `yellow`, `green`, `blue`, `purple`; `content_hash` unique and null until computed; `(root_id, rel_path)` unique; `computers` with the server as the first row; root names unique across computers; `applied_changes` (FR-001)
- [X] T014 [P] Create `tests/testdb/testdb.go`, which starts a temporary PostgreSQL 18 in scratch, and `tests/fixtures/`, which generates synthetic ARW-like files, large imports made from the public files with changed metadata and content, bursts and brackets with known exposure, shift and movement, and a 100,000-photo catalog (FR-077)
- [X] T015 [P] Define shared request, result, filter and error types in `api/` from `contracts/use-cases.md` and `contracts/filter.md`. Define defaults once in `api/defaults.go` from `contracts/defaults.md`, adding each phase's values with its features, tested in `api/defaults_test.go` (FR-059)
- [X] T016 [P] Define in `internal/host/host.go` what file work needs from the catalog, with a fake in `internal/host/hosttest/`, so scanning, rendering, exports and file operations can run on the server or a laptop. Add a check to `tests/boundaries_test.go` that this code does not import `internal/catalog` (FR-068)
- [X] T017 [P] [US1] Write tests in `internal/equipment/equipment_test.go` for matching, ambiguity, invalid files, last valid version and re-matching, including a synthetic camera and lens added only through files. Implement `internal/equipment/` and add the camera and lens profiles listed in research.md R14 in `equipment/` (FR-035, FR-036, SC-012, E04, E05)
- [X] T018 [P] [US1] Write tests in `internal/ingest/arw_test.go` for EXIF, embedded previews, missing previews, and corrupt and truncated files, then implement `internal/ingest/arw.go` and thumbnails in `internal/ingest/thumbnail.go` (FR-003, E03, E13)
- [X] T019 [P] [US1] Write tests in `internal/ingest/identity_test.go` for `quick_key` and `content_hash`: duplicates at two paths, the same file uploaded twice, two identical files arriving together, and moved files. Implement `internal/ingest/identity.go` (FR-006, E02)
- [X] T020 [P] [US1] Write tests in `internal/ingest/watch_test.go` for partial, paused and interrupted copies, files whose RAW data is missing or still empty at the end, missed events, rescans, unmounted roots and relinking, then implement `internal/ingest/watch.go` (S1.1, S1.2, FR-002, E01, E27)
- [X] T021 [P] [US1] Write tests in `internal/jobs/queue_test.go` for leases, retries up to 3 attempts, cancellation and restart, then implement `internal/jobs/queue.go` and use it for scans and hashing (FR-021)
- [X] T022 [P] [US3] Write tests in `internal/httpapi/security_test.go` for foreign, missing and allowed `Host` and `Origin` on API, event, upload, `/mcp` and static routes, then implement `internal/httpapi/security.go` and `internal/httpapi/server.go` (FR-015)
- [X] T023 [P] [US3] Write tests in `internal/httpapi/events_test.go` for delivery to two clients, reconnecting, and batches larger than one `NOTIFY` payload, then implement `internal/catalog/notify.go` and `internal/httpapi/events.go` (FR-013)
- [X] T024 [P] [US1] Write tests in `internal/app/upload_test.go` for streaming, cancelled, duplicate and disk-full uploads, then implement `internal/app/upload.go` and `internal/httpapi/upload.go` (S1.3, FR-002, E15)
- [X] T025 [US1] Implement folder, equipment, job and photo reads in `internal/app/` with routes in `internal/httpapi/`, tested in `internal/app/library_test.go`
- [X] T026 Add the original-checksum guard in `tests/originals/originals.go` and use it in every integration and E2E suite (FR-004, SC-007)
- [X] T027 Create the benchmark harness in `tests/bench/bench.go`, which records hardware, percentiles and pass or fail against a target, and the SC-001 benchmark in `tests/bench/ingest_test.go`. Connect both to `just bench` (SC-001)
- [X] T028 **Verifier**: Run the M1.1 checks and measure SC-001 with `just bench` (SC-001)

## M1.2: Find and Organize (Stories 1, 6, 7)

**Goal**: Filters, tags, collections and undoable batches, through the API.

**Independent test**: Run the filter cases and consecutive undos against a known catalog.

**Execution**:

| Step | Lane A | Lane B |
|------|--------|--------|
| 1 | T029 → T030 | T031 |
| 2 | T032 → T033 → T034 → T035 → T036 |  |
| 3 | T037 |  |

- [X] T029 [P] [US6] Write table tests in `internal/catalog/filter_test.go` for every field in `contracts/filter.md` alone and combined, ranges, text and filter values, then implement `internal/catalog/filter.go` (S6.1, S6.2, S6.3, FR-039, FR-040, FR-041, FR-042)
- [X] T030 [P] [US6] Write tests in `internal/catalog/sort_test.go` for each Phase 1 sort in both directions with ties, then implement `internal/catalog/sort.go` (FR-043)
- [X] T031 [P] [US7] Write tests in `internal/app/operations_test.go` for consecutive undo, redo, one operation spanning several requests, photos changed elsewhere, and the same `change_id` sent twice, also at the same time, then implement `internal/app/operations.go` (S7.8, FR-048)
- [X] T032 [US7] Write tests in `internal/app/target_test.go` for every rule in `contracts/targets.md`: a missing target, one folder beside a similarly named one, subfolders on and off, a narrowing filter, the direct and job responses, photos with copies in two folders, photos added after the request, the photo limit, and `dry_run` changing nothing. Implement `internal/app/target.go` (S4.9, S7.9, FR-061, FR-062)
- [X] T033 [US1] Write tests in `internal/app/photos_test.go` for rating, flag, label and tag updates, partial failures and the 1,000-photo limit, then implement `internal/app/photos.go` (S1.4, FR-005, E08, E17)
- [X] T034 [US6] Write tests in `internal/app/collections_test.go` for manual and smart collections that stay current, and for the affected count before renaming, merging or deleting a tag, then implement `internal/app/collections.go` and `internal/app/tags.go` (S6.5, FR-005)
- [X] T035 [US6] Add the routes for this milestone in `internal/httpapi/`, with conflict and validation tests in `internal/httpapi/organize_test.go`
- [X] T036 Write benchmarks in `tests/bench/catalog_test.go` for filter changes on 100,000 photos and for rating and tagging 1,000 photos (SC-002, SC-013)
- [X] T037 **Verifier**: Run the M1.2 checks and measure SC-002 and the server part of SC-013 with `just bench` (SC-002)

## M1.3: Agent Access (Story 4)

**Goal**: An external agent can do everything Phase 1 offers.

**Independent test**: A standard MCP client finds, tags and undoes with no UI open.

**Execution**:

| Step | Lane A |
|------|--------|
| 1 | T038 → T039 → T040 → T041 |
| 2 | T042 |

T039 is written first in its failing state, and T040 makes it pass, so the step is committed once at the end.

- [X] T038 [US4] Write tests in `internal/mcpserver/server_test.go` with clients on `2026-07-28` and `2025-11-25`, then implement the stateless `/mcp` endpoint in `internal/mcpserver/server.go` (FR-016)
- [X] T039 [US4] Write `tests/parity/parity_test.go`: every use case in `internal/app` has a route, a tool and a test case that runs through both. It must fail for a deliberately unmapped use case (S4.8, FR-017, FR-018, FR-020, SC-016)
- [X] T040 [US4] Implement the Phase 1 tools from `contracts/use-cases.md` in `internal/mcpserver/`, with units, ranges and defaults in every schema, checked against `api/defaults.go`, and compare search results with HTTP in `tests/parity/search_test.go` (S4.1, FR-042, FR-059)
- [X] T041 [US4] Write tests in `internal/mcpserver/limits_test.go` for batch limits, per-photo results, paths outside the library, and processing one folder through each tool that takes a target while its siblings stay unchanged (S4.9, FR-061, FR-062, E17, E18)
- [X] T042 **Verifier**: Run the M1.3 checks

## M1.4: Library UI (Stories 1, 3, 6, 7)

**Goal**: Cull a shoot on web or desktop.

**Independent test**: Phase 1 scenarios in quickstart.md on both clients.

**Execution**:

| Step | Lane A | Lane B |
|------|--------|--------|
| 1 | T043 → T044 |  |
| 2 | T045 → T046 | T048 → T051 |
| 3 | T047 | T049 → T050 |
| 4 | T052 → T053 |  |
| 5 | T054 |  |
| 6 | T054a |  |
| 7 | T055 |  |

- [X] T043 [US3] Write tests in `client/client_test.go` for errors, event reconnecting and refetching, then implement `client/` (S3.1, S3.4)
- [X] T044 [US1] Create the client shell in `cmd/yeuta/main.go` and `ui/app.go`, and serve the web build from `internal/httpapi/static.go` (FR-012)
- [X] T045 [P] [US1] Write `ui.Tester` tests in `ui/library/grid_test.go`, then implement the virtualized grid and thumbnail cache in `ui/library/grid.go` (S1.1, FR-003)
- [X] T046 [P] [US7] Write tests in `ui/library/selection_test.go` for click, toggle, range, Shift with arrows, box, select all, invert, clear, off-screen photos, the active photo, and photos leaving the filter, then implement `ui/library/selection.go` using the S1 result (S7.1, S7.2, FR-044, E06)
- [X] T047 [P] [US1] Write tests in `ui/library/culling_test.go` for keyboard rating, flags and labels, immediate display, rollback on failure, and the grid not jumping after an edit, then implement `ui/library/culling.go` (S1.4, FR-005, E07)
- [X] T048 [P] [US6] Write tests in `ui/library/filterbar_test.go` for combining, turning off and on, clearing, counts and saving as a smart collection, then implement `ui/library/filterbar.go` (S6.1, S6.3, S6.4, S6.5)
- [X] T049 [P] [US7] Write tests in `ui/library/batch_test.go` for batch actions, folder actions with and without subfolders, the affected count, failures listed, undo and redo, then implement `ui/library/batch.go` and `ui/library/sidebar.go` (S7.3, S7.8, S7.9, FR-045, FR-062, E08)
- [X] T050 [P] [US7] Write tests in `ui/library/upload_test.go` for drops on the grid and on a manual collection, then implement `ui/library/upload.go`, the desktop path in `cmd/yeuta/drop_desktop.go` and the web listener in `cmd/yeuta/drop_js.go` (S7.7, FR-046)
- [X] T051 [P] [US1] Implement views for folders, equipment errors, missing calibration, choosing or clearing a lens profile override, jobs and photo details in `ui/library/details.go`, tested in `ui/library/details_test.go` (FR-036, FR-037)
- [X] T052 Write benchmarks in `tests/bench/library_test.go` for a change reaching other clients, batch actions from the UI, and selecting all of 100,000 photos (SC-005, SC-013, SC-015)
- [X] T053 [US1] Write the Phase 1 E2E journey in `tests/e2e/library_test.go`: desktop build, web and MCP client, including a server restart and a 5 GB web drop (S1.1, S1.3, S3.1, S7.7, FR-012)
- [X] T054 **Verifier**: Run the Phase 1 E2E journey through `agent-job`, the quickstart scenarios, and measure SC-005, SC-013 and SC-015 (SC-005, SC-013, SC-015, SC-007, SC-016)
- [X] T054a Create `Dockerfile` and `.dockerignore` at the repository root to build the `yeutad` service (including the `js/wasm` web build) from the local repository with `CGO_ENABLED=0`, and verify the image builds and starts `yeutad`
- [X] T055 **Reviewer**: Review the complete Phase 1 diff

## M2.1: Decode and Render (Stories 2, 3)

**Goal**: Open a photo and see it drawn by the GPU.

**Independent test**: Compare Go and shader output, then open uncached photos on each client.

**Execution**:

| Step | Lane A | Lane B |
|------|--------|--------|
| 1 | T056 → T057 | T058 → T059 |
| 2 | T060 | T061 |
| 3 | T062 → T063 |  |
| 4 | T064 |  |

- [ ] T056 [P] Write tests in `internal/jobs/worker_test.go` for the framing, version mismatch, cancel, deadline and crash cases in `contracts/worker-protocol.md`, then implement `internal/jobs/worker.go` and `internal/worker/protocol.go` (FR-021)
- [ ] T057 [P] [US2] Write tests in `internal/worker/decode_test.go` with the public ARW files, truncated files and files without full Bayer data, then implement `internal/worker/decode.go` and the LibRaw shim in `internal/worker/shim/` (E03, E04)
- [ ] T058 [P] [US2] Write tests in `develop/params_test.go` for every Phase 2 range and default in `contracts/edit-params.md`, unknown fields and merging, then implement `develop/params.go` (FR-007, FR-009)
- [ ] T059 [P] [US2] Create reference images in `tests/render/reference/` and tests in `develop/engine_test.go`, then implement the pipeline for light controls and geometry in `develop/engine.go` and `develop/tone.go` (FR-007, FR-011, FR-037)
- [ ] T060 [P] [US2] Write tests in `internal/app/proxy_test.go` for the proxy format at 512, 1024 and 2048 px, cache keys, cancellation and cache eviction, then implement `internal/app/proxy.go` (SC-004)
- [ ] T061 [P] [US3] Write `tests/render/compare_test.go`, which compares the shader on native and browser GPUs with the Go engine, also on Mesa's software Vulkan driver, and records the GPU and driver, then implement `develop/shader.go` and `ui/develop/viewport.go` (S3.3, SC-006, FR-074)
- [ ] T062 [US2] Implement opening a photo in `ui/develop/view.go` (embedded preview, then 512, 1024 and 2048 px, editable from the first, stopping at the size needed and canceled when another photo is opened), disabled Develop with its reason, and reduced-size CPU rendering when there is no GPU or the GPU fails while in use, with the GPU or CPU in use named in the details, tested in `ui/develop/view_test.go` (E04, FR-008, FR-071, FR-074)
- [ ] T063 Write benchmarks in `tests/bench/develop_test.go` for input-to-display time on desktop and browsers, and for opening uncached photos (SC-003, SC-004)
- [ ] T064 **Verifier**: Run the M2.1 checks and measure SC-003, SC-004 and SC-006 on desktop, Chromium and Firefox on an NVIDIA computer, and once with the GPU turned off (SC-003, SC-004, SC-006, FR-074)

## M2.2: Edit (Stories 2, 3, 4)

**Goal**: Adjust, crop, undo and copy edits without losing any.

**Independent test**: Two clients and an agent save to the same photo at once.

**Execution**:

| Step | Lane A | Lane B |
|------|--------|--------|
| 1 | T065 → T066 → T067 | T068 → T069 |
| 2 | T070 → T071 | T072 |
| 3 | T073 |  |
| 4 | T074 |  |

T068 and T069 use the request types and a fake client. The join runs them against the real server.

- [ ] T065 [P] [US2] Add `edits`, `edit_history` and `calibrations` in `internal/catalog/migrations/`. Write tests in `internal/app/edits_test.go` for stale and concurrent saves, revert, and source and time in history, then implement `internal/app/edits.go` (S2.3, S3.2, S4.4, FR-009, FR-014, SC-009)
- [ ] T066 [P] [US2] Write tests in `internal/app/upgrade_test.go` proving that an edit on an old engine version keeps its output until upgraded, then implement `internal/app/upgrade.go` (FR-011)
- [ ] T067 [P] [US2] Write tests in `internal/app/copy_test.go` for chosen groups, crop left out by default, one history entry per photo, and undo, then implement `internal/app/copy.go` (S2.8, FR-051)
- [ ] T068 [P] [US2] Write tests in `ui/develop/light_test.go` for live drags and exactly one save per drag, then implement the sliders in `ui/develop/light.go` and histogram in `develop/histogram.go` and `ui/develop/histogram.go` (S2.1, S2.2, FR-007, FR-008)
- [ ] T069 [P] [US2] Write tests in `ui/develop/crop_test.go` for free and fixed ratios, straighten, rotate, flip and reset, then implement `ui/develop/crop.go` (S2.6, FR-049)
- [ ] T070 [P] [US2] Write tests in `ui/develop/history_test.go` for history, undo, before/after, copying, and offering to upgrade an edit made with an older engine or calibration, then implement `ui/develop/history.go` and `ui/develop/copy.go` (S2.3, S2.8, FR-008)
- [ ] T071 [P] [US3] Write tests in `ui/develop/conflict_test.go` for rejected saves and for a connection lost during an edit, then implement `ui/develop/conflict.go` (S3.2, S3.4, FR-014)
- [ ] T072 [P] [US4] Add the edit routes and tools from `contracts/use-cases.md`. Test in `tests/parity/edits_test.go` that a conflict returns the current state, that previews save nothing, and that an open UI receives the agent's change (S4.2, S4.3, S4.4, FR-018)
- [ ] T073 [US3] Write the concurrent-edit journey in `tests/e2e/conflict_test.go`: two clients and an agent save to one photo at once and no saved edit is lost (S3.2, S4.4, SC-009)
- [ ] T074 **Verifier**: Run the M2.2 checks, without E2E

## M2.3: Detail and Export (Stories 2, 4)

**Goal**: Finish and export a photo.

**Independent test**: Phase 2 scenarios in quickstart.md, including killing processes during an export.

**Execution**:

| Step | Lane A | Lane B |
|------|--------|--------|
| 1 | T075 → T076 | T077 → T078 |
| 2 | T079 → T081 | T080 |
| 3 | T082 |  |
| 4 | T083 |  |

T076 and T078 share only `develop/`, which T078 reads and does not change.

- [ ] T075 [P] [US2] Add reference images and tests in `develop/detail_test.go`, then implement sharpening and noise reduction in `develop/detail.go` (S2.7, FR-050)
- [ ] T076 [P] [US2] Write tests in `internal/app/tiles_test.go` for tile seams, unsaved params and cancelling outdated requests, then implement `internal/app/tiles.go` and `ui/develop/zoom.go` (S2.4, S2.7, FR-008)
- [ ] T077 [P] [US2] Write tests in `internal/worker/encode_test.go` for JPEG color profile, quality, and metadata: everything kept by default, each group in `contracts/defaults.md` removed alone and combined, `none`, and no removed value left in maker notes. Then implement `internal/worker/encode.go` (FR-060, FR-010)
- [ ] T078 [P] [US2] Write tests in `internal/app/export_test.go` for full resolution, the edit as of the request, name clashes, full disk, cancelling, and restarts of worker and server, then implement `internal/app/export.go` (S2.5, S4.5, FR-010, FR-021, E14, E15, E16)
- [ ] T079 [P] [US2] Implement the export dialog, including metadata choices, and job progress in `ui/develop/export.go`, tested in `ui/develop/export_test.go`. Test the same choices through MCP in `tests/parity/export_test.go` (FR-060, FR-021)
- [ ] T080 [P] [US4] Write `tests/e2e/agent_test.go`: search, preview, edit, preview and export through MCP with no UI, using only the tool descriptions (S4.2, S4.5, SC-008)
- [ ] T081 [P] [US2] Write the Phase 2 E2E journey in `tests/e2e/develop_test.go`, and check in `tests/render/export_test.go` that 1:1 tiles match export pixels before JPEG compression (S2.1, S2.4, S2.5, S2.7)
- [ ] T082 Write benchmarks in `tests/bench/detail_test.go` for sharpening and noise reduction changes at 1:1 (SC-014)
- [ ] T083 **Verifier**: Run the M2.3 checks without E2E, and measure SC-014 (SC-014, SC-007, SC-016)

## M2.4: Travel (Story 11)

**Goal**: Cull, edit and export on a laptop over a slow connection, in the app or with an agent. This completes the MVP.

**Independent test**: The travel scenarios in quickstart.md, with the connection limited and cut.

**Execution**:

| Step | Lane A | Lane B |
|------|--------|--------|
| 1 | T084 |  |
| 2 | T085 → T086 → T087 | T088 → T089 |
| 3 | T090 → T091 | T092 |
| 4 | T093 → T094 → T095 |  |
| 5 | T096 |  |
| 6 | T097 |  |
| 7 | T098 |  |

T092 uses a fake `yeuta-local`. The join runs it against the real one.

- [ ] T084 [US11] Copy the approved `yeuta-travel` declaration from plan.md into the root `AGENTS.md`, and add the systemd user service in `packaging/yeuta-local.service` with its package in `flake.nix`
- [ ] T085 [P] [US11] Write tests in `cmd/yeuta-local/config_test.go` for `local.toml` (unknown keys, an address other than loopback, names used by another computer, a root on a network mount) and for a second instance being refused, then implement `cmd/yeuta-local/main.go` and `cmd/yeuta-local/config.go`, reusing `internal/httpapi/security.go` (FR-072)
- [ ] T086 [P] [US11] Write tests in `internal/local/buffer_test.go` for storing before showing, order, restarts, the fixed retry schedule, a lost confirmation, several edits of one photo, a conflict holding back only that photo, resolving or discarding it, reserved IDs, rating, editing and undoing a photo before it is registered, moving its changes when the server already has the content, and sending 1,000 changes in batches with one result each. Implement the SQLite buffer in `internal/local/buffer.go` (S11.3, S11.4, FR-069)
- [ ] T087 [P] [US11] Write tests in `internal/local/forward_test.go` for forwarding catalog use cases and events, cached reads while disconnected, ratings reaching the server before 1,000 waiting thumbnails, direct answers while connected and `waiting` otherwise, and differing versions, then implement `internal/local/forward.go` and `internal/local/cache.go` (FR-069, FR-071, E29)
- [ ] T088 [P] [US11] Write tests in `internal/app/computers_test.go` for registering a computer and its roots, reserving ID blocks, reporting new and vanished files, the `location` filter and folder summaries, and refusing file work on another computer's files, then implement `internal/app/computers.go` and its routes in `internal/httpapi/computers.go` (FR-067, FR-070, FR-072, E26, E28)
- [ ] T089 [P] [US11] Write tests in `internal/ingest/relink_test.go` for files copied to a watched server folder: equal content, the same name with other content, a copy that is still incomplete, a laptop file gone before its fingerprint was sent, and ratings, edits, tags and collections kept. Implement `internal/ingest/relink.go` (S11.5, FR-006, FR-070, E27)
- [ ] T090 [P] [US11] Write tests in `internal/local/files_test.go` for scanning laptop folders, what is sent to the server, and files removed, then implement `internal/local/files.go` on top of `internal/ingest/` (S11.1, FR-067, E26)
- [ ] T091 [P] [US11] Write tests in `internal/local/render_test.go` for proxies, 1:1 tiles, agent previews and exports of laptop files without a request to the server for image data, exporting while disconnected, a photo on both computers, and requests covering both computers. Implement `internal/local/render.go` and `internal/local/split.go` with the shared file work and the bundled worker (S11.2, FR-010, FR-068)
- [ ] T092 [P] [US11] Write tests in `ui/library/location_test.go` and `ui/develop/waiting_test.go` for where each photo is, folder summaries, the "Adding" group, the number of waiting changes, resolving a conflict, Develop refused for a file on another computer, and reporting the selection and showing photos on request. Implement `ui/library/location.go`, `ui/develop/waiting.go` and `ui/appstate.go`, and connect the desktop app to `yeuta-local` in `cmd/yeuta/main.go` (S11.3, S11.4, S11.6, S11.8, FR-070, FR-071, FR-073, E28)
- [ ] T093 [US11] Write `tests/parity/local_test.go`, which runs every parity case through the laptop's `/mcp` as well, covers the four tools that exist only there, and refuses connections from another computer. Implement `internal/local/mcp.go` (S11.7, S11.8, FR-017, FR-020, FR-072, FR-073)
- [ ] T094 [US11] Write `tests/travel/link.go`, a proxy that limits and cuts the connection and counts bytes, and benchmarks in `tests/bench/travel_test.go` (SC-017, SC-018)
- [ ] T095 [US11] Write the travel journey in `tests/e2e/travel_test.go`: import, cull, edit and export on the laptop with the connection cut at random, once through the desktop app and once through the local agent, then an ordinary file copy to the server and removal from the laptop (S11.1, S11.2, S11.3, S11.5, S11.6, S11.7, SC-019)
- [ ] T096 **Verifier**: Run all Phase 2 E2E journeys through `agent-job` (`conflict_test.go`, `agent_test.go`, `develop_test.go` and `travel_test.go` in `tests/e2e/`), the Phase 2 and travel scenarios, and the Phase 1 desktop scenarios through `yeuta-local`, and measure SC-005, SC-013 and SC-015 on the desktop again, and SC-017 and SC-018 (SC-005, SC-008, SC-009, SC-013, SC-015, SC-017, SC-018, SC-019, SC-007, SC-016)
- [ ] T097 **Reviewer**: Review the complete Phase 2 diff
- [ ] T098 **Owner**: Try editing on the AMD laptop with the steps in quickstart.md, accept the MVP, and record the reference hardware and measured targets in `specs/001-raw-photo-editor/research.md`

## M3.1: Stacks and Dragging (Stories 5, 6, 7)

**Goal**: Group bursts and organize by dragging.

**Independent test**: Auto-stack a shoot, then reorganize it on both clients.

**Execution**:

| Step | Lane A | Lane B |
|------|--------|--------|
| 1 | T099 |  |
| 2 | T100 | T101 |
| 3 | T102 → T103 → T104 | T105 |
| 4 | T106 |  |
| 5 | T107 |  |

- [ ] T099 [US5] Add `stacks` and the stack columns in `internal/catalog/migrations/` (`stack_id` and `stack_position` both null or both set, unique together, deferred to commit). Write tests in `internal/app/stacks_test.go` for create, reorder, cover, split, unstack, stale revisions, joining a second stack, the last photo, and a member whose original goes missing. Implement `internal/app/stacks.go` (S5.1, S5.3, FR-032, FR-033, FR-014, E10, E11, E12)
- [ ] T100 [P] [US5] Write tests in `internal/app/autostack_test.go` for time gaps, preview without saving, existing stacks and several folders, then implement `internal/app/autostack.go` (S5.4, FR-032, FR-034)
- [ ] T101 [P] [US5] Extend `internal/catalog/filter.go` with `stacked`, `collapse_stacks` and custom order, tested in `internal/catalog/filter_stack_test.go` (S5.6, FR-040, FR-043)
- [ ] T102 [P] [US5] Write tests in `ui/library/stacks_test.go` for badges, collapsing per client, first match and count, cover-only actions, and previewing auto-stack groups with an adjustable time gap before applying, then implement `ui/library/stacks.go` (S5.2, S5.4, S5.5, S5.6, FR-034, FR-045)
- [ ] T103 [P] [US7] Write tests in `ui/library/dragdrop_test.go` for dragging selected and unselected photos, target highlights, Escape, reordering, refused smart collections, folders not yet accepted, and undo, then implement `ui/library/dragdrop.go` (S7.4, S7.5, S7.6, FR-046, E09)
- [ ] T104 [P] [US7] Add menu and keyboard equivalents for every drag action in `ui/library/commands.go`, checked by `ui/library/commands_test.go` (FR-047)
- [ ] T105 [P] [US4] Add the stack routes and tools, with live updates to an open UI tested in `tests/parity/stacks_test.go` (S5.7, FR-018)
- [ ] T106 Write benchmarks in `tests/bench/stacks_test.go` for collapsing and expanding stacks among 100,000 photos and for dropping 1,000 photos on a collection and on a tag (SC-011, SC-013)
- [ ] T107 **Verifier**: Run the M3.1 checks, and measure SC-011 and dropping 1,000 photos for SC-013 (SC-011, SC-013)

## M3.2: Move and Clean Up (Stories 1, 4, 7)

**Goal**: Move, remove, delete and restore photos safely.

**Independent test**: Interrupt moves and deletion at every step on a temporary library.

**Execution**:

| Step | Lane A | Lane B |
|------|--------|--------|
| 1 | T108 |  |
| 2 | T109 → T110 → T111 → T112 → T113 | T118 |
| 3 | T114 → T115 | T116 → T117 |
| 4 | T119 |  |
| 5 | T120 |  |
| 6 | T121 |  |

All Phase 3 schema changes land before step 2.

- [ ] T108 **Owner**: Confirm that originals are backed up outside Yeuta's reach, before `yeutad` gets write access to them
- [ ] T109 [P] [US1] Write tests in `internal/app/remove_test.go` for removal, rescans and restoring with ratings and edits, then implement `internal/app/remove.go` (S1.5, FR-038)
- [ ] T110 [P] [US1] Write tests in `internal/app/trash_test.go` for interruption at each step, changed or missing files, several copies, name clashes, read-only roots, symlinks, and files copied back, which stay in the trash and are marked until restored on request, then implement `internal/storage/relocate.go` and `internal/app/trash.go`. Cover laptop folders through `yeuta-local`, refusal while disconnected, companion files going to the trash and back, and the rest of a stack staying. Only `trash.go`, `move.go` and `move_folder.go` may rename or delete originals, all through `relocate.go` (S1.6, S1.7, FR-004, FR-053, FR-054, FR-066, E19, E20, E21)
- [ ] T111 [P] [US7] Write tests in `internal/app/move_test.go` for the `move_photos` rules in `contracts/moving.md`: laptop folders through `yeuta-local`, refusal between computers and while disconnected, whole stacks and `include_stacks` off, companion files moved and renamed together or shared by two originals, moves within and between filesystems, interruption at each step, a full disk, a corrupted copy, name clashes, several copies, read-only roots, symlinks, a folder target without a filter refused, folder filters and search showing the new location at once, edits, stacks and collections kept, the watcher not seeing a new or missing file, and undo. Implement `internal/app/move.go` (S7.10, S4.10, FR-004, FR-063, FR-064, FR-066, E23, E24, E25)
- [ ] T112 [P] [US7] Write tests in `internal/app/move_folder_test.go` for the `move_folder` rules in `contracts/moving.md`: laptop folders through `yeuta-local`, refusal between computers and while disconnected, subfolders, uncataloged files and symlinks, renaming, an existing destination, a destination inside the source, removed, trashed and missing photos, watched folders and saved filters following the path, all or nothing when interrupted at each step or copying fails, files that change or appear during a copy, and undo. Implement `internal/app/move_folder.go` (S7.11, S4.10, FR-004, FR-064, FR-065, E24, E25)
- [ ] T113 [P] [US1] Write tests in `internal/app/audit_test.go` for the record of every move, removal, deletion, restore and emptying, then complete the records in `internal/app/operations.go` (FR-055)
- [ ] T114 [P] [US1] Write tests in `ui/library/trash_test.go` for separate actions and confirmations with the number of photos, copies and companion files, and for offering to restore reappeared photos without doing so itself, then implement `ui/library/trash.go` (S1.6, S1.7, FR-054, FR-066, E19, E21)
- [ ] T115 [P] [US7] Write tests in `ui/library/move_test.go` for dragging photos or a folder onto a folder in the sidebar, the "Move folder" and "Rename folder" actions, whole stacks and "Only selected photos", the count of photos and files and the destination shown while dragging, Escape, the "Move to folder" menu action with creating a folder, skipped files listed, undo, and a second client updating. Implement `ui/library/move.go` and accept folders as drop targets in `ui/library/dragdrop.go` (S7.5, S7.10, S7.11, FR-046, FR-047, FR-063, FR-065)
- [ ] T116 [P] [US4] Add the removal and trash tools with destructive annotations. Test in `tests/parity/trash_test.go` that filters are refused, changed photos are skipped, and the UI can restore what an agent deleted (S4.6, S4.7, FR-017, FR-019)
- [ ] T117 [P] [US4] Add the `move_photos` and `move_folder` routes and tools. Test in `tests/parity/move_test.go` with a whole folder, explicit photos, and a filtered folder: dry run, stacks and companion files included, an untouched sibling folder, destinations outside the library refused, and the same catalog result as the UI (S4.10, FR-017, FR-019, FR-061, FR-063, FR-064, FR-065)
- [ ] T118 [P] [US1] Write tests in `internal/app/similar_test.go` with burst and unrelated photos, then implement `internal/app/similar.go` and `ui/library/similar.go`, which never delete (FR-026)
- [ ] T119 [US1] Write the Phase 3 E2E journey in `tests/e2e/cleanup_test.go` on temporary libraries only, including moving a folder by dragging and through MCP (S1.5, S1.6, S1.7, S4.6, S4.10, S7.10, S7.11)
- [ ] T120 **Verifier**: Run the Phase 3 E2E journey through `agent-job` and the quickstart scenarios (SC-007, SC-016)
- [ ] T121 **Reviewer**: Review the complete Phase 3 diff

## M4: Color (Story 8)

**Goal**: Calibrated color, lens correction, looks and color controls.

**Independent test**: Measure the generated color target and lens grids.

**Execution**:

| Step | Lane A | Lane B | Lane C |
|------|--------|--------|--------|
| 1 | T122 |  |  |
| 2 | T124 |  |  |
| 3 | T123 | T125 → T126 | T127 |
| 4 | T128 | T129 |  |
| 5 | T130 |  |  |
| 6 | T131 |  |  |
| 7 | T132 |  |  |

The contact sheet in T123 is rendered when step 3 joins, because it needs T125.

- [ ] T122 [US8] Generate lens grids with known distortion, vignetting and chromatic aberration in `tests/fixtures/`, and test that `tests/fixtures/gen/chart` still reproduces the committed color target within one raw level (FR-077)
- [ ] T123 [P] [US8] Build the reference camera's profile and the lens data in `equipment/` from the public sources in research.md R21, after checking their license terms, and the simulated camera's profile in `tests/fixtures/` from the generated color target, with a repeatable recipe in `equipment/README.md`. Add the built-in looks from `contracts/looks.md` in `equipment/looks/`, with a test in `internal/equipment/looks_test.go` that every group has exactly one default and each Standard look stays within the shared limits, with a contact sheet for the owner to approve (FR-058, FR-022, FR-023)
- [ ] T124 [US8] Extend `develop/params.go` with the Phase 4 groups in `contracts/edit-params.md`, under a new `engine_version`, tested in `develop/params_color_test.go` (FR-052)
- [ ] T125 [P] [US8] Add reference images and tests in `develop/color_test.go`, then implement color profiles, looks (every field in `contracts/looks.md`, and strength 0, 50 and 100), vibrance, saturation, color ranges and curves in `develop/color.go` and the shader (S8.4, S8.5, FR-058, FR-022, FR-023, FR-052)
- [ ] T126 [P] [US8] Write tests in `develop/lens_test.go` for residual distortion, vignetting, chromatic aberration and turning each off, then implement `develop/lens.go` and the shader (S8.1, FR-022)
- [ ] T127 [P] [US8] Write tests in `internal/app/calibration_test.go` that old edits keep their calibration until upgraded and that uncalibrated lenses stay editable, then implement `internal/app/calibration.go` (S8.2, S8.3, FR-011)
- [ ] T128 [P] [US8] Write tests in `ui/develop/color_test.go`, then implement the color, curve, look and lens panels in `ui/develop/color.go`, with looks grouped by brand, Standard first and applied when a brand is chosen (S8.5, FR-058, S8.1, S8.2, S8.4)
- [ ] T129 [P] [US8] Add `list_looks` and the Phase 4 edit fields to HTTP and MCP, tested in `tests/parity/color_test.go` (FR-020)
- [ ] T130 [US8] Write `tests/render/target_test.go`, which measures ΔE2000 on `chart-2856k.dng` and `chart-5500k.dng` against `tests/fixtures/chart.json` (SC-010)
- [ ] T131 **Verifier**: Run the Phase 4 checks with `tests/render/target_test.go`, and repeat SC-003 and SC-006 with the new engine (SC-010, SC-007, SC-016)
- [ ] T132 **Reviewer**: Review the complete Phase 4 diff

## M5: HDR and Formats (Story 9)

**Goal**: Merge brackets and export HDR.

**Independent test**: Merge a handheld bracket and view the export on SDR and HDR displays.

**Execution**:

| Step | Lane A | Lane B | Lane C |
|------|--------|--------|--------|
| 1 | T133 → T136 | T134 → T135 | T139 |
| 2 | T137 → T140 | T138 |  |
| 3 | T141 |  |  |
| 4 | T142 |  |  |

T134 uses the worker protocol with a fake worker. The join runs it with the real merge. T139 only builds its spike while the lanes run; anything it measures on the GPU runs at the join, with nothing else running.

- [ ] T133 [P] [US9] Write tests in `internal/worker/merge_test.go` for alignment, moving subjects and frames that cannot be aligned, using generated brackets and a small set from the public stacks in research.md R21, added with Git LFS and a manifest entry, then implement `internal/worker/merge.go` with linear DNG output. Test that `internal/worker/decode.go` reopens that file with its extended range intact (S9.1, S9.2, FR-024)
- [ ] T134 [P] [US9] Add `photo_sources` and `hdr_merges` in `internal/catalog/migrations/`. Write tests in `internal/app/hdr_test.go` for where the merged file is stored, merging on a laptop that has all sources and refusing when it does not, a full disk, removing, trashing and restoring the result, linked sources, every stacking rule in `contracts/bracket-detection.md` (DNG at the top, sources in no stack, one stack or several, several DNGs in one stack, sources removed during the merge, a stack changed while the merge ran, stacking turned off), opening and editing the merged DNG in Develop although it has no Bayer data and its extension is not in the camera profile, failure without a new photo, and deleted sources, then implement `internal/app/hdr.go` (S9.1, S9.2, FR-024, E22)
- [ ] T135 [P] [US9] Read the bracketing tags listed in research.md R15 in `internal/ingest/arw.go`. Add `bracket_settings` in `internal/catalog/migrations/`. Write tests in `internal/app/brackets_test.go` for every setting, range and rule in `contracts/bracket-detection.md`, with brackets, ordinary bursts, back-to-back brackets, long exposures and missing metadata, for each `auto_merge` value, for running only on the requested folder, and on new photos only in `auto_run_folders`, which is empty by default, for never merging a group twice even after its result is permanently deleted, for incomplete camera groups, for stacking every automatic merge with the DNG at the top, for any client undoing an automatic merge with the earlier grouping restored, and for source files, ratings and edits staying unchanged. Implement `internal/app/brackets.go` (S9.3, S9.4, FR-056, FR-057, FR-061)
- [ ] T136 [P] [US9] Write round-trip tests in `internal/worker/formats_test.go`, then add gain-map JPEG, AVIF and JPEG XL to `internal/worker/encode.go` (FR-025)
- [ ] T137 [P] [US9] Implement merging, with the choice to stack, and the new formats in `ui/library/hdr.go` and `ui/develop/export.go`, with routes and tools tested in `tests/parity/hdr_test.go` (FR-020, FR-025)
- [ ] T138 [P] [US9] Write tests in `ui/library/brackets_test.go` for reviewing and changing groups, one-run and saved settings, and reset, then implement `ui/library/brackets.go`. Add the bracket routes and tools, tested in `tests/parity/brackets_test.go` (S9.3, S9.4, FR-056, FR-057)
- [ ] T139 [P] [US9] Spike an HDR viewport in scratch and record the result in `specs/001-raw-photo-editor/research.md`
- [ ] T140 [P] [US9] Where the spike found a supported path, write tests in `ui/develop/hdr_test.go` and implement `ui/develop/hdr.go`. Otherwise show that HDR display is unavailable on this platform (FR-031)
- [ ] T141 **Verifier**: Run the Phase 5 checks, including a manual view on SDR and HDR displays (FR-031, SC-007, SC-016)
- [ ] T142 **Reviewer**: Review the complete Phase 5 diff

## M6: AI (Story 10)

**Goal**: Masks, denoise and search by description, all on the server.

**Independent test**: Mask, denoise and search with outbound network access blocked.

**Execution**:

| Step | Lane A | Lane B | Lane C |
|------|--------|--------|--------|
| 1 | T143 |  |  |
| 2 | T144 |  |  |
| 3 | T145 | T146 | T147 |
| 4 | T148 | T149 |  |
| 5 | T150 |  |  |
| 6 | T151 |  |  |
| 7 | T152 |  |  |

`derived_assets`, `denoise_rules`, the Phase 6 `EditParams` groups and one new `engine_version` for both land before step 3.

- [ ] T143 [US10] **Owner**: Approve the models and their code and weight licenses
- [ ] T144 [US10] Write tests in `internal/worker/infer_test.go` for model loading, cancellation, memory limits, running every model on the CPU, choosing a GPU provider only after its known-input check passes, and falling back to the CPU when a provider is missing, fails or runs out of memory. Implement ONNX Runtime in `internal/worker/infer.go` (FR-074)
- [ ] T145 [P] [US10] Write tests in `internal/app/masks_test.go` and `develop/masks_test.go`, then implement subject, sky and person masks and local adjustments in `internal/app/masks.go`, `develop/masks.go` and the shader. Cover the `derived_assets` rules in data-model.md, reverting to an earlier mask, and old edits rendering as before under the new `engine_version` (S10.1, FR-011, FR-027)
- [ ] T146 [P] [US10] Build the reference camera's noise profile in `equipment/` from the public data in research.md R21, after checking its license terms. Write tests in `internal/app/denoise_test.go` on both sides of the camera's gain change, for the `denoise` group and its stored asset, reverting, copying to other photos, cameras without a profile, and old edits rendering as before under the new `engine_version`, and in `internal/app/denoise_rules_test.go` for every rule in `contracts/denoise.md`: the ISO limit, rule order, camera and folder rules, each override level, when rules run and when they do not, leaving a photo early, stored decisions surviving a rule change, saving while denoise runs, and each reason it cannot run. Implement `internal/app/denoise.go` and `internal/app/denoise_rules.go` (S10.2, S10.4, S10.5, FR-011, FR-028, FR-061, FR-075, FR-076)
- [ ] T147 [P] [US10] Add `pgvector` and embeddings. Write tests in `internal/app/describe_test.go` for relevance order on a labeled set, and for indexing only the chosen photos and folders, then implement `internal/app/describe.go` and the `description` filter (S10.3, FR-029, FR-061)
- [ ] T148 [P] [US10] Implement masks, denoise comparison, the on and off choice with the rule that decided, the rules editor, and description search in `ui/develop/masks.go`, `ui/develop/denoise.go` and `ui/library/filterbar.go`, with tests beside them (S10.1, S10.2, S10.3, S10.4, S10.5, FR-076)
- [ ] T149 [P] [US10] Add the Phase 6 routes and tools, including denoise rules and overrides, tested in `tests/parity/ai_test.go` (S10.3, S10.5, FR-020, FR-076)
- [ ] T150 [US10] Write `tests/e2e/ai_test.go`, which runs every AI feature with outbound network access blocked (FR-030)
- [ ] T151 **Verifier**: Run the Phase 6 checks and repeat SC-003 and SC-006 with masks (SC-007, SC-016)
- [ ] T152 **Reviewer**: Review the complete Phase 6 diff

## M7: Final Acceptance

**Goal**: One release whose evidence all comes from the final source.

**Independent test**: Every row of the coverage table passes.

**Execution**:

| Step | Lane A |
|------|--------|
| 1 | T153 → T154 |
| 2 | T155 |
| 3 | T156 |

- [ ] T153 Write user documentation in `README.md`: setup, configuration, backups, network exposure and connecting an agent
- [ ] T154 Remove unused code and spike leftovers, and confirm `just check` covers every package in `justfile`
- [ ] T155 **Verifier**: Run every quickstart scenario, all benchmarks and all E2E journeys on the final source, with originals' checksums compared (SC-007, SC-016)
- [ ] T156 **Reviewer**: Review the complete feature against spec.md and the constitution

## Coverage

Every acceptance scenario, requirement, success criterion and edge case, with the tasks that test or measure it.

### Acceptance scenarios

| Scenario | Tasks |
|----------|-------|
| S1.1 | T020, T045, T053 |
| S1.2 | T020 |
| S1.3 | T024, T053 |
| S1.4 | T033, T047 |
| S1.5 | T109, T119 |
| S1.6 | T110, T114, T119 |
| S1.7 | T110, T114, T119 |
| S2.1 | T068, T081 |
| S2.2 | T068 |
| S2.3 | T065, T070 |
| S2.4 | T076, T081 |
| S2.5 | T078, T081 |
| S2.6 | T069 |
| S2.7 | T075, T076, T081 |
| S2.8 | T067, T070 |
| S3.1 | T043, T053 |
| S3.2 | T065, T071, T073 |
| S3.3 | T061 |
| S3.4 | T043, T071 |
| S4.1 | T040 |
| S4.2 | T072, T080 |
| S4.3 | T072 |
| S4.4 | T065, T072, T073 |
| S4.5 | T078, T080 |
| S4.6 | T116, T119 |
| S4.7 | T116 |
| S4.8 | T039 |
| S4.9 | T032, T041 |
| S4.10 | T111, T112, T117, T119 |
| S5.1 | T099 |
| S5.2 | T102 |
| S5.3 | T099 |
| S5.4 | T100, T102 |
| S5.5 | T102 |
| S5.6 | T101, T102 |
| S5.7 | T105 |
| S6.1 | T029, T048 |
| S6.2 | T029 |
| S6.3 | T029, T048 |
| S6.4 | T048 |
| S6.5 | T034, T048 |
| S7.1 | T046 |
| S7.2 | T046 |
| S7.3 | T049 |
| S7.4 | T103 |
| S7.5 | T103, T115 |
| S7.6 | T103 |
| S7.7 | T050, T053 |
| S7.8 | T031, T049 |
| S7.9 | T032, T049 |
| S7.10 | T111, T115, T119 |
| S7.11 | T112, T115, T119 |
| S8.1 | T126, T128 |
| S8.2 | T127, T128 |
| S8.3 | T127 |
| S8.4 | T125, T128 |
| S8.5 | T125, T128 |
| S9.1 | T133, T134 |
| S9.2 | T133, T134 |
| S9.3 | T135, T138 |
| S9.4 | T135, T138 |
| S10.1 | T145, T148 |
| S10.2 | T146, T148 |
| S10.3 | T147, T148, T149 |
| S10.4 | T146, T148 |
| S10.5 | T146, T148, T149 |
| S11.1 | T090, T095 |
| S11.2 | T091, T095 |
| S11.3 | T086, T092, T095 |
| S11.4 | T086, T092 |
| S11.5 | T089, T095 |
| S11.6 | T092, T095 |
| S11.7 | T093, T095 |
| S11.8 | T092, T093 |

### Functional requirements

| Requirement | Tasks |
|-------------|-------|
| FR-001 | T013 |
| FR-002 | T020, T024 |
| FR-003 | T018, T045 |
| FR-004 | T026, T110, T111, T112 |
| FR-005 | T033, T034, T047 |
| FR-006 | T019, T089 |
| FR-007 | T058, T059, T068 |
| FR-008 | T062, T068, T070, T076 |
| FR-009 | T058, T065 |
| FR-010 | T077, T078, T091 |
| FR-011 | T059, T066, T127, T145, T146 |
| FR-012 | T044, T053 |
| FR-013 | T023 |
| FR-014 | T065, T071, T099 |
| FR-015 | T022 |
| FR-016 | T038 |
| FR-017 | T039, T093, T116, T117 |
| FR-018 | T039, T072, T105 |
| FR-019 | T011, T116, T117 |
| FR-020 | T039, T093, T129, T137, T149 |
| FR-021 | T021, T056, T078, T079 |
| FR-022 | T123, T125, T126 |
| FR-023 | T123, T125 |
| FR-024 | T133, T134 |
| FR-025 | T136, T137 |
| FR-026 | T118 |
| FR-027 | T145 |
| FR-028 | T146 |
| FR-029 | T147 |
| FR-030 | T150 |
| FR-031 | T140, T141 |
| FR-032 | T099, T100 |
| FR-033 | T099 |
| FR-034 | T100, T102 |
| FR-035 | T017 |
| FR-036 | T017, T051 |
| FR-037 | T051, T059 |
| FR-038 | T109 |
| FR-039 | T029 |
| FR-040 | T029, T101 |
| FR-041 | T029 |
| FR-042 | T029, T040 |
| FR-043 | T030, T101 |
| FR-044 | T046 |
| FR-045 | T049, T102 |
| FR-046 | T050, T103, T115 |
| FR-047 | T104, T115 |
| FR-048 | T031 |
| FR-049 | T069 |
| FR-050 | T075 |
| FR-051 | T067 |
| FR-052 | T124, T125 |
| FR-053 | T110 |
| FR-054 | T110, T114 |
| FR-055 | T113 |
| FR-056 | T135, T138 |
| FR-057 | T135, T138 |
| FR-058 | T123, T125, T128 |
| FR-059 | T015, T040 |
| FR-060 | T077, T079 |
| FR-061 | T032, T041, T117, T135, T146, T147 |
| FR-062 | T032, T041, T049 |
| FR-063 | T111, T115, T117 |
| FR-064 | T111, T112, T117 |
| FR-065 | T112, T115, T117 |
| FR-066 | T110, T111, T114 |
| FR-067 | T088, T090 |
| FR-068 | T016, T091 |
| FR-069 | T086, T087 |
| FR-070 | T088, T089, T092 |
| FR-071 | T062, T087, T092 |
| FR-072 | T085, T088, T093 |
| FR-073 | T092, T093 |
| FR-074 | T001, T061, T062, T064, T144 |
| FR-075 | T146 |
| FR-076 | T146, T148, T149 |
| FR-077 | T004, T014, T122 |

### Success criteria

| Criterion | Tasks |
|-----------|-------|
| SC-001 | T027, T028 |
| SC-002 | T036, T037 |
| SC-003 | T063, T064 |
| SC-004 | T060, T063, T064 |
| SC-005 | T052, T054, T096 |
| SC-006 | T061, T064 |
| SC-007 | T026, T054, T083, T096, T120, T131, T141, T151, T155 |
| SC-008 | T080, T096 |
| SC-009 | T065, T073, T096 |
| SC-010 | T130, T131 |
| SC-011 | T106, T107 |
| SC-012 | T017 |
| SC-013 | T036, T052, T054, T096, T106, T107 |
| SC-014 | T082, T083 |
| SC-015 | T052, T054, T096 |
| SC-016 | T039, T054, T083, T096, T120, T131, T141, T151, T155 |
| SC-017 | T094, T096 |
| SC-018 | T094, T096 |
| SC-019 | T095, T096 |

### Edge cases

| Edge case | Tasks |
|-----------|-------|
| E01 Original missing or moved | T020 |
| E02 Same content twice | T019 |
| E03 Corrupt or truncated ARW | T018, T057 |
| E04 Camera without a profile or full Bayer data | T017, T057, T062 |
| E05 Invalid equipment profile | T017 |
| E06 Selected photo leaves the view | T046 |
| E07 Photo stops matching after an edit | T047 |
| E08 Batch fails for some photos | T033, T049 |
| E09 Drop on a smart collection | T103 |
| E10 Stack left with one photo | T099 |
| E11 Photo added to a second stack | T099 |
| E12 Stack member goes missing | T099 |
| E13 No usable embedded preview | T018 |
| E14 Server restarts during a job | T078 |
| E15 Disk full | T011, T024, T078 |
| E16 Export name exists | T078 |
| E17 Agent request for many photos | T033, T041 |
| E18 Path outside the library | T011, T041 |
| E19 Deleted photo has several copies | T110, T114 |
| E20 File cannot be deleted | T110 |
| E21 Deleted file copied back | T110, T114 |
| E22 HDR source deleted | T134 |
| E23 Name exists in the destination folder | T111 |
| E24 Move interrupted or disk full | T111, T112 |
| E25 File cannot be moved | T111, T112 |
| E26 Laptop files removed too early | T088, T090 |
| E27 Copy pauses or is interrupted | T020, T089 |
| E28 Laptop photo seen elsewhere | T088, T092 |
| E29 Versions differ | T087 |

## Dependencies

```text
M0 → M1.1 → M1.2 → M1.3 → M1.4 → M2.1 → M2.2 → M2.3 → M2.4 (MVP) ─┬→ M3.1 → M3.2 → M5 ─┐
                                                                  ├→ M4 ───────────────┼→ M7
                                                                  └→ M6 ───────────────┘
```

- M3.1, M4 and M6 need only M2.4. M5 also needs M3.2, for stacking merged photos and undoing automatic merges. They still run one at a time, because each ends on frozen, verified source and they share `EditParams`, the shader and the registries.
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
| 11 Travel | M2.4, with its foundations in M1.1 |

## Parallel Work

25 steps have more than one lane. Up to three executors work at once, each in its own worktree.

1. The integrating executor first makes the shared-file changes the lanes need, and the result is committed.
2. Each lane edits only the paths named in its tasks.
3. The integrating executor joins the lanes in order A, B, C, connects them and runs all their checks again.
4. Verification and review read only the integrated, frozen source.

**Shared files**, which lanes never edit: `go.mod`, `go.sum`, `flake.nix`, `flake.lock`, `justfile`, `AGENTS.md`, `internal/catalog/migrations/`, `cmd/yeuta-worker/main.go`, `internal/host/host.go`, `internal/httpapi/server.go`, the tool registry `internal/mcpserver/server.go`, `ui/app.go`, `cmd/yeuta/main.go`, and everything in `specs/`. The same applies to `api/`, `client/`, `develop/params.go` and `develop/shader.go` once they exist. There are two exceptions: the task that first creates one of these files owns it in that step, and a lane may own `develop/params.go` or `develop/shader.go` when no other lane in the step needs it.

Where a task in a lane names a shared file that already exists, the integrator makes that part of the change. New routes and tools go in their own files, and the join registers them.

Each lane uses its own temporary database, ports and scratch directory. Benchmarks and GPU checks run alone. Start fewer lanes if the host is short of memory.

## Implementation Strategy

1. **M0**: settle the risky questions first.
2. **M1.1 to M1.4**: the first usable release, for culling.
3. **M2.1 to M2.4**: the MVP, from card to finished JPEG, at home or on a laptop. Stop here for the owner to use it on a real shoot.
4. **M3.1 to M6**: one release per phase, in the order the owner prefers.
5. **M7**: final acceptance.
