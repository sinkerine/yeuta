# Implementation Plan: Yeuta RAW Photo Library and Editor

**Branch**: `001-raw-photo-editor` (feature ID; current Git branch `ideal-gorilla`) | **Date**: 2026-12-18 | **Spec**: [spec.md](./spec.md)

**Input**: [spec.md](./spec.md), [design.md](./design.md), [constitution](../../.specify/memory/constitution.md)

## Summary

One Go server, `yeutad`, owns the PostgreSQL catalog and serves a shared mygo client on desktop and web, plus external agents over MCP. All three use the same use cases. On a Linux desktop computer, `yeuta-local` sits in front of the server: it holds that computer's own photo files, does all work on them there, and buffers changes while the connection is slow or down. Originals are never modified. Edits are stored as versioned parameters, drawn by a GPU shader in the viewport and by a matching Go engine on the server. A separate Go+cgo worker handles native decoding and encoding.

The architecture is design.md with five corrections from [research.md](./research.md#corrections-to-designmd). Those with the most effect on the build:

- Photos are shown after a quick partial hash; full hashing follows in the background.
- Web drops bypass mygo's handler, which loads whole files into memory.
- Undo compares changed values, not revision numbers.

## Technical Context

**Language/Version**: Go 1.27.x (with cgo and a C++ shim for the isolated worker)

**Primary Dependencies**: mygo at `803ebee`, MCP Go SDK 1.9.1, pgx 5, goose 3, fsnotify, `modernc.org/sqlite` (pure Go) for the local buffer; LibRaw 0.22.x and libjpeg-turbo in the worker

**Storage**: PostgreSQL 18, the only catalog; SQLite on desktop computers for cached rows and waiting changes; originals, trash, exports and a rebuildable cache on server disks

**Testing**: `go test` with real PostgreSQL, mygo `ui.Tester`, Chromium and Firefox, a standard MCP client

**Target Platform**: Linux server; Linux desktop only; current Chrome, Firefox and Safari

**Project Type**: Server, shared desktop/web client and native helper process

**Performance Goals**: SC-001 to SC-005, SC-011, SC-013 to SC-015 and SC-017 to SC-019 in the spec

**Constraints**: no dependency on one GPU vendor ([research R20](./research.md#r20-gpu-support)); No cgo in `cmd/yeutad`, `cmd/yeuta-local` or `cmd/yeuta` (cgo isolated to `cmd/yeuta-worker`); one catalog writer process; no credentials; wasm is single-threaded with a 4 GB address space

**Scale/Scope**: One owner, several clients, 100,000 photos, high-resolution RAW files, six phases

No item needs clarification. Choices for Phases 4 to 6 that depend on calibration data or license review have defaults and entry gates in [research R13](./research.md#r13-later-phases).

## Constitution Check

Checked before research and again after design. No violations.

| Principle | Status | How the plan meets it |
|-----------|--------|-----------------------|
| I. Originals and file lifecycle | Pass | Separate, recorded use cases for move, remove, delete, restore and empty. No code that moves originals before Phase 3. Append-only history with `base_revision` |
| II. Server authority and parity | Pass | One table maps every use case to its route and tool, and a test enforces it on both MCP addresses. `yeuta-local` forwards catalog changes and never stores a catalog of its own. The owner approved amendment 2.1.0 on 2026-12-18 |
| III. Independent roles | Pass | Milestones are sequential. Inside one, up to three executors work in separate worktrees on lanes that do not overlap, and one executor integrates them. Verification and review run on frozen, integrated source |
| IV. Evidence | Pass, continues in tasks.md | Each milestone has an exit check. tasks.md must map every criterion in all six phases |
| V. Human approval | Pending by design | Spec, plan and tasks need approval before implementation. E2E resources are approved, see below |
| No cgo, worker isolation | Pass | Exports are encoded in the worker. Thumbnails and agent previews use Go's pure-Go JPEG encoder, as the constitution allows |
| Framework isolation | Pass | Import check in `just check` |
| Rendering stability | Pass | Engine and calibration versions are stored with each edit; old engines keep their reference images |
| Trust boundary | Pass | Host and Origin checks on every route; destructive actions are explicit and recorded |

## Project Structure

### Documentation (this feature)

```text
specs/001-raw-photo-editor/
├── spec.md
├── design.md
├── plan.md
├── research.md
├── data-model.md
├── quickstart.md
├── contracts/
│   ├── use-cases.md         # HTTP routes, MCP tools, errors, events
│   ├── filter.md
│   ├── moving.md            # Moving files between folders
│   ├── targets.md           # Photos or a folder to process
│   ├── edit-params.md       # Parameters and proxy format
│   ├── bracket-detection.md
│   ├── defaults.md          # Defaults for every feature
│   ├── denoise.md           # AI denoise rules and overrides
│   ├── looks.md             # Built-in looks
│   ├── local-service.md     # yeuta-local, waiting changes, relinking
│   ├── worker-protocol.md
│   └── configuration.md     # Server and equipment files
└── tasks.md                 # Created by /speckit.tasks
```

### Source Code (repository root)

```text
cmd/
├── yeutad/              # Server (no cgo)
├── yeuta-local/         # Desktop service: local files, buffer, local MCP (no cgo)
├── yeuta/               # Linux desktop and js/wasm client, web drop listener (no cgo)
└── yeuta-worker/        # Isolated native worker (Go + cgo)
internal/
├── app/                 # Use cases; the only entry point for handlers
├── catalog/             # SQL, migrations, filter compiler
├── equipment/           # Profile loading and matching
├── ingest/              # Watching, keys, EXIF, embedded previews
├── storage/             # Root-confined file access, cache, atomic writes
├── httpapi/             # Routes, SSE, uploads, Host and Origin checks
├── mcpserver/           # Tools
├── host/                # What file work needs from the catalog, so it runs on any computer
├── local/               # yeuta-local: buffer, forwarding, local files, local MCP
├── jobs/                # Queue and worker supervision
└── worker/              # cgo bindings and C++ shim (LibRaw, codecs, ONNX Runtime)
api/                     # Request, result and filter types shared with the client
develop/                 # EditParams, Go engine, histogram, shader source
client/                  # API client
ui/                      # mygo views
equipment/               # Reference profiles and built-in looks
tests/                   # parity, e2e, render and bench
packaging/               # systemd user service for yeuta-local
private.example.toml     # Placeholder for the list of private values to keep out
flake.nix, justfile, AGENTS.md, LICENSE (MIT)
```

**Structure Decision**: design section 3, plus four packages. `internal/host/` and `internal/local/` let the same file code run on the server and on a laptop. `api/` lets `client/` share types without importing server packages into wasm. `internal/storage/` gives path confinement a single implementation. Tests for one package sit beside it; `tests/` holds only tests across packages.

## Milestones

Milestones run in order. Each ends with verification on frozen source. Steps and parallel lanes inside a milestone are in the Execution tables of [tasks.md](./tasks.md). Each phase also adds its HTTP routes, MCP tools and UI together, then passes its [quickstart](./quickstart.md) scenarios.

| Milestone | Delivers | Exit check |
|-----------|----------|------------|
| **M0 Setup and spikes** | Dev shell, checks, root `AGENTS.md`; spikes S1 to S3 | Results recorded in research.md |
| **M1.1 Catalog and ingest** | Schema, equipment, ingest, uploads, events, Host and Origin checks | SC-001, SC-012, corrupt and duplicate files |
| **M1.2 Find and organize** | Filters, sorting, tags, collections, batches, undo | SC-002, SC-013, consecutive undo |
| **M1.3 Agent access** | MCP tools for Phase 1, parity test | Same results through HTTP and MCP |
| **M1.4 Library UI** | Grid, filter bar, selection, culling, web and desktop drop | SC-005, SC-015, Phase 1 scenarios |
| **M2.1 Decode and render** | Worker, proxy, Go engine, shader viewport | SC-003, SC-004, SC-006 |
| **M2.2 Edit** | Light, crop, histogram, history, conflicts, copying | SC-009, one history entry per drag |
| **M2.3 Detail and export** | 1:1 tiles, sharpening, noise reduction, jobs, JPEG | SC-008, SC-014, interrupted exports |
| **M2.4 Travel** | `yeuta-local`, laptop folders, waiting changes, recognizing files copied to the server, laptop agent | SC-017, SC-018, SC-019. **MVP** |
| **M3.1 Stacks** | Stacks, auto-stack, drag and drop, custom order | SC-011 |
| **M3.2 Clean up** | Moving files, removal, trash, restore, emptying, similar photos | Interruption at every step, SC-007 |
| **M4 Color** | Profiles, lens correction, looks, color, curve | SC-010, old edits unchanged |
| **M5 HDR and formats** | Bracket detection and its settings, merge, gain map, AVIF, JPEG XL, HDR viewport if possible | Story 9 |
| **M6 AI** | Masks, denoise, description search | Story 10, no outbound traffic |

M4, M5 and M6 can be reordered, as long as M5 follows M3.2. SC-007 and SC-016 are checked at the end of every phase.

### Entry gates

| Before | Needs |
|--------|-------|
| M1.4 | S1 passed, since the gesture result decides how the grid is built |
| M2.1 | S2 and S3 passed, with the public ARW files in [research R21](./research.md#r21-test-files) |
| First E2E run, at the end of Phase 1 | Declaration below in the root `AGENTS.md`, checked with `agent-job estimates` |
| M2.4 | `yeuta-travel` declaration below in the root `AGENTS.md` |
| M3.2 | Originals backed up outside Yeuta's reach; tests use temporary libraries only |
| M4 | Public color target in Git LFS with its license recorded (T122) |
| M5 | M3.2 finished. Generated brackets and public stacks from R21 |
| M6 | Approved model licenses |

### E2E resources

E2E journeys run once at the end of each phase and in final acceptance, not for each task or milestone.

Approved by the owner on 2026-12-18. M0 adds this declaration to the root `AGENTS.md`:

```qex-e2e yeuta-fullstack
{
  "resources": { "cpu": 4, "mem": "8GiB" },
  "timeout": "60m"
}
```

- **Scope**: PostgreSQL, `yeutad`, the RAW worker from Phase 2, an MCP client, and Chromium then Firefox.
- **Workers**: one test worker; one interactive and one background RAW decode.
- **Data**: temporary libraries only, in scratch. Public and generated files only, never the owner's (FR-077).
- **Not included**: performance targets and GPU checks run separately with nothing else running.
- The memory figure is an estimate. Compare it with the first run, and ask the owner before raising any limit.

**Travel**, approved by the owner on 2026-12-18 and added to `AGENTS.md` in M2.4: the travel journey adds `yeuta-local` and a second RAW worker, so it needs its own declaration. It uses no browser, limits the connection with a proxy inside the test, and runs one test worker.

```qex-e2e yeuta-travel
{
  "resources": { "cpu": 4, "mem": "8GiB" },
  "timeout": "45m"
}
```

## Main Risks

| Risk | Response |
|------|----------|
| mygo is a beta and its API changes | Exact pin; only `ui/` and `cmd/yeuta/` import it; upgrade as separate work |
| Viewport misses SC-003 on Firefox or Safari | S2 before Phase 2. A failed target goes to the owner with the fallbacks in R10 |
| Waiting changes are lost, repeated or reordered | Change IDs recorded by the server in the same transaction, and tests that cut the connection at every step |
| Laptop files deleted before the server has them | Shown as missing, never as deleted. "On server" appears only after the whole file was compared |
| Viewport is slow or wrong on the AMD laptop, which no test covers | Standard Vulkan only, the same shader checked on a software Vulkan driver, a CPU fallback, and the owner's check on the laptop before accepting the MVP |
| Private details reach the public repository | An untracked file lists private paths and hosts, and `just check` searches tracked files for them |
| Grid gestures conflict | S1; otherwise handle reordering through the cell drag |
| Go and shader engines drift apart | Comparison tests for every engine version on each change |
| Moving or deletion loses data | Intent record, rename without overwriting, verified copy between filesystems, root confinement and interruption tests |
| Anyone on the network can empty the trash | Accepted in the spec. Loopback is the default, and backups stay outside Yeuta |

## Complexity Tracking

No violations to justify.
