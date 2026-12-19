# Quickstart: Validation Guide

Scenarios that show each phase works. The commands are the interface the implementation must provide; none exists yet.

## Prerequisites

- Nix with flakes. `nix develop` provides Go, a C/C++ toolchain, PostgreSQL 18, Chromium, Firefox and `exiftool`.
- A GPU for viewport checks. CPU rendering does not count toward SC-003.
- Test files: public files are in the repository through Git LFS, listed in `tests/fixtures/manifest.json`. Run `git lfs install --local` once, then `just fixtures` to fetch and check them. The rest are generated. Never use your own photos (FR-077). If only LFS pointers are present, the full check fails with a clear message and the quick check reports those tests as not run.
- Scratch: `${XDG_CACHE_HOME:-$HOME/.cache}/dev-scratch/yeuta/<workspace>/`, for the test database, caches and generated libraries.

## Commands

| Command | Does |
|---------|------|
| `just check` | Format, vet, lint and unit tests, cgo-free builds, import boundaries |
| `just test-db` | Catalog and use-case tests on a temporary PostgreSQL |
| `just test-parity` | Every use case through HTTP and MCP |
| `just test-render` | Go and shader comparison, reference images |
| `just fixtures` | Fetches the public test files from Git LFS and checks them |
| `just bench` | Measured targets on a generated 100,000-photo catalog |
| `just e2e` | Server with web and MCP clients. Needs approved resource limits |
| `just dev` | Temporary database, `yeutad` and the desktop client |

Use only public and generated test files, in temporary folders. Every E2E run compares original checksums before and after (SC-007).

## Phase 1: Library

1. Start `just dev` and copy 1,000 generated ARW files into the watched folder. **Expect** all in the grid within 60 seconds, and partly copied files absent until complete.
2. Rate, flag and filter using only the keyboard, then restart `yeutad`. **Expect** everything kept.
3. Open web and desktop together and change a rating in one. **Expect** it in the other within 1 second.
4. Rate 500 photos, tag them, then undo twice. **Expect** both batches reversed. Repeat with one photo's rating changed from the other client before undoing. **Expect** that photo kept and listed.
5. Drop at least 5 GB of ARW files on the web client. **Expect** every file uploaded and browser memory bounded.
6. With no UI open, search, tag and undo from an MCP client. **Expect** the same photos as the UI.
7. Send a request with a foreign `Origin`, and one with a foreign `Host`. **Expect** 403 on API, `/mcp` and static routes.
8. Add a synthetic camera and lens profile and reload. **Expect** both matched without a rebuild.

## Phase 2: Develop and export

1. Drag exposure on desktop and web. **Expect** SC-003 met, and one history entry per drag.
2. Save from two clients with the same base revision. **Expect** one success and one conflict, with the unsaved change kept.
3. Compare fit view and export at the same size. **Expect** SC-006 met.
4. Change sharpening at 1:1, then export. **Expect** matching pixels before JPEG compression.
5. From MCP: search, preview, apply, preview, export, poll the job. **Expect** a full-resolution JPEG and an unchanged original.
6. Kill the worker, then `yeutad`, during an export. **Expect** the job to finish after restart with no partial file.

### Travel

Run `yeutad` and `yeuta-local` with separate temporary folders, joined by a test proxy that limits the connection to 1 Mbit/s with 200 ms of delay.

1. Copy 1,000 ARW files into the laptop folder and rate some at once. **Expect** them in the catalog, the ratings on the server before the thumbnails, and at most 100 MB sent.
2. Open, edit, zoom to 1:1 and export one. **Expect** full quality, a file on the laptop, and at most 100 KB sent.
3. Cut the connection, rate 100 photos, restart `yeuta-local`, then reconnect. **Expect** every change on the server once. Repeat with one photo edited on the server meanwhile. **Expect** a conflict to resolve.
4. Open a server-only photo. **Expect** editing from the 512 px step, and loading to stop after moving to another photo.
5. Connect an MCP client to the laptop address. **Expect** the same results as the server for search and edits, rendering and export on the laptop, and the current selection reported.
6. Copy the folder to a watched server folder, pausing the copy midway. **Expect** no duplicate photos, all edits attached, "On server" only when complete, and the `location` filter listing what is left. Delete the laptop files. **Expect** the photos to open from the server.
7. From another machine, connect to the laptop address, and ask the server to delete a laptop file. **Expect** both refused.

### On the AMD laptop (owner, by hand)

Not part of any test suite. Open a laptop photo, drag exposure and crop, and compare it with the same photo on an NVIDIA computer. **Expect** smooth movement, the same look, and the AMD GPU named in the app's details rather than the CPU.

## Phase 3: Organize and clean up

1. Auto-stack bursts, change a cover, split and unstack. **Expect** ratings, edits and files unchanged.
2. Remove a photo and rescan. **Expect** it stays out, and returns with its edits when restored.
3. Move a folder containing subfolders, JPEG and XMP files and an unrelated text file to another folder on the same disk, then to one on another disk, interrupting `yeutad` at each step, and undo. Do it once by dragging and once through MCP. Then move one member of a stack. **Expect** every file complete in one place, unchanged checksums, the catalog matching the disk, and edits, stacks and collections kept. The whole folder moves, and the whole stack follows its member.
4. Delete files, interrupting `yeutad` at each step. **Expect** completion or rollback at startup.
5. Try deletion with a stale revision, on a read-only root, and through a symlink leaving the root. **Expect** refusal with a reason.

## Phases 4 to 6

- **Color**: SC-010 on the generated color target; an old edit renders identically after a new calibration is installed.
- **HDR**: detect brackets in a set that also has ordinary bursts, change a setting and detect again; run it on one folder and expect marked brackets there merged without confirmation, each stacked with its merged DNG at the top, and none in a sibling folder; undo one and expect the earlier grouping back; merge a handheld bracket and view the export on SDR and HDR displays; a set that cannot be aligned creates no photo.
- **AI**: export a folder with low and high ISO photos and expect only the high ones denoised; repeat with a folder rule, a one-time override and one photo set to off; mask, denoise and revert, and search by description, with outbound network access blocked.
