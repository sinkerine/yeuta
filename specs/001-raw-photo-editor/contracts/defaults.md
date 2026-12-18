# Contract: Defaults

Defaults for every feature, shared by UI and agents through `api/defaults.go`. Develop settings are in [edit-params.md](./edit-params.md) and bracket detection in [bracket-detection.md](./bracket-detection.md).

These are starting points chosen by judgment, not measurement. Each phase checks its own values on real photos and records changes here before release.

| P | Feature | Setting | Range | Default |
|---|---------|---------|-------|---------|
| 1 | Grid | Sort | See filter.md | Capture time, oldest first |
| 1 | Ingest | File counts as complete after no change for | 1 to 60 s | 2 s |
| 1 | Ingest | Full rescan interval | 1 to 1440 min | 15 min |
| 1 | Folder target | Include subfolders | On, off | Off |
| 1 | Folder target | Most photos | 1 to 10,000 | 1,000 |
| 2 | JPEG export | Quality | 1 to 100 | 92 |
| 2 | JPEG export | Color sampling | 4:4:4, 4:2:0 | 4:4:4 |
| 2 | Any export | Size | Full, or long edge in px | Full |
| 2 | Any export | Color space | sRGB, Display P3 | sRGB; Display P3 for HDR |
| 2 | Any export | Metadata | `all`, `custom`, `none` | `all` |
| 2 | Any export | Metadata groups to remove, with `custom` | See below | None |
| 2 | Any export | File name | Template | Original name |
| 2 | Agent preview | Long edge, quality | Up to 2048 px, 1 to 100 | 1024 px, 85. On a laptop, server-only photos use the step already loaded ([local-service.md](./local-service.md)) |
| 2 | Waiting changes | No answer from the server counts as failed after | Fixed | 10 s |
| 2 | Waiting changes | Retry after | Fixed | 1, 2, 5, 10, then every 30 s |
| 3 | Move photos | Include the whole stack | On, off | On |
| 3 | Move photos | Name already taken | Distinct name, skip | Distinct name |
| 3 | Move photos | Create a missing destination folder | On, off | Off |
| 3 | Auto-stack | Largest time gap | 0 to 3600 s | 2 s |
| 3 | Similar photos | Largest difference in the 64-bit hash | 0 to 32 bits | 10 bits |
| 4 | Lens correction | Distortion, vignetting, chromatic aberration | On, off | All on |
| 4 | Look | Look, strength | 0 to 100 | None, 100 |
| 5 | HDR merge | Align frames | On, off | On |
| 5 | HDR merge | Ghost removal | Off, low, medium, high | Medium |
| 5 | HDR merge | Reference frame | Any source | Middle exposure |
| 5 | HDR merge | Stack with sources, merged photo as cover | On, off | On, unless a source is already stacked |
| 5 | Gain-map JPEG | Base quality, gain map quality | 1 to 100 | 92, 85 |
| 5 | AVIF | Quality, bit depth | 1 to 100; 8, 10 | 80, 10-bit |
| 5 | JPEG XL | Distance (0 is lossless) | 0 to 15 | 1.0 |
| 6 | Masks | Feather, invert | 0 to 100; on, off | 10, off |
| 6 | Masks | Local adjustments | As in edit-params.md | 0 |
| 6 | Description search | Folders kept indexed | Any | None |
| 6 | Description search | Most results | 1 to 500 | 200 |

## Export metadata (Phase 2)

`metadata` is `all`, `custom` or `none`. With `custom`, `remove` lists the groups to leave out:

| Group | Contains |
|-------|----------|
| `location` | GPS position and place names |
| `serials` | Camera and lens serial numbers, unique image IDs, owner name |
| `camera` | Camera, lens and exposure settings |
| `dates` | Capture date, time and offset |
| `author` | Artist, copyright and contact details |
| `descriptive` | Title, caption, tags, rating and label, including those set in Yeuta |
| `maker_notes` | The manufacturer's private data |
| `other` | Every field not covered above |

- Orientation, size and color profile always describe the exported image and are never removed, even with `none`.
- The original's embedded previews are never copied, because they show the unedited photo.
- Maker notes can repeat locations, serials and settings, so removing `location`, `serials`, `camera` or `dates` also removes `maker_notes`. The result says so.
- Maker notes are copied unchanged where the format allows. If they cannot be kept, the job result says so.
- Unknown groups, or `remove` without `custom`, are rejected.

## AI denoise (Phase 6)

Runs only when requested.

| Setting | Range | Default |
|---------|-------|---------|
| `strength` | 0 to 100 | By ISO, below |
| `detail`: how much fine texture is kept | 0 to 100 | 50 |
| `color_noise` | 0 to 100 | 100 |

| ISO | Default strength |
|-----|------------------|
| Below 800 | 20 |
| 800 to 1599 | 30 |
| 1600 to 6399 | 45 |
| 6400 to 25599 | 60 |
| 25600 and above | 75 |

Applying it sets the ordinary `noise_luminance` and `noise_color` to 0, so noise is not reduced twice. Both changes form one history entry and revert together.
