# Research: Yeuta RAW Photo Library and Editor

**Date**: 2026-12-18 | **Plan**: [plan.md](./plan.md)

Checked against source: mygo `803ebee` (28 commits after `v1.0.0-beta.14`), MCP Go SDK `v1.9.1` and its `main` at `508fb68`, LibRaw changelog and camera list. Statements marked **[unverified]** need the named spike. Where this file differs from [design.md](./design.md), this file applies.

## Corrections to design.md

| # | design.md | Correction |
|---|-----------|------------|
| C1 | Linux desktop draws with OpenGL | mygo draws with Vulkan on Linux, and on the CPU where no GPU device is found. The earlier spike's slow Chromium/Vulkan result does not predict native Vulkan. Spike S2 measures it. |
| C2 | Web upload uses `OnFileDrop` | mygo's web backend calls `arrayBuffer()` on every dropped file, copies it into Go memory and keeps the last 16 drops. See R5. |
| C3 | Identity is a content hash taken at ingest | Hashing whole files before showing them reads the entire shoot, which puts SC-001 at risk. See R6. |
| C4 | Undo skips photos whose revision changed | Undo itself raises the revision, so a second consecutive undo would always be skipped. See R8. |
| C5 | MCP tool list | No tool for filter counts, collection rename/delete, lens override, edit upgrade, listing jobs, operations or tags, or export destinations. Added in [contracts/use-cases.md](./contracts/use-cases.md). |

## R1. Toolchain and versions

- **Decision**: Go 1.27.x, a C/C++ toolchain (for cgo shims in `yeuta-worker`), and PostgreSQL 18, supplied by a Nix flake dev shell. mygo is pinned to the exact `803ebee` pseudo-version.
- **Rationale**: mygo's `go.mod` requires Go 1.27.3, which nixpkgs has. The development host has no Go or PostgreSQL installed. PostgreSQL 19.0 is one month old, and nixpkgs still has a release candidate.
- **Rule**: never use `go get mygo@latest`. The module proxy resolves it to `v0.11.1`, not the 1.0 beta line.
- **Alternatives**: containers for development (poor fit for a GPU desktop app); PostgreSQL 19 (no feature needed).

## R2. Database access

- **Decision**: `pgx/v5` with handwritten SQL, `goose` with embedded SQL migrations, and a small typed filter compiler.
- **Rationale**: dynamic filters, `LISTEN`, `COPY` and array parameters are direct in pgx. All are pure Go.
- **Alternatives**: an ORM (obscures locking); sqlc (does not cover the dynamic filter query, so there would be two styles).

## R3. MCP revisions

- **Decision**: official Go SDK `v1.9.1`, one `/mcp` endpoint with `Stateless: true`.
- **Rationale**: the SDK supports `2026-07-28`, `2025-11-25`, `2025-06-18`, `2025-03-26` and `2024-11-05`. It accepts `2026-07-28` over HTTP only in stateless mode, and gives older clients a temporary session per request. This answers the open question in design section 8.
- **Consequence**: no server-to-client requests. Progress is polled through `get_job`. Tools carry all state in arguments.
- **Alternatives**: two endpoints (unneeded); stateful mode (rejects the newest revision).

## R4. HTTP, events and browser protection

- **Decision**: `net/http`, JSON, SSE for events. Own middleware checks `Host` and `Origin` on every route and method.
- **Rationale**: Go's `http.CrossOriginProtection` lets safe methods through and does not check `Host`, so it does not stop DNS rebinding reads.
- **Detail**: `NOTIFY` payloads are limited to under 8,000 bytes, so batch events are split into ID chunks. SSE clients refetch after reconnecting; there is no replay.
- **Alternatives**: WebSocket (two-way channel not needed); gRPC-web (extra proxy and tooling).

## R5. Web file drop

- **Decision**: in the `js/wasm` build, `cmd/yeuta` installs a capture-phase DOM `drop` listener. It stops the event before mygo reads the files, keeps the browser `File` objects and uploads them one at a time with `fetch`, which streams from disk. The drop position is matched against the bounds of registered targets. Desktop uses `OnFileDrop`, which supplies paths.
- **Rationale**: a 500-photo shoot is many gigabytes, beyond wasm's 4 GB address space.
- **Risk**: mygo must also see the drag end, or its highlight stays on. Spike S1 tests this. If the listener cannot coexist, the fallback is an upstream mygo change that exposes `File` handles.
- **Alternatives**: limit drops to a few files (fails Story 7, scenario 7).

## R6. Photo identity and fast ingest

- **Decision**: two keys.
  - `quick_key`: SHA-256 over file size, first 1 MiB and last 1 MiB. Computed before display.
  - `content_hash`: SHA-256 of the whole file. Computed in the background, or while streaming an upload.
- **Rule**: equal files always have equal quick keys. A file whose quick key is new is therefore new, and is shown immediately. If the quick key exists, the full hashes are compared before anything is shown. No later merging of photos is needed, and removed photos never reappear briefly.
- **Detail**: an advisory lock on `quick_key` covers two identical files arriving together. Opening a photo in Develop moves its full hash to the front, because render cache keys use it.
- **Alternatives**: full hash first (reads all bytes before display); quick key only (not proof of identity, required by FR-006 and deletion).

## R7. Watching folders

- **Decision**: `fsnotify` plus a periodic rescan. A file is complete when its size and modification time are stable for 2 seconds, its TIFF structure parses, and the preview and RAW data it points to lie inside the file and do not end in an empty block.
- **Rationale**: change notifications can be missed, so the rescan finds what they did not report. An incomplete file is listed as a problem, not as a photo, and is checked again when it changes.

## R8. Undo

- **Decision**: each operation item stores the fields it touched with their values before and after. Undo restores a photo only if those fields still hold the "after" value; redo is the reverse. Edits compare parameters, not revision numbers.
- **Rationale**: consecutive undos work, and an unrelated change does not block undo. A change made elsewhere to the same field is kept and listed, as Story 7 requires.
- **Trade-off**: a field changed elsewhere and then changed back counts as unchanged.
- **Alternatives**: revision comparison (C4).

## R9. RAW decoding

- **Decision**: LibRaw 0.22.x behind a small C++ shim called via cgo in the isolated Go worker (`cmd/yeuta-worker`). Output is camera-space linear RGB with black level removed. White balance used during demosaicing is divided out again.
- **Rationale**: LibRaw lists the reference camera. Calling it through a thin C++ shim in `internal/worker/shim/` avoids a second language toolchain while keeping `yeutad` and `yeuta` cgo-free.
- **Risk**: reduced-size lossless variants may not contain full Bayer data **[unverified]**; the spec then disables Develop with a reason. Spike S3 covers the two tested modes.
- **Fallback**: if LibRaw fails a tested ARW mode, stop at T010 for a human decision.

## R10. Viewport

- **Decision**: mygo `ui/shader`, as in design section 6. Confirmed: four image inputs per shader, reusable uniform values without per-frame maps, and CPU drawing when no GPU exists.
- **Gate**: S2 must meet SC-003 on native Linux, Chromium and Firefox before Phase 2 starts. All checks run on an NVIDIA computer. Safari is measured when the owner provides a device.
- **Fallback**: a framework review. That is a human decision.

## R11. Image encoding

- **Decision**: exports (JPEG, later AVIF, JPEG XL and gain maps) are encoded by the worker. Grid thumbnails and agent previews use Go's standard `image/jpeg`.
- **Rationale**: the constitution isolates native encoding and allows pure-Go encoders for thumbnails and previews. The standard library encoder is pure Go and keeps Phase 1 free of the worker.
- **Thumbnails**: 512 px long edge, made from the embedded preview, so the grid does not decode large previews in wasm.

## R12. Tests and E2E

- **Decision**: real PostgreSQL 18 started per test run in scratch; `ui.Tester` for UI logic; Chromium and Firefox for web E2E; a standard MCP client for agent E2E; desktop checked in a real window.
- **Resources**: approved limits are in [plan.md](./plan.md#e2e-resources). E2E stacks run through `agent-job run --e2e yeuta-fullstack`, which must be installed on the test host.

## R13. Later phases

These choices need inputs that do not exist yet. Each has a default and is decided at the phase's entry gate.

| Phase | Default | Decided by |
|-------|---------|------------|
| 3 | 64-bit DCT perceptual hash of the preview; compare within time and camera buckets | Precision on public and generated bursts |
| 4 | `dcamprof` dual-illuminant profile, Lensfun or ARW lens data, built-in looks made from parameters. Looks fitted to a camera maker's own styles are left out; the owner can add looks as files | Public calibration data (R21); SC-010 |
| 5 | `libultrahdr`, `libavif`, `libjxl` in the worker | Round-trip tests. HDR viewport needs its own spike and is dropped from the phase if mygo has no path |
| 6 | ONNX Runtime with the CPU as the baseline and the GPU as an option (R20); SAM 2 and BiRefNet masks, NAFNet denoise, SigLIP with `pgvector` | License review of code and weights, then quality on the public and generated files in R21 |

## R14. Reference equipment

- **Decision**: tests, targets and calibration use one reference set. Other documents say "reference camera" and "reference lenses", so the set can change here alone.
- **Camera**: Sony A7C II (`ILCE-7CM2`), in lossless compressed L and uncompressed RAW.
- **Lenses**, matched by EXIF lens name:
  - `16-28mm F2.8 DG DN | Contemporary 022`
  - `FE 35mm F1.4 GM`
  - `FE 24-70mm F2.8 GM II`
  - `FE 70-200mm F2.8 GM OSS II`, with a separate profile for use with the 2x teleconverter, which changes the corrections
  - `E 28-200mm F2.8-5.6 A071`

## R15. Real brackets

Measured on 2026-12-18 from the metadata of a real library. These figures only informed the defaults. No test uses those files.

- Exposure bracketing is used often, mostly in continuous mode.
- The ARW tags `ReleaseMode2`, `SequenceLength` and `SequenceImageNumber` identify continuous brackets. Most groups are complete, with 3 or 5 frames.
- Most steps are 1.0 EV, then 0.7. The pause between frames is usually under 0.2 s.
- ISO changes within about half of the complete groups, so detection without tags must allow it. Aperture never changes.
- **Consequence**: a folder can hold many brackets. A merged file takes about 6 bytes per pixel before compression, so detection runs only on folders the owner chooses. Merges run as background jobs and stop with a clear reason when the disk is full.

## R16. Moving between folders

- **Decision**: rename within one filesystem. Between filesystems, copy, check the SHA-256, then delete the source.
- **Rationale**: library folders can be on separate filesystems, where a rename between them fails. An unverified copy followed by a delete could lose an original.
- **Lightroom as the model**: folders move whole, with their subfolders, and XMP and matching JPEG files follow the RAW. This comes from search summaries of Adobe's help pages, which could not be opened directly.
- **Deliberate differences**: Lightroom moves only the top photo of a collapsed stack, and a photo moved out of its folder leaves the stack. The owner asked for the whole stack to move. Yeuta's stacks may also span folders (FR-034), so a member moved on its own stays in its stack.
- **Note**: snapshots of the source filesystem keep the old data, so moving between filesystems can use extra space until those snapshots expire.

## R17. Laptop files and slow connections

- **Decision**: the server stays the only catalog. Each desktop computer runs `yeuta-local`, which owns its photo folders and keeps a SQLite buffer of cached rows and waiting changes.
- **Rationale**: the owner travels with a limited but present connection. Metadata and edits are small; a 2048 px proxy is about 17 MB and an original 40 to 70 MB, so file work must happen where the file is.
- **Alternatives**: a direct connection only (every action waits for the network and stops on a dropout); two-way sync between SQLite and PostgreSQL (two schemas and filter compilers, and merge rules for stacks, ordering, deletion and undo, for a need the owner does not have); opening the server's folder from the laptop as if it were local (reads whole originals over the slow connection).
- **Left possible**: changes are commands with unique IDs, so fuller offline use could be added later.

## R18. No modes and no speed measurement

- **Decision**: where the file is decides where work runs. Server-only photos load in fixed steps of 512, 1024 and 2048 px (about 1, 4 and 17 MB), stop at the size needed, and are canceled when the user moves on.
- **Rationale**: the owner wants predictable behavior without a setting. The steps look instant on a fast connection and stay usable on a slow one.
- **Trade-off**: keeping a server-only photo open on a connection with a data cap can use about 22 MB.

## R19. Recognizing files copied to the server

- **Decision**: the laptop sends each file's whole-file SHA-256 once computed. The server attaches a copy only when its own SHA-256 is equal.
- **No network file code**: the server's folders are local paths to the server, and the laptop reaches them through its own network mount. That share only marks the boundary between the two computers. Yeuta sees a normal file copy, and the completeness check in R7 is enough.

## R20. GPU support

- **Viewport**: mygo draws with Vulkan on Linux, using core features and `VK_KHR` or `VK_EXT` extensions, and takes the first GPU Vulkan lists. Nothing in it needs a particular vendor. `MYGO_GPU_DEVICE` chooses another GPU on a computer with several. Browsers use WebGL 2.
- **Not proven yet**: the earlier spike ran on one NVIDIA GPU only. The owner decided on 2026-12-18 that test suites run on NVIDIA only. To catch vendor assumptions without AMD hardware, the shader comparison also runs on Mesa's software Vulkan driver, which shares part of its shader compiler with Mesa's AMD driver. Speed on the laptop's integrated AMD GPU stays unmeasured until the owner tries it.
- **RAW decoding, exports, 1:1 tiles and HDR merging** run on the CPU everywhere, so their output does not depend on the GPU.
- **AI (Phase 6)**: every model must run on the CPU. GPU acceleration is added through ONNX Runtime providers that are optional and loaded at run time. A provider is used only after a short known input gives the expected result on that computer; otherwise the CPU is used. Which providers to ship, vendor-neutral or one per vendor, is decided at the M6 entry gate **[unverified]**.
- **Stable results**: GPU providers can differ slightly in their output. Masks and denoised data are stored as assets, so an existing edit looks the same on every computer.
- **Packaging**: the packages contain no GPU driver and no required CUDA or ROCm library. They use the driver installed on the computer.

## R21. Test files

- **Decision** (owner, 2026-12-18): no test, benchmark, spike or calibration uses the owner's own files (FR-077). `tests/fixtures/manifest.json` lists every public file with its URL, license, SHA-256 and purpose. The files are stored in `tests/fixtures/files/` with Git LFS, each under its own license rather than the project's. `just fixtures` runs `git lfs pull` and rejects a file whose checksum differs. The small color target is generated and also stored there. Everything else is generated in scratch and not committed.

| Need | Source | State |
|------|--------|-------|
| Uncompressed RAW from the reference camera | raw.pixls.us file 6865, CC0, SHA-256 `55de0ff9abbd11c2d166fdd8cfa99129ef8478f2895a65105253e6fcdfdba430` | In the repository; decodes with LibRaw 0.22.3 |
| Lossless compressed L from the reference camera | raw.pixls.us file 6867, CC0, SHA-256 `342d893bd71fd050c273df181e3039d3f12d88947b0662de5de5325c84cc449b` | In the repository; decodes with LibRaw 0.22.3 |
| Large imports and catalogs | Generated: copies of the public files with changed metadata and content, and catalog rows without files | To build |
| Brackets and bursts | Generated from a public RAW with known exposure, shift, movement and tags. Real motion: Cambridge multi-exposure stacks, [doi:10.17863/CAM.6881](https://doi.org/10.17863/CAM.6881), CC BY 4.0 | License read; files not opened |
| Color target | `tests/fixtures/gen/chart` simulates light, 24 patches and a camera as spectra and writes two Bayer DNG files (2856 K and 5500 K) and the exact patch colors in `chart.json`. The camera does not see color exactly as a person does, so profiling has a real error to reduce | In the repository. LibRaw 0.22.3 reads back the stored values exactly. A matrix-only profile gives an average ΔE2000 of 0.93 and 0.65, with a maximum of 4.17 and 2.76 (yellow) |
| Lens corrections | Lensfun data (check its license terms before shipping) and generated grids with known distortion | Has four of the five lenses. `FE 70-200mm F2.8 GM OSS II`, alone or with the teleconverter, is missing: use the correction data in the RAW file if it can be read, else leave it uncalibrated |
| Noise | darktable's `noiseprofiles.json`, which has the reference camera (check its license terms before shipping), and generated noise with known strength | Entry found |

- **Consequence**: the reference camera's color profile starts from LibRaw's matrix for it. SC-010 proves the color pipeline and profiling method, not the reference camera's own accuracy. The patches are flat and free of noise, so demosaicing and noise are tested with other files. No openly licensed target from the reference camera was found, and the a7 IV shots in RawTherapee issue 6636 could not be downloaded by script.

## Spikes (milestone M0)

Throwaway code in scratch. Results are recorded here.

| Spike | Question | Pass |
|-------|----------|------|
| S1 Grid | Do box selection, `Reorder` and cell `DragFrom` coexist? Does R5 work in browsers? | All gestures work on Linux desktop, Chromium and Firefox. Dropping 5 GB keeps wasm memory bounded |
| S2 Viewport | Frame time, input-to-display time and color difference from the Go engine on an NVIDIA computer; histogram at 256 px | SC-003 |
| S3 Decode | Which of the reference camera's compression modes decode, and how fast? | Lossless L and uncompressed decode at full size; 2048 px proxy within 2 s |

### Result S1

- **Grid — FAIL with built-in `Reorder`.** On Linux under Xvfb, Chromium, and Firefox, the built-in reorder worked alone but took the cell box-selection gesture. Installing `DragFrom` on the same cell replaced the reorder source. **Plan fallback — PASS in the spike:** one cell `DragFrom` reordered in the grid or dropped on a separate target; box selection, scrolling and Escape worked without committing another action.
- **R5 — FAIL as written.** Capture got the browser `File` objects before mygo read them and matched both targets, but stopping `drop` left the highlight active. Dispatching a separate `dragleave` cleared it and restored the next hover on both browsers. The 17-byte control confirmed mygo's own `arrayBuffer()` read and Go-side file bytes (C2); retention of 16 drops was checked in source.
- **Large drop — PASS for the tested input.** With the separate leave event, both browsers uploaded five generated files totaling 5.5 GB, one `fetch` per file, with matching byte counts and SHA-256. Peak wasm linear memory was 11 MiB on Chromium and 23.31 MiB on Firefox; sampled peak summed browser RSS was 485.4 and 666.1 MiB, respectively. Chromium used trusted protocol-generated file drags; Firefox used synthetic DOM events carrying disk-backed `File` objects. Neither established a physical file-manager drop. The executor report and raw traces are in the M0 evidence directory. The owner decides how to proceed at T010.

### Result S2

- **Viewport timing — PASS at the measured boundaries; physical input-to-display — INCONCLUSIVE.** On the RTX 2060 SUPER, with 500 adjustments per edit class per setting, the highest class p95 without/with a histogram on every adjustment was 3.99/18.25 ms on Linux (Vulkan frame handoff and fence), 28.80/61.90 ms on Chromium and 29.00/45.00 ms on Firefox (next animation-frame callback after WebGL rendering). These meet the 33/100 ms budgets at those boundaries, but used generated adjustments and virtual displays; they did not measure OS input, compositor presentation or scan-out.
- **NVIDIA use — PASS on all three clients.** Linux used Vulkan on Xvfb; Chromium used WebGL 2 through ANGLE/Vulkan on Xvfb; Firefox used WebGL 2 on a headless Weston Wayland display. Firefox on Xvfb used llvmpipe and does not count. Each accelerated client uploaded two RGBA8 byte planes for the 2048 × 1366 linear RAW proxy (21.34 MiB total). The measured texture setup and submission took 14.97/23.20/21.00 ms, respectively, excluding isolated GPU transfer completion.
- **256 px histogram — PASS at the measured boundaries.** Synchronous Go recomputation on every adjustment cost up to 14.57/37.00/32.00 ms at p95 across the edit classes on Linux/Chromium/Firefox. It reduced update cadence even where latency met the budget; retain the planned less-frequent histogram.
- **Color agreement — PASS for the spike math.** Five reference edits against the matching Go engine each stayed below 0.262 mean and 0.653 p99 ΔE2000 on every client (SC-006: 1 and 2). This tests the 8-bit viewport output before JPEG compression, not a production camera profile or export. Raw timing, renderer, load, and color evidence are in the M0 S2 evidence directory. T010 owns the remaining gate decision.

Phase 1 can start without S2 and S3.

**Samples for S3**: the two public files from the reference camera in R21, one for each RAW mode in R14. Other modes are documented as untested.

Two facts from the checked files affect the decoder and ingest:

- Lossless compressed ARW files store a padded, tiled container around a smaller image. Use the image size, not the container size.
- A file can have a 16:9 embedded JPEG beside a full-height RAW. The preview can therefore show less than the RAW.

### Result S3

- **Full-size decode — PASS on both public fixtures.** LibRaw 0.22.3 through C++/Go cgo produced 7028 × 4688 linear camera RGB for both. The lossless L container is 7168 × 5120; the uncompressed container is 7040 × 4688. Both had black/white levels of 512/16383 before processing; after black subtraction and undoing demosaic white balance, all 9163 checked CFA sites per file agreed within one RAW code value. Both rendered plausible images.
- **2048 px proxy — PASS with half-size decode; full AHD first — FAIL for lossless L.** On the shared CPU host with four OpenMP threads and 20 warm runs per file per method, half-size warm p95/max were 0.873/0.901 s (lossless L) and 0.372/0.372 s (uncompressed). Full AHD warm p95/max were 2.090/2.106 s and 1.635/1.643 s, respectively. First timed full runs were 2.083 s and 1.509 s with uncontrolled page cache. The proxy was available in memory; no encoding or transfer was measured.
- **Embedded previews — PASS.** Both files contained three JPEGs: 160 × 120, 1616 × 1080 and 7008 × 4672. The smallest is 4:3; the other two are approximately 3:2, like the decoded RAW. Neither file contained a 16:9 preview.
- **Truncation — FAIL.** All six truncated copies returned without crashing, but lossless L truncated to 50% or 90% decoded with no LibRaw error (including its data-error callback) and yielded incomplete output. The other four copies returned I/O errors. Timing, previews, and the truncation logs are in the M0 S3 evidence directory; the owner decides how to proceed at T010.
