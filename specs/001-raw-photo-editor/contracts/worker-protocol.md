# Contract: yeutad to yeuta-worker

Private protocol. Both sides are released together, and the version must match exactly.

- On desktop computers, `yeuta-local` uses the same protocol in place of `yeutad`.
- `yeutad` starts long-lived worker processes: one for interactive work and one for background work.
- Frames on stdin and stdout: `uint32` little-endian length, then UTF-8 JSON of at most 1 MiB. Logs go to stderr.
- Pixels pass through files in a job directory created by `yeutad`. The worker opens originals read-only and writes only inside that directory.

```text
worker → {"type":"hello","protocol":1,"decoder":"libraw-0.22.3","capabilities":["decode"]}
yeutad → {"type":"request","id":"41","method":"decode","deadline_ms":30000,"params":{…}}
worker → {"type":"progress","id":"41","fraction":0.4}
worker → {"type":"result","id":"41","result":{…}}
worker → {"type":"error","id":"41","code":"corrupt","message":"…"}
yeutad → {"type":"cancel","id":"41"}
```

| P | Method | Input | Output |
|---|--------|-------|--------|
| 2 | `probe` | Path | Sensor layout, support, levels |
| 2 | `decode` | Path, long edge or full | Linear 16-bit file, matrix, as-shot white balance |
| 2 | `preview` | Path | Embedded preview, for formats other than ARW |
| 2 | `encode` | Pixel file, format, quality, color profile, metadata | Encoded file |
| 5 | `merge_hdr` | Frames, deghost level | Linear float file |
| 6 | `infer` | Model, inputs | Mask, denoised data or embedding |

- Error codes: `corrupt`, `unsupported`, `no_bayer`, `cannot_align`, `io`, `out_of_memory`, `cancelled`, `internal`.
- Cancel has a 2 second grace period, then the process is killed. A crash or missed deadline fails only that attempt, and `yeutad` starts a new process.
- `yeutad` validates each result, syncs the file and renames it into place. Interrupted job directories are removed at startup.
